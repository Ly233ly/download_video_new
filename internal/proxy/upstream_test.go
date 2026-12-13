package proxy

import (
	"errors"
	"strings"
	"testing"
)

// 探测地址在生产里取自适配器声明的主机（[06 §7.1]）；夹具用 RFC 2606 保留域，
// **不写任何真实站点域名**——A-102 / T-ADP-12 要求捕获域名只出现在 adapter.json 里，
// 测试夹具也不例外（否则它就成了第二个事实源）。
const (
	testProbeHost = "probe.fixture.invalid"
	testProbeURL  = "https://" + testProbeHost + "/"
)

// stubIEProxyConfig 替换"读 IE 代理配置"入口；测试结束恢复。
func stubIEProxyConfig(t *testing.T, cfg ieProxyConfig, err error) {
	t.Helper()
	old := readIEProxyConfig
	readIEProxyConfig = func() (ieProxyConfig, error) { return cfg, err }
	t.Cleanup(func() { readIEProxyConfig = old })
}

// proxyCall 记录假 WinHTTP 收到的入参，用来断言"用哪个探测地址、哪种 PAC 模式"。
type proxyCall struct {
	calls int
	probe string
	auto  autoProxyConfig
}

// stubProxyFor 替换"用 WinHTTP 解析某个 URL 的代理"入口；测试结束恢复。
//
// 测试绝不调用真实 WinHTTP：本机可能真的配了 PAC，跑真实现会让断言随机器漂移。
func stubProxyFor(t *testing.T, result proxyLookup, err error) *proxyCall {
	t.Helper()
	call := &proxyCall{}
	old := winHTTPProxyFor
	winHTTPProxyFor = func(probe string, auto autoProxyConfig) (proxyLookup, error) {
		call.calls++
		call.probe = probe
		call.auto = auto
		return result, err
	}
	t.Cleanup(func() { winHTTPProxyFor = old })
	return call
}

// ① 压过 ②：即使 WinINET 有静态代理，只要用户配了 PAC 就走 PAC（§7.1）。
func TestResolveUpstream_PACNamedProxy(t *testing.T) {
	const pacURL = "http://pac.internal.invalid/proxy.pac"
	stubIEProxyConfig(t, ieProxyConfig{AutoConfigURL: pacURL}, nil)
	call := stubProxyFor(t, proxyLookup{
		AccessType: winHTTPAccessTypeNamedProxy,
		Proxy:      "http=10.0.0.1:3128;https=10.0.0.2:3129",
	}, nil)

	endpoint, source, err := ResolveUpstream(UpstreamOptions{
		Settings:   Settings{ProxyEnable: 1, ProxyServer: "10.9.9.9:8080"},
		SavedProxy: "http://10.8.8.8:8080",
		ProbeURL:   testProbeURL,
	})
	if err != nil {
		t.Fatalf("ResolveUpstream 返回错误: %v", err)
	}
	if endpoint != "http://10.0.0.2:3129" {
		t.Errorf("endpoint = %q，期望 https 段优先的 http://10.0.0.2:3129", endpoint)
	}
	if source != UpstreamFromPAC {
		t.Errorf("source = %q，期望 pac", source)
	}
	if call.calls != 1 {
		t.Fatalf("WinHTTP 解析被调用 %d 次，期望 1 次", call.calls)
	}
	if call.probe != testProbeURL {
		t.Errorf("探测地址 = %q，期望 %q", call.probe, testProbeURL)
	}
	if call.auto.ConfigURL != pacURL || call.auto.AutoDetect {
		t.Errorf("PAC 模式 = %+v，期望仅 CONFIG_URL", call.auto)
	}
}

// 只有 fAutoDetect 时走 AUTO_DETECT(DHCP|DNS_A)；PAC 返回裸 host:port 也能用。
func TestResolveUpstream_PACAutoDetect(t *testing.T) {
	stubIEProxyConfig(t, ieProxyConfig{AutoDetect: true}, nil)
	call := stubProxyFor(t, proxyLookup{
		AccessType: winHTTPAccessTypeNamedProxy,
		Proxy:      " 127.0.0.1:8888 ",
	}, nil)

	endpoint, source, err := ResolveUpstream(UpstreamOptions{ProbeURL: testProbeURL})
	if err != nil {
		t.Fatalf("ResolveUpstream 返回错误: %v", err)
	}
	if endpoint != "http://127.0.0.1:8888" {
		t.Errorf("endpoint = %q，期望 http://127.0.0.1:8888", endpoint)
	}
	if source != UpstreamFromPAC {
		t.Errorf("source = %q，期望 pac", source)
	}
	if call.auto.ConfigURL != "" || !call.auto.AutoDetect {
		t.Errorf("PAC 模式 = %+v，期望仅 AUTO_DETECT", call.auto)
	}
}

