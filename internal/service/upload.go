package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Ly233ly/download_video_new/internal/media"
	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// 浏览器中转（P6，[05 §4.4]）的会话常量。
//
// 三处分得清的口径：
//   - 体积上限来自 [media.UploadTrackLimit] / [media.UploadPlanLimit]（[03 §4.6]）；
//   - 本文件里的是**会话节奏**：轮询间隔、空闲判定、整体等待上限。
const (
	// uploadPollInterval 是等待上传时检查会话状态的间隔。
	//
	// 不靠"每次分片都通知"驱动：扩展可能在一帧里连发几十个分片，
	// 每片都唤醒调度器没有意义，轮询 + 变化时广播两条路合起来已经够快。
	uploadPollInterval = 100 * time.Millisecond

	// uploadIdleTimeout 是**会话**空闲多久算放弃（[05 §4.4.3] 的 upload_abandoned）。
	uploadIdleTimeout = 10 * time.Minute

	// uploadSessionTimeout 是**执行**等待上传的整体上限：扩展根本没开始上传时，
	// 超过它就按 upload_abandoned 结束，而不是让计划永远停在 queued。
	uploadSessionTimeout = 5 * time.Minute
)

// uploadKey 是一条轨道会话的标识：计划 + 轨道名（[04 §2.5]）。
type uploadKey struct {
	planID string
	track  string
}

// uploadSession 是一次浏览器中转会话（[04 §2.5]）。
//
// 它**只记进程内的状态**：file 是落在 `临时\<plan_id>\` 的临时文件，
// 计划结束后由 [uploadRegistry.release] 清掉（[05 §1]：无法证明归属的文件永不删除，
// 而这里的归属由计划标识直接给出）。
type uploadSession struct {
	key           uploadKey
	declaredBytes int64  // 扩展声明的总长度；0 = 未声明
	contentType   string // 仅用于诊断，不落盘（B-303）
	sourceURL     string // 仅用于诊断，不落盘（B-303）
	file          string
	received      int64
	lastActive    time.Time
	completed     bool
	aborted       bool
}

// uploadRegistry 是浏览器中转会话表。
//
// 为什么挂在 Service 上而不是 Store：会话是**进程内**的一次执行上下文，
// 进程重启后字节在浏览器侧、重新发起就是新会话（[05 §9] 的恢复语义对 P6 不适用）。
type uploadRegistry struct {
	mu       sync.Mutex
	sessions map[uploadKey]*uploadSession
	// notify 按计划广播"会话状态变化"：executeBrowserPlan 用它醒来。
	// 每个 planID 一个 channel，广播即 close 并换新 channel。
	notify map[string]chan struct{}
	// abortedPlans 记"扩展已报告 aborted"的计划。
	//
	// 为什么要有它：扩展报告中止的那条轨**可能还没有会话**（预检超限时一个字节都
	// 没发、Worker 被回收后地址已丢失），只按会话判就永远等不到——而 [05 §4.4.3]
	// 要求"扩展报告 aborted"即让计划转 failed。标记在 [uploadRegistry.release] 里
	// 随计划结束清掉。
	abortedPlans map[string]bool
}

// newUploadRegistry 构造空的会话表。
func newUploadRegistry() *uploadRegistry {
	return &uploadRegistry{
		sessions:     make(map[uploadKey]*uploadSession),
		notify:       make(map[string]chan struct{}),
		abortedPlans: make(map[string]bool),
	}
}

// wake 返回该计划当前的"状态变化"channel。
//
// 调用方先拿到 channel、再检查状态，是标准的两步做法：
// 状态变化发生在这两步之间时 channel 已经关闭，select 会立刻返回。
func (r *uploadRegistry) wake(planID string) <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	channel, ok := r.notify[planID]
	if !ok {
		channel = make(chan struct{})
		r.notify[planID] = channel
	}
	return channel
}

// broadcastLocked 在持锁状态下广播一次状态变化。
func (r *uploadRegistry) broadcastLocked(planID string) {
	channel, ok := r.notify[planID]
	if !ok {
		channel = make(chan struct{})
		r.notify[planID] = channel
	}
	close(channel)
	r.notify[planID] = make(chan struct{})
}

