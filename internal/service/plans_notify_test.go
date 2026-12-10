package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// 计划终态的系统通知（[02 B-810]、[02 B-811]、[02 B-812]、[09 §3.6]）。
//
// 这些是**契约级**行为：
//   - 每个计划只通知一次（写库成功 = 刚刚第一次进入终态）；
//   - 多条终态合并成一条，不刷屏；
//   - 重试与用户停止不通知；
//   - 通知失败不影响计划状态，也不外泄错误。

// ---------------------------------------------------------------------------
// 测试替身
// ---------------------------------------------------------------------------

// notifyCall 是一次系统通知的调用记录。
type notifyCall struct {
	title   string
	message string
	folder  string
}

// recordingNotifier 记录系统通知的调用（并可故意返回错误）。
type recordingNotifier struct {
	mu    sync.Mutex
	calls []notifyCall
	err   error
}

func (r *recordingNotifier) notify(title, message, folder string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, notifyCall{title: title, message: message, folder: folder})
	return r.err
}

func (r *recordingNotifier) snapshot() []notifyCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]notifyCall(nil), r.calls...)
}

// shortNotifyWindow 把合并窗口临时改小，并在用例结束时还原。
//
// 本包没有并行测试（没有 t.Parallel），所以改写包级变量是安全的。
func shortNotifyWindow(t *testing.T, d time.Duration) {
	t.Helper()
	previous := notifyMergeWindow
	notifyMergeWindow = d
	t.Cleanup(func() { notifyMergeWindow = previous })
}

// expectNotifyCalls 等待通知出现，并断言**恰好** want 条（不多不少）。
//
// 多等一段窗口是为了确认没有多余的通知：合并窗口内的多条终态只应出一条。
func expectNotifyCalls(t *testing.T, rec *recordingNotifier, want int) []notifyCall {
	t.Helper()
	if !waitForCondition(t, 5*time.Second, func() bool { return len(rec.snapshot()) >= want }) {
		t.Fatalf("等待 %d 条通知超时，实际 %d 条", want, len(rec.snapshot()))
	}
	if waitForCondition(t, 300*time.Millisecond, func() bool { return len(rec.snapshot()) > want }) {
		t.Fatalf("通知条数超过 %d 条：%+v", want, rec.snapshot())
	}
	return rec.snapshot()
}

// ---------------------------------------------------------------------------
// 终态通知
// ---------------------------------------------------------------------------

func TestNotify_CompletedPlanSendsOneNotification(t *testing.T) {
	shortNotifyWindow(t, 50*time.Millisecond)
	rec := &recordingNotifier{}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Notifier = rec.notify })
	ctx := context.Background()

	env.runner.handler = func(ctx context.Context, req DownloadRequest, onProgress func(DownloadProgress)) (DownloadResult, error) {
		return DownloadResult{FinalPath: `C:\已完成\video.mp4`, DownloadedBytes: 10}, nil
	}

	created, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	runOnce(t, env, created.ID)

	calls := expectNotifyCalls(t, rec, 1)
	if calls[0].title != "下载完成" {
		t.Errorf("标题 = %q，期望 %q", calls[0].title, "下载完成")
	}
	if calls[0].message != "video.mp4" {
		t.Errorf("正文 = %q，期望 %q", calls[0].message, "video.mp4")
	}
	if calls[0].folder != `C:\已完成` {
		t.Errorf("文件夹 = %q，期望 %q", calls[0].folder, `C:\已完成`)
	}
}

func TestNotify_FailedPlanSendsOneNotification(t *testing.T) {
	shortNotifyWindow(t, 50*time.Millisecond)
	rec := &recordingNotifier{}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Notifier = rec.notify })
	ctx := context.Background()

	// 不可重试的错误码：直接落到 failed 终态（参考 TestRunPlan_FailsImmediatelyOnNonRetryableCode）。
	env.runner.handler = func(ctx context.Context, req DownloadRequest, onProgress func(DownloadProgress)) (DownloadResult, error) {
		return DownloadResult{}, &DownloadError{Code: CodeOutputNoVideo}
	}

	created, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	runOnce(t, env, created.ID)

	if status := env.planRow(t, created.ID).Status; status != store.PlanStatusFailed {
		t.Fatalf("状态 = %s，期望 failed", status)
	}
	calls := expectNotifyCalls(t, rec, 1)
	if calls[0].title != "下载失败" {
		t.Errorf("标题 = %q，期望 %q", calls[0].title, "下载失败")
	}
	if calls[0].folder != "" {
		t.Errorf("文件夹 = %q，期望空（失败没有可打开的产物）", calls[0].folder)
	}
}

