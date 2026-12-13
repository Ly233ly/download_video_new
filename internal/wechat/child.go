package wechat

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Ly233ly/download_video_new/internal/platform"
	proxysupport "github.com/Ly233ly/download_video_new/internal/proxy"
)

// stopResult 是 stop 的 result（[04 §5.2]：只回 {"phase":"stopped"}）。
type stopResult struct {
	Phase string `json:"phase"`
}

// Options 是子进程的运行参数（[04 §5.1] 的启动参数 + 测试注入点）。
//
// 启动参数只有三个：--capture-port、--cert-dir、--parent-pid。其余字段是测试用的
// 接缝（管道、时钟、代理后端），生产路径一律走零值默认。
type Options struct {
	// CapturePort 是回环监听端口（--capture-port）；0 表示由系统分配。
	CapturePort int
	// CertDir 是证书目录（--cert-dir）；空串表示用 [platform.CertsDir]。
	CertDir string
	// ParentPID 是父进程 PID（--parent-pid）。父进程消失的**权威信号是 stdin EOF**
	// （[04 §5.4]），这个值只用于日志定位。
	ParentPID int

	// In / Out 是协议管道（默认 os.Stdin / os.Stdout），Err 是日志（默认 os.Stderr）。
	In  io.Reader
	Out io.Writer
	Err io.Writer

	// Certificates 是证书能力（由 cmd 层注入，包装 [cert.Authority]）。
	Certificates CertificateProvider
	// AckTimeout 是等 downloadRequest 回执的上限（默认 [DownloadAckTimeout]）。
	AckTimeout time.Duration
	// RestorePath 是代理恢复凭据路径（默认 [platform.ProxyRestorePath]）。
	RestorePath string
	// ProxyBackend 是系统代理后端（默认 [proxysupport.RegistryBackend]）。
	ProxyBackend proxysupport.Backend
	// Exit 是"发完 fatal 事件后结束进程"的出口（默认 os.Exit）。测试注入以观察退出。
	Exit func(code int)
}

// parameterEnvelope 是父 → 子消息的信封（请求或回执）。
type parameterEnvelope struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
	OK     *bool           `json:"ok"`
	Result json.RawMessage `json:"result"`
	Error  *ProtoError     `json:"error"`
}

// Child 是 liudi-capture 子进程的运行期（[04 §5] 的完整生命周期）。
//
// 它只做四件事：读管道、按方法分派、把 bridge 上报归一成事件、在退出路径上做一次
// 代理兜底恢复。**不碰下载、数据库、Eagle 与系统代理的写方向**（[01 §9] N2）。
type Child struct {
	opts Options
	in   *bufio.Reader
	out  io.Writer
	log  *log.Logger

	registry *Registry

	outMu sync.Mutex

	stateMu sync.Mutex
	phase   string
	lastErr *ProtoError

	// 以下只在读循环（单 goroutine）里使用。
	proxy       *Proxy
	broker      *DownloadBroker
	session     string
	fingerprint string

	// statsSource 供 `state` 读取代理侧计数（[04 §3.3.6.1]）。
	//
	// 必须是**原子**引用：`emitState` 也会从代理的连接 goroutine 里被调用
	// （candidate / feed / diagnostic 事件），而 `proxy` 本身只在读循环里改写。
	// 读循环之外直接读 c.proxy 会是数据竞争。
	statsSource atomic.Pointer[Proxy]
}

// NewChild 构造子进程运行期（不启动任何监听）。
func NewChild(opts Options) *Child {
	if opts.In == nil {
		opts.In = os.Stdin
	}
	if opts.Out == nil {
		opts.Out = os.Stdout
	}
	if opts.Err == nil {
		opts.Err = os.Stderr
	}
	if opts.AckTimeout <= 0 {
		opts.AckTimeout = DownloadAckTimeout
	}
	if opts.Exit == nil {
		opts.Exit = os.Exit
	}
	return &Child{
		opts:     opts,
		in:       bufio.NewReaderSize(opts.In, 64<<10),
		out:      opts.Out,
		log:      log.New(opts.Err, "", log.LstdFlags),
		registry: NewRegistry(),
		phase:    PhaseStopped,
	}
}

