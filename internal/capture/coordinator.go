package capture

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ly233ly/download_video_new/internal/cert"
	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/proxy"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 协调者实现（[06 §2]、[06 §7.5]、[04 §5]）。
//
// 它只做四件事，每件都有明确的"唯一负责人"含义：
//   - **进程**：spawn / 停 / 杀 `liudi-capture.exe`；
//   - **代理**：写与恢复的**唯一**协调者（子进程只在父进程消失时兜底）；
//   - **会话内存**：候选、变体与解密键（B-721/B-722，不落盘）；
//   - **状态机**：六个 phase 与 lastError（[04 §3.3.6]）。
//
// 下载执行、数据库与 Eagle **不在这里**（[06 §1] 的边界）。

const (
	// readyTimeout 是等子进程 `ready` 的上限。[04 §7] 的 I8 建议 10 s
	// （与 [01 §5.3] 的关闭预算同量级），本轮按建议值实现；超时即终止子进程且
	// **不改代理**（[04 §5.1]）。
	readyTimeout = 10 * time.Second
	// stopTimeout 是等子进程 `stop` 应答的上限。超时即强杀（[04 §5.4] 的挂死分支），
	// 强杀后由主进程恢复代理。
	stopTimeout = 3 * time.Second
)

// ackTimeout 是 `downloadRequest` 的回执上限（[04 §5.7]、[04 §7] 的 I9）。
//
// 取协议常量而不是另写一个数字：子进程按同一个值放弃等待。测试需要把它压到
// 毫秒级（否则一条超时用例要跑 10 s），所以它是变量而非常态常量——**生产路径不改它**。
var ackTimeout = wechat.DownloadAckTimeout

// 运行期轮询的两个时限（[06 §7.6.2] 第 2 条、[04 §3.3.6.1] 的刷新时机）。
//
// 都是变量：用例要把周期压到毫秒级才能断言「超时只跳过本轮」，而生产路径只读不写。
var (
	// pollInterval 是现场检测与代理计数的刷新周期：**2 秒**。
	pollInterval = 2 * time.Second
	// stateCallTimeout 是 `state` 调用的超时：**1 秒**。超时只跳过本轮。
	stateCallTimeout = time.Second
)

// proxyLostNotice 是系统代理被外部改写时的**固定文案**（[06 §7.6.1]，逐字）。
//
// 界面**逐字**显示它，不得改写、不得拼接地址；文案本身不含地址、端口、路径与 URL。
const proxyLostNotice = "系统代理已被其他软件改写，微信流量不再经过捕获代理。请点「重新接管流量」，或在代理软件中关闭系统代理后重新开始捕获。"

// Error 是捕获层的稳定错误：机器码取自 [04 §5.5]，消息可直接展示。
//
// 消息**不得**含路径、URL 或秘密（G2、G3）——本包所有构造点都只用固定文案。
type Error struct {
	Code    string
	Message string
}

// Error 实现 error。
//
// **不提供 `Code()` 方法**：机器码已经是字段（与 [wechat.ProtoError] 同形），
// 同名字段与方法在 Go 里不能共存；上层用 errors.As 取字段即可。
func (e *Error) Error() string { return e.Message }

// 装配期可替换的实现点。
//
// 存在的理由只有一个：测试**不得**真的启动子进程、改写开发机的系统代理或弹证书
// 确认框（[12 §5.2] 的 T2 不污染用户环境）。生产路径不经过任何分支判断。
var (
	spawnCaptureProcess = func(binaryPath string, port int, certDir string, parentPID int) (childProcess, error) {
		return spawnProcess(binaryPath, port, certDir, parentPID)
	}
	newProxyBackend     = func() proxy.Backend { return proxy.RegistryBackend{} }
	newCertInstaller    = func() cert.Installer { return cert.NewInstaller() }
	reserveLoopbackPort = reservePort
	resolveRestorePath  = func() (string, error) {
		dir, err := platform.DataDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(dir, proxy.FileName), nil
	}
)

// coordinator 是 [Coordinator] 的唯一实现。
type coordinator struct {
	opts      Options
	sessionID string

	// lifecycle 串行化 Start / Stop / Close：并发点两次"开始捕获"不该起两个子进程。
	lifecycle sync.Mutex
	// pushMu 串行化 StateSink 调用，避免两次推送的事件在界面上倒序。
	pushMu sync.Mutex

	mu       sync.Mutex
	state    State
	session  *session
	proc     childProcess
	inFlight map[string]struct{}

	// sessionCtx 是本次捕获的父上下文：停止时取消，让在途建计划立刻有结论
	// （[04 §5.7]：停止时在途请求按失败应答，**不得**悬挂）。
	sessionCtx    context.Context
	cancelSession context.CancelFunc
	stopping      bool
	closed        bool
	// fatalCode 记住子进程最后上报的 `fatal.code`：进程随后退出，
	// 崩溃收尾要沿用它，否则"证书不可用"会被笼统成"进程意外退出"（[04 §5.3]）。
	fatalCode string
	// conflict 记住页面证据互相矛盾（B-707）：bridge 认不出当前视频时上报
	// `diagnostic.reason = current_video_ambiguous`，父进程据此拒绝一切提交，直到
	// 重新绑定成功。它与 lastError 分开记：lastError 会被子进程的 `state.lastError`
	// 与启动/停止迁移覆盖，而"拒绝提交"这件事不能被它们悄悄清掉。
	conflict bool

	proxyBackend proxy.Backend
	restorePath  string
	installer    cert.Installer

	// appliedEndpoint 是本次会话**实际写入**的 `ProxyServer` 值（含子进程在 ready 里
	// 报告实际监听地址后的校正值）。归属判定只认它（[06 §7.6.1]）：当前系统代理
	// `ProxyEnable == 1` 且 `ProxyServer == appliedEndpoint` 才算仍归本程序。
	// `Stop` 与崩溃收尾后清空——没有"我们写入的值"就没有归属可判。
	appliedEndpoint string

	// pollCancel 停掉运行期轮询（[06 §7.6.2] 第 2 条）：Stop / 子进程退出 / Close 时取消。
	pollCancel context.CancelFunc
	// lastPushed 是上一次推送内容的指纹（[06 §7.6.2] 第 3 条）：相同就不重复推。
	// 由 pushMu 保护。
	lastPushed string
}

