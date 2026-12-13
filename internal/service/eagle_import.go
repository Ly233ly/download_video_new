package service

// Eagle 自动导入（A1~A4，2026-12-05）。
//
// 参考 `download_video` 的 `job_processor`：下载完成后把产物放进 jobs 表，
// 由独立循环逐条导入 Eagle，失败可分原因重试或补导。本文件只做**编排**：
//   - 何时入队：计划完成时（同一事务之外，避免拖慢终态写库）；
//   - 何时执行：后台循环 + 用户点「补导」；
//   - 成败如何落库：jobs 表 + 计划视图的派生字段。
//
// 运行环境的开关存在 `settings.eagle_auto_import`（A3）。关掉只影响**新**入队，
// 已入队的任务仍会执行完——用户关开关的意图是"以后别自动导"，不是"扔掉已排队的"。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// EagleClient 是 Eagle 导入需要的窄契约（[08]）。
//
// 与 [EagleProbe] 分开：探测只需要"在不在"，导入需要"往哪写"。
// 两者都由装配层注入同一个 `*eagle.Client`，但 Service 内部不合并——
// 测试可以只实现其中一个，不必为探测伪造整个客户端。
type EagleClient interface {
	// Available 返回 Eagle 是否可达。
	Available(ctx context.Context) bool
	// AddFromPath 把一个已落盘的文件导入 Eagle，返回条目 id。
	AddFromPath(ctx context.Context, filePath, website string) (string, error)
}

// 导入循环的节奏与重试上限。
const (
	// eagleImportTick 是后台扫描间隔：够快让"下完就进 Eagle"接近实时，
	// 又不至于空转。Eagle 没开时这一轮只会读一次 jobs 表，代价可忽略。
	eagleImportTick = 15 * time.Second
	// eagleImportBatch 是每轮最多处理的任务数：防止 Eagle 刚启动时一次灌入过多。
	eagleImportBatch = 5
	// eagleImportMaxAttempts 是"Eagle 不可用"类失败的最大尝试次数；
	// 超过后转终态失败，让用户看到而不是无限静默重试。
	eagleImportMaxAttempts = 8
	// eagleImportBaseBackoff 是重试退避的基数（第 n 次等待 base*2^n，封顶 5 分钟）。
	eagleImportBaseBackoff = 5 * time.Second
	eagleImportMaxBackoff  = 5 * time.Minute
)

// eagleImportRuntime 持有导入循环的进程内状态。
type eagleImportRuntime struct {
	client EagleClient
	// trigger 让"入队后立即执行一次"，不必等下一个 tick（通道容量 1，合并抖动）。
	trigger chan struct{}
	// drainMu 保证同一时刻只有一个 drain 在跑：定时器与"补导"可能同时触发。
	drainMu sync.Mutex
	// lastFailureCode 是最近一条**终态**导入失败码（进程内，[09 §3.5] 的 L 组）；
	// 无失败为空串。它只被诊断导出读取，不参与任何业务判断。
	lastFailureCode atomic.Value
}

// recordFailure 记下最近一条终态失败码。
func (r *eagleImportRuntime) recordFailure(code string) {
	if r == nil || code == "" {
		return
	}
	r.lastFailureCode.Store(code)
}

// lastFailure 读最近一条终态失败码（nil 运行时返回空串）。
func (r *eagleImportRuntime) lastFailure() string {
	if r == nil {
		return ""
	}
	value, _ := r.lastFailureCode.Load().(string)
	return value
}

// EagleLastFailureCode 返回最近一条 Eagle 导入失败码（进程内，重启即清空）；
// 无失败或能力未装配时为空串。诊断导出 L 组用（[09 §3.5]）。
func (s *Service) EagleLastFailureCode() string { return s.eagleImport.lastFailure() }

// newEagleImportRuntime 按注入的客户端构造；nil 表示整套能力关闭。
func newEagleImportRuntime(client EagleClient) *eagleImportRuntime {
	return &eagleImportRuntime{client: client, trigger: make(chan struct{}, 1)}
}

// StartEagleImports 启动后台导入循环。ctx 取消后退出（[01 §5.2] 的关闭顺序）。
//
// 没有注入 Eagle 客户端时直接返回：不假装可用，也不空转（[12 §3.3]）。
func (s *Service) StartEagleImports(ctx context.Context) {
	importer := s.eagleImport
	if importer == nil || importer.client == nil {
		return
	}
	go func() {
		ticker := time.NewTicker(eagleImportTick)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-importer.trigger:
			}
			s.processEagleJobs(ctx, eagleImportBatch)
		}
	}()
}

