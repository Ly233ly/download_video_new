package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/media"
	"github.com/Ly233ly/download_video_new/internal/platform"
)

// 浏览器中转（P6，[04 §2.5]、[05 §4.4]）的会话状态机测试。
//
// 全部走 Service 的公开方法（不经过 HTTP）：本层要验证的是准入规则、
// 偏移续传、完整性与上限。协议解析由 internal/api 的测试覆盖。

// newBrowserPlan 创建一个浏览器模式计划并返回它的 ID。
//
// 注意：`browser_download_mode` 是**全局设置**，写入后同一测试环境里
// 后续创建的计划都会是 browser。所以本文件每个用例都新建环境。
func newBrowserPlan(t *testing.T, env *planTestEnv) string {
	t.Helper()
	ctx := context.Background()
	if err := env.db.SetSetting(ctx, settingBrowserDownloadMode, "1"); err != nil {
		t.Fatalf("写入模式配置失败: %v", err)
	}
	view, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("PlanCreate 失败: %v", err)
	}
	return view.ID
}

// TestUpload_RejectsNonBrowserPlan：普通直链计划不接受中转（[04 §2.5]）。
func TestUpload_RejectsNonBrowserPlan(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	view, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("PlanCreate 失败: %v", err)
	}

	_, err = env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: view.ID, Track: "main", DeclaredBytes: 1})
	if err == nil {
		t.Fatal("直链计划的会话请求必须被拒")
	}
	if got := CodeOf(err); got != CodePlanStateChanged {
		t.Errorf("code = %q，期望 %q", got, CodePlanStateChanged)
	}
}

// TestUpload_Lifecycle：PUT → POST → DELETE 的完整状态机与落盘结果。
func TestUpload_Lifecycle(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	begin, err := env.svc.UploadBegin(ctx, UploadBeginRequest{
		PlanID:        planID,
		Track:         "main",
		DeclaredBytes: 8,
		ContentType:   "video/mp4",
		SourceURL:     "https://example.invalid/a.mp4",
	})
	if err != nil {
		t.Fatalf("UploadBegin 失败: %v", err)
	}
	if begin.Received != 0 {
		t.Errorf("新会话的 received = %d，期望 0", begin.Received)
	}
	if !strings.HasSuffix(begin.File, "main.bin") {
		t.Errorf("file = %q，期望以 main.bin 结尾", begin.File)
	}
	// 文件路径必须落在计划的临时目录里（[05 §1]：归属可证明才清理）。
	if !strings.Contains(begin.File, planID) {
		t.Errorf("file = %q，期望位于临时目录 %s 之下", begin.File, planID)
	}

	// 幂等续传：重复 PUT 不重置已接收字节（[04 §2.5]）。
	if _, err := env.svc.UploadChunk(ctx, UploadChunkRequest{
		PlanID: planID, Track: "main", Offset: 0, Data: []byte("abcd"),
	}); err != nil {
		t.Fatalf("第一个分片失败: %v", err)
	}
	resumed, err := env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: planID, Track: "main", DeclaredBytes: 8})
	if err != nil {
		t.Fatalf("重复 UploadBegin 失败: %v", err)
	}
	if resumed.Received != 4 {
		t.Errorf("续传的 received = %d，期望 4", resumed.Received)
	}

	chunk, err := env.svc.UploadChunk(ctx, UploadChunkRequest{
		PlanID: planID, Track: "main", Offset: 4, Data: []byte("efgh"),
	})
	if err != nil {
		t.Fatalf("第二个分片失败: %v", err)
	}
	if chunk.Received != 8 {
		t.Errorf("received = %d，期望 8", chunk.Received)
	}

	data, err := os.ReadFile(begin.File)
	if err != nil {
		t.Fatalf("读取中转文件失败: %v", err)
	}
	if string(data) != "abcdefgh" {
		t.Errorf("中转文件内容 = %q，期望 %q", data, "abcdefgh")
	}

	finish, err := env.svc.UploadFinish(ctx, UploadFinishRequest{PlanID: planID, Track: "main", State: "complete"})
	if err != nil {
		t.Fatalf("UploadFinish 失败: %v", err)
	}
	if !finish.OK {
		t.Error("finish.ok = false，期望 true")
	}
}

