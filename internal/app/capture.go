package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/proxy"
	"github.com/Ly233ly/download_video_new/internal/service"
	"github.com/Ly233ly/download_video_new/internal/ui"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 视频号捕获的装配（[06 §2]、[04 §5]）。
//
// 三条边界在这里守住：
//   - **域名只能来自适配器**（A-102）：主机清单取自 `adapter.Set.CaptureHosts()`，
//     这里与 internal/capture 里都不写死任何站点域名；
//   - **上游由主进程解析**（[06 §7.5] 第 2 步）：每次启动重新解析一次，失败即中止，
//     绝不把 PAC URL 交给子进程；
//   - **秘密不经装配层转发**：地址、解密键只在协调者的内存会话里，这里只接两个 ID。

// captureBinaryName 是捕获子进程的文件名（[01 §1]）：必须与主 exe 同目录，
// 由 `build/build-capture.ps1` 与安装器一起产出。缺失时启动捕获会报
// `capture_spawn_failed`（[04 §5.5]），而不是静默降级。
const captureBinaryName = "liudi-capture.exe"

// browserModeNoticeText 是浏览器下载模式下的提示文案（B-226、[06 §1]）。
//
// 界面**逐字**显示后端给的值（[09 §3.2]），所以文案只在这里一处；不含路径、URL 与秘密。
const browserModeNoticeText = "浏览器下载模式已开启：视频号不适用该模式，本页仍按捕获逻辑工作。"

// upstreamResolveBudget 是解析上游的时间预算。
//
// WPAD 自动检测（DHCP / DNS）可能阻塞数秒；超过预算就按「无法安全解析」中止，
// 而不是让「开始捕获」一直转圈（[06 §7.2]：宁可捕获起不来，也不能让用户断网）。
const upstreamResolveBudget = 5 * time.Second

// newCapture 构造视频号捕获协调者。
//
// 装配上有个循环：协调者需要「建计划入口」（在 Service 上），而 Service 又要持有
// 协调者。解法是 svcRef——`PlanCreator` 只在**运行期**（用户点了页内下载）才被调用，
// 那时 Service 早已装配完成；装配期只要求入口非 nil。
func (c *Core) newCapture(events *ui.EventSink, svcRef *atomic.Pointer[service.Service]) (capture.Coordinator, error) {
	tlsHosts, bypassHosts := c.adapterSet.CaptureHosts()
	if len(tlsHosts) == 0 {
		// A-102：域名只能来自适配器声明；没有声明就整套关闭，不猜默认值。
		return nil, errors.New("适配器没有声明捕获主机（capture.tlsHosts）")
	}
	certDir, err := platform.CertsDir()
	if err != nil {
		return nil, fmt.Errorf("解析证书目录失败: %w", err)
	}
	exePath, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("定位程序路径失败: %w", err)
	}

	return capture.New(capture.Options{
		CertDir:     certDir,
		BinaryPath:  filepath.Join(filepath.Dir(exePath), captureBinaryName),
		TLSHosts:    tlsHosts,
		BypassHosts: bypassHosts,
		Upstream: func() (string, error) {
			return c.resolveCaptureUpstream(tlsHosts, svcRef)
		},
		PlanCreator: func(ctx context.Context, objectID, variantID string) (wechat.PlanReceipt, error) {
			svc := svcRef.Load()
			if svc == nil {
				return wechat.PlanReceipt{}, errors.New("服务尚未就绪")
			}
			// 页内下载与桌面候选页走**同一条**创建逻辑（[04 §5.7]）。
			return svc.CreatePlanFromCapture(ctx, objectID, variantID)
		},
		// 事件出口：[04 §4.1] 的 captureState / captureCandidate，载荷都是完整视图。
		StateSink:     events.CaptureState,
		CandidateSink: events.CaptureCandidate,
		BrowserModeNotice: func() string {
			svc := svcRef.Load()
			if svc == nil {
				return ""
			}
			view, settingsErr := svc.Settings(context.Background())
			if settingsErr != nil || !view.BrowserDownloadMode {
				return ""
			}
			return browserModeNoticeText
		},
	})
}

