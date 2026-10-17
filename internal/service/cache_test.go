package service

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// 缓存管理的测试（[09 §3.4]、[05 §11]、B-405）。
//
// 全部在 `t.TempDir()` 里造目录（[12 §5.2] 的 T2：测试不得污染用户目录），
// 时间用注入时钟（T4），不依赖真实运行过下载。

// writeFile 造一个指定大小的文件（内容无关紧要，只要字节数确定）。
func writeFile(t *testing.T, path string, size int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), size), 0o644); err != nil {
		t.Fatalf("写入文件失败: %v", err)
	}
}

// isolateLocalAppData 把 `%LocalAppData%` 重定向到临时目录。
//
// 调试采集目录（`debug/`）与日志目录（`logs/`）都挂在数据目录下，缓存统计会真的
// 去扫；不重定向就会扫到用户真实数据（[12 §5.2] 的 T2：测试不得污染用户目录）。
func isolateLocalAppData(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("LocalAppData", root)
	return root
}

// cacheDirsOf 取当前设置下的缓存目录（与实现走同一条解析路径）。
func cacheDirsOf(t *testing.T, env *planTestEnv) platform.OutputDirs {
	t.Helper()
	dirs, err := env.svc.outputDirs(context.Background())
	if err != nil {
		t.Fatalf("outputDirs 失败: %v", err)
	}
	return dirs
}

// setRetention 直接写保留期设置（跳过补丁校验，测的是清理行为不是校验）。
//
// 写的是**库内形态**：整数键的 value 就是 JSON 数字（[03 §2.4] 的"一律 JSON 编码"）。
// 不能借 `Service.SetSetting`——它是**字符串**配置的写入器，会把 `7` 写成 `"7"`，
// 读回来被 `settingInt` 判成解码失败而回退默认值，那测到的就不是保留期了。
func setRetention(t *testing.T, env *planTestEnv, days int) {
	t.Helper()
	if err := env.db.SetSetting(context.Background(), settingCacheRetentionDays, itoa(days)); err != nil {
		t.Fatalf("写入保留期失败: %v", err)
	}
}

// itoa 是 strconv.Itoa 的薄包装，避免测试文件多一个 import。
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	digits := ""
	negative := value < 0
	if negative {
		value = -value
	}
	for value > 0 {
		digits = string(rune('0'+value%10)) + digits
		value /= 10
	}
	if negative {
		return "-" + digits
	}
	return digits
}

// TestCacheStatus_EmptyCacheIsZero：从没下载过时统计全为 0，且**不是错误**。
func TestCacheStatus_EmptyCacheIsZero(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)

	status, err := env.svc.CacheStatus(context.Background())
	if err != nil {
		t.Fatalf("CacheStatus 不应报错: %v", err)
	}
	if status.TempBytes != 0 || status.TempPlans != 0 || status.PreviewBytes != 0 || status.PreviewFiles != 0 ||
		status.DebugBytes != 0 || status.DebugFiles != 0 || status.LogBytes != 0 || status.LogFiles != 0 {
		t.Errorf("空缓存应全为 0，得到 %+v", status)
	}
	if status.RetentionDays != defaultCacheRetentionDays {
		t.Errorf("默认保留期应为 %d，得到 %d", defaultCacheRetentionDays, status.RetentionDays)
	}
}

