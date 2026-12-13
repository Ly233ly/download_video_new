package capture

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/proxy"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 现场检测与重新接管（[06 §7.6]、[04 §3.3.6]、[11 T-WX-21 ~ T-WX-23]）。
//
// 全部子进程与系统代理都是假的（[12 §5.2] 的 T2）：这里只碰临时目录与内存后端，
// 绝不改写开发机的系统代理、也不真的起 liudi-capture.exe。

// expectedProxyLostNotice 是 [06 §7.6.1] 的固定文案：界面**逐字**显示它。
const expectedProxyLostNotice = "系统代理已被其他软件改写，微信流量不再经过捕获代理。请点「重新接管流量」，或在代理软件中关闭系统代理后重新开始捕获。"

// squatterSettings 是「另一个软件」写下的系统代理（夹具，[11 T-WX-21]）。
func squatterSettings(server string) proxy.Settings {
	return proxy.Settings{
		ProxyEnable:   1,
		ProxyServer:   server,
		ProxyOverride: "localhost;127.*",
		AutoConfigURL: "",
	}
}

// rewriteProxy 模拟外部软件直接改写注册表（不走我们的 [proxy.Apply]，因此不计入 writes）。
func (h *captureHarness) rewriteProxy(settings proxy.Settings) {
	h.backend.mu.Lock()
	h.backend.settings = settings
	h.backend.mu.Unlock()
}

// fastPoll 把轮询周期与 state 超时压到毫秒级：用例不得真的等 2 秒。
func fastPoll(t *testing.T, interval, timeout time.Duration) {
	t.Helper()
	oldInterval, oldTimeout := pollInterval, stateCallTimeout
	pollInterval, stateCallTimeout = interval, timeout
	t.Cleanup(func() { pollInterval, stateCallTimeout = oldInterval, oldTimeout })
}

// switchableUpstream 是可在运行中改变结果的 Upstream() 实现
// （"每次启动/接管都现读现用"，[06 §7.5] 第 2 步）。
type switchableUpstream struct {
	mu    sync.Mutex
	value string
	err   error
}

func (u *switchableUpstream) resolve() (string, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.value, u.err
}

func (u *switchableUpstream) set(value string, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.value, u.err = value, err
}

// ---------------------------------------------------------------------------
// 现场检测（[06 §7.6.1]、[06 §7.6.2]）
// ---------------------------------------------------------------------------

// TestState_ProxyLostIsDetectedWithoutOverwrite 覆盖 [11 T-WX-21] 的前半段：
// 被外部改写后 proxyLost = true、proxyNotice 等于文档文案、proxyApplied 仍为 true，
// 且**只告知不自动抢回**——一个轮询周期内注册表逐字段不变。
func TestState_ProxyLostIsDetectedWithoutOverwrite(t *testing.T) {
	fastPoll(t, 20*time.Millisecond, 50*time.Millisecond)
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ourEndpoint := h.backend.current().ProxyServer
	if ourEndpoint == "" {
		t.Fatal("启动后系统代理里必须有本程序的端点")
	}
	if state := h.coord.State(); state.ProxyLost || state.ProxyNotice != nil {
		t.Fatalf("未被改写时 proxyLost 必须为 false: %+v", state)
	}

	squatter := squatterSettings("127.0.0.1:9999")
	h.rewriteProxy(squatter)
	writes := h.backend.writeCount()

	state := h.coord.State()
	if !state.ProxyLost {
		t.Fatal("系统代理已被改写，proxyLost 必须为 true")
	}
	if state.ProxyNotice == nil || *state.ProxyNotice != expectedProxyLostNotice {
		t.Fatalf("proxyNotice 必须与 [06 §7.6.1] 逐字一致，实际 %v", state.ProxyNotice)
	}
	if !state.ProxyApplied {
		t.Error("凭据仍在：proxyApplied 必须仍为 true（[04 §3.3.6] 的两件事实不互斥）")
	}

	// 一个轮询周期内注册表逐字段不变，且没有任何写操作。
	time.Sleep(pollInterval * 2)
	if current := h.backend.current(); !current.Equal(squatter) {
		t.Fatalf("检测到被改写后**不得**自动抢回，实际注册表变成 %+v", current)
	}
	if h.backend.writeCount() != writes {
		t.Errorf("检测只告知不写代理，写次数从 %d 变成 %d", writes, h.backend.writeCount())
	}
	if again := h.coord.State(); !again.ProxyLost || again.ProxyNotice == nil {
		t.Errorf("被改写状态必须持续可见: %+v", again)
	}
}

