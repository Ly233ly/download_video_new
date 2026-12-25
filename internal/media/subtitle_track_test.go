package media

import (
	"context"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

// 字幕轨（[03 §2.1.1] 的 `kind = subtitle`）在 P3 与 P6 里必须走同一条路：
// **旁挂交付、不并入合并**（[05 §4.3]）。

const vttSample = "WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n你好\n"

// TestRunUploaded_SubtitleTrackIsSidecarNotMerged：P6 的字幕轨落到独立文件、
// 不进 `-i` / `-map`，并在主文件交付之后旁挂到「已完成」。
func TestRunUploaded_SubtitleTrackIsSidecarNotMerged(t *testing.T) {
	l := newLayout(t, "plan-upload-subtitle")
	videoBytes := mediaBody(2048)
	audioBytes := mediaBody(1024)
	subBytes := []byte(vttSample)
	videoPath := writeTrackFile(t, l, "video", videoBytes)
	audioPath := writeTrackFile(t, l, "audio", audioBytes)
	subPath := writeTrackFile(t, l, "subtitle", subBytes)

	runner := &scriptedRunner{body: mediaBody(4096)}
	d := newDownloader(t, Options{ToolRunner: runner})

	req := l.request("", 0)
	req.BrowserMode = true
	req.Tracks = []Track{
		{Kind: trackKindVideo, LocalPath: videoPath, TotalBytes: int64(len(videoBytes))},
		{Kind: trackKindAudio, LocalPath: audioPath, TotalBytes: int64(len(audioBytes))},
		{Kind: trackKindSubtitle, LocalPath: subPath, TotalBytes: int64(len(subBytes)), Container: "vtt"},
	}

	result, err := d.Run(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("P6 带字幕轨的执行失败: %v", err)
	}

	call := runner.lastFFmpeg(t)
	inputs := argValues(call.Args, "-i")
	if len(inputs) != 2 || inputs[0] != videoPath || inputs[1] != audioPath {
		t.Fatalf("-i 参数 = %v，字幕轨不得进合并（期望 [%s %s]）", inputs, videoPath, audioPath)
	}
	maps := argPairs(call.Args, "-map")
	wantMaps := []string{"-map=0:v:0", "-map=1:a:0"}
	if len(maps) != len(wantMaps) {
		t.Fatalf("-map 参数 = %v，期望 %v", maps, wantMaps)
	}
	for i := range wantMaps {
		if maps[i] != wantMaps[i] {
			t.Fatalf("-map 参数 = %v，期望 %v", maps, wantMaps)
		}
	}

	if len(result.Subtitles) != 1 {
		t.Fatalf("Result.Subtitles = %+v，期望 1 条", result.Subtitles)
	}
	got := result.Subtitles[0]
	if filepath.Dir(got.Path) != l.outputDir {
		t.Errorf("字幕必须落在「已完成」目录，实际 %q", got.Path)
	}
	if want := "样本.und.vtt"; filepath.Base(got.Path) != want {
		t.Errorf("字幕文件名 = %q，期望 %q（基名跟随主文件、语言未知记 und）", filepath.Base(got.Path), want)
	}
	if body := readFile(t, got.Path); string(body) != vttSample {
		t.Errorf("字幕内容 = %q，期望原样交付", body)
	}
	if got.Bytes != int64(len(subBytes)) {
		t.Errorf("字幕字节数 = %d，期望 %d", got.Bytes, len(subBytes))
	}
}

// TestRun_Tracks_SubtitleTrackIsSidecarNotMerged：P3 与 P6 一致——字幕轨各自取回
// 字节，但**不并入合并**，主文件交付之后旁挂。
func TestRun_Tracks_SubtitleTrackIsSidecarNotMerged(t *testing.T) {
	videoBody := mediaBody(8192)
	audioBody := mediaBody(4096)
	subBytes := []byte(vttSample)
	_, server := startTracks(t, map[string][]byte{
		"/video":   videoBody,
		"/audio":   audioBody,
		"/sub.vtt": subBytes,
	})

	l := newLayout(t, "plan-tracks-subtitle")
	runner := &scriptedRunner{body: mediaBody(16 * 1024)}
	d := newDownloader(t, Options{ToolRunner: runner})

	req := l.request("", 0)
	req.Tracks = []Track{
		{Kind: trackKindVideo, URL: server.URL + "/video", TotalBytes: int64(len(videoBody))},
		{Kind: trackKindAudio, URL: server.URL + "/audio", TotalBytes: int64(len(audioBody))},
		{Kind: trackKindSubtitle, URL: server.URL + "/sub.vtt", TotalBytes: int64(len(subBytes))},
	}

	result, err := d.Run(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("P3 带字幕轨的执行失败: %v", err)
	}

	call := runner.lastFFmpeg(t)
	if inputs := argValues(call.Args, "-i"); len(inputs) != 2 {
		t.Fatalf("-i 参数 = %v，字幕轨不得进合并（期望 2 个输入）", inputs)
	}
	if len(result.Subtitles) != 1 {
		t.Fatalf("Result.Subtitles = %+v，期望 1 条", result.Subtitles)
	}
	got := result.Subtitles[0]
	if want := "样本.und.vtt"; filepath.Base(got.Path) != want {
		t.Errorf("字幕文件名 = %q，期望 %q（扩展名取自地址后缀）", filepath.Base(got.Path), want)
	}
	if body := readFile(t, got.Path); string(body) != vttSample {
		t.Errorf("字幕内容 = %q，期望原样交付", body)
	}
}

// TestSplitSubtitleTracks_LegacyShapeIsStillSubtitle：库里已有的旧计划把字幕记成
// `track = audio` + `kind = subtitle`；识别只看 `Kind`，旧数据不会被当成音频轨
// 塞进合并。
func TestSplitSubtitleTracks_LegacyShapeIsStillSubtitle(t *testing.T) {
	tracks := []Track{
		{Kind: trackKindVideo},
		{Kind: trackKindAudio},
		{Kind: "subtitle"}, // 旧计划的 kind；轨道名不影响判定
	}
	paths := []string{"video.bin", "audio.bin", "audio.bin"}

	mediaTracks, mediaPaths, subtitleTracks, subtitlePaths := splitSubtitleTracks(tracks, paths)
	if len(mediaTracks) != 2 || len(mediaPaths) != 2 {
		t.Fatalf("参与合并的轨 = %d/%d，期望 2/2", len(mediaTracks), len(mediaPaths))
	}
	if len(subtitleTracks) != 1 || subtitlePaths[0] != "audio.bin" {
		t.Fatalf("字幕轨 = %+v / %v，期望 1 条且沿用旧落盘位置", subtitleTracks, subtitlePaths)
	}
}

// TestRun_Manifest_OversizedHeadersStillRejected：补充头（`runtimeHeaders[].extra`）
// 汇入同一张会话头表之后，6 KB 预算照旧——超限按 `headers_too_large` 拒绝，
// 且一个字节都不交付（[05 §4.2]）。
func TestRun_Manifest_OversizedHeadersStillRejected(t *testing.T) {
	l := newLayout(t, "plan-headers-budget")
	d := newDownloader(t, Options{ToolRunner: &scriptedRunner{}})

	req := l.request("https://example.invalid/master.m3u8", 0)
	req.Kind = KindHLS
	req.Headers = http.Header{"X-Extra-Token": {strings.Repeat("a", maxHeaderBudget)}}

	_, err := d.Run(context.Background(), req, nil)
	if err == nil {
		t.Fatal("超出 6 KB 预算的请求头必须被拒")
	}
	code, ok := CodeOf(err)
	if !ok || code != CodeHeadersTooLarge {
		t.Fatalf("错误码 = %v，期望 %q", code, CodeHeadersTooLarge)
	}
	assertNothingDelivered(t, l)
}
