// Package app 是应用装配与生命周期：进程级资源的建立与释放、启动顺序、托盘（[01 §3]）。
package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/Ly233ly/download_video_new/internal/adapter"
	"github.com/Ly233ly/download_video_new/internal/api"
	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/eagle"
	"github.com/Ly233ly/download_video_new/internal/logging"
	"github.com/Ly233ly/download_video_new/internal/media"
	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/proxy"
	"github.com/Ly233ly/download_video_new/internal/service"
	"github.com/Ly233ly/download_video_new/internal/store"
	"github.com/Ly233ly/download_video_new/internal/ui"
)

// ProductName 是面向用户的产品全称（B-101）。
const ProductName = "留底下载器"

// shutdownStepTimeout 是关闭时单个步骤的上限（[01 §5.3]：2 s，超限跳过并记日志，不阻塞后续步骤）。
const shutdownStepTimeout = 2 * time.Second

// apiShutdownTimeout 是本地 API 的优雅关闭预算（[01 §5.3]：`srv.Shutdown` 3 s，
// 关闭连接但**不阻塞退出**）。
const apiShutdownTimeout = 3 * time.Second

// Options 是 main 包传入的装配参数。资源由 main 负责嵌入（main.go），
// 这里只接收字节——避免同一份图标在仓库里存两处（设计原则 3）。
type Options struct {
	TrayIcon []byte
	// Debug 开启 Debug 级别日志（[12 §4.2]：默认关闭）。
	Debug bool
	// Console 让日志同时写 stderr。
	Console bool
}

