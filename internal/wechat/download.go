package wechat

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"
)

// planRejectedMessage 是回执不可用时的兜底文案（不含路径/URL/秘密）。
const planRejectedMessage = "主进程未能创建下载任务，请稍后重试"

// urlLikePattern / pathLikePattern 用于给父进程回执里的 message 兜底脱敏：
// 协议要求 message 不含路径与 URL（G2、G3），父进程若违反，这里也不能把它原样
// 送到页面上。
var (
	urlLikePattern  = regexp.MustCompile("(?i)[a-z][a-z0-9+.-]*://\\S+")
	pathLikePattern = regexp.MustCompile("[A-Za-z]:\\\\\\S*|/\\S*/")
)

// DownloadBroker 是 download 往返的唯一通道（[04 §5.7]）。
//
// bridge 的下载按钮要求**同步**拿到计划，而建计划只能由主进程做，因此这是协议里
// 唯一的往返：子进程发 downloadRequest（只带两个 ID），等回执。
//
// 三条硬约束：
//   - 等待上限 10 s（[DownloadAckTimeout]），超时按 capture_download_timeout；
//   - 同一 objectId 同时只允许一个在途请求（不得并发建两个计划）；
//   - 停止 / 退出 / 管道断开时在途请求一律按失败应答，不得悬挂。
type DownloadBroker struct {
	mu      sync.Mutex
	pending map[string]*pendingDownload
	byID    map[int]*pendingDownload
	nextID  int
	timeout time.Duration
	send    func(Request) error
	closed  bool
}

// pendingDownload 是一条在途请求。
type pendingDownload struct {
	id        int
	objectID  string
	variantID string
	result    chan Response
}

// NewDownloadBroker 构造往返通道。send 负责把请求写进父进程管道（写串行化由调用方做）。
func NewDownloadBroker(timeout time.Duration, send func(Request) error) *DownloadBroker {
	if timeout <= 0 {
		timeout = DownloadAckTimeout
	}
	return &DownloadBroker{
		pending: make(map[string]*pendingDownload, 4),
		byID:    make(map[int]*pendingDownload, 4),
		timeout: timeout,
		send:    send,
	}
}

// Request 发起一次建计划往返并等待回执（[04 §5.7]）。
//
// 返回的错误一定是协议错误码形状：调用方直接把它写进 bridge 的失败应答体。
func (b *DownloadBroker) Request(ctx context.Context, objectID, variantID string) (PlanReceipt, *ProtoError) {
	if ctx == nil {
		ctx = context.Background()
	}
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return PlanReceipt{}, closedError()
	}
	if _, busy := b.pending[objectID]; busy {
		b.mu.Unlock()
		return PlanReceipt{}, &ProtoError{Code: CodeBadRequest, Message: "该视频已有一次下载正在处理，请稍后再试"}
	}
	b.nextID++
	request := &pendingDownload{
		id:        b.nextID,
		objectID:  objectID,
		variantID: variantID,
		result:    make(chan Response, 1),
	}
	b.pending[objectID] = request
	b.byID[request.id] = request
	b.mu.Unlock()

	defer b.release(request)

	if err := b.send(Request{
		ID:     request.id,
		Method: MethodDownloadRequest,
		Params: mustMarshal(DownloadRequestParams{ObjectID: objectID, VariantID: variantID}),
	}); err != nil {
		return PlanReceipt{}, &ProtoError{Code: CodeInternalError, Message: "无法向主进程发起下载请求"}
	}

	timer := time.NewTimer(b.timeout)
	defer timer.Stop()

	select {
	case response := <-request.result:
		return receiptFromResponse(response)
	case <-timer.C:
		return PlanReceipt{}, &ProtoError{Code: CodeDownloadTimeout, Message: "等待主进程创建任务的回执超时，请重试"}
	case <-ctx.Done():
		return PlanReceipt{}, closedError()
	}
}

// Complete 把父进程的回执交给等待方（由管道读循环调用）。
//
// 未知 id 直接丢弃：那可能是超时后迟到的回执，不得再影响任何页面请求。
func (b *DownloadBroker) Complete(id int, response Response) {
	b.mu.Lock()
	request, exists := b.byID[id]
	b.mu.Unlock()
	if !exists {
		return
	}
	select {
	case request.result <- response:
	default:
	}
}

// FailAll 让全部在途请求立即失败（停止 / 退出 / 管道断开时调用）。
//
// 这是"不得悬挂"的落点：bridge 的 HTTP 请求还握着，必须拿到非 2xx 才不会一直等。
func (b *DownloadBroker) FailAll(message string) {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return
	}
	b.closed = true
	requests := make([]*pendingDownload, 0, len(b.pending))
	for _, request := range b.pending {
		requests = append(requests, request)
	}
	b.pending = make(map[string]*pendingDownload, 4)
	b.byID = make(map[int]*pendingDownload, 4)
	b.mu.Unlock()

	protoError := &ProtoError{Code: CodeInternalError, Message: message}
	for _, request := range requests {
		select {
		case request.result <- Response{ID: request.id, OK: false, Error: protoError}:
		default:
		}
	}
}

// release 清掉单条在途记录（成功、失败、超时都走这里，避免泄漏）。
func (b *DownloadBroker) release(request *pendingDownload) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if current, exists := b.pending[request.objectID]; exists && current == request {
		delete(b.pending, request.objectID)
	}
	delete(b.byID, request.id)
}

// InFlight 返回在途请求数（测试与诊断用）。
func (b *DownloadBroker) InFlight() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.pending)
}

// receiptFromResponse 把回执整理成 [PlanReceipt]（[04 §5.7]）。
//
// delivery 只认 local / eagle：未知值按 local 处理——宁可如实说"下载到电脑"，
// 也不能先承诺 Eagle（B-720）。
func receiptFromResponse(response Response) (PlanReceipt, *ProtoError) {
	if !response.OK {
		if response.Error == nil {
			return PlanReceipt{}, &ProtoError{Code: CodePlanRejected, Message: planRejectedMessage}
		}
		code := strings.TrimSpace(response.Error.Code)
		if code == "" {
			code = CodePlanRejected
		}
		return PlanReceipt{}, &ProtoError{Code: code, Message: sanitizeMessage(response.Error.Message)}
	}
	var receipt PlanReceipt
	if len(response.Result) > 0 {
		if err := unmarshal(response.Result, &receipt); err != nil {
			return PlanReceipt{}, &ProtoError{Code: CodePlanRejected, Message: planRejectedMessage}
		}
	}
	if strings.TrimSpace(receipt.PlanID) == "" {
		return PlanReceipt{}, &ProtoError{Code: CodePlanRejected, Message: planRejectedMessage}
	}
	if receipt.Delivery != DeliveryEagle {
		receipt.Delivery = DeliveryLocal
	}
	return receipt, nil
}

// sanitizeMessage 兜底剥离 URL 与绝对路径（G2、G3）。父进程本来就该给干净文案，
// 这里是第二道闸：一次疏忽就会把签名地址显示在微信页面里。
func sanitizeMessage(message string) string {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return planRejectedMessage
	}
	cleaned := urlLikePattern.ReplaceAllString(trimmed, "（已隐藏地址）")
	cleaned = pathLikePattern.ReplaceAllString(cleaned, "（已隐藏路径）")
	cleaned = clipRunes(cleaned, 200)
	if cleaned == "" {
		return planRejectedMessage
	}
	return cleaned
}

func closedError() *ProtoError {
	return &ProtoError{Code: CodeInternalError, Message: "捕获已停止，请重新开始捕获后再试"}
}
