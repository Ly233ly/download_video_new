package diagnostics

import (
	"encoding/json"
	"os"
	"runtime"
	rdebug "runtime/debug"
	"sort"
	"strings"
	"time"

	"github.com/Ly233ly/download_video_new/internal/media"
	"github.com/Ly233ly/download_video_new/internal/platform"
)

// 本文件采集 A / B / C / D / E / L / M / N 八组。
//
// 所有现场数据都来自 [Options] 的注入函数（[12 §1.3]：不得 import service/app）。
// 注入函数为 nil 时写**显式**的「未接入」说明，不写空串、不写 0 冒充
// （[09 §3.5] 的 M 组规则，本实现把它推广到每一个没有数据来源的分组）。

// app 采集 A 组：产品版本、API 协议号、Go 版本、OS、架构、Wails 版本。
func (s *session) app() AppInfo {
	info := AppInfo{
		Version:   s.san.text(strings.TrimSpace(s.opts.Version)),
		GoVersion: runtime.Version(),
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
	}
	if version := wailsVersion(); version != "" {
		safe := s.san.text(version)
		info.WailsVersion = &safe
	} else {
		info.WailsVersionNote = "未接入：构建信息里没有 Wails 模块版本"
	}
	// [Options] 没有协议号注入点，而协议号的唯一出处是 internal/api 的健康接口
	// 契约（[04 §2.3.2]）。本包不能 import api（api → service → diagnostics 会成环），
	// 因此如实写「未接入」，不复制一个字面量当第二份事实。
	info.APIProtocolNote = "未接入：装配层未注入 API 协议号"
	return info
}

// wailsVersion 从构建信息里取 Wails 模块版本（Wails 运行时没有导出该常量）。
func wailsVersion() string {
	info, ok := rdebug.ReadBuildInfo()
	if !ok {
		return ""
	}
	for _, dep := range info.Deps {
		if dep.Path == "github.com/wailsapp/wails/v2" {
			return dep.Version
		}
	}
	return ""
}

// process 采集 B 组：PID、启动时刻、uptime、启动警告、本地 API 端口、单实例状态。
func (s *session) process() ProcessInfo {
	info := ProcessInfo{
		PID:             os.Getpid(),
		StartupWarnings: []string{},
		// 启动警告在 app.Core.warnings 里，[Options] 没有注入点（接缝，见报告）。
		StartupWarningsNote: "未接入：装配层未注入启动警告",
		SingleInstanceNote:  "未接入：进程内没有单实例状态查询入口",
	}
	if !s.opts.StartedAt.IsZero() {
		started := s.opts.StartedAt.Format(time.RFC3339)
		uptime := int64(s.now.Sub(s.opts.StartedAt).Seconds())
		if uptime < 0 {
			uptime = 0
		}
		info.StartedAt = &started
		info.UptimeSeconds = &uptime
	} else {
		info.StartedAtNote = "未接入：装配层未注入进程启动时刻"
	}

	port, pid, note := readAPIPortFile()
	info.APIPort = port
	info.APIPortFilePID = pid
	info.APIFileNote = note
	return info
}

// readAPIPortFile 读端口发现文件（[01 §2.1.1] 的 S4）。
//
// 只含 port 与 pid，不是秘密；文件不存在说明本地 API 没在本进程启起来，
// 这对排障是有用的事实，因此写成说明而不是省略。
func readAPIPortFile() (port *int, pid *int, note string) {
	path, err := platform.APIPortPath()
	if err != nil {
		return nil, nil, "API 端口发现文件不可用"
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, "API 端口发现文件不存在（本地 API 未启动）"
	}
	payload := map[string]int{}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil, "API 端口发现文件内容无法解析"
	}
	if value := payload["port"]; value > 0 {
		port = &value
	}
	if value := payload["pid"]; value > 0 {
		pid = &value
	}
	return port, pid, ""
}