// resolveCaptureUpstream 按 [06 §7.1] 的优先级解析本次捕获的上游代理。
//
// 系统代理现场现读现用（用户的代理可能在程序运行期间改变）；留底保存的代理只在
// 手动模式下参与第 ③ 级。读不到系统代理设置时按「无法安全解析」失败——
// 那说明本机可能配了 PAC 而我们无从判断，猜直连的代价是用户断网（[06 §7.2]）。
func (c *Core) resolveCaptureUpstream(tlsHosts []string, svcRef *atomic.Pointer[service.Service]) (string, error) {
	settings, err := proxy.RegistryBackend{}.Read()
	if err != nil {
		return "", fmt.Errorf("读取系统代理设置失败: %w", err)
	}

	saved := ""
	if svc := svcRef.Load(); svc != nil {
		if view, settingsErr := svc.Settings(context.Background()); settingsErr == nil && view.ProxyMode == service.ProxyModeManual {
			saved = view.ProxyURL
		}
	}

	return resolveUpstreamWithin(upstreamResolveBudget, proxy.UpstreamOptions{
		Settings:   settings,
		SavedProxy: saved,
		ProbeURL:   captureProbeURL(tlsHosts),
	})
}

// resolveUpstreamWithin 给上游解析套上时间预算，并把 panic 收敛成错误。
//
// WinHTTP 是系统组件，正常不会缺；万一调用炸了，也不能让「开始捕获」把整个进程带走——
// 捕获是可选能力，失败只该让这一次启动中止。
func resolveUpstreamWithin(budget time.Duration, opts proxy.UpstreamOptions) (string, error) {
	type result struct {
		upstream string
		err      error
	}
	// 通道带缓冲：即使调用方已经超时返回，这个 goroutine 也能结束而不泄漏（[12 §9] 的 C1/C3）。
	done := make(chan result, 1)
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				done <- result{err: fmt.Errorf("上游解析异常: %v", recovered)}
			}
		}()
		upstream, _, resolveErr := proxy.ResolveUpstream(opts)
		done <- result{upstream: upstream, err: resolveErr}
	}()

	select {
	case resolved := <-done:
		return resolved.upstream, resolved.err
	case <-time.After(budget):
		return "", errors.New("上游解析超时")
	}
}

// captureProbeURL 从适配器声明的 TLS 主机里取一个**具体主机**拼出 PAC 探测地址。
//
// 域名只能来自适配器（A-102），这里不写死任何站点。通配声明（`*.` 前缀）不能直接
// 当主机用，而去掉前缀取基础域只是近似——因此宁可不取：一个具体主机都没有时返回空串，
// 由解析器在「确实需要探测」时报错（[06 §7.2]：不猜）。
func captureProbeURL(tlsHosts []string) string {
	for _, host := range tlsHosts {
		host = strings.TrimSpace(host)
		if host == "" || strings.HasPrefix(host, "*.") {
			continue
		}
		return "https://" + host + "/"
	}
	return ""
}

// stopCapture 停止捕获并释放子进程（幂等：重复调用安全）。
//
// 顺序不能反：先 [capture.Coordinator.Stop]（它负责恢复代理，[06 §7.5]），
// 再 [capture.Coordinator.Close]（只释放管道，不碰代理）。
func (c *Core) stopCapture() {
	if c.capture == nil {
		return
	}
	stopCtx, cancel := context.WithTimeout(context.Background(), shutdownStepTimeout)
	defer cancel()
	if _, err := c.capture.Stop(stopCtx); err != nil {
		slog.Warn("停止捕获失败", "component", "capture", "event", "stop_failed", "err", err)
	}
	if err := c.capture.Close(); err != nil {
		slog.Warn("释放捕获资源失败", "component", "capture", "event", "close_failed", "err", err)
	}
}
