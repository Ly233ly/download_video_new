package service

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// 自启是**系统状态**而不是库里的键（[09 §3.5]）：本组用例钉住三件事——
//  1. 读设置时现场问系统，不缓存（用户在任务管理器里手动关掉要能立刻反映）；
//  2. 补丁只写注册表，`settings` 表里不出现 `autostart` 键；
//  3. 注册表写入失败时返回 `autostart_unavailable`，且**同一补丁里的其他键也不写**
//     （与设置页"要么全生效、要么一个键都不写"的语义一致）。

// fakeAutostart 是 platform.Autostart 的测试替身。
type fakeAutostart struct {
	enabled bool
	fail    error
	calls   int
}

func (f *fakeAutostart) Enabled(context.Context) (bool, error) {
	f.calls++
	return f.enabled, nil
}

func (f *fakeAutostart) Set(_ context.Context, enabled bool) error {
	if f.fail != nil {
		return f.fail
	}
	f.enabled = enabled
	return nil
}

// newSettingsServiceWithAutostart 装配带自启替身的 Service。
func newSettingsServiceWithAutostart(t *testing.T, fake *fakeAutostart) *Service {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	svc, err := New(Deps{Store: db, Autostart: fake})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	return svc
}

func TestSettings_AutostartReflectsSystem(t *testing.T) {
	ctx := context.Background()

	fake := &fakeAutostart{enabled: true}
	svc := newSettingsServiceWithAutostart(t, fake)
	view, err := svc.Settings(ctx)
	if err != nil {
		t.Fatalf("Settings 失败: %v", err)
	}
	if !view.Autostart {
		t.Error("系统里已登记自启时，Settings 必须报告 true")
	}
	if fake.calls == 0 {
		t.Error("Settings 必须现场查询系统，不能缓存")
	}

	// 用户在别处关掉自启：下一次读设置要立刻变成 false（不缓存）。
	fake.enabled = false
	view, err = svc.Settings(ctx)
	if err != nil {
		t.Fatalf("Settings 失败: %v", err)
	}
	if view.Autostart {
		t.Error("系统里没有自启项时，Settings 必须报告 false")
	}
}

func TestSettingsUpdate_AutostartWritesSystemNotDB(t *testing.T) {
	ctx := context.Background()
	fake := &fakeAutostart{}
	svc := newSettingsServiceWithAutostart(t, fake)

	enabled := true
	view, err := svc.SettingsUpdate(ctx, SettingsPatch{Autostart: &enabled})
	if err != nil {
		t.Fatalf("SettingsUpdate 失败: %v", err)
	}
	if !fake.enabled {
		t.Error("补丁 autostart=true 必须写进系统")
	}
	if !view.Autostart {
		t.Error("返回的视图必须反映保存后的系统状态")
	}

	all, err := svc.store.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings 失败: %v", err)
	}
	if _, ok := all["autostart"]; ok {
		t.Error("autostart 不得落 settings 表：它是系统状态，不是配置项")
	}

	disabled := false
	if _, err := svc.SettingsUpdate(ctx, SettingsPatch{Autostart: &disabled}); err != nil {
		t.Fatalf("关闭自启失败: %v", err)
	}
	if fake.enabled {
		t.Error("补丁 autostart=false 必须撤销系统登记")
	}
}

func TestSettingsUpdate_AutostartFailureIsCodedAndWritesNothing(t *testing.T) {
	ctx := context.Background()
	fake := &fakeAutostart{fail: errors.New("注册表被拒绝")}
	svc := newSettingsServiceWithAutostart(t, fake)

	enabled := true
	theme := ThemeDark
	_, err := svc.SettingsUpdate(ctx, SettingsPatch{Autostart: &enabled, Theme: &theme})
	if err == nil {
		t.Fatal("注册表写入失败时必须返回错误")
	}
	var coded *Error
	if !errors.As(err, &coded) {
		t.Fatalf("错误必须是带码的 *Error，实际 %T", err)
	}
	if coded.Code != CodeAutostartUnavailable {
		t.Errorf("错误码 = %q，期望 %q", coded.Code, CodeAutostartUnavailable)
	}

	// 自启失败时，同一补丁里的主题也不能被写进去（要么全生效、要么一个键都不写）。
	view, err := svc.Settings(ctx)
	if err != nil {
		t.Fatalf("Settings 失败: %v", err)
	}
	if view.Theme == ThemeDark {
		t.Error("自启失败时不得顺手把 theme 写进库")
	}
}
