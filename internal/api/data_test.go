package api

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// 本文件是**传输层契约**的回归测试（[04 §7] 的 `I1` 回填前的事实依据）。
//
// 为什么必须有它：扩展实际发送的字段名与文档侧登记的那组单地址字段**曾经不一致**，
// 而 `decodeJSON` 刻意容忍未知字段（见 routes.go），于是扩展的载荷被解析成零值、
// 以 `invalid_url` 被拒 —— 端到端链路静默断掉，单元测试全绿也发现不了。
// 这里的用例直接烤进"扩展发什么"，任何一次字段名漂移都会立刻失败。

// extensionPlanPayload 是 `extension/js/eagle-bridge.js` 的
// `eagleBridgeCreatePlan` 构造出的**真实载荷**（字段与层级一比一，值取自
// 一次真实的 bilibili 视频页采集：一条 video 流 + 一条 audio 流）。
//
// 它是本文件的对照点：改扩展的组包就必须改这里，反之亦然。
const extensionPlanPayload = `{
	"pageUrl": "https://www.bilibili.com/video/BV1xx411c7mD",
	"pageTitle": "【测试】视频标题",
	"thumbnailUrl": "https://i0.hdslb.com/bfs/archive/cover.jpg",
	"outputName": "【测试】视频标题",
	"outputContainer": "mkv",
	"mergeMode": "local_streamcopy",
	"route": "desktop",
	"importToEagle": true,
	"deleteAfterImport": false,
	"tabId": 42,
	"browserDownloadMode": false,
	"streams": [
		{
			"clientIndex": 0,
			"url": "https://upos-sz-mirrorcos.bilivideo.com/video.m4s",
			"role": "video",
			"name": "video.mp4",
			"extension": "mp4",
			"mimeType": "video/mp4",
			"size": 12345678,
			"width": 1920,
			"height": 1080,
			"duration": 120.5,
			"codec": "avc1.640028",
			"language": "",
			"label": "1080P",
			"resolver": "",
			"preferredQuality": "",
			"drm": false
		},
		{
			"clientIndex": 1,
			"url": "https://upos-sz-mirrorcos.bilivideo.com/audio.m4s",
			"role": "audio",
			"name": "audio.m4a",
			"extension": "m4a",
			"mimeType": "audio/mp4",
			"size": 2345678,
			"drm": false
		}
	],
	"runtimeHeaders": [
		{ "referer": "https://www.bilibili.com/", "origin": "https://www.bilibili.com", "user-agent": "Mozilla/5.0", "authorization": "", "cookie": "SESSDATA=abc" },
		{ "referer": "https://www.bilibili.com/", "user-agent": "Mozilla/5.0", "cookie": "SESSDATA=abc" }
	]
}`

// decodePlanBody 解析一份请求体，失败即测试失败。
func decodePlanBody(t *testing.T, payload string) createPlanBody {
	t.Helper()
	var body createPlanBody
	if err := json.Unmarshal([]byte(payload), &body); err != nil {
		t.Fatalf("扩展载荷必须能被解析：%v", err)
	}
	return body
}