// newCoordinator 构造协调者并做一次证书现场读取（界面要能立刻渲染证书区）。
func newCoordinator(opts Options) (*coordinator, error) {
	if strings.TrimSpace(opts.CertDir) == "" {
		return nil, errors.New("捕获协调者需要证书目录")
	}
	if len(trimmedHosts(opts.TLSHosts)) == 0 {
		// A-102：域名只能来自适配器声明。缺失时按"无捕获域名"报错，**不猜默认值**。
		return nil, errors.New("捕获协调者需要适配器声明的 TLS 主机清单")
	}
	if opts.PlanCreator == nil {
		// 没有建计划入口时页内下载只能失败。提前在装配期报出来，而不是等用户点了按钮。
		return nil, errors.New("捕获协调者需要建计划入口")
	}
	if opts.Upstream == nil {
		// 上游解析是装配层的职责（[06 §7.5] 第 2 步）：没有入口就无法在写代理之前判断
		// 「能不能安全解析」，只能猜——而猜错的后果是用户断网（[06 §7.2]）。
		return nil, errors.New("捕获协调者需要上游解析入口")
	}

	path, err := resolveRestorePath()
	if err != nil {
		return nil, fmt.Errorf("解析数据目录失败: %w", err)
	}
	sessionID, err := newSessionID()
	if err != nil {
		return nil, err
	}

	instance := &coordinator{
		opts:         opts,
		sessionID:    sessionID,
		session:      newSession(),
		inFlight:     make(map[string]struct{}),
		proxyBackend: newProxyBackend(),
		restorePath:  path,
		installer:    newCertInstaller(),
	}
	instance.state.Phase = wechat.PhaseStopped

	if status, statusErr := instance.installer.Status(instance.opts.CertDir); statusErr == nil {
		instance.applyCertStatus(status)
	}
	return instance, nil
}

// ---------------------------------------------------------------------------
// 状态视图
// ---------------------------------------------------------------------------

// State 返回当前状态视图（[04 §3.3.6]），不触发任何副作用。
func (c *coordinator) State() State { return c.snapshot() }

// snapshot 组装一次完整视图：状态机字段 + 会话计数 + 现场归属 + 浏览器模式提示。
func (c *coordinator) snapshot() State {
	c.mu.Lock()
	view := c.state
	running := c.proc != nil
	applied := c.appliedEndpoint
	c.mu.Unlock()

	view.CandidateCount = c.session.count()
	if observed := c.session.observedCount(); observed > view.ObservationCount {
		view.ObservationCount = observed
	}

	// 未运行时代理侧计数十项全 0（[04 §3.3.6.1]）：没有代理就没有代理侧事实可报。
	if !running {
		view.ProxyStats = wechat.ProxyStats{}
	}

	// 现场归属核对（[06 §7.6.2] 第 1 条）：**每次都现读注册表**，不复用启动时写下的值。
	// 读 IO 放在锁外（注册表读取可能走系统调用）；只有「凭据仍归我们 + 子进程在运行」
	// 时才有"被改写"这回事——未运行时 proxyLost 恒 false（[04 §3.3.6]）。
	view.ProxyLost = false
	view.ProxyNotice = nil
	if running && view.ProxyApplied && applied != "" {
		if current, err := c.proxyBackend.Read(); err == nil {
			if current.ProxyEnable != 1 || current.ProxyServer != applied {
				// 只告知，**绝不自动抢回**（[06 §7.6.1]、B-724）。
				notice := proxyLostNotice
				view.ProxyLost = true
				view.ProxyNotice = &notice
			}
		}
	}

	// browserModeNotice 由装配层给（B-226）：只有浏览器下载模式下才非空。
	view.BrowserModeNotice = nil
	if c.opts.BrowserModeNotice != nil {
		if notice := strings.TrimSpace(c.opts.BrowserModeNotice()); notice != "" {
			view.BrowserModeNotice = &notice
		}
	}
	return view
}

// push 推一次完整状态（前端直接覆盖，[04 §4.1]）。
//
// **按内容指纹去重**（[06 §7.6.2] 第 3 条）：运行期每 2 秒轮询一次，计数不变时
// 内容也一模一样，重复推送只会让界面无谓重绘、让事件通道噪声变大。
func (c *coordinator) push() {
	view := c.snapshot()
	encoded, marshalErr := json.Marshal(view)

	c.pushMu.Lock()
	defer c.pushMu.Unlock()

	if marshalErr == nil {
		fingerprint := string(encoded)
		if fingerprint == c.lastPushed {
			return
		}
		c.lastPushed = fingerprint
	}
	if sink := c.opts.StateSink; sink != nil {
		sink(view)
	}

	c.mu.Lock()
	c.state.BrowserModeNotice = view.BrowserModeNotice
	c.mu.Unlock()
}

// pushCandidate 推一条候选视图（`captureCandidate` 事件，[04 §4.1]）。
//
// 与 [coordinator.push] 共用 pushMu：状态与候选两类事件在界面上的先后因此不会颠倒。
// 找不到该候选（没有 objectId 的上报被 [session.upsert] 丢弃）时不推。
func (c *coordinator) pushCandidate(objectID string) {
	sink := c.opts.CandidateSink
	if sink == nil || objectID == "" {
		return
	}
	view, ok := c.session.view(objectID)
	if !ok {
		return
	}
	c.pushMu.Lock()
	sink(view)
	c.pushMu.Unlock()
}

// transitionTo 是唯一的状态迁移入口：改 phase、改 lastError、推状态。
func (c *coordinator) transitionTo(phase string, code, message *string) {
	c.mu.Lock()
	c.state.Phase = phase
	c.state.LastErrorCode = code
	c.state.LastErrorMessage = message
	c.mu.Unlock()
	c.push()
}

// ---------------------------------------------------------------------------
// 启动
// ---------------------------------------------------------------------------

