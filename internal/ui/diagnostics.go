package ui

import (
	"context"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// 诊断页的两个绑定方法（[04 §3.2]）。
//
// 本层只有转发：单飞、截断、脱敏、落盘全在 internal/diagnostics，错误码与文案在
// internal/service。绑定方法的第一个参数**不得**是 context.Context（[04 §3.1] 的 B5：
// Wails v2 会把它当成一个真实入参）。返回值不含绝对路径（[04 §3.3.9]）。

// DiagnosticsExport 导出诊断文件。
func (u *UI) DiagnosticsExport() (service.DiagnosticsExportResult, error) {
	return u.svc.DiagnosticsExport(context.Background())
}

// DiagnosticsOpenDir 打开导出目录（无参）。
func (u *UI) DiagnosticsOpenDir() error {
	return u.svc.DiagnosticsOpenDir(context.Background())
}
