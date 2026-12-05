package platform

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// captureLauncher 替换真实启动器，记录被调用的参数。
func captureLauncher(t *testing.T) *[]string {
	t.Helper()
	var calls []string
	original := openLauncher
	openLauncher = func(name string, args ...string) error {
		calls = append(calls, name+" "+strings.Join(args, " "))
		return nil
	}
	t.Cleanup(func() { openLauncher = original })
	return &calls
}

func TestOpenFolder_MissingPathDoesNotLaunch(t *testing.T) {
	calls := captureLauncher(t)
	missing := filepath.Join(t.TempDir(), "nope.mp4")

	if err := OpenFolder(missing); err == nil {
		t.Fatal("不存在的路径应当报错")
	}
	// 关键断言：**没有**去启动资源管理器。
	// explorer 对不存在的路径常返回成功，靠它发现"文件没了"是不可靠的。
	if len(*calls) != 0 {
		t.Fatalf("不存在的路径不应启动资源管理器，实际调用了 %v", *calls)
	}
}

func TestOpenFolder_EmptyPathDoesNotLaunch(t *testing.T) {
	calls := captureLauncher(t)
	if err := OpenFolder("   "); err == nil {
		t.Fatal("空路径应当报错")
	}
	if len(*calls) != 0 {
		t.Fatalf("空路径不应启动资源管理器，实际调用了 %v", *calls)
	}
}

func TestOpenFolder_DirectoryOpensItself(t *testing.T) {
	calls := captureLauncher(t)
	dir := t.TempDir()

	if err := OpenFolder(dir); err != nil {
		t.Fatalf("打开目录失败: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("应当只启动一次，实际 %d 次", len(*calls))
	}
	if !strings.HasPrefix((*calls)[0], explorerExe+" ") {
		t.Fatalf("应当用 %s 打开，实际 %q", explorerExe, (*calls)[0])
	}
	if !strings.Contains((*calls)[0], dir) {
		t.Fatalf("调用参数里应含目录路径，实际 %q", (*calls)[0])
	}
}

// 文件 → 打开它所在目录。**不用 `/select,`**：explorer 会按空格再切一次命令行，
// 而产物名带空格（`@作者 · 文案.mp4`），真机上会"点了没反应"。
func TestOpenFolder_FileOpensItsFolder(t *testing.T) {
	calls := captureLauncher(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "作者 · 视频 1.mp4")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}

	if err := OpenFolder(file); err != nil {
		t.Fatalf("打开所在文件夹失败: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("应当只启动一次，实际 %d 次", len(*calls))
	}
	call := (*calls)[0]
	if strings.Contains(call, "/select") {
		t.Fatalf("不应再用 /select（空格文件名会被 explorer 切碎），实际 %q", call)
	}
	if !strings.Contains(call, dir) {
		t.Fatalf("应当传文件所在目录，实际 %q", call)
	}
	if strings.Contains(call, dir+`\`+"作者") {
		t.Fatalf("不应把文件名拼进目录参数，实际 %q", call)
	}
}

func TestOpenFile_UsesDefaultHandler(t *testing.T) {
	calls := captureLauncher(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "作者 · 视频 1.mp4")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("准备文件失败: %v", err)
	}

	if err := OpenFile(file); err != nil {
		t.Fatalf("打开文件失败: %v", err)
	}
	if len(*calls) != 1 {
		t.Fatalf("应当只启动一次，实际 %d 次", len(*calls))
	}
	call := (*calls)[0]
	if !strings.HasPrefix(call, shellOpenExe+" "+shellOpenDLL+" ") {
		t.Fatalf("应当走默认程序处理器，实际 %q", call)
	}
	if !strings.Contains(call, file) {
		t.Fatalf("调用参数里应含文件绝对路径，实际 %q", call)
	}
}

func TestOpenFile_MissingDoesNotLaunch(t *testing.T) {
	calls := captureLauncher(t)
	if err := OpenFile(filepath.Join(t.TempDir(), "gone.mp4")); err == nil {
		t.Fatal("不存在的文件应当报错")
	}
	if len(*calls) != 0 {
		t.Fatalf("不存在的文件不应启动进程，实际 %v", *calls)
	}
}

// 启动器本身报错（例如进程创建失败）才是"真的没打开"；此时必须报错，
// 且错误消息不得露出路径（[12 §3.3] 的 E3）。
func TestOpenFolder_LauncherFailureIsReportedWithoutPath(t *testing.T) {
	original := openLauncher
	openLauncher = func(name string, args ...string) error {
		return errors.New("boom")
	}
	t.Cleanup(func() { openLauncher = original })

	dir := t.TempDir()
	err := OpenFolder(dir)
	if err == nil {
		t.Fatal("启动器报错时应当返回错误")
	}
	if !strings.Contains(err.Error(), "打开文件夹失败") {
		t.Fatalf("错误消息应是「打开文件夹失败」，实际 %q", err)
	}
	if strings.Contains(err.Error(), dir) {
		t.Fatalf("错误消息不应露出路径，实际 %q", err)
	}
}
