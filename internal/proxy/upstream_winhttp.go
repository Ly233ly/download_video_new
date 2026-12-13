package proxy

// WinHTTP 调用（[06 §12 `W10`]）：只做两件事——
//
//  1. WinHttpGetIEProxyConfigForCurrentUser 取"当前用户有没有 PAC / 自动检测"；
//  2. WinHttpOpen + WinHttpGetProxyForUrl 解析某个探测地址的代理。
//
// 刻意**不解析**注册表里的 `DefaultConnectionSettings` 二进制块：那是 WinINET 的私有
// 结构，跨 Windows 版本字段含义会漂移，W10 选择 WinHTTP 官方 API 正是为了避开它。
//
// 句柄与内存都按文档收尾：HINTERNET 用 WinHttpCloseHandle 关；WinHTTP 返回的
// `lpszAutoConfigUrl` / `lpszProxy` / `lpszProxyBypass` 用 GlobalFree 释放。
// 指针一律走 *uint16（不需要 uintptr → unsafe.Pointer 的反向转换，go vet 保持干净）。

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WinHTTP 常量（winhttp.h）。
const (
	// 访问类型：WINHTTP_ACCESS_TYPE_DEFAULT_PROXY / NO_PROXY / NAMED_PROXY。
	// 0 与 1 都表示"没有代理"：0 是"按默认设置"，WinHttpGetProxyForUrl 用它表示直连结论。
	winHTTPAccessTypeDefaultProxy = 0
	winHTTPAccessTypeNoProxy      = 1
	winHTTPAccessTypeNamedProxy   = 3

	// WINHTTP_AUTOPROXY_* 与 WINHTTP_AUTO_DETECT_TYPE_*。
	winHTTPAutoProxyAutoDetect = 0x00000001
	winHTTPAutoProxyConfigURL  = 0x00000002
	winHTTPAutoDetectDHCP      = 0x00000001
	winHTTPAutoDetectDNSA      = 0x00000002
)

// winHTTPCurrentUserIEProxyConfig 对应 WINHTTP_CURRENT_USER_IE_PROXY_CONFIG。
type winHTTPCurrentUserIEProxyConfig struct {
	AutoDetect    int32 // BOOL
	AutoConfigURL *uint16
	Proxy         *uint16
	ProxyBypass   *uint16
}

// winHTTPAutoProxyOptions 对应 WINHTTP_AUTOPROXY_OPTIONS（字段顺序与对齐必须一致）。
type winHTTPAutoProxyOptions struct {
	Flags                 uint32
	AutoDetectFlags       uint32
	AutoConfigURL         *uint16
	Reserved              uintptr // LPVOID lpvReserved
	ReservedFlags         uint32  // DWORD  dwReserved
	AutoLogonIfChallenged int32   // BOOL
}

// winHTTPProxyInfo 对应 WINHTTP_PROXY_INFO。
type winHTTPProxyInfo struct {
	AccessType  uint32
	Proxy       *uint16
	ProxyBypass *uint16
}

var (
	winHTTPDLL = windows.NewLazySystemDLL("winhttp.dll")
	kernel32   = windows.NewLazySystemDLL("kernel32.dll")

	procWinHTTPOpen                           = winHTTPDLL.NewProc("WinHttpOpen")
	procWinHTTPCloseHandle                    = winHTTPDLL.NewProc("WinHttpCloseHandle")
	procWinHTTPGetIEProxyConfigForCurrentUser = winHTTPDLL.NewProc("WinHttpGetIEProxyConfigForCurrentUser")
	procWinHTTPGetProxyForUrl                 = winHTTPDLL.NewProc("WinHttpGetProxyForUrl")
	procGlobalFree                            = kernel32.NewProc("GlobalFree")
)

// readIEProxyConfigWinHTTP 读当前用户的 IE 代理配置。
//
// `fAutoDetect` 与 `lpszAutoConfigUrl` 就是 ① 的全部判据（W10），不再看别的来源。
func readIEProxyConfigWinHTTP() (ieProxyConfig, error) {
	var raw winHTTPCurrentUserIEProxyConfig
	ok, _, callErr := procWinHTTPGetIEProxyConfigForCurrentUser.Call(uintptr(unsafe.Pointer(&raw)))

	// 无论成败，Windows 都可能已经分配了字符串，一律释放后再返回。
	defer freeWinHTTPString(raw.AutoConfigURL)
	defer freeWinHTTPString(raw.Proxy)
	defer freeWinHTTPString(raw.ProxyBypass)

	if ok == 0 {
		return ieProxyConfig{}, winHTTPFailure(callErr)
	}
	return ieProxyConfig{
		AutoDetect:    raw.AutoDetect != 0,
		AutoConfigURL: strings.TrimSpace(windows.UTF16PtrToString(raw.AutoConfigURL)),
	}, nil
}

