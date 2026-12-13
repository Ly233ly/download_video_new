// Package service 是**唯一业务入口**（[04 §1.2]）：Wails 绑定层与本地 HTTP handler
// 都必须调用它，**不得各写一套业务逻辑**。
//
//	UI / Extension → (Wails Binding | HTTP Handler) → Service → Store / Media / Eagle
//
// 本阶段（D4）只建立骨架与依赖装配，业务方法随各阶段加入。
// **刻意不引入** Clean Architecture 的分层（domain/repository/usecase/gateway）——
// [04 §1.2] 明确说"一个 Service 层足够"。
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Ly233ly/download_video_new/internal/adapter"
	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/diagnostics"
	"github.com/Ly233ly/download_video_new/internal/media"
	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/store"
	"strings"
	"time"
)

// Deps 是 Service 的依赖。Store 必需；其余都是**可选**的，缺省时对应能力关闭，
// 而不是假装可用（[12 §3.3] 的"不静默降级"）。
type Deps struct {
	Store *store.DB
	Tools *media.Toolset

	// Runner 是下载引擎（[05 §4]）。为 nil 时**自建默认引擎**（[internal/media] 的直链实现）——
	// 装配层因此不必知道引擎的构造细节；想换参数（HTTP 客户端、工具超时等）时再显式注入。
	Runner Runner
	// Publisher 把状态变化发给界面（[04 §4]）。装配层负责接到 Wails 的 EventsEmit。
	Publisher Publisher
	// Eagle 是 Eagle 可用性探测（阶段 4）。为 nil 时视为不可用（[02 B-211]：禁用补导入口）。
	Eagle EagleProbe
	// EagleImport 是 Eagle 自动导入客户端（A1/A2）。为 nil 时整套自动导入关闭：
	// 计划完成不会入队，补导接口也会明确报错（[12 §3.3] 不静默降级）。
	//
	// 与 [Deps.Eagle] 分开注入：探测与写入是两种能力，测试可以只给探测。
	EagleImport EagleClient
	// Resolver 解析主机名，用于创建期的内网目标判定（[03 §4.3]）。为 nil 时用系统解析器。
	Resolver HostResolver
	// ProxyURL 是装配层解析出的系统代理地址（无代理为空）。
	//
	// 创建期 DNS 预检在代理启用时据此**放行解析失败**（[03 §4.3]：本机解析不出
	// 不代表目标不可达，实际出站由代理完成）；它也转交给缺省引擎，让
	// FFmpeg/FFprobe 子进程走同一个代理。空串时行为与没有代理时完全一致。
	ProxyURL string
	// OpenTarget 打开计划产物（B-309）：openFile=true 打开文件本身，false 打开
	// 所在文件夹。为 nil 时走 internal/platform 的 explorer / rundll32 实现。
	//
	// 抽出这一层是为了让单元测试能断言"该开的路径被开到了"，而不会真的在测试机上
	// 弹出资源管理器窗口（[12 §5.2] 要求测试不产生外部副作用）。
	OpenTarget func(path string, openFile bool) error
	// Autostart 管理「登录后自启」（[09 §3.3]）。为 nil 时用 platform 的实现
	// （非 Windows 上该实现明确返回"不支持"，界面据此禁用开关，不静默成功）。
	Autostart platform.Autostart
	// Notifier 弹一条系统通知（标题 / 正文 / 点击后打开的文件夹）。为 nil 时完成通知整套关闭：
	// 计划照常完成，只是不弹通知。
	Notifier func(title, message, folder string) error
	// Now 注入时钟，供测试固定时间（[12 §5.2] 的 T4）。为 nil 时用 time.Now。
	Now func() time.Time
	// Version 是产品版本，供健康接口展示。由装配层注入——版本常量的权威位置在 app 包，
	// service 不能反向依赖它（[12 §1.3] 禁止循环依赖）。
	Version string

	// Capture 是视频号捕获协调者（[06]、[04 §5]）。为 nil 时与捕获相关的绑定
	// （CaptureState / CaptureStart / CaptureStop / CaptureCandidates /
	// CaptureCertStatus / CaptureCertInstall）**返回明确错误**，不静默降级成
	// 「恒为 stopped 的假状态」（[12 §3.3] 的不静默降级）。
	Capture capture.Coordinator
	// Diagnostics 是诊断导出器（[09 §3.5]、[12 §4.6]）。为 nil 时
	// DiagnosticsExport / DiagnosticsOpenDir 返回明确错误，不静默成功。
	Diagnostics diagnostics.Exporter
	// FetchPath 返回本次取字节路径的现场（系统代理是否启用、proxy_mode、redirect_policy）。
	// 为 nil 时 [MediaHealthView] 的这三项为空，界面据此写「未接入」而不是编造。
	FetchPath func() FetchPathInfo
	// Adapters 是站点适配器集合（[14]）。为 nil 时 `SitesList` 明确报错，
	// 不返回空列表冒充「一个适配器都没有」。
	Adapters *adapter.Set
}

