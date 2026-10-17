package ui

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/service"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// testOutputRoot 是 newSettingsUI 写入 `output_dir` 的临时根目录。
//
// 默认输出根目录取本机 Windows 已知下载文件夹（可能被用户重定向到真实磁盘），
// 缓存用例会真的建目录、删文件，**绝不能**碰用户目录，所以这里显式覆盖
// `output_dir`（非空即覆盖默认值，[03 §2.4]）。
var testOutputRoot string

// resolveTestOutputDirs 按 newSettingsUI 重定向后的输出目录解析，
// 供缓存用例预置真实文件用。
func resolveTestOutputDirs() (platform.OutputDirs, error) {
	return platform.ResolveOutputDirs(testOutputRoot)
}

// 本文件钉住 Wails 绑定层的四个新方法（[04 §3.3.5]）：
// `SettingsGet` / `SettingsUpdate` / `CacheStatus` / `CacheClear`。
//
// 前端 `hasSettingsBindings()`（frontend/src/bindings/index.ts）要求这四个名字
// **同时存在**，少一个就整体退化成「桌面端未连接」——所以名字在这里被当成契约钉住，
// 改名必须同时改前端（[16 §3.1]）。

// newSettingsUI 装配绑定层，并把下载根目录与日志目录重定向到临时目录：
// 缓存统计会真的去扫目录，测试绝不能扫到用户真实的 `Downloads\留底下载器`。
func newSettingsUI(t *testing.T) *UI {
	t.Helper()

	root := t.TempDir()
	t.Setenv("USERPROFILE", root)
	t.Setenv("LocalAppData", filepath.Join(root, "AppData", "Local"))

	db, err := store.Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	svc, err := service.New(service.Deps{Store: db})
	if err != nil {
		t.Fatalf("service.New 失败: %v", err)
	}
	binding, err := New(svc)
	if err != nil {
		t.Fatalf("ui.New 失败: %v", err)
	}

	// 输出目录显式指向临时目录：默认根目录取系统下载文件夹（可能已被用户
	// 重定向到真实磁盘），而缓存用例会真的建目录、删文件，绝不能碰用户目录。
	// `output_dir` 非空即覆盖默认目录（[03 §2.4]）。
	outputRoot := filepath.Join(root, "输出")
	if _, err := binding.SettingsUpdate(service.SettingsPatch{OutputDir: &outputRoot}); err != nil {
		t.Fatalf("重定向输出目录失败: %v", err)
	}
	testOutputRoot = outputRoot
	return binding
}

// Wails 绑定的方法名就是前端 `window.go.ui.UI.<Name>` 的字面契约。
func TestUIBindings_ExposeSettingsMethods(t *testing.T) {
	binding := newSettingsUI(t)
	typ := reflect.TypeOf(binding)

	for _, tc := range []struct {
		name string
		in   int
		out  int
	}{
		// reflect 的方法集合把接收者算作第 0 个入参，所以"1 个参数"在这里是 2。
		// **入参不得包含 `context.Context`**：Wails v2 会把它当成一个真实入参生成
		// JS 绑定（实测 v2.16.0：`WithCtx(ctx, req)` → `WithCtx(arg1, arg2)`），
		// 前端按"只有业务参数"调用就会报 `received 1 arguments ... expected 2`。
		{"SettingsGet", 1, 2},
		{"SettingsUpdate", 2, 2},
		{"CacheStatus", 1, 2},
		{"CacheClear", 2, 2},
		{"AppStatus", 1, 2},
	} {
		method, ok := typ.MethodByName(tc.name)
		if !ok {
			t.Errorf("绑定层缺少方法 %s（前端按名字调用）", tc.name)
			continue
		}
		if method.Type.NumIn() != tc.in {
			t.Errorf("%s 入参个数 = %d，期望 %d（不含 context，含接收者）", tc.name, method.Type.NumIn(), tc.in)
		}
		if method.Type.NumOut() != tc.out {
			t.Errorf("%s 出参个数 = %d，期望 %d（值 + error）", tc.name, method.Type.NumOut(), tc.out)
		}
	}
}

