package proxy

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// 捕获子进程的上游代理解析（[06 §7.1]、[06 §7.2]、[06 §7.5] 第 2 步、[06 §12 `W10`]）。
//
// 分工：[06 §7.5] 规定**主进程**在写系统代理之前解析好上游，再经 `start.params.upstream`
// 交给子进程，子进程不自行解析（否则父子对上游的判断会不一致）。所以本文件只回答
// 一个问题：捕获代理应把请求转发到哪个上游，还是直连。
//
// 三条硬规则：
//
//  1. **无法安全解析时返回错误**（§7.2）——宁可捕获启动失败，也不能静默降级成直连，
//     否则用户会断网；调用方拿到错误要在改写系统代理之前中止。
//  2. **错误消息与返回值里不出现地址**：不出现代理地址、PAC URL 或探测地址，
//     只说"哪一级失败、为什么形状不对"（可带 WinHTTP 错误码数字）。
//  3. **输出形状只有两种**：`http://host:port` 或空串（直连）。PAC 指向直连时给空串，
//     **绝不**把 PAC URL 交给子进程（§7.5 第 2 步）。
//
// 真正的 WinHTTP 调用在 upstream_winhttp.go；本文件保持可测的纯逻辑。

// UpstreamSource 说明上游来自哪一级（只用于日志与诊断，**不含地址**）。
type UpstreamSource string

const (
	// UpstreamFromPAC 是 ①：PAC / WPAD 经 WinHTTP 解析（§7.1、W10）。
	UpstreamFromPAC UpstreamSource = "pac"
	// UpstreamFromWinINET 是 ②：已启用的 WinINET HTTP / Mixed 代理。
	UpstreamFromWinINET UpstreamSource = "wininet"
	// UpstreamFromSaved 是 ③：留底保存的 HTTP / Mixed 代理（settings.proxy_url）。
	UpstreamFromSaved UpstreamSource = "saved"
	// UpstreamDirect 是 ④：直连（返回空串）。
	UpstreamDirect UpstreamSource = "direct"
)

// UpstreamOptions 是解析入参。
type UpstreamOptions struct {
	// Settings 是 WinINET 现场（`RegistryBackend{}.Read()` 的结果）。
	Settings Settings
	// SavedProxy 是留底保存的代理地址（settings.proxy_url；只有 manual 模式才非空）。
	SavedProxy string
	// ProbeURL 是 PAC / WPAD 解析用的探测地址（来自适配器声明的主机），形如 https://<主机>/。
	ProbeURL string
}

// ieProxyConfig 是"当前用户是否配置了 PAC / 自动检测"，即 ① 的入口判据。
//
// 只取判定所需的两个字段：地址本身不参与日志，也不进返回值。
type ieProxyConfig struct {
	AutoDetect    bool
	AutoConfigURL string
}

// autoProxyConfig 描述一次 PAC / WPAD 解析方式（W10：两种模式互斥，CONFIG_URL 优先）。
type autoProxyConfig struct {
	ConfigURL  string
	AutoDetect bool
}

// proxyLookup 是 WinHttpGetProxyForUrl 的结果（已从 WINHTTP_PROXY_INFO 取出的字符串）。
type proxyLookup struct {
	AccessType int
	Proxy      string
}

// 包级函数变量：把"读 IE 代理配置"与"用 WinHTTP 解析某个 URL 的代理"拆开，
// 测试才能在不碰真实注册表/网络的前提下覆盖优先级（upstream_test.go 全部替换它们）。
// 真实实现在 upstream_winhttp.go。
var (
	readIEProxyConfig = readIEProxyConfigWinHTTP
	winHTTPProxyFor   = winHTTPProxyForURL
)

// ResolveUpstream 按 [06 §7.1] 的优先级解析上游：
//
//	① 可安全解析的 PAC / WPAD → ② 已启用的 WinINET HTTP/Mixed →
//	③ 留底保存的 HTTP/Mixed → ④ 直连
//
// 返回地址（`http://host:port` 或空串=直连）、来源与错误。出错时地址为空串，
// 来源是**被尝试的那一级**（目前只可能是 `pac`）；调用方必须先看 err（§7.2）。
func ResolveUpstream(opts UpstreamOptions) (string, UpstreamSource, error) {
	ieCfg, err := readIEProxyConfig()
	if err != nil {
		// 读不到就无法判断"有没有 PAC"：按 §7.2 失败，不猜、不降级。
		return "", UpstreamFromPAC, fmt.Errorf("读取当前用户 IE 代理配置失败: %w", err)
	}

	if ieCfg.AutoConfigURL != "" || ieCfg.AutoDetect {
		endpoint, err := resolveFromAutoProxy(ieCfg, opts.ProbeURL)
		return endpoint, UpstreamFromPAC, err
	}

	if endpoint, ok := wininetProxyEndpoint(opts.Settings); ok {
		return endpoint, UpstreamFromWinINET, nil
	}
	if endpoint, ok := savedProxyEndpoint(opts.SavedProxy); ok {
		return endpoint, UpstreamFromSaved, nil
	}
	return "", UpstreamDirect, nil
}