// Start 启动捕获，顺序**不可调换**（[06 §7.5]）：
//
//	① 原子写 proxy-restore.json（快照 original）
//	② 校验上游可解析（失败即中止：不写代理、不 spawn）
//	③ spawn liudi-capture.exe
//	④ 等子进程 ready
//	⑤ 写系统代理（记录 applied）
//	⑥ 推送 CaptureState
//
// 任何一步失败都**不得**留下半成品代理。
func (c *coordinator) Start(ctx context.Context) (State, error) {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()

	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return c.snapshot(), &Error{Code: wechat.CodeInternalError, Message: "捕获协调者已关闭"}
	}
	if c.proc != nil {
		// 幂等：已在运行就返回当前状态（界面的"开始"按钮可能被点两次）。
		state := c.state
		c.mu.Unlock()
		return state, nil
	}
	c.mu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}

	c.transitionTo(wechat.PhaseStarting, nil, nil)

	port, err := reserveLoopbackPort()
	if err != nil {
		return c.failStart(wechat.CodeListenFailed, "没有可用的本机回环端口")
	}
	endpoint, err := proxy.Endpoint(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return c.failStart(wechat.CodeListenFailed, "没有可用的本机回环端口")
	}

	// ① 快照：只落盘，不改系统代理。
	credential, err := proxy.Snapshot(c.restorePath, c.proxyBackend, endpoint, c.opts.BypassHosts)
	if err != nil {
		return c.failStart(wechat.CodeInternalError, "写入代理恢复快照失败")
	}

	// ② 上游：解析在装配层完成（[06 §7.5] 第 2 步），**每次启动都重新解析一次**——
	//    用户的代理可能在程序运行期间改变。这里只做最后的形状校验。
	//    失败时必须**在写代理之前**中止（[06 §7.2]：宁可捕获起不来，也不能让用户断网）。
	upstream, resolveErr := c.opts.Upstream()
	if resolveErr != nil || validateUpstream(upstream) != nil {
		_ = proxy.Discard(c.restorePath)
		return c.failStart(wechat.CodeUpstreamUnresolvable, "上游代理无法安全解析，已中止捕获")
	}

	// ③ spawn：失败时代理未改，删掉快照即可（它是本程序写的，不属于"他人的设置"）。
	proc, spawnErr := spawnCaptureProcess(c.opts.BinaryPath, port, c.opts.CertDir, os.Getpid())
	if spawnErr != nil {
		_ = proxy.Discard(c.restorePath)
		return c.failStart(wechat.CodeSpawnFailed, "视频号捕获组件无法启动，请重新安装后重试")
	}
	proc.setHandlers(c.handleEvent, c.onDownload, c.onChildExit)

	sessionCtx, cancelSession := context.WithCancel(context.Background())
	c.mu.Lock()
	c.proc = proc
	c.session = newSession()
	c.inFlight = make(map[string]struct{})
	c.sessionCtx = sessionCtx
	c.cancelSession = cancelSession
	c.state.ActiveObjectID = nil
	c.state.ActiveTitle = nil
	c.state.CandidateCount = 0
	c.state.ObservationCount = 0
	// 新会话不继承上一次的冲突标记。
	c.conflict = false
	c.mu.Unlock()

	// ④ start + ready。两个都要等到：`start` 的应答说明参数被接受，
	//    `ready` 说明监听真的起来了（[04 §5.1] 的「就绪」行）。
	startCtx, cancelStart := context.WithTimeout(ctx, readyTimeout+time.Second)
	defer cancelStart()

	params := wechat.StartParams{
		TLSHosts:    trimmedHosts(c.opts.TLSHosts),
		BypassHosts: trimmedHosts(c.opts.BypassHosts),
		Upstream:    strings.TrimSpace(upstream),
	}
	if _, callErr := proc.call(startCtx, wechat.MethodStart, params); callErr != nil {
		return c.abortStart(proc, startErrorCode(callErr), "视频号捕获组件未能开始捕获")
	}
	if _, readyErr := proc.waitReady(startCtx); readyErr != nil {
		return c.abortStart(proc, startErrorCode(readyErr), "视频号捕获组件未在限时内就绪")
	}

	// ⑤ 写系统代理：**只有** ready 之后才写。子进程报告的端口与预留值不同时
	//    先修正凭据文件里的 applied——否则恢复判定会把它当成"别人改的"而跳过。
	if actual := strings.TrimSpace(proc.ListenAddr()); actual != "" {
		if actualEndpoint, endpointErr := proxy.Endpoint(actual); endpointErr == nil && actualEndpoint != endpoint {
			credential.Applied.ProxyServer = actualEndpoint
			if saveErr := proxy.Save(c.restorePath, credential); saveErr != nil {
				return c.abortStart(proc, wechat.CodeInternalError, "写入代理恢复快照失败")
			}
		}
	}
	if applyErr := proxy.Apply(c.proxyBackend, credential); applyErr != nil {
		// 写失败：先按归属规则尽量回滚，再把捕获置为失败。
		_ = c.restoreProxy()
		return c.abortStart(proc, wechat.CodeInternalError, "写入系统代理失败")
	}

	// ⑥ 推送状态。不覆盖子进程已经推进到的更后阶段（例如 already capturing）。
	//    同时记下**最终** applied 的端点：归属判定只认它（[06 §7.6.1]）。
	c.mu.Lock()
	c.state.ProxyApplied = true
	c.appliedEndpoint = strings.TrimSpace(credential.Applied.ProxyServer)
	if c.state.Phase == wechat.PhaseStarting {
		c.state.Phase = wechat.PhaseWaitingWechat
	}
	c.state.LastErrorCode = nil
	c.state.LastErrorMessage = nil
	c.mu.Unlock()
	c.push()

	// 运行期轮询（[06 §7.6.2] 第 2 条）：只在子进程存在时运行。
	c.startPolling(proc)

	return c.snapshot(), nil
}

// abortStart 结束一次未完成的启动：杀子进程、清会话、删快照。
//
// **只在系统代理未被写入（或已回滚）时调用**——代理写过之后收尾必须走 [proxy.Restore]，
// 否则会丢掉 original（B-719）。
func (c *coordinator) abortStart(proc childProcess, code, message string) (State, error) {
	proc.kill()

	c.mu.Lock()
	if c.proc == proc {
		c.proc = nil
	}
	c.cancelSessionLocked()
	c.mu.Unlock()

	_ = proxy.Discard(c.restorePath)
	return c.failStart(code, message)
}

