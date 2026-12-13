package media

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// 视频号的下载期上下文与交付前置校验（[06 §8]、[05 §6]）。
//
// 三条边界在本文件里落实：
//   - 秘密只在内存：解码键、签名地址、档位声明一律不落库、不进日志与错误消息
//     （[03 §6]、B-721、B-722）；
//   - 交付前置校验：字节数与声明不符 → `wechat_size_mismatch`；原画路径用**真实 FFprobe**
//     的分辨率双验真 → `wechat_original_resolution_mismatch`；失败即删除结果，
//     **不得降级交付**（[06 §8.3]、B-716/B-717）；
//   - 有界重试：`§8.2` 的两条允许项各只做一次（同地址补 Range、同一签名资产的其他内存地址）。
const (
	// wechatOriginalSpec 是原画档位的固定标签（[03 §3.3] 的 quality_label、[06 §6.1]）。
	wechatOriginalSpec = "original"

	// maxWechatAlternateAddresses 是 `§8.2` 第二行允许尝试的其他内存地址上限。
	//
	// [06 §8.2] 只说“可尝试同一签名资产的其他内存地址”，没有给数量。取 3：
	// 重试是有界的（一次 Range + 至多三个地址），反复失败要交给“换出口对照”（H4）判断，
	// **不得**在一条计划里无限换地址。
	maxWechatAlternateAddresses = 3
)

// WechatContext 是视频号的一次下载上下文（[06 §8]）。
//
// **全部字段都只在内存**：解码键、档位声明、声明大小与其他签名地址一律不落库、
// 不进日志、不进错误消息（[03 §6]、B-721、B-722）。String() 遮蔽全部字段，
// 因此即使被 `%v` 打进日志也只有一个占位串（B-722）。
type WechatContext struct {
	// DecodeKey 是 ISAAC64 的种子（[06 §8.1] 的 D1）：十进制或 `0x` 十六进制。
	// 空串或 `0` 表示**明文，不解密**——那不是错误。
	DecodeKey string
	// Spec 是所选画质档位：`original` 或明确转码档（如 `xWT111`，[06 §6.1]）。
	Spec string
	// DeclaredSize 是 feed 声明的字节数（[06 §6.3] 的同响应配对）。
	// > 0 时交付前必须与实得字节数**完全一致**；0 表示未声明（不做该项判定）。
	DeclaredSize int64
	// DeclaredWidth / DeclaredHeight 是 feed 对所选档声明的分辨率（[06 §6.1] 的 `spec[]`）。
	// 0 表示未声明：此时不做明确档分辨率比对——**绝不猜**（[06 §6.2]）。
	DeclaredWidth  int
	DeclaredHeight int
	// AlternativeURLs 是**同一签名资产**的其他内存地址（[06 §8.2]）。
	//
	// 只在满足“主机/端口/路径一致 + encfilekey 与 token 一致 + 字节数与声明一致”时才会被使用
	// （见 [sameWechatAsset]）；不满足的候选一律丢弃，且不改写它们的参数。
	AlternativeURLs []string
}

// String 遮蔽全部字段：视频号上下文含解密键与签名地址，任何字符串化都不得泄露。
func (c *WechatContext) String() string { return "[视频号上下文已隐藏]" }

// wechatSeed 解析解密种子（[06 §8.1] 的 D1）。
//
// 返回 `encrypted` 为 false 表示“明文，不解密”：`decode_key` 缺失、空串或 `0`。
// 解析失败说明输入本身有问题——调用方必须按 `wechat_key_invalid` 拒绝，**不得**当成明文放行
// （那会把加密字节当媒体交出去）。
func wechatSeed(ctx *WechatContext) (seed uint64, encrypted bool, err error) {
	if ctx == nil {
		return 0, false, nil
	}
	raw := strings.TrimSpace(ctx.DecodeKey)
	if raw == "" {
		return 0, false, nil
	}
	seed, err = parseWechatDecodeKey(raw)
	if err != nil {
		return 0, false, err
	}
	if seed == 0 {
		return 0, false, nil
	}
	return seed, true, nil
}

// parseWechatDecodeKey 按 [06 §8.1] 的 D1 解析 `decode_key`：十进制或 `0x` 十六进制。
//
// 刻意**不做**宽松解析（不带 `0x` 的十六进制串、二进制/八进制前缀、正负号、下划线分隔）：
// 取值范围是 uint64，宽松解析会让 `010` 这类值在两种进制下得到不同的种子，
// 而错误种子的后果是“解出一份看起来能播的坏文件”。
func parseWechatDecodeKey(raw string) (uint64, error) {
	if strings.HasPrefix(raw, "0x") || strings.HasPrefix(raw, "0X") {
		digits := raw[2:]
		if digits == "" {
			return 0, errors.New("解密键的十六进制部分为空")
		}
		value, err := strconv.ParseUint(digits, 16, 64)
		if err != nil {
			return 0, errors.New("解密键不是合法的 uint64 十六进制")
		}
		return value, nil
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, errors.New("解密键不是合法的 uint64 十进制")
	}
	return value, nil
}