// UploadBeginRequest 是 `PUT /api/upload` 的入参（[04 §2.5]）。
type UploadBeginRequest struct {
	PlanID        string
	Track         string
	DeclaredBytes int64
	ContentType   string
	SourceURL     string
}

// UploadSessionView 是 `PUT /api/upload` 的返回（[04 §2.5]）。
//
// `received` 是**已经收到的字节数**：扩展据此从断点续传，
// 而不是每次重试都从头再来一遍。
type UploadSessionView struct {
	File     string `json:"file"`
	Received int64  `json:"received"`
}

// UploadChunkRequest 是 `POST /api/upload` 的入参（[04 §2.5]）。
//
// Data 是**一个分片**（≤ [media.UploadChunkLimit]）：桌面端不得把分片以上的
// 数据整体驻留内存（[04 §2.5] 的 S6），所以这里也只接一帧。
type UploadChunkRequest struct {
	PlanID string
	Track  string
	Offset int64
	Data   []byte
}

// UploadChunkView 是 `POST /api/upload` 的返回。
type UploadChunkView struct {
	Received int64 `json:"received"`
}

// UploadFinishRequest 是 `DELETE /api/upload` 的入参（[04 §2.5]）。
type UploadFinishRequest struct {
	PlanID string
	Track  string
	State  string // complete / aborted
	// Reason 是可选的中止原因，**只写日志**（[05 §4.4.3]）：不落库、不展示，
	// 写入前由 [sanitizeUploadReason] 去掉地址与换行并限长。
	Reason string
}

// UploadFinishView 是 `DELETE /api/upload` 的返回。
type UploadFinishView struct {
	OK bool `json:"ok"`
}

// offsetMismatchError 是"上传偏移不匹配"（[04 §2.5] 的 upload_offset_mismatch）。
//
// 它比普通错误多带一个 `received`：扩展据此从正确位置续传。
// 码与消息仍然走 [Code()] / [Message()]，让 API 层不必认识这个具体类型
// （识别与翻译是 [codeOfServiceError] 的职责）。
type offsetMismatchError struct {
	received int64
}

// Error 实现 error，形状与 [Error] 一致，便于日志定位。
func (e *offsetMismatchError) Error() string {
	return CodeUploadOffsetMismatch + ": " + MessageForCode(CodeUploadOffsetMismatch)
}

// Code 返回机器码（[04 §2.4]）。
func (e *offsetMismatchError) Code() string { return CodeUploadOffsetMismatch }

// Message 返回可安全展示的消息（[05 §7.4]）。
func (e *offsetMismatchError) Message() string { return MessageForCode(CodeUploadOffsetMismatch) }

// Received 是当前**已接收**的字节数，即扩展应该续传的偏移。
func (e *offsetMismatchError) Received() int64 { return e.received }

// UploadBegin 开始或恢复一条轨道的中转会话（[04 §2.5]）。
//
// 幂等：同一条轨道重复 PUT 不重置已接收字节——扩展重试时据此续传。
func (s *Service) UploadBegin(ctx context.Context, req UploadBeginRequest) (UploadSessionView, error) {
	planID := strings.TrimSpace(req.PlanID)
	if planID == "" {
		return UploadSessionView{}, newError(CodePlanStateChanged, errors.New("缺少计划标识"))
	}
	track := normalizeUploadTrack(req.Track)
	if track == "" {
		return UploadSessionView{}, newError(CodePlanStateChanged, errors.New("轨道名非法"))
	}

	plan, err := s.store.GetPlan(ctx, planID)
	if err != nil {
		if errors.Is(err, store.ErrPlanNotFound) {
			return UploadSessionView{}, newError(CodePlanNotFound, err)
		}
		return UploadSessionView{}, err
	}
	if err := uploadablePlan(plan); err != nil {
		return UploadSessionView{}, err
	}

	// 超限在**写入前**拒绝（[03 §4.6]），不能等字节落盘再回滚。
	if req.DeclaredBytes < 0 {
		return UploadSessionView{}, newError(CodeBrowserModeSizeExceeded,
			errors.New("声明的字节数非法"))
	}
	if req.DeclaredBytes > media.UploadTrackLimit {
		return UploadSessionView{}, newError(CodeBrowserModeSizeExceeded,
			errors.New("单轨道超过体积上限"))
	}
	if total := s.uploads.declaredTotal(planID); total+req.DeclaredBytes > media.UploadPlanLimit {
		return UploadSessionView{}, newError(CodeBrowserModeSizeExceeded,
			errors.New("计划合计超过体积上限"))
	}

	dirs, err := s.outputDirs(ctx)
	if err != nil {
		return UploadSessionView{}, err
	}
	file := media.UploadTrackPath(dirs.Temp, planID, track)

	view, err := s.uploads.begin(planID, track, req.DeclaredBytes, req.ContentType, req.SourceURL, file)
	if err != nil {
		return UploadSessionView{}, err
	}
	slog.Info("浏览器中转会话开始", "component", "service", "event", "upload_begin",
		"plan_id", planID, "track", track, "declared_bytes", req.DeclaredBytes,
		"received", view.Received)
	return view, nil
}