// PAC 判定直连：给空串，但来源仍记 pac（§7.5 第 2 步：不把 PAC URL 交给子进程）。
func TestResolveUpstream_PACDirect(t *testing.T) {
	cases := []struct {
		name       string
		accessType int
	}{
		{"NO_PROXY", winHTTPAccessTypeNoProxy},
		{"默认访问类型", winHTTPAccessTypeDefaultProxy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubIEProxyConfig(t, ieProxyConfig{AutoConfigURL: "http://pac.internal.invalid/p.pac"}, nil)
			call := stubProxyFor(t, proxyLookup{AccessType: tc.accessType}, nil)

			endpoint, source, err := ResolveUpstream(UpstreamOptions{
				Settings:   Settings{ProxyEnable: 1, ProxyServer: "10.0.0.1:3128"},
				SavedProxy: "http://10.8.8.8:8080",
				ProbeURL:   testProbeURL,
			})
			if err != nil {
				t.Fatalf("ResolveUpstream 返回错误: %v", err)
			}
			if endpoint != "" {
				t.Errorf("endpoint = %q，期望空串（直连）", endpoint)
			}
			if source != UpstreamFromPAC {
				t.Errorf("source = %q，期望 pac", source)
			}
			if call.calls != 1 {
				t.Errorf("WinHTTP 解析被调用 %d 次，期望 1 次", call.calls)
			}
		})
	}
}

// ① 的失败一律报错（§7.2）：不静默降级成直连，也绝不回退到 ②。
func TestResolveUpstream_PACFailures(t *testing.T) {
	cases := []struct {
		name      string
		lookup    proxyLookup
		lookupErr error
		wantMsg   string
		secret    string
	}{
		{"WinHTTP 报错", proxyLookup{}, errors.New("WinHTTP 错误码 12180"), "PAC/WPAD 解析失败", ""},
		{"访问类型不支持", proxyLookup{AccessType: 4, Proxy: "10.0.0.2:8080"}, nil, "不支持的访问类型", "10.0.0.2"},
		{"NAMED_PROXY 但地址为空", proxyLookup{AccessType: winHTTPAccessTypeNamedProxy}, nil, "形状无效", ""},
		{"NAMED_PROXY 但只有 socks 项", proxyLookup{AccessType: winHTTPAccessTypeNamedProxy, Proxy: "socks=10.0.0.2:1080"}, nil, "形状无效", "10.0.0.2"},
		{"NAMED_PROXY 但端口越界", proxyLookup{AccessType: winHTTPAccessTypeNamedProxy, Proxy: "10.0.0.2:70000"}, nil, "形状无效", "10.0.0.2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubIEProxyConfig(t, ieProxyConfig{AutoConfigURL: "http://pac.internal.invalid/p.pac"}, nil)
			stubProxyFor(t, tc.lookup, tc.lookupErr)

			endpoint, source, err := ResolveUpstream(UpstreamOptions{
				Settings:   Settings{ProxyEnable: 1, ProxyServer: "10.0.0.1:3128"},
				SavedProxy: "http://10.8.8.8:8080",
				ProbeURL:   testProbeURL,
			})
			if err == nil {
				t.Fatal("期望报错，实际成功——静默降级是 §7.2 明确禁止的")
			}
			if !strings.Contains(err.Error(), tc.wantMsg) {
				t.Errorf("错误消息 %q 未包含 %q", err.Error(), tc.wantMsg)
			}
			if endpoint != "" {
				t.Errorf("出错时 endpoint = %q，期望空串", endpoint)
			}
			if source != UpstreamFromPAC {
				t.Errorf("source = %q，期望 pac（被尝试的那一级）", source)
			}
			if tc.secret != "" && strings.Contains(err.Error(), tc.secret) {
				t.Errorf("错误消息泄漏了代理地址: %q", err.Error())
			}
		})
	}
}

