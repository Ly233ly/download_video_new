package wechat

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	proxysupport "github.com/Ly233ly/download_video_new/internal/proxy"
)

// staticCertificateProvider 是测试用的证书能力：固定返回一对自签证书。
type staticCertificateProvider struct {
	leaf PreparedCertificate
	err  error
}

func (p staticCertificateProvider) Prepare(string, []string) (PreparedCertificate, error) {
	return p.leaf, p.err
}

// fakeProxyBackend 是**内存**系统代理后端：测试绝不触碰真实注册表（[12 §5.2] T2）。
type fakeProxyBackend struct {
	mu       sync.Mutex
	settings proxysupport.Settings
	writes   []proxysupport.Settings
}

func (b *fakeProxyBackend) Read() (proxysupport.Settings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings, nil
}

func (b *fakeProxyBackend) Write(settings proxysupport.Settings) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.writes = append(b.writes, settings)
	b.settings = settings
	return nil
}

func (b *fakeProxyBackend) lastWrite() (proxysupport.Settings, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.writes) == 0 {
		return proxysupport.Settings{}, false
	}
	return b.writes[len(b.writes)-1], true
}

// childHarness 是管道级测试夹具：写 stdin、读 stdout 的每条 JSON。
type childHarness struct {
	child       *Child
	stdin       *io.PipeWriter
	lines       chan map[string]any
	exited      chan error
	pending     []map[string]any
	backend     *fakeProxyBackend
	restorePath string
}

func newChildHarness(t *testing.T, opts Options) *childHarness {
	t.Helper()
	inReader, inWriter := io.Pipe()
	outReader, outWriter := io.Pipe()
	if opts.Certificates == nil {
		opts.Certificates = staticCertificateProvider{leaf: newTestCertificate(t, "page.example.test", "*.page.example.test")}
	}
	if opts.ProxyBackend == nil {
		opts.ProxyBackend = &fakeProxyBackend{}
	}
	if opts.RestorePath == "" {
		opts.RestorePath = filepath.Join(t.TempDir(), "proxy-restore.json")
	}
	opts.In = inReader
	opts.Out = outWriter
	opts.Err = io.Discard

	harness := &childHarness{
		child:       NewChild(opts),
		stdin:       inWriter,
		lines:       make(chan map[string]any, 64),
		exited:      make(chan error, 1),
		backend:     opts.ProxyBackend.(*fakeProxyBackend),
		restorePath: opts.RestorePath,
	}
	go func() {
		err := harness.child.Run()
		_ = outWriter.Close()
		harness.exited <- err
	}()
	go func() {
		scanner := bufio.NewScanner(outReader)
		scanner.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for scanner.Scan() {
			var decoded map[string]any
			if err := json.Unmarshal(scanner.Bytes(), &decoded); err != nil {
				decoded = map[string]any{"_invalid": scanner.Text()}
			}
			harness.lines <- decoded
		}
		close(harness.lines)
	}()
	t.Cleanup(func() { _ = inWriter.Close() })
	return harness
}

// send 写一条父 → 子消息。
func (h *childHarness) send(t *testing.T, message map[string]any) {
	t.Helper()
	encoded, err := json.Marshal(message)
	if err != nil {
		t.Fatalf("序列化消息失败: %v", err)
	}
	if _, err := h.stdin.Write(append(encoded, '\n')); err != nil {
		t.Fatalf("写入 stdin 失败: %v", err)
	}
}

// sendRaw 原样写一行（用于超限与非法 JSON 用例）。
func (h *childHarness) sendRaw(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(h.stdin, line+"\n"); err != nil {
		t.Fatalf("写入 stdin 失败: %v", err)
	}
}

// next 取出第一条满足条件的消息（不满足的留在 pending 里，供后续断言顺序）。
func (h *childHarness) next(t *testing.T, predicate func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.After(8 * time.Second)
	for {
		for index, message := range h.pending {
			if predicate(message) {
				h.pending = append(h.pending[:index], h.pending[index+1:]...)
				return message
			}
		}
		select {
		case message, ok := <-h.lines:
			if !ok {
				t.Fatalf("子进程输出已关闭，未等到期望消息")
			}
			h.pending = append(h.pending, message)
		case <-deadline:
			t.Fatalf("等待期望消息超时")
		}
	}
}

func (h *childHarness) response(t *testing.T, id int) map[string]any {
	t.Helper()
	return h.next(t, func(message map[string]any) bool {
		value, ok := message["id"].(float64)
		return ok && int(value) == id
	})
}

func (h *childHarness) event(t *testing.T, name string) map[string]any {
	t.Helper()
	return h.next(t, func(message map[string]any) bool {
		return message["event"] == name
	})
}