// TestCreatePlanBody_ExtensionPayloadIsAccepted：扩展的真实载荷必须映射出一个
// **完整可用**的创建请求 —— 地址、来源、媒体类型、合并方式、轨道、凭据都不缺。
//
// 这是修复"网页上点下载没有反应"的那个契约缺口的回归位。
func TestCreatePlanBody_ExtensionPayloadIsAccepted(t *testing.T) {
	body := decodePlanBody(t, extensionPlanPayload)
	req := body.toServiceRequest()

	if req.URL != "https://upos-sz-mirrorcos.bilivideo.com/video.m4s" {
		t.Errorf("URL 必须取首条流的地址（扩展不送 url 字段），实际 %q", req.URL)
	}
	if req.PageURL != "https://www.bilibili.com/video/BV1xx411c7mD" {
		t.Errorf("PageURL 必须取 pageUrl，实际 %q", req.PageURL)
	}
	if req.SourceTitle != "【测试】视频标题" {
		t.Errorf("SourceTitle 必须取 pageTitle，实际 %q", req.SourceTitle)
	}
	if req.OutputName != "【测试】视频标题" {
		t.Errorf("OutputName 必须取扩展算好的 outputName，实际 %q", req.OutputName)
	}
	if req.OutputContainer != "mkv" {
		t.Errorf("OutputContainer 必须原样透传，实际 %q", req.OutputContainer)
	}
	// 两轨 → `av`：只有 `av` 允许两条以上轨道（[05 §3.1]、service.validateTracks）。
	if req.MergeMode != store.PlanMergeAV {
		t.Errorf("两轨的合并方式必须是 %q，实际 %q", store.PlanMergeAV, req.MergeMode)
	}
	if req.MediaKind != store.PlanMediaDirect {
		t.Errorf("两段 MP4 分片应判为 %q，实际 %q", store.PlanMediaDirect, req.MediaKind)
	}
	if len(req.Tracks) != 2 {
		t.Fatalf("必须映射出两条轨道，实际 %d", len(req.Tracks))
	}
	video, audio := req.Tracks[0], req.Tracks[1]
	if video.Track != "video" || video.Kind != "video" {
		t.Errorf("第 1 轨应为 video/video，实际 %s/%s", video.Track, video.Kind)
	}
	if video.URL != req.URL {
		t.Errorf("轨道必须带地址（只在内存，B-722），实际 %q", video.URL)
	}
	if video.Quality != "1080P" {
		t.Errorf("轨道质量标签应取 label，实际 %q", video.Quality)
	}
	if video.Bytes != 12345678 {
		t.Errorf("轨道字节数应取 size，实际 %d", video.Bytes)
	}
	if video.Index != 0 || audio.Index != 1 {
		t.Errorf("轨道序号应按 clientIndex 排序，实际 %d/%d", video.Index, audio.Index)
	}
	if audio.Track != "audio" || audio.Kind != "audio" {
		t.Errorf("第 2 轨应为 audio/audio，实际 %s/%s", audio.Track, audio.Kind)
	}
	// 会话凭据：合并多组（Service 的边界是"每个计划一组头"，[05 §4.2]）。
	if req.Headers["cookie"] != "SESSDATA=abc" {
		t.Errorf("必须带上 cookie（仅内存），实际 %q", req.Headers["cookie"])
	}
	if req.Headers["user-agent"] != "Mozilla/5.0" {
		t.Errorf("必须带上 user-agent，实际 %q", req.Headers["user-agent"])
	}
	if _, ok := req.Headers["authorization"]; ok {
		t.Error("空字符串的会话头不得写入（否则会用空值覆盖可用的值）")
	}
}

// TestCreatePlanBody_SingleStreamIsSingleMerge：单条流必须是 `single`
// 与 `main` 轨道 —— 多轨语义会让引擎去找第二条流（[05 §4] 的 P3 分支）。
func TestCreatePlanBody_SingleStreamIsSingleMerge(t *testing.T) {
	body := decodePlanBody(t, `{
		"pageUrl": "https://vimeo.com/12345",
		"pageTitle": "Vimeo 视频",
		"outputName": "vimeo",
		"outputContainer": "mp4",
		"mergeMode": "direct",
		"streams": [{ "url": "https://cdn.example.com/a.mp4", "role": "video", "extension": "mp4", "mimeType": "video/mp4" }]
	}`)
	req := body.toServiceRequest()

	if req.MergeMode != store.PlanMergeSingle {
		t.Errorf("单轨必须是 %q（扩展的 `direct` 两个词表不同），实际 %q", store.PlanMergeSingle, req.MergeMode)
	}
	if len(req.Tracks) != 1 || req.Tracks[0].Track != "main" {
		t.Fatalf("单轨的 Track 必须是 main，实际 %+v", req.Tracks)
	}
	if req.MergeMode == "direct" {
		t.Error("扩展词表不得直接漏进 Service（Service 只认 single/av/subtitles）")
	}
}

