package wechat

import (
	"bufio"
	"bytes"
	"compress/flate"
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// 代理的超时（[04 §7] 的 I8 相关口径：就绪要快、失败要早；媒体隧道不设死时限）。
const (
	dialTimeout      = 15 * time.Second
	handshakeTimeout = 10 * time.Second
	readHeadTimeout  = 30 * time.Second
	stopWait         = 3 * time.Second
)

// errUpstreamInvalid / errLeafInvalid 是 start 阶段的两类可分类失败。
var (
	errUpstreamInvalid = errors.New("上游代理地址无法解析")
	errLeafInvalid     = errors.New("叶证书不可用")
)

// Emitter 是代理向上报事件的出口。实现由子进程提供（写 stdout 的单向事件）。
//
// 三个事件都是**单向**：父进程不回执，代理对 bridge 的应答由本地登记表立即给出
// （[04 §5.3]、[06 §4.1]）。
type Emitter interface {
	CandidateEvent(Candidate)
	FeedEvent(FeedEvent)
	DiagnosticEvent(DiagnosticEvent)
}

// ProxyConfig 是代理的构造入参。主机清单只能来自 start 的 params（A-102）。
type ProxyConfig struct {
	Session     string
	TLSHosts    []string
	BypassHosts []string
	Upstream    string
	Leaf        PreparedCertificate
	Registry    *Registry
	Broker      *DownloadBroker
	Emitter     Emitter
	Logf        func(format string, args ...any)
	// OnFatal 在**不可恢复**的运行时失败时被调用（[04 §5.3]：随后要发 fatal 事件并退出）。
	// 典型场景是监听在未被要求停止的情况下死掉——继续假装捕获中只会让用户白等。
	OnFatal func(protoError *ProtoError)
}

// Proxy 是只监听回环的 MITM 代理（[06 §2.1]、B-703）。
//
// 职责边界：
//   - 只对 TLSHosts 终止 TLS 并注入 bridge / 插桩；
//   - BypassHosts **既不终止 TLS 也不转发其媒体请求**，原样隧道直连（B-704、B-706）；
//   - 其余 HTTP/HTTPS 透明转发；
//   - 两条本地路径（bridge.js / candidate）本地处理，不转发（[06 §4.1]）。
//
// **不读写系统代理**（[06 §7.5] 的「子进程边界」行）。
type Proxy struct {
	session     string
	tlsHosts    []string
	bypassHosts []string
	// upstream 是主进程给的上游端点（nil = 直连）。用原子指针而不是普通字段：
	// `set_upstream` 会**热替换**它（[04 §5.2]、[06 §7.6.4]），而每条连接都可能在
	// 另一个 goroutine 里读它。替换只影响**之后新建**的连接：每条连接只读一次。
	upstream  atomic.Pointer[upstreamEndpoint]
	tlsConfig *tls.Config
	registry  *Registry
	broker    *DownloadBroker
	emitter   Emitter
	logf      func(format string, args ...any)
	onFatal   func(*ProtoError)

	ctx      context.Context
	cancel   context.CancelFunc
	listener net.Listener
	conns    map[net.Conn]struct{}
	mu       sync.Mutex
	wg       sync.WaitGroup
	closing  atomic.Bool

	rejected atomic.Int64
	active   atomic.Int64
	peak     atomic.Int64
	handled  atomic.Int64
	// 代理侧计数（[04 §3.3.6.1]、[06 §7.6.3]）：只计数，不含主机名、地址、URL 与路径。
	tlsIntercepted      atomic.Int64
	tlsFailed           atomic.Int64
	bridgeServed        atomic.Int64
	htmlInjected        atomic.Int64
	scriptsInstrumented atomic.Int64
	upstreamFailures    atomic.Int64

	// dialOverride / originTLS 是**仅测试**使用的接缝（生产为 nil）：
	// 前者把"源站"指到本地假服务，后者放宽假服务自签证书的校验。
	// 两者都不改变生产行为——nil 时一律严格校验真实源站。
	dialOverride func(host string, port int) (net.Conn, error)
	originTLS    *tls.Config
}

// upstreamEndpoint 是主进程解析好的上游代理（[06 §7.5] 第 2 步：子进程不再自行解析）。
type upstreamEndpoint struct {
	host string
	port int
}

// NewProxy 校验入参与证书，构造代理（**不监听**）。
//
// 错误分类交给调用方映射：errUpstreamInvalid → capture_upstream_unresolvable，
// errLeafInvalid → capture_cert_invalid。
func NewProxy(config ProxyConfig) (*Proxy, error) {
	if config.Session == "" {
		return nil, fmt.Errorf("缺少会话标识")
	}
	if len(config.TLSHosts) == 0 {
		return nil, fmt.Errorf("未声明需终止 TLS 的主机")
	}
	if config.Registry == nil {
		return nil, fmt.Errorf("缺少候选登记表")
	}
	upstream, err := parseUpstream(config.Upstream)
	if err != nil {
		return nil, err
	}
	pair, err := tls.X509KeyPair(config.Leaf.CertPEM, config.Leaf.KeyPEM)
	if err != nil {
		return nil, errLeafInvalid
	}
	ctx, cancel := context.WithCancel(context.Background())
	logf := config.Logf
	if logf == nil {
		logf = func(string, ...any) {}
	}
	instance := &Proxy{
		session:     config.Session,
		tlsHosts:    normalizeHostPatterns(config.TLSHosts),
		bypassHosts: normalizeHostPatterns(config.BypassHosts),
		tlsConfig: &tls.Config{
			Certificates: []tls.Certificate{pair},
			MinVersion:   tls.VersionTLS12,
			NextProtos:   []string{"http/1.1"},
		},
		registry: config.Registry,
		broker:   config.Broker,
		emitter:  config.Emitter,
		logf:     logf,
		onFatal:  config.OnFatal,
		ctx:      ctx,
		cancel:   cancel,
		conns:    make(map[net.Conn]struct{}, 16),
	}
	instance.upstream.Store(upstream)
	return instance, nil
}

// Start 在 127.0.0.1:port 上监听（port 为 0 时由系统分配）并开始服务。
//
// 只监听回环地址（B-703）：显式写 127.0.0.1 而不是空主机，后者会监听全部网卡。
func (p *Proxy) Start(port int) (string, error) {
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return "", err
	}
	p.mu.Lock()
	p.listener = listener
	p.mu.Unlock()
	p.wg.Add(1)
	go p.serve(listener)
	return listener.Addr().String(), nil
}