// Core 持有进程级资源与生命周期。
type Core struct {
	instance *platform.Instance
	db       *store.DB
	tools    *media.Toolset
	svc      *service.Service
	api      *api.Server
	events   *ui.EventSink
	tray     *tray
	opts     Options
	closeLog func() error

	// startedAt 是进程启动时刻，诊断导出用它算 uptime（[09 §3.5] 的 B 组）。
	startedAt time.Time
	// adapterSet 是启动时加载到的站点适配器集合（[14 §5.3]）：捕获主机、核对状态与
	// 页面提示都从这一份来，不各加载一次。
	adapterSet *adapter.Set
	// capture 是视频号捕获协调者（[06 §2]）。为 nil 表示本机没装配上捕获能力
	// （适配器没声明捕获主机，或构造失败），相关绑定明确报错而不是假装可用。
	capture capture.Coordinator

	// warnings 是启动期的可读警告（[01 §6.3] 的 P2 要求恢复失败对用户可见）。
	// 只在 Bootstrap 内写入，之后只读，因此不需要加锁。
	warnings []string

	uiMu  sync.RWMutex
	uiCtx context.Context

	// quitting 表示已经通过托盘"退出"请求退出。
	//
	// 为什么需要它：Wails v2 的 runtime.Quit 会**先**调用 OnBeforeClose，返回 true
	// 就直接 return（见 wails v2.16.0 windows Frontend.Quit）。而我们的
	// OnBeforeClose 为了"关闭即隐藏"总是返回 true —— 于是退出请求被自己拦下，
	// 进程留在托盘、菜单监听也已退出，表现为"点退出后软件卡住但不退出"。
	// 置位后由 OnBeforeClose 放行（见 app.go 的 lifecycle.beforeClose）。
	quitting atomic.Bool

	runCtx context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// Bootstrap 按 [01 §5.1] 的顺序启动，**顺序不可调换**。
//
// 已实现：① 单实例互斥体检查（B-1002）、② 代理恢复（D6，排在数据库之前且不依赖它）、
// ③ 打开数据库（[03 §7]）。未实现的步骤留待各自交付物：④ 配置=D4、⑤ 本地 API=阶段 2、
// ⑥ inbox 消费=阶段 4、⑦ 后台循环=阶段 4、⑧ Wails UI=main.go。
//
// 返回 (nil, nil) 表示"已有实例在运行，本进程已唤醒它并应直接退出"（T-STB-02）。
func Bootstrap(opts Options) (*Core, error) {
	inst, acquired, err := platform.Acquire()
	if err != nil {
		return nil, err
	}
	if !acquired {
		return nil, nil
	}

	core := &Core{instance: inst, opts: opts, startedAt: time.Now()}

	// 日志（D5）：横切能力，早于代理恢复——恢复结果必须能落盘。
	logDir, err := platform.LogDir()
	if err != nil {
		inst.Close()
		return nil, err
	}
	closeLog, err := logging.Setup(logging.Options{Dir: logDir, Debug: opts.Debug, Console: opts.Console})
	if err != nil {
		inst.Close()
		return nil, err
	}
	core.closeLog = closeLog

	// 【启动第 2 步】代理恢复（D6）。
	// 它必须排在最前且不依赖数据库/配置/UI：数据库损坏或版本过新都可能让后续步骤终止，
	// 那时用户会带着一个失效的系统代理断网（[01 §5.1]、[01 §6.3] 的 P1）。
	if err := core.restoreProxy(); err != nil {
		// P2：失败保留凭据文件并给出可读提示，但**不终止启动**——用户还需要能打开程序处理。
		core.warnings = append(core.warnings, err.Error())
		slog.Error("代理恢复未完成", "component", "proxy", "event", "restore_incomplete", "err", err)
	}

	// 【启动第 3 步】打开数据库。
	dbPath, err := platform.DatabasePath()
	if err != nil {
		core.closeResources()
		return nil, err
	}
	db, err := store.Open(dbPath)
	if err != nil {
		core.closeResources()
		return nil, err
	}
	core.db = db

	// 【D7】解析随包媒体工具。缺工具**不阻塞启动**（阶段 1 尚无下载能力），
	// 但缺失必须可见——README 设计原则：不静默降级。
	if exePath, err := os.Executable(); err != nil {
		core.warnings = append(core.warnings, "无法定位程序路径，媒体工具未解析")
		slog.Warn("定位程序路径失败", "component", "media", "event", "exe_path_failed", "err", err)
	} else {
		tools, toolsErr := media.ResolveDefault(exePath)
		core.tools = tools
		if toolsErr != nil {
			core.warnings = append(core.warnings, toolsErr.Error())
			slog.Warn("媒体工具不完整", "component", "media", "event", "tools_incomplete", "err", toolsErr)
		} else {
			slog.Info("媒体工具已就绪", "component", "media", "event", "tools_ready")
		}
	}

	// 【D8】加载站点适配器（[14 §5.3]：启动时扫描，缺声明就退回 generic）。
	//
	// 位置与 D7 同一个基准——[14 §4] 第 114 行要求桌面端读**程序安装目录**的
	// `adapters/`（随安装包分发，与媒体工具同处一地）。加载失败**不终止启动**：
	// 适配器只影响发现与解析（A-106），失败只让本机没有站点特定的规范化与错误
	// 文案，程序其余部分照常工作。可它必须可见——用户看到"抖音解析失败"却不知
	// 为什么，比多一行警告糟得多（与媒体工具缺失同口径）。
	var pageHints media.PageHints
	if exePath, err := os.Executable(); err != nil {
		core.warnings = append(core.warnings, "无法定位程序路径，站点适配器未加载")
		slog.Warn("定位程序路径失败", "component", "adapter", "event", "exe_path_failed", "err", err)
	} else {
		pageHints = core.loadAdapters(exePath)
	}

	// 【D4】Service 层：Wails 绑定与 HTTP handler 的**唯一**业务入口（[04 §1.2]）。
	//
	// 事件出口在这里注入：Service 只描述"发生了什么"，装配层负责接到 Wails 的
	// EventsEmit（[04 §4.1]）。UI 上下文要等 OnStartup 才存在，所以先给出出口、
	// 后绑定——绑定之前产生的事件按 [04 §4.4] 丢弃，由前端启动时自行 PlansList 对齐。
	events := ui.NewEventSink()

	// 下载引擎由装配层适配后注入：service 不依赖具体引擎（[04 §1.2]），
	// 只要求"能跑一个计划"（service.Deps.Runner）。
	//
	// 代理地址同时交给 service：创建期 DNS 预检在代理启用时放行解析失败
	// （[03 §4.3]），用的是与引擎**同一个**解析结果，避免两处各读一次注册表而
	// 在启动期间代理被改动时给出互相矛盾的判断。
	runner, wiring, err := newPlanRunner(core.tools, db, pageHints)
	if err != nil {
		core.closeResources()
		return nil, err
	}

	// Eagle 客户端（A1）：只连 127.0.0.1:41595。Eagle 没装/没启动时探测返回
	// false、导入返回可重试错误，不影响启动（[02 B-211]）。
	eagleClient := eagle.New()

	// 捕获与诊断的装配（[04 §5]、[09 §3.5]）。
	//
	// 两者都**不阻塞启动**：适配器没声明捕获主机、或构造失败时，只留一条可见警告并把
	// 对应依赖留成 nil——绑定层会明确报错（[12 §3.3] 的不静默降级），而不是让整个
	// 程序起不来。代理恢复（第 2 步）已经保证用户不会带着失效的系统代理断网。
	//
	// svcRef 解开一个环：协调者要调 Service 建计划，Service 又要持有协调者。入口只在
	// **运行期**被调用（用户点了页内下载），那时 Service 早已装配完成。
	var svcRef atomic.Pointer[service.Service]

	if core.adapterSet == nil {
		core.warnings = append(core.warnings, "站点适配器不可用，视频号捕获未装配")
		slog.Warn("捕获未装配", "component", "capture", "event", "capture_unwired",
			"reason", "adapters_unavailable")
	} else if coordinator, captureErr := core.newCapture(events, &svcRef); captureErr != nil {
		core.warnings = append(core.warnings, "视频号捕获未装配："+captureErr.Error())
		slog.Warn("捕获未装配", "component", "capture", "event", "capture_unwired", "err", captureErr)
	} else {
		core.capture = coordinator
	}

	// 导出器在捕获之后构造：它的 M 组要读协调者的现场状态。
	exporter := core.newDiagnostics(db, wiring, eagleClient, &svcRef)

	svc, err := service.New(service.Deps{
		Store:     db,
		Tools:     core.tools,
		Publisher: events,
		Runner:    runner,
		ProxyURL:  wiring.ProxyURL,
		// Eagle 探测与导入共用同一个本机客户端（A1/A2）：探测只看 `/app/info`，
		// 导入走 `/item/add`；两者都不出回环（[08]）。
		Eagle:       eagleClient,
		EagleImport: eagleClient,
		// 版本必须注入：`/health` 的 `version` 与前端显示都取自这里，
		// 而 [12 §8.1] 规定产品版本只有一个来源（本包的 Version 常量）。
		Version: Version,
		// 完成通知（B-810~B-812）：Windows 原生 toast，点击打开产物所在文件夹。
		// 签名与 service.Deps.Notifier 一致；平台层自己保证不抢焦点、不阻塞。
		Notifier: platform.Notify,
		// 捕获与诊断（[04 §5]、[09 §3.5]）：可为 nil，缺装配时对应绑定明确报错。
		Capture:     core.capture,
		Diagnostics: exporter,
		// 取字节路径的现场（[04 §3.2] 的 MediaHealth、[09 §3.5] 的系统代理卡片）：
		// 是否启用系统代理**现读现报**，proxy_mode 与 redirect_policy 是引擎装配期的观测值。
		FetchPath: func() service.FetchPathInfo {
			return service.FetchPathInfo{
				SystemProxyEnabled: systemProxyEnabled(),
				ProxyMode:          wiring.ProxyMode,
				RedirectPolicy:     media.RedirectPolicySameRegistrableDomain,
			}
		},
		// 站点适配器集合（[04 §3.2] 的 SitesList）。
		Adapters: core.adapterSet,
	})
	if err != nil {
		core.closeResources()
		return nil, err
	}
	core.svc = svc
	core.events = events
	// 装配完成后再放行：捕获的建计划入口与诊断的现场读取都从这里开始拿得到 Service。
	svcRef.Store(svc)

	// 【启动第 5 步】本地 API（回环，[01 §5.1]）。
	//
	// 排在 UI（第 8 步）之前是刻意的：扩展可能在窗口出现前就开始低频重探
	// （B-214），而 [01 §2.1] 的 S2 要求 ListenAndServe 在 goroutine 里跑、
	// 句柄存在 Core 上。启动失败属装配错误——不留一个"界面能用但扩展连不上"
	// 的半成品（[12 §3.2]：编程错误在启动期暴露）。
	apiSrv, err := api.New(api.Options{Service: svc})
	if err != nil {
		core.closeResources()
		return nil, err
	}
	if _, err := apiSrv.Start(context.Background()); err != nil {
		core.closeResources()
		return nil, err
	}
	core.api = apiSrv

	// 【启动第 7 步】计划调度循环（[01 §5.1]）。
	//
	// runCtx 在这里建、而不是等 UI 就绪：调度不依赖界面，而 [01 §5.2] 的
	// 关闭第 2 步（取消在途下载）要靠它。
	core.runCtx, core.cancel = context.WithCancel(context.Background())
	if err := svc.StartPlans(core.runCtx); err != nil {
		core.closeResources()
		return nil, err
	}
	// A2：Eagle 导入循环与调度共用 runCtx，关闭时一起退出。
	svc.StartEagleImports(core.runCtx)

	slog.Info("启动完成", "component", "app", "event", "bootstrapped")
	return core, nil
}

// Service 返回业务入口，供 Wails 绑定层与（阶段 2 的）HTTP handler 共用。
func (c *Core) Service() *service.Service { return c.svc }

// StartupWarnings 返回启动期警告，供界面在就绪后提示用户。
func (c *Core) StartupWarnings() []string { return c.warnings }

// AttachUI 由 Wails 的 OnStartup 调用：拿到 UI 上下文后启动托盘与唤醒监听。
func (c *Core) AttachUI(ctx context.Context) {
	c.uiMu.Lock()
	c.uiCtx = ctx
	c.uiMu.Unlock()

	// 事件出口在这里才拿到 UI 上下文（[04 §4.4]：此前的事件丢弃，不做重放）。
	if c.events != nil {
		c.events.Attach(ctx)
	}

	// runCtx 已在 Bootstrap 的第 7 步建好（调度循环用它），此处不重建。
	c.startTray(c.runCtx, c.opts.TrayIcon)

	// 重复启动或 IDM hook 发来唤醒事件 → 把窗口带到前台。
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.instance.Wait(c.runCtx, c.ShowWindow)
	}()

	for _, w := range c.warnings {
		slog.Warn("启动警告", "component", "app", "event", "startup_warning", "detail", w)
	}
	slog.Info("界面已就绪", "component", "app", "event", "ui_attached")
}

