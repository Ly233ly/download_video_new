package media

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 本文件覆盖 P4 的"带运行时请求头解析失败时，去掉全部运行时请求头再试一次"
// （[17 §3.8] 的 K53）。
//
// 全部用**注入的假执行器**按调用顺序回放应答：不依赖真实 yt-dlp、不依赖外网
// （[12 §5.2] 的 T2/T3）。被测对象是 [Downloader.fetchPageInfo]——它是唯一决定
// "跑几次、第二次带不带凭据"的地方。

// retryScript 是一次假 yt-dlp 调用的应答。
type retryScript struct {
	out ToolOutput
	err error
}

// scriptedYtDlp 是只扮演 yt-dlp 的假执行器：按调用顺序回放脚本，并记录每次调用的参数。
type scriptedYtDlp struct {
	scripts []retryScript
	calls   []ToolCall
}

func (r *scriptedYtDlp) Run(_ context.Context, call ToolCall) (ToolOutput, error) {
	r.calls = append(r.calls, call)
	if len(r.calls) > len(r.scripts) {
		return ToolOutput{ExitCode: -1}, errors.New("假执行器的脚本用完了")
	}
	script := r.scripts[len(r.calls)-1]
	return script.out, script.err
}

const (
	// retryPageURL 是被解析的页面地址。
	retryPageURL = "https://site/watch?v=1"
	// retrySecret 是假 stderr 里"绝不能进错误文本"的内容：带媒体地址与签名参数
	// （B-722 / B-303 / [12 §3.3] 的 E2/E3）。
	retrySecret = "https://cdn.example.com/video.mp4?signature=b7f3SECRET"
	// minimalPageInfo 是最小的合法 info JSON（[parsePageInfo] 只要求能解析）。
	minimalPageInfo = `{"id":"abc","title":"样本","formats":[{"url":"https://cdn/v","protocol":"https","vcodec":"avc1","acodec":"mp4a"}]}`
)

// newRetryDownloader 造一个只接了假 yt-dlp 的下载器。
func newRetryDownloader(t *testing.T, runner ToolRunner, hints PageHints) *Downloader {
	t.Helper()
	d, err := New(pageToolset(t), Options{
		ToolRunner:       runner,
		ProgressInterval: 1,
		PageHints:        hints,
	})
	if err != nil {
		t.Fatalf("构造下载器失败: %v", err)
	}
	return d
}

// retryDirs 造一个已建好计划目录的 [workDirs]：凭据文件要写进 planDir。
func retryDirs(t *testing.T) workDirs {
	t.Helper()
	planDir := filepath.Join(t.TempDir(), "临时", "p1")
	if err := os.MkdirAll(planDir, 0o700); err != nil {
		t.Fatalf("建计划目录失败: %v", err)
	}
	return workDirs{planDir: planDir}
}

// sessionHeaders 是扩展带过来的浏览器会话头（K53 的现场）。
func sessionHeaders() http.Header {
	return http.Header{"Cookie": {"SESSION=abc"}, "User-Agent": {"Mozilla/5.0"}}
}

// failureOut 造一次"工具跑完并报非零退出"的应答；stderr 带媒体地址与签名参数。
func failureOut(exitCode int) ToolOutput {
	return ToolOutput{
		Stderr:      []byte("ERROR: [site] 1: Unable to download webpage: " + retrySecret),
		ExitCode:    exitCode,
		ExitFailure: true,
	}
}

// errorChainText 把错误链上每一层的文本拼起来：`Error()` 只给可展示文案，
// 可诊断事实（退出码、attempt 序号）放在 cause 里。
func errorChainText(err error) string {
	var parts []string
	for e := err; e != nil; e = errors.Unwrap(e) {
		parts = append(parts, e.Error())
	}
	return strings.Join(parts, " | ")
}

// withoutConfigArgs 去掉 `--config-locations <路径>` 这一对参数。
func withoutConfigArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--config-locations" && i+1 < len(args) {
			i++
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// equalArgs 逐个比较两个参数数组。
func equalArgs(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range got {
		if got[i] != want[i] {
			return false
		}
	}
	return true
}

// assertNoConfigLeft 断言凭据文件用完即删（它含 Cookie，比 info JSON 更敏感）。
func assertNoConfigLeft(t *testing.T, dirs workDirs) {
	t.Helper()
	path := filepath.Join(dirs.planDir, resolveConfigName)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("凭据文件没有删除: %s（err=%v）", path, err)
	}
}