// TestCacheStatus_CountsTempPreviewDebugAndLogs：四类各自统计。
//
// 日志口径 2026-10-17 调整：**含正在写的 `liudi.log`**（旧口径只报轮转文件，
// 用户会看到"旧日志 0 B"而磁盘上有日志）。调试采集只认 `capture-*.jsonl`。
func TestCacheStatus_CountsTempPreviewDebugAndLogs(t *testing.T) {
	isolateLocalAppData(t)

	env := newPlanTestEnv(t, nil)
	dirs := cacheDirsOf(t, env)

	writeFile(t, filepath.Join(dirs.Temp, "p_aaa", "seg.bin"), 100)
	writeFile(t, filepath.Join(dirs.Temp, "p_bbb", "nested", "seg.bin"), 50)
	writeFile(t, filepath.Join(dirs.Preview, "p_aaa.jpg"), 30)

	logDir, err := platform.LogDir()
	if err != nil {
		t.Fatalf("LogDir 失败: %v", err)
	}
	writeFile(t, filepath.Join(logDir, "liudi-20260101-000000.log"), 20)
	writeFile(t, filepath.Join(logDir, "liudi-20260102-000000.log"), 5)
	writeFile(t, filepath.Join(logDir, "liudi.log"), 999)

	debugDir, err := platform.DebugCaptureDir()
	if err != nil {
		t.Fatalf("DebugCaptureDir 失败: %v", err)
	}
	writeFile(t, filepath.Join(debugDir, "capture-20260101.jsonl"), 40)
	writeFile(t, filepath.Join(debugDir, "capture-20260101-02.jsonl"), 10)
	// 不是本包生成的名字：不统计（归属证明，[12 §9] 设计原则 2）。
	writeFile(t, filepath.Join(debugDir, "notes.jsonl"), 7)
	writeFile(t, filepath.Join(debugDir, "capture-x.txt"), 3)

	status, err := env.svc.CacheStatus(context.Background())
	if err != nil {
		t.Fatalf("CacheStatus 失败: %v", err)
	}
	if status.TempPlans != 2 || status.TempBytes != 150 {
		t.Errorf("临时统计 = %d 个 / %d 字节，期望 2 / 150", status.TempPlans, status.TempBytes)
	}
	if status.PreviewFiles != 1 || status.PreviewBytes != 30 {
		t.Errorf("预览统计 = %d 个 / %d 字节，期望 1 / 30", status.PreviewFiles, status.PreviewBytes)
	}
	if status.DebugFiles != 2 || status.DebugBytes != 50 {
		t.Errorf("调试采集统计 = %d 个 / %d 字节，期望 2 / 50", status.DebugFiles, status.DebugBytes)
	}
	if status.LogFiles != 3 || status.LogBytes != 1024 {
		t.Errorf("日志统计 = %d 个 / %d 字节，期望 3 / 1024（含活动日志）", status.LogFiles, status.LogBytes)
	}
}

// TestCacheClear_ManualRemovesCacheButNeverCompleted：B-405 的核心断言。
func TestCacheClear_ManualRemovesCacheButNeverCompleted(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)
	dirs := cacheDirsOf(t, env)

	writeFile(t, filepath.Join(dirs.Temp, "p_one", "seg.bin"), 64)
	writeFile(t, filepath.Join(dirs.Preview, "p_one.jpg"), 16)
	writeFile(t, filepath.Join(dirs.Completed, "成品.mp4"), 128)
	writeFile(t, filepath.Join(dirs.Completed, "子目录", "另一个.mp4"), 32)

	result, err := env.svc.CacheClear(context.Background(), CacheClearModeManual)
	if err != nil {
		t.Fatalf("CacheClear 失败: %v", err)
	}
	if result.Mode != CacheClearModeManual {
		t.Errorf("mode = %q", result.Mode)
	}
	if result.FreedBytes != 80 || result.RemovedFiles != 2 {
		t.Errorf("释放 = %d 字节 / %d 个文件，期望 80 / 2", result.FreedBytes, result.RemovedFiles)
	}
	if _, err := os.Stat(filepath.Join(dirs.Temp, "p_one")); !os.IsNotExist(err) {
		t.Errorf("临时目录未被清掉: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirs.Preview, "p_one.jpg")); !os.IsNotExist(err) {
		t.Errorf("预览图未被清掉: %v", err)
	}
	// B-405：`已完成` 一根手指都不碰，包括子目录里的文件。
	if _, err := os.Stat(filepath.Join(dirs.Completed, "成品.mp4")); err != nil {
		t.Errorf("已完成目录的文件被动了: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirs.Completed, "子目录", "另一个.mp4")); err != nil {
		t.Errorf("已完成子目录的文件被动了: %v", err)
	}
}

// TestCacheClear_AutoOnlyRemovesExpiredDropsWhenRetentionZero：保留期语义。
func TestCacheClear_AutoOnlyRemovesExpiredDropsWhenRetentionZero(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)
	dirs := cacheDirsOf(t, env)
	ctx := context.Background()

	oldDir := filepath.Join(dirs.Temp, "p_old")
	freshDir := filepath.Join(dirs.Temp, "p_fresh")
	writeFile(t, filepath.Join(oldDir, "seg.bin"), 40)
	writeFile(t, filepath.Join(freshDir, "seg.bin"), 40)

	// 把旧目录的时间戳推到 40 天前（时钟是注入的固定值）。
	old := env.clock.Now().AddDate(0, 0, -40)
	if err := os.Chtimes(oldDir, old, old); err != nil {
		t.Fatalf("Chtimes 失败: %v", err)
	}

	result, err := env.svc.CacheClear(ctx, CacheClearModeAuto)
	if err != nil {
		t.Fatalf("CacheClear(auto) 失败: %v", err)
	}
	if result.FreedBytes != 40 {
		t.Errorf("释放 = %d 字节，期望 40（只清过期的）", result.FreedBytes)
	}
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Errorf("超过保留期的临时目录应被清掉: %v", err)
	}
	if _, err := os.Stat(freshDir); err != nil {
		t.Errorf("未过期的临时目录不得被清掉: %v", err)
	}

	// 保留期 0 = 关闭自动清理：连过期的都不动。
	setRetention(t, env, 0)
	if err := os.MkdirAll(oldDir, 0o755); err != nil {
		t.Fatalf("重建目录失败: %v", err)
	}
	if err := os.Chtimes(oldDir, old, old); err != nil {
		t.Fatalf("Chtimes 失败: %v", err)
	}
	result, err = env.svc.CacheClear(ctx, CacheClearModeAuto)
	if err != nil {
		t.Fatalf("CacheClear(auto, 保留期 0) 失败: %v", err)
	}
	if result.FreedBytes != 0 || result.RemovedFiles != 0 {
		t.Errorf("保留期 0 时不得清理，得到 %+v", result)
	}
	if _, err := os.Stat(oldDir); err != nil {
		t.Errorf("保留期 0 时过期目录也必须保留: %v", err)
	}

	// 但手动清理不受保留期影响（[09 §3.4]）。
	result, err = env.svc.CacheClear(ctx, CacheClearModeManual)
	if err != nil {
		t.Fatalf("CacheClear(manual, 保留期 0) 失败: %v", err)
	}
	if result.RemovedFiles == 0 {
		t.Error("保留期 0 不应影响手动清理")
	}
}