// startCapture 发送 start 并断言成功，返回 result。
func (h *childHarness) startCapture(t *testing.T) map[string]any {
	t.Helper()
	h.send(t, map[string]any{
		"id":     1,
		"method": "start",
		"params": map[string]any{
			"tlsHosts":    []string{"page.example.test", "*.page.example.test"},
			"bypassHosts": []string{"cdn.example.test"},
			"upstream":    "",
		},
	})
	reply := h.response(t, 1)
	if reply["ok"] != true {
		t.Fatalf("start 应成功，实际 %v", reply)
	}
	return reply["result"].(map[string]any)
}

func freePort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("申请临时端口失败: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	return port
}

// TestChild_NoListenBeforeStart 覆盖 [04 §5.2]：收到 start 之前不得监听、不得输出 ready。
func TestChild_NoListenBeforeStart(t *testing.T) {
	port := freePort(t)
	harness := newChildHarness(t, Options{CapturePort: port})

	harness.send(t, map[string]any{"id": 1, "method": "state", "params": map[string]any{}})
	reply := harness.response(t, 1)
	result := reply["result"].(map[string]any)
	if result["phase"] != PhaseStopped {
		t.Fatalf("未 start 时 phase 应为 stopped，实际 %v", result["phase"])
	}
	if _, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", itoa(port)), 200*time.Millisecond); err == nil {
		t.Fatal("收到 start 之前不得监听端口")
	}

	listenAddr := harness.startCapture(t)["listenAddr"].(string)
	conn, err := net.DialTimeout("tcp", listenAddr, time.Second)
	if err != nil {
		t.Fatalf("start 之后端口应可连接: %v", err)
	}
	_ = conn.Close()
}

// TestChild_StartResultAndReady 覆盖 [04 §5.2]/[04 §5.3]：先回 result，再另行输出 ready。
func TestChild_StartResultAndReady(t *testing.T) {
	harness := newChildHarness(t, Options{CapturePort: 0})
	result := harness.startCapture(t)
	listenAddr, _ := result["listenAddr"].(string)
	if !strings.HasPrefix(listenAddr, "127.0.0.1:") {
		t.Fatalf("只允许监听回环地址（B-703），实际 %q", listenAddr)
	}
	fingerprint, _ := result["certFingerprint"].(string)
	if len(fingerprint) != 40 || fingerprint != strings.ToUpper(fingerprint) {
		t.Fatalf("证书指纹应是 SHA-1 大写十六进制，实际 %q", fingerprint)
	}

	ready := harness.event(t, EventReady)
	data := ready["data"].(map[string]any)
	if data["listenAddr"] != listenAddr || data["certFingerprint"] != fingerprint {
		t.Fatalf("ready 的 data 必须与 start.result 一致: %v", data)
	}
	state := harness.event(t, EventState)
	stateData := state["data"].(map[string]any)
	if stateData["phase"] != PhaseWaitingWechat {
		t.Fatalf("就绪后 phase 应为 waiting_wechat，实际 %v", stateData["phase"])
	}
	if stateData["activeObjectId"] != nil {
		t.Fatal("没有绑定时 activeObjectId 必须是 null，不得用空串冒充")
	}
}

// TestChild_BadRequests 覆盖 [04 §5.5] 的 capture_bad_request 三种触发。
func TestChild_BadRequests(t *testing.T) {
	harness := newChildHarness(t, Options{CapturePort: 0})

	harness.send(t, map[string]any{"id": 7, "method": "unknown", "params": map[string]any{}})
	reply := harness.response(t, 7)
	assertErrorCode(t, reply, CodeBadRequest)

	// params 不是对象。
	harness.sendRaw(t, `{"id":8,"method":"state","params":[1,2]}`)
	reply = harness.response(t, 8)
	assertErrorCode(t, reply, CodeBadRequest)

	// 不是合法 JSON：id 无法解析，按 0 回。
	harness.sendRaw(t, "{not json")
	reply = harness.response(t, 0)
	assertErrorCode(t, reply, CodeBadRequest)

	// start 缺少主机清单：不得猜默认域名（A-102）。
	harness.send(t, map[string]any{"id": 9, "method": "start", "params": map[string]any{"tlsHosts": []string{}}})
	reply = harness.response(t, 9)
	assertErrorCode(t, reply, CodeBadRequest)

	// id 原样回填。
	harness.send(t, map[string]any{"id": 12345, "method": "state", "params": map[string]any{}})
	if reply := harness.response(t, 12345); reply["ok"] != true {
		t.Fatalf("合法请求应成功: %v", reply)
	}
}

