package media

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// 本文件覆盖 [17 §4.2]、[17 §4.3] 的实施契约与 [17 §4.5] 的测试意图：
// 跨源重定向从"普通网络错误"里分出来、落成不可重试的稳定码；失败日志带上
// `redirect_policy` 与 `proxy_mode` 两个稳定枚举，且两者都不含 URL/来源信息。
//
// 全部使用 `httptest` 本地假服务与临时目录，不依赖外网（[12 §5.2] 的 T2/T3）。

// redirectRequest 造一次"跳转目标请求"，用于直接测 [sameHostRedirectOnly]。
func redirectRequest(t *testing.T, rawURL string) *http.Request {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		t.Fatalf("构造重定向请求失败: %v", err)
	}
	return req
}

// redirectVia 造 `via` 链：策略只拿 `via[0]` 当"初始请求"，即"源"。
func redirectVia(t *testing.T, rawURL string) []*http.Request {
	t.Helper()
	return []*http.Request{redirectRequest(t, rawURL)}
}

// assertNoURL 断言一段用户可见/可进日志的文本不含 URL、主机名或签名参数
// （B-303 / B-722 / [12 §3.3] 的 E3）。
func assertNoURL(t *testing.T, what, text string, extra ...string) {
	t.Helper()
	forbidden := append([]string{"://", "http", "sign="}, extra...)
	for _, value := range forbidden {
		if value == "" {
			continue
		}
		if strings.Contains(text, value) {
			t.Errorf("%s 不得含 URL/来源信息，却出现 %q：%q", what, value, text)
		}
	}
}

// 跨源重定向（scheme、host、port 任一不同）必须中止，且返回**哨兵错误**——
// 上层要靠 errors.Is 分型，不能靠错误文本（[17 §4.2.3] 第 2/3 条）。
func TestSameHostRedirectOnly_CrossOriginRejects(t *testing.T) {
	cases := []struct {
		name        string
		origin      string
		destination string
	}{
		{"不同主机", "https://origin.example/media/a.mp4", "https://cdn.example/media/a.mp4"},
		{"不同 scheme", "https://origin.example/media/a.mp4", "http://origin.example/media/a.mp4"},
		{"不同端口", "https://origin.example:443/media/a.mp4", "https://origin.example:8443/media/a.mp4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sameHostRedirectOnly(redirectRequest(t, tc.destination), redirectVia(t, tc.origin))
			if err == nil {
				t.Fatal("跨源重定向必须中止")
			}
			if !errors.Is(err, errCrossOriginRedirect) {
				t.Fatalf("跨源拒绝必须是哨兵错误，实得 %v", err)
			}
			assertNoURL(t, "跨源拒绝的错误文本", err.Error(), tc.origin, tc.destination)
		})
	}
}

// 同 host、不同 port 仍必须拒绝（B-304 的关键落点，[05 §4.1]）：
// `net/http` 的默认策略只比主机名，本包的"源"必须含端口。
func TestSameHostRedirectOnly_DifferentPortRejects(t *testing.T) {
	origin := "http://127.0.0.1:18080/media"
	destination := "http://127.0.0.1:18081/media"

	err := sameHostRedirectOnly(redirectRequest(t, destination), redirectVia(t, origin))
	if err == nil {
		t.Fatal("同 host 不同 port 的重定向必须拒绝（安全策略不得放松）")
	}
	if !errors.Is(err, errCrossOriginRedirect) {
		t.Fatalf("同 host 不同 port 应落成跨源哨兵，实得 %v", err)
	}
}

// 同一来源内的重定向必须照常跟随——保护凭据不能变成"任何重定向都失败"
// （[17 §4.5] 第 3 行）。
func TestSameHostRedirectOnly_SameOriginFollows(t *testing.T) {
	cases := []struct {
		name        string
		origin      string
		destination string
	}{
		{"不同路径", "https://origin.example/media/a.mp4", "https://origin.example/media/b.mp4"},
		{"不同查询", "https://origin.example/media/a.mp4?sign=old", "https://origin.example/media/a.mp4?sign=new"},
		{"片段不同", "https://origin.example/media/a.mp4#t=1", "https://origin.example/media/a.mp4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := sameHostRedirectOnly(redirectRequest(t, tc.destination), redirectVia(t, tc.origin)); err != nil {
				t.Errorf("同源重定向必须放行，实得 %v", err)
			}
		})
	}

	// scheme / host 的比较是大小写不敏感的（URL 语法，见 sameHostRedirectOnly 的 EqualFold）：
	// 大小写不同不等于跨源，否则会把同源跳转误判成安全拒绝。
	req := &http.Request{URL: &url.URL{Scheme: "HTTPS", Host: "Origin.Example"}}
	via := []*http.Request{{URL: &url.URL{Scheme: "https", Host: "origin.example"}}}
	if err := sameHostRedirectOnly(req, via); err != nil {
		t.Errorf("scheme/host 大小写不同不算跨源，实得 %v", err)
	}
}

