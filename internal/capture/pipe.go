package capture

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"sync"

	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 子进程与管道（[04 §5.1]、[04 §5.6]、[01 §2.2] 的 C3）。
//
// 这一层只懂"行分隔 JSON"与"两个 id 空间"，**不懂**捕获语义：它把事件转给协调者、
// 把 `downloadRequest` 转给协调者，自己不做任何业务判断。这样"谁在什么时候改代理"
// 只需要在一个地方读（[06 §7.5]）。

var (
	// errProcessGone 表示子进程已经退出（管道关闭）。协调者据此恢复代理（[04 §5.4]）。
	errProcessGone = errors.New("捕获进程已退出")
	// errProtocol 表示子进程写出的不是协议允许的形状（不是 JSON）。
	errProtocol = errors.New("捕获进程写出了非法消息")
	// errPayloadTooLarge 表示单行超过 1 MiB（[04 §5.6]：不截断、不拼接）。
	errPayloadTooLarge = errors.New("捕获进程的消息超过单行上限")
)

// childProcess 是协调者对子进程的**全部**依赖（[04 §5]）。
//
// 抽成接口只为一件事：启动时序（先快照、ready 之后才写代理）、崩溃恢复与
// `downloadRequest` 回执必须能在测试里被驱动，而不是靠真的起一个 liudi-capture.exe
// 或真的改写本机代理（[12 §5.2] 的 T2）。生产实现只有 [process] 一个。
type childProcess interface {
	// call 发一条父→子请求并等应答（[04 §5.6]）。
	call(ctx context.Context, method string, params any) (json.RawMessage, error)
	// waitReady 等 `ready` 事件（[04 §5.1]）。
	waitReady(ctx context.Context) (wechat.StartResult, error)
	// ListenAddr 返回子进程报告的监听地址。
	ListenAddr() string
	// respond / respondError 是 `downloadRequest` 的回执（[04 §5.7]）。
	respond(id int, result any) error
	respondError(id int, code, message string) error
	// setHandlers 装配回调：spawn 之后由协调者一次性挂上。
	setHandlers(onEvent func(wechat.Event), onDownload func(childProcess, int, wechat.DownloadRequestParams), onExit func(childProcess, error))
	// kill 关闭 stdin 并强杀（挂死分支，[04 §5.4]）。
	kill()
}

// process 是一次子进程运行。
//
// 两个 id 空间是**真的两个**：父→子用 [process.nextID]，子→父的 id 只出现在
// `downloadRequest` 上、原样回填（[04 §5.6] 的「关联」行）。混用同一个计数器会让
// 应答与请求互相覆盖——那类 bug 在联调时表现为"回执给错了请求"。
type process struct {
	cmd   *exec.Cmd
	stdin io.WriteCloser

	// mu 保护写侧：id 分配、待应答表与 stdin 写入必须是同一把锁，
	// 否则"先写后登记"会漏掉极快到达的应答。
	mu      sync.Mutex
	nextID  int
	pending map[int]chan wechat.Response
	closed  bool

	readyOnce sync.Once
	ready     chan struct{}
	readyData wechat.StartResult

	done       chan struct{}
	finishOnce sync.Once
	waitOnce   sync.Once

	// 回调由协调者装配。onDownload 在**独立 goroutine** 里跑：建计划最长 10 s，
	// 在读取循环里同步执行会阻塞后续事件（包括 ready/state）。
	onEvent    func(wechat.Event)
	onDownload func(proc childProcess, id int, params wechat.DownloadRequestParams)
	onExit     func(proc childProcess, err error)
}

// setHandlers 装配回调（[childProcess]）。
func (p *process) setHandlers(
	onEvent func(wechat.Event),
	onDownload func(childProcess, int, wechat.DownloadRequestParams),
	onExit func(childProcess, error),
) {
	p.onEvent = onEvent
	p.onDownload = onDownload
	p.onExit = onExit
}