// failStart 把启动失败落成 failed 状态并返回稳定错误码。
func (c *coordinator) failStart(code, message string) (State, error) {
	c.transitionTo(wechat.PhaseFailed, &code, &message)
	return c.snapshot(), &Error{Code: code, Message: message}
}

// ---------------------------------------------------------------------------
// 停止
// ---------------------------------------------------------------------------

// Stop 停止捕获并恢复代理（[04 §5.4]、[06 §7.5]）：
//
//	先让子进程 stop（它只停监听）→ **主进程**恢复代理 → 删恢复文件 → 推送状态。
//
// 子进程挂死时强杀，崩溃时由 [coordinator.onChildExit] 恢复代理。
func (c *coordinator) Stop(ctx context.Context) (State, error) {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}

	c.mu.Lock()
	proc := c.proc
	if proc != nil {
		c.stopping = true
	}
	c.mu.Unlock()

	// 轮询在 Stop 时停止（[06 §7.6.2]）：停止过程中再发 `state` 只会和收尾抢时序。
	c.stopPolling()

	if proc == nil {
		// 幂等：即便没有子进程也要把代理收尾（崩溃路径可能留下 applied）。
		restoreErr := c.restoreProxy()
		c.clearAppliedEndpoint()
		c.resetSession()
		c.transitionTo(wechat.PhaseStopped, nil, nil)
		return c.snapshot(), restoreErr
	}

	c.transitionTo(wechat.PhaseStopping, nil, nil)

	stopCtx, cancel := context.WithTimeout(ctx, stopTimeout)
	defer cancel()
	if _, err := proc.call(stopCtx, wechat.MethodStop, struct{}{}); err != nil {
		// 挂死分支：超时即强杀（[04 §5.4]）。强杀之后仍由主进程恢复代理。
		proc.kill()
	}

	restoreErr := c.restoreProxy()

	proc.kill()
	c.mu.Lock()
	if c.proc == proc {
		c.proc = nil
	}
	c.stopping = false
	c.cancelSessionLocked()
	c.mu.Unlock()
	// 收尾之后不再有"我们写入的值"：归属判定随之失效（[06 §7.6.1]）。
	c.clearAppliedEndpoint()

	c.resetSession()
	c.transitionTo(wechat.PhaseStopped, nil, nil)
	return c.snapshot(), restoreErr
}

// Close 释放子进程与管道，**不碰代理**（代理归属由 [Coordinator.Stop] 收尾）。
func (c *coordinator) Close() error {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()

	c.stopPolling()
	c.mu.Lock()
	c.closed = true
	proc := c.proc
	c.proc = nil
	c.cancelSessionLocked()
	c.mu.Unlock()
	c.clearAppliedEndpoint()

	if proc != nil {
		proc.kill()
	}
	return nil
}

// ---------------------------------------------------------------------------
// 子进程退出与事件
// ---------------------------------------------------------------------------

// onChildExit 处理子进程崩溃/挂死（[04 §5.4] 的「崩溃归属」行）。
func (c *coordinator) onChildExit(proc childProcess, reason error) {
	c.mu.Lock()
	if c.proc != proc {
		// 已经不是当前子进程（Stop 收尾中或已重启）：不重复恢复代理。
		c.mu.Unlock()
		return
	}
	c.proc = nil
	if c.closed || c.stopping {
		c.cancelSessionLocked()
		c.mu.Unlock()
		return
	}
	c.cancelSessionLocked()
	c.mu.Unlock()

	// 子进程崩溃/挂死：先停轮询，再由主进程恢复代理（[06 §7.5] 的「崩溃归属」）。
	c.stopPolling()
	_ = c.restoreProxy()
	c.clearAppliedEndpoint()

	c.mu.Lock()
	reported := c.fatalCode
	c.fatalCode = ""
	c.mu.Unlock()

	code := wechat.CodeInternalError
	message := "视频号捕获进程意外退出，系统代理已恢复"
	switch {
	case reported != "":
		// 子进程已经给了稳定码（例如 capture_cert_invalid / capture_listen_failed）：
		// 沿用它，用户才知道该重装证书还是换个端口重试（[04 §5.5]）。
		code = reported
		message = "视频号捕获已中止：" + MessageForCaptureCode(reported)
	case errors.Is(reason, errPayloadTooLarge):
		message = "视频号捕获进程的消息超过单行上限，捕获已中止"
	}
	c.transitionTo(wechat.PhaseFailed, &code, &message)
}

// handleEvent 处理子 → 父的单向事件（[04 §5.3]）。
func (c *coordinator) handleEvent(event wechat.Event) {
	switch event.Event {
	case wechat.EventState:
		var payload wechat.StateResult
		if err := json.Unmarshal(event.Data, &payload); err != nil {
			return
		}
		c.applyChildState(payload)
	case wechat.EventCandidate:
		var payload wechat.Candidate
		if err := json.Unmarshal(event.Data, &payload); err != nil {
			return
		}
		c.session.upsert(payload, time.Now())
		c.syncCounts()
		c.push()
		c.pushCandidate(strings.TrimSpace(payload.ObjectID))
	case wechat.EventFeed:
		var payload wechat.FeedEvent
		if err := json.Unmarshal(event.Data, &payload); err != nil {
			return
		}
		c.applyFeed(payload)
	case wechat.EventDiagnostic:
		var payload wechat.DiagnosticEvent
		if err := json.Unmarshal(event.Data, &payload); err != nil {
			return
		}
		c.session.observe(payload.Count)
		c.applyDiagnostic(payload)
		c.syncCounts()
		c.push()
	case wechat.EventFatal:
		var payload wechat.FatalEvent
		if err := json.Unmarshal(event.Data, &payload); err != nil {
			return
		}
		// 只记码：子进程的 message 虽按契约不含秘密，但跨进程文案不该直接成为
		// 用户可见文本（E3/G2），最终文案由本包按码给出。
		if payload.Code != "" {
			c.mu.Lock()
			c.fatalCode = payload.Code
			c.mu.Unlock()
		}
	}
}