// 超过 MaxRedirects 跳**不算跨源**：不新增码，保持 download_failed
// （[17 §4.2.1] 的"不适用"行）。
func TestSameHostRedirectOnly_TooManyHopsStaysDownloadFailed(t *testing.T) {
	via := make([]*http.Request, MaxRedirects)
	for i := range via {
		via[i] = redirectRequest(t, "https://origin.example/hop")
	}

	err := sameHostRedirectOnly(redirectRequest(t, "https://origin.example/hop"), via)
	if err == nil {
		t.Fatal("超过跳数上限必须报错")
	}
	if errors.Is(err, errCrossOriginRedirect) {
		t.Fatal("超跳数是普通失败，不能落成跨源码")
	}
	if got := fetchErrorCode(err, CodeDownloadFailed); got != CodeDownloadFailed {
		t.Errorf("超跳数取码 = %s，期望 download_failed", got)
	}
}

// 洗错必须保住哨兵链、把跨源映射成稳定新码，且用户文案不含 URL
// （[17 §4.5] 第 4 行 + 补充要求的稳定性断言）。
func TestScrubURLError_CrossOriginMapsToStableCode(t *testing.T) {
	const secretURL = "https://cdn.example/media.mp4?sign=top-secret&token=abc"

	// net/http 的实际包装形状：*url.Error 的文本含完整签名 URL。
	raw := &url.Error{Op: "Get", URL: secretURL, Err: errCrossOriginRedirect}
	scrubbed := scrubURLError(raw)
	if !errors.Is(scrubbed, errCrossOriginRedirect) {
		t.Fatalf("洗错后丢失哨兵链: %v", scrubbed)
	}

	// 码是稳定枚举（[12 §3.1]）：这里钉住字符串，防被改名。
	if got, want := string(CodeRedirectCrossOrigin), "download_redirect_cross_origin"; got != want {
		t.Errorf("码 = %q，期望 %q", got, want)
	}
	if got := fetchErrorCode(scrubbed, CodeDownloadFailed); got != CodeRedirectCrossOrigin {
		t.Errorf("洗错后取码 = %s，期望 %s", got, CodeRedirectCrossOrigin)
	}

	// 不可重试（[05 §7.2]）：这是安全策略的主动拒绝，重试只会再被拒绝一次。
	if Retryable(CodeRedirectCrossOrigin) {
		t.Error("跨源重定向不得参与自动退避重试（Retryable）")
	}
	userErr := ErrorOf(CodeRedirectCrossOrigin, scrubbed)
	if RetryableError(userErr) {
		t.Error("跨源重定向不得参与自动退避重试（RetryableError）")
	}

	// 用户文案是契约值（[17 §4.2.1]），且不含 URL/路径/秘密（[05 §7.4]）。
	if got, want := userErr.Error(), "下载地址跳转到了不同来源，已中止以保护请求凭据"; got != want {
		t.Errorf("用户可见错误 = %q，期望 %q", got, want)
	}
	assertNoURL(t, "洗错后的错误文本", scrubbed.Error(), "cdn.example", "top-secret", secretURL)
	assertNoURL(t, "用户可见错误", userErr.Error(), "cdn.example", "top-secret", secretURL)
}

