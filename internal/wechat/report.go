package wechat

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

// bridge 上报的四种 action（[06 §4.1]：取值域固定为这四种，新增取值必须先改本节）。
const (
	ActionCandidate  = "candidate"
	ActionActive     = "active"
	ActionDownload   = "download"
	ActionDiagnostic = "diagnostic"
)

// 上报字段的长度上限。数值与 bridge 侧 text(value, max) 的截断口径一致，
// 因此正常上报不会被裁掉；超过上限的一律按不可信输入截断或拒绝。
const (
	maxTitleRunes         = 500
	maxAuthorRunes        = 200
	maxNonceRunes         = 256
	maxMediaURLRunes      = 8192
	maxURLTokenRunes      = 8192
	maxCoverURLRunes      = 8192
	maxMediaItems         = 32
	maxSpecsPerMedia      = 32
	maxIssuedOriginalURLs = 8
	maxDecodeKeyRunes     = 32
	maxReasonRunes        = 64
	maxDiagnosticCount    = 1000000
	maxVersion            = 1 << 62
)

// objectIDPattern 是视频号内容标识的形状：只允许字母数字、下划线与短横，长度 4~128。
// 它同时是 bridge 侧 feedId() 的判定，两侧必须一致——否则页面认为合法的 ID 到这里
// 会变成「无效身份」（[06 §4.1]）。
var objectIDPattern = regexp.MustCompile("^[A-Za-z0-9_-]{4,128}$")

// decodeKeyPattern 覆盖 [06 §8.1] 的 D1：十进制或 0x 十六进制。
var decodeKeyPattern = regexp.MustCompile("^(?:0[xX][0-9a-fA-F]+|[0-9]+)$")

// diagnosticReasons 是 diagnostic.reason 的全集（[04 §5.3]：九个取值，新增先改文档）。
var diagnosticReasons = map[string]struct{}{
	DiagInternalAPIObserved:       {},
	DiagOriginalIssuerReady:       {},
	DiagOriginalIssuerFailed:      {},
	DiagOriginalPageSessionReady:  {},
	DiagOriginalPageSessionFailed: {},
	DiagOriginalRefreshReady:      {},
	DiagOriginalRefreshFailed:     {},
	DiagCurrentVideoAmbiguous:     {},
	DiagMissingObjectID:           {},
}

// Report 是**已通过字段白名单**的一条 bridge 上报（[06 §4.1]）。
//
// 白名单的落点是 [reportWire]：只声明认识的字段，其余字段 json.Unmarshal 直接丢弃
// ——**绝不把原始请求体整体透传**（[06 §4.1] 的「字段白名单」行）。
type Report struct {
	Action    string
	ObjectID  string
	Version   int64
	VariantID string
	Current   bool
	Reason    string
	Count     int
	Title     string
	Author    string
	AuthorID  string
	NonceID   string
	CreatedAt int64
	Media     []MediaSecret
}

// ReportError 是上报被拒绝的原因。Code 取 [04 §5.5] 的错误码；Message 可直接展示，
// **不含路径、URL 或秘密**（G2、G3）。
type ReportError struct {
	Code    string
	Message string
}

// Error 实现 error，便于在测试里直接断言。
func (e *ReportError) Error() string { return e.Message }

func badReport(message string) *ReportError {
	return &ReportError{Code: CodeBadRequest, Message: message}
}

// reportWire 是上报的**白名单形状**：与 bridge 资产实际发送的字段一一对应
// （[06 §4.3] 的资产原样复用，因此字段名不能改）。sourceUrl / authorAvatar 等
// 页面级字段刻意不收：它们含页面地址，且本阶段没有消费方（B-721、B-722）。
type reportWire struct {
	Action    string      `json:"action"`
	ObjectID  string      `json:"objectId"`
	Version   int64       `json:"version"`
	VariantID string      `json:"variantId"`
	Current   bool        `json:"current"`
	Reason    string      `json:"reason"`
	Count     int         `json:"count"`
	Title     string      `json:"title"`
	Author    string      `json:"author"`
	AuthorID  string      `json:"authorId"`
	NonceID   string      `json:"nonceId"`
	CreatedAt int64       `json:"createdAt"`
	Media     []mediaWire `json:"media"`
}