// mediaTools 采集 C 组：四项外部工具的名称、版本、是否就绪。
//
// [ToolInfo] 里**没有 Path 字段**，所以绝对路径在结构层面就不可能被序列化
// （[12 §4.6.5] 的做法：不存在的字段不会被漏掉）。
func (s *session) mediaTools() MediaToolsInfo {
	info := MediaToolsInfo{Available: false, Tools: []ToolItem{}}
	if s.opts.Toolset == nil {
		info.Note = "未接入：装配层未注入媒体工具清单"
		return info
	}
	toolset := s.opts.Toolset()
	info.Available = true
	for _, tool := range toolset.Tools {
		item := ToolItem{
			Name:    s.san.text(tool.Name),
			Version: s.san.text(tool.Version),
			Ready:   tool.Ready,
		}
		// 新鲜度按**原始**版本号判断：脱敏只影响展示，不影响日期解析。
		if freshness, ok := media.FreshnessOf(tool.Version, s.now); ok {
			item.Freshness = &ToolFreshness{
				AgeDays:        freshness.AgeDays,
				Stale:          freshness.Stale,
				StaleAfterDays: media.ResolverStaleAfterDays,
			}
		}
		info.Tools = append(info.Tools, item)
	}
	if len(info.Tools) == 0 {
		info.Note = "媒体工具清单为空（装配层未解析出任何工具）"
	}
	return info
}

