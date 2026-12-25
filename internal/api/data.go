package api

import (
	"net/url"
	"path"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/service"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// 本文件是**本包的请求体契约**：HTTP JSON 字段 → `service` 请求类型。
//
// 为什么单独成文件、而不是在 handler 里直接解析成 `service.*Request`：
//
//   - [04 §7] 的 `I1`（每端点的请求/响应 schema）正由文档侧回填。在文档定稿前
//     让传输格式直接绑定 Service 的字段名，会把"扩展发什么"与"Service 怎么存"
//     绑成同一个事实；分开之后，文档回填只需改这一个文件。
//   - 这里是唯一的**字段名落点**：扩展、文档、Service 三方的字段名在此对齐，
//     拼错一个字母只需要改一处。
//
// 字段取值域（容器、合并方式、media_kind 等）**不在本文件校验**：
// 它们是 [03 §3.3] 的业务枚举，判定与错误码归属 Service（[04 §1.2] 的 G5）。
//
// **schema 待回填对齐**：本文件的 JSON 字段名取自 [04 §2.3] 的端点用途、
// [03 §2.1] 的 `plans` 列与 [05 §3.1] 的入参表；`I1` 回填后以此处为对照点收敛。

// createPlanBody 是 `POST /api/plan` 的请求体。
//
// 布尔字段用**指针**是刻意的：`importToEagle` 缺省时必须是"未给"而不是 `false`，
// 否则调用方漏传字段与显式传 `false` 无法区分。区分它们不是为了业务判断，
// 而是为了在映射到 Service 时保留原始语义（[05 §3.1] 的两个布尔都有默认值 0，
// 由 Service 落实默认值）。
//
// **两套字段名并存是刻意的**（2026-10 实测暴露的缺口）：
//
//   - 不带 `json` 短名的 `Streams` / `RuntimeHeaders` / `ThumbnailURL` / `Route` /
//     `PageTitle` / `PageURL` / `BrowserDownloadMode` 是**扩展实际发送的形态**
//     （`extension/js/eagle-bridge.js` 的 `eagleBridgeCreatePlan`）：它按
//     [04 §2.5]/[04 §3.3.3] 的"页面 + 多条候选流"上报，一个候选可以是分离的
//     视频/音频/字幕轨。此前本结构体只认下面那组单地址字段，扩展的载荷
//     因此被解析成零值、以 `invalid_url` 被拒——实测：任务根本建不出来。
//   - 下面那组（`url` / `mediaKind` / `sourceTitle` …）是文档侧已登记的单地址形态，
//     继续接受，供桌面端自身与测试直接使用。
//
// 两组在 `toServiceRequest` 里归一：`resolveMediaKind` 之类的**取值域判定仍在
// Service**，本文件只做"字段名 → 语义"的搬运，外加把扩展的合并方式词表
// （`direct` / `local_streamcopy`）译成 [03 §3.3] 的枚举。翻译放在这里而不是
// Service，是因为 Service 的入参枚举是规范定的，不应为了迁就扩展新增取值。
type createPlanBody struct {
	// URL 是媒体地址或页面地址，按 mediaKind 解释（[05 §3.1]）。
	URL string `json:"url"`

	// SourceURL 是来源页面地址（扩展上报的页面 URL）。
	//
	// 它对应 [05 §3.1] 的 `PageURL`，而不是 `URL`：`service.CreatePlanRequest`
	// 用 `PageURL` 承载"可落库的归一化页面地址"（[03 §2.1]），
	// 用 `URL` 承载只进内存的媒体地址（[03 §6]、B-722）。
	// 把两者混为一谈会让签名 URL 有机会落库。
	SourceURL string `json:"sourceUrl"`

	// PageURL 是扩展形态的来源页面地址（`pageUrl`）。
	//
	// 与 `sourceUrl` 并存是刻意的：两个字段名在 [04 §2.3] 与扩展实现里各出现一次，
	// 谁先被文档收敛由 `I1` 决定。优先级见 `effectiveSourceURL`。
	PageURL string

	// PageTitle 是扩展形态的页面标题（`pageTitle`），与 `sourceTitle` 同义。
	PageTitle string

	// MediaKind 取 [03 §3.3] 的 `direct` / `hls` / `dash` / `page` / `wechat` / `browser`。
	MediaKind string `json:"mediaKind"`

	// SourceTitle 是页面标题（[03 §2.1]），可选。
	SourceTitle string `json:"sourceTitle"`

	// OutputName / OutputContainer / MergeMode 是 [05 §3.1] 的三个必填项。
	//
	// `mergeMode` 在扩展形态里是 `direct` / `local_streamcopy`：**词表不同**，
	// 由 `effectiveMergeMode` 翻译（详见那里的说明）。
	OutputName      string `json:"outputName"`
	OutputContainer string `json:"outputContainer"`
	MergeMode       string `json:"mergeMode"`

	// QualityLabel 是画质档位，可选（视频号专用）。
	QualityLabel string `json:"qualityLabel"`

	// ImportToEagle / DeleteAfterImport 见上方关于指针的说明。
	ImportToEagle     *bool `json:"importToEagle"`
	DeleteAfterImport *bool `json:"deleteAfterImport"`

	// ThumbnailURL 是封面地址（[04 §3.3.3]）。
	//
	// 它**不进下载计划**：封面只用于来源展示，`plans` 表没有这一列（[03 §2.1]）。
	// 保留字段是为了让扩展的载荷能被完整解析——未知字段本来也会被忽略（见
	// `decodeJSON` 的"未知字段容忍"），显式写出则是让"扩展发过它"这件事在
	// 契约文件里看得见，避免下一轮又把它当成缺失。
	ThumbnailURL string

	// Route 是扩展声明的下载路线（`desktop` / `browser`）。
	//
	// 与 `browserDownloadMode` 语义重叠（[04 §2.5]）：路线最终由 Service 按
	// `mediaKind = browser` 判定，本字段只用于诊断，不参与建计划。
	Route string

	// BrowserDownloadMode 是"浏览器下载模式"开关（[04 §2.5]、B-220/B-221）。
	//
	// 它**不是** `mediaKind` 的同义词：模式在创建计划时决定并写入记录，
	// 由 Service 的 `resolveMediaKind` 落实（[04 §2.5]），本包不自己换算。
	BrowserDownloadMode bool

	// Streams 是候选媒体流（[04 §3.3.3]）。空/nil 表示"由下载引擎自行解析"
	// （[05 §3.1] 的 tracks 语义）。
	Streams []createPlanStream

	// RuntimeHeaders 是扩展采集到的会话上下文（Cookie / Authorization 等），
	// **仅内存**（[05 §3.1]、B-303）。空对象成员（扩展对缺失字段发 `undefined`，
	// 序列化后键消失）按"没给"处理。
	RuntimeHeaders []createPlanRuntimeHeaders

	// Headers 是平铺形态的会话头，供桌面端自身与测试直接使用。
	Headers map[string]string

	// TabID 是采集到媒体的标签页 ID（扩展形态）。
	//
	// **刻意不映射进 Service**：`tabId` 是浏览器侧的一次性句柄，
	// 桌面端不用它做任何判定（浏览器下载模式靠 [04 §2.5] 的中转会话）。
	// 解析出来是为了日志里能对上"哪一次点击"，但不落库、不进计划。
	TabID *int
}

// createPlanStream 是扩展上报的一条候选流（[04 §3.3.3] 的 `streams[]`）。
//
// 字段名与扩展实现一一对应（`eagleBridgePublicStream`）。**没有 `json` 短名**
// 是刻意的：与 `service.StreamTrack` 的同名字段（`track` / `kind`）区分开，
// 避免"扩展的 role 被当成 Service 的 track"这类静默错配。
type createPlanStream struct {
	// ClientIndex 是扩展侧的流序号，用于保持轨道顺序（扩展的 `clientIndex`）。
	ClientIndex *int
	// URL 是媒体地址（只在内存）。
	URL string
	// Role 是扩展的轨道角色：`video` / `audio` / `subtitle` / `main`。
	Role string
	// Name 是扩展建议的文件名（落库用 outputName，单轨时不看它）。
	Name string
	// Extension 是该流的容器扩展名（`mp4` / `m4a` / `vtt` …）。
	Extension string
	// MimeType 是声明的内容类型，用于区分 HLS/DASH 清单。
	MimeType string
	// Label / Quality 是可读质量标签。
	Label   string
	Quality string
	// Size 是**已声明**的字节数（0 或缺失表示未声明）。
	Size int64
	// DRM 表示该流受 DRM 保护。
	//
	// 扩展在建计划前已按 B-7xx 拒绝 DRM 流；本包**不**据此新增拒绝分支——
	// 若它漏过来，落库的 `stream_plan` 里只有轨道描述（`store.validateStreamPlan`
	// 机械校验），不会把 DRM 信息变成任何可用能力。
	DRM bool
}

// createPlanRuntimeHeaders 是扩展形态的一组会话头。
//
// 与 `service.CreatePlanRequest.Headers`（`map[string]string`）不同：扩展用
// 固定键的对象数组承载"每条流一组头"。映射时合并成一张表（见 `mergeHeaders`）——
// Service 与下载引擎的凭据边界是"每个计划一组头"（[05 §4.2]）。
type createPlanRuntimeHeaders struct {
	Referer       string `json:"referer"`
	Origin        string `json:"origin"`
	UserAgent     string `json:"user-agent"`
	Authorization string `json:"authorization"`
	Cookie        string `json:"cookie"`

	// Extra 是这组会话头**之外**的补充头（键为小写头名，值原样透传）。
	//
	// 扩展承诺它**不含**上面五个固定头；服务端不靠这个承诺：同名键一律忽略
	// （见 [fixedRuntimeHeaderKeys] 与 `effectiveHeaders`）。它与固定头同属
	// 会话上下文，**仅内存**、不落盘、不进日志（B-303 / B-722）。
	Extra map[string]string `json:"extra,omitempty"`
}

// toServiceRequest 把传输结构映射成 Service 的创建入参。
//
// 只做字段搬运，**不做任何取舍**：
//
//   - 不校验取值域（容器、合并方式、media_kind）——那是 [05 §3.2] 的创建期校验；
//   - 不因为 `deleteAfterImport` 为真而自动把 `importToEagle` 置真
//     （[05 §3.1] 的"`import_to_eagle = 0` 时 `delete_after_import` 必须为 0"
//     属业务校验，归 Service 返回 `invalid_*` 码）；
//   - 不预检地址是不是本机/内网（[05 §3.2] 的 `blocked_local_target` 归 Service）。
//
// URL / PageURL 的分工见字段注释：`url` → 内存中的媒体地址，
// `sourceUrl` → 可落库的来源页面地址。
func (b createPlanBody) toServiceRequest() service.CreatePlanRequest {
	container := b.effectiveContainer()
	req := service.CreatePlanRequest{
		URL:             b.effectiveURL(),
		PageURL:         b.effectiveSourceURL(),
		MediaKind:       b.effectiveMediaKind(),
		SourceTitle:     b.effectiveTitle(),
		OutputName:      withContainerExtension(b.effectiveOutputName(), container),
		OutputContainer: container,
		MergeMode:       b.effectiveMergeMode(),
		QualityLabel:    b.QualityLabel,
		Tracks:          b.effectiveTracks(),
		Headers:         b.effectiveHeaders(),
	}
	if b.ImportToEagle != nil {
		req.ImportToEagle = *b.ImportToEagle
	}
	if b.DeleteAfterImport != nil {
		req.DeleteAfterImport = *b.DeleteAfterImport
	}
	return req
}

// effectiveContainer 决定交付容器。
//
// 扩展默认发 `mp4`（界面上的默认交付格式），但"只选了一条音频流"时计划容器
// 必须跟着流走：拿 mp4 去校验一条 mp3 流会得到 `output_no_video`
// （实测新片场背景音乐候选：下载成功 82,591 字节却校验失败），产物扩展名也会错。
// 多条流（音视频合并、字幕）保持扩展给的计划容器——那是合并产物的格式。
func (b createPlanBody) effectiveContainer() string {
	container := strings.TrimSpace(b.OutputContainer)
	tracks := b.effectiveTracks()
	if len(tracks) == 1 && tracks[0].Kind == "audio" {
		if audioContainer := strings.TrimSpace(tracks[0].Container); audioContainer != "" {
			return audioContainer
		}
	}
	return container
}

// withContainerExtension 让输出名与最终容器一致：名字带别的**媒体**后缀时换掉，
// 没有后缀时**保持原样**（补后缀是下载层的 `ensureOutputExtension` 的职责，
// 建计划阶段补会改变"扩展给了什么就是什么"的透传语义），非媒体后缀
// （用户特意起的名字）不动。
func withContainerExtension(name, container string) string {
	name = strings.TrimSpace(name)
	container = strings.TrimSpace(container)
	if name == "" || container == "" {
		return name
	}
	extension := strings.TrimPrefix(strings.ToLower(path.Ext(name)), ".")
	if extension == "" || extension == container {
		return name
	}
	if !mediaExtension(extension) {
		return name
	}
	return name[:len(name)-len(extension)-1] + "." + container
}

// mediaExtension 报告扩展名是不是媒体/容器后缀（决定输出名能否被替换）。
func mediaExtension(extension string) bool {
	switch extension {
	case "mp4", "mkv", "webm", "m4a", "mp3", "ts", "mov", "aac", "flac", "ogg", "opus", "wav", "m3u8", "mpd":
		return true
	default:
		return false
	}
}

// effectiveURL 取媒体地址：单地址形态优先用 `url`（文档已登记的名字），
// 扩展形态（只有 `streams`）退到首条有地址的流，再退到页面地址
// ——后者让 `mediaKind = page` 的"按页面解析"仍然成立（[05 §3.1]）。
func (b createPlanBody) effectiveURL() string {
	if url := strings.TrimSpace(b.URL); url != "" {
		return url
	}
	if streamURL := strings.TrimSpace(b.firstStreamURL()); streamURL != "" {
		return streamURL
	}
	return strings.TrimSpace(b.effectiveSourceURL())
}

// firstStreamURL 返回首条带地址的流；没有则返回空串。
func (b createPlanBody) firstStreamURL() string {
	for _, stream := range b.Streams {
		if url := strings.TrimSpace(stream.URL); url != "" {
			return url
		}
	}
	return ""
}

// effectiveSourceURL 取可落库的来源页面地址。
//
// 优先级：`sourceUrl`（文档名）→ `pageUrl`（扩展名）。两者都不给时返回空串，
// 由 `service.sourceURLForStorage` 按媒体地址归一化（[03 §4.1]）。
func (b createPlanBody) effectiveSourceURL() string {
	if url := strings.TrimSpace(b.SourceURL); url != "" {
		return url
	}
	return strings.TrimSpace(b.PageURL)
}

// effectiveTitle 取页面标题：`sourceTitle`（文档名）优先，退到 `pageTitle`（扩展名）。
func (b createPlanBody) effectiveTitle() string {
	if title := strings.TrimSpace(b.SourceTitle); title != "" {
		return title
	}
	return strings.TrimSpace(b.PageTitle)
}

// effectiveMediaKind 取媒体类型：显式给了就用（取值域由 Service 判定），
// 扩展形态（只有 `streams`）按流的形态推断，都不像则回落到 `direct`
// ——直链是"给个地址就能下"的默认语义（[03 §3.3]），空值会让 Service
// 的 `resolveMediaKind` 无从判断。
func (b createPlanBody) effectiveMediaKind() string {
	if kind := strings.TrimSpace(b.MediaKind); kind != "" {
		return kind
	}
	if len(b.Streams) == 0 {
		// 单地址形态且没声明类型：不猜，交给 Service（它会按地址形状判定）。
		return ""
	}
	for _, stream := range b.Streams {
		mime := strings.ToLower(strings.TrimSpace(stream.MimeType))
		switch {
		case strings.Contains(mime, "mpegurl"), strings.Contains(mime, "m3u8"):
			return store.PlanMediaHLS
		case strings.Contains(mime, "dash"):
			return store.PlanMediaDASH
		}
		if url := strings.ToLower(strings.TrimSpace(stream.URL)); strings.Contains(url, ".m3u8") {
			return store.PlanMediaHLS
		}
		if url := strings.ToLower(strings.TrimSpace(stream.URL)); strings.Contains(url, ".mpd") {
			return store.PlanMediaDASH
		}
	}
	return store.PlanMediaDirect
}

// effectiveOutputName 取输出名：显式优先，退到扩展的 `outputName`
// （`eagleBridgeCreatePlan` 已经算好它，见该函数的 `payload.outputName`）。
// 仍为空时由 Service 的 `sanitizeOutputName` 兜底。
func (b createPlanBody) effectiveOutputName() string {
	name := strings.TrimSpace(b.OutputName)
	if name != "" {
		return name
	}
	if len(b.Streams) > 0 {
		return strings.TrimSpace(b.Streams[0].Name)
	}
	return ""
}

// effectiveMergeMode 把**两套词表**翻译成 [03 §3.3] 的枚举。
//
// 扩展的词表是"用什么方式拿到字节"：`direct`（直接取流）与
// `local_streamcopy`（本地流复制合并）。规范枚举是"产物形态"：
// `single` / `av` / `subtitles`。翻译依据是**轨道数**而不是扩展的词：
//
//	≥2 条轨道 → `av`（多轨合并；只有 `av` 允许两条以上轨道，见
//	             `service.validateTracks`——`single` 会把多余轨道丢掉）；
//	仅字幕    → `subtitles`；
//	其余      → `single`（单轨）。
//
// 为什么不信扩展的词：`single` 与 `av` 的区别决定引擎走哪条路径
// （`internal/download/downloader.go` 的 `len(req.Tracks) >= 2` 分支），
// 而扩展并不知道服务端的枚举，硬译会得到一个"轨道给了却被忽略"的静默错误。
func (b createPlanBody) effectiveMergeMode() string {
	mode := strings.TrimSpace(b.MergeMode)
	if len(b.Streams) == 0 {
		// 单地址形态：只做词表同义翻译，轨道判定交给 Service（Tracks 为空）。
		switch mode {
		case "direct":
			return store.PlanMergeSingle
		default:
			return mode
		}
	}
	switch {
	case len(b.Streams) >= 2:
		return store.PlanMergeAV
	case b.onlySubtitleTrack():
		return store.PlanMergeSubtitles
	default:
		return store.PlanMergeSingle
	}
}

// onlySubtitleTrack 报告"唯一的轨道是字幕"。
func (b createPlanBody) onlySubtitleTrack() bool {
	return len(b.Streams) == 1 && strings.EqualFold(strings.TrimSpace(b.Streams[0].Role), "subtitle")
}

// effectiveTracks 把扩展的候选流映射成 [03 §2.1.1] 的轨道描述。
//
// **没有 URL 的流被跳过**（轨道描述里没有地址也行，但一条"连地址都没有"的流
// 无法下载，留着只会让 `validateTracks` 的轨道数与实际可取回的轨数不一致）。
//
// `Track` 取值域是 [03 §2.1.1] 的 `main` / `video` / `audio` / `subtitle`：
//   - 单条流 → `main`（[03 §2.1.1] 的单轨形态）；
//   - 多条流 → `video` / `audio` / `subtitle`，字幕轨**独立成轨**（不再沿用
//     `audio`）：[04 §2.5] 的中转会话键是 `planId + track`，与音频同名会撞车。
//     库里已有的旧计划（`track = audio` + `kind = subtitle`）仍按 `Kind` 识别
//     为字幕轨（见 `internal/media` 的 `isSubtitleTrack`），旧数据不失效。
//
// 顺序按扩展给出的 `clientIndex` 稳定排序，保证"同样的选择两次提交得到同样的
// `stream_plan`"（[03 §5] 的可复现要求）。
func (b createPlanBody) effectiveTracks() []service.StreamTrack {
	if len(b.Streams) == 0 {
		return nil
	}
	streams := b.sortedStreams()
	tracks := make([]service.StreamTrack, 0, len(streams))
	multi := len(streams) > 1
	for index, stream := range streams {
		url := strings.TrimSpace(stream.URL)
		if url == "" {
			continue
		}
		kind := streamKind(stream)
		tracks = append(tracks, service.StreamTrack{
			Track:     trackRole(kind, multi),
			Kind:      kind,
			Quality:   firstNonEmpty(stream.Quality, stream.Label),
			Container: normalizeContainer(stream.Extension),
			URL:       url,
			Index:     index,
			Bytes:     stream.Size,
		})
	}
	if len(tracks) == 0 {
		// 所有流都没有地址：返回空切片而不是 nil，让 Service 报
		// `missing_media`（"声明了流但没一条能用"），而不是静默退化成
		// "交给引擎自行解析"（[05 §3.1] 的两种语义刻意不同）。
		return []service.StreamTrack{}
	}
	return tracks
}

// sortedStreams 按 `clientIndex` 升序返回流；缺失序号按原顺序排在前面。
func (b createPlanBody) sortedStreams() []createPlanStream {
	streams := make([]createPlanStream, len(b.Streams))
	copy(streams, b.Streams)
	// 插入排序：候选数量是个位数（UI 一次最多勾几条），不需要更复杂的算法，
	// 而稳定的插入排序让"序号缺失时保持原有顺序"成为显然的结论。
	for i := 1; i < len(streams); i++ {
		current := streams[i]
		j := i - 1
		for j >= 0 && streamIndex(streams[j]) > streamIndex(current) {
			streams[j+1] = streams[j]
			j--
		}
		streams[j+1] = current
	}
	return streams
}

// streamIndex 取流的排序键：没有 `clientIndex` 时给一个**小于任何显式序号**的值，
// 让未标号的流保持在前（插入排序稳定，因此它们的相对顺序不变）。
func streamIndex(stream createPlanStream) int {
	if stream.ClientIndex != nil {
		return *stream.ClientIndex
	}
	return -1
}

// streamKind 把扩展的 `role` 归一成 [03 §2.1.1] 的 `Kind`（`video` / `audio` / `subtitle`）。
func streamKind(stream createPlanStream) string {
	switch strings.ToLower(strings.TrimSpace(stream.Role)) {
	case "audio":
		return "audio"
	case "subtitle":
		return "subtitle"
	default:
		return "video"
	}
}

// trackRole 把 `Kind` 映射成 [03 §2.1.1] 的 `Track` 取值域：
// 单流 → `main`；多流 → `video` / `audio` / `subtitle`。
//
// 多流计划里字幕**必须**是独立轨道：它与音频共用 `audio` 这个名字时，
// [04 §2.5] 的中转会话键 `planId + track` 会撞车——字幕要么被音频覆盖，
// 要么被当成"已复用的同一条轨"丢掉。
func trackRole(kind string, multi bool) string {
	if !multi {
		return "main"
	}
	switch kind {
	case "audio":
		return "audio"
	case "subtitle":
		return "subtitle"
	default:
		return "video"
	}
}

// normalizeContainer 把流的扩展名归一成 [03 §3.3] 的容器取值域。
//
// 只做**别名**翻译（`m4v` → `mp4`、`mov` → `mp4`、`weba` → `webm`），
// 不做"猜一个合法值"：猜出来的容器会让 `output_container` 与实际产物不符。
// 不认识的值原样返回，由 Service 判 `invalid_container`（G5：取值域判定归业务层）。
func normalizeContainer(extension string) string {
	cleaned := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(extension, ".")))
	switch cleaned {
	case "m4v", "mov":
		return store.PlanContainerMP4
	case "weba":
		return store.PlanContainerWebM
	default:
		return cleaned
	}
}

