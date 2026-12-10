package service

import (
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// 计划终态的系统通知（[02 B-810]、[02 B-811]、[09 §3.6]）。
//
// 三条硬约束：
//
//   - **每个计划只通知一次**：机械保证在 store 的状态守卫上——写库返回 nil 就意味着
//     这条计划**刚刚第一次**进入终态（已是终态的计划写库会拿到 ErrPlanStateChanged，
//     B-308）。所以接线点只放在写库成功之后，且只放两处。
//   - **不阻塞调度**：平台层的通知实现可能阻塞十几秒（系统通知框要等用户），
//     因此通知由定时器自己的 goroutine 发出，调度 goroutine 只负责入队。
//   - **退出不弹通知**：程序退出时调度循环的 ctx 结束，聚合器随即关闭，
//     未发送的事件直接丢弃——退出过程不该再弹窗。

// notifyMergeWindow 是多条终态事件合并成一条通知的窗口。
//
// 取 2 秒：足够把"用户一口气建了三条计划、几乎同时完成"合成一条，
// 又不至于让"下载完了但两秒后才看到提示"发生得太多。
//
// 它是**包级变量**而不是常量：测试要把它改小，否则每个通知用例都得等两秒。
// 本包没有并行测试（没有 t.Parallel），所以改写它是安全的。
var notifyMergeWindow = 2 * time.Second

// planNotifyEvent 是一条终态事件。
type planNotifyEvent struct {
	// outputName 是计划的用户可见输出名（失败时用作通知正文）。
	outputName string
	// success 表示这条终态是成功完成。
	success bool
	// finalPath 是交付路径（成功时用它取文件名与所在文件夹）。
	finalPath string
	// folder 是点击通知后要打开的文件夹。
	folder string
}

// planNotifier 把若干条终态事件合并成一条系统通知。
//
// 合并的意义是**不刷屏**：用户建了十条计划全下完时，十个通知框会盖住整个屏幕，
// 而一条「10 个任务已完成」就够了（[09 §3.6]）。
type planNotifier struct {
	mu      sync.Mutex
	notify  func(title, message, folder string) error
	pending []planNotifyEvent
	// timer 是当前窗口的定时器；队列从空变非空时创建。
	timer *time.Timer
	// closed 表示聚合器已关闭（程序退出）：关闭后新事件一律丢弃。
	closed bool
}

// newPlanNotifier 构造聚合器。notify 为 nil 时返回 nil 聚合器——
// 整套通知关闭，但计划照常完成（[12 §3.3] 的"不静默降级"：这里降级的是**可选能力**，
// 不是业务规则）。
func newPlanNotifier(notify func(title, message, folder string) error) *planNotifier {
	if notify == nil {
		return nil
	}
	return &planNotifier{notify: notify}
}

// add 把一条终态事件放进待发队列。
//
// 窗口**只从第一条事件开始计时**：窗口内的后续事件只入队，不重置定时器。
// 否则连续不断的事件会把通知无限推迟，用户永远看不到提示。
//
// 聚合器为 nil（通知整套关闭）或已关闭时直接丢弃。
func (n *planNotifier) add(ev planNotifyEvent) {
	if n == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	n.pending = append(n.pending, ev)
	if n.timer == nil {
		n.timer = time.AfterFunc(notifyMergeWindow, n.flush)
	}
}

// flush 是定时器到期后的回调：取走全部待发事件，合并成一条通知发出。
//
// 它跑在 time.AfterFunc 自己的 goroutine 里——通知实现可能阻塞十几秒，
// 不能占着调度 goroutine（[12 §9] 的 C1：不得有拖住业务链路的 goroutine）。
func (n *planNotifier) flush() {
	if n == nil {
		return
	}
	n.mu.Lock()
	n.timer = nil
	if n.closed || len(n.pending) == 0 {
		n.mu.Unlock()
		return
	}
	events := n.pending
	n.pending = nil
	n.mu.Unlock()

	title, message, folder := mergeNotifyText(events)

	// 发送前再确认一次聚合器没有关闭：退出保护的最后一道闸。
	// 通知调用本身可能阻塞十几秒，"检查"与"调用"之间的那点窗口无法完全消除，
	// 但把它压到最小已经足够——关闭之后**新事件**一律丢弃。
	n.mu.Lock()
	closed := n.closed
	n.mu.Unlock()
	if closed {
		slog.Info("通知已关闭，放弃发送", "component", "service", "event", "notify_skipped")
		return
	}

	if err := n.notify(title, message, folder); err != nil {
		// 通知失败**不影响计划状态**，也不把错误返回给任何调用方（B-812）：
		// 通知只是提示，权威状态在库里。
		slog.Warn("系统通知未送达", "component", "service", "event", "notify_failed", "err", err)
	}
}

// close 关闭聚合器：停掉定时器并丢弃未发送的事件。幂等。
func (n *planNotifier) close() {
	if n == nil {
		return
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.closed {
		return
	}
	n.closed = true
	if n.timer != nil {
		n.timer.Stop()
		n.timer = nil
	}
	if len(n.pending) > 0 {
		slog.Info("关闭通知聚合器：未发送的通知已丢弃", "component", "service",
			"event", "notify_dropped", "count", len(n.pending))
	}
	n.pending = nil
}

// mergeNotifyText 把一批终态事件合并成一条通知的标题、正文与文件夹。
//
// 文案规则（[09 §3.6]）：
//   - 单条成功：标题「下载完成」，正文是交付文件名，文件夹是它所在的目录；
//   - 单条失败：标题「下载失败」，正文是输出名（失败没有可打开的产物，故文件夹为空）；
//   - 多条：只报数量——「N 个任务已完成」/「N 个任务失败」，
//     成功与失败混合时正文补一句「另有 M 个失败」。
//
// 标题与正文里**不得出现 URL、Cookie 或签名参数**（B-722）：
// 这里只可能写入文件名与计数，没有任何来自请求的原文。
func mergeNotifyText(events []planNotifyEvent) (title, message, folder string) {
	switch len(events) {
	case 0:
		return "", "", ""
	case 1:
		ev := events[0]
		if ev.success {
			name := notifyFileName(ev.finalPath)
			if name == "" {
				name = "已完成"
			}
			return "下载完成", name, ev.folder
		}
		name := strings.TrimSpace(ev.outputName)
		if name == "" {
			name = "下载失败"
		}
		return "下载失败", name, ""
	}

	succeeded, failed := 0, 0
	for _, ev := range events {
		if ev.success {
			succeeded++
		} else {
			failed++
		}
		if folder == "" && ev.folder != "" {
			folder = ev.folder
		}
	}
	switch {
	case failed == 0:
		return strconv.Itoa(succeeded) + " 个任务已完成", "", folder
	case succeeded == 0:
		return strconv.Itoa(failed) + " 个任务失败", "", folder
	default:
		return strconv.Itoa(succeeded) + " 个任务已完成",
			"另有 " + strconv.Itoa(failed) + " 个失败", folder
	}
}

// notifyFileName 取路径的末段（文件名）。
//
// **不用 filepath.Base**：它只认当前平台的分隔符，而交付路径由 Windows 生成、
// 测试却可能在 Linux 上跑——按两种分隔符切分才能在两边得到同一个名字。
func notifyFileName(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	if i := strings.LastIndexAny(path, `\/`); i >= 0 {
		return path[i+1:]
	}
	return path
}

// notifyFolder 取路径所在的目录。
//
// 同 notifyFileName：不依赖运行平台的分隔符规则。
func notifyFolder(path string) string {
	path = strings.TrimSpace(path)
	if path == "" {
		return ""
	}
	i := strings.LastIndexAny(path, `\/`)
	if i <= 0 {
		return ""
	}
	return path[:i]
}

// notifyPlanCompleted 记录一条成功终态。
//
// 只在写库成功之后调用：写库成功 = 这条计划**刚刚第一次**进入终态，
// 因此这里是"每个计划只通知一次"的唯一入口（[02 B-810]）。
func (s *Service) notifyPlanCompleted(plan store.Plan, finalPath string) {
	s.notifier.add(planNotifyEvent{
		outputName: plan.OutputName,
		success:    true,
		finalPath:  finalPath,
		folder:     notifyFolder(finalPath),
	})
}

// notifyPlanFailed 记录一条失败终态。
//
// 同样只在写库成功之后调用：重试（转回 queued）与用户停止都不经过这里。
func (s *Service) notifyPlanFailed(plan store.Plan) {
	s.notifier.add(planNotifyEvent{
		outputName: plan.OutputName,
		success:    false,
	})
}