// TestCreatePlanBody_OnlySubtitleBecomesSubtitleMerge：唯一的轨道是字幕时，
// 合并方式是 `subtitles`（[03 §3.3]）。
func TestCreatePlanBody_OnlySubtitleBecomesSubtitleMerge(t *testing.T) {
	body := decodePlanBody(t, `{
		"pageUrl": "https://www.youtube.com/watch?v=x",
		"outputContainer": "mkv",
		"mergeMode": "local_streamcopy",
		"streams": [{ "url": "https://cdn.example.com/sub.vtt", "role": "subtitle", "extension": "vtt", "mimeType": "text/vtt" }]
	}`)
	req := body.toServiceRequest()

	if req.MergeMode != store.PlanMergeSubtitles {
		t.Errorf("纯字幕轨的合并方式应为 %q，实际 %q", store.PlanMergeSubtitles, req.MergeMode)
	}
	if len(req.Tracks) != 1 || req.Tracks[0].Kind != "subtitle" {
		t.Fatalf("轨道类型应为 subtitle，实际 %+v", req.Tracks)
	}
	// 字幕容器走 [03 §3.3] 的取值域之外（vtt 不在枚举里）时由 Service 报
	// `invalid_container` —— 本层只做别名翻译，不猜值。
	if req.Tracks[0].Container != "vtt" {
		t.Errorf("容器别名翻译后应保持 vtt，实际 %q", req.Tracks[0].Container)
	}
}

// TestCreatePlanBody_HLSStreamInfersMediaKind：MIME 或地址后缀表明是清单时，
// mediaKind 必须是 `hls` / `dash` —— 判成 `direct` 会把 m3u8 当二进制文件下载。
func TestCreatePlanBody_HLSStreamInfersMediaKind(t *testing.T) {
	cases := []struct {
		name     string
		payload  string
		wantKind string
	}{
		{
			name:     "m3u8 后缀",
			payload:  `{"streams":[{"url":"https://cdn.example.com/master.m3u8","role":"video"}]}`,
			wantKind: store.PlanMediaHLS,
		},
		{
			name:     "application/vnd.apple.mpegurl",
			payload:  `{"streams":[{"url":"https://cdn.example.com/play","role":"video","mimeType":"application/vnd.apple.mpegurl"}]}`,
			wantKind: store.PlanMediaHLS,
		},
		{
			name:     "mpd 后缀",
			payload:  `{"streams":[{"url":"https://cdn.example.com/manifest.mpd","role":"video"}]}`,
			wantKind: store.PlanMediaDASH,
		},
		{
			name:     "普通 mp4",
			payload:  `{"streams":[{"url":"https://cdn.example.com/a.mp4","role":"video"}]}`,
			wantKind: store.PlanMediaDirect,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decodePlanBody(t, tc.payload).toServiceRequest().MediaKind
			if got != tc.wantKind {
				t.Fatalf("mediaKind 应为 %q，实际 %q", tc.wantKind, got)
			}
		})
	}
}

// TestCreatePlanBody_DocumentedSingleAddressFormStillWorks：文档侧已登记的单地址
// 形态必须继续可用（桌面端自身与既有测试都走它）。
func TestCreatePlanBody_DocumentedSingleAddressFormStillWorks(t *testing.T) {
	body := decodePlanBody(t, `{
		"url": "https://vjs.zencdn.net/v/oceans.mp4",
		"sourceUrl": "https://example.com/page",
		"mediaKind": "direct",
		"sourceTitle": "示例",
		"outputName": "oceans",
		"outputContainer": "mp4",
		"mergeMode": "single"
	}`)
	req := body.toServiceRequest()

	if req.URL != "https://vjs.zencdn.net/v/oceans.mp4" {
		t.Errorf("单地址形态的 url 必须原样使用，实际 %q", req.URL)
	}
	if req.PageURL != "https://example.com/page" {
		t.Errorf("sourceUrl 必须映射成 PageURL，实际 %q", req.PageURL)
	}
	if req.SourceTitle != "示例" {
		t.Errorf("sourceTitle 必须优先于 pageTitle，实际 %q", req.SourceTitle)
	}
	if req.MergeMode != "single" {
		t.Errorf("单地址形态的 mergeMode 必须原样透传，实际 %q", req.MergeMode)
	}
	if req.Tracks != nil {
		t.Errorf("单地址形态不得凭空造轨道（nil 表示交给引擎解析），实际 %+v", req.Tracks)
	}
}