// 没有持久值时返回默认设置，且**不报错**（[03 §2.4]：读失败不得挡住设置页）。
func TestSettingsGet_Defaults(t *testing.T) {
	binding := newSettingsUI(t)

	view, err := binding.SettingsGet()
	if err != nil {
		t.Fatalf("SettingsGet 不应报错: %v", err)
	}
	if view.Theme != service.ThemeLight || view.ProxyMode != service.ProxyModeAuto {
		t.Errorf("默认主题/代理模式不对: %+v", view)
	}
	if view.CacheRetentionDays != 3 {
		t.Errorf("cacheRetentionDays = %d，期望 3", view.CacheRetentionDays)
	}
}

// 绑定层只做转发：写入走 Service 的校验，读回来的是权威值。
func TestSettingsUpdate_RoundTrip(t *testing.T) {
	binding := newSettingsUI(t)

	dark := service.ThemeDark
	days := 7
	view, err := binding.SettingsUpdate(service.SettingsPatch{Theme: &dark, CacheRetentionDays: &days})
	if err != nil {
		t.Fatalf("SettingsUpdate 失败: %v", err)
	}
	if view.Theme != service.ThemeDark || view.CacheRetentionDays != 7 {
		t.Fatalf("写入结果不对: %+v", view)
	}

	reloaded, err := binding.SettingsGet()
	if err != nil {
		t.Fatalf("SettingsGet 失败: %v", err)
	}
	if reloaded.Theme != service.ThemeDark || reloaded.CacheRetentionDays != 7 {
		t.Errorf("重新读取 = %+v，期望与写入一致", reloaded)
	}
}

// 非法取值属于输入错误：直接拒绝，不写库（[12 §3.2]，HTTP 侧映射 400）。
func TestSettingsUpdate_RejectsInvalidValue(t *testing.T) {
	binding := newSettingsUI(t)

	bad := "neon"
	if _, err := binding.SettingsUpdate(service.SettingsPatch{Theme: &bad}); err == nil {
		t.Fatal("未知主题取值应当被拒绝")
	}
	view, err := binding.SettingsGet()
	if err != nil {
		t.Fatalf("SettingsGet 失败: %v", err)
	}
	if view.Theme != service.ThemeLight {
		t.Errorf("被拒绝的写入不应落库，theme = %q", view.Theme)
	}
}

// 空补丁不是错误：前端"什么都没改"时会提交 `{}`。
func TestSettingsUpdate_EmptyPatchIsAccepted(t *testing.T) {
	binding := newSettingsUI(t)

	view, err := binding.SettingsUpdate(service.SettingsPatch{})
	if err != nil {
		t.Fatalf("空补丁不应报错: %v", err)
	}
	if view.CacheRetentionDays != 3 {
		t.Errorf("cacheRetentionDays = %d，期望 3", view.CacheRetentionDays)
	}
}

// 空缓存统计全 0，但保留期照常给出（界面要显示"当前保留期"）。
func TestCacheStatus_EmptyCacheIsZero(t *testing.T) {
	binding := newSettingsUI(t)

	status, err := binding.CacheStatus()
	if err != nil {
		t.Fatalf("CacheStatus 不应报错: %v", err)
	}
	if status.TempBytes != 0 || status.TempPlans != 0 || status.PreviewBytes != 0 || status.PreviewFiles != 0 ||
		status.DebugBytes != 0 || status.DebugFiles != 0 {
		t.Errorf("空缓存应当全 0: %+v", status)
	}
	if status.RetentionDays != 3 {
		t.Errorf("retentionDays = %d，期望 3", status.RetentionDays)
	}
}