// UploadChunk 追加一个分片（[04 §2.5]）。
func (s *Service) UploadChunk(ctx context.Context, req UploadChunkRequest) (UploadChunkView, error) {
	planID := strings.TrimSpace(req.PlanID)
	track := normalizeUploadTrack(req.Track)
	if planID == "" || track == "" {
		return UploadChunkView{}, newError(CodePlanStateChanged, errors.New("缺少计划或轨道标识"))
	}
	if req.Offset < 0 {
		return UploadChunkView{}, &offsetMismatchError{received: 0}
	}
	// 分片大小由 API 层的请求体上限保证，这里再拦一次是因为 Service 也可能被
	// 绑定层直接调用（[04 §1.1] 的 G2：约束不能只活在 HTTP 边界上）。
	if int64(len(req.Data)) > media.UploadChunkLimit {
		return UploadChunkView{}, newError(CodeBrowserModeSizeExceeded, errors.New("分片超过上限"))
	}

	received, err := s.uploads.append(planID, track, req.Offset, req.Data)
	if err != nil {
		return UploadChunkView{}, err
	}
	return UploadChunkView{Received: received}, nil
}

// uploadReasonURLPattern 匹配原因里的地址：它们可能是签名地址，绝不能进日志（B-303）。
var uploadReasonURLPattern = regexp.MustCompile(`(?i)https?://\S+`)

// sanitizeUploadReason 收敛扩展给的中止原因（[05 §4.4.3]）。
//
// 原因**只写日志**：不落库、不展示（[05 §7.4] 的文案必须可安全展示，而这是
// 扩展传来的原始文本）。这里去掉地址、把换行压成空格（防止日志注入）、限长 200。
func sanitizeUploadReason(reason string) string {
	cleaned := uploadReasonURLPattern.ReplaceAllString(reason, "<url>")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	const limit = 200
	runes := []rune(cleaned)
	if len(runes) > limit {
		cleaned = string(runes[:limit])
	}
	return cleaned
}

// UploadFinish 结束一条轨道的会话（[04 §2.5] 的 `DELETE /api/upload`）。
func (s *Service) UploadFinish(ctx context.Context, req UploadFinishRequest) (UploadFinishView, error) {
	planID := strings.TrimSpace(req.PlanID)
	track := normalizeUploadTrack(req.Track)
	if planID == "" || track == "" {
		return UploadFinishView{}, newError(CodePlanStateChanged, errors.New("缺少计划或轨道标识"))
	}
	switch strings.ToLower(strings.TrimSpace(req.State)) {
	case "complete":
		if err := s.uploads.complete(planID, track); err != nil {
			return UploadFinishView{}, err
		}
		slog.Info("浏览器中转轨道完成", "component", "service", "event", "upload_complete",
			"plan_id", planID, "track", track)
	case "aborted":
		// 迟到的报告（计划已结束 / 不存在 / 不是浏览器模式）只记日志：会话表里
		// 不留任何标记，否则已结束的计划会永久占一个内存标记。
		plan, planErr := s.store.GetPlan(ctx, planID)
		if planErr != nil || uploadablePlan(plan) != nil {
			slog.Info("浏览器中转中止报告被忽略", "component", "service", "event", "upload_abort_ignored",
				"plan_id", planID, "track", track, "reason", sanitizeUploadReason(req.Reason))
			return UploadFinishView{OK: true}, nil
		}
		s.uploads.abort(planID, track)
		slog.Info("浏览器中转已中止", "component", "service", "event", "upload_aborted",
			"plan_id", planID, "track", track, "reason", sanitizeUploadReason(req.Reason))
	default:
		return UploadFinishView{}, newError(CodePlanStateChanged, errors.New("上传状态非法"))
	}
	return UploadFinishView{OK: true}, nil
}

