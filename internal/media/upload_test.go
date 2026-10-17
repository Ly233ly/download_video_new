package media

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// 浏览器中转（P6，[05 §4.4]）在引擎侧的测试。
//
// 关键差异：P6 的字节**已经在盘上**（Service 的会话写好的），所以这里不
// 依赖任何 HTTP 服务；要验证的是合并（与 P3 共用）、校验与交付，以及
// "不出站"这一条硬约束。

// TestUploadTrackPath：轨道落盘位置只有一处定义，单轨与多轨都要对上 [05 §11]。
func TestUploadTrackPath(t *testing.T) {
	tempDir := filepath.Join(t.TempDir(), "临时")
	cases := []struct {
		track string
		want  string
	}{
		{"main", filepath.Join(tempDir, "p_1", "main.bin")},
		{"", filepath.Join(tempDir, "p_1", "main.bin")},
		{"video", filepath.Join(tempDir, "p_1", "video.bin")},
		{"audio", filepath.Join(tempDir, "p_1", "audio.bin")},
	}
	for _, tc := range cases {
		if got := UploadTrackPath(tempDir, "p_1", tc.track); got != tc.want {
			t.Errorf("UploadTrackPath(%q) = %q，期望 %q", tc.track, got, tc.want)
		}
	}
}

// writeTrackFile 在计划临时目录里预置一条轨道文件（模拟 Service 已收完字节）。
func writeTrackFile(t *testing.T, l layout, track string, body []byte) string {
	t.Helper()
	path := UploadTrackPath(l.tempRoot, filepath.Base(l.planDir), track)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("建轨道目录失败: %v", err)
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatalf("写轨道文件失败: %v", err)
	}
	return path
}

// TestRunUploaded_SingleTrackDelivers：单轨不合并，校验后直接交付。
func TestRunUploaded_SingleTrackDelivers(t *testing.T) {
	l := newLayout(t, "plan-upload-single")
	body := mediaBody(1024)
	path := writeTrackFile(t, l, "main", body)

	runner := &scriptedRunner{body: mediaBody(16 * 1024)}
	d := newDownloader(t, Options{ToolRunner: runner})

	req := l.request("", int64(len(body)))
	req.BrowserMode = true
	req.Tracks = []Track{{Kind: trackKindVideo, LocalPath: path, TotalBytes: int64(len(body))}}

	result, err := d.Run(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("P6 单轨执行失败: %v", err)
	}
	if result.FinalPath == "" {
		t.Fatal("P6 单轨必须交付")
	}
	if _, statErr := os.Stat(result.FinalPath); statErr != nil {
		t.Errorf("交付文件不可读：%v", statErr)
	}
	if got := len(runner.ffmpegCalls()); got != 0 {
		t.Errorf("单轨不需要合并，FFmpeg 被调用 %d 次", got)
	}
}

// TestRunUploaded_MultiTrackMergesWithMaps：多轨走与 P3 完全相同的合并路径
// ——逐条 `-map`、`-c copy`、不加 `-shortest`（[05 §4.6.2]）。
func TestRunUploaded_MultiTrackMergesWithMaps(t *testing.T) {
	l := newLayout(t, "plan-upload-merge")
	videoBytes := mediaBody(2048)
	audioBytes := mediaBody(1024)
	videoPath := writeTrackFile(t, l, "video", videoBytes)
	audioPath := writeTrackFile(t, l, "audio", audioBytes)

	runner := &scriptedRunner{body: mediaBody(4096)}
	d := newDownloader(t, Options{ToolRunner: runner})

	req := l.request("", 0)
	req.BrowserMode = true
	req.Tracks = []Track{
		{Kind: trackKindVideo, LocalPath: videoPath, TotalBytes: int64(len(videoBytes))},
		{Kind: trackKindAudio, LocalPath: audioPath, TotalBytes: int64(len(audioBytes))},
	}

	recorder := &progressRecorder{}
	result, err := d.Run(context.Background(), req, recorder.record)
	if err != nil {
		t.Fatalf("P6 多轨执行失败: %v", err)
	}
	if result.FinalPath == "" {
		t.Fatal("P6 多轨必须交付合并产物")
	}

	call := runner.lastFFmpeg(t)
	inputs := argValues(call.Args, "-i")
	if len(inputs) != 2 || inputs[0] != videoPath || inputs[1] != audioPath {
		t.Fatalf("-i 参数 = %v，期望 [%s %s]", inputs, videoPath, audioPath)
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
	if argValue(call.Args, "-c") != "copy" {
		t.Fatalf("-c = %q，期望 copy（B-302）", argValue(call.Args, "-c"))
	}
	if hasArg(call.Args, "-shortest") {
		t.Fatalf("不得加 -shortest: %v", call.Args)
	}

	// 合并产物先到 merging，再由 FFprobe 校验（[05 §4.4] 的"到齐才 merging"）。
	wantPhases := []string{PhaseMerging, PhaseValidating}
	got := recorder.phases()
	if len(got) < len(wantPhases) {
		t.Fatalf("阶段序列 = %v，期望包含 %v", got, wantPhases)
	}
	for i := range wantPhases {
		if got[i] != wantPhases[i] {
			t.Fatalf("阶段序列 = %v，期望前两段是 %v", got, wantPhases)
		}
	}
}

// TestRunUploaded_LengthMismatchFails：盘上长度与声明不符时不合并、不交付。
func TestRunUploaded_LengthMismatchFails(t *testing.T) {
	l := newLayout(t, "plan-upload-mismatch")
	body := mediaBody(512)
	path := writeTrackFile(t, l, "main", body)

	d := newDownloader(t, Options{ToolRunner: &scriptedRunner{}})

	req := l.request("", int64(len(body)))
	req.BrowserMode = true
	req.Tracks = []Track{{Kind: trackKindVideo, LocalPath: path, TotalBytes: int64(len(body)) + 1}}

	if _, err := d.Run(context.Background(), req, nil); err == nil {
		t.Fatal("长度与声明不符必须报错")
	}
	assertNothingDelivered(t, l)
}

// TestRunUploaded_EmptyTracksFails：没有轨道就无从合并，必须报错。
func TestRunUploaded_EmptyTracksFails(t *testing.T) {
	l := newLayout(t, "plan-upload-empty")
	d := newDownloader(t, Options{ToolRunner: &scriptedRunner{}})

	req := l.request("", 0)
	req.BrowserMode = true

	if _, err := d.Run(context.Background(), req, nil); err == nil {
		t.Fatal("没有轨道的中转必须报错")
	}
	assertNothingDelivered(t, l)
}