// TestCreatePlanBody_ExplicitFieldsWinOverExtensionAliases：两套字段同时给时，
// 文档侧的名字优先 —— 否则扩展的别名会静默覆盖显式声明。
func TestCreatePlanBody_ExplicitFieldsWinOverExtensionAliases(t *testing.T) {
	body := decodePlanBody(t, `{
		"url": "https://a.example.com/explicit.mp4",
		"pageUrl": "https://b.example.com/page",
		"sourceUrl": "https://c.example.com/source",
		"pageTitle": "别名标题",
		"sourceTitle": "显式标题",
		"outputName": "显式名",
		"outputContainer": "mp4",
		"mergeMode": "single"
	}`)
	req := body.toServiceRequest()

	if req.URL != "https://a.example.com/explicit.mp4" {
		t.Errorf("url 优先于 streams/pageUrl，实际 %q", req.URL)
	}
	if req.PageURL != "https://c.example.com/source" {
		t.Errorf("sourceUrl 优先于 pageUrl，实际 %q", req.PageURL)
	}
	if req.SourceTitle != "显式标题" {
		t.Errorf("sourceTitle 优先于 pageTitle，实际 %q", req.SourceTitle)
	}
	if req.OutputName != "显式名" {
		t.Errorf("显式 outputName 优先，实际 %q", req.OutputName)
	}
}

// TestCreatePlanBody_StreamsWithoutURLAreMissingMedia：声明了流但一条地址都没有时，
// 必须返回**空切片**而不是 nil —— 两者的语义不同（[05 §3.1]）：
// nil 是"交给引擎解析"，空切片是"声明了却没有可用媒体流"，后者必须报 `missing_media`。
func TestCreatePlanBody_StreamsWithoutURLAreMissingMedia(t *testing.T) {
	body := decodePlanBody(t, `{
		"pageUrl": "https://example.com/page",
		"outputContainer": "mp4",
		"mergeMode": "single",
		"streams": [{ "url": "", "role": "video" }]
	}`)
	req := body.toServiceRequest()

	if req.Tracks == nil {
		t.Fatal("声明过 streams 就必须返回非 nil 的轨道切片，否则会被当成'交给引擎解析'")
	}
	if len(req.Tracks) != 0 {
		t.Fatalf("没有地址的流不得进入轨道列表，实际 %+v", req.Tracks)
	}
	if req.URL != "https://example.com/page" {
		t.Errorf("没有可用流时应退到页面地址（供 mediaKind=page 解析），实际 %q", req.URL)
	}
}

// TestCreatePlanBody_ContainerAliases：容器别名必须归一（`m4v`/`mov` → `mp4`），
// 但不认识的值**不得**被猜成别的容器（那会让产物与声明不符）。
func TestCreatePlanBody_ContainerAliases(t *testing.T) {
	cases := map[string]string{
		"m4v":  "mp4",
		"mov":  "mp4",
		"weba": "webm",
		"MP4":  "mp4",
		".mkv": "mkv",
		"xyz":  "xyz",
	}
	for input, want := range cases {
		if got := normalizeContainer(input); got != want {
			t.Errorf("normalizeContainer(%q) 应为 %q，实际 %q", input, want, got)
		}
	}
}