// Stop 停止监听、释放端口并断开现有连接（[04 §5.2] 的 stop 行：不碰系统代理）。
func (p *Proxy) Stop() {
	if p.closing.Swap(true) {
		return
	}
	p.cancel()
	p.mu.Lock()
	listener := p.listener
	p.listener = nil
	for conn := range p.conns {
		_ = conn.Close()
	}
	p.conns = make(map[net.Conn]struct{}, 4)
	p.mu.Unlock()
	if listener != nil {
		_ = listener.Close()
	}
	done := make(chan struct{})
	go func() {
		p.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(stopWait):
		p.logf("停止代理时有连接未在 %s 内结束", stopWait)
	}
}

// fatal 通知调用方发生了不可恢复失败（只报一次，避免重复退出）。
func (p *Proxy) fatal(protoError *ProtoError) {
	if p.onFatal == nil {
		return
	}
	p.onFatal(protoError)
}

// Stats 返回连接统计（诊断与测试用；只报计数，无秘密）。
func (p *Proxy) Stats() (active, peak, rejected int64) {
	return p.active.Load(), p.peak.Load(), p.rejected.Load()
}

// ProxyStats 返回代理侧十项计数（[04 §3.3.6.1]、[06 §7.6.3]）。
//
// 只报计数：不含主机名、地址、URL、路径与秘密。父进程在运行期每 2 秒调一次
// `state` 把它取走（[06 §7.6.2]），再进入 `CaptureState.proxyStats`。
func (p *Proxy) ProxyStats() ProxyStats {
	active, peak, rejected := p.Stats()
	return ProxyStats{
		ConnectionsHandled:  int(p.handled.Load()),
		ActiveConnections:   int(active),
		PeakConnections:     int(peak),
		RejectedConnections: int(rejected),
		TLSIntercepted:      int(p.tlsIntercepted.Load()),
		TLSFailed:           int(p.tlsFailed.Load()),
		BridgeServed:        int(p.bridgeServed.Load()),
		HTMLInjected:        int(p.htmlInjected.Load()),
		ScriptsInstrumented: int(p.scriptsInstrumented.Load()),
		UpstreamFailures:    int(p.upstreamFailures.Load()),
	}
}

// currentUpstream 取当前生效的上游端点（nil = 直连）。
//
// 每条连接**只读一次**并在整个连接内沿用：`set_upstream` 只影响替换之后新建的
// 连接，已建立的连接不重连（[04 §5.2] 的 set_upstream 行）。
func (p *Proxy) currentUpstream() *upstreamEndpoint { return p.upstream.Load() }

