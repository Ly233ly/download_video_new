//go:build windows

package platform

import "golang.org/x/sys/windows"

// knownDownloadDir 返回 Windows 已知文件夹（FOLDERID_Downloads）的真实路径。
//
// 用户可以在资源管理器的「下载 → 属性 → 位置」里把下载文件夹重定向到别的盘
// （真机实测：系统下载文件夹在 E:\Users\MSI\Downloads，而 %USERPROFILE% 在
// C:\Users\MSI）。因此不能再用 `%USERPROFILE%\Downloads` 硬拼路径，否则成品
// 会落进一个资源管理器里看不到、用户也找不到的目录。
//
// 用 KnownFolderPath（SHGetKnownFolderPath）而不是读注册表 Shell Folders：
// 前者由系统解析重定向规则，是微软推荐的唯一入口，且不需要 CGO
// （[CONTEXT §3.4]：本机没有 C 编译器）。
func knownDownloadDir() (string, error) {
	return windows.KnownFolderPath(windows.FOLDERID_Downloads, windows.KF_FLAG_DEFAULT)
}