// 可重试的错误先重试后成功：**全程只通知一次**（重试不得刷屏）。
func TestNotify_RetryThenSuccessNotifiesOnce(t *testing.T) {
	shortNotifyWindow(t, 50*time.Millisecond)
	rec := &recordingNotifier{}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Notifier = rec.notify })
	ctx := context.Background()

	var mu sync.Mutex
	attempts := 0
	env.runner.handler = func(ctx context.Context, req DownloadRequest, onProgress func(DownloadProgress)) (DownloadResult, error) {
		mu.Lock()
		attempts++
		current := attempts
		mu.Unlock()
		if current == 1 {
			return DownloadResult{}, &DownloadError{Code: CodeDownloadFailed}
		}
		return DownloadResult{FinalPath: `C:\已完成\video.mp4`, DownloadedBytes: 10}, nil
	}

	created, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	runOnce(t, env, created.ID)

	if status := env.planRow(t, created.ID).Status; status != store.PlanStatusQueued {
		t.Fatalf("第 1 次失败后状态 = %s，期望 queued（应当重试）", status)
	}
	// 把下次尝试时间提前到"已到期"，再跑一次。
	if err := env.db.MarkPlanQueuedForRetry(ctx, created.ID, 1, env.svc.plan.nowSeconds()-1); err != nil {
		t.Fatalf("提前到期失败: %v", err)
	}
	runOnce(t, env, created.ID)

	if status := env.planRow(t, created.ID).Status; status != store.PlanStatusCompleted {
		t.Fatalf("第 2 次执行后状态 = %s，期望 completed", status)
	}
	expectNotifyCalls(t, rec, 1)
}

// B-308：用户已经停止的计划**不得**弹通知（终态写库被守卫拒绝）。
func TestNotify_UserStopSendsNoNotification(t *testing.T) {
	shortNotifyWindow(t, 50*time.Millisecond)
	rec := &recordingNotifier{}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Notifier = rec.notify })
	ctx := context.Background()

	release := make(chan struct{})
	env.runner.handler = func(ctx context.Context, req DownloadRequest, onProgress func(DownloadProgress)) (DownloadResult, error) {
		// **刻意无视 ctx 取消**：模拟"字节已经下完、完成回调正在路上"的那一刻。
		<-release
		return DownloadResult{FinalPath: `C:\已完成\late.mp4`, DownloadedBytes: 100}, nil
	}

	created, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	env.svc.dispatchDue(ctx)
	if !waitForCondition(t, 3*time.Second, func() bool {
		plan, err := env.db.GetPlan(ctx, created.ID)
		return err == nil && plan.Status == store.PlanStatusRunning
	}) {
		t.Fatal("计划没有进入 running")
	}

	stopped, err := env.svc.PlanStop(ctx, created.ID)
	if err != nil {
		t.Fatalf("停止失败: %v", err)
	}
	if stopped.Status != store.PlanStatusCanceled {
		t.Fatalf("停止后状态 = %s，期望 canceled", stopped.Status)
	}

	close(release)
	if !waitForCondition(t, 3*time.Second, func() bool { return env.svc.plan.activeCount() == 0 }) {
		t.Fatal("执行体没有退出")
	}

	// 等待"本该出现通知"的窗口过去，确认一条也没有。
	if waitForCondition(t, 500*time.Millisecond, func() bool { return len(rec.snapshot()) > 0 }) {
		t.Fatalf("用户停止不该弹通知，实际 %+v", rec.snapshot())
	}
}

// 合并语义在**聚合器层**验证，而不是驱动三条真实计划。
//
// 原因（复核发现）：三条计划的终态写库时刻由 goroutine 调度与数据库锁决定
// （busy_timeout 5 s），把窗口压小（测试要快）就会在 CPU 争用下偶尔散开超过窗口、
// 拆成两条通知——那会让 `go test ./...` 间歇性变红。事件在同一个 goroutine 里
// 同步入队，不存在这种散布。
//
// "每个计划恰好入队一次"由上面的单计划用例证明（写库成功才入队），
// "窗口内多条合并成一条"由这里证明，两者合起来就是 B-811 的全部语义。