// SetUpstream 热替换上游（[04 §5.2]、[06 §7.6.4] 第 4 步）。
//
// 「原子替换」的语义：解析成功才写；写的是**指针**，因此并发中的连接要么看到旧值、
// 要么看到新值，不会看到半新半旧的上游。解析失败返回 [errUpstreamInvalid]，
// 调用方据此回 capture_upstream_unresolvable，且**不改任何东西**（含系统代理）。
//
// 形状要求比 `start` 更严：**必须显式带端口**（`http://host:port` 或空串，[04 §5.2]）。
// [parseUpstream] 对缺端口会补 80——那是给 `start` 用的宽容（父进程已经校验过），
// 而热替换是用户在「重新接管」里触发的，静默补 80 等于替用户猜了一个上游。
func (p *Proxy) SetUpstream(raw string) error {
	trimmed := strings.TrimSpace(raw)
	endpoint, err := parseUpstream(trimmed)
	if err != nil {
		return err
	}
	if trimmed != "" {
		parsed, parseErr := url.Parse(trimmed)
		if parseErr != nil || parsed.Port() == "" {
			return errUpstreamInvalid
		}
	}
	p.upstream.Store(endpoint)
	return nil
}

func (p *Proxy) serve(listener net.Listener) {
	defer p.wg.Done()
	for {
		conn, err := listener.Accept()
		if err != nil {
			if p.closing.Load() {
				return
			}
			if temporary(err) {
				time.Sleep(20 * time.Millisecond)
				continue
			}
			p.logf("代理监听异常退出")
			p.fatal(&ProtoError{Code: CodeListenFailed, Message: "捕获代理已停止监听，请重新开始捕获"})
			return
		}
		if p.closing.Load() {
			_ = conn.Close()
			return
		}
		// 连接上限 128（[06 §9] 的实测教训：槽位太少会让播放器在首个媒体请求前卡死）。
		if !p.acquireSlot() {
			p.rejected.Add(1)
			_ = conn.Close()
			continue
		}
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			defer p.releaseSlot()
			p.trackConn(conn, true)
			defer p.trackConn(conn, false)
			p.handleConn(conn)
		}()
	}
}

// acquireSlot 用计数限制并发连接；槽位满时返回 false（由调用方关闭连接）。
func (p *Proxy) acquireSlot() bool {
	current := p.active.Add(1)
	if current > MaxProxyConnections {
		p.active.Add(-1)
		return false
	}
	if current > p.peak.Load() {
		p.peak.Store(current)
	}
	return true
}

func (p *Proxy) releaseSlot() { p.active.Add(-1) }

func (p *Proxy) trackConn(conn net.Conn, add bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if add {
		if p.conns == nil {
			p.conns = make(map[net.Conn]struct{}, 4)
		}
		p.conns[conn] = struct{}{}
		return
	}
	delete(p.conns, conn)
}

func (p *Proxy) handleConn(conn net.Conn) {
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(readHeadTimeout)); err != nil {
		return
	}
	reader := bufio.NewReaderSize(conn, 32<<10)
	raw, err := readHead(reader, maxHeaderBytes)
	if err != nil {
		writeSimpleResponse(conn, 400, "text/plain; charset=utf-8", "代理请求头无法解析")
		return
	}
	head, err := parseRequestHead(raw)
	if err != nil {
		writeSimpleResponse(conn, 400, "text/plain; charset=utf-8", "代理请求行无法解析")
		return
	}
	p.handled.Add(1)
	if head.Method == "CONNECT" {
		p.handleConnect(conn, reader, head)
		return
	}
	p.handlePlainRequest(conn, reader, head)
}

func (p *Proxy) handleConnect(client net.Conn, buffered *bufio.Reader, head requestHead) {
	host, port, err := splitAuthority(head.Target)
	if err != nil {
		writeSimpleResponse(client, 400, "text/plain; charset=utf-8", "CONNECT 目标无效")
		return
	}
	switch {
	case p.matchTLSHost(host):
		p.interceptTLS(client, buffered, host, port)
	case p.matchBypassHost(host):
		// B-704 / B-706：媒体 CDN 既不终止 TLS，也不经过上游代理——原样隧道直连。
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		p.tunnel(client, buffered, host, port, true)
	default:
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		p.tunnel(client, buffered, host, port, false)
	}
}

// interceptTLS 终止 TLS 并处理该连接上的请求（[06 §2.1]）。
func (p *Proxy) interceptTLS(client net.Conn, buffered *bufio.Reader, host string, port int) {
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
		return
	}
	if err := client.SetReadDeadline(time.Time{}); err != nil {
		return
	}
	_ = buffered
	tlsConn := tls.Server(client, p.tlsConfig)
	ctx, cancel := context.WithTimeout(p.ctx, handshakeTimeout)
	defer cancel()
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		// 终止 TLS 失败只计数（[04 §3.3.6.1]）：不上报秘密，也不改状态机。
		p.tlsFailed.Add(1)
		p.logf("终止 TLS 失败 host=%s", host)
		return
	}
	reader := bufio.NewReaderSize(tlsConn, 32<<10)
	_ = tlsConn.SetReadDeadline(time.Now().Add(readHeadTimeout))
	raw, err := readHead(reader, maxHeaderBytes)
	if err != nil {
		return
	}
	request, err := parseRequestHead(raw)
	if err != nil {
		writeSimpleResponse(tlsConn, 400, "text/plain; charset=utf-8", "请求行无法解析")
		return
	}
	// 成功终止 TLS **并解析出请求**才计一次（[04 §3.3.6.1] 的 tlsIntercepted 语义）。
	p.tlsIntercepted.Add(1)
	// 每个拦截请求一条应答（应答一律 Connection: close），与参考实现一致。
	switch path := originForm(request.Target); {
	case strings.HasPrefix(path, BridgePath):
		p.serveBridge(tlsConn, request)
	case strings.HasPrefix(path, CandidatePath):
		p.handleCandidateReport(tlsConn, reader, request)
	default:
		p.forwardIntercepted(tlsConn, reader, request, host, port)
	}
}

