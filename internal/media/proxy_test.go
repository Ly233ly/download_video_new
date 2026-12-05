package media

import (
	"context"
	"path/filepath"
	"testing"
)

// 本文件钉住"系统代理进入 FFmpeg/FFprobe 子进程"的契约（B-314 的延伸）：
//
//   - 输入是 http(s) URL 时，`-http_proxy <url>` 必须出现在**输入之前**——
//     它是按输入生效的协议选项，写在输入后面等于没写；
//   - 有独立音频时有两个网络输入，就都要带一次（与 `-headers` 同理）；
//   - 本地文件输入（P1 校验、P3 合并）**不得**带——那一步不出站；
//   - `Options.ProxyURL` 为空时参数与改造前逐字节一致。
//
// 这些断言都靠 [scriptedRunner] 记录的真实参数做，不 mock 参数构造过程。

// const testProxyURL 是测试用的系统代理地址（真实格式，但不会被真正连接：
// 假执行器只记录参数）。
const testProxyURL = "http://127.0.0.1:7890"

// proxyPairsBefore 统计 `-http_proxy <url>` 后面紧跟 `-i <input>` 的次数。
//
// 单独看"参数里出现过 -http_proxy"是不够的：位置错了 FFmpeg 会把它当成
// 上一份输入的选项，测试却仍然绿。这里按相邻位置断言。
func proxyPairsBefore(t *testing.T, args []string, proxy string) int {
	t.Helper()
	count := 0
	for i := 0; i+3 < len(args); i++ {
		if args[i] == httpProxyOption && args[i+1] == proxy &&
			args[i+2] == "-i" {
			count++
		}
	}
	return count
}

// TestRunManifestFFmpeg_ProxyBeforeEveryNetworkInput 直接校验参数形态：
// 两个网络输入 → 两处代理参数，且都在对应 `-i` 之前。
func TestRunManifestFFmpeg_ProxyBeforeEveryNetworkInput(t *testing.T) {
	const video = "https://cdn.example.com/hls/v/1080.m3u8"
	const audio = "https://cdn.example.com/hls/audio/en.m3u8"

	runner := &scriptedRunner{body: mediaBody(1024)}
	d := newDownloader(t, Options{ToolRunner: runner, ProxyURL: testProxyURL})
	dirs := workDirs{staging: filepath.Join(t.TempDir(), "manifest.mp4")}
	choice := manifestChoice{
		Input:      video,
		AudioInput: audio,
		MapArgs:    []string{"-map", "0:v:0?", "-map", "0:a:0?"},
	}

	if err := d.runManifestFFmpeg(context.Background(), Request{}, choice, dirs, nil); err != nil {
		t.Fatalf("调用 FFmpeg 失败: %v", err)
	}

	call := runner.lastFFmpeg(t)
	if got := len(argValues(call.Args, httpProxyOption)); got != 2 {
		t.Fatalf("-http_proxy 出现 %d 次，期望 2 次（两个网络输入各一次）: %v",
			got, call.Args)
	}
	if got := proxyPairsBefore(t, call.Args, testProxyURL); got != 2 {
		t.Fatalf("只有 %d 处代理参数紧贴在 -i 之前，期望 2 处: %v", got, call.Args)
	}
	inputs := argValues(call.Args, "-i")
	if want := []string{video, audio}; len(inputs) != 2 || inputs[0] != want[0] || inputs[1] != want[1] {
		t.Fatalf("-i 参数 = %v，期望 %v", inputs, want)
	}
}

// TestRunManifestFFmpeg_NoProxyOptionWhenUnset 验证无代理时参数不变：
// 不得凭空多出 `-http_proxy`（既有站点/测试断言都依赖原来的参数序列）。
func TestRunManifestFFmpeg_NoProxyOptionWhenUnset(t *testing.T) {
	runner := &scriptedRunner{body: mediaBody(1024)}
	d := newDownloader(t, Options{ToolRunner: runner})
	dirs := workDirs{staging: filepath.Join(t.TempDir(), "manifest.mp4")}
	choice := manifestChoice{
		Input:      "https://cdn.example.com/hls/v/1080.m3u8",
		AudioInput: "https://cdn.example.com/hls/audio/en.m3u8",
	}

	if err := d.runManifestFFmpeg(context.Background(), Request{}, choice, dirs, nil); err != nil {
		t.Fatalf("调用 FFmpeg 失败: %v", err)
	}

	call := runner.lastFFmpeg(t)
	if hasArg(call.Args, httpProxyOption) {
		t.Fatalf("无代理时不该出现 %s: %v", httpProxyOption, call.Args)
	}
}