// mediaWire 是一条 feed 媒体项的白名单形状（对应 bridge 的 mediaItem()）。
type mediaWire struct {
	URL                string     `json:"url"`
	URLToken           string     `json:"urlToken"`
	IssuedOriginalURLs []string   `json:"issuedOriginalUrls"`
	DecodeKey          string     `json:"decodeKey"`
	MediaType          int        `json:"mediaType"`
	Width              int        `json:"width"`
	Height             int        `json:"height"`
	DurationMs         int64      `json:"durationMs"`
	VideoPlayLen       int64      `json:"videoPlayLen"`
	FileSize           int64      `json:"fileSize"`
	CoverURL           string     `json:"coverUrl"`
	Specs              []specWire `json:"specs"`
}

// specWire 是 feed spec[] 的一项（[06 §6.6]：fileFormat / 宽高 / 时长 / 码率）。
type specWire struct {
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	DurationMs   int64  `json:"durationMs"`
	FileFormat   string `json:"fileFormat"`
	Bitrate      int64  `json:"bitrate"`
	VideoBitrate int64  `json:"videoBitrate"`
	BitRate      int64  `json:"bitRate"`
}

// ParseReport 解析并校验一条上报（[06 §4.1] 的字段白名单与长度上限）。
func ParseReport(body []byte) (*Report, *ReportError) {
	var wire reportWire
	if err := json.Unmarshal(body, &wire); err != nil {
		return nil, badReport("页面上报不是合法 JSON")
	}
	action := strings.TrimSpace(wire.Action)
	switch action {
	case ActionCandidate:
		return parseCandidate(wire)
	case ActionActive:
		objectID := strings.TrimSpace(wire.ObjectID)
		if !objectIDPattern.MatchString(objectID) {
			return nil, badReport("页面上报缺少有效的内容标识")
		}
		version := wire.Version
		if version < 0 {
			version = 0
		}
		if version > maxVersion {
			version = maxVersion
		}
		return &Report{Action: ActionActive, ObjectID: objectID, Version: version}, nil
	case ActionDownload:
		objectID := strings.TrimSpace(wire.ObjectID)
		if !objectIDPattern.MatchString(objectID) {
			return nil, badReport("页面下载请求缺少内容标识")
		}
		variantID := clipRunes(wire.VariantID, 128)
		if variantID == "" {
			return nil, badReport("页面下载请求缺少档位标识")
		}
		return &Report{Action: ActionDownload, ObjectID: objectID, VariantID: variantID}, nil
	case ActionDiagnostic:
		reason := clipRunes(wire.Reason, maxReasonRunes)
		if _, known := diagnosticReasons[reason]; !known {
			return nil, badReport("页面诊断原因不在登记的取值域内")
		}
		count := wire.Count
		if count < 0 {
			count = 0
		}
		if count > maxDiagnosticCount {
			count = maxDiagnosticCount
		}
		return &Report{Action: ActionDiagnostic, Reason: reason, Count: count}, nil
	default:
		return nil, badReport("页面上报类型无效")
	}
}