// 可重试类别①：带会话头时第一次非零退出 → 去掉全部运行时请求头再跑一次，
// 第二次不带 `--config-locations`，其余参数与第一次完全相同；成功即正常返回。
func TestFetchPageInfo_RetriesWithoutSessionHeaders(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: failureOut(1)},
		{out: ToolOutput{Stdout: []byte(minimalPageInfo)}},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	info, err := d.fetchPageInfo(context.Background(), Request{Headers: sessionHeaders()}, dirs, retryPageURL)
	if err != nil {
		t.Fatalf("第二次尝试应当成功: %v", err)
	}
	if info.ID != "abc" || len(info.Formats) != 1 {
		t.Fatalf("解析结果 = %+v", info)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 2", len(runner.calls))
	}
	if argValue(runner.calls[0].Args, "--config-locations") == "" {
		t.Fatalf("attempt 1 应当带凭据配置: %v", runner.calls[0].Args)
	}
	if hasArg(runner.calls[1].Args, "--config-locations") {
		t.Fatalf("attempt 2 不得带 --config-locations: %v", runner.calls[1].Args)
	}
	if got, want := runner.calls[1].Args, withoutConfigArgs(runner.calls[0].Args); !equalArgs(got, want) {
		t.Fatalf("attempt 2 参数 = %v，期望 %v（只少配置那一对）", got, want)
	}
	if runner.calls[1].OutputLimit != pageResolveOutputLimit {
		t.Errorf("attempt 2 输出上限 = %d，期望 %d", runner.calls[1].OutputLimit, pageResolveOutputLimit)
	}
	assertNoConfigLeft(t, dirs)
}

// 可重试类别②：第一次拿到输出却解析不出 info JSON → 同样去掉会话头再试一次。
func TestFetchPageInfo_RetriesWhenOutputIsUnparsable(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: ToolOutput{Stdout: []byte("{不是 JSON")}},
		{out: ToolOutput{Stdout: []byte(minimalPageInfo)}},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	info, err := d.fetchPageInfo(context.Background(), Request{Headers: sessionHeaders()}, dirs, retryPageURL)
	if err != nil {
		t.Fatalf("第二次尝试应当成功: %v", err)
	}
	if info.ID != "abc" {
		t.Fatalf("解析结果 = %+v", info)
	}
	if len(runner.calls) != 2 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 2", len(runner.calls))
	}
	if hasArg(runner.calls[1].Args, "--config-locations") {
		t.Fatalf("attempt 2 不得带 --config-locations: %v", runner.calls[1].Args)
	}
	assertNoConfigLeft(t, dirs)
}

// 两次都失败：返回 attempt 1 的错误（`page_resolve_failed`），错误文本带两次退出码，
// 且**不含** stderr 原文（媒体地址、签名参数）与任何请求头的值。
func TestFetchPageInfo_BothAttemptsFailKeepsFirstError(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: failureOut(1)},
		{out: failureOut(2)},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	_, err := d.fetchPageInfo(context.Background(), Request{Headers: sessionHeaders()}, dirs, retryPageURL)
	assertCode(t, err, CodePageResolveFailed)
	if err.Error() != CodePageResolveFailed.Message() {
		t.Fatalf("用户可见文案被改动了: %q", err.Error())
	}
	if len(runner.calls) != 2 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 2", len(runner.calls))
	}

	text := errorChainText(err)
	for _, want := range []string{"attempt 1 退出码 1", "attempt 2 退出码 2", "页面解析工具退出码 1"} {
		if !strings.Contains(text, want) {
			t.Errorf("错误文本缺少 %q: %q", want, text)
		}
	}
	for _, forbidden := range []string{
		retrySecret, "signature=b7f3SECRET", "https://cdn.example.com",
		"Unable to download webpage", "SESSION=abc", "Mozilla/5.0",
	} {
		if strings.Contains(text, forbidden) {
			t.Fatalf("错误文本泄露了 %q: %q", forbidden, text)
		}
	}
	assertNoConfigLeft(t, dirs)
}

