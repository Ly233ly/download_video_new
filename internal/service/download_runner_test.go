package service

import (
	"errors"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/media"
)

// 下载引擎适配的测试（[05 §4]）。
//
// 这里只验证**字段搬运**：真实引擎的行为由 [internal/media] 自己的测试覆盖，
// 本包要保证的是"送进去的东西对、拿出来的东西没被曲解"。

func TestToEngineRequest_MapsEveryField(t *testing.T) {
	req := DownloadRequest{
		PlanID:          "p_1",
		MediaURL:        "https://cdn.example.com/a.mp4?sign=x",
		Headers:         map[string]string{"Cookie": "session=abc"},
		MediaKind:       "direct",
		OutputName:      "示例.mp4",
		OutputContainer: "mp4",
		MergeMode:       "single",
		TempDir:         `C:\out\临时`,
		OutputDir:       `C:\out\已完成`,
		KnownTotalBytes: 2048,
	}

	got := toEngineRequest(req)
	if got.PlanID != req.PlanID || got.URL != req.MediaURL {
		t.Errorf("计划标识或媒体地址未搬运：%+v", got)
	}
	if got.OutputName != req.OutputName || got.Container != req.OutputContainer {
		t.Errorf("输出名或容器未搬运：%+v", got)
	}
	if got.TempDir != req.TempDir || got.OutputDir != req.OutputDir {
		t.Errorf("目录未搬运：%+v", got)
	}
	if got.TotalBytes != req.KnownTotalBytes {
		t.Errorf("已知总长度未搬运：%d", got.TotalBytes)
	}
	if got.Headers.Get("Cookie") != "session=abc" {
		t.Errorf("会话上下文未搬运：%v", got.Headers)
	}
}

func TestToEngineRequest_UnknownTotalStaysZero(t *testing.T) {
	req := DownloadRequest{PlanID: "p_1", MediaURL: "https://x/a.mp4", KnownTotalBytes: knownTotalBytes(nil)}
	if got := toEngineRequest(req); got.TotalBytes != 0 {
		t.Errorf("长度未知时引擎侧应为 0，实得 %d", got.TotalBytes)
	}
}

// 引擎用 0 表示"长度未知"，本包用 nil——这是 [03 §2.1] 三态在边界上的唯一一次转换。
func TestFromEngineProgress_KeepsUnknownDistinctFromZero(t *testing.T) {
	unknown := fromEngineProgress(media.Progress{Downloaded: 10, Total: 0, Phase: media.PhaseDownloading})
	if unknown.TotalBytes != nil {
		t.Errorf("Total = 0 应当映射为 nil（长度未知），实得 %v", *unknown.TotalBytes)
	}
	if unknown.DownloadedBytes != 10 {
		t.Errorf("已下载字节数 = %d", unknown.DownloadedBytes)
	}

	known := fromEngineProgress(media.Progress{Downloaded: 10, Total: 100, Phase: media.PhaseDownloading})
	if known.TotalBytes == nil || *known.TotalBytes != 100 {
		t.Errorf("Total = 100 应当映射为非 nil 的 100，实得 %v", known.TotalBytes)
	}
}

func TestPhaseDetailFor_IsDirectlyDisplayable(t *testing.T) {
	cases := map[string]string{
		media.PhaseDownloading: "正在下载",
		media.PhaseMerging:     "正在合并音视频",
		media.PhaseValidating:  "正在校验",
		"未知阶段":                 "正在下载",
	}
	for phase, want := range cases {
		detail := phaseDetailFor(phase)
		if detail != want {
			t.Errorf("phaseDetailFor(%q) = %q，期望 %q", phase, detail, want)
		}
		// [03 §2.1]：phase_detail 只允许可直接展示的短文案，不得含路径、URL 或秘密。
		if strings.Contains(detail, "://") || strings.ContainsAny(detail, `\/`) {
			t.Errorf("阶段文案含路径或 URL：%q", detail)
		}
	}
}