func parseCandidate(wire reportWire) (*Report, *ReportError) {
	objectID := strings.TrimSpace(wire.ObjectID)
	if !objectIDPattern.MatchString(objectID) {
		return nil, badReport("视频号内容身份无效")
	}
	if len(wire.Media) == 0 {
		return nil, badReport("视频号候选没有有效媒体")
	}
	if len(wire.Media) > maxMediaItems {
		return nil, badReport("视频号候选媒体数量超出上限")
	}
	media := make([]MediaSecret, 0, len(wire.Media))
	for _, raw := range wire.Media {
		item, err := parseMedia(raw)
		if err != nil {
			if strings.HasPrefix(err.Message, "解密键") {
				return nil, err
			}
			// 单条媒体的地址不可用：跳过它（与 bridge 侧「无效媒体不入表」一致），
			// 只要还有任意一条可用，候选照常登记。
			continue
		}
		media = append(media, item)
	}
	if len(media) == 0 {
		return nil, badReport("视频号候选没有可用的媒体地址")
	}
	return &Report{
		Action:    ActionCandidate,
		ObjectID:  objectID,
		Current:   wire.Current,
		Title:     clipRunes(wire.Title, maxTitleRunes),
		Author:    clipRunes(wire.Author, maxAuthorRunes),
		AuthorID:  clipRunes(wire.AuthorID, maxAuthorRunes),
		NonceID:   clipRunes(wire.NonceID, maxNonceRunes),
		CreatedAt: wire.CreatedAt,
		Media:     media,
	}, nil
}

func parseMedia(raw mediaWire) (MediaSecret, *ReportError) {
	baseURL := strings.TrimSpace(raw.URL)
	if err := validateMediaURL(baseURL); err != nil {
		return MediaSecret{}, badReport(err.Error())
	}
	urlToken := clipRunes(raw.URLToken, maxURLTokenRunes)
	if err := validateMediaURL(baseURL + urlToken); err != nil {
		return MediaSecret{}, badReport(err.Error())
	}
	decodeKey := strings.TrimSpace(clipRunes(raw.DecodeKey, maxDecodeKeyRunes))
	if decodeKey != "" {
		if !decodeKeyPattern.MatchString(decodeKey) {
			return MediaSecret{}, badReport("解密键格式无效")
		}
		if value, err := strconv.ParseUint(decodeKey, 0, 64); err == nil && value == 0 {
			decodeKey = ""
		}
	}
	durationMs := raw.DurationMs
	if durationMs <= 0 && raw.VideoPlayLen > 0 {
		durationMs = raw.VideoPlayLen * 1000
	}
	specs := make([]MediaSpec, 0, len(raw.Specs))
	for index, spec := range raw.Specs {
		if index >= maxSpecsPerMedia {
			break
		}
		name := clipRunes(spec.FileFormat, 64)
		if name == "" {
			continue
		}
		bitrate := spec.Bitrate
		if bitrate <= 0 {
			bitrate = spec.VideoBitrate
		}
		if bitrate <= 0 {
			bitrate = spec.BitRate
		}
		specs = append(specs, MediaSpec{
			Width:      nonNegative(spec.Width),
			Height:     nonNegative(spec.Height),
			DurationMs: nonNegative64(spec.DurationMs),
			FileFormat: name,
			Bitrate:    nonNegative64(bitrate),
		})
	}
	issued := make([]string, 0, len(raw.IssuedOriginalURLs))
	for index, candidate := range raw.IssuedOriginalURLs {
		if index >= maxIssuedOriginalURLs {
			break
		}
		trimmed := strings.TrimSpace(candidate)
		if trimmed == "" || validateMediaURL(trimmed) != nil {
			continue
		}
		issued = append(issued, trimmed)
	}
	return MediaSecret{
		URL:                baseURL,
		URLToken:           urlToken,
		IssuedOriginalURLs: issued,
		DecodeKey:          decodeKey,
		MediaType:          nonNegative(raw.MediaType),
		CoverURL:           optionalImageURL(raw.CoverURL),
		Specs:              specs,
		Width:              nonNegative(raw.Width),
		Height:             nonNegative(raw.Height),
		FileSize:           nonNegative64(raw.FileSize),
		DurationMs:         nonNegative64(durationMs),
	}, nil
}

