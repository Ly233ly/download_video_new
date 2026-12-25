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

// TestUpload_SubtitleTrackGetsItsOwnSession：字幕轨与音频轨**必须**是两条独立会话。
//
// 回归：中转会话键是 `planId + track`（[04 §2.5]），字幕轨曾经与音频轨共用
// `audio` 这个名字——两条会话撞成一条，字幕要么被音频覆盖、要么被当成
// "已复用的同一条轨"丢掉。
func TestUpload_SubtitleTrackGetsItsOwnSession(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()
	planID := newBrowserPlan(t, env)

	audio, err := env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: planID, Track: "audio", DeclaredBytes: 4})
	if err != nil {
		t.Fatalf("音频轨登记失败: %v", err)
	}
	subtitle, err := env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: planID, Track: "subtitle", DeclaredBytes: 3})
	if err != nil {
		t.Fatalf("字幕轨登记失败: %v", err)
	}
	if audio.File == subtitle.File {
		t.Fatalf("字幕与音频落到了同一个文件：%q", audio.File)
	}
	if !strings.HasSuffix(subtitle.File, "subtitle.bin") {
		t.Errorf("字幕轨文件 = %q，期望以 subtitle.bin 结尾", subtitle.File)
	}

	// 两条会话互不影响：写音频不改动字幕的已接收字节。
	if _, err := env.svc.UploadChunk(ctx, UploadChunkRequest{
		PlanID: planID, Track: "audio", Offset: 0, Data: []byte("abcd"),
	}); err != nil {
		t.Fatalf("音频分片失败: %v", err)
	}
	resumed, err := env.svc.UploadBegin(ctx, UploadBeginRequest{PlanID: planID, Track: "subtitle", DeclaredBytes: 3})
	if err != nil {
		t.Fatalf("字幕轨重复登记失败: %v", err)
	}
	if resumed.Received != 0 {
		t.Errorf("字幕轨 received = %d，期望 0（不得被音频轨的字节污染）", resumed.Received)
	}
}

// TestToEngineTracks_LegacySubtitlePlanStillRuns：库里已有的旧计划把字幕记成
// `track = audio` + `kind = subtitle`；会话键与落盘位置按 [uploadTrackKeys] 取
// ——**是不是字幕看 `Kind`**，所以旧计划的字幕轨拿到 `subtitle.bin`（不是
// `audio.bin`），引擎同样按 `Kind` 识别它是字幕轨（见 internal/media 的
// isSubtitleTrack）。
func TestToEngineTracks_LegacySubtitlePlanStillRuns(t *testing.T) {
	tracks := toEngineTracks(DownloadRequest{
		PlanID:      "p-legacy",
		BrowserMode: true,
		StreamPlan: []StreamTrack{
			{Track: "video", Kind: "video"},
			{Track: "audio", Kind: "audio"},
			{Track: "audio", Kind: "subtitle"},
		},
	}, `C:\temp`)

	if len(tracks) != 3 {
		t.Fatalf("引擎轨道数 = %d，期望 3", len(tracks))
	}
	if tracks[2].Kind != "subtitle" {
		t.Errorf("旧计划的字幕轨 Kind = %q，期望 subtitle（引擎按 Kind 识别）", tracks[2].Kind)
	}
	if !strings.HasSuffix(tracks[2].LocalPath, "subtitle.bin") {
		t.Errorf("旧计划字幕轨的落盘位置 = %q，期望以 subtitle.bin 结尾", tracks[2].LocalPath)
	}
}