// TestUpload_OffsetMismatch：发错偏移时必须带回已接收字节（[04 §2.5]）。
//
// 这是断点续传的核心：扩展拿到 received 才能从正确位置继续，
// 而不是把整个文件重传一遍。
func TestUpload_OffsetMismatch(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	if _, err := env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: planID, Track: "video", DeclaredBytes: 16}); err != nil {
		t.Fatalf("UploadBegin 失败: %v", err)
	}
	if _, err := env.svc.UploadChunk(ctx, UploadChunkRequest{
		PlanID: planID, Track: "video", Offset: 0, Data: []byte("abcd"),
	}); err != nil {
		t.Fatalf("首片失败: %v", err)
	}

	_, err := env.svc.UploadChunk(ctx, UploadChunkRequest{
		PlanID: planID, Track: "video", Offset: 999, Data: []byte("x"),
	})
	if err == nil {
		t.Fatal("偏移错误的分片必须被拒")
	}
	if got := CodeOf(err); got != CodeUploadOffsetMismatch {
		t.Errorf("code = %q，期望 %q", got, CodeUploadOffsetMismatch)
	}
	var mismatch interface{ Received() int64 }
	if !errors.As(err, &mismatch) {
		t.Fatalf("错误必须实现 Received()：%v", err)
	}
	if mismatch.Received() != 4 {
		t.Errorf("received = %d，期望 4", mismatch.Received())
	}
}

// TestUpload_IncompleteOnFinish：字节没传完就 complete 必须报 upload_incomplete，
// 且**保留临时文件**（扩展要继续续传，[04 §2.5]）。
func TestUpload_IncompleteOnFinish(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	begin, err := env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: planID, Track: "main", DeclaredBytes: 8})
	if err != nil {
		t.Fatalf("UploadBegin 失败: %v", err)
	}
	if _, err := env.svc.UploadChunk(ctx, UploadChunkRequest{
		PlanID: planID, Track: "main", Offset: 0, Data: []byte("abcd"),
	}); err != nil {
		t.Fatalf("分片失败: %v", err)
	}

	_, err = env.svc.UploadFinish(ctx, UploadFinishRequest{PlanID: planID, Track: "main", State: "complete"})
	if err == nil {
		t.Fatal("字节不足时 complete 必须被拒")
	}
	if got := CodeOf(err); got != CodeUploadIncomplete {
		t.Errorf("code = %q，期望 %q", got, CodeUploadIncomplete)
	}
	if _, statErr := os.Stat(begin.File); statErr != nil {
		t.Errorf("校验失败后临时文件必须保留：%v", statErr)
	}
}

// TestUpload_RejectsOversizedTrack：单轨超 2 GiB 时**在写入前**拒绝（[03 §4.6]）。
func TestUpload_RejectsOversizedTrack(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	_, err := env.svc.UploadBegin(ctx, UploadBeginRequest{
		PlanID: planID, Track: "main", DeclaredBytes: media.UploadTrackLimit + 1,
	})
	if err == nil {
		t.Fatal("超过单轨上限的声明必须被拒")
	}
	if got := CodeOf(err); got != CodeBrowserModeSizeExceeded {
		t.Errorf("code = %q，期望 %q", got, CodeBrowserModeSizeExceeded)
	}
}

// TestUpload_RejectsOversizedPlan：多轨合计超 8 GiB 时拒绝（[03 §4.6]）。
//
// 单轨上限是 2 GiB，所以要用五条都声明 2 GiB 的轨道才会越过 8 GiB。
func TestUpload_RejectsOversizedPlan(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	for _, track := range []string{"video", "audio", "subtitle", "main"} {
		if _, err := env.svc.UploadBegin(ctx, UploadBeginRequest{
			PlanID: planID, Track: track, DeclaredBytes: media.UploadTrackLimit,
		}); err != nil {
			t.Fatalf("前四条轨道登记失败（%s）: %v", track, err)
		}
	}
	_, err := env.svc.UploadBegin(ctx, UploadBeginRequest{
		PlanID: planID, Track: "extra", DeclaredBytes: media.UploadTrackLimit,
	})
	if err == nil {
		t.Fatal("合计超过 8 GiB 的声明必须被拒")
	}
	if got := CodeOf(err); got != CodeBrowserModeSizeExceeded {
		t.Errorf("code = %q，期望 %q", got, CodeBrowserModeSizeExceeded)
	}
}

// TestUpload_InvalidTrackName：轨道名会被拼进文件名，非法名必须拒绝（[04 §2.5]）。
func TestUpload_InvalidTrackName(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	for _, track := range []string{"../escape", "Video", "a b", ""} {
		if _, err := env.svc.UploadBegin(ctx, UploadBeginRequest{
			PlanID: planID, Track: track, DeclaredBytes: 1,
		}); err == nil {
			t.Errorf("非法轨道名 %q 必须被拒", track)
		}
	}
}

