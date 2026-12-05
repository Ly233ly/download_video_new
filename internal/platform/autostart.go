package platform

import (
	"context"
	"errors"
	"strings"
)

// ErrAutostartUnsupported 表示当前平台没有实现开机自启（[04 §3.3.5] 的
// `autostart` 只在 Windows 上有意义：其他平台由启动器/用户自己管理）。
var ErrAutostartUnsupported = errors.New("当前平台不支持开机自启")

// Autostart 管理「登录系统后自动启动本程序」（[09 §3.5] 的启动项）。
//
// 只在服务层使用：界面拿到的 `autostart` 是**查询结果**，不是配置项——
// 用户可能在「任务管理器 → 启动」里手动关掉，所以每次读设置都要重新问系统，
// 不能把状态缓存在 `settings` 表里（否则界面会显示"开启"但实际没生效）。
type Autostart interface {
	// Enabled 报告当前是否已登记开机自启。
	Enabled(ctx context.Context) (bool, error)
	// Set 登记或撤销开机自启；重复调用同一个值必须幂等。
	Set(ctx context.Context, enabled bool) error
}

// autostartCommand 把可执行文件路径转成注册表 Run 键里可用的命令行。
//
// 必须加引号：程序目录在 `%LOCALAPPDATA%\Programs\...`，安装路径可能含空格
// （例如用户名带空格），裸路径会被 Windows 拆成多个参数、启动失败。
func autostartCommand(exe string) string {
	trimmed := strings.TrimSpace(exe)
	if trimmed == "" {
		return ""
	}
	return `"` + trimmed + `"`
}