// TestCreatePlanBody_FlatHeadersOverrideRuntimeHeaders：显式平铺的头覆盖
// runtimeHeaders 里的同名项（调用方显式声明优先），但两者都会保留。
func TestCreatePlanBody_FlatHeadersOverrideRuntimeHeaders(t *testing.T) {
	body := decodePlanBody(t, `{
		"url": "https://example.com/a.mp4",
		"outputContainer": "mp4",
		"mergeMode": "single",
		"runtimeHeaders": [{ "referer": "https://from-runtime.example.com/", "cookie": "a=1" }],
		"headers": { "Referer": "https://from-flat.example.com/", "Authorization": "Bearer t" }
	}`)
	req := body.toServiceRequest()

	if req.Headers["referer"] != "https://from-flat.example.com/" {
		t.Errorf("平铺头必须覆盖运行时头，实际 %q", req.Headers["referer"])
	}
	if req.Headers["cookie"] != "a=1" {
		t.Errorf("运行时独有的头必须保留，实际 %q", req.Headers["cookie"])
	}
	if req.Headers["authorization"] != "Bearer t" {
		t.Errorf("键名必须统一小写，实际 %q", req.Headers["authorization"])
	}
}

// TestCreatePlanBody_SingleAudioStreamUsesAudioContainer：只选了一条音频流时，
// 计划容器必须跟着流走。
//
// 回归：新片场背景音乐候选（mp3）曾按界面默认的 `mp4` 建计划——下载了
// 82,591 字节后按 mp4 校验，报 `output_no_video`（"缺少视频内容"），
// 产物名也带 `.mp4`。音频流不能按视频容器交付。
func TestCreatePlanBody_SingleAudioStreamUsesAudioContainer(t *testing.T) {
	body := decodePlanBody(t, `{
		"pageUrl": "https://www.xinpianchang.com/a13825133",
		"pageTitle": "背景音乐",
		"outputName": "背景音乐.mp4",
		"outputContainer": "mp4",
		"mergeMode": "single",
		"streams": [{
			"clientIndex": 0,
			"url": "https://oss-xpc0.xpccdn.com/Upload/edu/bgm.mp3",
			"role": "audio",
			"extension": "mp3",
			"mimeType": "audio/mpeg",
			"size": 82591
		}]
	}`)
	req := body.toServiceRequest()

	if req.OutputContainer != store.PlanContainerMP3 {
		t.Errorf("单音频流的容器必须跟着流走（mp3），实际 %q", req.OutputContainer)
	}
	if req.OutputName != "背景音乐.mp3" {
		t.Errorf("输出名后缀必须与容器一致，实际 %q", req.OutputName)
	}
	if req.MergeMode != store.PlanMergeSingle {
		t.Errorf("单轨的合并方式必须是 %q，实际 %q", store.PlanMergeSingle, req.MergeMode)
	}
}

// TestCreatePlanBody_VideoStreamKeepsRequestedContainer：视频流（或音视频多轨）
// 仍然用调用方给的计划容器——只有"单音频流"才降级。
func TestCreatePlanBody_VideoStreamKeepsRequestedContainer(t *testing.T) {
	body := decodePlanBody(t, `{
		"pageUrl": "https://www.xinpianchang.com/a13825133",
		"outputContainer": "mp4",
		"mergeMode": "single",
		"streams": [{
			"clientIndex": 0,
			"url": "https://us-xpc5-l2.xpccdn.com/a/b.mp4",
			"role": "video",
			"extension": "mp4",
			"mimeType": "video/mp4"
		}]
	}`)
	req := body.toServiceRequest()
	if req.OutputContainer != store.PlanContainerMP4 {
		t.Errorf("视频流不得被降级，实际 %q", req.OutputContainer)
	}
}