// 普通网络失败与超时仍是 download_failed，超时的 cause 保留"请求超时"
// （[17 §4.2.2] 分型矩阵；[17 §4.5] 第 7 行）。
func TestScrubURLError_NetworkStillDownloadFailed(t *testing.T) {
	const secretURL = "https://cdn.example/media.mp4?sign=top-secret"

	cases := []struct {
		name      string
		raw       error
		wantCause string
	}{
		{
			name: "连接失败",
			raw: &url.Error{Op: "Get", URL: secretURL,
				Err: errors.New("dial tcp 192.0.2.1:443: connect: connection refused")},
			wantCause: "网络错误",
		},
		{
			name:      "超时",
			raw:       &url.Error{Op: "Get", URL: secretURL, Err: context.DeadlineExceeded},
			wantCause: "请求超时",
		},
		{
			name:      "取消",
			raw:       &url.Error{Op: "Get", URL: secretURL, Err: context.Canceled},
			wantCause: "请求被取消",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scrubbed := scrubURLError(tc.raw)
			if got := scrubbed.Error(); got != tc.wantCause {
				t.Errorf("洗错后的错误 = %q，期望 %q", got, tc.wantCause)
			}
			if errors.Is(scrubbed, errCrossOriginRedirect) {
				t.Error("普通失败不得被当成跨源重定向")
			}
			if got := fetchErrorCode(scrubbed, CodeDownloadFailed); got != CodeDownloadFailed {
				t.Errorf("普通网络失败的码 = %s，期望 download_failed", got)
			}
			assertNoURL(t, "普通网络失败的洗错结果", scrubbed.Error(), "cdn.example", secretURL)
		})
	}

	// 端到端再钉一次：连不上服务时 Run 返回的仍是可重试的 download_failed。
	t.Run("端到端连接失败", func(t *testing.T) {
		server := startMedia(t, &fakeMedia{body: mediaBody(16)})
		deadURL := server.URL
		server.Close()

		dirs := newLayout(t, "plan-connect-refused")
		d := newDownloader(t, Options{})
		_, err := d.Run(context.Background(), dirs.request(deadURL, 0), nil)
		if err == nil {
			t.Fatal("连不上服务必须失败")
		}
		code, ok := CodeOf(err)
		if !ok || code != CodeDownloadFailed {
			t.Fatalf("码 = %q（ok=%v），期望 download_failed", code, ok)
		}
		if !Retryable(code) {
			t.Error("普通网络失败必须可重试（[05 §7.1]）")
		}
	})
}

// 直链取字节遇到跨源重定向时，计划错误码必须是新的不可重试码
// （[17 §4.5] 第 5 行）。用两个本地端口不同的 httptest 服务构造"同 host 不同 port"。
func TestDownloadDirect_CrossOriginRedirectFailsWithNewCode(t *testing.T) {
	body := mediaBody(128)
	target := &fakeMedia{body: body}
	targetServer := startMedia(t, target)
	redirectServer := startMedia(t, &fakeMedia{redirectTo: targetServer.URL})

	dirs := newLayout(t, "plan-cross-origin-code")
	d := newDownloader(t, Options{})
	_, err := d.Run(context.Background(), dirs.request(redirectServer.URL, int64(len(body))), nil)
	if err == nil {
		t.Fatal("跨源重定向必须失败")
	}
	if !errors.Is(err, errCrossOriginRedirect) {
		t.Errorf("错误链里应能认出哨兵（供上层分型）: %v", err)
	}
	code, ok := CodeOf(err)
	if !ok || code != CodeRedirectCrossOrigin {
		t.Fatalf("码 = %q（ok=%v），期望 %s", code, ok, CodeRedirectCrossOrigin)
	}
	if Retryable(code) || RetryableError(err) {
		t.Error("跨源重定向不得进入自动重试（[17 §4.2.1]）")
	}
	if got, want := err.Error(), "下载地址跳转到了不同来源，已中止以保护请求凭据"; got != want {
		t.Errorf("用户可见错误 = %q，期望 %q", got, want)
	}
	assertNoURL(t, "用户可见错误", err.Error(), redirectServer.URL, targetServer.URL)
	if got := target.requestCount(); got != 0 {
		t.Errorf("跨源跳转在发出请求前就该被拒绝，目标服务却被访问了 %d 次", got)
	}
}

