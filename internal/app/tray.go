package app

import (
	"context"
	"log/slog"
	"sync"

	"fyne.io/systray"
)

// tray 是系统托盘（D1 交付物）。
//
// 库选型：`fyne.io/systray` —— Windows 上纯 Go（无 CGO），本机无 gcc 也能构建，
// 已实测（[CONTEXT §3.4] 明确不要为 Wails 装 MinGW）。许可证 MIT。
//
// 完成通知（B-810）不走这个库：它没有任何通知 API，通知由 [platform.Notify]
// 发 Windows 原生 toast（见 internal/platform/notify.go）。
type tray struct {
	core *Core
	icon []byte
	ctx  context.Context
	wg   *sync.WaitGroup
}

// startTray 在独立 goroutine 里跑托盘消息循环。
// systray.Run 会阻塞，且必须与 Wails 的主循环分开。
func (c *Core) startTray(ctx context.Context, icon []byte) {
	t := &tray{core: c, icon: icon, ctx: ctx, wg: &c.wg}
	c.tray = t

	// 左键直接显示主窗口（2026-12-09 用户要求，参考 FlClash）。
	//
	// fyne.io/systray v1.12.2 的 Windows 实现里，左键默认和右键一样弹菜单
	// （systray_windows.go 的 systrayLeftClick：tappedLeft 为空时 showMenu）。
	// SetOnTapped 接管左键后不再弹菜单；右键没有接管，仍走库默认的 showMenu。
	// 必须在 systray.Run 之前设置：写的是包级回调变量，点击回调在消息循环线程读。
	systray.SetOnTapped(c.ShowWindow)

	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		systray.Run(t.onReady, t.onExit)
	}()
}

func (t *tray) onReady() {
	if len(t.icon) > 0 {
		systray.SetIcon(t.icon)
	}
	systray.SetTitle(ProductName)
	systray.SetTooltip(ProductName)

	quit := systray.AddMenuItem("退出", "退出"+ProductName)

	// 菜单事件循环：可取消、可等待，随 runCtx 结束（[12 §9] 的 C1）。
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		for {
			select {
			case <-t.ctx.Done():
				return
			case <-quit.ClickedCh:
				// 不 return：退出请求可能失败（例如运行时拒绝了 PostQuitMessage），
				// 菜单监听退出后就再也点不动了——这正是 2026-12-09 "点退出卡住"的第二个症状。
				// 保留循环让用户还能再点一次。
				t.core.Quit()
			}
		}
	}()
}

func (t *tray) onExit() {
	slog.Info("托盘已退出", "component", "app", "event", "tray_exit")
}

// stop 结束托盘消息循环；重复调用安全。
func (t *tray) stop() {
	systray.Quit()
}