// Run 跑协议读循环，直到 shutdown、stdin EOF 或不可恢复的读写错误。
//
// stdin EOF 是"父进程已消失"的权威信号（[04 §5.4]）：此时按兜底路径恢复代理再退出。
func (c *Child) Run() error {
	c.logf("捕获子进程启动 parentPID=%d", c.opts.ParentPID)
	for {
		line, tooLong, err := readLimitedLine(c.in, MaxLineBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				c.logf("stdin 已关闭，进入兜底恢复")
				c.onParentGone()
				return nil
			}
			return err
		}
		if tooLong {
			// 超限即 capture_payload_too_large，**不截断、不拼接**（[04 §5.6]）。
			// 超限行读不到 id，因此 id 固定为 0（04 §5.6 未规定这种情形的 id）。
			c.replyError(0, CodePayloadTooLarge, "单行消息超过 1 MiB 上限")
			continue
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if done := c.handleLine(line); done {
			return nil
		}
	}
}

// handleLine 处理一条协议消息；返回 true 表示应当退出进程。
func (c *Child) handleLine(line []byte) bool {
	var envelope parameterEnvelope
	if err := json.Unmarshal(line, &envelope); err != nil {
		c.replyError(0, CodeBadRequest, "消息不是合法 JSON")
		return false
	}
	if envelope.Method == "" {
		if envelope.OK == nil {
			c.replyError(envelope.ID, CodeBadRequest, "消息缺少 method")
			return false
		}
		// 父进程对 downloadRequest 的回执（[04 §5.7]）。
		if c.broker != nil {
			c.broker.Complete(envelope.ID, Response{
				ID:     envelope.ID,
				OK:     *envelope.OK,
				Result: envelope.Result,
				Error:  envelope.Error,
			})
		}
		return false
	}
	if !isJSONObject(envelope.Params) {
		// 一般规则见 [04 §5.5]（params 不是对象 → capture_bad_request）。`set_upstream`
		// 例外：它的入参形状错误按「上游无法安全解析」处理（[11 T-WX-22]），因为对这条
		// 方法而言「参数不成形」就是「上游不可用」的同一种失败，重试也无意义。
		code := CodeBadRequest
		if envelope.Method == MethodSetUpstream {
			code = CodeUpstreamUnresolvable
		}
		c.replyError(envelope.ID, code, "params 必须是对象")
		return false
	}
	return c.handleRequest(envelope.ID, envelope.Method, envelope.Params)
}

// handleRequest 分派父 → 子的五个方法（[04 §5.2]：只有这五个）。
func (c *Child) handleRequest(id int, method string, params json.RawMessage) bool {
	switch method {
	case MethodStart:
		c.handleStart(id, params)
	case MethodStop:
		c.handleStop()
		c.reply(id, stopResult{Phase: PhaseStopped})
		c.emitState()
	case MethodState:
		c.reply(id, c.currentState())
	case MethodSetUpstream:
		c.handleSetUpstream(id, params)
	case MethodShutdown:
		c.handleStop()
		c.reply(id, struct{}{})
		c.logf("收到 shutdown，退出")
		return true
	default:
		c.replyError(id, CodeBadRequest, "未知的请求方法")
	}
	return false
}

// handleSetUpstream 是 [04 §5.2] 的 set_upstream：**只热替换上游**。
//
// 它由重新接管流程在第 4 步调用（[06 §7.6.4]），并且固定**先于**写系统代理：
// 上游换了但代理没写成，只是回到原状；代理写了而上游没换，会让微信流量进到错误的上游。
// 子进程在这里**不读写系统代理**（[06 §7.5] 的「子进程边界」行）。
func (c *Child) handleSetUpstream(id int, params json.RawMessage) {
	if c.proxy == nil {
		c.replyError(id, CodeBadRequest, "捕获尚未开始")
		return
	}
	// 缺 `upstream` 键也是形状非法（[11 T-WX-22]）：裸结构体会把缺键解成空串，
	// 而空串有确定语义（直连），所以必须单独判一次键是否存在。
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(params, &fields); err != nil {
		c.replyError(id, CodeUpstreamUnresolvable, "上游代理地址无法解析")
		return
	}
	if _, present := fields["upstream"]; !present {
		c.replyError(id, CodeUpstreamUnresolvable, "上游代理地址无法解析")
		return
	}
	var payload SetUpstreamParams
	if err := json.Unmarshal(params, &payload); err != nil {
		c.replyError(id, CodeUpstreamUnresolvable, "上游代理地址无法解析")
		return
	}
	if err := c.proxy.SetUpstream(payload.Upstream); err != nil {
		c.logf("热替换上游失败: %v", err)
		c.replyError(id, CodeUpstreamUnresolvable, "上游代理地址无法解析")
		return
	}
	c.reply(id, struct{}{})
	c.emitState()
}