// serveBridge 本地投递 bridge 资产（[06 §4.1] 的第一行）。
func (p *Proxy) serveBridge(conn net.Conn, head requestHead) {
	if head.Method != "GET" && head.Method != "HEAD" {
		writeSimpleResponse(conn, 405, "text/plain; charset=utf-8", "只支持 GET")
		return
	}
	if !sessionMatches(p.session, queryValue(head.Target, SessionQuery)) {
		// 403 是**未投递**：不计 bridgeServed（[04 §3.3.6.1] 只数成功投递）。
		writeSimpleResponse(conn, 403, "text/plain; charset=utf-8", "捕获会话已失效")
		return
	}
	p.bridgeServed.Add(1)
	writeResponse(conn, 200, "application/javascript; charset=utf-8", BridgeScript(p.session))
}

// handleCandidateReport 拦截上报并按应答契约回复（[06 §4.1] 的表）。
func (p *Proxy) handleCandidateReport(conn net.Conn, reader *bufio.Reader, head requestHead) {
	if head.Method != "POST" {
		writeSimpleResponse(conn, 405, "text/plain; charset=utf-8", "只支持 POST")
		return
	}
	body, tooLarge, err := readBoundedBody(reader, head.Headers, MaxBridgeBodyBytes)
	if err != nil {
		writeBridgeError(conn, "", &ReportError{Code: CodeBadRequest, Message: "上报内容无法读取"})
		return
	}
	action := PeekAction(body)
	if tooLarge {
		// 超限拒绝，不截断、不拼接（[06 §4.1] 的「长度上限」行）。
		writeBridgeError(conn, action, &ReportError{Code: CodePayloadTooLarge, Message: "上报内容超过 256 KB 上限"})
		return
	}
	if !sessionMatches(p.session, queryValue(head.Target, SessionQuery)) {
		// 会话不匹配一律 403（[06 §4.1] 的「会话绑定」行）；旧 token 在会话变更后立即失效。
		writeBridgeError(conn, action, &ReportError{Code: CodeSessionMismatch, Message: "捕获会话已失效，请重新进入视频号页面"})
		return
	}
	report, reportErr := ParseReport(body)
	if reportErr != nil {
		writeBridgeError(conn, action, reportErr)
		return
	}
	switch report.Action {
	case ActionCandidate:
		p.acceptCandidate(conn, report, requestHeaders(head))
	case ActionActive:
		p.acceptActive(conn, report)
	case ActionDiagnostic:
		p.acceptDiagnostic(conn, report)
	case ActionDownload:
		p.acceptDownload(conn, report)
	default:
		writeBridgeError(conn, action, &ReportError{Code: CodeBadRequest, Message: "页面上报类型无效"})
	}
}

// acceptCandidate 登记候选并**立即**应答（不等主进程，[06 §4.1] 的 candidate 行）。
func (p *Proxy) acceptCandidate(conn net.Conn, report *Report, headers map[string]string) {
	feed, err := BuildCandidate(report, headers)
	if err != nil {
		writeBridgeError(conn, ActionCandidate, &ReportError{Code: CodeBadRequest, Message: "视频号候选没有可用的媒体地址"})
		return
	}
	stored := p.registry.Upsert(feed)
	if p.emitter != nil {
		p.emitter.CandidateEvent(stored)
	}
	writeJSONResponse(conn, 200, bridgeCandidateResponse{
		Action:    ActionCandidate,
		Candidate: BridgeView(stored.Variants),
	})
}