// TestUpload_TwoSubtitleTracksGetDistinctSessions：两条字幕轨必须拿到**两个不同的
// 会话键与两个不同的落盘名**（`subtitle` / `subtitle2` → `subtitle.bin` /
// `subtitle2.bin`）。
//
// 回归：轨道键曾经只有 video / audio / subtitle 三个取值，第二条字幕与第一条撞成
// 同一个键——桌面端共用同一个 `subtitle.bin`（第一份字节被旁挂两次），扩展侧被
// `eagleBridgeUploadLoops` 短路成"已复用"、一个字节都不传。
func TestUpload_TwoSubtitleTracksGetDistinctSessions(t *testing.T) {
	tracks := []StreamTrack{
		{Track: "video", Kind: "video"},
		{Track: "audio", Kind: "audio"},
		{Track: "subtitle", Kind: "subtitle"},
		{Track: "subtitle", Kind: "subtitle"},
	}

	keys := uploadTrackKeys(tracks)
	want := []string{"video", "audio", "subtitle", "subtitle2"}
	if len(keys) != len(want) {
		t.Fatalf("轨道键数量 = %d，期望 %d", len(keys), len(want))
	}
	for index, expected := range want {
		if keys[index] != expected {
			t.Errorf("第 %d 条轨的键 = %q，期望 %q", index, keys[index], expected)
		}
	}

	engine := toEngineTracks(DownloadRequest{
		PlanID:      "p-two-subs",
		BrowserMode: true,
		StreamPlan:  tracks,
	}, `C:\temp`)
	if len(engine) != len(tracks) {
		t.Fatalf("引擎轨道数 = %d，期望 %d", len(engine), len(tracks))
	}
	if !strings.HasSuffix(engine[2].LocalPath, "subtitle.bin") {
		t.Errorf("第 1 条字幕轨落盘位置 = %q，期望以 subtitle.bin 结尾", engine[2].LocalPath)
	}
	if !strings.HasSuffix(engine[3].LocalPath, "subtitle2.bin") {
		t.Errorf("第 2 条字幕轨落盘位置 = %q，期望以 subtitle2.bin 结尾", engine[3].LocalPath)
	}

	// 会话层面：两条字幕必须是两条独立会话，只完成第一条时 state() 不得放行。
	const planID = "p-two-subs"
	registry := newUploadRegistry()
	dir := t.TempDir()
	files := make([]string, 0, len(keys))
	for _, key := range keys {
		file := media.UploadTrackPath(dir, planID, key)
		view, err := registry.begin(planID, key, 1, "", "", file)
		if err != nil {
			t.Fatalf("登记轨道 %q 失败: %v", key, err)
		}
		files = append(files, view.File)
		if _, err := registry.append(planID, key, 0, []byte("x")); err != nil {
			t.Fatalf("写入轨道 %q 失败: %v", key, err)
		}
	}
	if files[2] == files[3] {
		t.Fatalf("两条字幕轨落到了同一个文件：%q", files[2])
	}
	for _, key := range keys[:3] {
		if err := registry.complete(planID, key); err != nil {
			t.Fatalf("完成轨道 %q 失败: %v", key, err)
		}
	}
	if state := registry.state(planID, tracks); state.done {
		t.Fatal("第 2 条字幕轨尚未完成，state() 不得放行")
	}
	if err := registry.complete(planID, keys[3]); err != nil {
		t.Fatalf("完成第 2 条字幕轨失败: %v", err)
	}
	if state := registry.state(planID, tracks); !state.done {
		t.Fatal("全部轨道到齐后 state() 必须 done")
	}
}

// TestUploadTrackKeys_MirrorsExtensionRule：轨道键与扩展侧 `eagleBridgeTrackKeys`
// 是同一份规则——**基名 + 出现顺序编号**，且一次调用内**两两不同**。
//
// 回归（K45 同类）：同类轨（例如两条都归成 `video`）曾经共用同一个会话键与同一个
// 落盘文件——[uploadRegistry.state] 对同一个会话查两次、一条上传完就判 `done`，
// [toEngineTracks] 让两条引擎轨指向同一个 `.bin`：交付出去的是**错文件**且不报错。
//
// 用例的 `Track` 取值按 api 侧 `trackRole(streamKind(role), multi)` 的实际产物给：
// 单流 `main`，多流 `video` / `audio` / `subtitle`（未知 role 归 `video`）。
func TestUploadTrackKeys_MirrorsExtensionRule(t *testing.T) {
	cases := []struct {
		name   string
		tracks []StreamTrack
		want   []string
	}{
		{"单条视频", []StreamTrack{{Track: "main", Kind: "video"}}, []string{"main"}},
		{"单条音频恒为 main", []StreamTrack{{Track: "audio", Kind: "audio"}}, []string{"main"}},
		{"单条未知 kind 恒为 main", []StreamTrack{{Track: "video", Kind: "file"}}, []string{"main"}},
		{"单条字幕", []StreamTrack{{Track: "main", Kind: "subtitle"}}, []string{"subtitle"}},
		{
			"视频 + 音频",
			[]StreamTrack{{Track: "video", Kind: "video"}, {Track: "audio", Kind: "audio"}},
			[]string{"video", "audio"},
		},
		{
			"视频 + 音频 + 三条字幕",
			[]StreamTrack{
				{Track: "video", Kind: "video"},
				{Track: "audio", Kind: "audio"},
				{Track: "subtitle", Kind: "subtitle"},
				{Track: "subtitle", Kind: "subtitle"},
				{Track: "subtitle", Kind: "subtitle"},
			},
			[]string{"video", "audio", "subtitle", "subtitle2", "subtitle3"},
		},
		{
			"视频 + 字幕",
			[]StreamTrack{{Track: "video", Kind: "video"}, {Track: "subtitle", Kind: "subtitle"}},
			[]string{"video", "subtitle"},
		},
		{
			"两条视频（原撞键）",
			[]StreamTrack{{Track: "video", Kind: "video"}, {Track: "video", Kind: "video"}},
			[]string{"video", "video2"},
		},
		{
			"视频 + 音频 + 视频（原撞键）",
			[]StreamTrack{
				{Track: "video", Kind: "video"},
				{Track: "audio", Kind: "audio"},
				{Track: "video", Kind: "video"},
			},
			[]string{"video", "audio", "video2"},
		},
		{
			"两条音频（原撞键）",
			[]StreamTrack{{Track: "audio", Kind: "audio"}, {Track: "audio", Kind: "audio"}},
			[]string{"audio", "audio2"},
		},
		{
			"未知 kind 两条（api 归一成 video）",
			[]StreamTrack{{Track: "video", Kind: "image"}, {Track: "video", Kind: "image"}},
			[]string{"video", "video2"},
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			keys := uploadTrackKeys(testCase.tracks)
			if len(keys) != len(testCase.want) {
				t.Fatalf("轨道键数量 = %d，期望 %d（%v）", len(keys), len(testCase.want), keys)
			}
			for index, expected := range testCase.want {
				if keys[index] != expected {
					t.Errorf("第 %d 条轨的键 = %q，期望 %q", index, keys[index], expected)
				}
			}
			// 键必须两两不同：撞键 = 两条轨共用一个会话与一个落盘文件。
			seen := make(map[string]bool, len(keys))
			for index, key := range keys {
				if seen[key] {
					t.Fatalf("第 %d 条轨的键 %q 与前面的轨重复", index, key)
				}
				seen[key] = true
			}

			// P6 分支：每条引擎轨的落盘位置也必须各不相同。
			engine := toEngineTracks(DownloadRequest{
				PlanID:      "p-keys",
				BrowserMode: true,
				StreamPlan:  testCase.tracks,
			}, `C:\temp`)
			if len(engine) != len(testCase.tracks) {
				t.Fatalf("引擎轨道数 = %d，期望 %d", len(engine), len(testCase.tracks))
			}
			paths := make(map[string]bool, len(engine))
			for index, track := range engine {
				if strings.TrimSpace(track.LocalPath) == "" {
					t.Fatalf("第 %d 条引擎轨缺少落盘位置", index)
				}
				if paths[track.LocalPath] {
					t.Fatalf("第 %d 条引擎轨与前面的轨落到同一个文件：%q", index, track.LocalPath)
				}
				paths[track.LocalPath] = true
			}
		})
	}
}

