//go:build windows

package diagnostics

import (
	"fmt"
	"syscall"
	"unsafe"
)

// GetDiskFreeSpaceExW：取指定目录所在卷的可用空间。
//
// 用 kernel32 而不是 shell API，理由与 [internal/platform] 一致：不需要 CGO
// （本机没有 C 编译器）。GetDiskFreeSpaceExW 的第一项出参正是"调用者可用的
// 空闲字节数"，直接对应界面上的"磁盘剩余"。
var procGetDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// diskFreeBytes 返回 path 所在卷对当前用户可用的空闲字节数。
func diskFreeBytes(path string) (int64, error) {
	pathPtr, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	var available, total, totalFree uint64
	ok, _, callErr := procGetDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(pathPtr)),
		uintptr(unsafe.Pointer(&available)),
		uintptr(unsafe.Pointer(&total)),
		uintptr(unsafe.Pointer(&totalFree)),
	)
	if ok == 0 {
		return 0, fmt.Errorf("读取磁盘可用空间失败: %w", callErr)
	}
	return int64(available), nil
}