// applyChildState 把 `state` 事件投影进视图：父进程只补充自己掌握的事实
// （证书、代理归属、浏览器模式提示），子进程给的其余字段逐值采用。
func (c *coordinator) applyChildState(payload wechat.StateResult) {
	c.mu.Lock()
	if isKnownPhase(payload.Phase) {
		c.state.Phase = payload.Phase
	}
	if payload.ActiveObjectID != nil && strings.TrimSpace(*payload.ActiveObjectID) != "" {
		id := strings.TrimSpace(*payload.ActiveObjectID)
		c.state.ActiveObjectID = &id
		if title := c.session.title(id); title != "" {
			c.state.ActiveTitle = &title
		}
		// 子进程确认了当前绑定 = 页面又能确定当前视频了，冲突标记随之解除。
		c.clearConflictLocked()
	} else {
		c.state.ActiveObjectID = nil
		c.state.ActiveTitle = nil
	}
	if payload.LastError != nil {
		code := payload.LastError.Code
		message := payload.LastError.Message
		c.state.LastErrorCode = &code
		c.state.LastErrorMessage = &message
	}
	// 代理侧计数随 `state`（事件与轮询结果）一起刷新（[06 §7.6.3]）；只计数，无秘密。
	c.state.ProxyStats = payload.ProxyStats
	c.mu.Unlock()

	c.session.setObserved(payload.ObservationCount)
	c.syncCounts()
	c.push()
}

// applyFeed 处理当前绑定（[06 §5]）：只认**子进程**给出的 bound 结论，
// 父进程不自行判断"哪条是当前视频"（[06 §5.2]：作者、时长、最后到达的一条都不构成证据）。
func (c *coordinator) applyFeed(payload wechat.FeedEvent) {
	id := strings.TrimSpace(payload.ObjectID)

	c.mu.Lock()
	switch {
	case payload.Bound && id != "":
		c.state.ActiveObjectID = &id
		if title := c.session.title(id); title != "" {
			c.state.ActiveTitle = &title
		}
		// 重新绑定成功 = 页面又能确定当前视频了，冲突标记随之解除。
		c.clearConflictLocked()
	case c.state.ActiveObjectID != nil && *c.state.ActiveObjectID == id:
		// 绑定失效（blob 播放器 emptied/loadstart、切换到别的视频，[06 §5.4]）。
		c.state.ActiveObjectID = nil
		c.state.ActiveTitle = nil
	}
	c.mu.Unlock()

	c.push()
}

// conflictMessageText 是证据冲突时写进 lastErrorMessage 的固定文案（[09 §3.2] 的
// 「已拒绝绑定」）。界面**逐字**显示后端给的值，所以文案只在这里一处；不含路径、
// URL 与秘密（[04 §3.3.6]）。
const conflictMessageText = "页面信息互相矛盾，已拒绝绑定；请在微信中只播放一个视频后重试"

// applyDiagnostic 把 `diagnostic` 事件里的**冲突信号**落成可见状态（[06 §5]、B-707）。
//
// 其它 reason 只计观察数；`current_video_ambiguous` 是唯一会改变提交判定的那个：
// bridge 在页内下载按钮认不出当前视频时上报它。父进程不自行判断"哪条是当前视频"
// （[06 §5.2]），但必须把"页面自己都认不出"如实呈现并拒绝提交——否则桌面侧会拿着
// 一条过期绑定建计划，页内回执也会承诺一个并不确定的当前视频。
func (c *coordinator) applyDiagnostic(payload wechat.DiagnosticEvent) {
	if strings.TrimSpace(payload.Reason) != wechat.DiagCurrentVideoAmbiguous {
		return
	}
	code := wechat.DiagCurrentVideoAmbiguous
	message := conflictMessageText

	c.mu.Lock()
	c.conflict = true
	c.state.LastErrorCode = &code
	c.state.LastErrorMessage = &message
	c.mu.Unlock()
}

// clearConflictLocked 在重新绑定成功时清掉冲突标记。调用方必须已持有 c.mu。
//
// 只清父进程自己写下的那个码：子进程上报的 `state.lastError` 与启动/停止迁移留下的
// 错误不是冲突，不能被这里抹掉（[12 §3.3]：不编造、不覆盖别人的事实）。
func (c *coordinator) clearConflictLocked() {
	if !c.conflict {
		return
	}
	c.conflict = false
	if c.state.LastErrorCode != nil && *c.state.LastErrorCode == wechat.DiagCurrentVideoAmbiguous {
		c.state.LastErrorCode = nil
		c.state.LastErrorMessage = nil
	}
}

// syncCounts 把会话计数同步进视图。
func (c *coordinator) syncCounts() {
	count := c.session.count()
	observed := c.session.observedCount()

	c.mu.Lock()
	c.state.CandidateCount = count
	if observed > c.state.ObservationCount {
		c.state.ObservationCount = observed
	}
	c.mu.Unlock()
}

// ---------------------------------------------------------------------------
// 候选与提交
// ---------------------------------------------------------------------------

// Candidates 返回候选视图（[04 §3.3.7]）：不含 URL、封面、decodeKey、token。
func (c *coordinator) Candidates() []CandidateView { return c.session.views() }

// ResolveCandidate 只返回**当前绑定内容**的上下文（[06 §5]：只有当前内容可提交）。
func (c *coordinator) ResolveCandidate(candidateID, variantID string) (CandidateSource, error) {
	id := strings.TrimSpace(candidateID)
	if id == "" {
		return CandidateSource{}, &Error{
			Code:    wechat.CodeCandidateUnavailable,
			Message: "候选不存在或已过期，请重新进入视频号页面",
		}
	}

	c.mu.Lock()
	active := c.state.ActiveObjectID
	sessionID := c.sessionID
	conflict := c.conflict
	c.mu.Unlock()

	if conflict {
		// 页面证据互相矛盾（B-707）：页内与桌面两侧一律拒绝，不拿过期绑定建计划。
		return CandidateSource{}, &Error{
			Code:    wechat.CodePlanRejected,
			Message: conflictMessageText,
		}
	}
	if active == nil || *active != id {
		return CandidateSource{}, &Error{
			Code:    wechat.CodePlanRejected,
			Message: "只能提交当前播放的视频，请先让目标视频处于播放状态",
		}
	}
	return c.session.resolve(id, variantID, sessionID)
}

