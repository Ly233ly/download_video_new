package adapter

import (
	"fmt"
	"strings"
)

// SurfaceExtension 与 SurfaceCapture 是 `surface` 的两个合法取值（[14 §5.7] 契约 A-123）：
//
//   - `extension`（**缺省**，空串等价）：适配器服务扩展侧的声明式发现，现有适配器全部是它；
//   - `capture`：只服务桌面端捕获子系统（视频号），声明要终止 TLS / 绕过代理的主机，
//     **不进** `extension/site-adapters.json`，也**不参与**下载路径选择。
//
// 取值只认这两个字面量（大小写敏感）：这是随程序分发的内置内容，拼错必须当场报错，
// 而不是被当成"另一种形态"悄悄降级。
const (
	SurfaceExtension = "extension"
	SurfaceCapture   = "capture"
)

// SurfaceOrExtension 返回归一化后的 surface：缺省（空串）等价于 `extension`。
func (a *Adapter) SurfaceOrExtension() string {
	if a == nil || a.Surface == "" {
		return SurfaceExtension
	}
	return a.Surface
}

// IsCaptureOnly 报告该适配器是否只服务桌面端捕获子系统（[14 §5.7] A-123）。
//
// 下载路径选择（`Set.Match`）与域名冲突检查都必须先问它：捕获侧适配器声明的域名
// 只是"本适配器负责哪些主机"的记录，不改变页面地址交给谁解析（A-118）。
func (a *Adapter) IsCaptureOnly() bool {
	return a != nil && a.Surface == SurfaceCapture
}

// CaptureHosts 返回捕获子系统需要的两组主机（[14 §5.7]）。
//
// tlsHosts 是要在本机代理上**终止 TLS** 的主机（注入 bridge / 插桩脚本），
// bypassHosts 是**既不终止 TLS、又写入系统代理绕过列表**的主机（媒体 CDN 直连，B-704）。
// 两组都支持 `*.` 前缀通配，语义与 `match.hosts` 相同（`*.` 只覆盖子域）。
//
// 这是**只读**访问：返回的是副本，调用方改它不会影响已加载的声明；本方法也**不参与**
// 下载路径选择（A-118 / A-123）——捕获子系统是它唯一的消费方。
// 非 capture 适配器返回两个 nil：`surface: "extension"` 上出现这两组主机是加载错误
// （见 validateSurface），所以正常集合里不会出现"下载适配器带着捕获主机"的形态。
func (a *Adapter) CaptureHosts() (tlsHosts, bypassHosts []string) {
	if !a.IsCaptureOnly() || a.Capture == nil {
		return nil, nil
	}
	return cloneStrings(a.Capture.TLSHosts), cloneStrings(a.Capture.BypassHosts)
}

// CaptureHosts 汇总集合里全部 `surface: "capture"` 适配器的两组主机（[14 §5.7]）。
//
// 装配层用它把声明填进捕获子系统，捕获代码因此不需要（也不允许，A-102）硬编码域名。
// 合并按适配器加载顺序（目录名排序）去重，结果稳定；没有 capture 适配器时返回两个 nil，
// 捕获子系统据此报"没有可用的捕获域名"而不是猜一个默认值。
func (s *Set) CaptureHosts() (tlsHosts, bypassHosts []string) {
	if s == nil {
		return nil, nil
	}
	tls, bypass := []string{}, []string{}
	for i := range s.adapters {
		a := &s.adapters[i]
		if !a.IsCaptureOnly() {
			continue
		}
		t, b := a.CaptureHosts()
		tls = appendUnique(tls, t...)
		bypass = appendUnique(bypass, b...)
	}
	if len(tls) == 0 && len(bypass) == 0 {
		return nil, nil
	}
	return tls, bypass
}

// validateSurface 校验 `surface` 与两组捕获主机（[14 §5.7] 契约 A-123）。
//
// 两条规则：
//
//  1. `surface` 只能是空串 / `extension` / `capture`；
//  2. `capture.tlsHosts` / `capture.bypassHosts` **只允许**出现在
//     `surface: "capture"` 的适配器上——写在下载适配器上说明作者以为捕获侧会读它，
//     实际不会（A-119 的口径：写了就起作用，否则直接报错而不是默默忽略）。
//
// 主机形态复用 `checkHostPattern`（不写协议/路径/端口，只支持 `*.` 前缀），
// 与 `match.hosts` 同一口径。
func (a *Adapter) validateSurface() error {
	switch a.Surface {
	case "", SurfaceExtension, SurfaceCapture:
	default:
		return fmt.Errorf("适配器 %s 的 surface 取值 %q 不在 extension / capture 之内（[14 §5.7] 契约 A-123）",
			a.ID, a.Surface)
	}

	var tlsHosts, bypassHosts []string
	if a.Capture != nil {
		tlsHosts, bypassHosts = a.Capture.TLSHosts, a.Capture.BypassHosts
	}
	if !a.IsCaptureOnly() {
		if len(tlsHosts) > 0 || len(bypassHosts) > 0 {
			return fmt.Errorf("适配器 %s 声明了 capture.tlsHosts / capture.bypassHosts（或两者之一），却没有写 surface: \"capture\"（[14 §5.7] 契约 A-123：这两组主机只由捕获子系统读取，写在下载适配器上不会生效）", a.ID)
		}
		return nil
	}

	for _, host := range tlsHosts {
		if err := checkHostPattern(a.ID, host); err != nil {
			return fmt.Errorf("capture.tlsHosts：%w", err)
		}
	}
	for _, host := range bypassHosts {
		if err := checkHostPattern(a.ID, host); err != nil {
			return fmt.Errorf("capture.bypassHosts：%w", err)
		}
	}
	return nil
}

// cloneStrings 返回切片的副本；nil 仍返回 nil（保持"没声明"与"声明了空数组"同形）。
func cloneStrings(values []string) []string {
	if values == nil {
		return nil
	}
	out := make([]string, len(values))
	copy(out, values)
	return out
}

// appendUnique 按顺序追加以去重（大小写不敏感，与主机匹配口径一致）。
func appendUnique(dst []string, values ...string) []string {
	for _, value := range values {
		duplicate := false
		for _, existing := range dst {
			if strings.EqualFold(existing, value) {
				duplicate = true
				break
			}
		}
		if !duplicate {
			dst = append(dst, value)
		}
	}
	return dst
}