// executeBrowserPlan 是 P6 在调度侧的执行体（[05 §4.4]）。
//
// 它做两件事，顺序不能反：
//  1. **等上传到齐**：字节在浏览器侧，桌面端没有任何取字节的途径
//     （[05 §4.4.3]），所以这里只等待、不下载；
//  2. 把盘上的轨道交给引擎：合并在引擎里与 P3 共用同一条实现
//     （[05 §4.4] 的 B-302）。
//
// 进度在等待期间按"已接收字节"推进（[05 §4.4.4]）——这是 P6 唯一
// 符合真实含义的进度口径，不能照搬 P1 的"已下载字节"。
func (s *Service) executeBrowserPlan(
	planCtx context.Context, plan store.Plan, dirs platform.OutputDirs,
) (DownloadResult, error) {
	tracks := uploadTracksOf(plan)
	// 无论成败，计划一旦结束，中转临时文件与内存会话都没有继续存在的理由
	// （[05 §4.4.3]：P6 失败不自动重试，字节在浏览器侧）。
	defer func() {
		s.uploads.release(plan.ID)
		s.removePlanTempDir(dirs.Temp, plan.ID)
	}()

	if err := s.waitUploads(planCtx, plan, tracks); err != nil {
		return DownloadResult{}, err
	}

	req := DownloadRequest{
		PlanID:          plan.ID,
		MediaKind:       store.PlanMediaBrowser,
		BrowserMode:     true,
		StreamPlan:      tracks,
		OutputName:      plan.OutputName,
		OutputContainer: plan.OutputContainer,
		MergeMode:       plan.MergeMode,
		QualityLabel:    plan.QualityLabel,
		TempDir:         dirs.Temp,
		OutputDir:       dirs.Completed,
		KnownTotalBytes: knownTotalBytes(plan.TotalBytes),
	}
	return s.plan.runner.Run(planCtx, req, func(progress DownloadProgress) {
		s.onProgress(planCtx, plan, progress)
	})
}

// removePlanTempDir 回收本计划的临时目录（[05 §11] 的"结束后回收自己造出来的目录"）。
//
// 目录名就是计划标识、位置在临时根下，计划结束后不再有归属方：P6 的
// 上传文件要么已经交付、要么随计划失败而作废（[05 §4.4.3] 不自动重试），
// 留着只会在下一次计划时占满磁盘。
func (s *Service) removePlanTempDir(tempDir, planID string) {
	if tempDir == "" || planID == "" {
		return
	}
	if err := os.RemoveAll(filepath.Join(tempDir, planID)); err != nil {
		slog.Warn("清理中转临时目录失败",
			"component", "service", "event", "upload_temp_cleanup_failed",
			"plan_id", planID, "err", err)
	}
}