// 走 ① 时探测地址必须可用；不可用时在调用 WinHTTP 之前失败。
func TestResolveUpstream_PACRequiresProbeURL(t *testing.T) {
	cases := []struct {
		name  string
		probe string
	}{
		{"空探测地址", ""},
		{"非 http(s)", "ftp://example.invalid/"},
		{"缺少主机", "https:///path"},
		{"无法解析", "http://[::1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubIEProxyConfig(t, ieProxyConfig{AutoConfigURL: "http://pac.internal.invalid/p.pac"}, nil)
			call := stubProxyFor(t, proxyLookup{AccessType: winHTTPAccessTypeNamedProxy, Proxy: "10.0.0.1:3128"}, nil)

			endpoint, source, err := ResolveUpstream(UpstreamOptions{ProbeURL: tc.probe})
			if err == nil {
				t.Fatal("期望报错，实际成功")
			}
			if call.calls != 0 {
				t.Errorf("探测地址无效时仍调用了 WinHTTP %d 次", call.calls)
			}
			if endpoint != "" {
				t.Errorf("出错时 endpoint = %q，期望空串", endpoint)
			}
			if source != UpstreamFromPAC {
				t.Errorf("source = %q，期望 pac", source)
			}
			if tc.probe != "" && strings.Contains(err.Error(), tc.probe) {
				t.Errorf("错误消息泄漏了探测地址: %q", err.Error())
			}
		})
	}
}

// 读不到 IE 代理配置时按 §7.2 失败，且不猜"有没有 PAC"。
func TestResolveUpstream_ReadIEFails(t *testing.T) {
	stubIEProxyConfig(t, ieProxyConfig{}, errors.New("WinHTTP 错误码 5"))
	call := stubProxyFor(t, proxyLookup{AccessType: winHTTPAccessTypeNamedProxy, Proxy: "10.0.0.1:3128"}, nil)

	endpoint, source, err := ResolveUpstream(UpstreamOptions{
		Settings: Settings{ProxyEnable: 1, ProxyServer: "10.0.0.1:3128"},
		ProbeURL: testProbeURL,
	})
	if err == nil {
		t.Fatal("期望报错，实际成功")
	}
	if !strings.Contains(err.Error(), "IE 代理配置") {
		t.Errorf("错误消息 %q 未说明失败层级", err.Error())
	}
	if call.calls != 0 {
		t.Errorf("读失败后仍调用了 WinHTTP %d 次", call.calls)
	}
	if endpoint != "" || source != UpstreamFromPAC {
		t.Errorf("endpoint/source = %q/%q，期望空串/pac", endpoint, source)
	}
}

// ② 已启用的 WinINET 代理：https 段优先、其次 http 段、其次裸 host:port。
func TestResolveUpstream_WinINET(t *testing.T) {
	cases := []struct {
		name   string
		server string
		want   string
	}{
		{"https 段优先", "http=10.0.0.1:3128;https=10.0.0.2:3129", "http://10.0.0.2:3129"},
		{"只有 http 段", "ftp=10.0.0.3:21;http=10.0.0.1:3128", "http://10.0.0.1:3128"},
		{"裸 host:port", "10.0.0.1:3128", "http://10.0.0.1:3128"},
		{"带 scheme 的写法", "http://10.0.0.1:3128", "http://10.0.0.1:3128"},
		{"IPv6 字面量", "[::1]:8080", "http://[::1]:8080"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubIEProxyConfig(t, ieProxyConfig{}, nil)
			call := stubProxyFor(t, proxyLookup{}, nil) // ② 命中时不该用到 WinHTTP

			endpoint, source, err := ResolveUpstream(UpstreamOptions{
				Settings:   Settings{ProxyEnable: 1, ProxyServer: tc.server},
				SavedProxy: "http://10.9.9.9:9999",
				ProbeURL:   testProbeURL,
			})
			if err != nil {
				t.Fatalf("ResolveUpstream 返回错误: %v", err)
			}
			if endpoint != tc.want {
				t.Errorf("endpoint = %q，期望 %q", endpoint, tc.want)
			}
			if source != UpstreamFromWinINET {
				t.Errorf("source = %q，期望 wininet", source)
			}
			if call.calls != 0 {
				t.Errorf("② 命中时调用了 WinHTTP %d 次", call.calls)
			}
		})
	}
}