// 每条 event=download_failed 都必须带 redirect_policy 与 proxy_mode 两个稳定枚举，
// 且日志里不出现完整 URL（[17 §4.3] 的 R1/R3；[17 §4.5] 第 6 行）。
func TestDownloadFailureLog_HasRedirectAndProxyFields(t *testing.T) {
	cases := []struct {
		name     string
		opts     Options
		wantMode string
	}{
		{"注入系统代理", Options{ProxyMode: ProxyModeSystem}, "system"},
		{"未注入按直连", Options{}, "direct"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureDownloadLogs(t)

			body := mediaBody(64)
			targetServer := startMedia(t, &fakeMedia{body: body})
			redirectServer := startMedia(t, &fakeMedia{redirectTo: targetServer.URL})

			dirs := newLayout(t, "plan-failure-log")
			d := newDownloader(t, tc.opts)
			if _, err := d.Run(context.Background(),
				dirs.request(redirectServer.URL, int64(len(body))), nil); err == nil {
				t.Fatal("跨源重定向必须失败")
			}

			line := downloadFailedLine(t, logs)
			for _, want := range []string{
				"event=download_failed",
				"code=download_redirect_cross_origin",
				"redirect_policy=" + RedirectPolicySameRegistrableDomain,
				"proxy_mode=" + tc.wantMode,
				"plan_id=plan-failure-log",
				"cause=",
			} {
				if !strings.Contains(line, want) {
					t.Errorf("失败日志缺字段 %q：%s", want, line)
				}
			}
			assertNoURL(t, "失败日志行", line, redirectServer.URL, targetServer.URL)
		})
	}
}

// 重定向超过 MaxRedirects 跳时，计划错误码仍是 download_failed（端到端；
// [17 §4.2.1] "不适用"行与 [17 §4.2.2] 分型矩阵）。
func TestRunDirect_RedirectLoopStaysDownloadFailed(t *testing.T) {
	var server *httptestServer
	server = newHTTPTestServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, server.URL+"/loop", http.StatusFound)
	}))

	dirs := newLayout(t, "plan-loop-code")
	d := newDownloader(t, Options{})
	_, err := d.Run(context.Background(), dirs.request(server.URL+"/loop", 0), nil)
	if err == nil {
		t.Fatal("无限重定向必须报错")
	}
	code, ok := CodeOf(err)
	if !ok || code != CodeDownloadFailed {
		t.Fatalf("码 = %q（ok=%v），期望 download_failed", code, ok)
	}
	if errors.Is(err, errCrossOriginRedirect) {
		t.Error("超跳数不是跨源，错误链里不应出现跨源哨兵")
	}
	if !Retryable(code) {
		t.Error("超跳数保持可重试的 download_failed（[17 §4.2.1]）")
	}
}

// [17 §4.3] R1：结构体默认值也必须是合法枚举，不允许空串/unknown。
func TestFailureObservability_NormalizesDefaults(t *testing.T) {
	want := FailureObservability{RedirectPolicy: RedirectPolicySameRegistrableDomain, ProxyMode: ProxyModeDirect}

	var zero FailureObservability
	if got := zero.normalized(); got != want {
		t.Errorf("零值归一化 = %+v，期望 %+v", got, want)
	}

	unknown := FailureObservability{RedirectPolicy: "unknown", ProxyMode: "unknown"}
	if got := unknown.normalized(); got != want {
		t.Errorf("非法值归一化 = %+v，期望 %+v", got, want)
	}

	// 构造期就要归一化：调用方传了非法观测值，日志字段也不能是空串/unknown。
	d := newDownloader(t, Options{ProxyMode: "unknown"})
	if d.obs != want {
		t.Errorf("构造后的观测字段 = %+v，期望 %+v", d.obs, want)
	}
}

// captureDownloadLogs 把默认 slog 换成写内存的文本处理器，返回可读缓冲。
//
// [logFailure] 走包级 slog（[12 §4.1] 的标准输出）：测试必须抓住它，才能断言
// 观测字段真的落进了日志——只看内存里的错误码无法证明日志符合 [17 §4.3]。
func captureDownloadLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buffer bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buffer, &slog.HandlerOptions{Level: slog.LevelWarn})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buffer
}

// downloadFailedLine 从捕获的日志里找出 event=download_failed 的那一行。
func downloadFailedLine(t *testing.T, buffer *bytes.Buffer) string {
	t.Helper()
	for _, line := range strings.Split(buffer.String(), "\n") {
		if strings.Contains(line, "event=download_failed") {
			return line
		}
	}
	t.Fatalf("日志里没有 event=download_failed：\n%s", buffer.String())
	return ""
}
