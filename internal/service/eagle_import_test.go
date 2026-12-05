package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// Eagle 自动导入（A2/A4）的单元测试。
//
// 全部走 `t.TempDir()` + 伪造客户端：不碰真实 Eagle、不弹窗口、不写用户目录
// （[12 §5.2] 的 T2）。

// fakeEagleClient 是可编排的导入客户端替身。
type fakeEagleClient struct {
	available bool
	addErr    error
	itemID    string
	addCalls  []string
	websites  []string
}

func (f *fakeEagleClient) Available(ctx context.Context) bool { return f.available }

func (f *fakeEagleClient) AddFromPath(ctx context.Context, filePath, website string) (string, error) {
	f.addCalls = append(f.addCalls, filePath)
	f.websites = append(f.websites, website)
	if f.addErr != nil {
		return "", f.addErr
	}
	return f.itemID, nil
}

// retryableTestError 模拟"Eagle 没启动"——客户端把它标成可重试。
type retryableTestError struct{}

func (retryableTestError) Error() string   { return "eagle unavailable" }
func (retryableTestError) Retryable() bool { return true }

func newEagleEnv(t *testing.T, client EagleClient) *planTestEnv {
	t.Helper()
	return newPlanTestEnv(t, func(deps *Deps) { deps.EagleImport = client })
}

// seedCompletedPlan 造一条已完成计划，并返回它的产物路径（真实存在的临时文件）。
func seedCompletedPlan(t *testing.T, env *planTestEnv, importToEagle bool) (string, string) {
	t.Helper()
	ctx := context.Background()
	filePath := filepath.Join(t.TempDir(), "示例视频.mp4")
	if err := os.WriteFile(filePath, []byte("video"), 0o600); err != nil {
		t.Fatalf("写临时产物失败: %v", err)
	}

	plan := store.Plan{
		ID:              "p_eagle_" + t.Name(),
		SourceURL:       "https://example.com/watch?v=1",
		SourceTitle:     "示例视频",
		MediaKind:       store.PlanMediaDirect,
		OutputName:      "示例视频",
		OutputContainer: store.PlanContainerMP4,
		MergeMode:       store.PlanMergeSingle,
		StreamPlan:      "[]",
		Status:          store.PlanStatusQueued,
		ImportToEagle:   importToEagle,
	}
	if err := env.db.InsertPlan(ctx, plan); err != nil {
		t.Fatalf("InsertPlan 失败: %v", err)
	}
	if err := env.db.MarkPlanRunning(ctx, plan.ID, "downloading", store.PlanMediaDirect); err != nil {
		t.Fatalf("MarkPlanRunning 失败: %v", err)
	}
	if err := env.db.MarkPlanCompleted(ctx, plan.ID, filePath, 10, nil); err != nil {
		t.Fatalf("MarkPlanCompleted 失败: %v", err)
	}
	return plan.ID, filePath
}

func TestEnqueueEagleImport_SkipsWhenPlanDidNotAsk(t *testing.T) {
	client := &fakeEagleClient{}
	env := newEagleEnv(t, client)
	planID, finalPath := seedCompletedPlan(t, env, false)

	plan := env.planRow(t, planID)
	env.svc.enqueueEagleImport(context.Background(), plan, finalPath)

	if _, err := env.db.JobByPlan(context.Background(), planID); !errors.Is(err, store.ErrJobNotFound) {
		t.Fatalf("未要求导入的计划不应登记任务，实际 err=%v", err)
	}
}

func TestProcessEagleJobs_ImportsFile(t *testing.T) {
	client := &fakeEagleClient{available: true, itemID: "EG-1"}
	env := newEagleEnv(t, client)
	planID, finalPath := seedCompletedPlan(t, env, true)
	ctx := context.Background()

	plan := env.planRow(t, planID)
	env.svc.enqueueEagleImport(ctx, plan, finalPath)
	if processed := env.svc.processEagleJobs(ctx, 5); processed != 1 {
		t.Fatalf("期望处理 1 条，实际 %d", processed)
	}

	job, err := env.db.JobByPlan(ctx, planID)
	if err != nil {
		t.Fatalf("JobByPlan 失败: %v", err)
	}
	if job.Status != store.JobStatusImported || job.EagleItemID != "EG-1" {
		t.Fatalf("导入结果不符：%+v", job)
	}
	if len(client.addCalls) != 1 || client.addCalls[0] != finalPath {
		t.Fatalf("客户端收到的路径不符：%v", client.addCalls)
	}
	if len(client.websites) != 1 || client.websites[0] != "https://example.com/watch?v=1" {
		t.Fatalf("来源网址未透传：%v", client.websites)
	}
}

func TestProcessEagleJobs_RetriesWhenEagleUnavailable(t *testing.T) {
	client := &fakeEagleClient{addErr: retryableTestError{}}
	env := newEagleEnv(t, client)
	planID, finalPath := seedCompletedPlan(t, env, true)
	ctx := context.Background()

	plan := env.planRow(t, planID)
	env.svc.enqueueEagleImport(ctx, plan, finalPath)
	if processed := env.svc.processEagleJobs(ctx, 5); processed != 1 {
		t.Fatalf("期望处理 1 条，实际 %d", processed)
	}

	job, err := env.db.JobByPlan(ctx, planID)
	if err != nil {
		t.Fatalf("JobByPlan 失败: %v", err)
	}
	if job.Status != store.JobStatusQueued || job.AttemptCount != 1 {
		t.Fatalf("应回到队列并记 1 次尝试：%+v", job)
	}
	if job.NextAttemptAt == nil || *job.NextAttemptAt <= nowSeconds() {
		t.Fatalf("应写入未来重试时间：%+v", job.NextAttemptAt)
	}
	if job.ErrorCode != store.JobCodeEagleUnavailable {
		t.Fatalf("错误码不符：%q", job.ErrorCode)
	}
}

