package store

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
)

// jobs（Eagle 导入任务）仓储测试。与计划共用 t.TempDir() 的独立库。

func openJobTestDB(t *testing.T) *DB {
	t.Helper()
	db, err := Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func sampleJob(id string) Job {
	return Job{
		ID:        id,
		FilePath:  `E:\下载\留底下载器\已完成\示例.mp4`,
		FileName:  "示例.mp4",
		Extension: "mp4",
		Status:    JobStatusQueued,
		CreatedAt: 100,
		UpdatedAt: 100,
	}
}

func TestInsertJob_RejectsUnknownStatus(t *testing.T) {
	db := openJobTestDB(t)
	job := sampleJob("j1")
	job.Status = "doing"
	if err := db.InsertJob(context.Background(), job); err == nil {
		t.Fatal("未知状态应被拒绝")
	}
}

func TestInsertJob_RequiresFilePath(t *testing.T) {
	db := openJobTestDB(t)
	job := sampleJob("j1")
	job.FilePath = ""
	if err := db.InsertJob(context.Background(), job); err == nil {
		t.Fatal("空 file_path 应被拒绝")
	}
}

func TestDueJobs_OnlyReturnsDueQueuedRows(t *testing.T) {
	db := openJobTestDB(t)
	ctx := context.Background()

	due := sampleJob("due")
	due.CreatedAt = 10
	notDue := sampleJob("not-due")
	notDue.NextAttemptAt = float64Ptr(500)
	notDue.CreatedAt = 20
	imported := sampleJob("imported")
	imported.Status = JobStatusImported
	imported.CreatedAt = 5
	for _, job := range []Job{due, notDue, imported} {
		if err := db.InsertJob(ctx, job); err != nil {
			t.Fatalf("InsertJob(%s) 失败: %v", job.ID, err)
		}
	}

	jobs, err := db.DueJobs(ctx, 100, 10)
	if err != nil {
		t.Fatalf("DueJobs 失败: %v", err)
	}
	if len(jobs) != 1 || jobs[0].ID != "due" {
		t.Fatalf("期望只返回 due，实际 %+v", jobs)
	}
}

func TestDueJobs_FIFOAndLimit(t *testing.T) {
	db := openJobTestDB(t)
	ctx := context.Background()
	for index, id := range []string{"c", "a", "b"} {
		job := sampleJob(id)
		job.CreatedAt = float64(index + 1)
		if err := db.InsertJob(ctx, job); err != nil {
			t.Fatalf("InsertJob 失败: %v", err)
		}
	}
	jobs, err := db.DueJobs(ctx, 100, 2)
	if err != nil {
		t.Fatalf("DueJobs 失败: %v", err)
	}
	if len(jobs) != 2 || jobs[0].ID != "c" || jobs[1].ID != "a" {
		t.Fatalf("期望按 created_at 升序取两条（c,a），实际 %+v", jobs)
	}
}

func TestJobByPlan_ReturnsErrJobNotFound(t *testing.T) {
	db := openJobTestDB(t)
	if _, err := db.JobByPlan(context.Background(), "missing"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("期望 ErrJobNotFound，实际 %v", err)
	}
}

func TestJobByPlan_FindsInsertedJob(t *testing.T) {
	db := openJobTestDB(t)
	ctx := context.Background()
	mustInsert(t, db, samplePlan("p1"))
	job := sampleJob("j1")
	job.PlanID = "p1"
	if err := db.InsertJob(ctx, job); err != nil {
		t.Fatalf("InsertJob 失败: %v", err)
	}

	found, err := db.JobByPlan(ctx, "p1")
	if err != nil {
		t.Fatalf("JobByPlan 失败: %v", err)
	}
	if found.ID != "j1" || found.Status != JobStatusQueued {
		t.Fatalf("查询结果不符：%+v", found)
	}
}

func TestMarkJobImported_StoresItemIDAndClearsErrors(t *testing.T) {
	db := openJobTestDB(t)
	ctx := context.Background()
	job := sampleJob("j1")
	job.ErrorCode = JobCodeEagleUnavailable
	job.ErrorMessage = "没启动"
	if err := db.InsertJob(ctx, job); err != nil {
		t.Fatalf("InsertJob 失败: %v", err)
	}

	if err := db.MarkJobImported(ctx, "j1", "EG9", 200); err != nil {
		t.Fatalf("MarkJobImported 失败: %v", err)
	}
	found, err := db.JobByID(ctx, "j1")
	if err != nil {
		t.Fatalf("JobByID 失败: %v", err)
	}
	if found.Status != JobStatusImported || found.EagleItemID != "EG9" {
		t.Fatalf("导入结果未落库：%+v", found)
	}
	if found.ErrorCode != "" || found.ErrorMessage != "" {
		t.Fatalf("成功导入应清空错误：%+v", found)
	}
	if found.CompletedAt == nil {
		t.Fatal("成功导入应写 completed_at")
	}
}

func TestMarkJobRetry_RequeuesWithBackoff(t *testing.T) {
	db := openJobTestDB(t)
	ctx := context.Background()
	if err := db.InsertJob(ctx, sampleJob("j1")); err != nil {
		t.Fatalf("InsertJob 失败: %v", err)
	}

	if err := db.MarkJobRetry(ctx, "j1", 1, 999, JobCodeEagleUnavailable, "Eagle 不可用"); err != nil {
		t.Fatalf("MarkJobRetry 失败: %v", err)
	}
	found, err := db.JobByID(ctx, "j1")
	if err != nil {
		t.Fatalf("JobByID 失败: %v", err)
	}
	if found.Status != JobStatusQueued || found.AttemptCount != 1 {
		t.Fatalf("重试状态不符：%+v", found)
	}
	if found.NextAttemptAt == nil || *found.NextAttemptAt != 999 {
		t.Fatalf("重试时间不符：%+v", found.NextAttemptAt)
	}
	if found.ErrorCode != JobCodeEagleUnavailable {
		t.Fatalf("错误码不符：%+v", found)
	}
}

func TestMarkJobFailed_IsTerminal(t *testing.T) {
	db := openJobTestDB(t)
	ctx := context.Background()
	if err := db.InsertJob(ctx, sampleJob("j1")); err != nil {
		t.Fatalf("InsertJob 失败: %v", err)
	}

	if err := db.MarkJobFailed(ctx, "j1", JobCodeEagleRejected, "文件不存在", 300); err != nil {
		t.Fatalf("MarkJobFailed 失败: %v", err)
	}
	found, err := db.JobByID(ctx, "j1")
	if err != nil {
		t.Fatalf("JobByID 失败: %v", err)
	}
	if found.Status != JobStatusFailed || found.ErrorMessage != "文件不存在" {
		t.Fatalf("失败状态不符：%+v", found)
	}
	// 终态不再出现在待办里。
	jobs, err := db.DueJobs(ctx, 1000, 10)
	if err != nil {
		t.Fatalf("DueJobs 失败: %v", err)
	}
	if len(jobs) != 0 {
		t.Fatalf("失败任务不应再被调度：%+v", jobs)
	}
}

func float64Ptr(v float64) *float64 { return &v }

// RemovePlan 必须先清掉依赖的 jobs 行：历史库的 jobs.plan_id 外键没有 ON DELETE CASCADE，
// 先删计划会撞外键（2026-12-05 真机「删除已完成计划」报 500 的根因）。
func TestRemovePlan_DeletesDependentJobs(t *testing.T) {
	db := openJobTestDB(t)
	ctx := context.Background()

	plan := samplePlan("p1")
	mustInsert(t, db, plan)

	job := sampleJob("j1")
	job.PlanID = "p1"
	job.Status = JobStatusImported
	job.EagleItemID = "MXA2RZITLIS2B"
	job.CompletedAt = float64Ptr(200)
	if err := db.InsertJob(ctx, job); err != nil {
		t.Fatalf("InsertJob 失败: %v", err)
	}

	if err := db.RemovePlan(ctx, "p1"); err != nil {
		t.Fatalf("RemovePlan 失败: %v", err)
	}
	if _, err := db.GetPlan(ctx, "p1"); !errors.Is(err, ErrPlanNotFound) {
		t.Fatalf("计划应已删除，得到 %v", err)
	}
	if _, err := db.JobByPlan(ctx, "p1"); !errors.Is(err, ErrJobNotFound) {
		t.Fatalf("计划的导入任务应随计划一起删除，得到 %v", err)
	}
}
