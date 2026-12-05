//go:build windows

package platform

import (
	"context"
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// TestAutostartRegistryRoundTrip 是**真机**用例：会真的读写 HKCU 的 Run 键。
//
// 默认跳过（`go test ./...` 不碰用户系统状态）；收尾验证时用
//
//	$env:LIUDI_AUTOSTART_E2E='1'; go test -run TestAutostartRegistryRoundTrip ./internal/platform/
//
// 安全前提：如果系统里**已有**自启项（用户手动开过），直接跳过——用例不覆盖用户的真实配置。
// 中途失败时用 defer 删除自己写的值，保证不留残项。
func TestAutostartRegistryRoundTrip(t *testing.T) {
	if os.Getenv("LIUDI_AUTOSTART_E2E") != "1" {
		t.Skip("设置 LIUDI_AUTOSTART_E2E=1 才跑真机自启用例")
	}
	ctx := context.Background()
	impl, err := NewAutostart()
	if err != nil {
		t.Fatalf("NewAutostart 失败: %v", err)
	}

	enabled, err := impl.Enabled(ctx)
	if err != nil {
		t.Fatalf("Enabled 失败: %v", err)
	}
	if enabled {
		t.Skip("系统里已有自启项，跳过以免覆盖用户配置")
	}

	defer func() {
		// 无论断言成败都把自己写的值删掉。
		if err := impl.Set(ctx, false); err != nil {
			t.Errorf("清理自启项失败: %v", err)
		}
	}()

	if err := impl.Set(ctx, true); err != nil {
		t.Fatalf("Set(true) 失败: %v", err)
	}
	enabled, err = impl.Enabled(ctx)
	if err != nil {
		t.Fatalf("Enabled 失败: %v", err)
	}
	if !enabled {
		t.Error("Set(true) 之后 Enabled 必须为 true")
	}

	key, err := registry.OpenKey(registry.CURRENT_USER, autostartRunKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("打开 Run 键失败: %v", err)
	}
	defer func() { _ = key.Close() }()
	value, _, err := key.GetStringValue(autostartValueName)
	if err != nil {
		t.Fatalf("读取自启项失败: %v", err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("读取测试程序路径失败: %v", err)
	}
	if want := autostartCommand(exe); value != want {
		t.Errorf("注册表值 = %q，期望 %q（必须是带引号的绝对路径）", value, want)
	}

	if err := impl.Set(ctx, false); err != nil {
		t.Fatalf("Set(false) 失败: %v", err)
	}
	enabled, err = impl.Enabled(ctx)
	if err != nil {
		t.Fatalf("Enabled 失败: %v", err)
	}
	if enabled {
		t.Error("Set(false) 之后 Enabled 必须为 false")
	}
}