// checkWechatBytes 是 [06 §8.3] 的字节数前置校验。
//
// 在 FFprobe 之前做：字节数不符时**不必**再花一次探测，而且“声明大小”本来就是
// 这条交付承诺的第一项证据（[06 §6.3] 的同响应配对）。
func (d *Downloader) checkWechatBytes(req Request, dirs workDirs) error {
	if req.Wechat == nil || req.Wechat.DeclaredSize <= 0 {
		return nil
	}
	actual := existingBytes(dirs.staging)
	if actual == req.Wechat.DeclaredSize {
		return nil
	}
	slog.Warn("视频号字节数与 feed 声明不符",
		"component", "download", "event", "wechat_size_mismatch",
		"plan_id", req.PlanID, "declared_bytes", req.Wechat.DeclaredSize, "actual_bytes", actual)
	// cause 只含两个数字：声明值与实得值（不含 URL、解码键或路径）。
	return d.fail(req, CodeWechatSizeMismatch,
		fmt.Errorf("声明 %d 字节，实得 %d 字节", req.Wechat.DeclaredSize, actual))
}

// checkWechatResolution 是 [05 §6.2] / [06 §8.3] 的分辨率验真。
//
// 判据**只来自真实 FFprobe**（B-713）：外层元数据写的 1080×1440 不构成原画证据
// （B-714、[06 §6.6]）。
//
//   - 原画路径：必须 max(宽,高) > 1280 且 min(宽,高) > 720，否则
//     `wechat_original_resolution_mismatch`；
//   - 明确档：与 feed 声明尺寸比对，横竖屏可互换；不一致 →
//     `wechat_quality_resolution_mismatch`；声明缺失时**不做**该项判定（不猜）。
//
// 任一不符即返回错误——调用方（[Downloader.acquire]）在交付之前拦截，
// 因此**不会降级交付 720p**（B-716、B-717）。
func (d *Downloader) checkWechatResolution(req Request, info ProbeInfo) error {
	if req.Wechat == nil {
		return nil
	}
	spec := strings.ToLower(strings.TrimSpace(req.Wechat.Spec))
	if spec == "" {
		return nil
	}
	width, height, ok := wechatVideoSize(info)
	if !ok {
		// 结构校验（[Downloader.validate]）已经保证有视频流；这里再守一次，
		// 因为“没有分辨率”无法证明任何一档，绝不能因此放行。
		return d.fail(req, CodeWechatQualityResolutionMismatch,
			errors.New("实测结果里没有可用的视频分辨率"))
	}
	if spec == wechatOriginalSpec {
		maxSide, minSide := width, height
		if maxSide < minSide {
			maxSide, minSide = minSide, maxSide
		}
		if maxSide > 1280 && minSide > 720 {
			return nil
		}
		slog.Warn("视频号原画分辨率验真未通过",
			"component", "download", "event", "wechat_original_resolution_mismatch",
			"plan_id", req.PlanID, "width", width, "height", height)
		return d.fail(req, CodeWechatOriginalResolutionMismatch,
			fmt.Errorf("实测 %d×%d 未达到原画门槛（max > 1280 且 min > 720）", width, height))
	}
	declaredWidth, declaredHeight := req.Wechat.DeclaredWidth, req.Wechat.DeclaredHeight
	if declaredWidth <= 0 || declaredHeight <= 0 {
		return nil
	}
	if sameWechatResolution(width, height, declaredWidth, declaredHeight) {
		return nil
	}
	return d.fail(req, CodeWechatQualityResolutionMismatch,
		fmt.Errorf("实测 %d×%d 与声明 %d×%d 不符", width, height, declaredWidth, declaredHeight))
}

// sameWechatResolution 判断实测尺寸是否与声明一致（横竖屏可互换，[05 §6.2]）。
func sameWechatResolution(width, height, declaredWidth, declaredHeight int) bool {
	if width == declaredWidth && height == declaredHeight {
		return true
	}
	return width == declaredHeight && height == declaredWidth
}

// wechatVideoSize 取**面积最大**那条视频流的实测尺寸。
//
// 加密 MP4 里可能有多条视频流（例如带封面图）；面积最大那条才是用户要的档位，
// 取第一条会把判定建立在一个不相干的流上。
func wechatVideoSize(info ProbeInfo) (int, int, bool) {
	var (
		bestWidth  int
		bestHeight int
		found      bool
	)
	for _, stream := range info.Streams {
		if !strings.EqualFold(stream.Type, "video") || stream.Width <= 0 || stream.Height <= 0 {
			continue
		}
		if !found || stream.Width*stream.Height > bestWidth*bestHeight {
			bestWidth, bestHeight, found = stream.Width, stream.Height, true
		}
	}
	return bestWidth, bestHeight, found
}

