package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/platform"
)

// sampleDebugEntry 是一条最小但形状真实的调试快照：字段名与扩展侧
// extension/js/debug-capture-logic.js 的 buildSnapshot 输出一致。
const sampleDebugEntry = `{"schema":2,"captureMode":"full","capturedAt":"2026-10-17T12:00:00.000Z","page":{"url":"https://www.bilibili.com/video/BV1xx?sign=secret"},"adapter":{"id":"bilibili"}}`

// newDebugCaptureServer 装配一个落盘目录指向 t.TempDir() 的 Server。
//
// 不用 newServer：那条路径会把 debug/ 默认落到测试进程的 %LOCALAPPDATA%
// （TestMain 已重定向到临时目录，但用例之间会共用同一个目录，互相看不到
// "本次写了什么"）。这里给每个用例独立的目录，断言才能精确。
func newDebugCaptureServer(t *testing.T) (*Server, http.Handler, string) {
	t.Helper()

	dir := t.TempDir()
	srv, err := New(Options{Service: &stubService{}, OriginWhitelist: testOrigin, DebugCaptureDir: dir})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	return srv, srv.handler, dir
}

// debugCaptureResult 是 `POST /api/debug/capture` 成功响应的 data。
type debugCaptureResult struct {
	Accepted bool   `json:"accepted"`
	Bytes    int64  `json:"bytes"`
	File     string `json:"file"`
}

func decodeDebugCaptureResult(t *testing.T, payload []byte) debugCaptureResult {
	t.Helper()

	var result debugCaptureResult
	if err := json.Unmarshal(decodeSuccess(t, payload), &result); err != nil {
		t.Fatalf("解析 data 失败: %v（原文 %q）", err, payload)
	}
	return result
}