// onDownload 处理子 → 父的 `downloadRequest`（[04 §5.7]）。
//
// 它必须**总有结论**：成功给回执，失败给错误码，绝不悬挂（停止时由会话上下文取消）。
func (c *coordinator) onDownload(proc childProcess, id int, params wechat.DownloadRequestParams) {
	receipt, err := c.createPlan(params)
	if err != nil {
		code, message := captureErrorCode(err)
		_ = proc.respondError(id, code, message)
		return
	}
	_ = proc.respond(id, receipt)
}

// createPlan 走与桌面候选页**同一条**建计划入口（[04 §5.7] 的「创建逻辑」行）。
func (c *coordinator) createPlan(params wechat.DownloadRequestParams) (wechat.PlanReceipt, error) {
	objectID := strings.TrimSpace(params.ObjectID)
	if objectID == "" {
		return wechat.PlanReceipt{}, &Error{Code: wechat.CodeBadRequest, Message: "下载请求缺少内容标识"}
	}

	// 同一 objectId 同时只允许一个在途请求（[04 §5.7] 的「并发」行）。
	if err := c.reserveObject(objectID); err != nil {
		return wechat.PlanReceipt{}, err
	}
	defer c.releaseObject(objectID)

	// 先做一次可用性/当前绑定检查：它决定回执是 candidate_unavailable 还是 plan_rejected，
	// 而这一步不产生任何副作用（[06 §5]）。
	if _, err := c.ResolveCandidate(objectID, params.VariantID); err != nil {
		return wechat.PlanReceipt{}, err
	}

	c.mu.Lock()
	base := c.sessionCtx
	c.mu.Unlock()
	if base == nil {
		base = context.Background()
	}
	ctx, cancel := context.WithTimeout(base, ackTimeout)
	defer cancel()

	receipt, err := c.opts.PlanCreator(ctx, objectID, strings.TrimSpace(params.VariantID))
	if err != nil {
		return wechat.PlanReceipt{}, planRejection(err)
	}
	return receipt, nil
}

func (c *coordinator) reserveObject(objectID string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, exists := c.inFlight[objectID]; exists {
		return &Error{Code: wechat.CodePlanRejected, Message: "该内容的下载请求正在处理中，请稍候"}
	}
	c.inFlight[objectID] = struct{}{}
	return nil
}

func (c *coordinator) releaseObject(objectID string) {
	c.mu.Lock()
	delete(c.inFlight, objectID)
	c.mu.Unlock()
}

// ---------------------------------------------------------------------------
// 证书
// ---------------------------------------------------------------------------

// CertStatus 读证书库现场；读取失败时返回未安装的零值而不是错误
// （[09 §3.2]：界面必须有东西可渲染）。
func (c *coordinator) CertStatus() CertStatus {
	status, err := c.installer.Status(c.opts.CertDir)
	if err != nil {
		return CertStatus{NeedsUserConfirm: true}
	}
	return projectCertStatus(status)
}

// CertInstall 触发安装（会弹 Windows 确认框，B-702）。用户取消即失败，保留原状。
func (c *coordinator) CertInstall() (CertStatus, error) {
	status, err := c.installer.Install(c.opts.CertDir)
	if err != nil {
		c.refreshCert()
		if errors.Is(err, cert.ErrInstallFailed) {
			return c.CertStatus(), &Error{
				Code:    wechat.CodeCertInstallFailed,
				Message: "根证书未安装：需要你亲自在 Windows 确认框中允许，取消即保持原状",
			}
		}
		return c.CertStatus(), &Error{
			Code:    wechat.CodeCertInvalid,
			Message: "证书材料不可用，请重新开始一次捕获以生成证书",
		}
	}
	c.applyCertStatus(status)
	return projectCertStatus(status), nil
}

func (c *coordinator) refreshCert() {
	if status, err := c.installer.Status(c.opts.CertDir); err == nil {
		c.applyCertStatus(status)
	}
}

func (c *coordinator) applyCertStatus(status cert.Status) {
	c.mu.Lock()
	c.state.CertInstalled = status.Installed
	if status.Installed && strings.TrimSpace(status.Fingerprint) != "" {
		fingerprint := strings.ToUpper(strings.TrimSpace(status.Fingerprint))
		c.state.CertFingerprint = &fingerprint
	} else {
		c.state.CertFingerprint = nil
	}
	c.mu.Unlock()
}

func projectCertStatus(status cert.Status) CertStatus {
	view := CertStatus{
		Installed:        status.Installed,
		Subject:          status.Subject,
		NeedsUserConfirm: status.NeedsUserConfirm,
	}
	if fingerprint := strings.TrimSpace(status.Fingerprint); fingerprint != "" {
		normalized := strings.ToUpper(fingerprint)
		view.Fingerprint = &normalized
	}
	if status.NotAfter != nil {
		notAfter := status.NotAfter.UTC().Format(time.RFC3339)
		view.NotAfter = &notAfter
	}
	return view
}

// ---------------------------------------------------------------------------
// 代理收尾
// ---------------------------------------------------------------------------

// restoreProxy 走**恢复方向**的唯一路径：只有"当前值 == applied"才写回 original
// （B-719：其他软件后来改过的不覆盖）。
func (c *coordinator) restoreProxy() error {
	outcome, err := proxy.Restore(c.restorePath, c.proxyBackend)

	// OutcomeFailed 表示没恢复成功 → 代理仍算"本程序持有"，等下次启动再试（P2）。
	owned := outcome == proxy.OutcomeFailed
	c.mu.Lock()
	c.state.ProxyApplied = owned
	c.mu.Unlock()
	return err
}

// ---------------------------------------------------------------------------
// 现场检测与重新接管（[06 §7.6]）
// ---------------------------------------------------------------------------

// startPolling 起运行期轮询（[06 §7.6.2] 第 2 条）：每 [pollInterval] 向子进程调一次
// `state`，刷新代理侧十项计数。**只在子进程存在时**运行。
func (c *coordinator) startPolling(proc childProcess) {
	c.stopPolling()
	ctx, cancel := context.WithCancel(context.Background())
	c.mu.Lock()
	c.pollCancel = cancel
	c.mu.Unlock()
	go c.pollLoop(ctx, proc)
}

