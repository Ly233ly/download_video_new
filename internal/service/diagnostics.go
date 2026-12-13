package service

import (
	"context"
	"errors"
	"log/slog"

	"github.com/Ly233ly/download_video_new/internal/diagnostics"
)

// 诊断导出的服务方法（[09 §3.5]、[04 §3.2]）。
//
// 本层只做两件事：把"未装配"变成**明确错误**（[12 §3.3] 的不静默降级），
// 以及把底层失败统一成绑定层稳定码 diagnostics.CodeExportFailed
// （[12 §3.4]：不可重试、消息不含路径、不附带原始错误）。

// DiagnosticsExportResult 是 DiagnosticsExport 的返回类型（[04 §3.3.9]）。
//
// 别名而不是新结构：绑定方法的返回类型与 [diagnostics.ExportResult] 必须逐字段
// 一致，两处各写一份只会在改字段时漂移。
type DiagnosticsExportResult = diagnostics.ExportResult

// diagnosticsExportFailedText 是 [12 §3.4] / [09 §3.5] 规定的可恢复文案。
// 刻意不含路径、盘符与 URL：它会被原样显示在失败提示区。
const diagnosticsExportFailedText = "导出失败，请确认导出目录可写后重试"

// errDiagnosticsUnavailable 是"装配层没接诊断导出器"的内部原因。
var errDiagnosticsUnavailable = errors.New("诊断导出器未装配")

// DiagnosticsExport 生成并落盘一份诊断文件。
//
// 失败一律 diagnostics_export_failed：该错误**不可重试**（[12 §3.4]），
// 原始错误只留在 cause 里供日志使用，不进消息。
func (s *Service) DiagnosticsExport(ctx context.Context) (DiagnosticsExportResult, error) {
	if s.diagnostics == nil {
		return DiagnosticsExportResult{}, &Error{
			Code:    CodeInternal,
			Message: "诊断导出未接入",
			cause:   errDiagnosticsUnavailable,
		}
	}
	result, err := s.diagnostics.Export(ctx)
	if err != nil {
		// E1（[12 §3.3]）：不许吞错——记一条带 code 的 Error 日志。
		// 原始原因只进本地日志（[12 §4.3] 允许路径出现在本地日志），不进消息。
		cause := errors.Unwrap(err)
		if cause == nil {
			cause = err
		}
		slog.Error("诊断导出失败",
			"component", "diagnostics", "event", "export_failed",
			"code", diagnostics.CodeExportFailed, "err", cause)
		return DiagnosticsExportResult{}, &Error{
			Code:    diagnostics.CodeExportFailed,
			Message: diagnosticsExportFailedText,
			cause:   err,
		}
	}
	return result, nil
}

// DiagnosticsOpenDir 打开导出目录。
//
// 成功判据只有"进程是否成功启动"（[09 §3.5]）：explorer.exe 即使打开成功也常
// 返回非 0，那由 internal/platform 负责，本层不重复判断。
func (s *Service) DiagnosticsOpenDir(ctx context.Context) error {
	if s.diagnostics == nil {
		return &Error{
			Code:    CodeInternal,
			Message: "诊断导出未接入",
			cause:   errDiagnosticsUnavailable,
		}
	}
	if err := s.diagnostics.OpenDir(); err != nil {
		// 打开目录失败复用既有的打开类稳定码（[05 §7.3] 的 open_folder_unavailable），
		// 不为它发明第二个码。
		cause := errors.Unwrap(err)
		if cause == nil {
			cause = err
		}
		slog.Warn("打开导出目录失败",
			"component", "diagnostics", "event", "open_dir_failed",
			"code", CodeOpenFolderUnavailable, "err", cause)
		return newError(CodeOpenFolderUnavailable, err)
	}
	return nil
}
