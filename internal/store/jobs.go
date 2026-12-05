package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Job 是 jobs 表的一行（[03 §2]）：一个"待导入 Eagle 的本机文件"。
//
// 它与 plans 的关系：**一个计划完成后派生至多一条 job**（`plan_id UNIQUE`）。
// 分开建表而不是在 plans 上加列，是因为导入是"文件"级别的事——IDM 中转进来的
// 文件没有计划，也要能入队（B-210）；而且导入可以重试、可以补导，状态机比
// 计划的下载状态机独立得多。
type Job struct {
	ID        string
	PlanID    string
	FilePath  string
	FileName  string
	Extension string
	Status    string
	SourceURL string
	// SourceTitle 用于 Eagle 条目的注解；空串表示没有可靠标题。
	SourceTitle string
	// Fingerprint 是内容指纹（sha256），导入前去重用；空串表示未计算。
	Fingerprint string
	// EagleItemID 是导入成功后 Eagle 返回的条目 id。
	EagleItemID   string
	AttemptCount  int
	NextAttemptAt *float64
	ErrorCode     string
	ErrorMessage  string
	CreatedAt     float64
	UpdatedAt     float64
	CompletedAt   *float64
}

// jobs 表的状态取值（[03 §2] 的 CHECK 白名单）。
const (
	JobStatusQueued   = "queued"
	JobStatusWaiting  = "waiting"
	JobStatusRunning  = "running"
	JobStatusImported = "imported"
	JobStatusFailed   = "failed"
	JobStatusSkipped  = "skipped"
)

// 导入失败的稳定错误码（进错误码表 [05 §7] 的 Eagle 段）。
const (
	// JobCodeEagleUnavailable：Eagle 没启动/接口不通，稍后自动重试。
	JobCodeEagleUnavailable = "eagle_unavailable"
	// JobCodeEagleRejected：Eagle 明确拒绝（文件没了、格式不支持），不再自动重试。
	JobCodeEagleRejected = "eagle_rejected"
	// JobCodeFileMissing：计划完成后文件被用户移走/删除，不再自动重试。
	JobCodeFileMissing = "eagle_file_missing"
)

// jobColumns 与 scanJob 的扫描顺序一一对应（显式列名，不 SELECT *）。
const jobColumns = `id, plan_id, file_path, file_name, extension, status, source_url,
	source_title, fingerprint, eagle_item_id, attempt_count, next_attempt_at,
	error_code, error_message, created_at, updated_at, completed_at`

// ErrJobNotFound 表示查不到该 job。
var ErrJobNotFound = errors.New("job not found")

// InsertJob 插入一条导入任务。plan_id 为空表示与计划无关（IDM/无来源导入）。
func (db *DB) InsertJob(ctx context.Context, job Job) error {
	if job.ID == "" || job.FilePath == "" || job.FileName == "" {
		return fmt.Errorf("插入 job 失败: id/file_path/file_name 不能为空")
	}
	if job.Status == "" {
		job.Status = JobStatusQueued
	}
	if !validJobStatuses[job.Status] {
		return fmt.Errorf("插入 job 失败: 未知状态 %q", job.Status)
	}
	var planID any
	if job.PlanID != "" {
		planID = job.PlanID
	}
	_, err := db.sql.ExecContext(ctx, `
INSERT INTO jobs (`+jobColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		job.ID, planID, job.FilePath, job.FileName, job.Extension, job.Status,
		nullableString(job.SourceURL), nullableString(job.SourceTitle),
		nullableString(job.Fingerprint), nullableString(job.EagleItemID),
		job.AttemptCount, job.NextAttemptAt, nullableString(job.ErrorCode),
		nullableString(job.ErrorMessage), job.CreatedAt, job.UpdatedAt, job.CompletedAt)
	if err != nil {
		return fmt.Errorf("插入 job 失败: %w", err)
	}
	return nil
}

// InsertJobIfAbsent 插入一条导入任务；`plan_id` 已存在时**静默跳过**。
//
// 用在"计划完成即入队"：完成回调可能因重试/重启被执行两次，重复入队会让
// 同一个文件被导入两次（Eagle 里出现重复条目）。返回是否真的插入。
func (db *DB) InsertJobIfAbsent(ctx context.Context, job Job) (bool, error) {
	if job.ID == "" || job.FilePath == "" || job.FileName == "" {
		return false, fmt.Errorf("插入 job 失败: id/file_path/file_name 不能为空")
	}
	if job.Status == "" {
		job.Status = JobStatusQueued
	}
	if !validJobStatuses[job.Status] {
		return false, fmt.Errorf("插入 job 失败: 未知状态 %q", job.Status)
	}
	var planID any
	if job.PlanID != "" {
		planID = job.PlanID
	}
	result, err := db.sql.ExecContext(ctx, `
INSERT INTO jobs (`+jobColumns+`)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(plan_id) DO NOTHING`,
		job.ID, planID, job.FilePath, job.FileName, job.Extension, job.Status,
		nullableString(job.SourceURL), nullableString(job.SourceTitle),
		nullableString(job.Fingerprint), nullableString(job.EagleItemID),
		job.AttemptCount, job.NextAttemptAt, nullableString(job.ErrorCode),
		nullableString(job.ErrorMessage), job.CreatedAt, job.UpdatedAt, job.CompletedAt)
	if err != nil {
		return false, fmt.Errorf("插入 job 失败: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("插入 job 失败: %w", err)
	}
	return affected > 0, nil
}

// ResetJobForRetry 把一条失败/跳过的任务重置回 queued（手动补导，A4）。
func (db *DB) ResetJobForRetry(ctx context.Context, id string, updatedAt float64) error {
	result, err := db.sql.ExecContext(ctx, `
UPDATE jobs SET status = ?, next_attempt_at = NULL, error_code = NULL, error_message = NULL,
	completed_at = NULL, updated_at = ?
WHERE id = ?`, JobStatusQueued, updatedAt, id)
	return affectedOne(result, err, "重置导入任务")
}

// DueJobs 取出到达重试时间的待导入任务（FIFO）。
func (db *DB) DueJobs(ctx context.Context, now float64, limit int) ([]Job, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := db.sql.QueryContext(ctx, `
SELECT `+jobColumns+` FROM jobs
WHERE status IN ('queued','waiting')
  AND (next_attempt_at IS NULL OR next_attempt_at <= ?)
ORDER BY created_at ASC
LIMIT ?`, now, limit)
	if err != nil {
		return nil, fmt.Errorf("查询待导入任务失败: %w", err)
	}
	defer func() { _ = rows.Close() }()

	jobs := make([]Job, 0, limit)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("遍历待导入任务失败: %w", err)
	}
	return jobs, nil
}