// handleStart 是 [04 §5.2] 的 start：**收到它之前不监听、不输出 ready**。
//
// 顺序固定：装载证书 → 配置主机清单与上游 → 监听回环端口 → 回 result → 输出 ready。
func (c *Child) handleStart(id int, params json.RawMessage) {
	if c.proxy != nil {
		c.replyError(id, CodeBadRequest, "捕获已在运行")
		return
	}
	var start StartParams
	if len(bytes.TrimSpace(params)) > 0 {
		if err := json.Unmarshal(params, &start); err != nil {
			c.fail(id, CodeBadRequest, "start 参数无法解析")
			return
		}
	}
	if len(start.TLSHosts) == 0 {
		// 主机清单只能来自适配器（A-102）：缺失时按"无捕获域名"报错，不猜默认值。
		c.fail(id, CodeBadRequest, "未声明需终止 TLS 的主机")
		return
	}
	c.setPhase(PhaseStarting)

	certDir := c.opts.CertDir
	if certDir == "" {
		resolved, err := platform.CertsDir()
		if err != nil {
			c.fail(id, CodeCertInvalid, "证书目录不可用")
			return
		}
		certDir = resolved
	}
	if c.opts.Certificates == nil {
		// 编程错误（cmd 层必须注入）；按内部错误处理，不猜一个默认实现。
		c.fail(id, CodeInternalError, "证书能力未配置")
		return
	}
	leaf, err := c.opts.Certificates.Prepare(certDir, start.TLSHosts)
	if err != nil {
		c.logf("准备证书失败: %v", err)
		c.fail(id, certCode(err), "根证书或叶证书不可用，请重新安装证书")
		return
	}
	session, err := NewSessionToken()
	if err != nil {
		c.fail(id, CodeInternalError, "会话标识生成失败")
		return
	}
	broker := NewDownloadBroker(c.opts.AckTimeout, c.sendDownloadRequest)
	proxy, err := NewProxy(ProxyConfig{
		Session:     session,
		TLSHosts:    start.TLSHosts,
		BypassHosts: start.BypassHosts,
		Upstream:    start.Upstream,
		Leaf:        leaf,
		Registry:    c.registry,
		Broker:      broker,
		Emitter:     c,
		Logf:        c.logf,
		OnFatal:     c.onFatal,
	})
	if err != nil {
		code := CodeInternalError
		message := "捕获代理无法启动"
		if errors.Is(err, errUpstreamInvalid) {
			code, message = CodeUpstreamUnresolvable, "上游代理地址无法解析"
		}
		if errors.Is(err, errLeafInvalid) {
			code, message = CodeCertInvalid, "叶证书不可用"
		}
		c.fail(id, code, message)
		return
	}
	address, err := proxy.Start(c.opts.CapturePort)
	if err != nil {
		proxy.Stop()
		c.logf("回环端口监听失败: %v", err)
		c.fail(id, CodeListenFailed, "回环端口不可用")
		return
	}

	c.proxy = proxy
	c.statsSource.Store(proxy)
	c.broker = broker
	c.session = session
	c.fingerprint = leaf.Fingerprint
	c.setPhase(PhaseWaitingWechat)

	result := StartResult{ListenAddr: address, CertFingerprint: leaf.Fingerprint}
	c.reply(id, result)
	// 另行输出 ready（[04 §5.2]）：父进程收到后才写系统代理。
	c.emit(EventReady, result)
	c.emitState()
	c.logf("捕获已就绪 addr=%s", address)
}

