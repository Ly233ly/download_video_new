package service

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/Ly233ly/download_video_new/internal/media"
)

// 媒体工具与取字节路径的现场（[04 §3.2] 的 `MediaHealth`、[09 §3.5] 的「媒体工具」与
// 「系统代理」两张卡片）。
//
// **不含任何路径**：工具只报名称、版本与是否就绪（[09 §3.5] 的「明确不显示」列），
// 代理只报模式与是否启用，**不报地址与 PAC URL**（[12 §4.6.1]）。

// MediaToolHealth 是一个外部工具的投影（[04 §3.3]）。
type MediaToolHealth struct {
	// Name 是工具逻辑名（ffmpeg / ffprobe / yt-dlp / deno）。
	Name string `json:"name"`
	// Version 是版本号；版本文件缺失时为空串（缺版本不算错误）。
	Version string `json:"version"`
	// Ready 表示可执行文件是否解析到了。
	Ready bool `json:"ready"`
	// Freshness 是版本新鲜度（2026-12-26）；nil = 判断不了（版本号里没有日期），
	// 界面既不写「新鲜」也不写「过期」。
	Freshness *MediaToolFreshness `json:"freshness"`
}

// MediaToolFreshness 是一个工具版本的新鲜度判断（2026-12-26，[09 §3.5] 的「可能过期」）。
type MediaToolFreshness struct {
	// AgeDays 是版本发布日期距今天数。
	AgeDays int `json:"ageDays"`
	// Stale 表示已超过阈值天数。**只是提示，不阻断下载。**
	Stale bool `json:"stale"`
	// StaleAfterDays 是本次判断用的阈值；界面如实显示，不在前端写死。
	StaleAfterDays int `json:"staleAfterDays"`
}

// MediaHealthView 是 `MediaHealth` 的返回类型（[04 §3.3]）。
type MediaHealthView struct {
	// Ready 表示四个工具**全部**就绪（与 `Health.mediaToolsReady` 同义）。
	Ready bool `json:"ready"`
	// Tools 按固定顺序给出四个工具（[media.Toolset.All]）。
	Tools []MediaToolHealth `json:"tools"`
	// SystemProxyEnabled 是 Windows 系统代理是否启用（现场读数，不含地址）。
	SystemProxyEnabled bool `json:"systemProxyEnabled"`
	// FetchProxyMode 是本次取字节的代理路径：`system` 或 `direct`（[17 §4.3] 的 `proxy_mode`）。
	FetchProxyMode string `json:"fetchProxyMode"`
	// FetchRedirectPolicy 是本次取字节的重定向策略，当前只有 `same_registrable_domain`。
	FetchRedirectPolicy string `json:"fetchRedirectPolicy"`
}

// FetchPathInfo 是本次取字节路径的观测值。
//
// 由装配层注入：只有它读得到系统代理现场与引擎的观测值（[12 §1.3] 禁止 service 反向依赖 app）。
type FetchPathInfo struct {
	SystemProxyEnabled bool
	ProxyMode          string
	RedirectPolicy     string
}

// mediaHealthFlight 让并发的 MediaHealth 调用**共用同一轮结果**（[04 §3.2] 的 single-flight）：
// 界面启动、窗口聚焦与诊断页可能同时来，不该各读一遍。
type mediaHealthFlight struct {
	mu       sync.Mutex
	inflight *mediaHealthCall
}

type mediaHealthCall struct {
	done chan struct{}
	view MediaHealthView
}

// MediaHealth 返回媒体工具与取字节路径的现场（[04 §3.2]）。
//
// 本方法**不返回业务错误**：工具缺失与代理未接入都是「事实」而不是故障，界面必须
// 有东西可渲染（[09 §3.5]：未接入写「未接入」，不写 0 冒充）。只有调用方自己的
// context 被取消时才返回错误。
func (s *Service) MediaHealth(ctx context.Context) (MediaHealthView, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	s.mediaHealth.mu.Lock()
	if call := s.mediaHealth.inflight; call != nil {
		s.mediaHealth.mu.Unlock()
		select {
		case <-call.done:
			return call.view, nil
		case <-ctx.Done():
			return MediaHealthView{}, ctx.Err()
		}
	}
	call := &mediaHealthCall{done: make(chan struct{})}
	s.mediaHealth.inflight = call
	s.mediaHealth.mu.Unlock()

	// defer 而不是顺序收尾：构建过程即使 panic，等待者也不会永远挂着。
	defer func() {
		s.mediaHealth.mu.Lock()
		s.mediaHealth.inflight = nil
		s.mediaHealth.mu.Unlock()
		close(call.done)
	}()

	call.view = s.buildMediaHealth()
	return call.view, nil
}

// buildMediaHealth 组装一次现场：工具来自注入的 Toolset，代理来自注入的 FetchPath。
func (s *Service) buildMediaHealth() MediaHealthView {
	view := MediaHealthView{Tools: []MediaToolHealth{}}
	now := time.Now()
	if s.now != nil {
		now = s.now()
	}
	for _, tool := range s.tools.All() {
		item := MediaToolHealth{
			Name:    tool.Name,
			Version: tool.Version,
			// 只看「解析到没有」，**不把路径放进视图**（[09 §3.5]）。
			Ready: strings.TrimSpace(tool.Path) != "",
		}
		// 版本号里读得出日期才判新鲜度；读不出就留 nil（[media.FreshnessOf]）。
		if freshness, ok := media.FreshnessOf(tool.Version, now); ok {
			item.Freshness = &MediaToolFreshness{
				AgeDays:        freshness.AgeDays,
				Stale:          freshness.Stale,
				StaleAfterDays: media.ResolverStaleAfterDays,
			}
		}
		view.Tools = append(view.Tools, item)
	}
	view.Ready = len(view.Tools) > 0
	for _, tool := range view.Tools {
		if !tool.Ready {
			view.Ready = false
		}
	}
	if s.fetchPath != nil {
		info := s.fetchPath()
		view.SystemProxyEnabled = info.SystemProxyEnabled
		view.FetchProxyMode = info.ProxyMode
		view.FetchRedirectPolicy = info.RedirectPolicy
	}
	return view
}