// TestPoll_StopsWhenStopped：停止之后不得再调 state（[06 §7.6.2] 的「停止时停止」）。
func TestPoll_StopsWhenStopped(t *testing.T) {
	fastPoll(t, 10*time.Millisecond, 25*time.Millisecond)
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	time.Sleep(pollInterval * 2)
	if h.child.callCount(wechat.MethodState) == 0 {
		t.Fatal("运行期必须有 state 轮询")
	}

	if _, err := h.coord.Stop(context.Background()); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	after := h.child.callCount(wechat.MethodState)
	time.Sleep(pollInterval * 3)
	if now := h.child.callCount(wechat.MethodState); now != after {
		t.Errorf("停止后轮询必须停下，state 调用从 %d 变成 %d", after, now)
	}
}

// TestPoll_RefreshesProxyStats 覆盖 [06 §7.6.3]：轮询把子进程的十项计数取回来。
func TestPoll_RefreshesProxyStats(t *testing.T) {
	fastPoll(t, 10*time.Millisecond, 50*time.Millisecond)
	h := newHarness(t, nil)
	h.child.stateStats = wechat.ProxyStats{ConnectionsHandled: 5, TLSIntercepted: 2, BridgeServed: 1}
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		state := h.coord.State()
		if state.ProxyStats.ConnectionsHandled == 5 && state.ProxyStats.TLSIntercepted == 2 && state.ProxyStats.BridgeServed == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("轮询没有把代理计数带回来: %+v", state.ProxyStats)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestPoll_TimeoutIsNotCrash 覆盖 [11 T-WX-23] 的刷新规则：state 超时只跳过本轮，
// 上一轮计数保留、phase 不变、不产生 fatal、不触发崩溃恢复。
func TestPoll_TimeoutIsNotCrash(t *testing.T) {
	fastPoll(t, 10*time.Millisecond, 20*time.Millisecond)
	h := newHarness(t, nil)
	h.child.stateDelay = 120 * time.Millisecond
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	// 先用一条事件把上一轮计数写上。
	h.child.onEvent(wechat.Event{
		Event: wechat.EventState,
		Data: mustJSON(t, wechat.StateResult{
			Phase:      wechat.PhaseWaitingWechat,
			ProxyStats: wechat.ProxyStats{ConnectionsHandled: 7},
		}),
	})
	applied := h.backend.current()

	time.Sleep(pollInterval * 6)

	state := h.coord.State()
	if state.Phase != wechat.PhaseWaitingWechat {
		t.Errorf("轮询超时不算崩溃：phase = %q，期望 waiting_wechat", state.Phase)
	}
	if state.LastErrorCode != nil {
		t.Errorf("轮询超时不得写错误码，实际 %q", *state.LastErrorCode)
	}
	if state.ProxyStats.ConnectionsHandled != 7 {
		t.Errorf("超时只跳过本轮：上一轮计数必须保留，实际 %+v", state.ProxyStats)
	}
	if !h.backend.current().Equal(applied) {
		t.Error("轮询超时不得触发崩溃恢复（代理不该被改写）")
	}
	if h.child.killCount() != 0 {
		t.Error("轮询超时不得强杀子进程")
	}
}

// TestPoll_DefaultsMatchSpec 把 [06 §7.6.2] / [04 §3.3.6.1] 的两个数字钉住：
// 周期 2 秒、state 超时 1 秒。
func TestPoll_DefaultsMatchSpec(t *testing.T) {
	if pollInterval != 2*time.Second {
		t.Errorf("pollInterval = %s，期望 2s（[06 §7.6.2]）", pollInterval)
	}
	if stateCallTimeout != time.Second {
		t.Errorf("stateCallTimeout = %s，期望 1s（[04 §3.3.6.1]）", stateCallTimeout)
	}
}

// ---------------------------------------------------------------------------
// 重新接管（[06 §7.6.4] 七步）
// ---------------------------------------------------------------------------

// TestReacquire_RetakesOverAndStopReturnsSquatter 覆盖 [11 T-WX-21] 的后半段。
func TestReacquire_RetakesOverAndStopReturnsSquatter(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	ourEndpoint := h.backend.current().ProxyServer

	squatter := squatterSettings("127.0.0.1:9999")
	h.rewriteProxy(squatter)
	if state := h.coord.State(); !state.ProxyLost {
		t.Fatal("前置条件：此时应已被改写")
	}

	state, err := h.coord.Reacquire(context.Background())
	if err != nil {
		t.Fatalf("Reacquire 失败: %v", err)
	}
	if state.ProxyLost || state.ProxyNotice != nil {
		t.Fatalf("接管后 proxyLost 必须为 false 且 proxyNotice 为 null: %+v", state)
	}
	if !state.ProxyApplied {
		t.Error("接管后 proxyApplied 必须为 true")
	}
	current := h.backend.current()
	if current.ProxyEnable != 1 || current.ProxyServer != ourEndpoint {
		t.Fatalf("接管后系统代理必须是本次写入的端点: %+v", current)
	}
	if !strings.Contains(current.ProxyOverride, "media.example") {
		t.Errorf("接管写入的 ProxyOverride 必须含适配器声明的 bypassHosts: %q", current.ProxyOverride)
	}
	if current.AutoConfigURL != "" {
		t.Errorf("接管必须清掉 PAC（否则请求根本不经过捕获代理）: %q", current.AutoConfigURL)
	}
	if calls := h.child.callCount(wechat.MethodSetUpstream); calls != 1 {
		t.Errorf("重新接管必须调用一次 set_upstream，实际 %d 次", calls)
	}

	credential := h.readCredential(t)
	if !credential.Original.Equal(squatter) {
		t.Errorf("凭据的 original 必须是**抢占者的值**（[06 §7.6.4] 第 5 步）: %+v", credential.Original)
	}
	if credential.Applied.ProxyServer != ourEndpoint {
		t.Errorf("凭据的 applied 必须是本次端点: %+v", credential.Applied)
	}

	// 停止：把抢占者的设置原样还回去（[06 §7.6.5]），并删除恢复文件。
	if _, err := h.coord.Stop(context.Background()); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	if restored := h.backend.current(); !restored.Equal(squatter) {
		t.Fatalf("停止后系统代理必须等于抢占者的值: %+v", restored)
	}
	if _, statErr := os.Stat(h.restorePath); !os.IsNotExist(statErr) {
		t.Errorf("停止后恢复文件必须被删除: %v", statErr)
	}
}

// TestReacquire_IdempotentWhenStillOurs 覆盖第 2 步：已归属本程序时不做任何改动。
func TestReacquire_IdempotentWhenStillOurs(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	writes := h.backend.writeCount()
	before := h.readCredentialRaw(t)

	state, err := h.coord.Reacquire(context.Background())
	if err != nil {
		t.Fatalf("已归属时 Reacquire 必须成功: %v", err)
	}
	if state.ProxyLost {
		t.Error("已归属时 proxyLost 必须为 false")
	}
	if h.backend.writeCount() != writes {
		t.Errorf("已归属时不得重写系统代理，写次数从 %d 变成 %d", writes, h.backend.writeCount())
	}
	if calls := h.child.callCount(wechat.MethodSetUpstream); calls != 0 {
		t.Errorf("已归属时不得调用 set_upstream，实际 %d 次", calls)
	}
	if after := h.readCredentialRaw(t); after != before {
		t.Error("已归属时不得改写凭据文件")
	}
}

// TestReacquire_NotRunningIsBadRequest 覆盖第 1 步：未运行 → capture_bad_request。
func TestReacquire_NotRunningIsBadRequest(t *testing.T) {
	h := newHarness(t, nil)
	_, err := h.coord.Reacquire(context.Background())
	if err == nil {
		t.Fatal("未运行时必须拒绝重新接管")
	}
	if code := codeOf(t, err); code != wechat.CodeBadRequest {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeBadRequest)
	}
	if message := err.Error(); !strings.Contains(message, "无需重新接管") {
		t.Errorf("文案必须是「捕获尚未开始，无需重新接管」，实际 %q", message)
	}
	if h.backend.writeCount() != 0 {
		t.Error("未运行时不得写系统代理")
	}
}