// TestCacheClear_SkipsActivePlans：queued / running 计划的缓存不动，且计数上报。
func TestCacheClear_SkipsActivePlans(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)
	dirs := cacheDirsOf(t, env)
	ctx := context.Background()

	queued, err := env.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("PlanCreate 失败: %v", err)
	}
	runningReq := baseRequest()
	runningReq.URL = "https://cdn.example.com/another.mp4"
	running, err := env.svc.PlanCreate(ctx, runningReq)
	if err != nil {
		t.Fatalf("PlanCreate 失败: %v", err)
	}
	if err := env.db.MarkPlanRunning(ctx, running.ID, store.PlanPhaseDownloading, store.PlanMediaDirect); err != nil {
		t.Fatalf("MarkPlanRunning 失败: %v", err)
	}

	writeFile(t, filepath.Join(dirs.Temp, queued.ID, "seg.bin"), 10)
	writeFile(t, filepath.Join(dirs.Preview, queued.ID+".jpg"), 10)
	writeFile(t, filepath.Join(dirs.Temp, running.ID, "seg.bin"), 10)

	result, err := env.svc.CacheClear(ctx, CacheClearModeManual)
	if err != nil {
		t.Fatalf("CacheClear 失败: %v", err)
	}
	if result.SkippedActive != 3 {
		t.Errorf("跳过活动缓存 = %d，期望 3", result.SkippedActive)
	}
	if result.RemovedFiles != 0 || result.FreedBytes != 0 {
		t.Errorf("活动计划的缓存不得被删，得到 %+v", result)
	}
	for _, path := range []string{
		filepath.Join(dirs.Temp, queued.ID),
		filepath.Join(dirs.Preview, queued.ID+".jpg"),
		filepath.Join(dirs.Temp, running.ID),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("活动计划的缓存被删了: %s (%v)", path, err)
		}
	}
}

// TestCacheClear_ClearsPreviewPathInDB：删掉预览文件后记录里的路径必须一起空掉。
func TestCacheClear_ClearsPreviewPathInDB(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)
	dirs := cacheDirsOf(t, env)
	ctx := context.Background()

	planID := "p_preview"
	previewPath := filepath.Join(dirs.Preview, planID+".jpg")
	writeFile(t, previewPath, 8)
	if err := env.db.InsertPlan(ctx, store.Plan{
		ID: planID, SourceURL: "https://example.com/a.mp4", SourceTitle: "示例",
		MediaKind: store.PlanMediaDirect, OutputName: "示例",
		OutputContainer: store.PlanContainerMP4, MergeMode: store.PlanMergeSingle,
		Status: store.PlanStatusCanceled, Phase: store.PlanPhaseNone,
		PreviewPath: previewPath,
	}); err != nil {
		t.Fatalf("InsertPlan 失败: %v", err)
	}

	if _, err := env.svc.CacheClear(ctx, CacheClearModeManual); err != nil {
		t.Fatalf("CacheClear 失败: %v", err)
	}
	if _, err := os.Stat(previewPath); !os.IsNotExist(err) {
		t.Errorf("预览文件未被清掉: %v", err)
	}
	plan := env.planRow(t, planID)
	if plan.PreviewPath != "" {
		t.Errorf("预览路径未回写为 NULL，得到 %q", plan.PreviewPath)
	}
}