// BuildCandidate 把一条已通过白名单的上报归一成 [Candidate]（[04 §5.3] 的 candidate 事件）。
//
// headers 是上报请求自带的会话头，逐项进 [MediaSecret.Headers]——它是**内存秘密**，
// 父进程不得落盘（B-721、B-722）。只取最小集：不复制 Cookie（页面会话 Cookie 不该
// 冒充 CDN 播放会话，B-304 的同类边界）。
func BuildCandidate(report *Report, headers map[string]string) (Candidate, error) {
	variants := make(map[string]Variant, len(report.Media)*2)
	media := make([]MediaSecret, 0, len(report.Media))
	durationMs := int64(0)
	for _, item := range report.Media {
		copied := item
		copied.Headers = headerSubset(headers)
		built, err := BuildVariants(report.ObjectID, copied)
		if err != nil {
			continue
		}
		for _, variant := range built {
			variants[variant.ID] = variant
		}
		if copied.DurationMs > durationMs {
			durationMs = copied.DurationMs
		}
		media = append(media, copied)
	}
	if len(variants) == 0 {
		return Candidate{}, errMediaUnusable
	}
	ordered := make([]Variant, 0, len(variants))
	for _, variant := range variants {
		ordered = append(ordered, variant)
	}
	SortVariants(ordered)
	return Candidate{
		ObjectID:   report.ObjectID,
		NonceID:    report.NonceID,
		Title:      report.Title,
		Author:     report.Author,
		AuthorID:   report.AuthorID,
		CreatedAt:  report.CreatedAt,
		DurationMs: durationMs,
		Variants:   ordered,
		Media:      media,
	}, nil
}

// headerSubset 只保留取字节确实需要的会话头（UA、Referer、Accept-Language）。
//
// 不含 Cookie / Authorization：它们属于页面会话，把页面 Cookie 用到媒体 CDN 上
// 既不符合来源边界（B-304），也让秘密面扩大到没有必要（B-722）。
func headerSubset(headers map[string]string) map[string]string {
	if len(headers) == 0 {
		return nil
	}
	subset := make(map[string]string, 3)
	for name, value := range headers {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
			continue
		}
		switch strings.ToLower(name) {
		case "user-agent", "referer", "accept-language":
			subset[canonicalHeader(name)] = clipRunes(trimmed, 4096)
		}
	}
	if len(subset) == 0 {
		return nil
	}
	return subset
}

// canonicalHeader 把名字整理成首字母大写形式（user-agent → User-Agent）。
func canonicalHeader(name string) string {
	parts := strings.Split(strings.ToLower(name), "-")
	for index, part := range parts {
		if part == "" {
			continue
		}
		parts[index] = strings.ToUpper(part[:1]) + part[1:]
	}
	return strings.Join(parts, "-")
}

func optionalImageURL(raw string) string {
	trimmed := strings.TrimSpace(clipRunes(raw, maxCoverURLRunes))
	if trimmed == "" {
		return ""
	}
	if err := validateMediaURL(trimmed); err != nil {
		return ""
	}
	return trimmed
}

func clipRunes(value string, limit int) string {
	trimmed := strings.TrimSpace(value)
	if limit <= 0 || len(trimmed) == 0 {
		return trimmed
	}
	runes := []rune(trimmed)
	if len(runes) <= limit {
		return trimmed
	}
	return strings.TrimSpace(string(runes[:limit]))
}

func nonNegative(value int) int {
	if value < 0 {
		return 0
	}
	return value
}

func nonNegative64(value int64) int64 {
	if value < 0 {
		return 0
	}
	return value
}

// PeekAction 只读出上报的 action（用于失败应答里回填 action）。
//
// 它不做任何校验：解析失败时返回空串，调用方照样要给出应答体（[06 §4.1]）。
func PeekAction(body []byte) string {
	var probe struct {
		Action string `json:"action"`
	}
	if err := json.Unmarshal(body, &probe); err != nil {
		return ""
	}
	return strings.TrimSpace(probe.Action)
}

// StatusForCode 把协议错误码映射成 HTTP 状态码（[06 §4.1]：失败一律非 2xx）。
func StatusForCode(code string) int {
	switch code {
	case CodeSessionMismatch:
		return 403
	case CodePayloadTooLarge:
		return 413
	case CodeCandidateUnavailable:
		return 404
	case CodePlanRejected:
		return 409
	case CodeDownloadTimeout:
		return 504
	case CodeBadRequest:
		return 400
	default:
		return 500
	}
}
