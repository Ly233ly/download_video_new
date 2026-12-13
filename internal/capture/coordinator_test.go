package capture

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/cert"
	"github.com/Ly233ly/download_video_new/internal/proxy"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 协调者的时序与状态机用例（[06 §7.5]、[04 §5.4]、[04 §5.7]）。
//
// 三条边界在这组用例里被反复断言：
//   - **写代理之前失败即中止**（spawn 失败、上游不可解析、ready 失败）；
//   - **收到 ready 才写代理**（第 5 步不能提前）；
//   - **stop / 崩溃 / 挂死都要恢复代理**（B-718、B-719）。
//
// 全部子进程与系统代理都是假的（[12 §5.2] 的 T2），用例只碰临时目录。

// ---------------------------------------------------------------------------
// 假子进程
// ---------------------------------------------------------------------------

type fakeResponse struct {
	id      int
	ok      bool
	code    string
	message string
	result  json.RawMessage
}

type fakeChild struct {
	mu          sync.Mutex
	calls       []string
	kills       int
	responses   []fakeResponse
	startParams []wechat.StartParams

	onEvent    func(wechat.Event)
	onDownload func(childProcess, int, wechat.DownloadRequestParams)
	onExit     func(childProcess, error)

	listenAddr string
	startErr   error
	readyErr   error
	stopErr    error
	// setUpstreamErr / stateErr / stateDelay / stateStats 用于驱动 set_upstream 与
	// 运行期轮询（[04 §5.2]、[06 §7.6.2]）的分支，不碰真实子进程。
	setUpstreamErr error
	stateErr       error
	stateDelay     time.Duration
	stateStats     wechat.ProxyStats
	upstreamParams []wechat.SetUpstreamParams
	// readyGate 非 nil 时 waitReady 阻塞到它关闭（用于观察"写代理发生在 ready 之后"）。
	readyGate chan struct{}
}

func (f *fakeChild) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	f.mu.Lock()
	f.calls = append(f.calls, method)
	if method == wechat.MethodStart {
		if typed, ok := params.(wechat.StartParams); ok {
			f.startParams = append(f.startParams, typed)
		}
	}
	if method == wechat.MethodSetUpstream {
		if typed, ok := params.(wechat.SetUpstreamParams); ok {
			f.upstreamParams = append(f.upstreamParams, typed)
		}
	}
	startErr, stopErr := f.startErr, f.stopErr
	setUpstreamErr, stateErr := f.setUpstreamErr, f.stateErr
	stateDelay, stateStats := f.stateDelay, f.stateStats
	f.mu.Unlock()

	switch method {
	case wechat.MethodStart:
		if startErr != nil {
			return nil, startErr
		}
		return json.RawMessage(`{"listenAddr":"127.0.0.1:53210","certFingerprint":"AA"}`), nil
	case wechat.MethodStop:
		if stopErr != nil {
			return nil, stopErr
		}
		return json.RawMessage(`{"phase":"stopped"}`), nil
	case wechat.MethodSetUpstream:
		if setUpstreamErr != nil {
			return nil, setUpstreamErr
		}
		return json.RawMessage(`{}`), nil
	case wechat.MethodState:
		if stateDelay > 0 {
			// 模拟挂住的子进程：超时由调用方的 ctx 决定（[06 §7.6.2] 的 1 秒）。
			select {
			case <-time.After(stateDelay):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if stateErr != nil {
			return nil, stateErr
		}
		payload, marshalErr := json.Marshal(wechat.StateResult{Phase: wechat.PhaseWaitingWechat, ProxyStats: stateStats})
		if marshalErr != nil {
			return nil, marshalErr
		}
		return payload, nil
	}
	return json.RawMessage(`{}`), nil
}

func (f *fakeChild) waitReady(ctx context.Context) (wechat.StartResult, error) {
	if f.readyGate != nil {
		select {
		case <-f.readyGate:
		case <-ctx.Done():
			return wechat.StartResult{}, ctx.Err()
		}
	}
	if f.readyErr != nil {
		return wechat.StartResult{}, f.readyErr
	}
	return wechat.StartResult{ListenAddr: f.listenAddr}, nil
}

func (f *fakeChild) ListenAddr() string { return f.listenAddr }

func (f *fakeChild) respond(id int, result any) error {
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.responses = append(f.responses, fakeResponse{id: id, ok: true, result: encoded})
	f.mu.Unlock()
	return nil
}

func (f *fakeChild) respondError(id int, code, message string) error {
	f.mu.Lock()
	f.responses = append(f.responses, fakeResponse{id: id, code: code, message: message})
	f.mu.Unlock()
	return nil
}

func (f *fakeChild) setHandlers(
	onEvent func(wechat.Event),
	onDownload func(childProcess, int, wechat.DownloadRequestParams),
	onExit func(childProcess, error),
) {
	f.onEvent = onEvent
	f.onDownload = onDownload
	f.onExit = onExit
}

func (f *fakeChild) kill() {
	f.mu.Lock()
	f.kills++
	f.mu.Unlock()
}

func (f *fakeChild) killCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.kills
}