// TestRun_HLS_ProxyGoesToFFmpegAndFFprobe 是端到端用例：HLS 取字节的两个
// 子进程出口——FFmpeg 下载与 FFprobe 探测清单时长——都必须拿到代理；
// 而对**本地**临时产物的校验探测不得带代理参数。
func TestRun_HLS_ProxyGoesToFFmpegAndFFprobe(t *testing.T) {
	server := startManifestServer(t, "application/vnd.apple.mpegurl", hlsMaster)
	l := newLayout(t, "plan-hls-proxy")
	runner := &scriptedRunner{body: mediaBody(4096), manifestDuration: 100}
	d := newDownloader(t, Options{ToolRunner: runner, ProxyURL: testProxyURL})

	req := l.request(server.URL+"/master", 0)
	req.Kind = KindHLS

	if _, err := d.Run(context.Background(), req, nil); err != nil {
		t.Fatalf("下载失败: %v", err)
	}

	variant := server.URL + "/v/1080.m3u8"
	call := runner.lastFFmpeg(t)
	if got := argValue(call.Args, "-i"); got != variant {
		t.Fatalf("FFmpeg 输入 = %q，期望 %q", got, variant)
	}
	if got := proxyPairsBefore(t, call.Args, testProxyURL); got != 1 {
		t.Fatalf("FFmpeg 的代理参数没有紧贴在输入之前（%d 处）: %v", got, call.Args)
	}

	// 探测清单总时长走 FFprobe：同样需要代理，否则被墙站点拿不到时长。
	manifestProbes := probeCallsFor(runner, variant)
	if len(manifestProbes) != 1 {
		t.Fatalf("探测清单时长的 FFprobe 调用 = %d 次，期望 1 次", len(manifestProbes))
	}
	probeArgs := manifestProbes[0].Args
	if n := len(probeArgs); n < 3 || probeArgs[n-3] != httpProxyOption ||
		probeArgs[n-2] != testProxyURL || probeArgs[n-1] != variant {
		t.Fatalf("FFprobe 参数没有把代理放在清单地址之前: %v", probeArgs)
	}

	// 校验本地成品的探测是本地文件输入，不该带代理参数。
	localProbes := probeCallsFor(runner, manifestStagingPath(l.planDir, "mp4"))
	if len(localProbes) != 1 {
		t.Fatalf("校验产物的 FFprobe 调用 = %d 次，期望 1 次", len(localProbes))
	}
	if hasArg(localProbes[0].Args, httpProxyOption) {
		t.Fatalf("本地文件输入不该带 %s: %v", httpProxyOption, localProbes[0].Args)
	}
}

// TestMergeTracks_LocalInputsGetNoProxy 验证 P3 合并：输入全是本地轨道文件，
// 即使配了代理也不得给 FFmpeg 加代理参数（那一步不出站）。
func TestMergeTracks_LocalInputsGetNoProxy(t *testing.T) {
	runner := &scriptedRunner{body: mediaBody(2048)}
	d := newDownloader(t, Options{ToolRunner: runner, ProxyURL: testProxyURL})

	base := t.TempDir()
	inputs := []string{
		filepath.Join(base, "video.bin"),
		filepath.Join(base, "audio.bin"),
	}
	output := filepath.Join(base, "merged.mp4")
	req := Request{
		PlanID: "plan-merge-proxy",
		Tracks: []Track{{Kind: trackKindVideo}, {Kind: trackKindAudio}},
	}

	if err := d.mergeTracks(context.Background(), req, inputs, output); err != nil {
		t.Fatalf("合并失败: %v", err)
	}

	call := runner.lastFFmpeg(t)
	if hasArg(call.Args, httpProxyOption) {
		t.Fatalf("本地文件合并不该出现 %s: %v", httpProxyOption, call.Args)
	}
	for _, input := range argValues(call.Args, "-i") {
		if isNetworkInput(input) {
			t.Fatalf("合并输入不该是网络地址: %q", input)
		}
	}
}

// TestIsNetworkInput 钉住"哪些输入算网络输入"的判定：
// 只有 http(s) 才有协议选项可加，其余（本地路径、相对路径、其他 scheme）一律不加。
func TestIsNetworkInput(t *testing.T) {
	cases := []struct {
		input string
		want  bool
	}{
		{"https://cdn.example.com/master.m3u8", true},
		{"http://127.0.0.1:8080/master.m3u8", true},
		{"HTTPS://CDN.EXAMPLE.COM/master.m3u8", true},
		{"  https://cdn.example.com/master.m3u8  ", true},
		{"C:\\临时\\plan\\video.bin", false},
		{"/tmp/plan/audio.bin", false},
		{"video.bin", false},
		{"ftp://cdn.example.com/a.mp4", false},
		{"blob:https://example.com/9f1c-4a", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isNetworkInput(tc.input); got != tc.want {
			t.Errorf("isNetworkInput(%q) = %v，期望 %v", tc.input, got, tc.want)
		}
	}
}

// probeCallsFor 返回所有以 target 为输入参数的 FFprobe 调用。
func probeCallsFor(r *scriptedRunner, target string) []ToolCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []ToolCall
	for _, call := range r.calls {
		if isProbeCall(call) && call.Args[len(call.Args)-1] == target {
			out = append(out, call)
		}
	}
	return out
}
