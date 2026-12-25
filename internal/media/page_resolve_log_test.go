package media

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

// 本文件钉住 P4 解析尝试日志的**安全边界**（B-722 / B-303）：
// 日志必须能回答「跑了几次、第二次带没带头、退出码是多少」，
// 同时绝不出现请求头的值、yt-dlp 的 stderr、页面地址、媒体地址或签名参数。

// captureSlog 把默认 logger 换成写进缓冲区的文本 handler，跑完再换回去。
func captureSlog(t *testing.T, run func()) string {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(previous)
	run()
	return buf.String()
}

// 带会话头失败 → 去头重试成功：两次尝试各留一条日志，且秘密一个都不许出现。
func TestFetchPageInfo_LogsAttemptsWithoutSecrets(t *testing.T) {
	headers := http.Header{
		"Cookie":     {"SESSION=TOPSECRETVALUE"},
		"User-Agent": {"UA-SECRET-VALUE"},
		"Referer":    {"https://secret.example/watch?sign=abcdef"},
	}
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: failureOut(1)},
		{out: ToolOutput{Stdout: []byte(minimalPageInfo)}},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	var err error
	logs := captureSlog(t, func() {
		_, err = d.fetchPageInfo(
			context.Background(),
			Request{PlanID: "p_log", Headers: headers},
			dirs, retryPageURL,
		)
	})
	if err != nil {
		t.Fatalf("第二次尝试应当成功: %v", err)
	}

	if got := strings.Count(logs, "event=page_resolve_attempt"); got != 2 {
		t.Fatalf("解析尝试日志条数 = %d，期望 2：%s", got, logs)
	}
	for _, want := range []string{
		"plan_id=p_log",
		"attempt=1", "with_runtime_headers=true", "exit_code=1", "outcome=exit_failure",
		"attempt=2", "with_runtime_headers=false", "outcome=ok",
		"header_names=",
	} {
		if !strings.Contains(logs, want) {
			t.Errorf("日志缺少 %q：%s", want, logs)
		}
	}
	for _, secret := range []string{
		"TOPSECRETVALUE", "UA-SECRET-VALUE", "secret.example", "sign=abcdef",
		retrySecret, "signature=b7f3SECRET", retryPageURL,
	} {
		if strings.Contains(logs, secret) {
			t.Errorf("日志不得含 %q：%s", secret, logs)
		}
	}
}

// 不带会话头时只有一次尝试，日志也只留一条（无头路径不得多跑）。
func TestFetchPageInfo_LogsSingleAttemptWithoutHeaders(t *testing.T) {
	runner := &scriptedYtDlp{scripts: []retryScript{
		{out: ToolOutput{Stdout: []byte(minimalPageInfo)}},
	}}
	d := newRetryDownloader(t, runner, nil)
	dirs := retryDirs(t)

	var err error
	logs := captureSlog(t, func() {
		_, err = d.fetchPageInfo(context.Background(), Request{PlanID: "p_log2"}, dirs, retryPageURL)
	})
	if err != nil {
		t.Fatalf("无头解析应当成功: %v", err)
	}
	if got := strings.Count(logs, "event=page_resolve_attempt"); got != 1 {
		t.Fatalf("解析尝试日志条数 = %d，期望 1：%s", got, logs)
	}
	if strings.Contains(logs, "header_names=") {
		t.Errorf("无头尝试不得带 header_names：%s", logs)
	}
}