// ② 不成立时（未启用、只有 socks 等）继续往 ③。
func TestResolveUpstream_WinINETDeclined(t *testing.T) {
	cases := []struct {
		name     string
		settings Settings
	}{
		{"未启用代理", Settings{ProxyEnable: 0, ProxyServer: "10.0.0.1:3128"}},
		{"只有 socks 项", Settings{ProxyEnable: 1, ProxyServer: "socks=10.0.0.1:1080"}},
		{"端口越界", Settings{ProxyEnable: 1, ProxyServer: "10.0.0.1:70000"}},
		{"空值", Settings{ProxyEnable: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubIEProxyConfig(t, ieProxyConfig{}, nil)
			stubProxyFor(t, proxyLookup{}, nil)

			endpoint, source, err := ResolveUpstream(UpstreamOptions{
				Settings:   tc.settings,
				SavedProxy: "http://10.9.9.9:9999",
				ProbeURL:   testProbeURL,
			})
			if err != nil {
				t.Fatalf("ResolveUpstream 返回错误: %v", err)
			}
			if endpoint != "http://10.9.9.9:9999" || source != UpstreamFromSaved {
				t.Errorf("endpoint/source = %q/%q，期望 ③ 的 http://10.9.9.9:9999/saved", endpoint, source)
			}
		})
	}
}

// ③ 留底代理只接受显式 http://host:port；其它一律继续往 ④。
func TestResolveUpstream_Saved(t *testing.T) {
	cases := []struct {
		name    string
		saved   string
		want    string
		wantSrc UpstreamSource
	}{
		{"http 形状", "http://10.9.9.9:9999", "http://10.9.9.9:9999", UpstreamFromSaved},
		{"尾斜杠规范化", "http://10.9.9.9:9999/", "http://10.9.9.9:9999", UpstreamFromSaved},
		{"IPv6", "http://[::1]:1080", "http://[::1]:1080", UpstreamFromSaved},
		{"socks5 跳过", "socks5://10.9.9.9:1080", "", UpstreamDirect},
		{"裸 host:port 跳过", "10.9.9.9:9999", "", UpstreamDirect},
		{"带路径跳过", "http://10.9.9.9:9999/proxy", "", UpstreamDirect},
		{"带 userinfo 跳过", "http://user:pass@10.9.9.9:9999", "", UpstreamDirect},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubIEProxyConfig(t, ieProxyConfig{}, nil)
			stubProxyFor(t, proxyLookup{}, nil)

			endpoint, source, err := ResolveUpstream(UpstreamOptions{SavedProxy: tc.saved})
			if err != nil {
				t.Fatalf("ResolveUpstream 返回错误: %v", err)
			}
			if endpoint != tc.want || source != tc.wantSrc {
				t.Errorf("endpoint/source = %q/%q，期望 %q/%q", endpoint, source, tc.want, tc.wantSrc)
			}
		})
	}
}

// ④ 直连：什么都没有时给空串，不算失败。
func TestResolveUpstream_Direct(t *testing.T) {
	stubIEProxyConfig(t, ieProxyConfig{}, nil)
	stubProxyFor(t, proxyLookup{}, nil)

	endpoint, source, err := ResolveUpstream(UpstreamOptions{ProbeURL: testProbeURL})
	if err != nil {
		t.Fatalf("ResolveUpstream 返回错误: %v", err)
	}
	if endpoint != "" {
		t.Errorf("endpoint = %q，期望空串", endpoint)
	}
	if source != UpstreamDirect {
		t.Errorf("source = %q，期望 direct", source)
	}
}