// wechatAddressRejected 是 `§8.2` 的“这个地址被 CDN 拒绝”信号（包内使用）。
//
// 它**不是最终失败**：调用方（[Downloader.downloadWechat]）据此做有界重试。
// 文案只含状态码，不含地址、查询参数或请求头（B-722）。
type wechatAddressRejected struct {
	status int
}

func (e *wechatAddressRejected) Error() string {
	return "视频号媒体地址被拒绝（HTTP " + strconv.Itoa(e.status) + "）"
}

// downloadWechat 是视频号取字节的入口：先按 [06 §8.2] 的有界重试跑一遍，
// 再落到既有 P1 流程（同一块流式写入与进度口径）。
func (d *Downloader) downloadWechat(
	ctx context.Context, req Request, dirs workDirs, existing int64, onProgress func(Progress),
) error {
	alternatives := wechatAlternateAddresses(req)
	address := req.URL
	rangeRetried := false
	alternateIndex := 0

	for {
		attempt := req
		attempt.URL = address
		// `§8.2` 第 1 行：首次 HTTP 400 后，对**同一地址**补 `Range: bytes=0-` 重试一次。
		attempt.forceRange = rangeRetried && address == req.URL

		err := d.downloadDirect(ctx, attempt, dirs, existing, onProgress)
		if err == nil {
			return nil
		}
		var rejected *wechatAddressRejected
		if !errors.As(err, &rejected) {
			return err
		}

		next := ""
		switch {
		case rejected.status == http.StatusBadRequest && address == req.URL && !rangeRetried:
			rangeRetried = true
			next = req.URL
		case alternateIndex < len(alternatives):
			next = alternatives[alternateIndex]
			alternateIndex++
		default:
			// 有界重试用尽：报 `wechat_download_failed`（[05 §7.1] 的可重试码）。
			// **不**降级到别的档位或别的地址——那会把转码/低清当成原画交付（[06 §8.2]）。
			return d.fail(req, CodeWechatDownloadFailed, rejected)
		}

		// 只记状态码、是否补过 Range 与已用掉几个候选地址：**不记地址本身**（B-722）。
		slog.Info("视频号媒体地址被拒绝，按 §8.2 重试",
			"component", "download", "event", "wechat_address_retry",
			"plan_id", req.PlanID, "status", rejected.status,
			"range_retried", rangeRetried, "alternatives_used", alternateIndex)
		address = next
	}
}

// wechatAlternateAddresses 按 [06 §8.2] 第 2 行筛出**可以尝试**的其他内存地址。
//
// 三个条件同时成立才留下：主机/端口/路径一致、`encfilekey` 与 `token` 一致、
// 字节数与 feed 声明完全一致。第三条在这里落实为“必须有声明字节数”：
// 没有声明值就无从证明候选地址给的是同一个资产，此时**一个候选也不允许用**。
func wechatAlternateAddresses(req Request) []string {
	if req.Wechat == nil || req.Wechat.DeclaredSize <= 0 {
		return nil
	}
	seen := make(map[string]bool, len(req.Wechat.AlternativeURLs))
	var out []string
	for _, candidate := range req.Wechat.AlternativeURLs {
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" || trimmed == req.URL || seen[trimmed] {
			continue
		}
		if !sameWechatAsset(req.URL, trimmed) {
			continue
		}
		seen[trimmed] = true
		out = append(out, trimmed)
		if len(out) == maxWechatAlternateAddresses {
			break
		}
	}
	return out
}

// sameWechatAsset 判断两个地址是不是**同一个签名资产**（[06 §8.2]）。
//
// 条件：scheme + 主机 + 端口 + 路径逐字一致；`encfilekey` 与 `token` 都存在且逐字一致。
// 后者同时落实 B-709 的身份要求：视频号大量视频共用 `/stodownload`，
// **不含 encfilekey 的通用路径不构成身份**，即使它是唯一候选也不得据此换地址。
//
// 刻意不做任何参数改写或“精简 query”：那正是外部项目试过并放弃的做法（[06 §6.6]）。
func sameWechatAsset(base, candidate string) bool {
	baseURL, err := url.Parse(base)
	if err != nil {
		return false
	}
	otherURL, err := url.Parse(candidate)
	if err != nil {
		return false
	}
	if !strings.EqualFold(baseURL.Scheme, otherURL.Scheme) {
		return false
	}
	// Host 含端口：端口不同就是不同来源（与 [sameHostRedirectOnly] 同一条纪律）。
	if !strings.EqualFold(baseURL.Host, otherURL.Host) {
		return false
	}
	if baseURL.EscapedPath() != otherURL.EscapedPath() {
		return false
	}
	baseQuery, otherQuery := baseURL.Query(), otherURL.Query()
	for _, key := range []string{"encfilekey", "token"} {
		value := baseQuery.Get(key)
		if value == "" || value != otherQuery.Get(key) {
			return false
		}
	}
	return true
}