// acceptActive 处理当前绑定上报；accepted 只表示"候选已知且 version 未过期"
// （[06 §4.1] 的 active 行——不等于主进程已确认绑定）。
func (p *Proxy) acceptActive(conn net.Conn, report *Report) {
	candidate, accepted, known := p.registry.Activate(report.ObjectID, report.Version)
	if !known {
		if p.emitter != nil {
			p.emitter.FeedEvent(FeedEvent{
				ObjectID: report.ObjectID,
				Version:  report.Version,
				Bound:    false,
				Reason:   FeedReasonUnknownCandidate,
			})
		}
		writeBridgeError(conn, ActionActive, &ReportError{Code: CodeCandidateUnavailable, Message: "当前视频媒体信息尚未就绪"})
		return
	}
	reason := FeedReasonActiveConfirmed
	if !accepted {
		reason = FeedReasonStaleVersion
	}
	if p.emitter != nil {
		p.emitter.FeedEvent(FeedEvent{
			ObjectID: report.ObjectID,
			Version:  report.Version,
			Bound:    accepted,
			Reason:   reason,
		})
	}
	writeJSONResponse(conn, 200, bridgeActiveResponse{
		Action:    ActionActive,
		Accepted:  accepted,
		Candidate: BridgeView(candidate.Variants),
	})
}

// acceptDiagnostic 只计观察数并上报计数（[04 §5.3]：diagnostic 无秘密）。
func (p *Proxy) acceptDiagnostic(conn net.Conn, report *Report) {
	p.registry.Observe(report.Count)
	if p.emitter != nil {
		p.emitter.DiagnosticEvent(DiagnosticEvent{Reason: report.Reason, Count: report.Count})
	}
	writeJSONResponse(conn, 200, bridgeDiagnosticResponse{Action: ActionDiagnostic})
}

// acceptDownload 是唯一的往返：发 downloadRequest 并**等着**父进程回执
// （[04 §5.7]：等待期间持有 bridge 的 HTTP 请求，不得提前应答）。
func (p *Proxy) acceptDownload(conn net.Conn, report *Report) {
	if _, known := p.registry.Get(report.ObjectID); !known {
		writeBridgeError(conn, ActionDownload, &ReportError{Code: CodeCandidateUnavailable, Message: "该视频的候选已失效，请重新进入页面"})
		return
	}
	if p.broker == nil {
		writeBridgeError(conn, ActionDownload, &ReportError{Code: CodeInternalError, Message: "捕获会话尚未就绪"})
		return
	}
	receipt, protoError := p.broker.Request(p.ctx, report.ObjectID, report.VariantID)
	if protoError != nil {
		writeBridgeError(conn, ActionDownload, &ReportError{Code: protoError.Code, Message: protoError.Message})
		return
	}
	writeJSONResponse(conn, 200, bridgeDownloadResponse{
		Action: ActionDownload,
		Plan: bridgePlan{
			ID:       receipt.PlanID,
			Status:   receipt.Status,
			Title:    receipt.Title,
			Delivery: receipt.Delivery,
		},
	})
}

// forwardIntercepted 把一条已终止 TLS 的请求转发到源站，并按需注入/插桩。
func (p *Proxy) forwardIntercepted(client net.Conn, reader *bufio.Reader, head requestHead, host string, port int) {
	body, err := readBody(reader, head.Headers, maxBufferedRequestBody)
	if err != nil {
		writeSimpleResponse(client, 400, "text/plain; charset=utf-8", "请求体无法读取")
		return
	}
	if err := client.SetReadDeadline(time.Time{}); err != nil {
		return
	}
	remote, err := p.dialOrigin(host, port)
	if err != nil {
		p.logf("上游不可达 host=%s", host)
		writeSimpleResponse(client, 502, "text/plain; charset=utf-8", "上游不可达")
		return
	}
	defer remote.Close()

	request := buildOriginRequest(head, body)
	if _, err := remote.Write(request); err != nil {
		writeSimpleResponse(client, 502, "text/plain; charset=utf-8", "上游写入失败")
		return
	}
	responseReader := bufio.NewReaderSize(remote, 64<<10)
	raw, err := readHead(responseReader, maxHeaderBytes)
	if err != nil {
		writeSimpleResponse(client, 502, "text/plain; charset=utf-8", "上游响应无法解析")
		return
	}
	response, err := parseResponseHead(raw)
	if err != nil {
		writeSimpleResponse(client, 502, "text/plain; charset=utf-8", "上游响应无法解析")
		return
	}

	if p.shouldTransform(response, head) {
		payload, bodyErr := readBody(responseReader, response.Headers, maxBufferedResponse)
		if bodyErr == nil {
			payload = decodeBody(payload, headerValue(response.Headers, "Content-Encoding"))
			if isHTMLResponse(response) {
				payload = InjectHTML(payload, p.session)
				p.htmlInjected.Add(1)
			} else {
				payload = InstrumentJS(payload, p.session)
				p.scriptsInstrumented.Add(1)
			}
			writeCleanedResponse(client, response, payload)
			return
		}
		if errors.Is(bodyErr, errBodyTooLarge) {
			p.logf("响应超出可注入上限，已放弃注入")
			writeSimpleResponse(client, 502, "text/plain; charset=utf-8", "上游响应过大")
			return
		}
		writeSimpleResponse(client, 502, "text/plain; charset=utf-8", "上游响应无法读取")
		return
	}

	writeStreamingHead(client, response)
	_, _ = io.Copy(client, responseReader)
}