// TestReacquire_ClosedIsInternalError 覆盖第 1 步的另一半：已关闭 → capture_internal_error。
func TestReacquire_ClosedIsInternalError(t *testing.T) {
	h := newHarness(t, nil)
	if err := h.coord.Close(); err != nil {
		t.Fatalf("Close 失败: %v", err)
	}
	_, err := h.coord.Reacquire(context.Background())
	if err == nil {
		t.Fatal("已关闭时必须拒绝")
	}
	if code := codeOf(t, err); code != wechat.CodeInternalError {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeInternalError)
	}
}

// TestReacquire_UpstreamUnresolvableChangesNothing 覆盖第 3 步：
// 解析失败时**不改任何东西**（系统代理与凭据文件都保持原状）。
func TestReacquire_UpstreamUnresolvableChangesNothing(t *testing.T) {
	upstream := &switchableUpstream{}
	h := newHarness(t, func(opts *Options) { opts.Upstream = upstream.resolve })
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	squatter := squatterSettings("127.0.0.1:9999")
	h.rewriteProxy(squatter)
	writes := h.backend.writeCount()
	credential := h.readCredentialRaw(t)

	upstream.set("", errors.New("PAC 无法安全解析"))
	defer upstream.set("", nil)

	_, err := h.coord.Reacquire(context.Background())
	if err == nil {
		t.Fatal("上游无法解析时必须中止")
	}
	if code := codeOf(t, err); code != wechat.CodeUpstreamUnresolvable {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeUpstreamUnresolvable)
	}
	if !h.backend.current().Equal(squatter) {
		t.Error("解析失败时不得改系统代理（[06 §7.2]）")
	}
	if h.backend.writeCount() != writes {
		t.Error("解析失败时不得有任何写操作")
	}
	if after := h.readCredentialRaw(t); after != credential {
		t.Error("解析失败时不得改写凭据文件")
	}
	if calls := h.child.callCount(wechat.MethodSetUpstream); calls != 0 {
		t.Errorf("上游没解析成功就不该调 set_upstream，实际 %d 次", calls)
	}
}

