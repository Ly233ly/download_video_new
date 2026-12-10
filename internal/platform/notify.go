package platform

import (
	"fmt"
	"net/url"
	"strings"
)

const (
	// NotifyAppID 是本程序在 Windows 通知中心使用的 AppUserModelID（AUMID）。
	//
	// 必须是稳定的 ASCII 字符串：它同时是注册表键名与 PowerShell 回退路径使用的
	// 应用标识，改名会让历史通知与新通知在通知中心里分属两个应用。
	NotifyAppID = "LiudiDownloader.Desktop"

	// NotifyDisplayName 是通知中心里显示的应用名。
	//
	// 不能直接拿 NotifyAppID 顶上：go-toast 的 SetAppData 会把 AppID 原样写成
	// DisplayName，用户在通知中心看到的就是一串没有意义的标识符。
	NotifyDisplayName = "留底下载器"
)

// Notify 弹一条系统通知（Windows 原生 toast；B-810~B-812）。
//
// title 是通知标题，message 是正文；folder 非空时，用户点击通知会由 Windows
// 直接用 file:// 协议打开该文件夹（不经本进程，也不需要本进程常驻）。
//
// folder 为空表示"这条通知没有可打开的目标"：此时不设置任何激活目标，点击通知
// 什么也不会发生。
//
// **返回错误不等于通知没弹出来**：go-toast 先走 WinRT 的 COM 调用，失败时再用
// PowerShell 脚本回退弹一次，而这种情况下它仍然返回 COM 的错误（两个错误被
// errors.Join 合并）。调用方应把错误当作"结果未知"处理——记日志即可，不要弹
// 错误提示，也不要重试（重试会真的弹两条）。
//
// 通知不抢焦点、不阻塞调用方：toast 由系统在通知中心展示，只有用户点击才产生
// 交互。
func Notify(title, message, folder string) error {
	return sendNotification(title, message, folder)
}

// xmlAttrEscaper 转义 XML 属性值里必须转义的字符。
var xmlAttrEscaper = strings.NewReplacer(
	"&", "&amp;",
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&apos;",
)

// escapeXMLAttr 把字符串转义成可以直接放进 XML 属性值里的形态。
//
// 必须自己转义：go-toast 的模板用的是 text/template，模板里
// launch="{{.ActivationArguments}}" 是**裸属性**，库不做任何转义。
// 未转义的 & 与 " 会让整条 XML 解析失败，通知静默不出现。
func escapeXMLAttr(s string) string {
	return xmlAttrEscaper.Replace(s)
}

// sanitizeCDATA 去掉会提前结束 CDATA 段的文本。
//
// go-toast 的模板把标题与正文放在 <![CDATA[ ... ]]> 里，正文里出现 "]]>"
// 会让 XML 在那里被截断，整条通知解析失败。这里把它换成全角的 "＞"：
// 显示效果几乎一致，但不再破坏 CDATA 结构。
func sanitizeCDATA(s string) string {
	return strings.ReplaceAll(s, "]]>", "]] ＞")
}

// fileURI 把本地路径转成 file:// URI。
//
// 用 net/url 而不是手工拼字符串：路径里的空格、中文、"#"、"%" 必须百分号编码，
// 否则 Windows 打开的是错误的位置（"#" 会被当成片段分隔符，"%" 会被当成转义符）。
//
// 支持三种形态：
//   - 盘符路径 C:\a b\中文   → file:///C:/a%20b/%E4%B8%AD%E6%96%87
//   - 已是正斜杠的路径 C:/a/b  → 同上
//   - UNC 路径 \\server\share\x → file://server/share/x
//
// 其它形态（相对路径等）一律报错：通知的点击目标是文件夹，宁可不给也不能给错。
func fileURI(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", fmt.Errorf("通知目标路径为空")
	}
	// Windows 上两种分隔符混用很常见，先统一成正斜杠再判断形态。
	normalized := strings.ReplaceAll(trimmed, `\`, "/")

	if strings.HasPrefix(normalized, "//") {
		// UNC：//server/share/x → file://server/share/x
		rest := strings.TrimPrefix(normalized, "//")
		host := rest
		pathPart := ""
		if idx := strings.Index(rest, "/"); idx >= 0 {
			host = rest[:idx]
			pathPart = rest[idx:]
		}
		if host == "" {
			return "", fmt.Errorf("通知目标路径不是合法的 UNC 路径")
		}
		u := &url.URL{Scheme: "file", Host: host, Path: pathPart}
		return u.String(), nil
	}

	if hasDriveLetter(normalized) {
		// 盘符路径：file:///C:/...
		u := &url.URL{Scheme: "file", Path: "/" + normalized}
		return u.String(), nil
	}

	// /C:/a 这种"带根的盘符"写法也认。
	if strings.HasPrefix(normalized, "/") && hasDriveLetter(strings.TrimPrefix(normalized, "/")) {
		u := &url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(normalized, "/")}
		return u.String(), nil
	}

	return "", fmt.Errorf("通知目标路径必须是绝对路径")
}

// hasDriveLetter 判断路径是否以盘符开头（如 "C:/"）。
func hasDriveLetter(path string) bool {
	if len(path) < 2 || path[1] != ':' {
		return false
	}
	c := path[0]
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}
