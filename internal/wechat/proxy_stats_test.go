package wechat

import (
	"bufio"
	"crypto/tls"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 代理侧计数（[04 §3.3.6.1]、[06 §7.6.3]）与 set_upstream 热替换（[04 §5.2]、[11 T-WX-22]）。
//
// 网络只用本地假源站与本地假上游（[12 §5.2] T3），不碰真实站点。

// newCountingProxy 起一个把"源站"指到本地假服务的代理，返回代理本体与监听地址。
func newCountingProxy(t *testing.T, origin *httptest.Server, emitter Emitter) (*Proxy, string) {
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
	return proxy, address
}

// TestProxy_ProxyStatsOnlyCounts 覆盖 [11 T-WX-23]：十项齐全、只计数、可达。
func TestProxy_ProxyStatsOnlyCounts(t *testing.T) {
	origin := newOriginServer(t)
	proxy, address := newCountingProxy(t, origin, &recordingEmitter{})

	// 页面（HTML 注入）+ 脚本（插桩）+ bridge 投递。
	page := dialIntercepted(t, address, "page.example.test")
	if status, body := requestOver(t, page, "GET", "page.example.test", "/", ""); status != 200 {
		t.Fatalf("页面应 200，实际 %d（%s）", status, body)
	}
	_ = page.Close()

	script := dialIntercepted(t, address, "page.example.test")
	if status, body := requestOver(t, script, "GET", "page.example.test", "/finder.js", ""); status != 200 {
		t.Fatalf("脚本应 200，实际 %d（%s）", status, body)
	}
	_ = script.Close()

	bridge := dialIntercepted(t, address, "page.example.test")
	if status, body := requestOver(t, bridge, "GET", "page.example.test", BridgePath+"?token=sess01", ""); status != 200 {
		t.Fatalf("bridge 应 200，实际 %d（%s）", status, body)
	}
	_ = bridge.Close()

	stats := proxy.ProxyStats()
	if stats.TLSIntercepted < 3 {
		t.Errorf("tlsIntercepted = %d，期望至少 3（三条连接都终止了 TLS）", stats.TLSIntercepted)
	}
	if stats.HTMLInjected != 1 {
		t.Errorf("htmlInjected = %d，期望 1", stats.HTMLInjected)
	}
	if stats.ScriptsInstrumented != 1 {
		t.Errorf("scriptsInstrumented = %d，期望 1", stats.ScriptsInstrumented)
	}
	if stats.BridgeServed != 1 {
		t.Errorf("bridgeServed = %d，期望 1", stats.BridgeServed)
	}
	if stats.ConnectionsHandled < 3 {
		t.Errorf("connectionsHandled = %d，期望至少 3", stats.ConnectionsHandled)
	}
	if stats.TLSFailed != 0 || stats.UpstreamFailures != 0 {
		t.Errorf("顺利路径不该有失败计数: tlsFailed=%d upstreamFailures=%d", stats.TLSFailed, stats.UpstreamFailures)
	}
	if stats.ActiveConnections < 0 || stats.PeakConnections < stats.ActiveConnections {
		t.Errorf("活动/峰值连接数不合法: active=%d peak=%d", stats.ActiveConnections, stats.PeakConnections)
	}
}

// bridge 的 403（会话不匹配）**不算**投递成功（[04 §3.3.6.1]）。
func TestProxy_BridgeMismatchIsNotCounted(t *testing.T) {
	proxy := newTestProxy(t, nil, nil, &recordingEmitter{})
	client, server := net.Pipe()
	defer client.Close()
	head := requestHead{Method: "GET", Target: BridgePath + "?token=other", Proto: "HTTP/1.1"}
	go func() {
		proxy.serveBridge(server, head)
		_ = server.Close()
	}()
	if _, err := io.ReadAll(client); err != nil {
		t.Fatalf("读取应答失败: %v", err)
	}
	if served := proxy.ProxyStats().BridgeServed; served != 0 {
		t.Errorf("会话不匹配的 403 不该计入 bridgeServed，实际 %d", served)
	}
}

// TestProxy_SetUpstreamShapes 覆盖 [04 §5.2] 的形状校验：只接受 `http://host:port` 或空串。
func TestProxy_SetUpstreamShapes(t *testing.T) {
	proxy := newTestProxy(t, nil, nil, &recordingEmitter{})

	valid := []string{"http://127.0.0.1:8080", "HTTP://127.0.0.1:8080", "", "   "}
	for _, raw := range valid {
		if err := proxy.SetUpstream(raw); err != nil {
			t.Errorf("SetUpstream(%q) 应成功，实际 %v", raw, err)
		}
	}

	invalid := []string{"ftp://127.0.0.1:8080", "http://127.0.0.1", "http://127.0.0.1:0", "127.0.0.1:8080", "http://"}
	for _, raw := range invalid {
		if err := proxy.SetUpstream(raw); err == nil {
			t.Errorf("SetUpstream(%q) 应被拒绝（形状非法）", raw)
		}
	}
}

// TestProxy_SetUpstreamAffectsOnlyNewConnections 覆盖 [11 T-WX-22] 的「热替换生效」条：
// 替换之后新建的连接走新上游，替换之前的连接不被强制断开。
func TestProxy_SetUpstreamAffectsOnlyNewConnections(t *testing.T) {
	first := newFakeUpstream(t)
	second := newFakeUpstream(t)

	proxy := newTestProxy(t, nil, nil, &recordingEmitter{})
	if err := proxy.SetUpstream(first.address(t)); err != nil {
		t.Fatalf("设置第一个上游失败: %v", err)
	}

	// 第一条连接：走第一个上游。
	oldConn, err := proxy.dialPlain("page.example.test", 80)
	if err != nil {
		t.Fatalf("经第一个上游建连失败: %v", err)
	}
	defer oldConn.Close()
	if got := first.waitConnect(t); got != "page.example.test:80" {
		t.Errorf("第一个上游收到的 CONNECT = %q", got)
	}

	if err := proxy.SetUpstream(second.address(t)); err != nil {
		t.Fatalf("热替换上游失败: %v", err)
	}

	// 旧连接仍在（没有被强制断开），新连接走第二个上游。
	if _, err := io.WriteString(oldConn, "ping"); err != nil {
		t.Fatalf("热替换不该断开已建立的连接: %v", err)
	}
	newConn, err := proxy.dialPlain("page.example.test", 80)
	if err != nil {
		t.Fatalf("经第二个上游建连失败: %v", err)
	}
	defer newConn.Close()
	if got := second.waitConnect(t); got != "page.example.test:80" {
		t.Errorf("第二个上游收到的 CONNECT = %q", got)
	}
	if extra := first.connectCount(); extra != 1 {
		t.Errorf("第一个上游不该再收到新连接，实际 %d 条", extra)
	}
}

// TestProxy_UpstreamFailureIsCounted：上游建连失败计入 upstreamFailures（[04 §3.3.6.1]）。
func TestProxy_UpstreamFailureIsCounted(t *testing.T) {
	proxy := newTestProxy(t, nil, nil, &recordingEmitter{})
	// 指向一个已经关闭的本地端口：CONNECT 必然失败。
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("申请端口失败: %v", err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	if err := proxy.SetUpstream("http://" + address); err != nil {
		t.Fatalf("设置上游失败: %v", err)
	}
	if _, dialErr := proxy.dialPlain("page.example.test", 80); dialErr == nil {
		t.Fatal("上游不可达时必须失败")
	}
	if failures := proxy.ProxyStats().UpstreamFailures; failures != 1 {
		t.Errorf("upstreamFailures = %d，期望 1", failures)
	}
}

// fakeUpstream 是本地假上游代理：接受 CONNECT 并记下目标。
type fakeUpstream struct {
	listener net.Listener
	connects chan string
	mu       chan struct{} // 长度为 1 的信号量，仅用于串行化计数读取
	seen     int
}

func newFakeUpstream(t *testing.T) *fakeUpstream {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("假上游监听失败: %v", err)
	}
	upstream := &fakeUpstream{listener: listener, connects: make(chan string, 8), mu: make(chan struct{}, 1)}
	upstream.mu <- struct{}{}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go upstream.serve(conn)
		}
	}()
	return upstream
}

func (u *fakeUpstream) serve(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	line, err := reader.ReadString('\n')
	if err != nil {
		return
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	u.connects <- fields[1]
	<-u.mu
	u.seen++
	u.mu <- struct{}{}
	// 保持连接：热替换不该断开已建立的连接（[11 T-WX-22]）。
	_, _ = io.Copy(io.Discard, reader)
}

func (u *fakeUpstream) address(t *testing.T) string {
	t.Helper()
	return "http://" + u.listener.Addr().String()
}

func (u *fakeUpstream) waitConnect(t *testing.T) string {
	t.Helper()
	select {
	case target := <-u.connects:
		return target
	case <-time.After(3 * time.Second):
		t.Fatal("假上游没有收到 CONNECT")
		return ""
	}
}

func (u *fakeUpstream) connectCount() int {
	<-u.mu
	count := u.seen
	u.mu <- struct{}{}
	return count
}