// handleStop 停止监听、释放端口并清空内存上下文；**绝不读写系统代理**
// （[04 §5.2] 的 stop 行、[06 §7.5] 的「子进程边界」行）。
func (c *Child) handleStop() {
	if c.proxy != nil {
		c.proxy.Stop()
		c.proxy = nil
	}
	// 未运行时十项计数全 0（[04 §3.3.6.1]）：停止后不再有代理侧事实可报。
	c.statsSource.Store(nil)
	if c.broker != nil {
		// 在途 downloadRequest 一律按失败应答，不得悬挂（[04 §5.7] 的「停止与崩溃」行）。
		c.broker.FailAll("捕获已停止")
		c.broker = nil
	}
	// B-721：停止时清空未提交的 feed、签名与解密上下文。
	c.registry.Reset()
	c.session = ""
	c.fingerprint = ""
	c.setPhase(PhaseStopped)
	c.logf("捕获已停止")
}

// onParentGone 是**兜底**路径：父进程消失（stdin EOF）时恢复代理再退出。
//
// 这是安全网，不是常规路径（[04 §5.4]、[06 §7.5]）：常规情况下父进程是代理设置与
// 恢复的唯一协调者，子进程从不读写系统代理。
func (c *Child) onParentGone() {
	if c.proxy != nil {
		c.proxy.Stop()
		c.proxy = nil
	}
	c.statsSource.Store(nil)
	if c.broker != nil {
		c.broker.FailAll("捕获已终止")
		c.broker = nil
	}
	c.registry.Reset()

	path := c.opts.RestorePath
	if path == "" {
		resolved, err := platform.ProxyRestorePath()
		if err != nil {
			c.logf("兜底恢复：无法定位恢复凭据")
			return
		}
		path = resolved
	}
	backend := c.opts.ProxyBackend
	if backend == nil {
		backend = proxysupport.RegistryBackend{}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		outcome, err := proxysupport.Restore(path, backend)
		if err != nil {
			// 失败必须保留凭据文件（[01 §6.3] 的 P2），由下次启动第 2 步继续尝试。
			c.logf("兜底恢复代理失败 outcome=%s", outcome)
			return
		}
		c.logf("兜底恢复代理结束 outcome=%s", outcome)
	}()
	select {
	case <-done:
	case <-time.After(proxysupport.RestoreTimeout + time.Second):
		c.logf("兜底恢复代理超时")
	}
}

// CandidateEvent 上报候选（含内存媒体信息；父进程不得落盘，B-721、B-722）。
func (c *Child) CandidateEvent(candidate Candidate) {
	c.emit(EventCandidate, candidate)
	if c.registry.Count() > 0 {
		c.setPhase(PhaseCapturing)
	}
	c.emitState()
}

// FeedEvent 上报当前绑定（[04 §5.3]）。**只报本进程的结论**，冲突判定在页面侧（B-707）。
func (c *Child) FeedEvent(event FeedEvent) {
	c.emit(EventFeed, event)
	c.emitState()
}

// DiagnosticEvent 上报计数（无秘密）。
func (c *Child) DiagnosticEvent(event DiagnosticEvent) {
	c.emit(EventDiagnostic, event)
	c.emitState()
}

// onFatal 处理不可恢复失败：先发 fatal 事件，再退出进程（[04 §5.3] 的 fatal 行）。
//
// 顺序不能反：父进程要靠这条事件把状态置为 failed 并提示用户，而不是只看到"捕获进程
// 意外结束"。
func (c *Child) onFatal(protoError *ProtoError) {
	if protoError == nil {
		protoError = &ProtoError{Code: CodeInternalError, Message: "捕获发生不可恢复错误"}
	}
	c.stateMu.Lock()
	c.phase = PhaseFailed
	c.lastErr = protoError
	c.stateMu.Unlock()
	c.emit(EventFatal, protoError)
	c.emitState()
	c.logf("不可恢复错误 code=%s", protoError.Code)
	c.opts.Exit(1)
}