// ShowWindow 显示并前置主窗口（托盘菜单与唤醒事件都走这里）。
func (c *Core) ShowWindow() {
	ctx := c.ui()
	if ctx == nil {
		return
	}
	runtime.WindowShow(ctx)
	runtime.WindowUnminimise(ctx)
}

// HideWindow 隐藏主窗口（B-813：关闭窗口即隐藏，进程仍在托盘）。
func (c *Core) HideWindow() {
	if ctx := c.ui(); ctx != nil {
		runtime.WindowHide(ctx)
	}
}

// Quitting 报告是否已经请求退出，供 Wails 的 OnBeforeClose 决定放行还是隐藏。
func (c *Core) Quitting() bool { return c.quitting.Load() }

// Quit 请求退出（托盘菜单或界面动作，B-812）。
//
// 必须先置 quitting 再调用 runtime.Quit：后者会重新进入 OnBeforeClose，
// 只有看到这个标志才会放行，否则退出会被"关闭即隐藏"吞掉（2026-12-09 用户实测）。
func (c *Core) Quit() {
	c.quitting.Store(true)
	if ctx := c.ui(); ctx != nil {
		runtime.Quit(ctx)
	}
}

// Shutdown 按 [01 §5.2] 的顺序收尾。每一步都有独立预算，
// **任一步超时都不得阻塞后续步骤**（[01 §5.3]）。
func (c *Core) Shutdown(_ context.Context) {
	// 【关闭第 1 步】停止接收新任务。
	if c.cancel != nil {
		c.cancel()
	}
	// 【关闭第 2 步】取消在途下载并等调度循环收尾（[01 §5.2]）。
	// 单步预算 2 s（[01 §5.3]）：超时不得阻塞后续步骤。
	if c.svc != nil {
		stopPlansCtx, cancelPlans := context.WithTimeout(context.Background(), shutdownStepTimeout)
		c.svc.StopPlans(stopPlansCtx)
		cancelPlans()
	}
	// 窗口即将销毁，之后不再往外发事件。
	if c.events != nil {
		c.events.Detach()
	}
	if c.tray != nil {
		c.tray.stop() // 让 systray 消息循环返回
	}

	done := make(chan struct{})
	go func() {
		c.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(shutdownStepTimeout):
		slog.Warn("后台任务未在预算内结束", "component", "app", "event", "shutdown_timeout")
	}

	// 【关闭第 3 步】先停捕获子进程（它负责恢复自己写下的代理，[06 §7.4]），
	// 再做一次全局恢复检查——[01 §6.3] 的 P5：退出也必须执行恢复；无凭据文件时为无操作。
	c.stopCapture()
	if err := c.restoreProxy(); err != nil {
		slog.Warn("退出时代理恢复失败", "component", "proxy", "event", "restore_failed", "err", err)
	}

	// 【关闭第 4 步】关本地 API，然后才关数据库（[01 §5.2]）。
	// 顺序不能反：handler 要读数据库，先关库会让在途请求全部报错。
	if c.api != nil {
		stopCtx, cancelStop := context.WithTimeout(context.Background(), apiShutdownTimeout)
		if err := c.api.Stop(stopCtx); err != nil {
			slog.Warn("关闭本地 API 失败", "component", "api", "event", "stop_failed", "err", err)
		}
		cancelStop()
	}

	// 【关闭第 5 步】刷写并关闭数据库（与日志一起由 closeResources 处理）。
	c.closeResources()
	slog.Info("已退出", "component", "app", "event", "stopped")
}