// stopPolling 停掉轮询；没有在跑的轮询时是幂等的。
func (c *coordinator) stopPolling() {
	c.mu.Lock()
	cancel := c.pollCancel
	c.pollCancel = nil
	c.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// pollLoop 是轮询主体。
//
// 纪律：**超时或失败只跳过本轮**（[06 §7.6.2] 第 2 条）。不视为崩溃、不触发崩溃恢复、
// 不中止捕获、不清零上一轮的计数（[06 §7.6.3] 的「刷新」行：不清零冒充）。
func (c *coordinator) pollLoop(ctx context.Context, proc childProcess) {
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}

		c.mu.Lock()
		current := c.proc
		c.mu.Unlock()
		if current != proc {
			// 子进程已不是当前那个（已停止或被替换）：本轮之后结束轮询。
			return
		}

		callCtx, cancelCall := context.WithTimeout(ctx, stateCallTimeout)
		raw, callErr := proc.call(callCtx, wechat.MethodState, struct{}{})
		cancelCall()
		if callErr != nil {
			continue
		}
		var payload wechat.StateResult
		if err := json.Unmarshal(raw, &payload); err != nil {
			continue
		}
		c.applyProxyStats(payload.ProxyStats)
	}
}

// applyProxyStats 只把代理侧计数写进视图并推送。
//
// 轮询**不参与状态机迁移**：phase 与 lastError 仍只由 `state` 事件推进
// （[06 §7.5] 的「子进程边界」行）；这里多写的字段越少，误覆盖的面就越小。
func (c *coordinator) applyProxyStats(stats wechat.ProxyStats) {
	c.mu.Lock()
	c.state.ProxyStats = stats
	c.mu.Unlock()
	c.push()
}

// clearAppliedEndpoint 清掉"本次会话写入的端点"（Stop / 崩溃收尾 / Close 之后）。
func (c *coordinator) clearAppliedEndpoint() {
	c.mu.Lock()
	c.appliedEndpoint = ""
	c.mu.Unlock()
}

// Reacquire 现场核对系统代理后**重新接管**流量（[06 §7.6.4] 的七步，顺序固定）。
//
// 只有用户点击「重新接管流量」才会走到这里；检测本身**不得**自动调用它（B-724）。
// 任一步失败都不得留下半成品：第 3 步之前没改任何东西，第 4 步之后才动系统代理，
// 第 6 步失败则尽力把当前值写回并删掉凭据。
func (c *coordinator) Reacquire(ctx context.Context) (State, error) {
	c.lifecycle.Lock()
	defer c.lifecycle.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}

	// 第 1 步：前置检查。
	c.mu.Lock()
	closed := c.closed
	proc := c.proc
	applied := c.appliedEndpoint
	c.mu.Unlock()
	if closed {
		return c.snapshot(), &Error{Code: wechat.CodeInternalError, Message: "捕获协调者已关闭"}
	}
	if proc == nil {
		return c.snapshot(), &Error{Code: wechat.CodeBadRequest, Message: "捕获尚未开始，无需重新接管"}
	}

	// 第 2 步：读**当前**系统代理；已归属本程序就是幂等——不改任何东西。
	current, readErr := c.proxyBackend.Read()
	if readErr != nil {
		return c.snapshot(), &Error{Code: wechat.CodeInternalError, Message: "读取系统代理设置失败"}
	}
	if applied != "" && current.ProxyEnable == 1 && current.ProxyServer == applied {
		return c.snapshot(), nil
	}

	// 端点必须已知：没有它就无法写出可判定的 applied。正常情况下它由 Start 写入。
	endpoint := applied
	if endpoint == "" {
		resolved, endpointErr := proxy.Endpoint(proc.ListenAddr())
		if endpointErr != nil {
			return c.snapshot(), &Error{Code: wechat.CodeInternalError, Message: "无法确定捕获代理的监听地址"}
		}
		endpoint = resolved
	}

	// 第 3 步：重新解析上游（现读现用，[06 §7.1]）。失败时**什么都没改**。
	upstream, resolveErr := c.opts.Upstream()
	if resolveErr != nil || validateUpstream(upstream) != nil {
		return c.snapshot(), &Error{Code: wechat.CodeUpstreamUnresolvable, Message: "上游代理无法安全解析，已中止以免断网"}
	}

	// 第 4 步：先热替换上游，再写系统代理（顺序不可调换，[06 §7.6.4] 的末行）。
	params := wechat.SetUpstreamParams{Upstream: strings.TrimSpace(upstream)}
	if _, callErr := proc.call(ctx, wechat.MethodSetUpstream, params); callErr != nil {
		// 子进程拒绝（未运行 / 形状非法）时不改系统代理，原样透出它的稳定码。
		if captureErr, ok := callErr.(*Error); ok {
			return c.snapshot(), captureErr
		}
		return c.snapshot(), &Error{Code: wechat.CodeInternalError, Message: "捕获进程未能接受新的上游设置"}
	}

	// 第 5 步：写新凭据。original = **当前（别人的）值**，停止时原样还回去
	// （[06 §7.6.5]）；bypassHosts 只来自适配器声明（A-102）。
	appliedSettings := current
	appliedSettings.ProxyEnable = 1
	appliedSettings.ProxyServer = endpoint
	appliedSettings.ProxyOverride = proxy.BuildOverride(current.ProxyOverride, c.opts.BypassHosts)
	appliedSettings.AutoConfigURL = ""
	credential := proxy.Credential{Original: current, Applied: appliedSettings}
	if saveErr := proxy.Save(c.restorePath, credential); saveErr != nil {
		return c.snapshot(), &Error{Code: wechat.CodeInternalError, Message: "写入代理恢复快照失败"}
	}

	// 第 6 步：写系统代理。失败则尽力把当前值写回并删掉凭据，不留半成品。
	if applyErr := proxy.Apply(c.proxyBackend, credential); applyErr != nil {
		_ = c.proxyBackend.Write(current)
		_ = proxy.Discard(c.restorePath)
		return c.snapshot(), &Error{Code: wechat.CodeInternalError, Message: "写入系统代理失败"}
	}

	// 第 7 步：置持有状态并推送（proxyLost 由 snapshot 现读判定，此时必然为 false）。
	c.mu.Lock()
	c.state.ProxyApplied = true
	c.appliedEndpoint = strings.TrimSpace(appliedSettings.ProxyServer)
	c.mu.Unlock()
	c.push()

	return c.snapshot(), nil
}

