//go:build !windows

package platform

import "errors"

// errKnownFolderUnavailable 表示当前系统没有 Windows 已知文件夹 API。
var errKnownFolderUnavailable = errors.New("Windows 已知文件夹 API 不可用")

// knownDownloadDir 在非 Windows 上不可用：FOLDERID_Downloads 是 Windows 概念。
// 调用方（DefaultOutputRoot）会回退到 `%USERPROFILE%\Downloads`（见 output.go）。
func knownDownloadDir() (string, error) {
	return "", errKnownFolderUnavailable
}
