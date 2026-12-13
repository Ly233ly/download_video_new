package ui

import (
	"context"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// 媒体与站点组的两个绑定方法（[04 §3.2]）。
//
// 本层只有转发：single-flight 在 internal/service，返回类型见 [04 §3.3]。
// 绑定方法的第一个参数**不得**是 context.Context（[04 §3.1] 的 B5）。

// MediaHealth 返回媒体工具与取字节路径的现场（**不含路径与代理地址**）。
func (u *UI) MediaHealth() (service.MediaHealthView, error) {
	return u.svc.MediaHealth(context.Background())
}

// SitesList 返回站点适配器的核对投影（**不含声明文件路径**）。
func (u *UI) SitesList() ([]service.SiteRuleView, error) {
	return u.svc.SitesList(context.Background())
}
