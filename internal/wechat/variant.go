package wechat

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// deliverySelector 是微信的档位选择参数（[06 §6.5]：大小写不敏感替换且只能存在一次）。
const deliverySelector = "x-snsvideoflag"

// variantIDHexLength 是档位 ID 的十六进制长度：40 bit 的碰撞空间对「单条视频最多
// 32 条媒体 × 33 个档位」足够，且比完整 sha256 更短。取值与参考实现一致
// （参考实现取 sha256 的前 20 个十六进制字符）。
const variantIDHexLength = 20

// AutoQualityLabel 是分辨率未知时的档位文案（[06 §4.1]：quality 必须非空，
// 否则 bridge 菜单退化成「自动质量」——这里把它写成显式分支而不是留空）。
const AutoQualityLabel = "自动质量"

// errMediaUnusable 表示一条媒体项没有任何可用的 https 地址。
var errMediaUnusable = errors.New("媒体项没有可用的 https 地址")

// BuildVariants 由一条 feed 媒体项构造档位集合（[06 §6.1] 档位模型、[06 §6.2] 选择规则）。
//
// 两条必须同时成立的规则：
//
//  1. **播放档也要登记**：每个 feed 媒体项的当前播放档必须成为一个变体，宽高取
//     **媒体声明值**、deliverySpec 取地址上的 X-snsvideoflag（[06 §4.1] 的
//     「源文件升级」判定行）。少了它，bridge 会认为微信声明了更高清的源文件而
//     **拒绝页内下载**。
//  2. **不产生声明式原画**：isOriginal 恒为 false（[06 §6.7] 的 G3，feature-gate
//     默认关闭）。外层那组 1080×1440 元数据**不是**原画证据（[06 §6.6]、B-714）。
//
// 返回的切片按 [SortVariants] 的偏好**降序**排列：bridge 取第一个匹配项，不是取最大值。
func BuildVariants(objectID string, item MediaSecret) ([]Variant, error) {
	baseURL := item.URL + item.URLToken
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return nil, errMediaUnusable
	}
	if !strings.EqualFold(parsed.Scheme, "https") || parsed.Host == "" {
		return nil, errMediaUnusable
	}
	host := strings.ToLower(parsed.Hostname())
	path := parsed.Path
	encrypted := decodeKeyPresent(item.DecodeKey)

	variants := make(map[string]Variant, 1+len(item.Specs))
	add := func(target string, width, height int, durationMs, bitrate, fileSize int64, spec string) {
		id := variantID(objectID, host, path, width, height, item.MediaType, spec)
		variants[id] = Variant{
			ID:           id,
			QualityLabel: qualityLabel(width, height, spec),
			Width:        width,
			Height:       height,
			FileSize:     fileSize,
			Format:       spec,
			DeliverySpec: spec,
			IsOriginal:   false,
			Bitrate:      bitrate,
			Encrypted:    encrypted,
			DurationMs:   durationMs,
		}
	}

	// (1) 当前播放档：宽高取媒体声明值（不借 spec 里那一档的尺寸，也不借外层
	//     「源文件」尺寸去冒充原画）。
	playbackSpec := deliverySpecOf(baseURL)
	var playbackBitrate int64
	for _, spec := range item.Specs {
		if strings.EqualFold(spec.FileFormat, playbackSpec) {
			playbackBitrate = spec.Bitrate
			break
		}
	}
	add(baseURL, item.Width, item.Height, item.DurationMs, playbackBitrate, item.FileSize, playbackSpec)

	// (2) 每个 spec 一档：只替换地址上的档位选择参数，其余查询串逐字保留
	//     （重新编码会毁掉 CDN 签名，[06 §6.6] 的教训）。
	for _, spec := range item.Specs {
		name := strings.TrimSpace(spec.FileFormat)
		if name == "" {
			continue
		}
		width := item.Width
		if spec.Width > 0 {
			width = spec.Width
		}
		height := item.Height
		if spec.Height > 0 {
			height = spec.Height
		}
		durationMs := item.DurationMs
		if spec.DurationMs > 0 {
			durationMs = spec.DurationMs
		}
		add(deliveryURL(baseURL, name), width, height, durationMs, spec.Bitrate, 0, name)
	}

	ordered := make([]Variant, 0, len(variants))
	for _, variant := range variants {
		ordered = append(ordered, variant)
	}
	SortVariants(ordered)
	return ordered, nil
}

// SortVariants 按 [06 §6.2] 的偏好**降序**排列：
// （有明确档, 非原画, 面积, 码率, 字节数）。
//
// 顺序是语义的一部分（[06 §4.1]）：bridge 的默认档选择取**第一个**匹配项，
// 桌面候选列表用同一顺序，两侧默认档才会是同一个。
func SortVariants(variants []Variant) {
	sort.SliceStable(variants, func(i, j int) bool {
		left, right := variants[i], variants[j]
		return variantPreference(left) > variantPreference(right)
	})
}

// variantPreference 把 [06 §6.2] 的排序键压成一个可比较的整数。
//
// 位数分配：明确档 1 位、非原画 1 位、面积 40 位、码率 20 位。面积取 min(w,h) 的
// 乘积而不是笼统的 w*h——同一视频的不同档位维度比例可能不同，用面积做次序只是
// 偏好键，不承担验真职责（验真在父进程用 FFprobe 做，B-713）。
func variantPreference(variant Variant) int64 {
	var score int64
	if variant.DeliverySpec != "" {
		score += 1 << 62
	}
	if !variant.IsOriginal {
		score += 1 << 61
	}
	area := int64(variant.Width) * int64(variant.Height)
	score += (area % (1 << 40)) << 20
	score += variant.Bitrate % (1 << 20)
	return score
}