// 代理串选择器（②与①共用）：https 段优先、其次 http 段、其次裸项；非 HTTP 项不算。
func TestSelectHTTPProxy(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  string
		ok    bool
	}{
		{"空值", "", "", false},
		{"裸 host:port", "127.0.0.1:7890", "http://127.0.0.1:7890", true},
		{"https 段优先", "http=10.0.0.1:3128;https=10.0.0.2:3129", "http://10.0.0.2:3129", true},
		{"顺序无关", "https=10.0.0.2:3129;http=10.0.0.1:3128", "http://10.0.0.2:3129", true},
		{"协议名大小写不敏感", "HTTPS=10.0.0.2:3129", "http://10.0.0.2:3129", true},
		{"只有 http 段", "http=10.0.0.1:3128", "http://10.0.0.1:3128", true},
		{"只有 socks 项", "socks=10.0.0.1:1080", "", false},
		{"socks 与 ftp 都不算", "socks=10.0.0.1:1080;ftp=10.0.0.2:21", "", false},
		{"http 段端口非法则不可用", "http=10.0.0.1:0", "", false},
		{"http 段形状非法则不可用", "http=bad:port", "", false},
		{"分段里的空项忽略", ";https=10.0.0.2:3129;", "http://10.0.0.2:3129", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := selectHTTPProxy(tc.value)
			if ok != tc.ok || got != tc.want {
				t.Errorf("selectHTTPProxy(%q) = %q/%v，期望 %q/%v", tc.value, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// 形状归一：输出只能是 http://host:port（IPv6 带方括号），拒绝 userinfo/路径/越界端口。
func TestNormalizeProxyEndpoint(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{"裸 host:port", "1.2.3.4:8080", "http://1.2.3.4:8080", false},
		{"两端空白", "  1.2.3.4:8080  ", "http://1.2.3.4:8080", false},
		{"http scheme", "http://1.2.3.4:8080", "http://1.2.3.4:8080", false},
		{"尾斜杠", "http://1.2.3.4:8080/", "http://1.2.3.4:8080", false},
		{"主机名", "proxy.local:3128", "http://proxy.local:3128", false},
		{"IPv6 裸字面量", "[::1]:8080", "http://[::1]:8080", false},
		{"IPv6 带 scheme", "http://[::1]:8080", "http://[::1]:8080", false},
		{"空值", "", "", true},
		{"缺端口", "1.2.3.4", "", true},
		{"端口为 0", "1.2.3.4:0", "", true},
		{"端口越界", "1.2.3.4:65536", "", true},
		{"端口带符号", "1.2.3.4:+8080", "", true},
		{"端口非数字", "1.2.3.4:http", "", true},
		{"https scheme 拒绝", "https://1.2.3.4:8080", "", true},
		{"socks5 scheme 拒绝", "socks5://1.2.3.4:1080", "", true},
		{"带 userinfo 拒绝", "http://user:pass@1.2.3.4:8080", "", true},
		{"带路径拒绝", "http://1.2.3.4:8080/proxy", "", true},
		{"带查询拒绝", "http://1.2.3.4:8080?x=1", "", true},
		{"带片段拒绝", "http://1.2.3.4:8080#f", "", true},
		{"IPv6 未加方括号拒绝", "::1:8080", "", true},
		{"主机含空白拒绝", "bad host:8080", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeProxyEndpoint(tc.input)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("normalizeProxyEndpoint(%q) = %q，期望报错", tc.input, got)
				}
				if got != "" {
					t.Errorf("出错时返回了地址 %q", got)
				}
				if strings.Contains(err.Error(), "1.2.3.4") {
					t.Errorf("错误消息泄漏了地址: %q", err.Error())
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeProxyEndpoint(%q) 报错: %v", tc.input, err)
			}
			if got != tc.want {
				t.Errorf("normalizeProxyEndpoint(%q) = %q，期望 %q", tc.input, got, tc.want)
			}
		})
	}
}

// 所有失败路径的错误消息都不得出现代理地址、PAC URL 或探测地址（§7.2 / W10）。
func TestResolveUpstream_ErrorsDoNotLeakAddresses(t *testing.T) {
	const (
		pacURL  = "http://pac.internal.invalid/proxy.pac"
		proxyXA = "10.0.0.2"
	)
	cases := []struct {
		name      string
		probe     string
		cfgErr    error
		lookup    proxyLookup
		lookupErr error
	}{
		{"WinHTTP 报错", testProbeURL, nil, proxyLookup{}, errors.New("WinHTTP 错误码 12180")},
		{"地址形状无效", testProbeURL, nil, proxyLookup{AccessType: winHTTPAccessTypeNamedProxy, Proxy: proxyXA + ":8080/"}, nil},
		{"访问类型不支持", testProbeURL, nil, proxyLookup{AccessType: 9, Proxy: proxyXA + ":8080"}, nil},
		{"探测地址非法", "ftp://" + testProbeHost + "/", nil, proxyLookup{}, nil},
		{"读配置失败", testProbeURL, errors.New("WinHTTP 错误码 5"), proxyLookup{}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stubIEProxyConfig(t, ieProxyConfig{AutoConfigURL: pacURL}, tc.cfgErr)
			stubProxyFor(t, tc.lookup, tc.lookupErr)

			_, _, err := ResolveUpstream(UpstreamOptions{ProbeURL: tc.probe})
			if err == nil {
				t.Fatal("期望报错，实际成功")
			}
			msg := err.Error()
			for _, secret := range []string{proxyXA, "pac.internal.invalid", testProbeHost} {
				if strings.Contains(msg, secret) {
					t.Errorf("错误消息含敏感内容 %q: %q", secret, msg)
				}
			}
		})
	}
}