// 三条成功事件落在同一个窗口 → 合并成**一条**通知。
func TestPlanNotifier_MergesThreeCompletedEvents(t *testing.T) {
	shortNotifyWindow(t, 500*time.Millisecond)
	rec := &recordingNotifier{}
	n := newPlanNotifier(rec.notify)

	n.add(planNotifyEvent{success: true, finalPath: `C:\已完成\a.mp4`, folder: `C:\已完成`})
	n.add(planNotifyEvent{success: true, finalPath: `C:\已完成\b.mp4`, folder: `C:\已完成`})
	n.add(planNotifyEvent{success: true, finalPath: `C:\已完成\c.mp4`, folder: `C:\已完成`})

	calls := expectNotifyCalls(t, rec, 1)
	if calls[0].title != "3 个任务已完成" {
		t.Errorf("标题 = %q，期望 %q", calls[0].title, "3 个任务已完成")
	}
	if calls[0].message != "" {
		t.Errorf("正文 = %q，期望空（合并后的通知只报数量）", calls[0].message)
	}
	if calls[0].folder != `C:\已完成` {
		t.Errorf("文件夹 = %q，期望 %q", calls[0].folder, `C:\已完成`)
	}
}

// 2 条成功 + 1 条失败 → 标题报成功数，正文补一句失败数。
func TestPlanNotifier_MergesMixedEvents(t *testing.T) {
	shortNotifyWindow(t, 500*time.Millisecond)
	rec := &recordingNotifier{}
	n := newPlanNotifier(rec.notify)

	n.add(planNotifyEvent{success: true, finalPath: `C:\已完成\a.mp4`, folder: `C:\已完成`})
	n.add(planNotifyEvent{success: true, finalPath: `C:\已完成\b.mp4`, folder: `C:\已完成`})
	n.add(planNotifyEvent{success: false, outputName: "c.mp4"})

	calls := expectNotifyCalls(t, rec, 1)
	if calls[0].title != "2 个任务已完成" {
		t.Errorf("标题 = %q，期望 %q", calls[0].title, "2 个任务已完成")
	}
	if calls[0].message != "另有 1 个失败" {
		t.Errorf("正文 = %q，期望 %q", calls[0].message, "另有 1 个失败")
	}
}

// Deps.Notifier 为 nil：通知整套关闭，计划照常完成，且不得 panic。
func TestNotify_NilNotifierCompletesPlanQuietly(t *testing.T) {
	shortNotifyWindow(t, 50*time.Millisecond)
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()

	if env.svc.notifier != nil {
		t.Fatal("Notifier 为 nil 时不该构造出聚合器")
	}
	env.runner.handler = func(ctx context.Context, req DownloadRequest, onProgress func(DownloadProgress)) (DownloadResult, error) {
		return DownloadResult{FinalPath: `C:\已完成\video.mp4`, DownloadedBytes: 10}, nil
	}

	created, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	runOnce(t, env, created.ID)

	if status := env.planRow(t, created.ID).Status; status != store.PlanStatusCompleted {
		t.Fatalf("状态 = %s，期望 completed（通知关闭不影响计划）", status)
	}
}

// B-812：通知失败**不影响计划状态**，错误也不外泄给调用方。
func TestNotify_FailingNotifierDoesNotAffectPlan(t *testing.T) {
	shortNotifyWindow(t, 50*time.Millisecond)
	rec := &recordingNotifier{err: errors.New("系统通知服务不可用")}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Notifier = rec.notify })
	ctx := context.Background()

	env.runner.handler = func(ctx context.Context, req DownloadRequest, onProgress func(DownloadProgress)) (DownloadResult, error) {
		return DownloadResult{FinalPath: `C:\已完成\video.mp4`, DownloadedBytes: 10}, nil
	}

	created, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	runOnce(t, env, created.ID)

	if status := env.planRow(t, created.ID).Status; status != store.PlanStatusCompleted {
		t.Fatalf("状态 = %s，期望 completed（通知失败不得影响计划）", status)
	}
	// 通知确实被尝试过一次（错误只记日志）。
	expectNotifyCalls(t, rec, 1)
}

// 退出保护：聚合器关闭后不得再发出通知（[02 B-810]）。
//
// 这是"程序退出时在飞的计划以失败收尾"那条要求的兜底闸门：
// 关闭之后 add() 一律丢弃。
func TestNotify_ClosedNotifierDropsEvents(t *testing.T) {
	shortNotifyWindow(t, 50*time.Millisecond)
	rec := &recordingNotifier{}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Notifier = rec.notify })
	ctx := context.Background()

	env.runner.handler = func(ctx context.Context, req DownloadRequest, onProgress func(DownloadProgress)) (DownloadResult, error) {
		return DownloadResult{FinalPath: `C:\已完成\video.mp4`, DownloadedBytes: 10}, nil
	}

	created, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	// 模拟"程序退出"：聚合器关闭（close 必须幂等）。
	env.svc.notifier.close()
	env.svc.notifier.close()

	runOnce(t, env, created.ID)
	if status := env.planRow(t, created.ID).Status; status != store.PlanStatusCompleted {
		t.Fatalf("状态 = %s，期望 completed（关闭通知不影响计划）", status)
	}
	if waitForCondition(t, 500*time.Millisecond, func() bool { return len(rec.snapshot()) > 0 }) {
		t.Fatalf("关闭后不得再弹通知，实际 %+v", rec.snapshot())
	}
}