// enqueueEagleImport 在计划完成后登记一条导入任务。
//
// 跳过条件都在这里集中表达：没要求导入 / 能力未装配 / 路径为空。
// **错误只记日志**：导入是下载之后的附加动作，它的失败不能把已完成的计划变红。
//
// 自动导入没有开关：2026-12-05 按要求删掉了设置页的「Eagle 导入」卡片（与任务行的
// 「补导到 Eagle」重复）。要某条不导入，勾选时别要求 Eagle 即可。
func (s *Service) enqueueEagleImport(ctx context.Context, plan store.Plan, finalPath string) {
	importer := s.eagleImport
	if importer == nil || importer.client == nil || !plan.ImportToEagle || finalPath == "" {
		return
	}
	job := store.Job{
		ID:          "job_" + plan.ID,
		PlanID:      plan.ID,
		FilePath:    finalPath,
		FileName:    plan.OutputName + "." + plan.OutputContainer,
		Extension:   plan.OutputContainer,
		Status:      store.JobStatusQueued,
		SourceURL:   plan.SourceURL,
		SourceTitle: plan.SourceTitle,
		CreatedAt:   nowSeconds(),
		UpdatedAt:   nowSeconds(),
	}
	inserted, err := s.store.InsertJobIfAbsent(ctx, job)
	if err != nil {
		slog.Warn("登记 Eagle 导入任务失败", "component", "service", "event", "eagle_enqueue_failed",
			"plan_id", plan.ID, "err", err)
		return
	}
	if !inserted {
		return
	}
	select {
	case importer.trigger <- struct{}{}:
	default:
		// 已有待执行的唤醒：合并，不堆积。
	}
}

// processEagleJobs 处理一批到期任务。返回处理条数，仅供测试与日志。
func (s *Service) processEagleJobs(ctx context.Context, limit int) int {
	importer := s.eagleImport
	if importer == nil || importer.client == nil {
		return 0
	}
	importer.drainMu.Lock()
	defer importer.drainMu.Unlock()

	jobs, err := s.store.DueJobs(ctx, nowSeconds(), limit)
	if err != nil {
		slog.Warn("读取 Eagle 导入任务失败", "component", "service", "event", "eagle_due_failed", "err", err)
		return 0
	}
	processed := 0
	for _, job := range jobs {
		if ctx.Err() != nil {
			return processed
		}
		if s.importOneJob(ctx, job) {
			processed++
		}
	}
	return processed
}

// importOneJob 尝试导入一条任务并落库结果。返回是否真正处理过。
func (s *Service) importOneJob(ctx context.Context, job store.Job) bool {
	if err := s.store.MarkJobRunning(ctx, job.ID); err != nil {
		// 状态已被别处改动（例如另一个进程刚处理过）：跳过，不算错误。
		slog.Debug("跳过 Eagle 导入任务", "component", "service", "event", "eagle_job_skip",
			"job_id", job.ID, "err", err)
		return false
	}

	// 文件在导入前才检查：下载完成到真正导入之间，用户可能已经移走它。
	info, err := os.Stat(job.FilePath)
	if err != nil || info.IsDir() {
		slog.Warn("Eagle 导入的文件已不存在", "component", "service", "event", "eagle_file_missing",
			"job_id", job.ID, "path", job.FilePath)
		s.eagleImport.recordFailure(store.JobCodeFileMissing)
		_ = s.store.MarkJobFailed(ctx, job.ID, store.JobCodeFileMissing, "文件已不在原位置", nowSeconds())
		s.publishPlanByID(ctx, job.PlanID)
		return true
	}

	itemID, importErr := s.eagleImport.client.AddFromPath(ctx, job.FilePath, job.SourceURL)
	if importErr == nil {
		if err := s.store.MarkJobImported(ctx, job.ID, itemID, nowSeconds()); err != nil {
			slog.Warn("记录 Eagle 导入成功失败", "component", "service", "event", "eagle_mark_imported_failed",
				"job_id", job.ID, "err", err)
		}
		if job.PlanID != "" {
			s.handleDeleteAfterImport(ctx, job.PlanID)
			s.publishPlanByID(ctx, job.PlanID)
		}
		return true
	}

	attempt := job.AttemptCount + 1
	if retryableEagleError(importErr) && attempt < eagleImportMaxAttempts {
		nextAt := nowSeconds() + eaglBackoffSeconds(attempt)
		if err := s.store.MarkJobRetry(ctx, job.ID, attempt, nextAt, store.JobCodeEagleUnavailable, importErr.Error()); err != nil {
			slog.Warn("登记 Eagle 导入重试失败", "component", "service", "event", "eagle_mark_retry_failed",
				"job_id", job.ID, "err", err)
		}
		return true
	}

	code := store.JobCodeEagleRejected
	if retryableEagleError(importErr) {
		code = store.JobCodeEagleUnavailable
	}
	s.eagleImport.recordFailure(code)
	if err := s.store.MarkJobFailed(ctx, job.ID, code, importErr.Error(), nowSeconds()); err != nil {
		slog.Warn("记录 Eagle 导入失败状态失败", "component", "service", "event", "eagle_mark_failed_failed",
			"job_id", job.ID, "err", err)
	}
	slog.Warn("Eagle 导入失败", "component", "service", "event", "eagle_import_failed",
		"job_id", job.ID, "code", code, "err", importErr)
	if job.PlanID != "" {
		s.publishPlanByID(ctx, job.PlanID)
	}
	return true
}

