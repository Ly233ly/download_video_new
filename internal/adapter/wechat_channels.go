package adapter

// 视频号（微信视频号）的桌面侧内置处理器声明（[14 §5.7]、[14 §6.2] 契约 A-109）。
//
// **本处理器不解析下载**：视频号没有上游解析器（所以 `resolve.engine` 是 `builtin`
// 而不是 `yt-dlp`），媒体地址与解密上下文由桌面端**捕获会话**产出，经子进程协议回到父进程
// （[06 §2], [04 §5.3]）。因此这里既没有页面解析，也没有 `pageData` / `errors` 声明：
// 捕获侧的错误是协议错误码（`internal/wechat` 的 `Code*`），拿 yt-dlp 的错误文本去
// 猜映射没有依据（见 adapters/wechat-channels/README.md §3）。
//
// 这个文件存在的意义只有三件事：
//
//  1. 把 `resolve.builtin: "wechat_channels"` 注册成一个**真的存在**的处理器名；
//     加载器据此校验"声明指向的处理器确实存在、且属于本适配器"（A-109）；
//  2. 给捕获侧一个稳定的身份：适配器目录 `wechat-channels` ↔ 处理器名 `wechat_channels`；
//  3. 用注释把"为什么这里没有下载解析"钉在代码旁边，避免后来者往里补站点判断。
//
// **不写域名**（A-102）：要终止 TLS / 绕过代理的主机全部在
// `adapters/wechat-channels/adapter.json` 的 `capture.tlsHosts` / `capture.bypassHosts` 里，
// 捕获子系统通过 `Set.CaptureHosts()` 读取；代码里出现域名就等于多了一个事实源。

const (
	// wechatChannelsAdapterID 是唯一允许声明本处理器的适配器目录（A-109）。
	wechatChannelsAdapterID = "wechat-channels"
	// wechatChannelsBuiltinName 是 `adapter.json` 里 `resolve.builtin` 的取值。
	wechatChannelsBuiltinName = "wechat_channels"
)

func init() {
	registerBuiltin(BuiltinProcessor{
		Name:      wechatChannelsBuiltinName,
		AdapterID: wechatChannelsAdapterID,
		Summary:   "视频号：媒体地址来自桌面端捕获会话，处理器不解析下载，也不参与下载路径选择",
	})
}
