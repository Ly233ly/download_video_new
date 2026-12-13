package service

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/diagnostics"
)

// 诊断导出的服务层语义（[12 §3.4]、[09 §3.5]）：未装配要明确报错，
// 失败一律稳定码 + 固定文案，成功原样透传。

type stubExporter struct {
	result  diagnostics.ExportResult
	err     error
	openErr error
	exports int
	opens   int
}

func (s *stubExporter) Export(context.Context) (diagnostics.ExportResult, error) {
	s.exports++
	return s.result, s.err
}

func (s *stubExporter) OpenDir() error {
	s.opens++
	return s.openErr
}

func TestDiagnosticsExport_NotWiredIsExplicit(t *testing.T) {
	svc := &Service{}
	_, err := svc.DiagnosticsExport(context.Background())
	if err == nil {
		t.Fatal("诊断导出器未装配时必须返回错误，不得静默成功")
	}
	if got := CodeOf(err); got != CodeInternal {
		t.Fatalf("错误码 = %q，期望 %q", got, CodeInternal)
	}
	if err := svc.DiagnosticsOpenDir(context.Background()); err == nil {
		t.Fatal("打开导出目录在未装配时也必须报错")
	}
}

func TestDiagnosticsExport_FailureUsesStableCode(t *testing.T) {
	cause := errors.New("失败原因 C:\\Users\\U\\secret\\path")
	stub := &stubExporter{err: cause}
	svc := &Service{diagnostics: stub}

	_, err := svc.DiagnosticsExport(context.Background())
	if err == nil {
		t.Fatal("底层失败必须向上返回错误")
	}
	if got := CodeOf(err); got != diagnostics.CodeExportFailed {
		t.Fatalf("错误码 = %q，期望 %q", got, diagnostics.CodeExportFailed)
	}
	var coded *Error
	if !errors.As(err, &coded) {
		t.Fatalf("错误类型 = %T，期望 *Error", err)
	}
	if coded.Message != diagnosticsExportFailedText {
		t.Fatalf("消息 = %q，期望固定文案 %q", coded.Message, diagnosticsExportFailedText)
	}
	if strings.ContainsAny(coded.Message, "/\\:") || strings.Contains(coded.Message, "http") {
		t.Fatalf("消息含路径或 URL: %q", coded.Message)
	}
	if !errors.Is(err, cause) {
		t.Fatal("原始原因必须保留在 cause 里（供日志使用）")
	}
	if stub.exports != 1 {
		t.Fatalf("导出调用 %d 次，期望 1 次（不得自动重试）", stub.exports)
	}
}

func TestDiagnosticsExport_SuccessPassesThrough(t *testing.T) {
	// 截断事实也必须**原样透传**（[04 §3.3.9]）：界面靠它呈现「已截断」与明细，
	// 服务层不得丢字段，也不得替后端编造结论。
	want := diagnostics.ExportResult{
		FileName:  "diagnostics-2.0.0-20261213-183005.json",
		CreatedAt: "2026-12-13T18:30:05+08:00",
		Bytes:     1024,
		Truncated: true,
		Truncations: []diagnostics.ExportTruncation{
			{Group: "logs", Bytes: 4096},
		},
	}
	stub := &stubExporter{result: want}
	svc := &Service{diagnostics: stub}

	got, err := svc.DiagnosticsExport(context.Background())
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	// 结果含切片字段，不能用 == 比较；DeepEqual 才是"逐字段一致"的正确判据。
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("结果 = %+v，期望 %+v", got, want)
	}
	if strings.ContainsAny(got.FileName, "/\\:") {
		t.Fatalf("返回值含路径: %q", got.FileName)
	}
}

func TestDiagnosticsOpenDir_ForwardsFailure(t *testing.T) {
	stub := &stubExporter{openErr: errors.New("启动失败")}
	svc := &Service{diagnostics: stub}
	err := svc.DiagnosticsOpenDir(context.Background())
	if err == nil {
		t.Fatal("打开目录失败必须返回错误")
	}
	if got := CodeOf(err); got != CodeOpenFolderUnavailable {
		t.Fatalf("错误码 = %q，期望 %q", got, CodeOpenFolderUnavailable)
	}
	if stub.opens != 1 {
		t.Fatalf("OpenDir 调用 %d 次，期望 1 次", stub.opens)
	}
}