// TestReacquire_UsesFreshUpstream 覆盖「现读现用」：接管时重新解析上游并交给子进程。
func TestReacquire_UsesFreshUpstream(t *testing.T) {
	upstream := &switchableUpstream{}
	h := newHarness(t, func(opts *Options) { opts.Upstream = upstream.resolve })
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.rewriteProxy(squatterSettings("127.0.0.1:9999"))
	upstream.set("http://127.0.0.1:8081", nil)

	if _, err := h.coord.Reacquire(context.Background()); err != nil {
		t.Fatalf("Reacquire 失败: %v", err)
	}
	params := h.child.lastUpstreamParams(t)
	if params.Upstream != "http://127.0.0.1:8081" {
		t.Errorf("set_upstream 的 params = %q，期望刚解析出的上游", params.Upstream)
	}
}

// TestStop_DoesNotOverwriteLaterRewrite 覆盖 [11 T-WX-21] / B-719：
// 停止时若系统代理已再次被别人改写，**不覆盖**。
func TestStop_DoesNotOverwriteLaterRewrite(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	squatter := squatterSettings("127.0.0.1:9999")
	h.rewriteProxy(squatter)
	writes := h.backend.writeCount()

	if _, err := h.coord.Stop(context.Background()); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	if current := h.backend.current(); !current.Equal(squatter) {
		t.Fatalf("当前值不等于 applied 时不得覆盖（B-719）: %+v", current)
	}
	if h.backend.writeCount() != writes {
		t.Error("跳过的恢复不该产生写操作")
	}
	if _, statErr := os.Stat(h.restorePath); !os.IsNotExist(statErr) {
		t.Errorf("跳过的恢复要清掉凭据（没有我们的改动需要回滚）: %v", statErr)
	}
}

// TestPush_DeduplicatesIdenticalContent 覆盖 [06 §7.6.2] 第 3 条：指纹相同不重复推。
func TestPush_DeduplicatesIdenticalContent(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.mu.Lock()
	before := len(h.pushed)
	h.mu.Unlock()

	h.coord.push()
	h.coord.push()
	h.mu.Lock()
	after := len(h.pushed)
	h.mu.Unlock()
	if after != before {
		t.Errorf("内容相同不得重复推送：%d -> %d", before, after)
	}

	// 内容真的变了就必须推。
	h.child.onEvent(wechat.Event{
		Event: wechat.EventDiagnostic,
		Data:  mustJSON(t, wechat.DiagnosticEvent{Reason: wechat.DiagInternalAPIObserved, Count: 2}),
	})
	h.mu.Lock()
	changed := len(h.pushed)
	h.mu.Unlock()
	if changed <= after {
		t.Errorf("内容变化后必须推送：%d -> %d", after, changed)
	}
}

// readCredential 读回恢复凭据（用例只碰临时目录）。
func (h *captureHarness) readCredential(t *testing.T) proxy.Credential {
	t.Helper()
	raw := h.readCredentialRaw(t)
	var credential proxy.Credential
	if err := json.Unmarshal([]byte(raw), &credential); err != nil {
		t.Fatalf("凭据文件无法解析: %v", err)
	}
	return credential
}

func (h *captureHarness) readCredentialRaw(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(h.restorePath)
	if err != nil {
		t.Fatalf("读取凭据文件失败: %v", err)
	}
	return string(raw)
}