// shouldTransform 判断是否需要缓冲并改写响应：只有 HTML 与脚本才值得付出内存代价。
func (p *Proxy) shouldTransform(response responseHead, head requestHead) bool {
	if response.Status != 200 || head.Method == "HEAD" {
		return false
	}
	if isHTMLResponse(response) {
		return true
	}
	return isScriptResponse(response, head)
}

func isHTMLResponse(response responseHead) bool {
	return strings.Contains(strings.ToLower(headerValue(response.Headers, "Content-Type")), "text/html")
}

// isScriptResponse 覆盖 [06 §4.4] 的插桩对象：被终止 TLS 的主机上的 JavaScript。
//
// **为什么不写死 res.wx.qq.com**：A-102 禁止在捕获代码里硬编码域名，而 start.params
// 只给主机清单、不带"这是脚本主机"的角色标记。终止 TLS 的主机清单本身来自适配器，
// 因此"清单内主机上的 JS 响应"就是可插桩集合——与文档的插桩范围等价，且不引入
// 第二个域名来源。
func isScriptResponse(response responseHead, head requestHead) bool {
	contentType := strings.ToLower(headerValue(response.Headers, "Content-Type"))
	if strings.Contains(contentType, "javascript") || strings.Contains(contentType, "ecmascript") {
		return true
	}
	path := strings.ToLower(originForm(head.Target))
	if index := strings.IndexByte(path, '?'); index >= 0 {
		path = path[:index]
	}
	return strings.HasSuffix(path, ".js")
}

// buildOriginRequest 把代理请求整理成发往源站的字节。
//
// 去掉 hop-by-hop 头与 Accept-Encoding：要求明文响应才能注入（[06 §4.4]），
// 而 identity 是 HTTP 允许的必然可服务形式。
func buildOriginRequest(head requestHead, body []byte) []byte {
	var buffer bytes.Buffer
	buffer.WriteString(head.Method)
	buffer.WriteString(" ")
	buffer.WriteString(originForm(head.Target))
	buffer.WriteString(" HTTP/1.1\r\n")
	for _, item := range head.Headers {
		switch strings.ToLower(item.Name) {
		case "connection", "proxy-connection", "accept-encoding", "content-length":
			continue
		}
		buffer.WriteString(item.Name)
		buffer.WriteString(": ")
		buffer.WriteString(item.Value)
		buffer.WriteString("\r\n")
	}
	if len(body) > 0 {
		buffer.WriteString("Content-Length: ")
		buffer.WriteString(strconv.Itoa(len(body)))
		buffer.WriteString("\r\n")
	}
	buffer.WriteString("Connection: close\r\n\r\n")
	buffer.Write(body)
	return buffer.Bytes()
}

// writeCleanedResponse 写一条改写后的响应（长度与编码头按实际内容重算）。
func writeCleanedResponse(writer io.Writer, response responseHead, body []byte) {
	var buffer bytes.Buffer
	buffer.WriteString("HTTP/1.1 ")
	buffer.WriteString(strconv.Itoa(response.Status))
	buffer.WriteString(" ")
	buffer.WriteString(response.Reason)
	buffer.WriteString("\r\n")
	for _, item := range response.Headers {
		switch strings.ToLower(item.Name) {
		case "connection", "proxy-connection", "content-length", "transfer-encoding", "content-encoding":
			continue
		}
		buffer.WriteString(item.Name)
		buffer.WriteString(": ")
		buffer.WriteString(item.Value)
		buffer.WriteString("\r\n")
	}
	buffer.WriteString("Content-Length: ")
	buffer.WriteString(strconv.Itoa(len(body)))
	buffer.WriteString("\r\nConnection: close\r\n\r\n")
	buffer.Write(body)
	_, _ = writer.Write(buffer.Bytes())
}

// writeStreamingHead 原样转发响应头（不缓冲），只补 Connection: close。
func writeStreamingHead(writer io.Writer, response responseHead) {
	var buffer bytes.Buffer
	buffer.WriteString("HTTP/1.1 ")
	buffer.WriteString(strconv.Itoa(response.Status))
	buffer.WriteString(" ")
	buffer.WriteString(response.Reason)
	buffer.WriteString("\r\n")
	for _, item := range response.Headers {
		switch strings.ToLower(item.Name) {
		case "connection", "proxy-connection":
			continue
		}
		buffer.WriteString(item.Name)
		buffer.WriteString(": ")
		buffer.WriteString(item.Value)
		buffer.WriteString("\r\n")
	}
	buffer.WriteString("Connection: close\r\n\r\n")
	_, _ = writer.Write(buffer.Bytes())
}