// JobByPlan 查某条计划派生的导入任务（不存在时返回 ErrJobNotFound）。
func (db *DB) JobByPlan(ctx context.Context, planID string) (Job, error) {
	row := db.sql.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE plan_id = ?`, planID)
	job, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrJobNotFound
	}
	return job, err
}

// JobByID 按主键查任务。
func (db *DB) JobByID(ctx context.Context, id string) (Job, error) {
	row := db.sql.QueryRowContext(ctx, `SELECT `+jobColumns+` FROM jobs WHERE id = ?`, id)
	job, err := scanJob(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Job{}, ErrJobNotFound
	}
	return job, err
}

// MarkJobRunning 把任务置为运行中（幂等：只有 queued/waiting 才会变）。
func (db *DB) MarkJobRunning(ctx context.Context, id string) error {
	result, err := db.sql.ExecContext(ctx, `
UPDATE jobs SET status = ?, updated_at = ? WHERE id = ? AND status IN ('queued','waiting')`,
		JobStatusRunning, nowSeconds(), id)
	return affectedOne(result, err, "标记导入任务运行中")
}

// MarkJobImported 记录导入成功。
func (db *DB) MarkJobImported(ctx context.Context, id, eagleItemID string, completedAt float64) error {
	result, err := db.sql.ExecContext(ctx, `
UPDATE jobs SET status = ?, eagle_item_id = ?, error_code = NULL, error_message = NULL,
	completed_at = ?, updated_at = ?
WHERE id = ?`, JobStatusImported, nullableString(eagleItemID), completedAt, completedAt, id)
	return affectedOne(result, err, "标记导入成功")
}

// MarkJobRetry 记录一次可重试的失败：回到 queued 并排下次时间。
func (db *DB) MarkJobRetry(ctx context.Context, id string, attempt int, nextAt float64, code, message string) error {
	result, err := db.sql.ExecContext(ctx, `
UPDATE jobs SET status = ?, attempt_count = ?, next_attempt_at = ?,
	error_code = ?, error_message = ?, updated_at = ?
WHERE id = ?`, JobStatusQueued, attempt, nextAt, nullableString(code), nullableString(message), nowSeconds(), id)
	return affectedOne(result, err, "登记导入重试")
}

// MarkJobFailed 记录终态失败（不再自动重试，可手动补导）。
func (db *DB) MarkJobFailed(ctx context.Context, id, code, message string, completedAt float64) error {
	result, err := db.sql.ExecContext(ctx, `
UPDATE jobs SET status = ?, error_code = ?, error_message = ?,
	completed_at = ?, updated_at = ?
WHERE id = ?`, JobStatusFailed, nullableString(code), nullableString(message), completedAt, completedAt, id)
	return affectedOne(result, err, "标记导入失败")
}

// scanJob 把一行扫成 Job（*sql.Row 与 *sql.Rows 共用）。
func scanJob(scanner rowScanner) (Job, error) {
	var (
		job                                         Job
		planID, sourceURL, sourceTitle, fingerprint sql.NullString
		eagleItemID, errorCode, errorMessage        sql.NullString
	)
	err := scanner.Scan(
		&job.ID, &planID, &job.FilePath, &job.FileName, &job.Extension, &job.Status,
		&sourceURL, &sourceTitle, &fingerprint, &eagleItemID,
		&job.AttemptCount, &job.NextAttemptAt, &errorCode, &errorMessage,
		&job.CreatedAt, &job.UpdatedAt, &job.CompletedAt,
	)
	if err != nil {
		return Job{}, err
	}
	job.PlanID = planID.String
	job.SourceURL = sourceURL.String
	job.SourceTitle = sourceTitle.String
	job.Fingerprint = fingerprint.String
	job.EagleItemID = eagleItemID.String
	job.ErrorCode = errorCode.String
	job.ErrorMessage = errorMessage.String
	return job, nil
}

// validJobStatuses 与 [03 §2] 的 CHECK 白名单一致。
var validJobStatuses = map[string]bool{
	JobStatusQueued: true, JobStatusWaiting: true, JobStatusRunning: true,
	JobStatusImported: true, JobStatusFailed: true, JobStatusSkipped: true,
}

// nowSeconds 返回与 [03 §1] 一致的时间表示：Unix 秒（含小数）。
func nowSeconds() float64 {
	return float64(time.Now().UnixMilli()) / 1000
}

// affectedOne 把"恰好改了一行"翻译成错误；改到 0 行说明状态已被别处推进。
func affectedOne(result sql.Result, err error, action string) error {
	if err != nil {
		return fmt.Errorf("%s失败: %w", action, err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("%s失败: %w", action, err)
	}
	if affected == 0 {
		return fmt.Errorf("%s失败: 记录不存在或状态已被改动", action)
	}
	return nil
}