func (f *fakeChild) lastResponse(t *testing.T) fakeResponse {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.responses) == 0 {
		t.Fatal("子进程没有收到任何回执")
	}
	return f.responses[len(f.responses)-1]
}

// lastStartParams 返回最近一次 `start` 调用的入参（用于断言上游等参数）。
func (f *fakeChild) lastStartParams(t *testing.T) wechat.StartParams {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.startParams) == 0 {
		t.Fatal("子进程没有收到 start")
	}
	return f.startParams[len(f.startParams)-1]
}

// callCount 返回某个父→子方法被调用的次数（断言 set_upstream 是否真的发出）。
func (f *fakeChild) callCount(method string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	count := 0
	for _, name := range f.calls {
		if name == method {
			count++
		}
	}
	return count
}

// lastUpstreamParams 返回最近一次 set_upstream 的入参。
func (f *fakeChild) lastUpstreamParams(t *testing.T) wechat.SetUpstreamParams {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.upstreamParams) == 0 {
		t.Fatal("子进程没有收到 set_upstream")
	}
	return f.upstreamParams[len(f.upstreamParams)-1]
}

func (f *fakeChild) responseCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.responses)
}

// ---------------------------------------------------------------------------
// 假代理后端与假证书安装器
// ---------------------------------------------------------------------------

type fakeBackend struct {
	mu       sync.Mutex
	settings proxy.Settings
	writes   []proxy.Settings
}

func (b *fakeBackend) Read() (proxy.Settings, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings, nil
}

func (b *fakeBackend) Write(settings proxy.Settings) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.settings = settings
	b.writes = append(b.writes, settings)
	return nil
}

func (b *fakeBackend) writeCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.writes)
}

func (b *fakeBackend) current() proxy.Settings {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.settings
}

type fakeInstaller struct {
	status        cert.Status
	installStatus cert.Status
	installErr    error
}

func (f *fakeInstaller) Status(string) (cert.Status, error) { return f.status, nil }

func (f *fakeInstaller) Install(string) (cert.Status, error) {
	if f.installErr != nil {
		return cert.Status{}, f.installErr
	}
	return f.installStatus, nil
}

func (f *fakeInstaller) Remove(string) error { return nil }

// ---------------------------------------------------------------------------
// 装配
// ---------------------------------------------------------------------------

type captureHarness struct {
	child       *fakeChild
	backend     *fakeBackend
	installer   *fakeInstaller
	restorePath string
	coord       *coordinator

	spawnCalls int
	spawnErr   error
	spawned    chan struct{}

	planCreator func(ctx context.Context, objectID, variantID string) (wechat.PlanReceipt, error)

	mu         sync.Mutex
	pushed     []State
	candidates []CandidateView
}

func newHarness(t *testing.T, tune func(*Options)) *captureHarness {
	t.Helper()

	h := &captureHarness{
		child:       &fakeChild{listenAddr: "127.0.0.1:53210"},
		backend:     &fakeBackend{settings: proxy.Settings{ProxyEnable: 0}},
		installer:   &fakeInstaller{},
		spawned:     make(chan struct{}),
		restorePath: filepath.Join(t.TempDir(), proxy.FileName),
	}

	oldSpawn := spawnCaptureProcess
	oldBackend := newProxyBackend
	oldInstaller := newCertInstaller
	oldPath := resolveRestorePath
	oldAck := ackTimeout
	t.Cleanup(func() {
		spawnCaptureProcess = oldSpawn
		newProxyBackend = oldBackend
		newCertInstaller = oldInstaller
		resolveRestorePath = oldPath
		ackTimeout = oldAck
	})

	spawnCaptureProcess = func(string, int, string, int) (childProcess, error) {
		h.spawnCalls++
		if h.spawnCalls == 1 {
			close(h.spawned)
		}
		if h.spawnErr != nil {
			return nil, h.spawnErr
		}
		return h.child, nil
	}
	newProxyBackend = func() proxy.Backend { return h.backend }
	newCertInstaller = func() cert.Installer { return h.installer }
	resolveRestorePath = func() (string, error) { return h.restorePath, nil }

	opts := Options{
		CertDir:     t.TempDir(),
		BinaryPath:  `C:\fake\liudi-capture.exe`,
		TLSHosts:    []string{"capture.example"},
		BypassHosts: []string{"media.example"},
		PlanCreator: func(ctx context.Context, objectID, variantID string) (wechat.PlanReceipt, error) {
			if h.planCreator != nil {
				return h.planCreator(ctx, objectID, variantID)
			}
			return wechat.PlanReceipt{
				PlanID: "plan-1", Status: "queued", Title: "示例标题", Delivery: wechat.DeliveryLocal,
			}, nil
		},
		StateSink: func(state State) {
			h.mu.Lock()
			h.pushed = append(h.pushed, state)
			h.mu.Unlock()
		},
		CandidateSink: func(view CandidateView) {
			h.mu.Lock()
			h.candidates = append(h.candidates, view)
			h.mu.Unlock()
		},
		// 默认直连；用例可按需替换成「解析失败」或「形状非法」。
		Upstream: func() (string, error) { return "", nil },
	}
	if tune != nil {
		tune(&opts)
	}

	instance, err := New(opts)
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	concrete, ok := instance.(*coordinator)
	if !ok {
		t.Fatalf("New 返回的不是协调者: %T", instance)
	}
	h.coord = concrete
	return h
}