// Service 持有全部业务规则。
type Service struct {
	store *store.DB
	tools *media.Toolset
	// proxyURL 是系统代理地址；非空时创建期 DNS 解析失败放行（[03 §4.3]），
	// 见 [Deps.ProxyURL]。
	proxyURL string
	// openTarget 打开产物或所在文件夹（B-309），见 [Deps.OpenTarget]。
	openTarget func(path string, openFile bool) error
	// notifier 是计划终态的系统通知聚合器（[02 B-810]），见 [Deps.Notifier]。
	// 为 nil 表示整套通知关闭：计划照常完成，只是不弹通知。
	notifier *planNotifier
	// plan 是计划业务与调度的运行时状态（[05]）。集中成一个结构，
	// 让本骨架在后续阶段加入能力时不必反复改动字段。
	plan *planRuntime
	// uploads 是浏览器中转（P6，[05 §4.4]）的进程内会话表。
	//
	// 它不在 Store 里：会话是**一次执行**的上下文，进程重启即作废
	// （[05 §9] 的恢复语义对 P6 不适用——字节在浏览器侧）。
	uploads *uploadRegistry
	// eagleImport 是 Eagle 自动导入的运行时（A2）：客户端 + 唤醒通道 + 串行闸门。
	eagleImport *eagleImportRuntime
	// autostart 管理登录自启（[09 §3.3]），见 [Deps.Autostart]。
	autostart platform.Autostart
	// capture 是视频号捕获协调者（[06]、[04 §5]），见 [Deps.Capture]。
	// 为 nil 时捕获相关的绑定方法返回明确错误（不静默降级，[12 §3.3]）。
	capture capture.Coordinator
	// diagnostics 是诊断导出器（[09 §3.5]），见 [Deps.Diagnostics]。
	// 为 nil 时导出接口明确报错，而不是给一个空文件。
	diagnostics diagnostics.Exporter
	// fetchPath 取本次取字节路径的现场，见 [Deps.FetchPath]。
	fetchPath func() FetchPathInfo
	// adapters 是站点适配器集合，见 [Deps.Adapters]。
	adapters *adapter.Set
	// now 是判定适配器核对状态用的时钟（[12 §5.2] 的 T4）；缺省 time.Now。
	now func() time.Time
	// mediaHealth 让并发的 MediaHealth 调用共用同一轮结果（[04 §3.2] 的 single-flight）。
	mediaHealth mediaHealthFlight
}

