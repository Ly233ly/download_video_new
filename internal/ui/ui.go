// Package ui 是 Wails 绑定层（[01 §3]）：**只做参数校验与转发**，
// 业务规则一律在 internal/service（[04 §1.2] 的 G5、[01 §9] 的 N9）。
//
// 绑定方法的路径是 `window.go.ui.UI.<Method>`，前端的唯一调用点是
// `frontend/src/bindings/index.ts`（[16 §3.1] 的 S1）。
package ui

import (
	"context"
	"errors"
	"fmt"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// 主题取值（[09 §4.3]：浅色、深色）。
//
// 这里是**别名**，取值域与默认值的唯一出处是 internal/service（[03 §2.4] 是设置的
// 权威定义处，[12 §2] 的一处事实一处定义）：本包只在自己的注入与绑定方法里引用它们，
// 不再写第二份字面量。
const (
	ThemeLight   = service.ThemeLight
	ThemeDark    = service.ThemeDark
	ThemeDefault = service.ThemeDefault
)

// ThemeSettingKey 是主题在 settings 表里的键（[03 §2.4]）。
const ThemeSettingKey = service.SettingTheme

// UI 是暴露给前端的绑定对象。
type UI struct {
	svc *service.Service
}

// New 装配绑定层。缺 Service 属于装配错误：启动期直接失败（[12 §3.2]）。
func New(svc *service.Service) (*UI, error) {
	if svc == nil {
		return nil, errors.New("绑定层需要 Service 依赖")
	}
	return &UI{svc: svc}, nil
}

// GetTheme 返回当前主题。
//
// 读取失败或取值非法时返回默认值而不是报错——[03 §2.4]：解码失败必须回退到
// 调用方默认值，不得中断启动。界面因此总能拿到一个可渲染的主题。
func (u *UI) GetTheme() (string, error) {
	theme, err := u.svc.Setting(context.Background(), ThemeSettingKey, ThemeDefault)
	if err != nil {
		return ThemeDefault, nil
	}
	return normalizeTheme(theme), nil
}

// SetTheme 持久化主题（B-804）。非法取值属于输入错误：直接拒绝，不重试（[12 §3.2]）。
//
// 走 `SettingsUpdate` 而不是裸的 `SetSetting`：写入同一个键的路径**只能有一条**，
// 否则"改主题"会绕过设置补丁的取值域校验，也不会广播 `settingsChanged`
// （[04 §4.1]）——换肤后其它视图还拿着旧主题。
func (u *UI) SetTheme(theme string) error {
	if theme != ThemeLight && theme != ThemeDark {
		return fmt.Errorf("未知的主题取值")
	}
	_, err := u.svc.SettingsUpdate(context.Background(), service.SettingsPatch{Theme: &theme})
	return err
}

func normalizeTheme(theme string) string {
	if theme == ThemeDark {
		return ThemeDark
	}
	return ThemeLight
}