// TestChild_LineOverOneMiB 覆盖 [04 §5.6] 的单行上限：不截断、不拼接，进程继续可用。
func TestChild_LineOverOneMiB(t *testing.T) {
	harness := newChildHarness(t, Options{CapturePort: 0})
	huge := `{"id":1,"method":"state","params":{"pad":"` + strings.Repeat("x", MaxLineBytes+16) + `"}}`
	harness.sendRaw(t, huge)
	reply := harness.response(t, 0)
	assertErrorCode(t, reply, CodePayloadTooLarge)

	harness.send(t, map[string]any{"id": 2, "method": "state", "params": map[string]any{}})
	if reply := harness.response(t, 2); reply["ok"] != true {
		t.Fatalf("超限之后进程仍应可用: %v", reply)
	}
}

// TestChild_StopReleasesPort 覆盖 [04 §5.2] 的 stop：只停监听、回 stopped、可再次 start。
func TestChild_StopReleasesPort(t *testing.T) {
	port := freePort(t)
	harness := newChildHarness(t, Options{CapturePort: port})
	result := harness.startCapture(t)
	listenAddr := result["listenAddr"].(string)

	harness.send(t, map[string]any{"id": 2, "method": "stop", "params": map[string]any{}})
	reply := harness.response(t, 2)
	stoppage := reply["result"].(map[string]any)
	if stoppage["phase"] != PhaseStopped {
		t.Fatalf("stop 的 result 必须只有 phase=stopped，实际 %v", reply["result"])
	}
	// 端口必须释放：自己抢得到同一个端口。
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		t.Fatalf("stop 之后端口应已释放: %v", err)
	}
	_ = listener.Close()

	harness.send(t, map[string]any{"id": 3, "method": "state", "params": map[string]any{}})
	state := harness.response(t, 3)["result"].(map[string]any)
	if state["phase"] != PhaseStopped || state["candidateCount"].(float64) != 0 {
		t.Fatalf("停止后状态应清空，实际 %v", state)
	}

	// 停之后可以再 start（新会话）。
	harness.send(t, map[string]any{
		"id": 4, "method": "start",
		"params": map[string]any{"tlsHosts": []string{"page.example.test"}, "bypassHosts": []string{}, "upstream": ""},
	})
	if reply := harness.response(t, 4); reply["ok"] != true {
		t.Fatalf("停止后应能再次 start: %v", reply)
	}
	if _, wrote := harness.backend.lastWrite(); wrote {
		t.Fatal("stop 与 start 都不得读写系统代理（[06 §7.5]）")
	}
}