// waitUploads 等到**全部**轨道 complete（[04 §2.5]：全部到齐才 merging）。
//
// 期间按已接收字节推进进度；任何一条轨道 aborted、空闲超时或整体等待超时
// 都按对应的 P6 错误码结束（[05 §4.4.3]）。
func (s *Service) waitUploads(ctx context.Context, plan store.Plan, tracks []StreamTrack) error {
	started := time.Now()
	for {
		state := s.uploads.state(plan.ID, tracks)
		switch {
		case state.aborted:
			return &DownloadError{Code: CodeUploadAborted, Message: MessageForCode(CodeUploadAborted)}
		case state.abandoned:
			return &DownloadError{Code: CodeUploadAbandoned, Message: MessageForCode(CodeUploadAbandoned)}
		case state.done:
			return nil
		}

		// 上传阶段的进度口径是"已接收字节"（[05 §4.4.4]）。
		// total 只在全部轨道都声明了长度时才有意义——任一条没声明就报未知。
		if state.received > 0 || state.declared > 0 {
			var total *int64
			if state.declared > 0 && state.declaredKnown {
				declared := state.declared
				total = &declared
			}
			s.onProgress(ctx, plan, DownloadProgress{
				DownloadedBytes: state.received,
				TotalBytes:      total,
				Phase:           "downloading",
				PhaseDetail:     "等待浏览器上传",
			})
		}

		if time.Since(started) > uploadSessionTimeout {
			return &DownloadError{Code: CodeUploadAbandoned, Message: MessageForCode(CodeUploadAbandoned)}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.uploads.wake(plan.ID):
		case <-time.After(uploadPollInterval):
		}
	}
}

// uploadState 是一次"会话是否到齐"的快照（包内使用）。
type uploadState struct {
	done          bool
	aborted       bool
	abandoned     bool
	received      int64
	declared      int64
	declaredKnown bool
}

// state 汇总该计划全部轨道的会话状态。
//
// `received` / `declared` 是**进度口径**：只要有一条轨道还没会话，
// 就按"已到部分"报，不假装知道总长度（[03 §2.1]：不得用 0 表示未知）。
func (r *uploadRegistry) state(planID string, tracks []StreamTrack) uploadState {
	r.mu.Lock()
	defer r.mu.Unlock()

	// 计划级中止优先：报告 aborted 的那条轨可能还没有会话（见 abortedPlans 的说明）。
	if r.abortedPlans[planID] {
		return uploadState{aborted: true}
	}

	now := time.Now()
	out := uploadState{declaredKnown: true}
	pending := false
	keys := uploadTrackKeys(tracks)
	for index := range tracks {
		session, ok := r.sessions[uploadKey{planID: planID, track: keys[index]}]
		if !ok {
			// 该轨道还没开始：可能是扩展还没发 PUT（正常），也可能是它永远不会来。
			return uploadState{received: out.received, declared: out.declared, declaredKnown: out.declaredKnown}
		}
		if session.aborted {
			return uploadState{aborted: true, received: out.received, declared: out.declared}
		}
		if !session.completed {
			// 会话存在但长时间没有新字节：按空闲超时放弃（[05 §4.4.3]）。
			if now.Sub(session.lastActive) > uploadIdleTimeout {
				return uploadState{abandoned: true, received: out.received, declared: out.declared}
			}
			pending = true
		}
		out.received += session.received
		if session.declaredBytes > 0 {
			out.declared += session.declaredBytes
		} else {
			out.declaredKnown = false
		}
	}
	if pending {
		return out
	}
	out.done = true
	return out
}

// declaredTotal 返回该计划已登记会话声明的字节合计（用于 8 GiB 准入）。
func (r *uploadRegistry) declaredTotal(planID string) int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	var total int64
	for key, session := range r.sessions {
		if key.planID == planID {
			total += session.declaredBytes
		}
	}
	return total
}

// begin 建立或恢复一条轨道会话（幂等）。
func (r *uploadRegistry) begin(
	planID, track string, declaredBytes int64, contentType, sourceURL, file string,
) (UploadSessionView, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	key := uploadKey{planID: planID, track: track}
	if session, ok := r.sessions[key]; ok {
		// 幂等续传：**不重置**已接收字节（[04 §2.5]）。
		session.declaredBytes = declaredBytes
		if contentType != "" {
			session.contentType = contentType
		}
		if sourceURL != "" {
			session.sourceURL = sourceURL
		}
		session.lastActive = time.Now()
		return UploadSessionView{File: session.file, Received: session.received}, nil
	}

	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return UploadSessionView{}, newError(CodeDownloadFailed,
			fmt.Errorf("创建中转目录失败: %w", err))
	}
	// 文件可能已经存在：上一次进程留下的（没有会话可续，长度归零重建）。
	if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
		return UploadSessionView{}, newError(CodeDownloadFailed,
			fmt.Errorf("清理旧的中转文件失败: %w", err))
	}
	handle, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return UploadSessionView{}, newError(CodeDownloadFailed,
			fmt.Errorf("创建中转文件失败: %w", err))
	}
	if err := handle.Close(); err != nil {
		return UploadSessionView{}, newError(CodeDownloadFailed,
			fmt.Errorf("关闭中转文件失败: %w", err))
	}

	r.sessions[key] = &uploadSession{
		key:           key,
		declaredBytes: declaredBytes,
		contentType:   contentType,
		sourceURL:     sourceURL,
		file:          file,
		lastActive:    time.Now(),
	}
	return UploadSessionView{File: file}, nil
}