// attempt 2 没取得退出码（超时）时如实写"未取得"，不猜数字。
func TestFetchPageInfo_SecondAttemptWithoutExitCode(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: failureOut(1)},
		{out: ToolOutput{ExitCode: -1, TimedOut: true}, err: ErrToolTimeout},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	_, err := d.fetchPageInfo(context.Background(), Request{Headers: sessionHeaders()}, dirs, retryPageURL)
	assertCode(t, err, CodePageResolveFailed)
	if len(runner.calls) != 2 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 2", len(runner.calls))
	}
	text := errorChainText(err)
	if !strings.Contains(text, "attempt 1 退出码 1") || !strings.Contains(text, "attempt 2 退出码 未取得") {
		t.Fatalf("错误文本 = %q，期望两次退出码（第二次为「未取得」）", text)
	}
	assertNoConfigLeft(t, dirs)
}

// 适配器翻译出站点错误码 → **不重试**：只调用一次，返回声明的码。
func TestFetchPageInfo_SiteErrorIsNotRetried(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{{out: failureOut(1)}}}
	hints := &stubPageHints{translate: func(_ string, raw string) (string, string, bool) {
		if !strings.Contains(raw, "Unable to download webpage") {
			return "", "", false
		}
		return "site_session_expired", "站点需要新鲜会话，请刷新页面后重试", true
	}}
	d := newRetryDownloader(t, runner, hints)
	dirs := retryDirs(t)

	_, err := d.fetchPageInfo(context.Background(), Request{Headers: sessionHeaders()}, dirs, retryPageURL)
	assertCode(t, err, Code("site_session_expired"))
	if len(runner.calls) != 1 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 1（站点结论不重试）", len(runner.calls))
	}
	assertNoConfigLeft(t, dirs)
}

// 超时不是会话头造成的 → 只调用一次。
func TestFetchPageInfo_TimeoutIsNotRetried(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: ToolOutput{ExitCode: -1, TimedOut: true}, err: ErrToolTimeout},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	_, err := d.fetchPageInfo(context.Background(), Request{Headers: sessionHeaders()}, dirs, retryPageURL)
	assertCode(t, err, CodePageResolveFailed)
	if !errors.Is(err, ErrToolTimeout) {
		t.Errorf("超时原因应当保留在错误链上: %v", err)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 1（超时不重试）", len(runner.calls))
	}
	assertNoConfigLeft(t, dirs)
}

// 输出被截断是"输出太大"，与会话头无关 → 只调用一次。
func TestFetchPageInfo_TruncatedIsNotRetried(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: ToolOutput{Stdout: []byte(minimalPageInfo), Truncated: true}},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	_, err := d.fetchPageInfo(context.Background(), Request{Headers: sessionHeaders()}, dirs, retryPageURL)
	assertCode(t, err, CodePageResolveFailed)
	if len(runner.calls) != 1 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 1（截断不重试）", len(runner.calls))
	}
	assertNoConfigLeft(t, dirs)
}

// 没有会话头就没有"去掉头"这件事 → 只调用一次，行为与今天完全一致。
func TestFetchPageInfo_NoHeadersIsNotRetried(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{{out: failureOut(1)}}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	_, err := d.fetchPageInfo(context.Background(), Request{}, dirs, retryPageURL)
	assertCode(t, err, CodePageResolveFailed)
	if len(runner.calls) != 1 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 1（无头不重试）", len(runner.calls))
	}
	if hasArg(runner.calls[0].Args, "--config-locations") {
		t.Fatalf("无头路径不该带 --config-locations: %v", runner.calls[0].Args)
	}
}

// 带会话头但第一次就成功 → 只调用一次，凭据照旧经配置文件传入。
func TestFetchPageInfo_HeadersSucceedOnFirstAttempt(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: ToolOutput{Stdout: []byte(minimalPageInfo)}},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	info, err := d.fetchPageInfo(context.Background(), Request{Headers: sessionHeaders()}, dirs, retryPageURL)
	if err != nil {
		t.Fatalf("第一次尝试应当成功: %v", err)
	}
	if info.ID != "abc" {
		t.Fatalf("解析结果 = %+v", info)
	}
	if len(runner.calls) != 1 {
		t.Fatalf("yt-dlp 调用次数 = %d，期望 1", len(runner.calls))
	}
	if argValue(runner.calls[0].Args, "--config-locations") == "" {
		t.Fatalf("attempt 1 应当带凭据配置: %v", runner.calls[0].Args)
	}
	assertNoConfigLeft(t, dirs)
}