// resolveFromAutoProxy 是 ①：PAC / WPAD 一律交给 WinHTTP 解析（W10）。
//
// 结果只接受 NAMED_PROXY；NO_PROXY / 默认访问类型（无代理）返回空串；
// 其它访问类型或任何 WinHTTP 错误一律报错——**不静默**（§7.2）。
func resolveFromAutoProxy(ieCfg ieProxyConfig, probeURL string) (string, error) {
	probeURL = strings.TrimSpace(probeURL)
	if err := validateProbeURL(probeURL); err != nil {
		return "", err
	}

	auto := autoProxyConfig{ConfigURL: ieCfg.AutoConfigURL}
	if auto.ConfigURL == "" {
		auto.AutoDetect = ieCfg.AutoDetect
	}

	lookup, err := winHTTPProxyFor(probeURL, auto)
	if err != nil {
		return "", fmt.Errorf("PAC/WPAD 解析失败: %w", err)
	}

	switch lookup.AccessType {
	case winHTTPAccessTypeNamedProxy:
		endpoint, ok := selectHTTPProxy(lookup.Proxy)
		if !ok {
			// PAC 给了代理但形状不是 HTTP 代理：这是解析失败，不是"直连"。
			return "", errors.New("PAC 返回的代理地址形状无效：只接受 host:port 形式的 HTTP 代理")
		}
		return endpoint, nil
	case winHTTPAccessTypeNoProxy, winHTTPAccessTypeDefaultProxy:
		// PAC 判定直连：给空串（§7.5 第 2 步）。调用方不得再回退到 ② 的固定代理——
		// 那会让请求绕过 PAC 的选择，与用户的意图不符。
		return "", nil
	default:
		return "", fmt.Errorf("PAC 返回了不支持的访问类型 %d", lookup.AccessType)
	}
}

// validateProbeURL 校验探测地址的形状：http(s) 且带主机。
//
// 错误消息**不回显**这个地址（它是适配器声明的主机，仍属内部信息）。
func validateProbeURL(probeURL string) error {
	if probeURL == "" {
		return errors.New("PAC/WPAD 解析需要探测地址，当前为空")
	}
	parsed, err := url.Parse(probeURL)
	if err != nil {
		return errors.New("探测地址无效")
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return errors.New("探测地址必须是 http(s) 地址")
	}
	if parsed.Hostname() == "" {
		return errors.New("探测地址缺少主机")
	}
	return nil
}

// wininetProxyEndpoint 是 ②：只认**已启用**（ProxyEnable != 0）且能解析出 HTTP 项的
// WinINET 静态代理。只有 socks= 之类非 HTTP 项时不算，继续往 ③（§7.1）。
func wininetProxyEndpoint(settings Settings) (string, bool) {
	if settings.ProxyEnable == 0 {
		return "", false
	}
	return selectHTTPProxy(settings.ProxyServer)
}

// savedProxyEndpoint 是 ③：`settings.proxy_url` 是我们自己存的 URL，只接受显式的
// `http://host:port`；其它协议（如 socks5）或形状非法一律跳过、继续往 ④（§7.1）。
func savedProxyEndpoint(saved string) (string, bool) {
	saved = strings.TrimSpace(saved)
	if saved == "" || !strings.Contains(saved, "://") {
		return "", false
	}
	endpoint, err := normalizeProxyEndpoint(saved)
	if err != nil {
		return "", false
	}
	return endpoint, true
}