func (h *captureHarness) lastPush(t *testing.T) State {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pushed) == 0 {
		t.Fatal("没有推送过状态")
	}
	return h.pushed[len(h.pushed)-1]
}

func (h *captureHarness) registerBoundCandidate(t *testing.T) {
	t.Helper()
	h.child.onEvent(wechat.Event{
		Event: wechat.EventCandidate,
		Data:  mustJSON(t, exampleCandidate()),
	})
	h.child.onEvent(wechat.Event{
		Event: wechat.EventFeed,
		Data:  mustJSON(t, wechat.FeedEvent{ObjectID: "obj-1", Bound: true, Reason: "card"}),
	})
}

func mustJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("序列化夹具失败: %v", err)
	}
	return encoded
}

// ---------------------------------------------------------------------------
// 启动时序
// ---------------------------------------------------------------------------

func TestStart_UpstreamUnresolvableAbortsBeforeSpawn(t *testing.T) {
	h := newHarness(t, func(opts *Options) {
		opts.Upstream = func() (string, error) { return "ftp://upstream.example:8080", nil }
	})

	_, err := h.coord.Start(context.Background())
	if err == nil {
		t.Fatal("上游不可解析时 Start 必须失败")
	}
	if code := codeOf(t, err); code != wechat.CodeUpstreamUnresolvable {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeUpstreamUnresolvable)
	}
	if h.spawnCalls != 0 {
		t.Error("上游不可解析时不得 spawn（[06 §7.5] 第 2 步在 spawn 之前）")
	}
	if h.backend.writeCount() != 0 {
		t.Error("上游不可解析时不得写系统代理（[06 §7.2]）")
	}
	if _, statErr := os.Stat(h.restorePath); !os.IsNotExist(statErr) {
		t.Errorf("中止后不该留下恢复凭据：%v", statErr)
	}
	state := h.coord.State()
	if state.Phase != wechat.PhaseFailed {
		t.Errorf("phase = %q，期望 failed", state.Phase)
	}
	if state.LastErrorCode == nil || *state.LastErrorCode != wechat.CodeUpstreamUnresolvable {
		t.Errorf("lastErrorCode 没落上：%+v", state.LastErrorCode)
	}
	if state.ProxyApplied {
		t.Error("代理未写，proxyApplied 必须为 false")
	}
}

func TestStart_SpawnFailureLeavesProxyUntouched(t *testing.T) {
	h := newHarness(t, nil)
	h.spawnErr = errors.New("找不到可执行文件")

	_, err := h.coord.Start(context.Background())
	if code := codeOf(t, err); code != wechat.CodeSpawnFailed {
		t.Fatalf("错误码 = %q，期望 %q", code, wechat.CodeSpawnFailed)
	}
	if h.backend.writeCount() != 0 {
		t.Error("spawn 失败时必须保持系统代理原样（[04 §5.5] 的 capture_spawn_failed 行）")
	}
	if _, statErr := os.Stat(h.restorePath); !os.IsNotExist(statErr) {
		t.Errorf("spawn 失败后应删掉快照（本程序自己写的，无需恢复）：%v", statErr)
	}
}