// spawnProcess 启动 `liudi-capture.exe` 并接上两条管道（[04 §5.1]）。
//
// 启动参数只有三个（§5.1 的「参数」行）：端口、证书目录、父 PID。主机清单与上游
// **不进参数**——它们经 `start` 的 params 传入，因为主机清单来自适配器声明，
// 属于运行期配置而不是进程身份（A-102）。
//
// 返回错误即 [wechat.CodeSpawnFailed] 的判据：缺失、不可执行、启动即失败。
// 此时**系统代理未被改动**（spawn 发生在写代理之前，[06 §7.5]）。
func spawnProcess(binaryPath string, port int, certDir string, parentPID int) (*process, error) {
	cmd := exec.Command(binaryPath,
		"--capture-port", strconv.Itoa(port),
		"--cert-dir", certDir,
		"--parent-pid", strconv.Itoa(parentPID),
	)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, err
	}

	proc := &process{
		cmd:     cmd,
		stdin:   stdin,
		pending: make(map[int]chan wechat.Response),
		ready:   make(chan struct{}),
		done:    make(chan struct{}),
	}
	go proc.drainStderr(stderr)
	go proc.readLoop(stdout)
	return proc, nil
}

// drainStderr 把子进程的 stderr 丢掉。
//
// stderr 只写日志、不参与协议（[04 §5.6]），而日志里不该出现的东西（路径、地址）
// 一旦被转进本进程的日志就是 E3/B-722 的违规。排查子进程要开它的单独日志，
// 不是在这里透传。
func (p *process) drainStderr(stderr io.Reader) {
	_, _ = io.Copy(io.Discard, stderr)
}

// readLoop 逐行读子进程的 stdout，直到管道关闭或说出界。
func (p *process) readLoop(stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	// 上限 = 1 MiB（[04 §5.6]）。Scanner 的缓冲给 64 KB 起步，够正常消息用。
	scanner.Buffer(make([]byte, 64<<10), wechat.MaxLineBytes)

	var readErr error
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		if err := p.dispatch(line); err != nil {
			readErr = err
			break
		}
	}
	if readErr == nil {
		if err := scanner.Err(); err != nil {
			if errors.Is(err, bufio.ErrTooLong) {
				readErr = errPayloadTooLarge
			} else {
				readErr = err
			}
		} else {
			readErr = errProcessGone
		}
	}
	p.finish(readErr)
}

// envelope 覆盖三种消息形状（应答 / 子→父请求 / 事件）。
//
// 一份结构体认三种形状是刻意的：协议里三者靠字段区分（有 `ok` 是应答、有 `method`
// 是请求、有 `event` 是事件），分三次解析只会让"这条消息到底算什么"出现三处判断。
type envelope struct {
	ID     *int               `json:"id"`
	Method string             `json:"method"`
	Event  string             `json:"event"`
	OK     *bool              `json:"ok"`
	Result json.RawMessage    `json:"result"`
	Error  *wechat.ProtoError `json:"error"`
	Params json.RawMessage    `json:"params"`
	Data   json.RawMessage    `json:"data"`
}

func (p *process) dispatch(line []byte) error {
	var message envelope
	if err := json.Unmarshal(line, &message); err != nil {
		return errProtocol
	}
	switch {
	case message.Event != "":
		p.handleEvent(message.Event, message.Data)
	case message.Method != "" && message.ID != nil:
		p.handleChildRequest(*message.ID, message.Method, message.Params)
	case message.ID != nil:
		p.handleResponse(*message.ID, message.OK, message.Result, message.Error)
	}
	// 认不出的消息忽略：协议要求"新增事件先改文档"，父进程对未知事件应当沉默，
	// 而不是把一次版本错配升级成致命错误。
	return nil
}

func (p *process) handleEvent(name string, data json.RawMessage) {
	if name == wechat.EventReady {
		var payload wechat.StartResult
		_ = json.Unmarshal(data, &payload)
		p.readyOnce.Do(func() {
			p.readyData = payload
			close(p.ready)
		})
		return
	}
	if p.onEvent != nil {
		p.onEvent(wechat.Event{Event: name, Data: data})
	}
}

func (p *process) handleChildRequest(id int, method string, params json.RawMessage) {
	if method != wechat.MethodDownloadRequest {
		// 子→父只有这一个请求方法（[04 §5.2]）。
		_ = p.respondError(id, wechat.CodeBadRequest, "不支持的方法")
		return
	}
	var payload wechat.DownloadRequestParams
	if len(params) > 0 {
		if err := json.Unmarshal(params, &payload); err != nil {
			_ = p.respondError(id, wechat.CodeBadRequest, "下载请求的参数不是合法对象")
			return
		}
	}
	if p.onDownload == nil {
		_ = p.respondError(id, wechat.CodeInternalError, "建计划入口未装配")
		return
	}
	go p.onDownload(p, id, payload)
}