func TestDebugCaptureWritesJSONL(t *testing.T) {
	_, handler, dir := newDebugCaptureServer(t)

	res, payload := doRequest(t, handler, http.MethodPost, PathDebugCapture, testOrigin, []byte(sampleDebugEntry))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码=%d，期望 200；响应 %q", res.StatusCode, payload)
	}

	result := decodeDebugCaptureResult(t, payload)
	if !result.Accepted {
		t.Fatalf("accepted 应为 true：%q", payload)
	}
	if result.Bytes != int64(len(sampleDebugEntry)+1) {
		t.Fatalf("bytes=%d，期望 %d", result.Bytes, len(sampleDebugEntry)+1)
	}
	if !strings.HasPrefix(result.File, "capture-") || !strings.HasSuffix(result.File, ".jsonl") {
		t.Fatalf("文件名不合法：%q", result.File)
	}

	content, err := os.ReadFile(filepath.Join(dir, result.File))
	if err != nil {
		t.Fatalf("读取落盘文件失败: %v", err)
	}
	if string(content) != sampleDebugEntry+"\n" {
		t.Fatalf("落盘内容不匹配：%q", content)
	}

	// 响应不得回显绝对路径：它可能含用户名（[12 §4.3]、[04 §2.4] 的 E3）。
	if strings.Contains(string(payload), strings.ReplaceAll(dir, `\`, `\\`)) {
		t.Fatalf("成功响应泄漏了落盘绝对路径：%q", payload)
	}
}

func TestDebugCaptureAcceptsLargeSnapshot(t *testing.T) {
	_, handler, _ := newDebugCaptureServer(t)

	// ~900 KB：接近扩展侧 960 KB 的裁剪预算，同时验证外层 bodyLimitMiddleware
	// 对调试端点放行 1 MB（而不是通用 256 KB）。
	entry := []byte(`{"schema":2,"pad":"` + strings.Repeat("a", 900<<10) + `"}`)
	res, payload := doRequest(t, handler, http.MethodPost, PathDebugCapture, testOrigin, entry)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码=%d，期望 200；响应 %q", res.StatusCode, payload)
	}
	result := decodeDebugCaptureResult(t, payload)
	if !result.Accepted || result.Bytes != int64(len(entry)+1) {
		t.Fatalf("大载荷写入结果异常：%+v", result)
	}
}

func TestDebugCaptureRejectsBadJSON(t *testing.T) {
	_, handler, dir := newDebugCaptureServer(t)

	res, payload := doRequest(t, handler, http.MethodPost, PathDebugCapture, testOrigin, []byte(`{"schema":`))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("状态码=%d，期望 400；响应 %q", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != CodeInvalidRequest {
		t.Fatalf("错误码=%q，期望 %q", code, CodeInvalidRequest)
	}
	assertNoFiles(t, dir)
}

func TestDebugCaptureRejectsNonObject(t *testing.T) {
	_, handler, dir := newDebugCaptureServer(t)

	for _, body := range []string{`[1,2,3]`, `"hello"`, `null`, `0`} {
		res, payload := doRequest(t, handler, http.MethodPost, PathDebugCapture, testOrigin, []byte(body))
		if res.StatusCode != http.StatusBadRequest {
			t.Fatalf("载荷 %q 的状态码=%d，期望 400", body, res.StatusCode)
		}
		if code := decodeError(t, payload).Code; code != CodeInvalidRequest {
			t.Fatalf("载荷 %q 的错误码=%q，期望 %q", body, code, CodeInvalidRequest)
		}
	}
	assertNoFiles(t, dir)
}

func TestDebugCaptureRejectsEmptyBody(t *testing.T) {
	_, handler, dir := newDebugCaptureServer(t)

	res, payload := doRequest(t, handler, http.MethodPost, PathDebugCapture, testOrigin, []byte("   "))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("状态码=%d，期望 400；响应 %q", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != CodeInvalidRequest {
		t.Fatalf("错误码=%q，期望 %q", code, CodeInvalidRequest)
	}
	assertNoFiles(t, dir)
}

func TestDebugCaptureRejectsOversizedEntry(t *testing.T) {
	_, handler, dir := newDebugCaptureServer(t)

	// 超过端点 1 MB 上限：必须由端点自己拒绝，且错误码是
	// request_too_large（[04 §2.4]）。外层中间件同样放行到 1 MB。
	body := []byte(`{"pad":"` + strings.Repeat("a", (1<<20)+1) + `"}`)
	res, payload := doRequest(t, handler, http.MethodPost, PathDebugCapture, testOrigin, body)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("状态码=%d，期望 413；响应 %q", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != CodeRequestTooLarge {
		t.Fatalf("错误码=%q，期望 %q", code, CodeRequestTooLarge)
	}
	assertNoFiles(t, dir)
}

func TestDebugCaptureRequiresClientIdentity(t *testing.T) {
	_, handler, dir := newDebugCaptureServer(t)

	// 无 Origin、无 X-Liudi-Client：originGate 的拒绝分支（[04 §2.2]）。
	res, payload := doRequest(t, handler, http.MethodPost, PathDebugCapture, "", []byte(sampleDebugEntry))
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("状态码=%d，期望 403；响应 %q", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != CodeForbiddenOrigin {
		t.Fatalf("错误码=%q，期望 %q", code, CodeForbiddenOrigin)
	}
	assertNoFiles(t, dir)
}

func TestDebugCaptureAcceptsClientHeaderWithoutOrigin(t *testing.T) {
	_, handler, _ := newDebugCaptureServer(t)

	// 扩展的真实形状：CORS-exempt 请求不带 Origin，只带 X-Liudi-Client: 1。
	req := httptest.NewRequest(http.MethodPost, PathDebugCapture, strings.NewReader(sampleDebugEntry))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(ClientHeaderName, ClientHeaderValue)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码=%d，期望 200", res.StatusCode)
	}
}

func TestDebugCaptureRejectsWrongContentType(t *testing.T) {
	_, handler, dir := newDebugCaptureServer(t)

	req := httptest.NewRequest(http.MethodPost, PathDebugCapture, strings.NewReader(sampleDebugEntry))
	req.Header.Set("Origin", testOrigin)
	req.Header.Set("Content-Type", "text/plain")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()

	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("状态码=%d，期望 400", res.StatusCode)
	}
	assertNoFiles(t, dir)
}

func TestDebugCaptureMethodNotAllowed(t *testing.T) {
	_, handler, _ := newDebugCaptureServer(t)

	res, payload := doRequest(t, handler, http.MethodGet, PathDebugCapture, testOrigin, nil)
	if res.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("状态码=%d，期望 405；响应 %q", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != CodeMethodNotAllowed {
		t.Fatalf("错误码=%q，期望 %q", code, CodeMethodNotAllowed)
	}
	if allow := res.Header.Get("Allow"); !strings.Contains(allow, http.MethodPost) {
		t.Fatalf("405 的 Allow 头应包含 POST，实际 %q", allow)
	}
}

func TestDebugCaptureDefaultsToDataDir(t *testing.T) {
	srv, err := New(Options{Service: &stubService{}, OriginWhitelist: testOrigin})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	want, err := platform.DebugCaptureDir()
	if err != nil {
		t.Fatalf("取默认目录失败: %v", err)
	}
	if got := srv.debug.Dir(); got != want {
		t.Fatalf("默认落盘目录=%q，期望 %q", got, want)
	}
}

// assertNoFiles 断言目录里没有生成任何调试文件（拒绝路径不得产生副作用）。
func assertNoFiles(t *testing.T, dir string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取调试目录失败: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("拒绝路径不应落盘，目录里有 %d 个文件", len(entries))
	}
}