// decodeBody 解码 gzip / deflate 响应体（已经要求 identity，这只是兜底）。
func decodeBody(body []byte, encoding string) []byte {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "gzip":
		reader, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return body
		}
		defer reader.Close()
		decoded, err := io.ReadAll(io.LimitReader(reader, maxBufferedResponse))
		if err != nil {
			return body
		}
		return decoded
	case "deflate":
		reader := flate.NewReader(bytes.NewReader(body))
		defer reader.Close()
		decoded, err := io.ReadAll(io.LimitReader(reader, maxBufferedResponse))
		if err != nil {
			return body
		}
		return decoded
	default:
		return body
	}
}

// handlePlainRequest 透明转发非 CONNECT 的 HTTP 请求（页面是 https，这条只是兜底）。
func (p *Proxy) handlePlainRequest(client net.Conn, buffered *bufio.Reader, head requestHead) {
	parsed, err := url.Parse(head.Target)
	if err != nil || !strings.EqualFold(parsed.Scheme, "http") || parsed.Host == "" {
		writeSimpleResponse(client, 400, "text/plain; charset=utf-8", "仅支持 HTTP 代理请求")
		return
	}
	host := strings.ToLower(parsed.Hostname())
	port := 80
	if text := parsed.Port(); text != "" {
		parsedPort, err := strconv.Atoi(text)
		if err != nil || parsedPort <= 0 || parsedPort > 65535 {
			writeSimpleResponse(client, 400, "text/plain; charset=utf-8", "目标端口无效")
			return
		}
		port = parsedPort
	}
	if err := client.SetReadDeadline(time.Time{}); err != nil {
		return
	}
	remote, err := p.dialPlain(host, port)
	if err != nil {
		writeSimpleResponse(client, 502, "text/plain; charset=utf-8", "上游不可达")
		return
	}
	defer remote.Close()
	var buffer bytes.Buffer
	buffer.WriteString(head.Method)
	buffer.WriteString(" ")
	buffer.WriteString(parsed.RequestURI())
	buffer.WriteString(" ")
	buffer.WriteString(head.Proto)
	buffer.WriteString("\r\n")
	for _, item := range head.Headers {
		switch strings.ToLower(item.Name) {
		case "connection", "proxy-connection":
			continue
		}
		buffer.WriteString(item.Name)
		buffer.WriteString(": ")
		buffer.WriteString(item.Value)
		buffer.WriteString("\r\n")
	}
	buffer.WriteString("Connection: close\r\n\r\n")
	if _, err := remote.Write(buffer.Bytes()); err != nil {
		return
	}
	copyStream(client, remote)
}

// tunnel 建立原始隧道（不解析内容）。
func (p *Proxy) tunnel(client net.Conn, buffered *bufio.Reader, host string, port int, direct bool) {
	if err := client.SetReadDeadline(time.Time{}); err != nil {
		return
	}
	var remote net.Conn
	var err error
	if upstream := p.currentUpstream(); direct || upstream == nil {
		remote, err = net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), dialTimeout)
	} else {
		remote, err = p.dialThroughUpstream(upstream, host, port)
	}
	if err != nil {
		p.upstreamFailures.Add(1)
		p.logf("隧道建立失败 host=%s", host)
		return
	}
	defer remote.Close()
	if buffered.Buffered() > 0 {
		pending, err := buffered.Peek(buffered.Buffered())
		if err != nil {
			return
		}
		if _, err := remote.Write(pending); err != nil {
			return
		}
		_, _ = buffered.Discard(len(pending))
	}
	copyStream(client, remote)
}

// dialOrigin 建立到源站的连接：上游可用则经上游 CONNECT，否则直连；443 套 TLS。
func (p *Proxy) dialOrigin(host string, port int) (net.Conn, error) {
	var conn net.Conn
	var err error
	if upstream := p.currentUpstream(); p.dialOverride != nil {
		conn, err = p.dialOverride(host, port)
	} else if upstream != nil && !p.matchBypassHost(host) {
		conn, err = p.dialThroughUpstream(upstream, host, port)
	} else {
		conn, err = net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), dialTimeout)
	}
	if err != nil {
		p.upstreamFailures.Add(1)
		return nil, err
	}
	if port != 443 {
		return conn, nil
	}
	config := &tls.Config{
		ServerName: host,
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"http/1.1"},
	}
	if p.originTLS != nil {
		config = p.originTLS.Clone()
		config.ServerName = host
	}
	tlsConn := tls.Client(conn, config)
	ctx, cancel := context.WithTimeout(p.ctx, handshakeTimeout)
	defer cancel()
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		p.upstreamFailures.Add(1)
		_ = conn.Close()
		return nil, err
	}
	return tlsConn, nil
}