func (p *process) handleResponse(id int, ok *bool, result json.RawMessage, protoErr *wechat.ProtoError) {
	p.mu.Lock()
	waiter, found := p.pending[id]
	if found {
		delete(p.pending, id)
	}
	p.mu.Unlock()
	if !found {
		return
	}
	response := wechat.Response{ID: id, Result: result, Error: protoErr}
	response.OK = ok == nil || *ok
	select {
	case waiter <- response:
	default:
		// 缓冲是 1，重复应答不该阻塞读取循环。
	}
}

// call 发一条父→子请求并等应答（[04 §5.6]）。
func (p *process) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	var raw json.RawMessage
	if params != nil {
		encoded, err := json.Marshal(params)
		if err != nil {
			return nil, err
		}
		raw = encoded
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errProcessGone
	}
	p.nextID++
	id := p.nextID
	waiter := make(chan wechat.Response, 1)
	p.pending[id] = waiter
	line, err := json.Marshal(wechat.Request{ID: id, Method: method, Params: raw})
	if err == nil {
		_, err = p.stdin.Write(append(line, '\n'))
	}
	if err != nil {
		delete(p.pending, id)
		p.mu.Unlock()
		return nil, err
	}
	p.mu.Unlock()

	select {
	case response := <-waiter:
		if !response.OK {
			if response.Error != nil {
				return nil, &Error{Code: response.Error.Code, Message: response.Error.Message}
			}
			return nil, &Error{Code: wechat.CodeInternalError, Message: "捕获进程返回了没有原因的失败"}
		}
		return response.Result, nil
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.pending, id)
		p.mu.Unlock()
		return nil, ctx.Err()
	case <-p.done:
		return nil, errProcessGone
	}
}

func (p *process) write(value any) error {
	line, err := json.Marshal(value)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return errProcessGone
	}
	_, err = p.stdin.Write(append(line, '\n'))
	return err
}

// respond 回执成功（[04 §5.7] 的 result）。
func (p *process) respond(id int, result any) error {
	encoded, err := json.Marshal(result)
	if err != nil {
		return err
	}
	return p.write(wechat.Response{ID: id, OK: true, Result: encoded})
}

// respondError 回执失败（[04 §5.7] 的 error）。
func (p *process) respondError(id int, code, message string) error {
	return p.write(wechat.Response{ID: id, OK: false, Error: &wechat.ProtoError{Code: code, Message: message}})
}

// waitReady 等 `ready` 事件（[04 §5.1] 的「就绪」行）。
func (p *process) waitReady(ctx context.Context) (wechat.StartResult, error) {
	select {
	case <-p.ready:
		return p.readyData, nil
	case <-ctx.Done():
		return wechat.StartResult{}, ctx.Err()
	case <-p.done:
		return wechat.StartResult{}, errProcessGone
	}
}

// ListenAddr 返回子进程报告的监听地址（只在 ready 之后有意义）。
func (p *process) ListenAddr() string { return p.readyData.ListenAddr }

// kill 关闭 stdin 并强杀进程（挂死分支，[04 §5.4]）。
func (p *process) kill() {
	p.mu.Lock()
	p.closed = true
	p.mu.Unlock()
	_ = p.stdin.Close()
	if p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

// finish 收尾：关闭 done、把在途请求全部按失败应答（**不悬挂**，[04 §5.7] 的
// 「停止与崩溃」行），并把退出原因交给协调者。
func (p *process) finish(err error) {
	p.finishOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		pending := p.pending
		p.pending = make(map[int]chan wechat.Response)
		p.mu.Unlock()

		close(p.done)

		for id, waiter := range pending {
			select {
			case waiter <- wechat.Response{ID: id, OK: false, Error: &wechat.ProtoError{
				Code:    wechat.CodeInternalError,
				Message: "捕获进程已退出",
			}}:
			default:
			}
		}

		// 回收进程句柄：GUI 程序里泄漏的进程句柄会累积到下次升级失败。
		p.waitOnce.Do(func() { _ = p.cmd.Wait() })

		if p.onExit != nil {
			p.onExit(p, err)
		}
	})
}

// String 遮蔽管道细节：process 持有 stdin/stdout，任何字符串化都不该有机会泄露路径。
func (p *process) String() string {
	if p == nil {
		return "capture.process{nil}"
	}
	return fmt.Sprintf("capture.process{pid:%d}", p.pid())
}

func (p *process) pid() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}