// Close 释放进程级句柄。由 main 在 wails.Run 返回后调用。
func (c *Core) Close() {
	// 兜底：正常路径下 Shutdown 已经停过捕获（幂等，重复调用安全）；这里再停一次是为了
	// 「Shutdown 没跑到」的退出路径也不留下子进程与失效的系统代理。
	c.stopCapture()
	c.closeResources()
	if c.instance != nil {
		c.instance.Close()
	}
}

// restoreProxy 执行一次代理恢复检查，带 [01 §5.3] 的 3 s 预算。
func (c *Core) restoreProxy() error {
	path, err := platform.ProxyRestorePath()
	if err != nil {
		return err
	}

	type result struct {
		outcome proxy.Outcome
		err     error
	}
	// 结果通道带缓冲：即使超时返回，这个 goroutine 也能结束而不泄漏（[12 §9] 的 C1/C3）。
	ch := make(chan result, 1)
	go func() {
		defer logging.Slow("proxy", "proxy_restore", time.Now())()
		outcome, err := proxy.Restore(path, proxy.RegistryBackend{})
		ch <- result{outcome: outcome, err: err}
	}()

	select {
	case r := <-ch:
		slog.Info("代理恢复检查完成",
			"component", "proxy", "event", "restore_checked", "outcome", string(r.outcome))
		return r.err
	case <-time.After(proxy.RestoreTimeout):
		return fmt.Errorf("代理恢复超过 %s 预算，请手动检查系统代理设置", proxy.RestoreTimeout)
	}
}

// closeResources 关闭可重复关闭的资源；失败只记日志，不阻断退出（[01 §5.2]）。
func (c *Core) closeResources() {
	if c.db != nil {
		if err := c.db.Close(); err != nil {
			slog.Warn("关闭数据库失败", "component", "store", "event", "close_failed", "err", err)
		}
		c.db = nil
	}
	if c.closeLog != nil {
		if err := c.closeLog(); err != nil {
			slog.Warn("关闭日志失败", "component", "logging", "event", "close_failed", "err", err)
		}
		c.closeLog = nil
	}
}

func (c *Core) ui() context.Context {
	c.uiMu.RLock()
	defer c.uiMu.RUnlock()
	return c.uiCtx
}
