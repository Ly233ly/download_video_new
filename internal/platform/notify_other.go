//go:build !windows

package platform

import "errors"

// errNotifyUnsupported 表示当前平台没有原生的系统通知能力。
var errNotifyUnsupported = errors.New("系统通知仅在 Windows 上支持")

// sendNotification 是非 Windows 平台的实现。
//
// 明确报错而不是静默成功：调用方需要知道这条通知没有发出去，才能决定要不要
// 退回界面内的提示。导出的 Notify（见 notify.go）在非 Windows 上走到这里。
func sendNotification(title, message, folder string) error {
	return errNotifyUnsupported
}