// append 追加一个分片并返回累计接收字节（[04 §2.5] 的 offset 续传协议）。
func (r *uploadRegistry) append(planID, track string, offset int64, data []byte) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, ok := r.sessions[uploadKey{planID: planID, track: track}]
	if !ok {
		// 没有会话：计划可能已结束，或扩展跳过了 PUT。按"状态已变"处理，
		// 扩展看到这个码会重新走 PUT（[04 §2.5]）。
		return 0, newError(CodePlanStateChanged, errors.New("上传会话不存在"))
	}
	if session.aborted {
		return session.received, newError(CodeUploadAborted, nil)
	}
	// 已完成的轨道重复收到分片是幂等的：扩展重试可能重发最后一帧。
	if session.completed {
		return session.received, nil
	}
	if offset != session.received {
		return session.received, &offsetMismatchError{received: session.received}
	}
	// 写入前守住三个上限（[03 §4.6]）：单帧、单轨、计划合计。
	if int64(len(data)) > media.UploadChunkLimit {
		return session.received, newError(CodeBrowserModeSizeExceeded, errors.New("分片超过上限"))
	}
	if session.declaredBytes > 0 && session.received+int64(len(data)) > session.declaredBytes {
		return session.received, newError(CodeUploadIncomplete, errors.New("分片超出声明长度"))
	}
	if session.received+int64(len(data)) > media.UploadTrackLimit {
		return session.received, newError(CodeBrowserModeSizeExceeded, errors.New("轨道超过体积上限"))
	}

	handle, err := os.OpenFile(session.file, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return session.received, newError(CodeDownloadFailed, fmt.Errorf("打开中转文件失败: %w", err))
	}
	if _, err := handle.Write(data); err != nil {
		_ = handle.Close()
		if isDiskFullError(err) {
			return session.received, newError(CodeDiskFull, err)
		}
		return session.received, newError(CodeDownloadFailed, fmt.Errorf("写入中转分片失败: %w", err))
	}
	if err := handle.Close(); err != nil {
		return session.received, newError(CodeDownloadFailed, fmt.Errorf("关闭中转文件失败: %w", err))
	}

	session.received += int64(len(data))
	session.lastActive = time.Now()
	r.broadcastLocked(planID)
	return session.received, nil
}

// complete 校验并标记一条轨道上传完成（[04 §2.5] 的 `upload_incomplete`）。
func (r *uploadRegistry) complete(planID, track string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	session, ok := r.sessions[uploadKey{planID: planID, track: track}]
	if !ok {
		return newError(CodePlanStateChanged, errors.New("上传会话不存在"))
	}
	if session.aborted {
		return newError(CodeUploadAborted, nil)
	}
	if session.completed {
		return nil
	}

	// 一致性以**磁盘上的事实**为准：内存计数与文件长度不一致说明有写入丢失。
	size, err := uploadFileSize(session.file)
	if err != nil {
		return newError(CodeDownloadFailed, fmt.Errorf("读取中转文件失败: %w", err))
	}
	session.received = size
	if session.declaredBytes > 0 && size != session.declaredBytes {
		// 校验失败**保留临时文件**：扩展从 PUT 返回的 received 续传
		// （[04 §2.5] 的 complete 校验约定）。
		return newError(CodeUploadIncomplete, errors.New("上传字节数不完整"))
	}

	session.completed = true
	session.lastActive = time.Now()
	r.broadcastLocked(planID)
	return nil
}

