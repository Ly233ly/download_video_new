package platform

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// 打开文件与其所在文件夹（B-309：completed 的计划要能"打开所在文件夹"）。
//
// 用 explorer.exe / rundll32.exe 而不是 shell API：它们是 Windows 上不需要 CGO
// 的稳定入口（[CONTEXT §3.4]：本机没有 C 编译器）。
const (
	explorerExe = "explorer.exe"
	// 打开**文件**（默认程序）用 FileProtocolHandler：它不会像 `cmd /c start` 那样
	// 闪一个控制台窗口，也不吃 `start` 的"第一个带引号的参数是窗口标题"这套规则。
	shellOpenExe = "rundll32.exe"
	shellOpenDLL = "url.dll,FileProtocolHandler"
)

// openLauncher 负责真正启动进程，抽成变量以便测试替换：
// 单元测试不能弹出资源管理器窗口。
//
// 用 Start + Release 而不是 Run：**explorer.exe 即使成功打开窗口也经常返回
// 非 0 退出码**（真机实测：同一台机器上 `explorer.exe <dir>` 与
// `explorer.exe /select,<file>` 都成功弹出了窗口，退出码都是 1）。用 Run 会
// 把"已经打开成功"误判成失败——这是真机上"打开所在文件夹"出现红字
// "打开文件夹失败"的根因。
//
// Start 只负责创建进程：它报错才说明真的没打开；explorer.exe 是脱离式 GUI
// 进程，创建后不需要等它退出。Release 立即关闭句柄，因此既不需要 Wait，
// 也没有 [12 §9] C1 所禁止的无主 goroutine。
var openLauncher = func(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	if err := cmd.Start(); err != nil {
		return err
	}
	// Release 的返回值只影响句柄回收，不影响"是否已打开"，忽略即可。
	_ = cmd.Process.Release()
	return nil
}

// OpenFolder 在资源管理器里打开 path 所在的文件夹（B-309）。
//
// 只传**目录**，不用 `/select,<file>` 让资源管理器预选文件：explorer 会把
// `/select,` 后面的命令行按自己的规则再切一次，而本项目的产物名天然带空格与
// 「·」（`@作者 · 文案.mp4`），切碎后表现为"点了没反应"或"打开到别处"。
// 入口文案是「打开所在文件夹」，打开目录即可满足语义，没必要为一个预选行为
// 去赌 explorer 的命令行解析。
//
// **调用前自己校验路径存在**：explorer.exe 对不存在的路径常常也返回成功，
// 那会把"文件已被删除"变成"点了没反应"——B-403 要求这种情况下保留并如实报告，
// 而不是假装打开成功。
//
// 错误消息**不含路径**（[12 §3.3] 的 E3）。
func OpenFolder(path string) error {
	dir, err := folderOf(path)
	if err != nil {
		return err
	}
	if err := openLauncher(explorerExe, dir); err != nil {
		return fmt.Errorf("打开文件夹失败")
	}
	return nil
}

// OpenFile 用系统默认程序打开文件（[04 §2.3.2] 的 `target: "file"`）。
func OpenFile(path string) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return fmt.Errorf("没有可打开的文件")
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return fmt.Errorf("文件不存在或已被移动")
	}
	if info.IsDir() {
		return OpenFolder(trimmed)
	}
	absolute, err := filepath.Abs(trimmed)
	if err != nil {
		return fmt.Errorf("打开文件失败")
	}
	if err := openLauncher(shellOpenExe, shellOpenDLL, absolute); err != nil {
		return fmt.Errorf("打开文件失败")
	}
	return nil
}

// folderOf 返回 path 的绝对目录：目录本身，或文件所在目录。
func folderOf(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("没有可打开的路径")
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return "", fmt.Errorf("文件不存在或已被移动")
	}
	target := trimmed
	if !info.IsDir() {
		target = filepath.Dir(trimmed)
	}
	absolute, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("打开文件夹失败")
	}
	return absolute, nil
}