// winHTTPProxyForURL 用 WinHTTP 解析 probeURL 的代理。
//
// 两种模式互斥：有 ConfigURL 走 WINHTTP_AUTOPROXY_CONFIG_URL，否则走
// WINHTTP_AUTOPROXY_AUTO_DETECT + (DHCP | DNS_A)。返回的 AccessType 由调用方裁决——
// 只接受 NAMED_PROXY，失败即报错（W10：不静默）。
func winHTTPProxyForURL(probeURL string, auto autoProxyConfig) (proxyLookup, error) {
	probe, err := windows.UTF16PtrFromString(probeURL)
	if err != nil {
		return proxyLookup{}, errors.New("探测地址无法转换为宽字符")
	}
	agent, err := windows.UTF16PtrFromString("LiudiDownloader")
	if err != nil {
		return proxyLookup{}, errors.New("WinHTTP 代理名无法转换为宽字符")
	}

	session, _, callErr := procWinHTTPOpen.Call(
		uintptr(unsafe.Pointer(agent)),
		uintptr(winHTTPAccessTypeDefaultProxy),
		0, // 不使用固定上游：上游由 WinHttpGetProxyForUrl 决定
		0,
		0,
	)
	if session == 0 {
		return proxyLookup{}, winHTTPFailure(callErr)
	}
	defer func() { _, _, _ = procWinHTTPCloseHandle.Call(session) }()

	options := winHTTPAutoProxyOptions{
		// PAC 需要认证时允许用当前凭据，否则企业环境里连 PAC 都取不到。
		AutoLogonIfChallenged: 1,
	}
	switch {
	case auto.ConfigURL != "":
		configURL, err := windows.UTF16PtrFromString(auto.ConfigURL)
		if err != nil {
			return proxyLookup{}, errors.New("PAC 地址无法转换为宽字符")
		}
		options.Flags = winHTTPAutoProxyConfigURL
		options.AutoConfigURL = configURL
	case auto.AutoDetect:
		options.Flags = winHTTPAutoProxyAutoDetect
		options.AutoDetectFlags = winHTTPAutoDetectDHCP | winHTTPAutoDetectDNSA
	default:
		return proxyLookup{}, errors.New("未指定 PAC 解析方式")
	}

	var info winHTTPProxyInfo
	ok, _, callErr := procWinHTTPGetProxyForUrl.Call(
		session,
		uintptr(unsafe.Pointer(probe)),
		uintptr(unsafe.Pointer(&options)),
		uintptr(unsafe.Pointer(&info)),
	)
	// 失败时也可能已填了字符串：先释放再判断。
	defer freeWinHTTPString(info.Proxy)
	defer freeWinHTTPString(info.ProxyBypass)

	if ok == 0 {
		return proxyLookup{}, winHTTPFailure(callErr)
	}
	return proxyLookup{
		AccessType: int(info.AccessType),
		Proxy:      windows.UTF16PtrToString(info.Proxy),
	}, nil
}

// freeWinHTTPString 释放 WinHTTP 用 GlobalAlloc 分配的字符串（文档要求 GlobalFree）。
// 失败无法补救，只能忽略——泄漏一个短字符串不该让上游解析失败。
func freeWinHTTPString(p *uint16) {
	if p == nil {
		return
	}
	_, _, _ = procGlobalFree.Call(uintptr(unsafe.Pointer(p)))
}

// winHTTPFailure 把调用返回的错误归一成"只有错误码"的错误。
//
// 只带数字：错误消息里不能出现代理地址、PAC URL 或探测地址（§7.2 / W10）。
func winHTTPFailure(callErr error) error {
	var errno syscall.Errno
	if errors.As(callErr, &errno) && errno != 0 {
		return fmt.Errorf("WinHTTP 错误码 %d", uint32(errno))
	}
	return errors.New("WinHTTP 调用失败且未返回错误码")
}