// abort 标记一条轨道被浏览器侧中止（[05 §4.4.3] 的 upload_aborted）。
func (r *uploadRegistry) abort(planID, track string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	// 计划级标记必须先落：这条轨可能还没有会话，只标会话的话 [state] 永远等不到。
	r.abortedPlans[planID] = true
	session, ok := r.sessions[uploadKey{planID: planID, track: track}]
	if !ok {
		r.broadcastLocked(planID)
		return
	}
	session.aborted = true
	session.lastActive = time.Now()
	r.broadcastLocked(planID)
}

// release 清掉一个计划的全部会话与中转文件。
//
// 文件删除失败只记日志不报错：计划的结果已经定了，清理是尽力而为
// （[05 §1]：无法证明归属的文件永不删除——这里的归属由 planID 直接证明）。
func (r *uploadRegistry) release(planID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for key, session := range r.sessions {
		if key.planID != planID {
			continue
		}
		if err := os.Remove(session.file); err != nil && !os.IsNotExist(err) {
			slog.Warn("清理中转临时文件失败", "component", "service", "event", "upload_cleanup_failed",
				"plan_id", planID, "track", key.track, "err", err)
		}
		delete(r.sessions, key)
	}
	delete(r.abortedPlans, planID)
	r.broadcastLocked(planID)
}

// uploadablePlan 校验计划当前能不能接受中转（[04 §2.5]）。
//
// 只允许 queued / running：计划一旦有终态，会话就没有继续存在的理由
// （[04 §2.5] 的 `plan_state_changed`）。
func uploadablePlan(plan store.Plan) error {
	if plan.MediaKind != store.PlanMediaBrowser {
		return newError(CodePlanStateChanged, errors.New("计划不是浏览器下载模式"))
	}
	switch plan.Status {
	case store.PlanStatusQueued, store.PlanStatusRunning:
		return nil
	default:
		return newError(CodePlanStateChanged, errors.New("计划已结束"))
	}
}

// uploadTracksOf 从计划里取出需要等待的轨道。
//
// 落库的 stream_plan 是**投影**（[03 §2.1.1] 不含地址），对 P6 来说已经够用：
// 它只需要知道"要等哪几条轨道"。单轨计划没有 stream_plan 时等 `main`。
func uploadTracksOf(plan store.Plan) []StreamTrack {
	if tracks := decodeStreamPlan(plan.StreamPlan); len(tracks) > 0 {
		return tracks
	}
	return []StreamTrack{{Track: "main", Kind: "video"}}
}

// normalizeUploadTrack 把轨道名收敛到一个安全形状（[04 §2.5] 的 main/video/audio/subtitle）。
//
// 轨道名会拼进临时文件名，所以不接受任意字符串：只留字母、数字、连字符，
// 长度上限 32。非法名返回空串，由调用方报 `plan_state_changed`。
func normalizeUploadTrack(track string) string {
	trimmed := strings.TrimSpace(track)
	if trimmed == "" || len(trimmed) > 32 {
		return ""
	}
	for _, char := range trimmed {
		switch {
		case char >= 'a' && char <= 'z':
		case char >= '0' && char <= '9':
		case char == '-':
		default:
			return ""
		}
	}
	return trimmed
}