// selectHTTPProxy 从"Windows 代理串"里挑一个 HTTP 项：https 段优先、其次 http 段、
// 其次裸 host:port；socks / ftp 等非 HTTP 项不算可用。
//
// WinINET 的 `ProxyServer` 与 WinHTTP 返回的 `lpszProxy` 是同一种形状
// （分号分隔、可带 `协议=` 前缀），所以 ①②两处共用这一个选择器。返回的地址已归一成
// `http://host:port`。
func selectHTTPProxy(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", false
	}

	if strings.Contains(value, "=") {
		var httpsEntry, httpEntry string
		for _, segment := range strings.Split(value, ";") {
			segment = strings.TrimSpace(segment)
			if segment == "" {
				continue
			}
			name, rest, found := strings.Cut(segment, "=")
			if !found {
				continue
			}
			rest = strings.TrimSpace(rest)
			switch strings.ToLower(strings.TrimSpace(name)) {
			case "https":
				if httpsEntry == "" {
					httpsEntry = rest
				}
			case "http":
				if httpEntry == "" {
					httpEntry = rest
				}
			}
		}
		for _, candidate := range []string{httpsEntry, httpEntry} {
			if candidate == "" {
				continue
			}
			if endpoint, err := normalizeProxyEndpoint(candidate); err == nil {
				return endpoint, true
			}
		}
		return "", false
	}

	endpoint, err := normalizeProxyEndpoint(value)
	if err != nil {
		return "", false
	}
	return endpoint, true
}

// normalizeProxyEndpoint 把一个候选代理串归一成 `http://host:port`（§7.5 第 2 步的形状）。
//
// 接受两种输入：裸 `host:port`（WinINET / PAC 的常规写法）与显式 `http://host:port`。
// 拒绝非 http 协议、userinfo、路径、查询、片段与缺失/越界端口——解析不出来就算
// "该项不可用"，由调用方决定是报错（①）还是跳过（②③）。
func normalizeProxyEndpoint(candidate string) (string, error) {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return "", errors.New("代理地址为空")
	}

	if strings.Contains(candidate, "://") {
		parsed, err := url.Parse(candidate)
		if err != nil {
			return "", errors.New("代理地址无法解析")
		}
		if !strings.EqualFold(parsed.Scheme, "http") {
			return "", errors.New("代理地址不是 http 协议")
		}
		if parsed.User != nil {
			return "", errors.New("代理地址不得包含用户名或密码")
		}
		if parsed.RawQuery != "" || parsed.Fragment != "" {
			return "", errors.New("代理地址不得包含查询或片段")
		}
		// 单个尾斜杠不改变语义，视为可规范化；其余路径一律拒绝。
		if parsed.Path != "" && parsed.Path != "/" {
			return "", errors.New("代理地址不得包含路径")
		}
		return formatHTTPProxy(parsed.Hostname(), parsed.Port())
	}

	host, port, err := net.SplitHostPort(candidate)
	if err != nil {
		return "", errors.New("代理地址缺少主机或端口")
	}
	return formatHTTPProxy(host, port)
}

// formatHTTPProxy 组装唯一的合法形状 `http://host:port`：主机非空、端口 1..65535 的
// 十进制、IPv6 带方括号（`[::1]:8080`）。
func formatHTTPProxy(rawHost, rawPort string) (string, error) {
	host := strings.TrimSuffix(strings.TrimPrefix(rawHost, "["), "]")
	if host == "" {
		return "", errors.New("代理地址缺少主机")
	}
	port, err := parseProxyPort(rawPort)
	if err != nil {
		return "", err
	}

	if strings.Contains(host, ":") {
		ip := net.ParseIP(host)
		if ip == nil || ip.To4() != nil {
			return "", errors.New("代理地址的 IPv6 字面量无效")
		}
		return "http://[" + host + "]:" + port, nil
	}
	if !isProxyHostname(host) {
		return "", errors.New("代理地址的主机部分形状无效")
	}
	return "http://" + host + ":" + port, nil
}

// parseProxyPort 只接受 1..65535 的十进制端口（拒绝空、符号、非数字与越界）。
func parseProxyPort(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("代理地址缺少端口")
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return "", errors.New("代理地址的端口不是十进制数字")
		}
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return "", errors.New("代理地址的端口超出 1..65535")
	}
	return strconv.Itoa(port), nil
}

// isProxyHostname 校验主机部分的形状。
//
// 只接受 ASCII 字母、数字与 `.-_`：代理端点在本项目里永远是本机或内网字面量，
// 放宽到 IDN 只会给"写坏的设置"更多蒙混过关的机会。
func isProxyHostname(host string) bool {
	if host == "" || len(host) > 255 {
		return false
	}
	for _, r := range host {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}