// TestClearPlanPreview_OnlyClearsMatchingPath：只有"记录正好指向这份文件"才清空。
//
// 这是"无法证明归属就不动"在数据库侧的落点：路径对不上说明这张图是别处生成的，
// 顺手抹掉会让界面丢掉一张仍然有效的预览。
func TestClearPlanPreview_OnlyClearsMatchingPath(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()

	planID := "p_keep"
	if err := env.db.InsertPlan(ctx, store.Plan{
		ID: planID, SourceURL: "https://example.com/a.mp4", SourceTitle: "示例",
		MediaKind: store.PlanMediaDirect, OutputName: "示例",
		OutputContainer: store.PlanContainerMP4, MergeMode: store.PlanMergeSingle,
		Status: store.PlanStatusCanceled, Phase: store.PlanPhaseNone,
		PreviewPath: `C:\somewhere\else.jpg`,
	}); err != nil {
		t.Fatalf("InsertPlan 失败: %v", err)
	}

	if err := env.db.ClearPlanPreview(ctx, planID, `C:\cache\other.jpg`); err != nil {
		t.Fatalf("ClearPlanPreview 失败: %v", err)
	}
	if got := env.planRow(t, planID).PreviewPath; got != `C:\somewhere\else.jpg` {
		t.Errorf("路径不匹配时不得清空，得到 %q", got)
	}

	if err := env.db.ClearPlanPreview(ctx, planID, `C:\somewhere\else.jpg`); err != nil {
		t.Fatalf("ClearPlanPreview 失败: %v", err)
	}
	if got := env.planRow(t, planID).PreviewPath; got != "" {
		t.Errorf("路径匹配时应清空，得到 %q", got)
	}
}

// TestCacheClear_CountsUnexpectedShapesAsFailed：不认的东西不删，但要如实计数。
func TestCacheClear_CountsUnexpectedShapesAsFailed(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)
	dirs := cacheDirsOf(t, env)

	stray := filepath.Join(dirs.Temp, "stray.bin")
	writeFile(t, stray, 4)
	subDir := filepath.Join(dirs.Preview, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	weird := filepath.Join(dirs.Preview, "not-a-plan.txt")
	writeFile(t, weird, 4)

	result, err := env.svc.CacheClear(context.Background(), CacheClearModeManual)
	if err != nil {
		t.Fatalf("CacheClear 失败: %v", err)
	}
	if result.Failed != 3 {
		t.Errorf("未处理条目 = %d，期望 3", result.Failed)
	}
	for _, path := range []string{stray, subDir, weird} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("形状不符的条目不得被删: %s (%v)", path, err)
		}
	}
}

// TestCacheClear_ManualRemovesDebugCapture：手动清理覆盖调试采集（2026-10-17 起）。
func TestCacheClear_ManualRemovesDebugCapture(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)

	debugDir, err := platform.DebugCaptureDir()
	if err != nil {
		t.Fatalf("DebugCaptureDir 失败: %v", err)
	}
	writeFile(t, filepath.Join(debugDir, "capture-20260101.jsonl"), 64)
	writeFile(t, filepath.Join(debugDir, "capture-20260102.jsonl"), 16)
	// 不是本包生成的名字：不删（归属证明）。
	keep := filepath.Join(debugDir, "notes.txt")
	writeFile(t, keep, 8)

	result, err := env.svc.CacheClear(context.Background(), CacheClearModeManual)
	if err != nil {
		t.Fatalf("CacheClear(manual) 失败: %v", err)
	}
	if result.FreedBytes != 80 || result.RemovedFiles != 2 {
		t.Errorf("释放 = %d 字节 / %d 个文件，期望 80 / 2", result.FreedBytes, result.RemovedFiles)
	}
	for _, name := range []string{"capture-20260101.jsonl", "capture-20260102.jsonl"} {
		if _, err := os.Stat(filepath.Join(debugDir, name)); !os.IsNotExist(err) {
			t.Errorf("%s 应被清掉: %v", name, err)
		}
	}
	if _, err := os.Stat(keep); err != nil {
		t.Errorf("非采集文件不得被删: %v", err)
	}
}