// 手动清理与保留期无关：保留期 0（关闭自动清理）时手动清理照样工作。
func TestCacheClear_ManualWorksWithRetentionZero(t *testing.T) {
	binding := newSettingsUI(t)

	zero := 0
	if _, err := binding.SettingsUpdate(service.SettingsPatch{CacheRetentionDays: &zero}); err != nil {
		t.Fatalf("保留期 0 应当被接受: %v", err)
	}

	result, err := binding.CacheClear(service.CacheClearModeManual)
	if err != nil {
		t.Fatalf("手动清理不应报错: %v", err)
	}
	if result.Mode != service.CacheClearModeManual {
		t.Errorf("mode = %q，期望 %q", result.Mode, service.CacheClearModeManual)
	}
}

// 未知清理模式是输入错误：拒绝并如实报错（不静默当成手动清理）。
func TestCacheClear_RejectsUnknownMode(t *testing.T) {
	binding := newSettingsUI(t)

	if _, err := binding.CacheClear("turbo"); err == nil {
		t.Fatal("未知清理模式应当被拒绝")
	}
}

// 真实文件确实会被算进缓存统计与清理结果里（绑定层不改变 Service 的语义）。
func TestCacheClear_CountsRealTempFiles(t *testing.T) {
	binding := newSettingsUI(t)

	dirs, err := resolveTestOutputDirs()
	if err != nil {
		t.Fatalf("解析输出目录失败: %v", err)
	}
	planDir := filepath.Join(dirs.Temp, "p_ui_cache")
	if err := os.MkdirAll(planDir, 0o755); err != nil {
		t.Fatalf("建临时计划目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(planDir, "direct.bin"), make([]byte, 2048), 0o644); err != nil {
		t.Fatalf("写临时文件失败: %v", err)
	}

	status, err := binding.CacheStatus()
	if err != nil {
		t.Fatalf("CacheStatus 失败: %v", err)
	}
	if status.TempBytes != 2048 || status.TempPlans != 1 {
		t.Fatalf("缓存统计 = %+v，期望 2048 字节 / 1 个计划", status)
	}

	result, err := binding.CacheClear(service.CacheClearModeManual)
	if err != nil {
		t.Fatalf("CacheClear 失败: %v", err)
	}
	if result.RemovedFiles != 1 || result.FreedBytes != 2048 {
		t.Errorf("清理结果 = %+v，期望删除 1 个文件 / 2048 字节", result)
	}
	if _, err := os.Stat(planDir); !os.IsNotExist(err) {
		t.Errorf("计划临时目录应当已被删除，stat 错误 = %v", err)
	}
}

// 清理**绝不**碰「已完成」（B-405）。
func TestCacheClear_NeverTouchesCompleted(t *testing.T) {
	binding := newSettingsUI(t)

	dirs, err := resolveTestOutputDirs()
	if err != nil {
		t.Fatalf("解析输出目录失败: %v", err)
	}
	if err := os.MkdirAll(dirs.Completed, 0o755); err != nil {
		t.Fatalf("建已完成目录失败: %v", err)
	}
	keep := filepath.Join(dirs.Completed, "留底样本.mp4")
	if err := os.WriteFile(keep, make([]byte, 512), 0o644); err != nil {
		t.Fatalf("写已完成文件失败: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dirs.Temp, "p_ui_stale"), 0o755); err != nil {
		t.Fatalf("建临时目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirs.Temp, "p_ui_stale", "a.bin"), make([]byte, 16), 0o644); err != nil {
		t.Fatalf("写临时文件失败: %v", err)
	}

	if _, err := binding.CacheClear(service.CacheClearModeManual); err != nil {
		t.Fatalf("CacheClear 失败: %v", err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("「已完成」里的文件被动了（B-405）: %v", err)
	}
}

// 绑定层不得把绝对路径之类的内部信息塞进错误消息（[05 §7.4]）。
func TestSettingsUpdate_ErrorDoesNotLeakPaths(t *testing.T) {
	binding := newSettingsUI(t)

	relative := `relative\dir`
	_, err := binding.SettingsUpdate(service.SettingsPatch{OutputDir: &relative})
	if err == nil {
		t.Fatal("相对路径应当被拒绝")
	}
	if strings.Contains(err.Error(), "relative") {
		t.Errorf("错误消息不应回显用户输入: %q", err.Error())
	}
}