// RetryEagleImport 手动补导一条已完成计划（A4）。
//
// 语义：把失败/跳过的任务重新排队并立即跑一轮；已有成功记录时直接返回
// [ErrEagleAlreadyImported]，让界面可以给出"已经导入过"的提示而不是假装再导一次。
func (s *Service) RetryEagleImport(ctx context.Context, planID string) error {
	importer := s.eagleImport
	if importer == nil || importer.client == nil {
		return fmt.Errorf("Eagle 导入未启用")
	}
	plan, err := s.store.GetPlan(ctx, planID)
	if err != nil {
		return err
	}
	if plan.Status != store.PlanStatusCompleted || plan.FinalPath == "" {
		return fmt.Errorf("只有已完成的任务才能补导 Eagle")
	}
	if !importer.client.Available(ctx) {
		return fmt.Errorf("Eagle 未连接")
	}

	job, err := s.store.JobByPlan(ctx, planID)
	if errors.Is(err, store.ErrJobNotFound) {
		inserted, insertErr := s.store.InsertJobIfAbsent(ctx, store.Job{
			ID: "job_" + planID, PlanID: planID, FilePath: plan.FinalPath,
			FileName:  plan.OutputName + "." + plan.OutputContainer,
			Extension: plan.OutputContainer, Status: store.JobStatusQueued,
			SourceURL: plan.SourceURL, SourceTitle: plan.SourceTitle,
			CreatedAt: nowSeconds(), UpdatedAt: nowSeconds(),
		})
		if insertErr != nil {
			return fmt.Errorf("登记导入任务失败: %w", insertErr)
		}
		if !inserted {
			return fmt.Errorf("登记导入任务失败")
		}
		job, err = s.store.JobByPlan(ctx, planID)
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if job.Status == store.JobStatusImported {
		return ErrEagleAlreadyImported
	}
	if err := s.store.ResetJobForRetry(ctx, job.ID, nowSeconds()); err != nil {
		return fmt.Errorf("重置导入任务失败: %w", err)
	}
	s.processEagleJobs(ctx, 1)
	return nil
}

// ErrEagleAlreadyImported 表示该计划已经成功导入过 Eagle。
var ErrEagleAlreadyImported = errors.New("该文件已经导入 Eagle")

// handleDeleteAfterImport 在导入成功后按计划要求删除源文件（B-xxx）。
func (s *Service) handleDeleteAfterImport(ctx context.Context, planID string) {
	plan, err := s.store.GetPlan(ctx, planID)
	if err != nil || !plan.DeleteAfterImport || plan.FinalPath == "" {
		return
	}
	if err := os.Remove(plan.FinalPath); err != nil {
		slog.Warn("删除已导入文件失败", "component", "service", "event", "eagle_delete_failed",
			"plan_id", planID, "err", err)
		return
	}
	slog.Info("已按设置删除导入后的文件", "component", "service", "event", "eagle_deleted",
		"plan_id", planID)
}

// nowSeconds 是导入队列使用的时间表示：Unix 秒（含小数），与 [03 §1] 一致。
func nowSeconds() float64 {
	return float64(time.Now().UnixMilli()) / 1000
}

// eaglBackoffSeconds 返回第 attempt 次失败后的等待秒数（base*2^(attempt-1)，封顶）。
func eaglBackoffSeconds(attempt int) float64 {
	if attempt < 1 {
		attempt = 1
	}
	backoff := float64(eagleImportBaseBackoff) * math.Pow(2, float64(attempt-1))
	if backoff > float64(eagleImportMaxBackoff) {
		backoff = float64(eagleImportMaxBackoff)
	}
	return backoff / float64(time.Second)
}

// retryableEagleError 判断失败是否值得重试。
//
// 约定：客户端用 errors.Is(err, ErrUnavailable) / ErrEndpointUnavailable 表示
// "Eagle 不在/接口不通"，其余都是明确拒绝（文件消失、格式不支持）。
func retryableEagleError(err error) bool {
	if err == nil {
		return false
	}
	// 用字符串兜底而不是 import 具体错误：本包不依赖 internal/eagle，
	// 测试替身也不必构造同样的哨兵（它们在 wrapper 里保留了 Is 语义）。
	var retryable interface{ Retryable() bool }
	if errors.As(err, &retryable) {
		return retryable.Retryable()
	}
	return eagleErrorSaysUnavailable(err)
}

// eagleErrorSaysUnavailable 是最后一道兜底：错误链里出现既定的两个哨兵文本。
func eagleErrorSaysUnavailable(err error) bool {
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "eagle 未连接") || strings.Contains(text, "接口不可用") ||
		strings.Contains(text, "connection refused") || strings.Contains(text, "actively refused")
}