// ---------------------------------------------------------------------------
// 小工具
// ---------------------------------------------------------------------------

func (c *coordinator) cancelSessionLocked() {
	if c.cancelSession != nil {
		c.cancelSession()
		c.cancelSession = nil
		c.sessionCtx = nil
	}
}

func (c *coordinator) resetSession() {
	c.mu.Lock()
	c.session = newSession()
	c.inFlight = make(map[string]struct{})
	c.state.CandidateCount = 0
	c.state.ObservationCount = 0
	c.state.ActiveObjectID = nil
	c.state.ActiveTitle = nil
	// 会话结束即没有代理侧事实：十项计数归零（[04 §3.3.6.1]）。
	c.state.ProxyStats = wechat.ProxyStats{}
	c.conflict = false
	c.mu.Unlock()
}

// reservePort 预留一个回环端口交给子进程。
//
// 先探测再传参是必要的：[06 §7.5] 第 1 步要写"applied"（含端口），而它发生在
// spawn 之前。子进程报告的实际地址与预留值不同时，写代理前会再校正一次。
func reservePort() (int, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer func() { _ = listener.Close() }()

	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("无法取得回环端口")
	}
	return address.Port, nil
}

// validateUpstream 校验装配层解析好的上游地址。
//
// 只接受 `http(s)://host:port`（与子进程 `parseUpstream` 同一形状）；空串表示直连。
// 更复杂的解析（PAC / WPAD 优先级）在装配层完成——父子两侧对"上游是什么"必须只有一个答案（[06 §7.5]）。
func validateUpstream(raw string) error {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Host == "" || parsed.User != nil {
		return errors.New("上游代理地址无效")
	}
	if scheme := strings.ToLower(parsed.Scheme); scheme != "http" && scheme != "https" {
		return errors.New("上游代理只支持 http/https")
	}
	if parsed.Port() == "" {
		return errors.New("上游代理地址缺少端口")
	}
	return nil
}

// startErrorCode 取启动失败的稳定码：子进程给了码就用它（例如 capture_cert_invalid），
// 超时/管道断裂则归为捕获内部错误。
func startErrorCode(err error) string {
	var captureErr *Error
	if errors.As(err, &captureErr) {
		if captureErr.Code == "" {
			return wechat.CodeInternalError
		}
		return captureErr.Code
	}
	return wechat.CodeInternalError
}

// captureErrorCode 把内部错误拆成协议要求的 (code, message)。
func captureErrorCode(err error) (string, string) {
	var captureErr *Error
	if errors.As(err, &captureErr) {
		return captureErr.Code, captureErr.Message
	}
	return wechat.CodePlanRejected, "未能创建下载任务"
}

// planRejection 把建计划的失败收敛成协议码。
//
// **不复述原始错误**：它可能带地址、解密键或路径（E3、B-722）。
func planRejection(err error) error {
	var captureErr *Error
	if errors.As(err, &captureErr) {
		return captureErr
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return &Error{Code: wechat.CodeDownloadTimeout, Message: "建计划超时或捕获已停止，请重试"}
	}
	return &Error{Code: wechat.CodePlanRejected, Message: "未能创建下载任务，请在桌面端查看原因"}
}

// captureCodeMessages 是协议码 → 可直接展示的中文短文案（[04 §5.5] 的「处置」列）。
//
// 表放在这里而不是 service：崩溃收尾发生在捕获层，而 service 的 codeMessages
// 登记的是下载/计划类码——两套码**不得混用**（[04 §5.5] 的标题行）。
var captureCodeMessages = map[string]string{
	wechat.CodeCertInvalid:          "证书或私钥不可用，请重新生成并安装证书",
	wechat.CodeCertInstallFailed:    "根证书未安装：需要你亲自在 Windows 确认框中允许",
	wechat.CodeListenFailed:         "本机端口不可用，请重试",
	wechat.CodeUpstreamUnresolvable: "上游代理无法安全解析，已中止以免断网",
	wechat.CodeBadRequest:           "捕获进程收到了不合法的请求",
	wechat.CodeSessionMismatch:      "页面会话校验失败，请重新进入视频号页面",
	wechat.CodePayloadTooLarge:      "上报数据超过长度上限",
	wechat.CodeInternalError:        "捕获进程内部错误",
	wechat.CodeCandidateUnavailable: "候选或档位已不可用，请重新进入视频号页面",
	wechat.CodePlanRejected:         "未能创建下载任务",
	wechat.CodeDownloadTimeout:      "建计划超时，请重试",
	wechat.CodeSpawnFailed:          "视频号捕获组件无法启动，请重新安装后重试",
}

// MessageForCaptureCode 返回协议码对应的可展示文案；未知码回退成通用文案，
// **不回显原始错误**（E2/E3）。
func MessageForCaptureCode(code string) string {
	if message, ok := captureCodeMessages[code]; ok {
		return message
	}
	return "捕获进程报告了不可恢复的错误"
}

func isKnownPhase(phase string) bool {
	switch phase {
	case wechat.PhaseStopped, wechat.PhaseStarting, wechat.PhaseWaitingWechat,
		wechat.PhaseCapturing, wechat.PhaseStopping, wechat.PhaseFailed:
		return true
	}
	return false
}

func trimmedHosts(hosts []string) []string {
	if len(hosts) == 0 {
		return nil
	}
	trimmed := make([]string, 0, len(hosts))
	for _, host := range hosts {
		if value := strings.TrimSpace(host); value != "" {
			trimmed = append(trimmed, value)
		}
	}
	if len(trimmed) == 0 {
		return nil
	}
	return trimmed
}

// newSessionID 生成本次捕获的会话标识。
//
// 它只用于 [CandidateSource.SessionID]（原画创建期校验依赖它，[06 §6.3]），
// 与子进程给 bridge 的一次性 token 是**两件事**：前者标识"哪一次捕获"，
// 后者是本地 HTTP 通道的凭据（[06 §4.1]）。
func newSessionID() (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("生成捕获会话标识失败: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}