func TestTranslateEngineError_KeepsCodeAndSafeMessage(t *testing.T) {
	raw := media.ErrorOf(media.CodeDiskFull, errors.New(`写入 C:\out\临时\a.bin 失败`))
	translated := translateEngineError(raw)

	var downloadErr *DownloadError
	if !errors.As(translated, &downloadErr) {
		t.Fatalf("翻译结果不是 *DownloadError：%T", translated)
	}
	if downloadErr.Code != string(media.CodeDiskFull) {
		t.Errorf("错误码 = %q，期望 %q", downloadErr.Code, media.CodeDiskFull)
	}
	if downloadErr.Message == "" {
		t.Error("翻译后必须带可展示消息")
	}
	if strings.Contains(downloadErr.Message, `\`) || strings.Contains(downloadErr.Message, "://") {
		t.Errorf("消息含路径或 URL：%q", downloadErr.Message)
	}

	// 不带码的错误原样上抛：本包的分类逻辑会兜住它，且绝不复用它的文案（[12 §3.3] 的 E2）。
	plain := errors.New("目录参数非法")
	if got := translateEngineError(plain); !errors.Is(got, plain) {
		t.Errorf("未带码的错误应当原样上抛，实得 %v", got)
	}
}

// 站点适配器声明的错误（[14 §5.2]）走的是**码与文案都由声明给出**这条路：
// 生产路径必须逐字透传，既不能套用码表的通用文案，也不能把解析工具的原始
// 输出（可能带签名 URL）带出去（[05 §4.2]、B-722）。
func TestTranslateEngineError_PassesSiteDeclarationThrough(t *testing.T) {
	site := &media.SiteError{
		Code:    "douyin_session_expired",
		Message: "抖音需要当前浏览器的新鲜会话，请刷新抖音页面后重试",
	}
	translated := translateEngineError(site)

	var downloadErr *DownloadError
	if !errors.As(translated, &downloadErr) {
		t.Fatalf("翻译结果不是 *DownloadError：%T", translated)
	}
	if downloadErr.Code != "douyin_session_expired" {
		t.Errorf("错误码 = %q，期望声明给出的 douyin_session_expired", downloadErr.Code)
	}
	if downloadErr.Message != "抖音需要当前浏览器的新鲜会话，请刷新抖音页面后重试" {
		t.Errorf("消息 = %q，期望逐字等于声明文案", downloadErr.Message)
	}
	// 站点声明的码不在 [05 §7.1~§7.3] 的固定表里，因此**不可自动重试**：
	// 重试一次还是同样的会话问题，只会让用户多等一轮。
	if IsRetryableCode(downloadErr.Code) {
		t.Errorf("站点声明的码 %q 不应被判为可自动重试", downloadErr.Code)
	}
}

// EngineRequest 是装配层（`internal/app` 的 planRunner）复用同一份映射的入口。
//
// 它存在的原因是一次真实事故：装配层曾自己拼 `media.Request` 只搬 URL，
// 于是 P3 的两条轨从未到达引擎——B 站 DASH 双轨计划被当成单轨直链，
// 下载 10,067,551 B 的产物只有视频流（2026-10-17 实测，用户听到的是"没声音"）。
// 这里锁定两条契约：**带地址的轨道必须进 Tracks**、**提示与长度必须搬运**。
func TestEngineRequest_CarriesTracksAndHints(t *testing.T) {
	req := DownloadRequest{
		PlanID:          "p_av",
		MediaURL:        "https://cdn.example.com/video.m4s",
		MediaKind:       "direct",
		OutputName:      "双轨",
		OutputContainer: "mp4",
		MergeMode:       "av",
		TempDir:         `C:\out\临时`,
		OutputDir:       `C:\out\已完成`,
		KnownTotalBytes: 4096,
		StreamPlan: []StreamTrack{
			{Track: "video", Kind: "video", URL: "https://cdn.example.com/video.m4s", Bytes: 3000},
			{Track: "audio", Kind: "audio", URL: "https://cdn.example.com/audio.m4s", Bytes: 1096},
		},
	}

	got := EngineRequest(req, `E:\自定义\临时`)
	if got.TempDir != `E:\自定义\临时` {
		t.Errorf("临时目录应被参数覆盖，实得 %q", got.TempDir)
	}
	if got.Kind != media.KindDirect {
		t.Errorf("媒体类型提示 = %q，期望 %q", got.Kind, media.KindDirect)
	}
	if got.TotalBytes != req.KnownTotalBytes {
		t.Errorf("已知总长度 = %d，期望 %d", got.TotalBytes, req.KnownTotalBytes)
	}
	if got.Subtitles {
		t.Error("merge_mode = av 不应设置字幕开关")
	}
	if len(got.Tracks) != 2 {
		t.Fatalf("轨道数 = %d，期望 2（两条带地址的独立轨必须进 Tracks）", len(got.Tracks))
	}
	for i, want := range []struct {
		kind, address string
		bytes         int64
	}{
		{"video", "https://cdn.example.com/video.m4s", 3000},
		{"audio", "https://cdn.example.com/audio.m4s", 1096},
	} {
		if got.Tracks[i].Kind != want.kind || got.Tracks[i].URL != want.address ||
			got.Tracks[i].TotalBytes != want.bytes {
			t.Errorf("第 %d 条轨 = %+v，期望 (%s, %s, %d)",
				i, got.Tracks[i], want.kind, want.address, want.bytes)
		}
		if got.Tracks[i].Headers.Get("Cookie") != "" {
			t.Error("没有会话头时轨道不应凭空带上 Cookie")
		}
	}
}

// 一条带地址的轨**不构成 P3**（[05 §4.6] 判定表）：它的地址就是整条计划的地址，
// 交给引擎时 Tracks 必须为空，除非轨道数凑够两条。
func TestEngineRequest_OneTrackIsNotP3(t *testing.T) {
	req := DownloadRequest{
		MediaURL: "https://cdn.example.com/only.mp4",
		StreamPlan: []StreamTrack{
			{Track: "main", Kind: "video", URL: "https://cdn.example.com/only.mp4"},
			// 第二条没有地址：落库投影里常见，它描述"选了哪些轨"，但取不了字节。
			{Track: "audio", Kind: "audio"},
		},
	}
	if got := EngineRequest(req, ""); got.Tracks != nil {
		t.Errorf("只有一条带地址的轨不该走 P3，实得 %+v", got.Tracks)
	}
}

// 传空串表示沿用请求里的临时目录（service 自己的 runner 就是这样调用）。
func TestEngineRequest_EmptyTempKeepsRequestTemp(t *testing.T) {
	req := DownloadRequest{TempDir: `C:\out\临时`}
	if got := EngineRequest(req, ""); got.TempDir != `C:\out\临时` {
		t.Errorf("临时目录 = %q，期望沿用请求里的值", got.TempDir)
	}
}

// 输出名没有后缀时必须补容器后缀（[05 §11]）：交付目录里的文件靠后缀被系统识别。
// 实测两次真实交付都踩到：B 站标题名与端到端脚本名都没有后缀。
func TestEngineRequest_AddsContainerExtensionWhenMissing(t *testing.T) {
	cases := []struct {
		name      string
		output    string
		container string
		want      string
	}{
		{"仅有标题", "原创动态-「ONE PLUS - ACE 6」_哔哩哔哩_bilibili", "mp4", "原创动态-「ONE PLUS - ACE 6」_哔哩哔哩_bilibili.mp4"},
		{"显式后缀尊重", "movie.mkv", "mp4", "movie.mkv"},
		{"容器带点", "clip", ".mp4", "clip.mp4"},
		{"容器为空不补", "clip", "", "clip"},
		{"名字为空不补", "   ", "mp4", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := DownloadRequest{OutputName: tc.output, OutputContainer: tc.container}
			if got := EngineRequest(req, "").OutputName; got != tc.want {
				t.Errorf("OutputName = %q，期望 %q", got, tc.want)
			}
		})
	}
}
