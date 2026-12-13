//go:build !windows

package diagnostics

import "errors"

// errDiskFreeUnavailable 表示当前平台没有实现磁盘剩余空间读取。
var errDiskFreeUnavailable = errors.New("当前平台不支持读取磁盘剩余空间")

// diskFreeBytes 在非 Windows 上明确失败：界面与导出据此写"未接入"，
// 不用 0 冒充"磁盘已满"。
func diskFreeBytes(string) (int64, error) { return 0, errDiskFreeUnavailable }