// TestChild_ShutdownExits 覆盖 shutdown：回 {} 后优雅退出。
func TestChild_ShutdownExits(t *testing.T) {
	harness := newChildHarness(t, Options{CapturePort: 0})
	harness.startCapture(t)
	harness.send(t, map[string]any{"id": 2, "method": "shutdown", "params": map[string]any{}})
	if reply := harness.response(t, 2); reply["ok"] != true {
		t.Fatalf("shutdown 应成功: %v", reply)
	}
	select {
	case err := <-harness.exited:
		if err != nil {
			t.Fatalf("shutdown 后应正常退出: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown 后进程必须退出")
	}
}

// TestChild_FatalOnListenerDeath 覆盖 [04 §5.3] 的 fatal 行：监听在未被要求停止时
// 意外死掉，必须先发 fatal 事件、把 phase 置为 failed，再结束进程——继续假装"捕获中"
// 只会让用户白等（[04 §3.3.6]：failed 时 lastError 非空）。
//
// 时序保证没有数据竞争：ready 事件是在 c.proxy 赋值**之后**写进管道的，管道读侧
// → harness.lines → 测试 goroutine 构成 happens-before，因此收到 ready 之后再读
// harness.child.proxy 是安全的。
func TestChild_FatalOnListenerDeath(t *testing.T) {
	exits := make(chan int, 1)
	harness := newChildHarness(t, Options{
		CapturePort: 0,
		Exit:        func(code int) { exits <- code },
	})
	harness.startCapture(t)
	harness.event(t, EventReady)

	proxy := harness.child.proxy
	if proxy == nil {
		t.Fatal("ready 之后代理必须已就绪")
	}
	// 直接关掉监听模拟"死掉"：不是 stop，所以 p.closing 仍是 false，走 fatal 分支。
	proxy.mu.Lock()
	listener := proxy.listener
	proxy.mu.Unlock()
	if listener == nil {
		t.Fatal("代理应已持有监听")
	}
	_ = listener.Close()

	fatalEvent := harness.event(t, EventFatal)
	data, ok := fatalEvent["data"].(map[string]any)
	if !ok || data["code"] != CodeListenFailed {
		t.Fatalf("fatal 事件的 code 应为 %s，实际 %v", CodeListenFailed, fatalEvent["data"])
	}
	message, _ := data["message"].(string)
	if message == "" {
		t.Fatal("fatal 事件必须带一句可展示的 message")
	}
	if strings.Contains(message, "127.0.0.1") || strings.Contains(message, ":") {
		t.Fatalf("fatal 事件不得泄露监听地址等细节，实际 %q", message)
	}

	failedState := harness.next(t, func(message map[string]any) bool {
		if message["event"] != EventState {
			return false
		}
		stateData, ok := message["data"].(map[string]any)
		return ok && stateData["phase"] == PhaseFailed
	})
	stateData := failedState["data"].(map[string]any)
	if stateData["lastError"] == nil {
		t.Fatal("failed 状态的 lastError 必须非空（[04 §3.3.6]）")
	}

	select {
	case code := <-exits:
		if code != 1 {
			t.Fatalf("不可恢复失败应以状态码 1 退出，实际 %d", code)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("fatal 事件之后必须调用退出")
	}

	// 子进程不碰系统代理的写方向（[06 §7.5]）：fatal 之前没有任何判定要写恢复凭据。
	if _, err := os.Stat(harness.restorePath); err == nil {
		t.Fatal("fatal 路径不得写代理恢复凭据")
	}
}

// TestChild_ParentGoneRestoresProxy 覆盖 [04 §5.4] 的兜底：stdin EOF → 恢复代理 → 删除凭据 → 退出。
func TestChild_ParentGoneRestoresProxy(t *testing.T) {
	restorePath := filepath.Join(t.TempDir(), "proxy-restore.json")
	applied := proxysupport.Settings{ProxyEnable: 1, ProxyServer: "127.0.0.1:47653", ProxyOverride: "", AutoConfigURL: ""}
	original := proxysupport.Settings{ProxyEnable: 0, ProxyServer: "", ProxyOverride: "<local>", AutoConfigURL: ""}
	credential, err := json.Marshal(proxysupport.Credential{Original: original, Applied: applied})
	if err != nil {
		t.Fatalf("序列化凭据失败: %v", err)
	}
	if err := os.WriteFile(restorePath, credential, 0o600); err != nil {
		t.Fatalf("写入凭据失败: %v", err)
	}

	backend := &fakeProxyBackend{settings: applied}
	harness := newChildHarness(t, Options{CapturePort: 0, RestorePath: restorePath, ProxyBackend: backend})
	harness.startCapture(t)

	// 父进程消失 = stdin 关闭。
	_ = harness.stdin.Close()
	select {
	case <-harness.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("stdin EOF 后子进程必须退出")
	}
	written, ok := backend.lastWrite()
	if !ok || written != original {
		t.Fatalf("兜底必须写回 original，实际 %+v", written)
	}
	if _, err := os.Stat(restorePath); !os.IsNotExist(err) {
		t.Fatalf("最后持有者必须删除恢复凭据，实际 err=%v", err)
	}
}

// TestChild_ParentGoneWithoutCredentialLeavesProxyAlone 覆盖 P4：没有凭据时绝不改写代理。
func TestChild_ParentGoneWithoutCredentialLeavesProxyAlone(t *testing.T) {
	backend := &fakeProxyBackend{}
	harness := newChildHarness(t, Options{CapturePort: 0, ProxyBackend: backend})
	harness.startCapture(t)
	_ = harness.stdin.Close()
	select {
	case <-harness.exited:
	case <-time.After(5 * time.Second):
		t.Fatal("stdin EOF 后子进程必须退出")
	}
	if _, wrote := backend.lastWrite(); wrote {
		t.Fatal("没有恢复凭据时不得改写系统代理（P4）")
	}
}

// TestChild_AckDispatchesToBroker 覆盖管道侧回执路由（[04 §5.7]）。
func TestChild_AckDispatchesToBroker(t *testing.T) {
	child := NewChild(Options{In: strings.NewReader(""), Out: io.Discard, Err: io.Discard})
	sent := make(chan Request, 1)
	child.broker = NewDownloadBroker(2*time.Second, func(request Request) error {
		sent <- request
		return nil
	})
	results := make(chan *ProtoError, 1)
	go func() {
		_, err := child.broker.Request(context.Background(), "object-1234", "variant-1")
		results <- err
	}()
	request := <-sent
	ack := mustMarshal(Response{
		ID:     request.ID,
		OK:     true,
		Result: mustMarshal(PlanReceipt{PlanID: "plan-1", Delivery: DeliveryLocal}),
	})
	if child.handleLine(ack) {
		t.Fatal("回执不应导致退出")
	}
	select {
	case err := <-results:
		if err != nil {
			t.Fatalf("回执应让在途请求成功: %+v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("回执未被路由到等待方")
	}
}

func assertErrorCode(t *testing.T, reply map[string]any, code string) {
	t.Helper()
	if reply["ok"] != false {
		t.Fatalf("应失败，实际 %v", reply)
	}
	errorBody, ok := reply["error"].(map[string]any)
	if !ok || errorBody["code"] != code {
		t.Fatalf("错误码应为 %s，实际 %v", code, reply["error"])
	}
}