// TestUpload_AbortWithoutSessionStillFailsPlan：扩展报告 aborted 的那条轨**还没有会话**
// 时，计划也必须立刻以 upload_aborted 结束（[05 §4.4.3]），而不是空等到会话超时。
//
// 回归：中止原本只标"已存在的会话"，于是预检超限（一个字节都没发）与地址随 Worker
// 回收丢失这两种情况都让桌面端干等 5 分钟，用户只看到一句"上传会话已超时"。
func TestUpload_AbortWithoutSessionStillFailsPlan(t *testing.T) {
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

	// 被中止的是**从未 PUT 过**的那条轨。
	if _, err := env.svc.UploadFinish(ctx, UploadFinishRequest{
		PlanID: planID, Track: "audio", State: "aborted", Reason: "媒体地址返回 403",
	}); err != nil {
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
		t.Fatal("扩展报告 aborted 后计划必须立刻结束，不能等会话超时")
	}
}

// TestUpload_LateAbortIsIgnored：计划不存在（或已结束）时才到的中止报告不得留下任何
// 标记——否则已结束的计划会永久占一个内存标记。
func TestUpload_LateAbortIsIgnored(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()

	if _, err := env.svc.UploadFinish(ctx, UploadFinishRequest{
		PlanID: "p-not-exist", Track: "main", State: "aborted", Reason: "迟到的报告",
	}); err != nil {
		t.Fatalf("迟到的中止报告不应报错: %v", err)
	}
	if env.svc.uploads.abortedPlans["p-not-exist"] {
		t.Error("不存在的计划不得留下中止标记")
	}
}

// TestSanitizeUploadReason：中止原因只进日志，写入前必须去掉地址、压掉换行并限长。
func TestSanitizeUploadReason(t *testing.T) {
	got := sanitizeUploadReason("媒体地址返回 403 https://cdn.example/a.mp4?sign=abc\n第二行")
	if strings.Contains(got, "http") || strings.Contains(got, "sign=abc") {
		t.Errorf("原因里不得留下地址或签名参数：%q", got)
	}
	if strings.Contains(got, "\n") {
		t.Errorf("原因里的换行必须压掉：%q", got)
	}
	if !strings.Contains(got, "403") {
		t.Errorf("必须保留可诊断的部分：%q", got)
	}
	long := sanitizeUploadReason(strings.Repeat("字", 500))
	if len([]rune(long)) > 200 {
		t.Errorf("原因长度 = %d，期望 ≤ 200", len([]rune(long)))
	}
}