func TestStart_WritesProxyOnlyAfterReady(t *testing.T) {
	h := newHarness(t, nil)
	h.child.readyGate = make(chan struct{})

	type result struct {
		state State
		err   error
	}
	done := make(chan result, 1)
	go func() {
		state, err := h.coord.Start(context.Background())
		done <- result{state: state, err: err}
	}()

	select {
	case <-h.spawned:
	case <-time.After(3 * time.Second):
		t.Fatal("Start 没有及时 spawn")
	}

	// spawn 之后、ready 之前：快照必须已经落盘，代理必须**还没**被改。
	if _, statErr := os.Stat(h.restorePath); statErr != nil {
		t.Fatalf("快照应在 spawn 之前写（[06 §7.5] 第 1 步）: %v", statErr)
	}
	if count := h.backend.writeCount(); count != 0 {
		t.Fatalf("ready 之前就写了系统代理（%d 次），违反 [06 §7.5] 第 5 步", count)
	}

	close(h.child.readyGate)

	select {
	case outcome := <-done:
		if outcome.err != nil {
			t.Fatalf("Start 失败: %v", outcome.err)
		}
		if outcome.state.Phase != wechat.PhaseWaitingWechat {
			t.Errorf("phase = %q，期望 waiting_wechat", outcome.state.Phase)
		}
		if !outcome.state.ProxyApplied {
			t.Error("ready 之后应写上代理并置 proxyApplied")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Start 没有在 ready 之后完成")
	}

	if count := h.backend.writeCount(); count != 1 {
		t.Fatalf("写代理次数 = %d，期望 1", count)
	}
	applied := h.backend.current()
	if applied.ProxyEnable != 1 {
		t.Errorf("ProxyEnable = %d，期望 1", applied.ProxyEnable)
	}
	if !strings.HasPrefix(applied.ProxyServer, "127.0.0.1:") {
		t.Errorf("ProxyServer = %q，期望回环地址", applied.ProxyServer)
	}
	if !strings.Contains(applied.ProxyOverride, "media.example") {
		t.Errorf("绕过列表缺适配器声明的 bypass 主机：%q", applied.ProxyOverride)
	}
}

func TestStart_ReadyFailureAbortsWithoutProxy(t *testing.T) {
	h := newHarness(t, nil)
	h.child.readyErr = errors.New("子进程内部失败")

	if _, err := h.coord.Start(context.Background()); err == nil {
		t.Fatal("ready 失败时 Start 必须失败")
	}
	if h.backend.writeCount() != 0 {
		t.Error("ready 失败时不得写系统代理")
	}
	if h.child.killCount() == 0 {
		t.Error("ready 失败后必须终止子进程（[04 §5.1]）")
	}
	if _, statErr := os.Stat(h.restorePath); !os.IsNotExist(statErr) {
		t.Errorf("中止后应删掉快照：%v", statErr)
	}
}

// 子进程直接回错误码（例如证书不可用）时，父进程必须原样透出该码。
func TestStart_ChildErrorCodeIsPropagated(t *testing.T) {
	h := newHarness(t, nil)
	h.child.startErr = &Error{Code: wechat.CodeCertInvalid, Message: "证书或私钥不可用"}

	_, err := h.coord.Start(context.Background())
	if code := codeOf(t, err); code != wechat.CodeCertInvalid {
		t.Fatalf("错误码 = %q，期望 %q", code, wechat.CodeCertInvalid)
	}
	if h.backend.writeCount() != 0 {
		t.Error("证书失败时不得写系统代理（[06 §3] 的「失败」行）")
	}
}

func TestStart_IsIdempotent(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("第一次 Start 失败: %v", err)
	}
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("重复 Start 不该报错: %v", err)
	}
	if h.spawnCalls != 1 {
		t.Errorf("spawn 次数 = %d，期望 1", h.spawnCalls)
	}
	if h.backend.writeCount() != 1 {
		t.Errorf("写代理次数 = %d，期望 1", h.backend.writeCount())
	}
}

// ---------------------------------------------------------------------------
// 停止与崩溃
// ---------------------------------------------------------------------------

func TestStop_RestoresProxyAndRemovesCredential(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	state, err := h.coord.Stop(context.Background())
	if err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	if state.Phase != wechat.PhaseStopped {
		t.Errorf("phase = %q，期望 stopped", state.Phase)
	}
	if state.ProxyApplied {
		t.Error("停止后 proxyApplied 必须为 false")
	}
	restored := h.backend.current()
	if restored.ProxyEnable != 0 {
		t.Errorf("代理没有恢复（ProxyEnable = %d）", restored.ProxyEnable)
	}
	if _, statErr := os.Stat(h.restorePath); !os.IsNotExist(statErr) {
		t.Errorf("停止后应删除恢复凭据（[06 §7.5] 的「正常停止」行）：%v", statErr)
	}
	if h.child.killCount() == 0 {
		t.Error("停止后应释放子进程")
	}
}

func TestStop_WithoutStartIsIdempotent(t *testing.T) {
	h := newHarness(t, nil)

	state, err := h.coord.Stop(context.Background())
	if err != nil {
		t.Fatalf("未启动时 Stop 不该报错: %v", err)
	}
	if state.Phase != wechat.PhaseStopped {
		t.Errorf("phase = %q，期望 stopped", state.Phase)
	}
	if h.backend.writeCount() != 0 {
		t.Error("未启动时不该写系统代理")
	}
}

func TestChildExit_RestoresProxy(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	// 模拟子进程崩溃（read 失败 → onExit）。
	h.child.onExit(h.child, errProcessGone)

	state := h.coord.State()
	if state.Phase != wechat.PhaseFailed {
		t.Errorf("phase = %q，期望 failed", state.Phase)
	}
	if state.ProxyApplied {
		t.Error("崩溃后必须恢复代理并把 proxyApplied 置回 false（[04 §5.4]）")
	}
	if restored := h.backend.current(); restored.ProxyEnable != 0 {
		t.Errorf("崩溃后代理没有恢复：%+v", restored)
	}
	if state.LastErrorCode == nil || *state.LastErrorCode == "" {
		t.Error("failed 时 lastErrorCode 必须非空（[04 §3.3.6]）")
	}
	if state.LastErrorMessage != nil && strings.Contains(*state.LastErrorMessage, "\\") {
		t.Errorf("lastErrorMessage 不得含路径：%q", *state.LastErrorMessage)
	}
}

