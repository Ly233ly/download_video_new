//go:build !windows

package platform

import "context"

// NewAutostart 在非 Windows 平台返回"不支持"的错误（调用方据此把界面项禁用）。
func NewAutostart() (Autostart, error) {
	return nil, ErrAutostartUnsupported
}

// unsupportedAutostart 让 `Enabled` 恒为 false、`Set` 明确报不支持，
// 而不是静默成功——静默成功会让用户以为开机自启已经生效。
type unsupportedAutostart struct{}

func (unsupportedAutostart) Enabled(context.Context) (bool, error) { return false, nil }

func (unsupportedAutostart) Set(context.Context, bool) error { return ErrAutostartUnsupported }