// adapters 采集 D 组：每个适配器的 ID、主机规则数、核对月份、核对状态、是否 generic。
//
// 刻意不导主机清单本身：主机清单是适配器的核心声明，导出只需要"规则有几条"
// 这个规模指标（[09 §3.5] 的「不显示声明文件的绝对路径」同一条边界）。
func (s *session) adapters() AdaptersInfo {
	info := AdaptersInfo{Available: false, Items: []AdapterItem{}}
	if s.opts.Adapters == nil {
		info.Note = "未接入：装配层未注入适配器清单"
		return info
	}
	items := s.opts.Adapters()
	info.Available = true

	total := len(items)
	generic := 0
	out := make([]AdapterItem, 0, total)
	for _, item := range items {
		if item.Generic {
			generic++
		}
		out = append(out, AdapterItem{
			ID:            s.san.text(item.ID),
			HostRuleCount: item.HostRuleCount,
			UpdatedFor:    s.san.text(item.UpdatedFor),
			ReviewStatus:  s.san.text(item.ReviewStatus),
			Generic:       item.Generic,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	info.Total = &total
	info.Generic = &generic
	info.Items = out
	return info
}

// proxy 采集 E 组：模式、是否启用、本次取字节的代理模式与重定向策略。
//
// [ProxyInfo] 只有枚举，**没有**代理地址、PAC URL 与认证信息（[12 §4.6.1]）。
func (s *session) proxy() ProxySection {
	info := ProxySection{Available: false}
	if s.opts.ProxyState == nil {
		info.Note = "未接入：装配层未注入代理状态"
		return info
	}
	state := s.opts.ProxyState()
	info.Available = true
	info.Mode = s.san.text(state.Mode)
	enabled := state.Enabled
	info.Enabled = &enabled
	info.FetchProxyMode = s.san.text(state.FetchProxyMode)
	info.FetchRedirectPolicy = s.san.text(state.FetchRedirectPolicy)
	return info
}

// eagle 采集 L 组：可用性、base URL 常量、最近导入失败码。
//
// [EagleInfo] 没有请求头与令牌；base URL 只可能是回环地址，脱敏器仍会过一遍
// （任何外部地址都会被整条替换成 [已过滤]）。
func (s *session) eagle() EagleSection {
	info := EagleSection{Available: false}
	if s.opts.EagleStatus == nil {
		info.Note = "未接入：装配层未注入 Eagle 状态"
		return info
	}
	state := s.opts.EagleStatus()
	info.Available = true
	available := state.Available
	info.EagleAvailable = &available
	info.BaseURL = s.san.text(state.BaseURL)
	info.LastFailureCode = s.san.text(state.LastFailureCode)
	return info
}

// capture 采集 M 组：捕获状态与证书状态的字段。
//
// capture.State 的 14 个字段逐字段投影；其中 proxyLost 与 proxyStats（十项计数）是
// [12 §4.6.1] 允许进入导出的**捕获代理事实**——只有计数与布尔，不含主机名、端口、
// 地址、URL 与路径。cert 只能拿到 installed / fingerprint
// （[Options.CaptureState] 的返回类型里没有 capture.CertStatus 的其余三项），
// 缺的三项用 null + 说明，不写 false/空串冒充（[09 §3.5]：未接入显式写未接入）。
func (s *session) capture() CaptureInfo {
	info := CaptureInfo{Available: false}
	if s.opts.CaptureState == nil {
		info.Note = "未接入：捕获协调者未装配"
		return info
	}
	state := s.opts.CaptureState()
	if state == nil {
		info.Note = "未接入：捕获协调者未装配"
		return info
	}
	info.Available = true
	info.State = &CaptureStateInfo{
		Phase:            s.san.text(state.Phase),
		CandidateCount:   state.CandidateCount,
		ObservationCount: state.ObservationCount,
		ActiveObjectID:   sanitizeOptional(s.san, state.ActiveObjectID),
		ActiveTitle:      sanitizeOptional(s.san, state.ActiveTitle),
		CertInstalled:    state.CertInstalled,
		CertFingerprint:  sanitizeOptional(s.san, state.CertFingerprint),
		ProxyApplied:     state.ProxyApplied,
		ProxyLost:        state.ProxyLost,
		ProxyStats: CaptureProxyStatsInfo{
			ConnectionsHandled:  state.ProxyStats.ConnectionsHandled,
			ActiveConnections:   state.ProxyStats.ActiveConnections,
			PeakConnections:     state.ProxyStats.PeakConnections,
			RejectedConnections: state.ProxyStats.RejectedConnections,
			TLSIntercepted:      state.ProxyStats.TLSIntercepted,
			TLSFailed:           state.ProxyStats.TLSFailed,
			BridgeServed:        state.ProxyStats.BridgeServed,
			HTMLInjected:        state.ProxyStats.HTMLInjected,
			ScriptsInstrumented: state.ProxyStats.ScriptsInstrumented,
			UpstreamFailures:    state.ProxyStats.UpstreamFailures,
		},
		LastErrorCode:     sanitizeOptional(s.san, state.LastErrorCode),
		LastErrorMessage:  sanitizeOptional(s.san, state.LastErrorMessage),
		BrowserModeNotice: sanitizeOptional(s.san, state.BrowserModeNotice),
	}
	info.Cert = &CertInfo{
		Installed:   state.CertInstalled,
		Fingerprint: sanitizeOptional(s.san, state.CertFingerprint),
	}
	info.CertNote = "subject / notAfter / needsUserConfirm 未接入：捕获状态里没有证书状态访问器"
	return info
}

// sanitizeOptional 处理可空字符串：null 保持 null（[04 §3.3.6]：不得用空串冒充 null）。
func sanitizeOptional(san *sanitizer, value *string) *string {
	if value == nil {
		return nil
	}
	safe := san.text(*value)
	return &safe
}

// frontend 采集 N 组：主题、连接三态、列表规模（计划数 / 候选数）。
func (s *session) frontend() FrontendInfo {
	info := FrontendInfo{}
	info.ConnectionNote = "未接入：连接三态由前端渲染层持有，桌面端没有对应读数"

	if theme, ok := s.settingString(settingTheme); ok {
		safe := s.san.text(theme)
		info.Theme = &safe
	} else {
		info.ThemeNote = "未设置主题（[03 §2.4] 回退到默认主题）"
	}

	if s.opts.Store != nil {
		if total, err := s.opts.Store.CountPlans(s.ctx, nil); err != nil {
			info.PlanCountNote = s.san.text("统计计划数失败: " + err.Error())
		} else {
			info.PlanCount = &total
		}
	} else {
		info.PlanCountNote = "未接入：装配层未注入数据库"
	}

	if s.opts.CaptureState != nil {
		if state := s.opts.CaptureState(); state != nil {
			count := state.CandidateCount
			info.CandidateCount = &count
		}
	}
	if info.CandidateCount == nil {
		info.CandidateNote = "未接入：捕获协调者未装配"
	}
	return info
}
