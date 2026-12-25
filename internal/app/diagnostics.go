package app

import (
	"context"
	"strings"
	"sync/atomic"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/diagnostics"
	"github.com/Ly233ly/download_video_new/internal/eagle"
	"github.com/Ly233ly/download_video_new/internal/media"
	"github.com/Ly233ly/download_video_new/internal/proxy"
	"github.com/Ly233ly/download_video_new/internal/service"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// 诊断导出的装配（[09 §3.5]、[12 §4.6]、[ADR-006]）。
//
// 现场数据一律用**注入函数**提供（[12 §1.3]：internal/diagnostics 不得反向依赖
// service / app）：工具、适配器、代理、Eagle 与捕获都在这里接线，导出器自己只做
// 「挑选 + 脱敏 + 序列化」。缺依赖时对应分组写「未接入」，不让整页不可用。

// newDiagnostics 构造诊断导出器。
//
// 适配器集合没加载到时**不接线** `Adapters`：导出里显式写「未接入」，而不是空数组
// 冒充「一个适配器都没有」（[12 §3.3]）。
func (c *Core) newDiagnostics(
	db *store.DB,
	wiring runnerWiring,
	eagleClient *eagle.Client,
	svcRef *atomic.Pointer[service.Service],
) diagnostics.Exporter {
	coordinator := c.capture

	opts := diagnostics.Options{
		Store:     db,
		Version:   Version,
		StartedAt: c.startedAt,
		Toolset: func() diagnostics.ToolsetInfo {
			info := diagnostics.ToolsetInfo{Tools: []diagnostics.ToolInfo{}}
			for _, tool := range c.tools.All() {
				info.Tools = append(info.Tools, diagnostics.ToolInfo{
					Name:    tool.Name,
					Version: tool.Version,
					// 只报是否解析到，**不报路径**（[12 §4.6.5]：投影结构里没有 Path 字段）。
					Ready: strings.TrimSpace(tool.Path) != "",
				})
			}
			return info
		},
		ProxyState: func() diagnostics.ProxyInfo {
			return diagnostics.ProxyInfo{
				Mode:                proxyModeSetting(svcRef),
				Enabled:             systemProxyEnabled(),
				FetchProxyMode:      wiring.ProxyMode,
				FetchRedirectPolicy: media.RedirectPolicySameRegistrableDomain,
			}
		},
		EagleStatus: func() diagnostics.EagleInfo {
			info := diagnostics.EagleInfo{BaseURL: eagle.DefaultBaseURL}
			if eagleClient != nil {
				// 客户端自带探测超时，不会因为 Eagle 没启动而挂住（[08]）。
				info.Available = eagleClient.Available(context.Background())
			}
			if svc := svcRef.Load(); svc != nil {
				info.LastFailureCode = svc.EagleLastFailureCode()
			}
			return info
		},
		CaptureState: func() *capture.State {
			if coordinator == nil {
				// 未接入：导出里显式写「未接入」，不是留空或写 0（[09 §3.5]）。
				return nil
			}
			state := coordinator.State()
			return &state
		},
	}

	if c.adapterSet != nil {
		opts.Adapters = func() []diagnostics.AdapterInfo {
			svc := svcRef.Load()
			if svc == nil {
				return nil
			}
			// 核对状态由 service 按 [14] 判定（界面与导出共用同一处规则）。
			views, err := svc.SitesList(context.Background())
			if err != nil {
				return nil
			}
			out := make([]diagnostics.AdapterInfo, 0, len(views))
			for _, view := range views {
				updatedFor := ""
				if view.UpdatedFor != nil {
					updatedFor = *view.UpdatedFor
				}
				out = append(out, diagnostics.AdapterInfo{
					ID:            view.ID,
					HostRuleCount: view.HostRuleCount,
					UpdatedFor:    updatedFor,
					ReviewStatus:  view.ReviewStatus,
					Generic:       view.IsGeneric,
				})
			}
			return out
		}
	}

	return diagnostics.New(opts)
}

// proxyModeSetting 读设置里的代理模式（auto / direct / manual）。
// 服务未就绪或读取失败时返回空串——界面与导出据此写「未接入」，不编默认值。
func proxyModeSetting(svcRef *atomic.Pointer[service.Service]) string {
	svc := svcRef.Load()
	if svc == nil {
		return ""
	}
	view, err := svc.Settings(context.Background())
	if err != nil {
		return ""
	}
	return view.ProxyMode
}

// systemProxyEnabled 现场读一次 Windows 系统代理是否启用（**只给布尔值，不给地址**）。
//
// 读不到注册表时按「未启用」呈现：这与引擎的实际行为一致（读失败即直连），
// 因此不会让界面与导出各说各话。
func systemProxyEnabled() bool {
	settings, err := proxy.RegistryBackend{}.Read()
	if err != nil {
		return false
	}
	return settings.ProxyEnable != 0
}
