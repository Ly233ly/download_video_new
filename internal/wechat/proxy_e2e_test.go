package wechat

import (
	"bufio"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newOriginServer 是本地假源站（[12 §5.2] T3：网络测试只用本地假服务）。
func newOriginServer(t *testing.T) *httptest.Server {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/":
			writer.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = writer.Write([]byte("<html><head><script src=\"/finder.js\"></script></head><body>hi</body></html>"))
		case "/finder.js":
			writer.Header().Set("Content-Type", "application/javascript; charset=utf-8")
			_, _ = writer.Write([]byte("var o={finderGetCommentDetail(a){return a}};"))
		default:
			http.NotFound(writer, request)
		}
	}))
	t.Cleanup(server.Close)
	return server
}

// newInterceptedProxy 启动一个把"源站"指到本地假服务的代理，返回监听地址。
func newInterceptedProxy(t *testing.T, origin *httptest.Server, emitter Emitter) string {
	t.Helper()
	proxy := newTestProxy(t, nil, nil, emitter)
	originAddr := strings.TrimPrefix(origin.URL, "https://")
	proxy.dialOverride = func(string, int) (net.Conn, error) {
		return net.DialTimeout("tcp", originAddr, 2*time.Second)
	}
	proxy.originTLS = &tls.Config{InsecureSkipVerify: true}
	address, err := proxy.Start(0)
	if err != nil {
		t.Fatalf("启动代理失败: %v", err)
	}
	t.Cleanup(proxy.Stop)
	return address
}

// dialIntercepted 走一次 CONNECT 并对代理侧终止后的 TLS 建立客户端会话。
func dialIntercepted(t *testing.T, proxyAddr, host string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", proxyAddr, 2*time.Second)
	if err != nil {
		t.Fatalf("连接代理失败: %v", err)
	}
	request := "CONNECT " + host + ":443 HTTP/1.1\r\nHost: " + host + ":443\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatalf("发送 CONNECT 失败: %v", err)
	}
	reader := bufio.NewReader(conn)
	head, err := readHead(reader, maxHeaderBytes)
	if err != nil {
		t.Fatalf("读取 CONNECT 应答失败: %v", err)
	}
	response, err := parseResponseHead(head)
	if err != nil || response.Status != 200 {
		t.Fatalf("CONNECT 应被接受: %v %+v", err, response)
	}
	// 服务端此时只写了应答头，不会有提前到达的字节，直接在同一 conn 上做 TLS 握手。
	tlsConn := tls.Client(conn, &tls.Config{ServerName: host, InsecureSkipVerify: true})
	if err := tlsConn.Handshake(); err != nil {
		t.Fatalf("与代理握手失败: %v", err)
	}
	return tlsConn
}

// requestOver 在该连接上发一个请求并读完应答（代理一律 Connection: close）。
func requestOver(t *testing.T, conn net.Conn, method, host, path, body string) (int, string) {
	t.Helper()
	var builder strings.Builder
	builder.WriteString(method + " " + path + " HTTP/1.1\r\n")
	builder.WriteString("Host: " + host + "\r\n")
	builder.WriteString("Connection: close\r\n")
	if body != "" {
		builder.WriteString("Content-Type: application/json\r\n")
		fmt.Fprintf(&builder, "Content-Length: %d\r\n", len(body))
	}
	builder.WriteString("\r\n")
	builder.WriteString(body)
	if _, err := io.WriteString(conn, builder.String()); err != nil {
		t.Fatalf("发送请求失败: %v", err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("读取应答失败: %v", err)
	}
	defer response.Body.Close()
	payload, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatalf("读取应答体失败: %v", err)
	}
	return response.StatusCode, string(payload)
}

// TestProxy_EndToEndInjectsBridgeAndInstruments 是端到端链路：
// CONNECT → 终止 TLS → 转发源站 → 注入 bridge / 插桩脚本 / 本地投递 / 拦截上报。
func TestProxy_EndToEndInjectsBridgeAndInstruments(t *testing.T) {
	origin := newOriginServer(t)
	emitter := &recordingEmitter{}
	address := newInterceptedProxy(t, origin, emitter)

	// 1) 页面 HTML：注入 bridge 并给已引用的 .js 追加会话参数。
	page := dialIntercepted(t, address, "page.example.test")
	status, body := requestOver(t, page, "GET", "page.example.test", "/", "")
	_ = page.Close()
	if status != 200 {
		t.Fatalf("页面应 200，实际 %d（%s）", status, body)
	}
	if !strings.Contains(body, "src=\"/__download_station_wechat__/bridge.js?token=sess01\"") {
		t.Fatalf("页面必须注入 bridge 脚本：%s", body)
	}
	if !strings.Contains(body, "/finder.js?__download_station_session=sess01") {
		t.Fatalf("已引用脚本必须追加破缓存参数：%s", body)
	}

	// 2) 脚本：finder* 方法必须被插桩。
	script := dialIntercepted(t, address, "page.example.test")
	status, body = requestOver(t, script, "GET", "page.example.test", "/finder.js", "")
	_ = script.Close()
	if status != 200 {
		t.Fatalf("脚本应 200，实际 %d", status)
	}
	if !strings.Contains(body, ObserveGlobal+"("+observeResultName+",\"finderGetCommentDetail\"") {
		t.Fatalf("脚本未被插桩：%s", body)
	}

	// 3) 本地投递 bridge.js（不转发）。
	asset := dialIntercepted(t, address, "page.example.test")
	status, body = requestOver(t, asset, "GET", "page.example.test", BridgePath+"?token=sess01", "")
	_ = asset.Close()
	if status != 200 || !strings.Contains(body, "sess01") {
		t.Fatalf("bridge.js 本地投递失败：%d", status)
	}

	// 4) 拦截上报并立即应答（不等主进程）。
	report := dialIntercepted(t, address, "page.example.test")
	status, body = requestOver(t, report, "POST", "page.example.test", CandidatePath+"?token=sess01", sampleCandidateBody)
	_ = report.Close()
	if status != 200 {
		t.Fatalf("上报应 200，实际 %d（%s）", status, body)
	}
	if !strings.Contains(body, "\"action\":\"candidate\"") || !strings.Contains(body, "\"variants\"") {
		t.Fatalf("candidate 应答形状不符：%s", body)
	}
	if len(emitter.candidates) != 1 {
		t.Fatalf("应发出 1 个 candidate 事件，实际 %d", len(emitter.candidates))
	}
}

// TestProxy_EndToEndRejectsWrongToken 保证拦截层不把页面请求当可信来源。
func TestProxy_EndToEndRejectsWrongToken(t *testing.T) {
	origin := newOriginServer(t)
	address := newInterceptedProxy(t, origin, nil)
	conn := dialIntercepted(t, address, "page.example.test")
	defer conn.Close()
	status, body := requestOver(t, conn, "POST", "page.example.test", CandidatePath+"?token=wrong", sampleCandidateBody)
	if status != 403 {
		t.Fatalf("错误 token 必须 403，实际 %d", status)
	}
	if !strings.Contains(body, CodeSessionMismatch) {
		t.Fatalf("失败应答应带 capture_session_mismatch：%s", body)
	}
}