func TestProcessEagleJobs_FailsWhenFileGone(t *testing.T) {
	client := &fakeEagleClient{}
	env := newEagleEnv(t, client)
	planID, finalPath := seedCompletedPlan(t, env, true)
	ctx := context.Background()
	if err := os.Remove(finalPath); err != nil {
		t.Fatalf("删除产物失败: %v", err)
	}

	plan := env.planRow(t, planID)
	env.svc.enqueueEagleImport(ctx, plan, finalPath)
	env.svc.processEagleJobs(ctx, 5)

	job, err := env.db.JobByPlan(ctx, planID)
	if err != nil {
		t.Fatalf("JobByPlan 失败: %v", err)
	}
	if job.Status != store.JobStatusFailed || job.ErrorCode != store.JobCodeFileMissing {
		t.Fatalf("文件消失应按终态失败：%+v", job)
	}
	if len(client.addCalls) != 0 {
		t.Fatalf("文件不存在时不应调用 Eagle：%v", client.addCalls)
	}
}

func TestProcessEagleJobs_RejectionIsTerminal(t *testing.T) {
	client := &fakeEagleClient{addErr: errors.New("unsupported format")}
	env := newEagleEnv(t, client)
	planID, finalPath := seedCompletedPlan(t, env, true)
	ctx := context.Background()

	plan := env.planRow(t, planID)
	env.svc.enqueueEagleImport(ctx, plan, finalPath)
	env.svc.processEagleJobs(ctx, 5)

	job, err := env.db.JobByPlan(ctx, planID)
	if err != nil {
		t.Fatalf("JobByPlan 失败: %v", err)
	}
	if job.Status != store.JobStatusFailed || job.ErrorCode != store.JobCodeEagleRejected {
		t.Fatalf("明确拒绝应立即终态失败：%+v", job)
	}
}

func TestPlanView_ExposesEagleImportState(t *testing.T) {
	client := &fakeEagleClient{available: true, itemID: "EG-2"}
	env := newEagleEnv(t, client)
	planID, finalPath := seedCompletedPlan(t, env, true)
	ctx := context.Background()

	plan := env.planRow(t, planID)
	env.svc.enqueueEagleImport(ctx, plan, finalPath)
	env.svc.processEagleJobs(ctx, 5)

	view, err := env.svc.PlanGet(ctx, planID)
	if err != nil {
		t.Fatalf("PlanGet 失败: %v", err)
	}
	if view.EagleImport != store.JobStatusImported {
		t.Fatalf("计划视图应带导入状态，实际 %q", view.EagleImport)
	}
}

func TestRetryEagleImport_ResetsFailedJob(t *testing.T) {
	client := &fakeEagleClient{available: true, itemID: "EG-3"}
	env := newEagleEnv(t, client)
	planID, finalPath := seedCompletedPlan(t, env, true)
	ctx := context.Background()

	// 先制造一次失败：客户端不可用 → 到达重试上限外的终态。
	plan := env.planRow(t, planID)
	env.svc.enqueueEagleImport(ctx, plan, finalPath)
	job, err := env.db.JobByPlan(ctx, planID)
	if err != nil {
		t.Fatalf("JobByPlan 失败: %v", err)
	}
	if err := env.db.MarkJobFailed(ctx, job.ID, store.JobCodeEagleUnavailable, "Eagle 未启动", nowSeconds()); err != nil {
		t.Fatalf("MarkJobFailed 失败: %v", err)
	}

	if err := env.svc.RetryEagleImport(ctx, planID); err != nil {
		t.Fatalf("RetryEagleImport 失败: %v", err)
	}
	after, err := env.db.JobByPlan(ctx, planID)
	if err != nil {
		t.Fatalf("JobByPlan 失败: %v", err)
	}
	if after.Status != store.JobStatusImported || after.EagleItemID != "EG-3" {
		t.Fatalf("补导后应为已导入：%+v", after)
	}
}

func TestRetryEagleImport_RejectsAlreadyImported(t *testing.T) {
	client := &fakeEagleClient{available: true, itemID: "EG-4"}
	env := newEagleEnv(t, client)
	planID, finalPath := seedCompletedPlan(t, env, true)
	ctx := context.Background()

	plan := env.planRow(t, planID)
	env.svc.enqueueEagleImport(ctx, plan, finalPath)
	env.svc.processEagleJobs(ctx, 5)

	if err := env.svc.RetryEagleImport(ctx, planID); !errors.Is(err, ErrEagleAlreadyImported) {
		t.Fatalf("应返回 ErrEagleAlreadyImported，实际 %v", err)
	}
}

func TestRetryEagleImport_RequiresEagle(t *testing.T) {
	client := &fakeEagleClient{available: false}
	env := newEagleEnv(t, client)
	planID, _ := seedCompletedPlan(t, env, true)

	if err := env.svc.RetryEagleImport(context.Background(), planID); err == nil {
		t.Fatal("Eagle 未连接时应返回错误")
	}
}
