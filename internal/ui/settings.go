package ui

import (
	"context"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// 设置与缓存管理的绑定方法（[04 §3.3]：`SettingsGet` / `SettingsUpdate` /
// `CacheStatus` / `CacheClear`）。
//
// 与 `plans.go` 同一条边界规则（[01 §3]）：**本层只做参数校验与转发**。
// 取值域判定、保留期夹取、清理归属校验全部在 `internal/service`，
// 这里出现任何"判断设置值是否合理"的 if 都说明逻辑放错了层。

// SettingsGet 读取全部已知设置键（[04 §3.3.5]）。
//
// 它**不会因为单个键读不出来而失败**：库里某个键的 JSON 坏了就回退该键的默认值，
// 界面因此永远能打开设置页（[03 §2.4]：解码失败回退默认值，不得中断启动）。
func (u *UI) SettingsGet() (service.SettingsView, error) {
	return u.svc.Settings(context.Background())
}

// SettingsUpdate 应用设置补丁并返回保存后的完整设置（[04 §3.3.5]）。
//
// 补丁里未出现的键保持不变；取值越界或未知键返回 `invalid_setting`，
// 此时**一个键都不会写入**，界面留在当前页并保留输入。
func (u *UI) SettingsUpdate(patch service.SettingsPatch) (service.SettingsView, error) {
	return u.svc.SettingsUpdate(context.Background(), patch)
}

// CacheStatus 返回三类缓存的占用与当前保留期（[04 §3.3]、[09 §3.4]）。
func (u *UI) CacheStatus() (service.CacheStatus, error) {
	return u.svc.CacheStatus(context.Background())
}

// CacheClear 清理缓存：`manual` 清全部程序缓存，`auto` 只清超过保留期的部分。
//
// 保留期为 0 时 `auto` 什么也不做（[09 §3.4]：0 关闭自动清理，不影响手动清理）。
// 结果里的 `skippedActive` / `failed` 是**如实上报**，界面据此告诉用户
// "有多少没清"而不是笼统的"清理完成"。
func (u *UI) CacheClear(mode string) (service.CacheClearResult, error) {
	return u.svc.CacheClear(context.Background(), mode)
}