// uploadTrackKeys 给出每条轨道的**会话键与落盘名**（[04 §2.5]、[05 §4.4]）。
//
// 规则只有这一处，[uploadRegistry.state] 与 [toEngineTracks] 都按它算：
//  1. **基名**：字幕轨（[isSubtitleStreamTrack]：`Kind` 优先，缺失才回退轨道名）
//     恒为 `subtitle`；其余轨道在**只有一条轨**时恒为 `main`（[03 §2.1.1] 的单轨
//     形态，与 api 侧 `trackRole(kind, multi=false)` 一致），多条时沿用轨道名
//     [normalizeUploadTrack]，为空时用 `main`。
//  2. **编号**：基名按在 tracks 数组中的**出现顺序**编号——第 1 次出现就是基名
//     本身，第 n 次是 `基名 + n`（十进制、无分隔符：`subtitle2`、`video2`、
//     `audio2`……）。
//  3. **唯一**：返回值在一次调用内**两两不同**——已经发过的键不再复用。
//
// 为什么必须编号：会话键是 `planId + track`（[04 §2.5]），两条轨算出同一个键就是
// **静默交付错文件**——它们共用同一个会话与同一个落盘文件，[uploadRegistry.state]
// 会对同一个会话查两次、一条上传完就判 `done`，[toEngineTracks] 会让两条引擎轨
// 指向同一个 `.bin`。这是 docs/17-VERIFICATION.md 的 K45 同类隐患（K45 是"字幕与
// 音频撞键"，这里是"同类轨之间撞键"）。
//
// 两侧都必须以"这条轨是不是字幕"为准，**不得**各取各的字段：库里已有的旧计划
// 把字幕记成 `track = audio` + `kind = subtitle`，桌面端按轨道名算、扩展按 `role`
// 算时，两边会给同一条字幕算出两个不同的键——字幕会话永远查不到，计划在
// video+audio 到齐时就 done，音频字节被当字幕旁挂（docs/17-VERIFICATION.md 的 K45）。
//
// 扩展侧是同一份规则的镜像实现：`extension/js/eagle-bridge.js` 的
// `eagleBridgeTrackKeys`（两侧注释互相指认；那边未知 role 一律归 `video`，与
// api 侧 `streamKind` 同口径）。任何一侧都不得再假定轨道名只有
// main / video / audio / subtitle 四个取值。
//
// 返回值与 tracks 等长、按下标一一对应。
func uploadTrackKeys(tracks []StreamTrack) []string {
	keys := make([]string, len(tracks))
	// seen 记每个基名已出现几次（决定编号），used 记已经发出去的键（保证唯一）。
	seen := make(map[string]int, len(tracks))
	used := make(map[string]bool, len(tracks))
	for index, track := range tracks {
		base := "main"
		switch {
		case isSubtitleStreamTrack(track):
			base = "subtitle"
		case len(tracks) > 1:
			if name := normalizeUploadTrack(track.Track); name != "" {
				base = name
			}
		}
		order := seen[base] + 1
		key := base
		if order > 1 {
			key = base + strconv.Itoa(order)
		}
		// 轨道名本身可以带数字（`video2`），编号结果仍可能与后面的基名撞上：
		// 继续往后编号，直到这个键没被用过。
		for used[key] {
			order++
			key = base + strconv.Itoa(order)
		}
		seen[base] = order
		used[key] = true
		keys[index] = key
	}
	return keys
}

// isSubtitleStreamTrack 报告这条轨是不是字幕轨。
//
// 判据与引擎侧 `internal/media` 的 `isSubtitleTrack` 一致：`Kind` 存在时它是**权威**
// ——旧计划把字幕记成 `track = audio` + `kind = subtitle`，按名字判会把它们当音频
// 塞进合并；反过来 `kind = video` 的轨也绝不能因为名字像字幕就被判成字幕，否则本层
// 与引擎对同一条轨的判断会分叉。`Kind` 缺失（老数据 / 手写计划）才回退到轨道名，
// 因为扩展发的键就是 `subtitle`。
func isSubtitleStreamTrack(track StreamTrack) bool {
	kind := strings.TrimSpace(track.Kind)
	if kind != "" {
		return strings.EqualFold(kind, "subtitle")
	}
	return strings.EqualFold(normalizeUploadTrack(track.Track), "subtitle")
}

// uploadFileSize 返回中转文件的当前长度；文件不存在时返回 0。
func uploadFileSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	return info.Size(), nil
}

// isDiskFullError 判断写入错误是不是磁盘满（[05 §7] 的 disk_full）。
//
// 直接看 ENOSPC：Windows 上 Go 把 ERROR_DISK_FULL / ERROR_HANDLE_DISK_FULL
// 也映射到它，不必再写平台分支。
func isDiskFullError(err error) bool {
	return errors.Is(err, syscall.ENOSPC)
}