// dialPlain 建立到源站的明文连接（非 CONNECT 的透明转发）。
func (p *Proxy) dialPlain(host string, port int) (net.Conn, error) {
	var conn net.Conn
	var err error
	if upstream := p.currentUpstream(); upstream != nil && !p.matchBypassHost(host) {
		conn, err = p.dialThroughUpstream(upstream, host, port)
	} else {
		conn, err = net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), dialTimeout)
	}
	if err != nil {
		p.upstreamFailures.Add(1)
		return nil, err
	}
	return conn, nil
}

// dialThroughUpstream 经上游 HTTP 代理建立 CONNECT 隧道。
//
// endpoint 由调用方传入（它已经读过一次当前上游）：同一条连接里不允许因为
// `set_upstream` 而在半路换成另一个上游。
func (p *Proxy) dialThroughUpstream(endpoint *upstreamEndpoint, host string, port int) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", net.JoinHostPort(endpoint.host, strconv.Itoa(endpoint.port)), dialTimeout)
	if err != nil {
		return nil, err
	}
	authority := net.JoinHostPort(host, strconv.Itoa(port))
	request := "CONNECT " + authority + " HTTP/1.1\r\nHost: " + authority + "\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		_ = conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	raw, err := readHead(reader, maxHeaderBytes)
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	response, err := parseResponseHead(raw)
	if err != nil || response.Status != 200 {
		_ = conn.Close()
		return nil, fmt.Errorf("上游代理拒绝连接")
	}
	if reader.Buffered() > 0 {
		_ = conn.Close()
		return nil, fmt.Errorf("上游代理返回意外数据")
	}
	return conn, nil
}

// matchTLSHost / matchBypassHost 用统一的主机匹配规则（含 *. 通配）。
func (p *Proxy) matchTLSHost(host string) bool { return matchHost(p.tlsHosts, host) }

func (p *Proxy) matchBypassHost(host string) bool { return matchHost(p.bypassHosts, host) }

// normalizeHostPatterns 规范化主机清单：去空格、小写、去尾点，丢弃空项与重复项。
//
// 通配形式（*.example.com）原样保留——它由 [matchHost] 解释，不在这里展开。
func normalizeHostPatterns(patterns []string) []string {
	seen := make(map[string]struct{}, len(patterns))
	normalized := make([]string, 0, len(patterns))
	for _, pattern := range patterns {
		value := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(pattern)), ".")
		if value == "" {
			continue
		}
		if _, exists := seen[value]; exists {
			continue
		}
		seen[value] = struct{}{}
		normalized = append(normalized, value)
	}
	return normalized
}

// matchHost 匹配规范化后的主机清单：*.example.com 只覆盖子域，不含裸域
// （[14 §5] 的 *. 语义，适配器 README 里逐条写明）。
func matchHost(patterns []string, host string) bool {
	normalized := strings.ToLower(strings.TrimSuffix(host, "."))
	for _, pattern := range patterns {
		if pattern == "" {
			continue
		}
		if strings.HasPrefix(pattern, "*.") {
			bare := strings.TrimPrefix(pattern, "*.")
			if normalized != bare && strings.HasSuffix(normalized, pattern[1:]) {
				return true
			}
			continue
		}
		if normalized == pattern {
			return true
		}
	}
	return false
}

// splitAuthority 解析 CONNECT 的 host:port（支持 IPv6 字面量）。
func splitAuthority(authority string) (string, int, error) {
	host, portText, err := net.SplitHostPort(authority)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return "", 0, fmt.Errorf("端口无效")
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "" {
		return "", 0, fmt.Errorf("主机无效")
	}
	return host, port, nil
}

// parseUpstream 解析 start.params.upstream（形如 http://host:port；空串表示直连）。
func parseUpstream(raw string) (*upstreamEndpoint, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" {
		return nil, errUpstreamInvalid
	}
	if !strings.EqualFold(parsed.Scheme, "http") {
		return nil, errUpstreamInvalid
	}
	port := 80
	if text := parsed.Port(); text != "" {
		value, err := strconv.Atoi(text)
		if err != nil || value <= 0 || value > 65535 {
			return nil, errUpstreamInvalid
		}
		port = value
	}
	if parsed.Hostname() == "" {
		return nil, errUpstreamInvalid
	}
	return &upstreamEndpoint{host: parsed.Hostname(), port: port}, nil
}

// queryValue 取查询参数（大小写敏感，token 是我们自己写进去的）。
func queryValue(target, name string) string {
	parsed, err := url.Parse(target)
	if err != nil {
		return ""
	}
	return parsed.Query().Get(name)
}

func temporary(err error) bool {
	var netErr net.Error
	if errors.As(err, &netErr) {
		return netErr.Timeout()
	}
	return false
}