// 子进程上报 fatal 之后退出：崩溃收尾必须沿用它的稳定码（[04 §5.3]、[04 §5.5]）。
func TestChildExit_KeepsFatalCode(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	h.child.onEvent(wechat.Event{
		Event: wechat.EventFatal,
		Data:  mustJSON(t, wechat.FatalEvent{Code: wechat.CodeCertInvalid, Message: "证书不可用"}),
	})
	h.child.onExit(h.child, errProcessGone)

	state := h.coord.State()
	if state.LastErrorCode == nil || *state.LastErrorCode != wechat.CodeCertInvalid {
		t.Fatalf("lastErrorCode = %v，期望 %q", state.LastErrorCode, wechat.CodeCertInvalid)
	}
	if state.LastErrorMessage == nil || !strings.Contains(*state.LastErrorMessage, "证书") {
		t.Errorf("lastErrorMessage 应当是可直接展示的证书文案：%v", state.LastErrorMessage)
	}
	if h.backend.current().ProxyEnable != 0 {
		t.Error("崩溃收尾仍要恢复代理")
	}
}

func TestStop_HangingChildIsKilled(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	// stop 超时：子进程挂死（[04 §5.4]）。
	h.child.stopErr = context.DeadlineExceeded

	state, err := h.coord.Stop(context.Background())
	if err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	if state.Phase != wechat.PhaseStopped {
		t.Errorf("phase = %q，期望 stopped", state.Phase)
	}
	if h.child.killCount() == 0 {
		t.Error("挂死的子进程必须被强杀")
	}
	if restored := h.backend.current(); restored.ProxyEnable != 0 {
		t.Errorf("强杀之后仍要恢复代理：%+v", restored)
	}
}

// ---------------------------------------------------------------------------
// 候选解析
// ---------------------------------------------------------------------------

func TestResolveCandidate_RequiresCurrentBinding(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}

	h.child.onEvent(wechat.Event{Event: wechat.EventCandidate, Data: mustJSON(t, exampleCandidate())})

	// 还没有绑定：拒绝（[06 §5]：只有当前内容可激活与提交）。
	if _, err := h.coord.ResolveCandidate("obj-1", ""); err == nil {
		t.Fatal("未绑定当前视频时必须拒绝提交")
	} else if code := codeOf(t, err); code != wechat.CodePlanRejected {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodePlanRejected)
	}

	// 绑定之后可以提交。
	h.child.onEvent(wechat.Event{
		Event: wechat.EventFeed,
		Data:  mustJSON(t, wechat.FeedEvent{ObjectID: "obj-1", Bound: true}),
	})
	source, err := h.coord.ResolveCandidate("obj-1", "")
	if err != nil {
		t.Fatalf("绑定后应可提交: %v", err)
	}
	if source.VariantID != "v-xwt111" {
		t.Errorf("默认档 = %q，期望 v-xwt111", source.VariantID)
	}

	// 绑定失效（blob 播放器 emptied / 切换到别的视频）之后必须重新拒绝。
	h.child.onEvent(wechat.Event{
		Event: wechat.EventFeed,
		Data:  mustJSON(t, wechat.FeedEvent{ObjectID: "obj-1", Bound: false}),
	})
	if _, err := h.coord.ResolveCandidate("obj-1", ""); err == nil {
		t.Fatal("绑定失效后必须拒绝提交")
	}
}

func TestCandidates_AreProjectedWithoutSecrets(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.child.onEvent(wechat.Event{Event: wechat.EventCandidate, Data: mustJSON(t, exampleCandidate())})

	views := h.coord.Candidates()
	if len(views) != 1 {
		t.Fatalf("候选数 = %d", len(views))
	}
	encoded, err := json.Marshal(views)
	if err != nil {
		t.Fatalf("视图无法序列化: %v", err)
	}
	for _, secret := range []string{"394253653", "KEY1", "TOK1", "encfilekey", "stodownload"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("候选视图泄露了 %q：%s", secret, encoded)
		}
	}
	if state := h.coord.State(); state.CandidateCount != 1 {
		t.Errorf("candidateCount = %d，期望 1", state.CandidateCount)
	}
}

// ---------------------------------------------------------------------------
// downloadRequest 往返
// ---------------------------------------------------------------------------

func TestDownloadRequest_Success(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.registerBoundCandidate(t)

	var gotObjectID, gotVariantID string
	h.planCreator = func(_ context.Context, objectID, variantID string) (wechat.PlanReceipt, error) {
		gotObjectID, gotVariantID = objectID, variantID
		return wechat.PlanReceipt{PlanID: "plan-9", Status: "queued", Title: "示例标题", Delivery: wechat.DeliveryLocal}, nil
	}

	h.coord.onDownload(h.child, 7, wechat.DownloadRequestParams{ObjectID: "obj-1"})

	response := h.child.lastResponse(t)
	if !response.ok {
		t.Fatalf("回执应当成功：%+v", response)
	}
	if response.id != 7 {
		t.Errorf("回执 id = %d，期望原样回填 7", response.id)
	}
	var receipt wechat.PlanReceipt
	if err := json.Unmarshal(response.result, &receipt); err != nil {
		t.Fatalf("回执不可解析: %v", err)
	}
	if receipt.PlanID != "plan-9" || receipt.Delivery != wechat.DeliveryLocal {
		t.Errorf("回执内容不对：%+v", receipt)
	}
	if gotObjectID != "obj-1" || gotVariantID != "" {
		t.Errorf("建计划入参 = (%q,%q)，期望 (obj-1,'')", gotObjectID, gotVariantID)
	}
}