// TestCacheClear_AutoRemovesExpiredDebugCapture：按保留期清理调试采集（只删过期的）。
func TestCacheClear_AutoRemovesExpiredDebugCapture(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()

	debugDir, err := platform.DebugCaptureDir()
	if err != nil {
		t.Fatalf("DebugCaptureDir 失败: %v", err)
	}
	oldFile := filepath.Join(debugDir, "capture-20260101.jsonl")
	freshFile := filepath.Join(debugDir, "capture-20261017.jsonl")
	writeFile(t, oldFile, 40)
	writeFile(t, freshFile, 40)

	// 把旧文件时间戳推到 40 天前（默认保留期 3 天，注入时钟固定）。
	old := env.clock.Now().AddDate(0, 0, -40)
	if err := os.Chtimes(oldFile, old, old); err != nil {
		t.Fatalf("Chtimes 失败: %v", err)
	}

	result, err := env.svc.CacheClear(ctx, CacheClearModeAuto)
	if err != nil {
		t.Fatalf("CacheClear(auto) 失败: %v", err)
	}
	if result.FreedBytes != 40 {
		t.Errorf("释放 = %d 字节，期望 40（只清过期的）", result.FreedBytes)
	}
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Errorf("超过保留期的调试采集应被清掉: %v", err)
	}
	if _, err := os.Stat(freshFile); err != nil {
		t.Errorf("未过期的调试采集不得被清掉: %v", err)
	}
}

// TestCacheClear_RejectsUnknownMode：模式是输入，非法值必须被拒绝（不可重试）。
func TestCacheClear_RejectsUnknownMode(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)

	_, err := env.svc.CacheClear(context.Background(), "wipe")
	if err == nil {
		t.Fatal("非法模式应报错")
	}
	if code := CodeOf(err); code != CodeInvalidSetting {
		t.Errorf("错误码 = %q，期望 %q", code, CodeInvalidSetting)
	}
	if IsRetryableCode(CodeInvalidSetting) {
		t.Error("invalid_setting 不应可重试")
	}
}

// TestCacheClear_CancelledContextStopsEarly：取消后停手，已完成的删除照实上报。
func TestCacheClear_CancelledContextStopsEarly(t *testing.T) {
	isolateLocalAppData(t)
	env := newPlanTestEnv(t, nil)
	dirs := cacheDirsOf(t, env)

	writeFile(t, filepath.Join(dirs.Temp, "p_one", "seg.bin"), 8)
	writeFile(t, filepath.Join(dirs.Temp, "p_two", "seg.bin"), 8)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	// 取消的上下文：扫描阶段就会退出，不报错、不删东西。
	if _, err := env.svc.CacheClear(ctx, CacheClearModeManual); err != nil {
		// 允许返回错误（上下文已取消），但绝不能因为"部分完成"而 panic 或谎报。
		if CodeOf(err) == "" {
			t.Fatalf("错误应有稳定码: %v", err)
		}
	}
}

// TestIsLogFile：日志统计口径 2026-10-17 改为**含正在写的 `liudi.log`**。
func TestIsLogFile(t *testing.T) {
	cases := map[string]bool{
		"liudi-2026-10-02T10-00-00.000.log": true,
		"liudi.log":                         true,
		"media-download.log":                false,
		"liudi-notes.txt":                   false,
	}
	for name, want := range cases {
		if got := isLogFile(name); got != want {
			t.Errorf("isLogFile(%q) = %v，期望 %v", name, got, want)
		}
	}
}

// TestAutoCleanIntervalBounds：自动清理的间隔必须是有限正数（[12 §9] C1：等待有上界）。
func TestAutoCleanIntervalBounds(t *testing.T) {
	if defaultCacheAutoCleanInterval <= 0 || defaultCacheAutoCleanInterval > 24*time.Hour {
		t.Errorf("自动清理间隔不合理: %v", defaultCacheAutoCleanInterval)
	}
	if cacheAutoCleanFirstDelay < 0 || cacheAutoCleanFirstDelay > defaultCacheAutoCleanInterval {
		t.Errorf("首次清理延迟不合理: %v", cacheAutoCleanFirstDelay)
	}
}