// BridgeView 把档位投影成 bridge 侧候选视图（[06 §4.1]、[BridgeCandidate]）。
//
// 字段名与桌面侧刻意不同（quality 而不是 qualityLabel），顺序沿用传入切片的顺序。
func BridgeView(variants []Variant) BridgeCandidate {
	projected := make([]BridgeVariant, 0, len(variants))
	for _, variant := range variants {
		projected = append(projected, variant.Bridge())
	}
	return BridgeCandidate{Variants: projected}
}

// variantID 计算稳定的档位 ID（[06 §4.1]：bridge 应答与 candidate 事件的
// variants[].id 必须**逐字一致**，因此它只能由内容派生，不能由到达顺序派生）。
func variantID(objectID, host, path string, width, height, mediaType int, spec string) string {
	identity := strings.Join([]string{
		objectID,
		host,
		path,
		strconv.Itoa(width) + "x" + strconv.Itoa(height),
		strconv.Itoa(mediaType),
		spec,
		"0", // isOriginal：本轮恒为 false（[06 §6.7] G3）
	}, "\x00")
	sum := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(sum[:])[:variantIDHexLength]
}

// qualityLabel 生成可读档位文案。**必须非空**（[06 §4.1]：空 quality 会让菜单
// 退化成「自动质量」），且**必须如实**——不出现「高清」「原画」字样（B-723、[06 §6.2] C2）。
func qualityLabel(width, height int, spec string) string {
	label := AutoQualityLabel
	edge := 0
	switch {
	case width > 0 && height > 0:
		edge = width
		if height < edge {
			edge = height
		}
	case width > 0:
		edge = width
	case height > 0:
		edge = height
	}
	if edge > 0 {
		label = strconv.Itoa(edge) + "p"
	}
	if spec != "" {
		return label + " · 明确档 " + spec
	}
	return label + " · 当前播放档"
}

// deliverySpecOf 取地址上的 X-snsvideoflag 值（大小写不敏感）；没有则返回空串
// （[06 §4.1]：播放档的 deliverySpec 取地址上的值，「没有就是空串」）。
func deliverySpecOf(raw string) string {
	parts := strings.SplitN(raw, "?", 2)
	if len(parts) != 2 {
		return ""
	}
	query := parts[1]
	if hash := strings.IndexByte(query, '#'); hash >= 0 {
		query = query[:hash]
	}
	for _, segment := range strings.Split(query, "&") {
		name, value, found := strings.Cut(segment, "=")
		if !found || !strings.EqualFold(name, deliverySelector) {
			continue
		}
		if decoded, err := url.QueryUnescape(value); err == nil {
			return decoded
		}
		return value
	}
	return ""
}

// deliveryURL 把地址上的档位选择参数替换成 spec（[06 §6.5]：大小写不敏感、只能存在一次）。
//
// 其余查询段**逐字保留**——重新编码整个查询串会改动 CDN 签名参数，直接把请求打成 400
// （[06 §6.6]、[06 §9] 的「合成地址必失败」行）。
func deliveryURL(raw, spec string) string {
	fragment := ""
	if hash := strings.IndexByte(raw, '#'); hash >= 0 {
		fragment = raw[hash:]
		raw = raw[:hash]
	}
	base, query, hasQuery := strings.Cut(raw, "?")
	segments := make([]string, 0, 8)
	if hasQuery {
		for _, segment := range strings.Split(query, "&") {
			if segment == "" {
				continue
			}
			name, _, _ := strings.Cut(segment, "=")
			if strings.EqualFold(name, deliverySelector) {
				continue
			}
			segments = append(segments, segment)
		}
	}
	segments = append(segments, deliverySelector+"="+url.QueryEscape(spec))
	return base + "?" + strings.Join(segments, "&") + fragment
}

// decodeKeyPresent 判断是否提供了解密键（0 或空串 = 明文，[06 §8.1] 的 D1）。
func decodeKeyPresent(decodeKey string) bool {
	trimmed := strings.TrimSpace(decodeKey)
	if trimmed == "" {
		return false
	}
	if value, err := strconv.ParseUint(trimmed, 0, 64); err == nil {
		return value != 0
	}
	return true
}

// validateMediaURL 校验一条媒体地址：必须是公有主机的 https 地址。
//
// 拒绝回环/内网/带凭据的地址——捕获层是唯一把页面给的地址当「可抓取资源」的地方，
// 放行一个内网地址等于让页面驱动本机发起任意请求。错误信息**不回显地址**（E3）。
func validateMediaURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("媒体地址格式无效")
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return fmt.Errorf("媒体地址必须是 https")
	}
	if parsed.Host == "" || parsed.User != nil {
		return fmt.Errorf("媒体地址无效")
	}
	host := parsed.Hostname()
	if host == "" || strings.EqualFold(host, "localhost") {
		return fmt.Errorf("媒体地址无效")
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
			return fmt.Errorf("媒体地址无效")
		}
	}
	return nil
}