func TestDownloadRequest_DuplicateInFlightIsRejected(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.registerBoundCandidate(t)

	started := make(chan struct{})
	release := make(chan struct{})
	h.planCreator = func(ctx context.Context, _, _ string) (wechat.PlanReceipt, error) {
		close(started)
		select {
		case <-release:
			return wechat.PlanReceipt{PlanID: "plan-a", Status: "queued"}, nil
		case <-ctx.Done():
			return wechat.PlanReceipt{}, ctx.Err()
		}
	}

	go h.coord.onDownload(h.child, 1, wechat.DownloadRequestParams{ObjectID: "obj-1"})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("第一笔请求没有进入建计划")
	}

	// 同一 objectId 的在途请求只允许一个（[04 §5.7] 的「并发」行）。
	h.coord.onDownload(h.child, 2, wechat.DownloadRequestParams{ObjectID: "obj-1"})
	response := h.child.lastResponse(t)
	if response.ok {
		t.Fatalf("重复请求应当被拒绝：%+v", response)
	}
	if response.code != wechat.CodePlanRejected {
		t.Errorf("错误码 = %q，期望 %q", response.code, wechat.CodePlanRejected)
	}

	close(release)
	deadline := time.After(3 * time.Second)
	for h.child.responseCount() < 2 {
		select {
		case <-deadline:
			t.Fatal("第一笔请求没有回执")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func TestDownloadRequest_TimeoutGetsStableCode(t *testing.T) {
	h := newHarness(t, nil)
	ackTimeout = 20 * time.Millisecond
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.registerBoundCandidate(t)

	h.planCreator = func(ctx context.Context, _, _ string) (wechat.PlanReceipt, error) {
		<-ctx.Done()
		return wechat.PlanReceipt{}, ctx.Err()
	}

	h.coord.onDownload(h.child, 3, wechat.DownloadRequestParams{ObjectID: "obj-1"})
	response := h.child.lastResponse(t)
	if response.ok {
		t.Fatalf("超时不该给成功回执：%+v", response)
	}
	if response.code != wechat.CodeDownloadTimeout {
		t.Errorf("错误码 = %q，期望 %q", response.code, wechat.CodeDownloadTimeout)
	}
}

func TestDownloadRequest_DoesNotHangOnStop(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.registerBoundCandidate(t)

	started := make(chan struct{})
	h.planCreator = func(ctx context.Context, _, _ string) (wechat.PlanReceipt, error) {
		close(started)
		<-ctx.Done()
		return wechat.PlanReceipt{}, ctx.Err()
	}

	go h.coord.onDownload(h.child, 4, wechat.DownloadRequestParams{ObjectID: "obj-1"})
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("请求没有进入建计划")
	}

	if _, err := h.coord.Stop(context.Background()); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}

	deadline := time.After(3 * time.Second)
	for {
		h.child.mu.Lock()
		count := len(h.child.responses)
		h.child.mu.Unlock()
		if count > 0 {
			response := h.child.lastResponse(t)
			if response.ok {
				t.Errorf("停止时在途请求必须按失败应答：%+v", response)
			}
			return
		}
		select {
		case <-deadline:
			t.Fatal("停止后仍没有回执（悬挂，违反 [04 §5.7]）")
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// 候选不可用与"不是当前绑定"必须给**不同**的码（[04 §5.5] 的两行）。
func TestDownloadRequest_UnknownCandidateUsesCandidateUnavailable(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.registerBoundCandidate(t)

	h.coord.onDownload(h.child, 5, wechat.DownloadRequestParams{ObjectID: "obj-other"})
	response := h.child.lastResponse(t)
	if response.code != wechat.CodePlanRejected {
		t.Errorf("非当前内容 → %q，期望 %q", response.code, wechat.CodePlanRejected)
	}

	h.coord.onDownload(h.child, 6, wechat.DownloadRequestParams{ObjectID: "obj-1", VariantID: "v-missing"})
	response = h.child.lastResponse(t)
	if response.code != wechat.CodeCandidateUnavailable {
		t.Errorf("档位不存在 → %q，期望 %q", response.code, wechat.CodeCandidateUnavailable)
	}
}

// ---------------------------------------------------------------------------
// 装配校验与证书
// ---------------------------------------------------------------------------

func TestNew_RequiresAdapterDeclaredHosts(t *testing.T) {
	_, err := New(Options{
		CertDir:     t.TempDir(),
		BinaryPath:  "x.exe",
		PlanCreator: func(context.Context, string, string) (wechat.PlanReceipt, error) { return wechat.PlanReceipt{}, nil },
	})
	if err == nil {
		t.Fatal("缺少适配器声明的主机清单时必须报错（A-102：不猜默认域名）")
	}
}

func TestNew_RequiresPlanCreator(t *testing.T) {
	_, err := New(Options{
		CertDir:  t.TempDir(),
		TLSHosts: []string{"capture.example"},
	})
	if err == nil {
		t.Fatal("缺少建计划入口时必须报错（否则页内下载只能静默失败）")
	}
}

func TestCertInstall_MapsErrorToInstallFailed(t *testing.T) {
	h := newHarness(t, nil)
	h.installer.installErr = cert.ErrInstallFailed

	_, err := h.coord.CertInstall()
	if err == nil {
		t.Fatal("用户取消安装时必须报错")
	}
	if code := codeOf(t, err); code != wechat.CodeCertInstallFailed {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeCertInstallFailed)
	}
}

func TestCertStatus_ProjectsFingerprint(t *testing.T) {
	fingerprint := "ABCDEF0123456789ABCDEF0123456789ABCDEF01"
	h := newHarness(t, func(*Options) {})
	h.installer.status = cert.Status{
		Installed:   true,
		Fingerprint: strings.ToLower(fingerprint),
		Subject:     cert.RootCommonName,
	}

	// New 时读一次现场；这里改的是假安装器，所以再刷新一次（真实路径上安装成功也会刷新）。
	h.coord.refreshCert()

	status := h.coord.CertStatus()
	if !status.Installed {
		t.Fatal("已安装状态没有投影出来")
	}
	if status.Fingerprint == nil || *status.Fingerprint != fingerprint {
		t.Errorf("指纹 = %v，期望大写 %q", status.Fingerprint, fingerprint)
	}
	if h.coord.State().CertInstalled != true {
		t.Error("State.certInstalled 没同步")
	}
}

// ---------------------------------------------------------------------------
// 上游解析入口（每次启动重新解析）与候选事件
// ---------------------------------------------------------------------------

// 装配层的解析**返回错误**时，同样必须在写代理之前中止（[06 §7.2]）。
func TestStart_UpstreamResolverErrorAbortsBeforeSpawn(t *testing.T) {
	h := newHarness(t, func(opts *Options) {
		opts.Upstream = func() (string, error) { return "", errors.New("PAC 解析失败") }
	})

	_, err := h.coord.Start(context.Background())
	if err == nil {
		t.Fatal("上游解析失败时 Start 必须失败")
	}
	if code := codeOf(t, err); code != wechat.CodeUpstreamUnresolvable {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeUpstreamUnresolvable)
	}
	if h.spawnCalls != 0 {
		t.Error("上游解析失败时不得 spawn（[06 §7.5] 第 2 步在 spawn 之前）")
	}
	if h.backend.writeCount() != 0 {
		t.Error("上游解析失败时不得写系统代理（[06 §7.2]）")
	}
	if _, statErr := os.Stat(h.restorePath); !os.IsNotExist(statErr) {
		t.Errorf("中止后不该留下恢复凭据：%v", statErr)
	}
}

// 上游在**每次启动**时重新解析：程序运行期间用户改了代理，第二次启动用的是新值。
func TestStart_ResolvesUpstreamOnEveryStart(t *testing.T) {
	var calls int
	h := newHarness(t, func(opts *Options) {
		opts.Upstream = func() (string, error) {
			calls++
			if calls == 1 {
				return "", nil
			}
			return "http://127.0.0.1:7890", nil
		}
	})

	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("第一次 Start 失败: %v", err)
	}
	if got := h.child.lastStartParams(t).Upstream; got != "" {
		t.Errorf("第一次上游 = %q，期望空串（直连）", got)
	}
	if _, err := h.coord.Stop(context.Background()); err != nil {
		t.Fatalf("Stop 失败: %v", err)
	}
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("第二次 Start 失败: %v", err)
	}
	if got := h.child.lastStartParams(t).Upstream; got != "http://127.0.0.1:7890" {
		t.Errorf("第二次上游 = %q，期望重新解析到的地址", got)
	}
	if calls != 2 {
		t.Errorf("上游解析次数 = %d，期望每次启动各一次（2）", calls)
	}
}