// TestCreatePlanBody_MultiStreamSubtitleGetsItsOwnTrack：多流计划里字幕必须**独立成轨**。
//
// 回归：字幕轨曾经沿用 `audio` 这个轨道名，而 [04 §2.5] 的中转会话键是
// `planId + track`——字幕与音频撞同一个键，字幕要么被音频覆盖、
// 要么被当成"已复用的同一条轨"丢掉。
func TestCreatePlanBody_MultiStreamSubtitleGetsItsOwnTrack(t *testing.T) {
	body := decodePlanBody(t, `{
		"pageUrl": "https://www.bilibili.com/video/BV1xx411c7mD",
		"outputName": "片子",
		"outputContainer": "mkv",
		"mergeMode": "local_streamcopy",
		"streams": [
			{ "clientIndex": 0, "url": "https://cdn.example.com/v.m4s", "role": "video", "extension": "mp4" },
			{ "clientIndex": 1, "url": "https://cdn.example.com/a.m4s", "role": "audio", "extension": "m4a" },
			{ "clientIndex": 2, "url": "https://cdn.example.com/s.vtt", "role": "subtitle", "extension": "vtt" }
		]
	}`)
	req := body.toServiceRequest()

	if len(req.Tracks) != 3 {
		t.Fatalf("必须映射出三条轨道，实际 %d", len(req.Tracks))
	}
	kinds := map[string]string{}
	for _, track := range req.Tracks {
		if previous, ok := kinds[track.Track]; ok {
			t.Fatalf("轨道名 %q 撞车（%s 与 %s）：中转会话键会互相覆盖", track.Track, previous, track.Kind)
		}
		kinds[track.Track] = track.Kind
	}
	if kinds["video"] != "video" || kinds["audio"] != "audio" || kinds["subtitle"] != "subtitle" {
		t.Fatalf("轨道名/类型 = %+v，期望 video / audio / subtitle 各自独立", kinds)
	}
	if req.MergeMode != store.PlanMergeAV {
		t.Errorf("多流计划的合并方式应为 %q，实际 %q", store.PlanMergeAV, req.MergeMode)
	}
}

// TestCreatePlanBody_RuntimeHeaderExtra：`runtimeHeaders[].extra` 的补充头必须透传；
// 五个固定头**优先**（同名键忽略），平铺的 `headers` 仍然最优先。
func TestCreatePlanBody_RuntimeHeaderExtra(t *testing.T) {
	body := decodePlanBody(t, `{
		"url": "https://example.com/a.mp4",
		"outputContainer": "mp4",
		"mergeMode": "single",
		"runtimeHeaders": [{
			"referer": "https://from-runtime.example.com/",
			"cookie": "a=1",
			"extra": {
				"x-requested-with": "XMLHttpRequest",
				"X-Trace-Id": "  trace-1  ",
				"referer": "https://from-extra.example.com/",
				"cookie": "b=2",
				"x-empty": "   "
			}
		}],
		"headers": { "X-Flat": "flat" }
	}`)
	req := body.toServiceRequest()

	if req.Headers["x-requested-with"] != "XMLHttpRequest" {
		t.Errorf("补充头必须透传，实际 %q", req.Headers["x-requested-with"])
	}
	if req.Headers["x-trace-id"] != "trace-1" {
		t.Errorf("补充头的键名必须小写、值去空白，实际 %q", req.Headers["x-trace-id"])
	}
	if req.Headers["referer"] != "https://from-runtime.example.com/" {
		t.Errorf("固定头必须优先于 extra 的同名键，实际 %q", req.Headers["referer"])
	}
	if req.Headers["cookie"] != "a=1" {
		t.Errorf("extra 不得改写凭据头，实际 %q", req.Headers["cookie"])
	}
	if _, ok := req.Headers["x-empty"]; ok {
		t.Error("空值的补充头不得写入")
	}
	if req.Headers["x-flat"] != "flat" {
		t.Errorf("平铺头必须仍然保留，实际 %q", req.Headers["x-flat"])
	}
}

// TestCreatePlanBody_ExtraHeadersAreNotTrimmedForBudget：补充头**不**为了塞进预算
// 而被悄悄丢弃或截断——6 KB 预算与 `headers_too_large` 仍由下游按 [05 §4.2] 判定
// （见 internal/media 的预算用例）。
func TestCreatePlanBody_ExtraHeadersAreNotTrimmedForBudget(t *testing.T) {
	big := strings.Repeat("a", 8<<10)
	body := createPlanBody{
		URL:             "https://example.com/a.mp4",
		OutputContainer: "mp4",
		MergeMode:       "single",
		RuntimeHeaders:  []createPlanRuntimeHeaders{{Extra: map[string]string{"x-big": big}}},
	}

	req := body.toServiceRequest()
	if req.Headers["x-big"] != big {
		t.Fatalf("超预算的补充头必须原样交给下游判定，实际长度 %d", len(req.Headers["x-big"]))
	}
}