// 退出保护（接线）：调度循环停止后聚合器随之关闭。
func TestNotify_StopPlansClosesNotifier(t *testing.T) {
	shortNotifyWindow(t, 50*time.Millisecond)
	rec := &recordingNotifier{}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Notifier = rec.notify })
	ctx := context.Background()

	if err := env.svc.StartPlans(ctx); err != nil {
		t.Fatalf("StartPlans 失败: %v", err)
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	env.svc.StopPlans(stopCtx)

	// 停止之后产生的事件必须被丢弃。
	env.svc.notifyPlanCompleted(store.Plan{OutputName: "示例视频"}, `C:\已完成\video.mp4`)
	if waitForCondition(t, 500*time.Millisecond, func() bool { return len(rec.snapshot()) > 0 }) {
		t.Fatalf("调度循环停止后不得再弹通知，实际 %+v", rec.snapshot())
	}
}

// ---------------------------------------------------------------------------
// 文案（纯函数表驱动）
// ---------------------------------------------------------------------------

func TestMergeNotifyText_Cases(t *testing.T) {
	cases := []struct {
		name        string
		events      []planNotifyEvent
		wantTitle   string
		wantMessage string
		wantFolder  string
	}{
		{
			name:      "单条成功取文件名与所在目录",
			events:    []planNotifyEvent{{success: true, finalPath: `C:\已完成\video.mp4`, folder: `C:\已完成`}},
			wantTitle: "下载完成", wantMessage: "video.mp4", wantFolder: `C:\已完成`,
		},
		{
			name:      "单条成功但没有路径",
			events:    []planNotifyEvent{{success: true}},
			wantTitle: "下载完成", wantMessage: "已完成",
		},
		{
			name:      "单条失败用输出名",
			events:    []planNotifyEvent{{outputName: "示例视频"}},
			wantTitle: "下载失败", wantMessage: "示例视频",
		},
		{
			name:      "单条失败且没有输出名",
			events:    []planNotifyEvent{{}},
			wantTitle: "下载失败", wantMessage: "下载失败",
		},
		{
			name: "三条全成功",
			events: []planNotifyEvent{
				{success: true, finalPath: `C:\已完成\a.mp4`, folder: `C:\已完成`},
				{success: true, finalPath: `C:\已完成\b.mp4`, folder: `C:\已完成`},
				{success: true, finalPath: `C:\已完成\c.mp4`, folder: `C:\已完成`},
			},
			wantTitle: "3 个任务已完成", wantFolder: `C:\已完成`,
		},
		{
			name: "两条全失败",
			events: []planNotifyEvent{
				{outputName: "a"},
				{outputName: "b"},
			},
			wantTitle: "2 个任务失败",
		},
		{
			name: "两成功一失败",
			events: []planNotifyEvent{
				{success: true, finalPath: `C:\已完成\a.mp4`, folder: `C:\已完成`},
				{success: true, finalPath: `C:\已完成\b.mp4`, folder: `C:\已完成`},
				{outputName: "c"},
			},
			wantTitle: "2 个任务已完成", wantMessage: "另有 1 个失败", wantFolder: `C:\已完成`,
		},
		{
			name: "一成功两失败",
			events: []planNotifyEvent{
				{success: true, finalPath: `C:\已完成\a.mp4`, folder: `C:\已完成`},
				{outputName: "b"},
				{outputName: "c"},
			},
			wantTitle: "1 个任务已完成", wantMessage: "另有 2 个失败", wantFolder: `C:\已完成`,
		},
		{
			name: "文件夹取第一个非空",
			events: []planNotifyEvent{
				{success: true, finalPath: `C:\已完成\a.mp4`},
				{success: true, finalPath: `D:\其它\b.mp4`, folder: `D:\其它`},
			},
			wantTitle: "2 个任务已完成", wantFolder: `D:\其它`,
		},
		{
			name:      "没有事件",
			events:    nil,
			wantTitle: "", wantMessage: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			title, message, folder := mergeNotifyText(tc.events)
			if title != tc.wantTitle {
				t.Errorf("标题 = %q，期望 %q", title, tc.wantTitle)
			}
			if message != tc.wantMessage {
				t.Errorf("正文 = %q，期望 %q", message, tc.wantMessage)
			}
			if folder != tc.wantFolder {
				t.Errorf("文件夹 = %q，期望 %q", folder, tc.wantFolder)
			}
		})
	}
}