// 装配期缺上游解析入口必须报错：不猜「直连」（[06 §7.2]）。
func TestNew_RequiresUpstreamResolver(t *testing.T) {
	_, err := New(Options{
		CertDir:     t.TempDir(),
		BinaryPath:  "x.exe",
		TLSHosts:    []string{"capture.example"},
		PlanCreator: func(context.Context, string, string) (wechat.PlanReceipt, error) { return wechat.PlanReceipt{}, nil },
	})
	if err == nil {
		t.Fatal("缺少上游解析入口时必须报错（不猜直连）")
	}
}

// `captureCandidate` 事件（[04 §4.1]）：登记候选后推一条视图，且**不含秘密**。
func TestCandidateEvent_PushesViewWithoutSecrets(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.registerBoundCandidate(t)

	h.mu.Lock()
	views := append([]CandidateView(nil), h.candidates...)
	h.mu.Unlock()
	if len(views) == 0 {
		t.Fatal("候选登记后没有推 captureCandidate 事件")
	}
	view := views[len(views)-1]
	if view.ObjectID != "obj-1" {
		t.Errorf("事件载荷的 objectId = %q，期望 obj-1", view.ObjectID)
	}
	if view.VariantCount != len(view.Variants) {
		t.Errorf("variantCount = %d，与 variants 长度 %d 不一致", view.VariantCount, len(view.Variants))
	}

	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("序列化视图失败: %v", err)
	}
	lowered := strings.ToLower(string(encoded))
	for _, secret := range []string{"http://", "https://", "encfilekey", "token", "sign=", "decode", "394253653", "media.example"} {
		if strings.Contains(lowered, secret) {
			t.Errorf("候选视图泄露了 %q：%s", secret, encoded)
		}
	}
}