// New 装配 Service。缺少 Store 属于装配错误：启动期直接失败，不留半成品（[12 §3.2]）。
//
// 未注入 Runner 时用 [internal/media] 的直链引擎自建：装配层（main/app）只需给出
// Store 与 Tools 就能让计划真的跑起来，不必知道引擎怎么构造。
func New(deps Deps) (*Service, error) {
	if deps.Store == nil {
		return nil, errors.New("Service 需要数据库依赖")
	}
	if deps.Runner == nil {
		// 引擎构造失败只可能是选项非法（[internal/media] 的 New 语义），
		// 属启动期装配错误——直接失败而不是留一个"计划永远不动"的半成品。
		// 代理地址要带进缺省引擎，否则 P2 的 FFmpeg 子进程仍会直连。
		engine, err := NewDownloadRunner(deps.Tools, media.Options{ProxyURL: deps.ProxyURL})
		if err != nil {
			return nil, fmt.Errorf("构造下载引擎失败: %w", err)
		}
		deps.Runner = engine
	}
	openTarget := deps.OpenTarget
	if openTarget == nil {
		openTarget = func(path string, openFile bool) error {
			if openFile {
				return platform.OpenFile(path)
			}
			return platform.OpenFolder(path)
		}
	}
	// 自启实现按平台构造：非 Windows 返回"不支持"，服务层据此让开关明确报错。
	// 构造失败（读不到 exe 路径）只降级为"没有自启能力"，不阻塞启动。
	autostart := deps.Autostart
	if autostart == nil {
		if impl, err := platform.NewAutostart(); err == nil {
			autostart = impl
		}
	}
	now := deps.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		store:       deps.Store,
		tools:       deps.Tools,
		proxyURL:    strings.TrimSpace(deps.ProxyURL),
		openTarget:  openTarget,
		notifier:    newPlanNotifier(deps.Notifier),
		plan:        newPlanRuntime(deps),
		uploads:     newUploadRegistry(),
		eagleImport: newEagleImportRuntime(deps.EagleImport),
		autostart:   autostart,
		capture:     deps.Capture,
		diagnostics: deps.Diagnostics,
		fetchPath:   deps.FetchPath,
		adapters:    deps.Adapters,
		now:         now,
	}, nil
}

// Setting 读取字符串配置。
//
// 两条回退规则都来自 [03 §2.4]：
//   - 键不存在 → 返回 fallback；
//   - 值存在但**不是字符串 JSON** → 同样返回 fallback。
//
// 两者都**不报错**：解码失败不得中断启动。
func (s *Service) Setting(ctx context.Context, key, fallback string) (string, error) {
	raw, ok, err := s.store.GetSetting(ctx, key)
	if err != nil {
		return fallback, err
	}
	if !ok {
		return fallback, nil
	}

	var decoded string
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		return fallback, nil
	}
	return decoded, nil
}

// SetSetting 写入字符串配置（内部按 [03 §2.4] 的"value 一律 JSON 编码"处理）。
func (s *Service) SetSetting(ctx context.Context, key, value string) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("编码配置值失败: %w", err)
	}
	return s.store.SetSetting(ctx, key, string(encoded))
}

// SetSettingInt 写入整数配置。
//
// **不能复用 SetSetting**：那个方法只接受 string，会把 `1` 编码成 `"1"`（带引号的
// JSON 字符串），而 int 键的读取方（`settingInt`、`decodeBoolSetting`）按裸数字解析
// ——写进去就再也读不出来。表现是"界面上的开关翻过去了、下载行为没变"：
// `/api/mode` 把 `browser_download_mode` 写成 `"1"` 后，`resolveMediaKind`
// （plans_validate.go:243）读到的仍是 0，浏览器下载模式静默失效。
//
// [03 §2.4] 的"value 一律 JSON 编码"是**按类型**编码（`writeSettings` 用
// `json.Marshal(write.value)`，int 键落成裸数字），这里照同一条规则做。
func (s *Service) SetSettingInt(ctx context.Context, key string, value int) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("编码配置值失败: %w", err)
	}
	return s.store.SetSetting(ctx, key, string(encoded))
}

// Tools 返回随包媒体工具的只读快照（供界面与诊断展示）。
func (s *Service) Tools() []media.Tool {
	if s.tools == nil {
		return nil
	}
	return s.tools.All()
}