// fixedRuntimeHeaderKeys 是 `runtimeHeaders[]` 的五个固定头名（小写）。
//
// `extra` 里出现其中任何一个都**忽略**：固定字段优先（[04 §2.3.2]），
// 凭据头（Cookie / Authorization）更不允许被补充头悄悄改写。
var fixedRuntimeHeaderKeys = map[string]bool{
	"referer":       true,
	"origin":        true,
	"user-agent":    true,
	"authorization": true,
	"cookie":        true,
}

// effectiveHeaders 合并两处会话头：平铺的 `headers` 与扩展形态的
// `runtimeHeaders[]`（后者先铺，前者覆盖——显式平铺形态优先）。
//
// 合并而不是"取第一条"：扩展对每条流各带一组头，而 Service 的凭据边界是
// **每个计划一组**（[05 §4.2]）。键名统一小写，与 `eagleBridgePrivateHeaders`
// 的放行名单一致；空值不写入，避免用空串覆盖掉可用的值。
//
// `runtimeHeaders[].extra` 的补充头先铺、固定头后写，并且同名键直接忽略
// （[fixedRuntimeHeaderKeys]）。补充头**不**为了塞进预算而被丢弃或截断：
// 6 KB 预算与 `headers_too_large` 仍由下游按 [05 §4.2] 判定。
func (b createPlanBody) effectiveHeaders() map[string]string {
	merged := make(map[string]string, len(b.Headers)+len(b.RuntimeHeaders)+1)
	for _, runtime := range b.RuntimeHeaders {
		for key, value := range runtime.Extra {
			name := strings.ToLower(strings.TrimSpace(key))
			if name == "" || fixedRuntimeHeaderKeys[name] {
				continue
			}
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				merged[name] = trimmed
			}
		}
		for key, value := range map[string]string{
			"referer":       runtime.Referer,
			"origin":        runtime.Origin,
			"user-agent":    runtime.UserAgent,
			"authorization": runtime.Authorization,
			"cookie":        runtime.Cookie,
		} {
			if trimmed := strings.TrimSpace(value); trimmed != "" {
				merged[key] = trimmed
			}
		}
	}
	for key, value := range b.Headers {
		trimmed := strings.TrimSpace(value)
		if trimmed == "" {
			continue
		}
		merged[strings.ToLower(strings.TrimSpace(key))] = trimmed
	}
	// Referer 兜底：普通视频站的 CDN 用 Referer 判防盗链，缺了它只会拿到
	// HTTP 403（实测新片场直链如此，且该站连 yt-dlp 与普通 HTTP 客户端都
	// 拒绝，只有真实浏览器能过）。扩展没给 referer 时按浏览器的默认策略补：
	// 同主机的媒体给完整页面地址，跨主机只给 origin —— 等价于
	// `strict-origin-when-cross-origin`，也不把页面路径泄露给第三方 CDN。
	if merged["referer"] == "" {
		if referer := b.defaultReferer(); referer != "" {
			merged["referer"] = referer
		}
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

// defaultReferer 给出直链请求应带的 Referer；取不到来源页地址时返回空串
// （此时不补头，避免把无关的 url 当成页面地址）。
func (b createPlanBody) defaultReferer() string {
	page := b.effectiveSourceURL()
	if page == "" {
		return ""
	}
	parsed, err := url.Parse(page)
	if err != nil || parsed.Host == "" {
		return ""
	}
	media := b.effectiveURL()
	if media == "" {
		return page
	}
	mediaParsed, err := url.Parse(media)
	if err != nil || mediaParsed.Host == "" || strings.EqualFold(mediaParsed.Host, parsed.Host) {
		return page
	}
	return parsed.Scheme + "://" + parsed.Host + "/"
}

// firstNonEmpty 返回首个非空字符串，供可读回退（质量标签等）。
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