// ---------------------------------------------------------------------------
// 证据冲突（B-707）
// ---------------------------------------------------------------------------

// TestDiagnosticEvent_RecordsConflictAndBlocksSubmit 覆盖 B-707：bridge 在页内下载按钮
// 认不出当前视频时上报 `current_video_ambiguous`，父进程必须把它落成**可见状态**并
// 拒绝提交——界面靠 lastErrorCode 判定「已拒绝绑定」，后端不写就永远只显示「未绑定」。
func TestDiagnosticEvent_RecordsConflictAndBlocksSubmit(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.registerBoundCandidate(t)

	if _, err := h.coord.ResolveCandidate("obj-1", ""); err != nil {
		t.Fatalf("冲突前应可提交: %v", err)
	}

	h.child.onEvent(wechat.Event{
		Event: wechat.EventDiagnostic,
		Data: mustJSON(t, wechat.DiagnosticEvent{
			Reason: wechat.DiagCurrentVideoAmbiguous,
			Count:  1,
		}),
	})

	state := h.coord.State()
	if state.LastErrorCode == nil || *state.LastErrorCode != wechat.DiagCurrentVideoAmbiguous {
		t.Fatalf("lastErrorCode = %v，期望 %q", state.LastErrorCode, wechat.DiagCurrentVideoAmbiguous)
	}
	if state.LastErrorMessage == nil || !strings.Contains(*state.LastErrorMessage, "拒绝绑定") {
		t.Errorf("lastErrorMessage = %v，期望写明已拒绝绑定", state.LastErrorMessage)
	}
	if state.Phase == wechat.PhaseFailed {
		t.Error("证据冲突不是致命错误：phase 不该变成 failed")
	}

	if _, err := h.coord.ResolveCandidate("obj-1", ""); err == nil {
		t.Fatal("证据冲突时必须拒绝提交（B-707）")
	} else if code := codeOf(t, err); code != wechat.CodePlanRejected {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodePlanRejected)
	}

	// 重新绑定成功 → 冲突解除，提交恢复。
	h.child.onEvent(wechat.Event{
		Event: wechat.EventFeed,
		Data:  mustJSON(t, wechat.FeedEvent{ObjectID: "obj-1", Bound: true}),
	})
	if state := h.coord.State(); state.LastErrorCode != nil {
		t.Errorf("重新绑定后 lastErrorCode 仍为 %q", *state.LastErrorCode)
	}
	if _, err := h.coord.ResolveCandidate("obj-1", ""); err != nil {
		t.Fatalf("重新绑定后应可提交: %v", err)
	}
}

// TestDiagnosticEvent_OtherReasonsOnlyCount 覆盖「只有歧义原因会改提交判定」：
// 其余八个 reason 只计观察数，不得写错误码、不得影响提交。
func TestDiagnosticEvent_OtherReasonsOnlyCount(t *testing.T) {
	h := newHarness(t, nil)
	if _, err := h.coord.Start(context.Background()); err != nil {
		t.Fatalf("Start 失败: %v", err)
	}
	h.registerBoundCandidate(t)

	h.child.onEvent(wechat.Event{
		Event: wechat.EventDiagnostic,
		Data: mustJSON(t, wechat.DiagnosticEvent{
			Reason: wechat.DiagInternalAPIObserved,
			Count:  3,
		}),
	})

	state := h.coord.State()
	if state.LastErrorCode != nil || state.LastErrorMessage != nil {
		t.Errorf("普通诊断事件不该写错误：code=%v message=%v", state.LastErrorCode, state.LastErrorMessage)
	}
	if state.ObservationCount != 3 {
		t.Errorf("observationCount = %d，期望 3", state.ObservationCount)
	}
	if _, err := h.coord.ResolveCandidate("obj-1", ""); err != nil {
		t.Fatalf("普通诊断事件不该影响提交: %v", err)
	}
}
