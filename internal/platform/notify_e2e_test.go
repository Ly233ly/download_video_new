//go:build windows

package platform

import (
	"os"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// TestNotifyE2E 是**真机**用例：会真的在这台机器上弹一条系统通知。
//
// 默认跳过（go test ./... 不该碰用户系统状态）；收尾验证时用
//
//	$env:LIUDI_NOTIFY_E2E='1'; go test -run TestNotify ./internal/platform/
//
// 它只写自己的 AUMID 注册表项（不碰用户的其它注册表），也不删——通知应用的
// 注册本来就该留在用户机器上。
func TestNotifyE2E(t *testing.T) {
	if os.Getenv("LIUDI_NOTIFY_E2E") != "1" {
		t.Skip("设置 LIUDI_NOTIFY_E2E=1 才跑真机通知用例")
	}

	dir, err := os.MkdirTemp("", "liudi-notify-*")
	if err != nil {
		t.Fatalf("创建临时目录失败: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	if err := Notify("留底下载器", "通知自检", dir); err != nil {
		t.Fatalf("Notify 失败: %v", err)
	}

	key, err := registry.OpenKey(registry.CURRENT_USER, notifyAUMIDKey, registry.QUERY_VALUE)
	if err != nil {
		t.Fatalf("打开通知应用注册表失败: %v", err)
	}
	defer func() { _ = key.Close() }()

	name, _, err := key.GetStringValue("DisplayName")
	if err != nil {
		t.Fatalf("读取 DisplayName 失败: %v", err)
	}
	if name != "留底下载器" {
		t.Errorf("DisplayName = %q，期望 %q", name, "留底下载器")
	}
}