// sendDownloadRequest 把 downloadRequest 写进管道（子 → 父的唯一请求，[04 §5.7]）。
func (c *Child) sendDownloadRequest(request Request) error {
	return c.writeMessage(request)
}

func (c *Child) reply(id int, result any) {
	encoded, err := json.Marshal(result)
	if err != nil {
		c.replyError(id, CodeInternalError, "应答编码失败")
		return
	}
	_ = c.writeMessage(Response{ID: id, OK: true, Result: encoded})
}

func (c *Child) replyError(id int, code, message string) {
	_ = c.writeMessage(Response{ID: id, OK: false, Error: &ProtoError{Code: code, Message: message}})
}

// fail 记下最后一个错误、置为 failed 并回错误应答（[04 §3.3.6]：failed 时 lastError 非空）。
func (c *Child) fail(id int, code, message string) {
	c.stateMu.Lock()
	c.phase = PhaseFailed
	c.lastErr = &ProtoError{Code: code, Message: message}
	c.stateMu.Unlock()
	c.replyError(id, code, message)
	c.emitState()
}

func (c *Child) emit(name string, data any) {
	encoded, err := json.Marshal(data)
	if err != nil {
		return
	}
	if err := c.writeMessage(Event{Event: name, Data: encoded}); err != nil {
		c.logf("事件写出失败 event=%s", name)
	}
}

func (c *Child) emitState() {
	c.emit(EventState, c.currentState())
}

func (c *Child) setPhase(phase string) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.phase = phase
	if phase != PhaseFailed {
		c.lastErr = nil
	}
}

func (c *Child) currentState() StateResult {
	c.stateMu.Lock()
	phase := c.phase
	lastErr := c.lastErr
	c.stateMu.Unlock()
	// 无代理时十项全 0（[04 §3.3.6.1]）；有代理时现取计数，不缓存。
	stats := ProxyStats{}
	if source := c.statsSource.Load(); source != nil {
		stats = source.ProxyStats()
	}
	return StateResult{
		Phase:            phase,
		CandidateCount:   c.registry.Count(),
		ObservationCount: c.registry.ObservationCount(),
		ActiveObjectID:   c.registry.ActiveObjectID(),
		LastError:        lastErr,
		ProxyStats:       stats,
	}
}

// writeMessage 序列化写出一条单行 JSON（UTF-8，一行一条，不得跨行）。
func (c *Child) writeMessage(value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	encoded = append(encoded, '\n')
	c.outMu.Lock()
	defer c.outMu.Unlock()
	_, err = c.out.Write(encoded)
	return err
}

func (c *Child) logf(format string, args ...any) {
	c.log.Printf(format, args...)
}

// certCode 把证书错误映射成协议错误码（[04 §5.5]）。
func certCode(err error) string {
	if errors.Is(err, ErrCertInvalid) {
		return CodeCertInvalid
	}
	return CodeInternalError
}

// isJSONObject 判断 params 是否是 JSON 对象（缺失按空对象处理）。
func isJSONObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return true
	}
	return trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}'
}

// readLimitedLine 读一行，超过 limit 时**吞掉整行**并报告超限（不截断、不拼接）。
func readLimitedLine(reader *bufio.Reader, limit int) ([]byte, bool, error) {
	buffer := bytes.Buffer{}
	tooLong := false
	for {
		fragment, err := reader.ReadSlice('\n')
		if err == nil {
			if tooLong {
				return nil, true, nil
			}
			if buffer.Len()+len(fragment) > limit {
				return nil, true, nil
			}
			buffer.Write(fragment)
			return bytes.TrimRight(buffer.Bytes(), "\r\n"), false, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			if !tooLong {
				if buffer.Len()+len(fragment) > limit {
					tooLong = true
					buffer.Reset()
				} else {
					buffer.Write(fragment)
				}
			}
			continue
		}
		if errors.Is(err, io.EOF) {
			if tooLong {
				return nil, true, io.EOF
			}
			if len(fragment) > 0 {
				buffer.Write(fragment)
			}
			if buffer.Len() == 0 {
				return nil, false, io.EOF
			}
			return bytes.TrimRight(buffer.Bytes(), "\r\n"), false, nil
		}
		return nil, false, err
	}
}