// TestExecuteBrowserPlan_WaitsForUploadsAndRunsEngine：调度侧先等上传到齐，
// 再把盘上轨道交给引擎（[05 §4.4]）。
func TestExecuteBrowserPlan_WaitsForUploadsAndRunsEngine(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	plan, err := env.db.GetPlan(ctx, planID)
	if err != nil {
		t.Fatalf("GetPlan 失败: %v", err)
	}
	dirs := platform.OutputDirs{
		Root:      t.TempDir(),
		Temp:      t.TempDir(),
		Preview:   t.TempDir(),
		Completed: t.TempDir(),
	}

	requestCh := make(chan DownloadRequest, 1)
	env.runner.handler = func(_ context.Context, req DownloadRequest, _ func(DownloadProgress)) (DownloadResult, error) {
		requestCh <- req
		return DownloadResult{FinalPath: filepath.Join(dirs.Completed, "x.mp4"), DownloadedBytes: 8}, nil
	}

	resultCh := make(chan error, 1)
	go func() {
		_, runErr := env.svc.executeBrowserPlan(ctx, plan, dirs)
		resultCh <- runErr
	}()

	// 上传（在等待期间完成）。
	if _, err := env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: planID, Track: "main", DeclaredBytes: 8}); err != nil {
		t.Fatalf("UploadBegin 失败: %v", err)
	}
	if _, err := env.svc.UploadChunk(ctx, UploadChunkRequest{
		PlanID: planID, Track: "main", Offset: 0, Data: []byte("abcdefgh"),
	}); err != nil {
		t.Fatalf("分片失败: %v", err)
	}
	if _, err := env.svc.UploadFinish(ctx, UploadFinishRequest{PlanID: planID, Track: "main", State: "complete"}); err != nil {
		t.Fatalf("UploadFinish 失败: %v", err)
	}

	var engineRequest DownloadRequest
	select {
	case engineRequest = <-requestCh:
	case <-time.After(5 * time.Second):
		t.Fatal("上传到齐后引擎没有被调用")
	}

	if !engineRequest.BrowserMode {
		t.Error("引擎请求必须标记 BrowserMode（P6）")
	}
	if engineRequest.MediaKind != "browser" {
		t.Errorf("MediaKind = %q，期望 browser", engineRequest.MediaKind)
	}
	if len(engineRequest.StreamPlan) != 1 || engineRequest.StreamPlan[0].Track != "main" {
		t.Errorf("StreamPlan = %+v，期望单条 main 轨道", engineRequest.StreamPlan)
	}

	select {
	case runErr := <-resultCh:
		if runErr != nil {
			t.Fatalf("executeBrowserPlan 失败: %v", runErr)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("executeBrowserPlan 没有返回")
	}
}

// TestExecuteBrowserPlan_AbortEndsWithUploadAborted：浏览器侧中止时，
// 执行以 upload_aborted 结束（[05 §4.4.3]），且 P6 不重试。
func TestExecuteBrowserPlan_AbortEndsWithUploadAborted(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	plan, err := env.db.GetPlan(ctx, planID)
	if err != nil {
		t.Fatalf("GetPlan 失败: %v", err)
	}
	dirs := platform.OutputDirs{
		Root:      t.TempDir(),
		Temp:      t.TempDir(),
		Preview:   t.TempDir(),
		Completed: t.TempDir(),
	}

	resultCh := make(chan error, 1)
	go func() {
		_, runErr := env.svc.executeBrowserPlan(ctx, plan, dirs)
		resultCh <- runErr
	}()

	if _, err := env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: planID, Track: "main", DeclaredBytes: 8}); err != nil {
		t.Fatalf("UploadBegin 失败: %v", err)
	}
	if _, err := env.svc.UploadFinish(ctx, UploadFinishRequest{PlanID: planID, Track: "main", State: "aborted"}); err != nil {
		t.Fatalf("UploadFinish(aborted) 失败: %v", err)
	}

	select {
	case runErr := <-resultCh:
		if runErr == nil {
			t.Fatal("中止后 executeBrowserPlan 必须返回错误")
		}
		if got := CodeOf(runErr); got != CodeUploadAborted {
			t.Errorf("code = %q，期望 %q", got, CodeUploadAborted)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("executeBrowserPlan 没有返回")
	}
	if env.runner.callCount() != 0 {
		t.Error("中止后不得调用引擎（P6 不重试、无字节）")
	}
}
