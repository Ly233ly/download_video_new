// Package adapter 加载并匹配站点适配器声明（[14](../docs/14-SITE-ADAPTERS.md)）。
//
// 本包只做三件事：**扫描** `adapters/` 的一级子目录、**解析并校验** `adapter.json`、
// 按主机名**匹配**出一个适配器。它不解析媒体地址（那是 yt-dlp 的职责，[14 §1.1]），
// 也不决定下载路径（[14 §5.2] 契约 A-118）。
//
// 校验刻意从严：`adapter.json` 是随程序分发的**内置**内容，拼错一个字段名、
// 目录名与 id 不一致、两个适配器抢同一个域名，都属于**程序自己的错误**——
// 必须在启动时立刻看得见，而不是变成"这个站点忽然抓不到了"（设计原则 2）。
package adapter

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// FileName 是每个适配器目录里声明文件的固定名字（[14 §3]）。
const FileName = "adapter.json"

// GenericID 是通用兜底适配器的 id（[14 §5.3] 第 3 条：都不匹配时使用它）。
const GenericID = "generic"

// allowedEntries 是适配器目录里允许出现的一级条目（[14 §3] 契约 A-103）。
// 多出来的文件会让"这个适配器到底带不带代码"变得说不清，因此直接拒绝。
var allowedEntries = map[string]bool{
	FileName:    true,
	"README.md": true,
	// L2 才有的两个：代码与夹具。
	"extension.js": true,
	"fixtures":     true,
}

// declarationTextMaxLen 是 `metadata.*.selectors` / `pageData.globals` /
// `pageData.scriptMarkers` 里单条文本的长度上限（[14 §5.5]，按字符数计）。
const declarationTextMaxLen = 200

// qualityLabelMaxLen 是 `pageData.streams[].qualityMap` 的值（画质标签）长度上限。
const qualityLabelMaxLen = 60

// pageDataHookMaxCount 是 `pageData.hooks` 的条数上限：一条 hook 对应一个页面接口，
// 正常一两条就够；一长串基本说明想写代码（A-101 口径）。
const pageDataHookMaxCount = 8

// pageDataRequestScriptMarkerMaxCount 是 `pageData.request.scriptMarkers` 的条数上限：
// 一条标记对应 HTML 里的一个内联 JSON 赋值，正常一两条就够（与 hooks 同一 A-101 口径）。
const pageDataRequestScriptMarkerMaxCount = 8

// pageDataRequestScriptMarkerMaxLen 是 `pageData.request.scriptMarkers` 里单条标记的
// 长度上限（字符数，[14 §5.5]）：标记只是脚本里的标识符片段，120 字符已远超实际需要。
const pageDataRequestScriptMarkerMaxLen = 120

// pageDataHookDivisorMax 是 `pageData.hooks[].durationDivisor` 的上限：毫秒换算
// 到秒是 1000，再大没有实际意义；0 与缺省表示 1（与扩展侧同口径）。
const pageDataHookDivisorMax = 1e9

// pageDataHookTitleTemplateMaxPlaceholders 是 `pageData.hooks[].titleTemplate`
// 里 `{path}` 占位的条数上限：标题模板只是「作者 + 文案」级别的拼接，4 个足够。
const pageDataHookTitleTemplateMaxPlaceholders = 4

// pageDataHookTitlePlaceholderMaxLen 是标题模板里单个 `{path}` 占位的长度上限：
// 页面路径正常一二十字符，120 已远超实际需要。
const pageDataHookTitlePlaceholderMaxLen = 120

// extPattern 是 `pageData.streams[].ext` 的合法形态：小写字母与数字，1~8 位。
var extPattern = regexp.MustCompile(`^[a-z0-9]{1,8}$`)

// unboundStreamRoleMaxCount 是 `capture.unboundStreamRoles` 的条数上限。
// 规则是按地址特征分轨的兜底声明，正常一两条就够；一长串基本说明想写代码。
const unboundStreamRoleMaxCount = 16

// unboundStreamMatchMaxLen 是 `capture.unboundStreamRoles[].match` 的长度上限（字符数）。
const unboundStreamMatchMaxLen = 200

// catalogContainerMaxLen 是 `capture.catalogContainer` 的长度上限（字符数）。
// 选择器不是文案，正常几行内就能写完；超长基本说明写错了字段。
const catalogContainerMaxLen = 200

// Adapter 是一份适配器声明的解析结果，字段与 `adapter.json` 一一对应。
type Adapter struct {
	// ID 必须等于其目录名（契约 A-114）。
	ID string `json:"id"`
	// Name 是界面展示名。
	Name string `json:"name"`
	// Version 是该适配器自身的修订号，与产品版本**不绑定**（[14 §12] SA3）。
	Version int `json:"version"`
	// UpdatedFor 是最后按真实页面核对的时间（`YYYY-MM`）；从未核对为 null。
	UpdatedFor *string `json:"updatedFor"`
	// Surface 标记适配器服务哪一端（[14 §5.7] 契约 A-123）：空串与 `extension` 等价，
	// 只服务扩展侧的声明式发现；`capture` 只服务桌面端捕获子系统——
	// 不进 `extension/site-adapters.json`，也不参与下载路径选择。
	Surface string `json:"surface"`
	// Match 决定"这个适配器管哪些地址"。
	Match Match `json:"match"`
	// Identity 描述"页面上的视频身份怎么取"。
	Identity *Identity `json:"identity"`
	// Capture 描述"候选在页面哪里、选哪个播放器"。
	Capture *Capture `json:"capture"`
	// Title 描述候选标题怎么拼。
	Title *Title `json:"title"`
	// Metadata 描述"标题/昵称/封面从页面上哪里取"（[14 §5.5]）。
	Metadata *Metadata `json:"metadata"`
	// PageData 描述"页面内 JSON 里的流目录"（[14 §5.5]）。
	PageData *PageData `json:"pageData"`
	// Resolve 描述"页面地址交给谁解析"。
	Resolve *Resolve `json:"resolve"`
	// Errors 是上游错误到用户提示的映射，按顺序匹配、首个命中生效。
	Errors []ErrorRule `json:"errors"`
	// CodeReason 是 L2 的理由；有 extension.js 时必填（契约 A-101）。
	CodeReason *string `json:"codeReason"`
}

// Match 是主机匹配规则。
type Match struct {
	// Hosts 支持 `*.` 前缀通配；不写协议、不写路径。
	Hosts []string `json:"hosts"`
	// Priority 越大越优先（generic 为 0）。
	Priority int `json:"priority"`
}

// Identity 是页面身份规则。
type Identity struct {
	URLRules   []URLRule `json:"urlRules"`
	DOMSignals []string  `json:"domSignals"`
	// Canonical 是 `{id}` 占位符形式的规范地址。
	Canonical string `json:"canonical"`
	// RequireID 为真时取不到 ID 就丢弃候选。
	RequireID bool `json:"requireId"`
}

// URLRule 是一条身份规则，三种形态之一：
//
//   - 路径规则：`path` 匹配 `location.pathname`；
//   - 查询参数规则：取 `query` 命名的参数，可选 `pattern` 校验其取值；
//   - 文本规则：只有 `pattern`，作用于**任意字符串信号**（页面地址、DOM 信号值、
//     类名等），用于「整串就是 ID」或「ID 藏在类名里」这类页面形态。
//
// 三者都按声明顺序尝试，先命中者胜（[14 §5.4]）。
type URLRule struct {
	// Path 是匹配 `location.pathname` 的正则。
	Path string `json:"path"`
	// Query 是查询参数名。
	Query string `json:"query"`
	// Pattern 是 Query 取值的正则；没有 `path`/`query` 时是文本规则的正则。
	Pattern string `json:"pattern"`
	// ID 是 ID 的取值表达式（`$1`、`$0`）。
	ID string `json:"id"`
}

// Capture 是候选发现规则。
type Capture struct {
	Containers       []string `json:"containers"`
	PrimarySelection string   `json:"primarySelection"`
	// AllowDirectStream 与 RequireBlobSource 是**放宽或收紧通用约束的唯一入口**。
	AllowDirectStream bool `json:"allowDirectStream"`
	RequireBlobSource bool `json:"requireBlobSource"`
	// AllowUnboundStream 声明"本站的媒体地址只出现在网络请求里"：页面内联数据
	// （`pageData`）拿不到、DOM 里也只是 blob，扩展因此允许把**无法归属到播放器**
	// 的裸媒体请求当成候选提交（[14 §5.6]；B 站实测：`__playinfo__` 已不再内联，
	// 只有播放器发出的 `.m4s` 请求可见）。未声明时保持 B-205 的原行为。
	AllowUnboundStream bool `json:"allowUnboundStream"`
	// UnboundStreamRoles 声明"裸流请求的地址特征 → 轨道角色"（[14 §5.6]）。
	// 裸流没有页面元数据可依，扩展原本按响应 MIME 推断 video/audio；但部分 CDN
	// 把音频轨也回成 `video/mp4`（B 站 PCDN 实测），MIME 推断会把音频当视频提交，
	// 产物因此没有视频流（`output_no_video`）。这里按顺序用 `match` 匹配媒体 URL 的
	// **pathname**，首个命中生效；未命中才回退 MIME 推断。声明了它就必须同时声明
	// allowUnboundStream（契约 A-119：写了就起作用）。
	UnboundStreamRoles []UnboundStreamRole `json:"unboundStreamRoles"`
	// IgnoreUnboundStream 声明"本站的裸流请求一律不进候选"（[14 §5.6]）：抖音精选的
	// CDN 请求是当前视频的分片与音轨，重复上报只会淹没页面解析候选。只在
	// allowUnboundStream 为真时有意义（写了就起作用）。
	IgnoreUnboundStream bool `json:"ignoreUnboundStream"`
	// Catalog 声明"本页是信息流列表"（[14 §5.6]）：每张卡片容器里的播放器都是
	// 独立内容，扩展不按 primarySelection 只取主播放器，而是逐卡上报候选。
	// 滚动/切换视频因此能持续新增，而不是永远只有第一条。
	Catalog bool `json:"catalog"`
	// CatalogContainer 是信息流卡片的容器选择器（配合 Catalog）。未声明表示
	// 不强求容器，页面上所有可播放的播放器都参与上报。
	CatalogContainer string `json:"catalogContainer"`
	// TLSHosts / BypassHosts 是**只由捕获子系统读取**的两组主机（[14 §5.7]）：
	// 前者要在本机代理上终止 TLS（注入 bridge / 插桩脚本），后者既不终止 TLS、
	// 又要写入系统代理绕过列表（媒体 CDN 直连，B-704）。
	// 只允许出现在 `surface: "capture"` 的适配器上（契约 A-123），形态与
	// `match.hosts` 同一口径（支持 `*.` 前缀通配）；扩展不消费、生成器不抽取，
	// 也不参与 P1~P6 的下载路径选择（契约 A-118）。
	TLSHosts    []string `json:"tlsHosts"`
	BypassHosts []string `json:"bypassHosts"`
}

// UnboundStreamRole 是裸流分轨声明里的一条（[14 §5.6]）。
type UnboundStreamRole struct {
	// Match 是匹配媒体 URL pathname 的正则，两端共用 RE2/JS 的公共方言。
	Match string `json:"match"`
	// Role 只允许 `video` / `audio` / `subtitle`（未知取值在加载期报错，[14 §5.6]）。
	// `subtitle` 是旁挂交付（[05 §4.3]）：裸流没有 MIME 可依，扩展侧要求媒体地址后缀
	// 是字幕扩展名（srt / vtt / ass / ssa / ttml），否则该规则不命中、落回 MIME 推断，
	// 普通视频/音频流因此不会被误判成字幕。
	Role string `json:"role"`
}

// Title 是候选标题规则。
type Title struct {
	Template string `json:"template"`
	Fallback string `json:"fallback"`
}

// Metadata 是页面元数据的取值声明（[14 §5.5]）：候选标题的 `{nickname}` /
// `{description}` 与封面分别从页面上哪里取。三个子键都是可选的，
// 但**声明了哪个就必须给它 selectors**（契约 A-119：写了就起作用）。
type Metadata struct {
	// Nickname 填 `title.template` 的 `{nickname}`。
	Nickname *MetadataField `json:"nickname"`
	// Description 填 `title.template` 的 `{description}`。
	Description *MetadataField `json:"description"`
	// Cover 是候选封面链的最高优先级来源。
	Cover *MetadataField `json:"cover"`
}

// MetadataField 是一个元数据字段的取值声明。
type MetadataField struct {
	// Selectors 是取值选择器，按声明顺序取第一个非空结果。
	Selectors []string `json:"selectors"`
	// Attribute 是取值属性；缺省（空串）视为 `text`（`textContent`），
	// 其余白名单见 [14 §5]。这里**保留原值不归一化**：声明怎么写的，
	// 两端（Go 与扩展）就按同一份原文各自解释缺省。
	Attribute string `json:"attribute"`
}

// PageData 描述"页面自己已经拿到的播放清单"（[14 §5.5]）。
//
// 产品端只消费 globals / scriptMarkers 这条"页面内 JSON 直读"通道；jsonScripts
// 与 request 是 2026-11-30 增补的**扩展侧**通道（扩展先读内联 JSON、再请求站点
// API 拿到直链）。产品端不执行这段请求，但声明是两端共享的事实源，字段必须保留
// 并参与结构校验——否则严格解析会拒绝扩展侧声明（契约 A-105）。
type PageData struct {
	// Globals 是允许只读读取的页面全局名（点路径，如 `a.b`）。
	Globals []string `json:"globals"`
	// ScriptMarkers 是内联脚本里的赋值标记；全局取不到时按括号配平抽 JSON。
	ScriptMarkers []string `json:"scriptMarkers"`
	// JsonScripts 是页面内联 JSON 脚本的 id（如 `__NEXT_DATA__`），由扩展端
	// 读取并解析（[14 §5.5]）。产品端不消费。
	JsonScripts []string `json:"jsonScripts"`
	// ItemsPath 是可选的「容器拆分」路径：页面数据是一个列表容器（如流式 feed）
	// 时，先取出元素数组，下面的 *Paths 与 streams[].path 都**相对每个元素**解析，
	// 每个元素产出自己的 groupKey。为空表示整段响应当单条媒体（旧行为）。
	ItemsPath string `json:"itemsPath"`
	// TitlePaths / CoverPaths / GroupKeyPaths / DRMPaths / DurationPaths 是对
	// 取到的页面 JSON 求值的路径（`a.b`、`a[]`、`a[0]`），第一个非空结果生效。
	TitlePaths    []string `json:"titlePaths"`
	CoverPaths    []string `json:"coverPaths"`
	GroupKeyPaths []string `json:"groupKeyPaths"`
	DRMPaths      []string `json:"drmPaths"`
	DurationPaths []string `json:"durationPaths"`
	// Request 是「页面 API 二次请求」声明（[14 §5.5]），由扩展端渲染并执行
	// 只读 GET；产品端不执行，只做结构校验。
	Request *PageDataRequest `json:"request"`
	// Streams 是流目录，至少一条（否则这段声明产不出任何候选，A-119）。
	Streams []StreamDecl `json:"streams"`
	// Hooks 是「页面 hook 通道」声明（[14 §5.5] 的扩展）：页面自己发出的签名接口
	// 响应只有页面能拿到，扩展在 MAIN world 拦截后按本段声明取直链。产品端不执行，
	// 只做结构校验——声明是两端共享的事实源（契约 A-105）。
	Hooks []PageDataHook `json:"hooks"`
}

// PageDataRequest 是 pageData 的「页面 API 二次请求」声明（[14 §5.5]）。
//
// 扩展端先从页面内联 JSON（pageData.jsonScripts）取模板参数，渲染 URL 后发
// 只读 GET，再把响应里按 streams[] 声明的流目录变成候选。产品端 page 解析
// 不执行这段请求，只校验它「结构上可读」——执行与降级语义在扩展侧
// （[14 §5.5] 与 tests/js/test_adapter_<id>.js）。
type PageDataRequest struct {
	// URL 是请求地址模板，`{name}` 占位来自 Params 里声明的页面 JSON 取值。
	// 主机必须落在 match.hosts 之内（与 identity.canonical 同一安全口径）。
	URL string `json:"url"`
	// Params 是模板参数的取值路径（`a.b`、`a[0]`）。
	Params map[string]string `json:"params"`
	// Headers 是这次请求要带的头；MediaHeaders 会附到候选上作为下载头。
	Headers      map[string]string `json:"headers"`
	MediaHeaders map[string]string `json:"mediaHeaders"`
	// HTML 为真表示响应是 HTML 文档而不是 JSON（[14 §5.5] 的扩展）：扩展端不把
	// 响应当 JSON 解析，而是按 ScriptMarkers 在 HTML 文本里抽出内联 JSON（如
	// Vimeo 播放器页的 `window.playerConfig = {...}`）。默认（false）按 JSON 解析。
	// 声明写错会让扩展侧静默产不出数据，所以产品端加载期一并校验它与
	// ScriptMarkers 的搭配（A-119：写了就起作用）；运行期失败由扩展侧降级为
	// 没有这段声明（A-122）。
	HTML bool `json:"html"`
	// ScriptMarkers 是 HTML 文档里的赋值标记（如 `playerConfig`）：HTML 模式下
	// 扩展按括号配平从脚本文本抽出 JSON，最多 8 条、每条不超过 120 字符。
	// JSON 响应下当前没有消费方，但允许声明（留给「JSON 内容里再找标记」的形态）——
	// 声明是两端共享的事实源，产品端仍校验其结构（A-105）。
	ScriptMarkers []string `json:"scriptMarkers"`
	// Credentials 是这次跨域 GET 的凭据口径：只允许 ""、"omit"、"include"。
	// 缺省（空串）与 "omit" 等价，不带浏览器会话 Cookie；"include" 让浏览器带上
	// 它在该站点的会话 Cookie（Vimeo 部分视频匿名访问播放器页返回 401，带 Cookie
	// 才 200）。声明里仍不含任何 Cookie 与签名参数（A-107），这里只是允许浏览器
	// 使用用户自己的会话；取值非法在加载期报错（A-119）。
	Credentials string `json:"credentials"`
	// TitleTemplate 是可选的标题模板（与 hooks[].titleTemplate 同口径）：响应是单条
	// 媒体时用 `{path}` 拼「作者 · 文案」；空串表示只用 TitlePaths。产品端只校验结构。
	TitleTemplate string `json:"titleTemplate"`
	// TitlePaths / CoverPaths / GroupKeyPaths / DRMPaths / DurationPaths 是对
	// **响应 JSON** 求值的路径，第一个非空结果生效。DRMPaths 与 pageData.drmPaths
	// 同一语义：路径命中即视为 DRM（扩展不下载、不绕过）。
	TitlePaths    []string `json:"titlePaths"`
	CoverPaths    []string `json:"coverPaths"`
	GroupKeyPaths []string `json:"groupKeyPaths"`
	DRMPaths      []string `json:"drmPaths"`
	DurationPaths []string `json:"durationPaths"`
	// Streams 是响应里的流目录，至少一条。
	Streams []StreamDecl `json:"streams"`
}

// StreamDecl 是流目录里的一条流（[14 §5.5]）。
type StreamDecl struct {
	// Role 只允许 `video` / `audio` / `subtitle`（未知取值在加载期报错，[14 §5.5]）；
	// 带 role 的候选不是传输分片（[07]）。`subtitle` 与音视频流同形状，桌面端按
	// `kind = subtitle` 独立成轨、旁挂交付（[05 §4.3]）。
	Role string `json:"role"`
	// Path 是按 `path` 迭代数组的路径（`a.b[]`、`a.b[0]`）。与 DashPath 至少写一个；
	// 写了 Path 就要写 URLPaths。
	Path string `json:"path"`
	// DashPath 指向一个 DASH MPD **字符串**（如 `video_dash_manifest`）；解析出的
	// Representation 优先于 Path，解析失败/零候选时回退 Path。可为空。
	DashPath string `json:"dashPath"`
	// URLPaths 是按序取第一个非空地址的路径。
	URLPaths []string `json:"urlPaths"`
	// IDPath 是取画质标识的路径；它取的是**标量**，因此不得含下标。
	IDPath string `json:"idPath"`
	// SizePath 是取文件大小的路径（标量）；扩展侧用它填候选大小，产品端不消费。
	SizePath string `json:"sizePath"`
	// QualityMap 把 IDPath 取到的值映射成画质标签。
	QualityMap map[string]string `json:"qualityMap"`
	// Ext 是后缀；缺省（空串）按地址推断。
	Ext string `json:"ext"`
}

// PageDataHook 是 pageData 的「页面 hook 通道」声明（[14 §5.5] 的扩展）。
//
// 有些站点的直链只出现在页面自己发出的签名接口响应里（请求带页面 JS 生成的签名，
// 扩展无法复现，纯 HTTP 请求被拒绝）。扩展在 MAIN world、document_start 注入的
// hook 拦截命中 URLPattern 的 JSON 响应并 postMessage 给内容脚本，再按本段声明
// 提取媒体直链。产品端不执行 hook，只做结构校验——声明是两端共享的事实源（A-105）。
type PageDataHook struct {
	// URLPattern 是响应地址里必须出现的子串；为空则这段声明永远触发不了。
	URLPattern string `json:"urlPattern"`
	// ItemsPath 是可选的「容器拆分」路径：响应是 feed 容器时逐元素产出候选，
	// 下面各路径与 streams[].path 都相对每个元素解析。为空表示整段响应一条媒体。
	ItemsPath string `json:"itemsPath"`
	// TitlePaths / CoverPaths / GroupKeyPaths / DRMPaths / DurationPaths 是对
	// **响应 JSON** 求值的路径，第一个非空结果生效。DRMPaths 与 pageData.drmPaths
	// 同一语义：路径命中即视为 DRM（扩展不下载、不绕过）。
	TitlePaths []string `json:"titlePaths"`
	// TitleTemplate 是可选的标题模板（[14 §5.5]，2026-12-05 增补）：`{path}` 占位
	// 按响应 JSON 求值，元素取不到时回退父对象（轮播内层用）；模板按 `·` 分段、
	// 空段丢弃。扩展侧消费，产品端只校验结构（≤200 字符、占位 ≤4 个且是合法路径）。
	TitleTemplate string   `json:"titleTemplate"`
	CoverPaths    []string `json:"coverPaths"`
	GroupKeyPaths []string `json:"groupKeyPaths"`
	DRMPaths      []string `json:"drmPaths"`
	DurationPaths []string `json:"durationPaths"`
	// DurationDivisor 把声明里的时长换算成秒（毫秒声明 1000）；0 与缺省表示 1。
	DurationDivisor float64 `json:"durationDivisor"`
	// Streams 是响应里的流目录，至少一条（否则这段声明产不出候选，A-119）。
	Streams []StreamDecl `json:"streams"`
}

// Resolve 是解析引擎声明。
type Resolve struct {
	// Engine 目前只允许 `yt-dlp` 与 `builtin`。
	Engine string `json:"engine"`
	// Builtin 在 Engine 为 `builtin` 时必填（[14 §6.2]）。
	Builtin              string `json:"builtin"`
	RequiresFreshCookies bool   `json:"requiresFreshCookies"`
	CanonicalizePageURL  bool   `json:"canonicalizePageUrl"`
}

// ErrorRule 把上游错误片段翻译成面向用户的提示。
type ErrorRule struct {
	Match   string `json:"match"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Set 是加载完成、已校验过的适配器集合。
type Set struct {
	adapters []Adapter
}

// Load 扫描 root 下的一级子目录并加载全部适配器。
//
// 任何一份声明坏掉都返回错误并**指出路径**（契约 A-116）——静默跳过会表现成
// "这个站点突然抓不到了"，用户与开发者都无从排查。
func Load(root string) (*Set, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("读取适配器目录失败：%w", err)
	}

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			names = append(names, entry.Name())
		}
	}
	// 固定顺序：冲突报错与匹配结果不该随文件系统的枚举顺序变化。
	sort.Strings(names)

	set := &Set{}
	for _, name := range names {
		loaded, err := loadOne(filepath.Join(root, name), name)
		if err != nil {
			return nil, err
		}
		set.adapters = append(set.adapters, *loaded)
	}
	if len(set.adapters) == 0 {
		return nil, fmt.Errorf("适配器目录 %s 下没有任何适配器", root)
	}
	if err := checkHostConflicts(set.adapters); err != nil {
		return nil, err
	}
	return set, nil
}

func loadOne(dir, name string) (*Adapter, error) {
	if err := checkEntries(dir, name); err != nil {
		return nil, err
	}

	path := filepath.Join(dir, FileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("适配器 %s 无法读取 %s：%w", name, path, err)
	}

	var a Adapter
	decoder := json.NewDecoder(bytes.NewReader(raw))
	// 禁用未知字段：拼错 `prority` 这类错字必须当场报错，而不是安静地按默认值生效。
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&a); err != nil {
		return nil, fmt.Errorf("适配器声明解析失败 %s：%w", path, err)
	}
	if err := a.validate(dir, name); err != nil {
		return nil, err
	}
	return &a, nil
}

// checkEntries 执行契约 A-103：目录里只允许出现约定的文件名。
func checkEntries(dir, name string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("适配器 %s 目录无法读取：%w", dir, err)
	}
	for _, entry := range entries {
		if !allowedEntries[entry.Name()] {
			return fmt.Errorf("适配器 %s 目录里出现了不允许的条目 %s（[14 §3] A-103 只允许 %s、README.md、extension.js、fixtures/）",
				name, filepath.Join(dir, entry.Name()), FileName)
		}
	}
	return nil
}

// validate 校验一份声明。dir 是完整目录路径，dirName 是它的名字（id 必须等于它）。
func (a *Adapter) validate(dir, dirName string) error {
	if a.ID == "" {
		return fmt.Errorf("适配器 %s 的 %s 缺少 id 字段（契约 A-114：id 必须等于目录名）", dirName, FileName)
	}
	if a.ID != dirName {
		return fmt.Errorf("适配器声明 %s 的 id 是 %q，而目录名是 %q——两者必须一致（契约 A-114）",
			filepath.Join(dir, FileName), a.ID, dirName)
	}
	if a.Name == "" {
		return fmt.Errorf("适配器 %s 缺少 name 字段", a.ID)
	}
	if a.Version < 1 {
		return fmt.Errorf("适配器 %s 的 version 必须是正整数，实际 %d", a.ID, a.Version)
	}
	if len(a.Match.Hosts) == 0 {
		return fmt.Errorf("适配器 %s 的 match.hosts 为空——至少要有一条匹配规则", a.ID)
	}
	if a.Match.Priority < 0 {
		return fmt.Errorf("适配器 %s 的 match.priority 不得为负，实际 %d", a.ID, a.Match.Priority)
	}
	for _, host := range a.Match.Hosts {
		if err := checkHostPattern(a.ID, host); err != nil {
			return err
		}
	}
	if a.Identity != nil {
		for _, rule := range a.Identity.URLRules {
			if rule.ID == "" {
				return fmt.Errorf("适配器 %s 的某条 identity.urlRules 缺少 id 取值表达式", a.ID)
			}
			if rule.Path == "" && rule.Query == "" && rule.Pattern == "" {
				return fmt.Errorf("适配器 %s 的某条 identity.urlRules 既没有 path、query，也没有 pattern（[14 §5.4]）", a.ID)
			}
			if rule.Path != "" && rule.Query != "" {
				return fmt.Errorf("适配器 %s 的某条 identity.urlRules 同时声明了 path 与 query（[14 §5.4]）", a.ID)
			}
			// 正则的方言必须是两端都能接受的：桌面端是 Go 的 RE2，扩展端是 JS 的 RegExp。
			// 用不了 lookahead、反向引用这类只有一边支持的东西，所以**在这里编译一次**，
			// 编不过就启动失败——否则会变成"只有浏览器里抓不到"这种看不见的错。
			for _, pattern := range []string{rule.Path, rule.Pattern} {
				if pattern == "" {
					continue
				}
				if _, err := regexp.Compile(pattern); err != nil {
					return fmt.Errorf("适配器 %s 的 identity.urlRules 里正则 %q 无法编译（两端共用方言，[14 §5.4]）：%w",
						a.ID, pattern, err)
				}
			}
		}
	}
	if a.Capture != nil {
		switch a.Capture.PrimarySelection {
		case "", "current-player", "first", "all":
		default:
			return fmt.Errorf("适配器 %s 的 capture.primarySelection 取值 %q 不在 current-player / first / all 之内（[14 §5.1]）",
				a.ID, a.Capture.PrimarySelection)
		}
		if err := a.validateUnboundStreamRoles(); err != nil {
			return err
		}
		if err := a.validateCatalog(); err != nil {
			return err
		}
	}
	// `metadata` / `pageData` 是阶段 3 增补的两段展示与发现声明（[14 §5.5]）。
	if err := a.validateMetadata(); err != nil {
		return err
	}
	if err := a.validatePageData(); err != nil {
		return err
	}
	// `surface` 与两组捕获主机（[14 §5.7] 契约 A-123）：取值非法、或把捕获主机写在
	// 下载适配器上，都在加载期报错——那是"声明看起来有效、实际不生效"的形态。
	if err := a.validateSurface(); err != nil {
		return err
	}
	if a.Resolve != nil {
		switch a.Resolve.Engine {
		case "", "yt-dlp":
		case "builtin":
			if a.Resolve.Builtin == "" {
				return fmt.Errorf("适配器 %s 的 resolve.engine 是 builtin，但没有写 resolve.builtin（[14 §5]）", a.ID)
			}
			// 契约 A-109：内置处理器必须已登记，且登记在本适配器目录下。
			if err := checkBuiltinProcessor(a.ID, a.Resolve.Builtin); err != nil {
				return err
			}
		default:
			return fmt.Errorf("适配器 %s 的 resolve.engine 取值 %q 不在 yt-dlp / builtin 之内（[14 §5]）", a.ID, a.Resolve.Engine)
		}
	}
	// L2 的两条硬要求：有代码就必须说明为什么不能用声明表达（A-101），
	// 且代码只能待在这个目录里（A-102，由 A-103 的文件白名单保证）。
	if hasExtension(dir) && (a.CodeReason == nil || strings.TrimSpace(*a.CodeReason) == "") {
		return fmt.Errorf("适配器 %s 带 extension.js，但没有填 codeReason（契约 A-101：能用声明表达的禁止写代码）", a.ID)
	}
	// 契约 A-119：声明必须**写了就起作用**。下面三条都是"写了却不起作用"的形态，
	// 它们不会报错、只会静默失效，正是最难查的那种问题。
	for _, rule := range a.Errors {
		if strings.TrimSpace(rule.Code) == "" || strings.TrimSpace(rule.Message) == "" {
			return fmt.Errorf("适配器 %s 的 errors 里有一条缺少 code 或 message（契约 A-119）：%s",
				a.ID, describeErrorRule(rule))
		}
	}
	if a.Identity != nil && strings.TrimSpace(a.Identity.Canonical) != "" {
		if err := checkCanonicalTemplate(a.ID, a.Identity.Canonical, a.Match.Hosts); err != nil {
			return err
		}
	}
	return nil
}

// validateCatalog 校验信息流列表声明（`capture.catalog` / `catalogContainer`，[14 §5.6]）。
//
// 两个字段只在 `catalog` 为真时有意义：单独写 `catalogContainer` 说明作者以为
// 它在起作用，实际不会（契约 A-119），所以直接报错而不是默默忽略。
func (a *Adapter) validateCatalog() error {
	selector := strings.TrimSpace(a.Capture.CatalogContainer)
	if !a.Capture.Catalog {
		if selector != "" {
			return fmt.Errorf("适配器 %s 声明了 capture.catalogContainer，但没声明 capture.catalog（契约 A-119：不逐卡上报时容器选择器不会生效）", a.ID)
		}
		return nil
	}
	if selector == "" {
		return nil
	}
	if len([]rune(selector)) > catalogContainerMaxLen {
		return fmt.Errorf("适配器 %s 的 capture.catalogContainer 超过 %d 字符（[14 §5.6]）",
			a.ID, catalogContainerMaxLen)
	}
	if strings.ContainsAny(selector, "\r\n\x00") {
		return fmt.Errorf("适配器 %s 的 capture.catalogContainer 含换行或空字节（[14 §5.6]）", a.ID)
	}
	return nil
}

// validateUnboundStreamRoles 校验 `capture.unboundStreamRoles`（[14 §5.6]）。
//
// 与 identity.urlRules 同理：正则必须是两端都能编译的方言，编不过就在这里失败，
// 否则会变成"只有浏览器里分错轨"这种看不见的错。
// 角色取值域是 `video` / `audio` / `subtitle`（与扩展侧 `unboundStreamRoleOf` 一致），
// 其余取值一律拒绝——放宽成任意字符串会让声明看起来有效、实际在浏览器里永不命中。
func (a *Adapter) validateUnboundStreamRoles() error {
	rules := a.Capture.UnboundStreamRoles
	if len(rules) == 0 {
		return nil
	}
	if !a.Capture.AllowUnboundStream {
		return fmt.Errorf("适配器 %s 声明了 capture.unboundStreamRoles，但没声明 capture.allowUnboundStream（契约 A-119：裸流不参与候选时这些规则不会生效）", a.ID)
	}
	if len(rules) > unboundStreamRoleMaxCount {
		return fmt.Errorf("适配器 %s 的 capture.unboundStreamRoles 有 %d 条，超过上限 %d（[14 §5.6]）",
			a.ID, len(rules), unboundStreamRoleMaxCount)
	}
	for i, rule := range rules {
		switch rule.Role {
		case "video", "audio", "subtitle":
		default:
			return fmt.Errorf("适配器 %s 的 capture.unboundStreamRoles[%d].role 取值 %q 不在 video / audio / subtitle 之内（[14 §5.6]）",
				a.ID, i, rule.Role)
		}
		match := strings.TrimSpace(rule.Match)
		if match == "" {
			return fmt.Errorf("适配器 %s 的 capture.unboundStreamRoles[%d] 缺少 match（[14 §5.6]）", a.ID, i)
		}
		if len([]rune(match)) > unboundStreamMatchMaxLen {
			return fmt.Errorf("适配器 %s 的 capture.unboundStreamRoles[%d].match 超过 %d 字符（[14 §5.6]）",
				a.ID, i, unboundStreamMatchMaxLen)
		}
		if _, err := regexp.Compile(match); err != nil {
			return fmt.Errorf("适配器 %s 的 capture.unboundStreamRoles[%d].match %q 无法编译（两端共用方言，[14 §5.4]）：%w",
				a.ID, i, match, err)
		}
	}
	return nil
}

// describeErrorRule 给出一条错误映射的可读摘要——报错时要说清是哪一条，
// 只写"有一条不合规"会让人把整份声明从头翻一遍。
func describeErrorRule(rule ErrorRule) string {
	match := strings.TrimSpace(rule.Match)
	if len(match) > 40 {
		match = match[:40] + "…"
	}
	if match == "" {
		match = "(没有 match 片段)"
	}
	return fmt.Sprintf("match=%q code=%q message=%q", match, rule.Code, rule.Message)
}

// checkCanonicalTemplate 执行契约 A-119 的后两条：`identity.canonical` 必须真的能替换
// （含 `{id}`），且它的主机名必须落在 `match.hosts` 之内。
//
// 主机名这一条是安全要求，不是洁癖：规范化之后的地址会带着**本页凭据**去请求
// （[05 §4.2] 的 B-304，`internal/media/page.go` 的 `scopedMediaHeaders`），
// 跨站规范化等于把用户的 Cookie 送到适配器自己都没声明的站点——而适配器是公开内容，
// 一份写错的声明不该有这个能力。
func checkCanonicalTemplate(id, canonical string, hosts []string) error {
	template := strings.TrimSpace(canonical)
	if !strings.Contains(template, "{id}") {
		return fmt.Errorf("适配器 %s 的 identity.canonical 缺少 {id} 占位符（契约 A-119）：%q 无法替换出规范地址",
			id, template)
	}
	probe, err := url.Parse(strings.ReplaceAll(template, "{id}", "1"))
	if err != nil {
		return fmt.Errorf("适配器 %s 的 identity.canonical 不是合法地址（契约 A-119）：%w", id, err)
	}
	if probe.Scheme != "http" && probe.Scheme != "https" {
		return fmt.Errorf("适配器 %s 的 identity.canonical 必须以 http:// 或 https:// 开头（契约 A-119）：%q",
			id, template)
	}
	host := normalizeHost(probe.Host)
	if host == "" {
		return fmt.Errorf("适配器 %s 的 identity.canonical 没有主机名（契约 A-119）：%q", id, template)
	}
	for _, pattern := range hosts {
		if _, ok := (&Adapter{Match: Match{Hosts: []string{pattern}}}).matches(host); ok {
			return nil
		}
	}
	return fmt.Errorf("适配器 %s 的 identity.canonical 主机 %q 不在 match.hosts %v 之内（契约 A-119）——"+
		"规范化会把本页凭据带到适配器未声明的站点（[05 §4.2] B-304）", id, host, hosts)
}

// ---------------------------------------------------------------------------
// [14 §5.5] `metadata` 与 `pageData`
// ---------------------------------------------------------------------------

// validateMetadata 校验 `metadata` 段：出现的每个子对象都必须给出非空 selectors
// （契约 A-119：写了就起作用），`attribute` 只允许白名单取值。
func (a *Adapter) validateMetadata() error {
	if a.Metadata == nil {
		return nil
	}
	fields := []struct {
		name  string
		value *MetadataField
	}{
		{"nickname", a.Metadata.Nickname},
		{"description", a.Metadata.Description},
		{"cover", a.Metadata.Cover},
	}
	for _, field := range fields {
		if field.value == nil {
			continue
		}
		prefix := "metadata." + field.name
		if len(field.value.Selectors) == 0 {
			return fmt.Errorf("适配器 %s 的 %s 声明了却没有 selectors——空选择器取不到任何值，写了不起作用（契约 A-119、[14 §5.5]）",
				a.ID, prefix)
		}
		for i, selector := range field.value.Selectors {
			if err := checkDeclarationText(a.ID, fmt.Sprintf("%s.selectors[%d]", prefix, i), selector); err != nil {
				return err
			}
		}
		switch field.value.Attribute {
		case "", "text", "src", "href", "content", "data-src":
		default:
			return fmt.Errorf("适配器 %s 的 %s.attribute 取值 %q 不在 text / src / href / content / data-src 之内（缺省为空即 text，[14 §5.5]）",
				a.ID, prefix, field.value.Attribute)
		}
	}
	return nil
}

// validatePageData 校验 `pageData` 段：取值来源至少一个、流目录至少一条，
// 每条路径都要符合两端共用的路径方言（[14 §5.5]）。
//
// 2026-11-30 起「取值来源」与「流目录」各自多了一条扩展侧通道：jsonScripts
// （读页面内联 JSON）与 request.streams（页面 API 响应里的流目录）。产品端
// 不执行这些通道，但结构错误同样必须在启动时拒绝（A-119 口径）。
func (a *Adapter) validatePageData() error {
	if a.PageData == nil {
		return nil
	}
	// 取值来源都空，这段声明永远取不到任何数据（A-121 的两种来源 + 扩展侧的
	// 内联 JSON 脚本来源 + 页面 hook 响应来源）。
	if len(a.PageData.Globals) == 0 && len(a.PageData.ScriptMarkers) == 0 && len(a.PageData.JsonScripts) == 0 && len(a.PageData.Hooks) == 0 {
		return fmt.Errorf("适配器 %s 的 pageData 里 globals、scriptMarkers、jsonScripts 与 hooks 都是空的——至少要有一个取值来源，否则这段声明永远取不到页面数据（契约 A-119、[14 §5.5]）",
			a.ID)
	}
	streamCount := len(a.PageData.Streams)
	if a.PageData.Request != nil {
		streamCount += len(a.PageData.Request.Streams)
	}
	for i := range a.PageData.Hooks {
		streamCount += len(a.PageData.Hooks[i].Streams)
	}
	if streamCount == 0 {
		return fmt.Errorf("适配器 %s 的 pageData 里 streams、request.streams 与 hooks[].streams 都是空的——没有流目录就产不出任何候选，写了不起作用（契约 A-119、[14 §5.5]）",
			a.ID)
	}
	for i, global := range a.PageData.Globals {
		if err := checkDeclarationText(a.ID, fmt.Sprintf("pageData.globals[%d]", i), global); err != nil {
			return err
		}
	}
	for i, script := range a.PageData.JsonScripts {
		if err := checkDeclarationText(a.ID, fmt.Sprintf("pageData.jsonScripts[%d]", i), script); err != nil {
			return err
		}
	}
	if a.PageData.Request != nil {
		if err := a.validatePageDataRequest(); err != nil {
			return err
		}
	}
	if len(a.PageData.Hooks) > 0 {
		if err := a.validatePageDataHooks(); err != nil {
			return err
		}
	}
	// `itemsPath`（可选）是可编译路径：流式 feed 先拆容器，再对每个元素求值。
	if strings.TrimSpace(a.PageData.ItemsPath) != "" {
		if err := validatePathExpression(a.ID, "pageData.itemsPath", a.PageData.ItemsPath, true); err != nil {
			return err
		}
	}
	for i, marker := range a.PageData.ScriptMarkers {
		if err := checkDeclarationText(a.ID, fmt.Sprintf("pageData.scriptMarkers[%d]", i), marker); err != nil {
			return err
		}
	}
	pathLists := []struct {
		field  string
		values []string
	}{
		{"pageData.titlePaths", a.PageData.TitlePaths},
		{"pageData.coverPaths", a.PageData.CoverPaths},
		{"pageData.groupKeyPaths", a.PageData.GroupKeyPaths},
		{"pageData.drmPaths", a.PageData.DRMPaths},
		{"pageData.durationPaths", a.PageData.DurationPaths},
	}
	for _, list := range pathLists {
		for i, path := range list.values {
			if err := validatePathExpression(a.ID, fmt.Sprintf("%s[%d]", list.field, i), path, true); err != nil {
				return err
			}
		}
	}
	for i := range a.PageData.Streams {
		if err := a.validateStream(fmt.Sprintf("pageData.streams[%d]", i), &a.PageData.Streams[i]); err != nil {
			return err
		}
	}
	return nil
}

// validatePageDataHooks 校验 pageData.hooks 段（[14 §5.5] 的页面 hook 通道）。
//
// 响应由页面自己请求、扩展只读拦截，产品端不执行；但声明写错了同样会让扩展侧
// 静默产不出候选，因此把结构可读性校验完整（A-119 口径）：匹配串非空、时长换算
// 合法、响应侧路径合法、流目录至少一条。
func (a *Adapter) validatePageDataHooks() error {
	if len(a.PageData.Hooks) > pageDataHookMaxCount {
		return fmt.Errorf("适配器 %s 的 pageData.hooks 有 %d 条，超过上限 %d——一条 hook 对应一个页面接口，正常一两条就够（A-101、[14 §5.5]）",
			a.ID, len(a.PageData.Hooks), pageDataHookMaxCount)
	}
	for i := range a.PageData.Hooks {
		hook := &a.PageData.Hooks[i]
		prefix := fmt.Sprintf("pageData.hooks[%d]", i)
		if strings.TrimSpace(hook.URLPattern) == "" {
			return fmt.Errorf("适配器 %s 的 %s.urlPattern 是空的——没有匹配串就永远触发不了这段声明（契约 A-119、[14 §5.5]）",
				a.ID, prefix)
		}
		if err := checkDeclarationText(a.ID, prefix+".urlPattern", hook.URLPattern); err != nil {
			return err
		}
		// `titleTemplate`（可选）：`{path}` 占位模板，值从元素取、取不到回退父对象。
		if hook.TitleTemplate != "" {
			if err := validatePageDataHookTitleTemplate(a.ID, prefix+".titleTemplate", hook.TitleTemplate); err != nil {
				return err
			}
		}
		// `itemsPath`（可选）：响应是 feed 容器时逐元素产出候选。
		if strings.TrimSpace(hook.ItemsPath) != "" {
			if err := validatePathExpression(a.ID, prefix+".itemsPath", hook.ItemsPath, true); err != nil {
				return err
			}
		}
		if hook.DurationDivisor < 0 || hook.DurationDivisor > pageDataHookDivisorMax {
			return fmt.Errorf("适配器 %s 的 %s.durationDivisor 取值 %v 不合法：允许 0（缺省视为 1）到 %v 之间（[14 §5.5]）",
				a.ID, prefix, hook.DurationDivisor, pageDataHookDivisorMax)
		}
		pathLists := []struct {
			field  string
			values []string
		}{
			{prefix + ".titlePaths", hook.TitlePaths},
			{prefix + ".coverPaths", hook.CoverPaths},
			{prefix + ".groupKeyPaths", hook.GroupKeyPaths},
			{prefix + ".drmPaths", hook.DRMPaths},
			{prefix + ".durationPaths", hook.DurationPaths},
		}
		for _, list := range pathLists {
			for j, path := range list.values {
				if err := validatePathExpression(a.ID, fmt.Sprintf("%s[%d]", list.field, j), path, true); err != nil {
					return err
				}
			}
		}
		if len(hook.Streams) == 0 {
			return fmt.Errorf("适配器 %s 的 %s.streams 是空的——没有流目录就产不出任何候选（契约 A-119、[14 §5.5]）",
				a.ID, prefix)
		}
		for j := range hook.Streams {
			if err := a.validateStream(fmt.Sprintf("%s.streams[%d]", prefix, j), &hook.Streams[j]); err != nil {
				return err
			}
		}
	}
	return nil
}

// validatePageDataHookTitleTemplate 校验 `pageData.hooks[].titleTemplate`（[14 §5.5]）：
// 模板是随程序分发的公开声明文本，与其它声明同一套口径（非空、≤200 字符、不得夹带
// 地址与凭据，契约 A-107）；`{path}` 占位最多 4 个，内容必须是合法页面路径表达式，
// 且不得含空白或嵌套花括号——写了也取不到值，按 A-119 当场报错。
func validatePageDataHookTitleTemplate(id, field, template string) error {
	if err := checkDeclarationText(id, field, template); err != nil {
		return err
	}
	placeholders := 0
	rest := template
	for {
		open := strings.IndexByte(rest, '{')
		if open < 0 {
			if strings.ContainsRune(rest, '}') {
				return fmt.Errorf("适配器 %s 的 %s 里有落单的 }——占位必须写成 {页面路径}（[14 §5.5]）", id, field)
			}
			break
		}
		if strings.ContainsRune(rest[:open], '}') {
			return fmt.Errorf("适配器 %s 的 %s 里有落单的 }——占位必须写成 {页面路径}（[14 §5.5]）", id, field)
		}
		closeOffset := strings.IndexByte(rest[open+1:], '}')
		if closeOffset < 0 {
			return fmt.Errorf("适配器 %s 的 %s 里的占位 %q 没有闭合的 }（[14 §5.5]）", id, field, rest[open:])
		}
		placeholder := rest[open+1 : open+1+closeOffset]
		if strings.TrimSpace(placeholder) == "" {
			return fmt.Errorf("适配器 %s 的 %s 里有空占位 {}——占位里必须写页面路径，如 {caption.text}（[14 §5.5]）",
				id, field)
		}
		if strings.ContainsAny(placeholder, " \t\r\n") {
			return fmt.Errorf("适配器 %s 的 %s 的占位 {%s} 含空白——页面路径不得包含空白（[14 §5.5]）",
				id, field, placeholder)
		}
		if strings.ContainsAny(placeholder, "{}") {
			return fmt.Errorf("适配器 %s 的 %s 的占位 {%s} 含花括号——占位不允许嵌套（[14 §5.5]）",
				id, field, placeholder)
		}
		if n := utf8.RuneCountInString(placeholder); n > pageDataHookTitlePlaceholderMaxLen {
			return fmt.Errorf("适配器 %s 的 %s 的占位 {%s} 长度 %d 超过上限 %d（[14 §5.5]）",
				id, field, placeholder, n, pageDataHookTitlePlaceholderMaxLen)
		}
		if err := validatePathExpression(id, field+" 的占位", placeholder, true); err != nil {
			return err
		}
		placeholders++
		if placeholders > pageDataHookTitleTemplateMaxPlaceholders {
			return fmt.Errorf("适配器 %s 的 %s 有超过 %d 个 {path} 占位——标题模板只做「作者 + 文案」级别的拼接（A-101、[14 §5.5]）",
				id, field, pageDataHookTitleTemplateMaxPlaceholders)
		}
		rest = rest[open+1+closeOffset+1:]
	}
	return nil
}

// validatePageDataRequest 校验 pageData.request 段（[14 §5.5]）。
//
// 请求由扩展端执行、产品端不执行，但声明写错了同样会让扩展侧"静默产不出
// 候选"，因此这里把结构可读性校验完整：URL 模板（协议 + 主机落在
// match.hosts）、模板参数路径、响应侧路径与流目录。
func (a *Adapter) validatePageDataRequest() error {
	request := a.PageData.Request
	if err := validateRequestURLTemplate(a.ID, request.URL, a.Match.Hosts); err != nil {
		return err
	}
	// HTML 模式（[14 §5.5]）：响应不是 JSON 文档，而要靠 scriptMarkers 从 HTML 文本
	// 里抽内联 JSON。声明了 HTML 却没声明抽哪个标记，这段声明永远取不到数据
	// （A-119：写了就起作用）。
	if request.HTML && len(request.ScriptMarkers) == 0 {
		return fmt.Errorf("适配器 %s 的 pageData.request.html 为 true，但 pageData.request.scriptMarkers 是空的——没声明抽哪个内联 JSON，HTML 响应永远取不到数据（契约 A-119、[14 §5.5]）",
			a.ID)
	}
	if request.HTML && len(request.ScriptMarkers) > pageDataRequestScriptMarkerMaxCount {
		return fmt.Errorf("适配器 %s 的 pageData.request.scriptMarkers 有 %d 条，超过上限 %d——一条标记对应一个页面内联赋值，正常一两条就够（A-101、[14 §5.5]）",
			a.ID, len(request.ScriptMarkers), pageDataRequestScriptMarkerMaxCount)
	}
	// 标记条目本身无论是否 HTML 模式都要可读：它们属于公开声明文本（A-107），
	// 写成空条目或超长同样属于「写了却不起作用」（A-119）。注意 HTML 为假时
	// 允许声明 scriptMarkers（留给 JSON 内容里再找标记的形态），当前只有 HTML
	// 模式消费它们，因此不在这里报错。
	for i, marker := range request.ScriptMarkers {
		field := fmt.Sprintf("pageData.request.scriptMarkers[%d]", i)
		if err := checkDeclarationText(a.ID, field, marker); err != nil {
			return err
		}
		if n := utf8.RuneCountInString(strings.TrimSpace(marker)); n > pageDataRequestScriptMarkerMaxLen {
			return fmt.Errorf("适配器 %s 的 %s 长度 %d 超过上限 %d（[14 §5.5]）",
				a.ID, field, n, pageDataRequestScriptMarkerMaxLen)
		}
	}
	// 凭据口径只允许三个取值；空串与 omit 在扩展侧同义（缺省不带站点会话
	// Cookie），include 才会带上浏览器自己的会话（[14 §5.5]）。
	switch request.Credentials {
	case "", "omit", "include":
	default:
		return fmt.Errorf("适配器 %s 的 pageData.request.credentials 取值 %q 不合法：只允许 \"\"、\"omit\"、\"include\"（空串与 omit 等价，include 表示这次 GET 带站点会话 Cookie，[14 §5.5]）",
			a.ID, request.Credentials)
	}
	// 标题模板（可选）：与 hooks[].titleTemplate 同一套校验（≤200 字符、占位 ≤4 个且
	// 是合法路径）；扩展侧按 `{path}` 求值，产品端只做结构可读性检查。
	if request.TitleTemplate != "" {
		if err := validatePageDataHookTitleTemplate(a.ID, "pageData.request.titleTemplate", request.TitleTemplate); err != nil {
			return err
		}
	}
	paramNames := make([]string, 0, len(request.Params))
	for name := range request.Params {
		paramNames = append(paramNames, name)
	}
	sort.Strings(paramNames)
	for _, name := range paramNames {
		if strings.TrimSpace(name) == "" {
			return fmt.Errorf("适配器 %s 的 pageData.request.params 里有一个空参数名——空名无法被 URL 模板引用（契约 A-119、[14 §5.5]）", a.ID)
		}
		if err := validatePathExpression(a.ID, fmt.Sprintf("pageData.request.params[%q]", name), request.Params[name], true); err != nil {
			return err
		}
	}
	pathLists := []struct {
		field  string
		values []string
	}{
		{"pageData.request.titlePaths", request.TitlePaths},
		{"pageData.request.coverPaths", request.CoverPaths},
		{"pageData.request.groupKeyPaths", request.GroupKeyPaths},
		{"pageData.request.drmPaths", request.DRMPaths},
		{"pageData.request.durationPaths", request.DurationPaths},
	}
	for _, list := range pathLists {
		for i, path := range list.values {
			if err := validatePathExpression(a.ID, fmt.Sprintf("%s[%d]", list.field, i), path, true); err != nil {
				return err
			}
		}
	}
	if len(request.Streams) == 0 {
		return fmt.Errorf("适配器 %s 的 pageData.request.streams 是空的——没有流目录就产不出任何候选（契约 A-119、[14 §5.5]）", a.ID)
	}
	for i := range request.Streams {
		if err := a.validateStream(fmt.Sprintf("pageData.request.streams[%d]", i), &request.Streams[i]); err != nil {
			return err
		}
	}
	return nil
}

// validateRequestURLTemplate 校验 pageData.request.url：http(s)、主机落在
// match.hosts 之内、不含换行与主机占位符。
//
// A-107 原本禁止声明里出现完整 URL；页面 API 通道的 URL 模板是**站点公开的
// API 地址**，不含任何会话凭据（签名参数由响应给出、不进声明），因此按
// [14 §5.5] 的例外放行——主机限制保证"声明只请求自己声明的站点"，与
// identity.canonical 的安全口径一致。
func validateRequestURLTemplate(id, template string, hosts []string) error {
	trimmed := strings.TrimSpace(template)
	if trimmed == "" {
		return fmt.Errorf("适配器 %s 的 pageData.request.url 是空的——没有请求地址就取不到响应（契约 A-119、[14 §5.5]）", id)
	}
	if strings.ContainsAny(trimmed, "\r\n") {
		return fmt.Errorf("适配器 %s 的 pageData.request.url 里不得出现换行——模板只允许一行（[14 §5.5]）", id)
	}
	if n := utf8.RuneCountInString(trimmed); n > declarationTextMaxLen {
		return fmt.Errorf("适配器 %s 的 pageData.request.url 长度 %d 超过上限 %d（[14 §5.5]）", id, n, declarationTextMaxLen)
	}
	var rest string
	switch {
	case strings.HasPrefix(trimmed, "https://"):
		rest = trimmed[len("https://"):]
	case strings.HasPrefix(trimmed, "http://"):
		rest = trimmed[len("http://"):]
	default:
		return fmt.Errorf("适配器 %s 的 pageData.request.url 必须以 http:// 或 https:// 开头（[14 §5.5]）", id)
	}
	hostPart := rest
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		hostPart = rest[:slash]
	}
	if hostPart == "" {
		return fmt.Errorf("适配器 %s 的 pageData.request.url 没有主机名（[14 §5.5]）", id)
	}
	if strings.ContainsAny(hostPart, "{}") {
		return fmt.Errorf("适配器 %s 的 pageData.request.url 的主机名里不得使用占位符——占位符只允许出现在路径与查询参数里（[14 §5.5]）", id)
	}
	host := normalizeHost(hostPart)
	if host == "" {
		return fmt.Errorf("适配器 %s 的 pageData.request.url 的主机名 %q 不合法（[14 §5.5]）", id, hostPart)
	}
	for _, pattern := range hosts {
		if _, ok := (&Adapter{Match: Match{Hosts: []string{pattern}}}).matches(host); ok {
			return nil
		}
	}
	return fmt.Errorf("适配器 %s 的 pageData.request.url 主机 %q 不在 match.hosts %v 之内（[14 §5.5]）——声明只允许请求自己声明的站点",
		id, hostPart, hosts)
}

// validateStream 校验流目录里的一条流（[14 §5.5]）。
func (a *Adapter) validateStream(prefix string, stream *StreamDecl) error {
	switch stream.Role {
	case "video", "audio", "subtitle":
	default:
		return fmt.Errorf("适配器 %s 的 %s.role 取值 %q 不在 video / audio / subtitle 之内（subtitle 是旁挂交付，[05 §4.3]；[14 §5.5]）", a.ID, prefix, stream.Role)
	}
	path := strings.TrimSpace(stream.Path)
	dashPath := strings.TrimSpace(stream.DashPath)
	// `path` 是旧的流目录来源；`dashPath` 是 DASH MPD 字符串来源（优先）。
	// 两者至少写一个，否则这条流产不出任何候选。
	if path == "" && dashPath == "" {
		return fmt.Errorf("适配器 %s 的 %s.path 是空路径，且没有声明 dashPath——path 与 dashPath 至少要有一个流目录，否则产不出候选（契约 A-119、[14 §5.5]）", a.ID, prefix)
	}
	if path != "" {
		if err := validatePathExpression(a.ID, prefix+".path", stream.Path, true); err != nil {
			return err
		}
		// 有 path 就必须有地址来源；只有 dashPath 的流（如音频轨）不需要 urlPaths。
		if len(stream.URLPaths) == 0 {
			return fmt.Errorf("适配器 %s 的 %s.urlPaths 是空的——取不到地址就产不出候选（契约 A-119、[14 §5.5]）", a.ID, prefix)
		}
	}
	if dashPath != "" {
		if err := validatePathExpression(a.ID, prefix+".dashPath", stream.DashPath, true); err != nil {
			return err
		}
	}
	for i, urlPath := range stream.URLPaths {
		if err := validatePathExpression(a.ID, fmt.Sprintf("%s.urlPaths[%d]", prefix, i), urlPath, true); err != nil {
			return err
		}
	}
	// `idPath` 取的是标量：写了 `[]` / `[N]` 只会取到整个数组或某个元素，
	// 与 `qualityMap` 的键对不上——按 A-119 的口径直接报错。
	if strings.TrimSpace(stream.IDPath) != "" {
		if err := validatePathExpression(a.ID, prefix+".idPath", stream.IDPath, false); err != nil {
			return err
		}
	}
	// `sizePath` 同样取标量：扩展侧拿它填候选大小，带下标会取到数组或元素。
	if strings.TrimSpace(stream.SizePath) != "" {
		if err := validatePathExpression(a.ID, prefix+".sizePath", stream.SizePath, false); err != nil {
			return err
		}
	}
	// 按 key 排序遍历：map 的枚举顺序随机，报错信息不该跟着变。
	keys := make([]string, 0, len(stream.QualityMap))
	for key := range stream.QualityMap {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if strings.TrimSpace(key) == "" {
			return fmt.Errorf("适配器 %s 的 %s.qualityMap 里有一个空键——空键永远匹配不上，写了不起作用（契约 A-119、[14 §5.5]）",
				a.ID, prefix)
		}
		label := stream.QualityMap[key]
		if strings.TrimSpace(label) == "" {
			return fmt.Errorf("适配器 %s 的 %s.qualityMap[%q] 的值是空的——画质标签为空等于没有标签（契约 A-119、[14 §5.5]）",
				a.ID, prefix, key)
		}
		if n := utf8.RuneCountInString(strings.TrimSpace(label)); n > qualityLabelMaxLen {
			return fmt.Errorf("适配器 %s 的 %s.qualityMap[%q] 的值长度 %d 超过上限 %d（[14 §5.5]）",
				a.ID, prefix, key, n, qualityLabelMaxLen)
		}
	}
	if ext := strings.TrimSpace(stream.Ext); ext != "" && !extPattern.MatchString(ext) {
		return fmt.Errorf("适配器 %s 的 %s.ext 取值 %q 不合法：只允许 1~8 位小写字母与数字（如 mp4、m4s，[14 §5.5]）",
			a.ID, prefix, stream.Ext)
	}
	return nil
}

// validatePathExpression 校验声明里的路径方言（两端共用，[14 §5.5]）：
// 点分段，段末可以跟一个 `[]`（迭代数组）或 `[N]`（取下标，非负整数），
// 例如 `data.dash.video[]`、`videoData.title`、`a.b[0].url`。
//
// allowIndex 为 false 时**不得**出现任何下标——`idPath` 取的是标量，
// 下标写在那里不会起作用，按 A-119 的口径必须当场报错。
func validatePathExpression(id, field, path string, allowIndex bool) error {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return fmt.Errorf("适配器 %s 的 %s 是空路径——空路径取不到任何值，写了不起作用（契约 A-119、[14 §5.5]）", id, field)
	}
	for _, segment := range strings.Split(trimmed, ".") {
		if segment == "" {
			return fmt.Errorf("适配器 %s 的 %s 路径 %q 里有空的段——点分段不得出现连续的点或首尾的点（[14 §5.5]）",
				id, field, trimmed)
		}
		open := strings.IndexByte(segment, '[')
		if open < 0 {
			if strings.ContainsRune(segment, ']') {
				return fmt.Errorf("适配器 %s 的 %s 路径 %q 里的段 %q 有落单的 ]（[14 §5.5]）", id, field, trimmed, segment)
			}
			continue
		}
		if open == 0 {
			return fmt.Errorf("适配器 %s 的 %s 路径 %q 里的段 %q 只有下标、没有字段名（[14 §5.5]）", id, field, trimmed, segment)
		}
		subscript := segment[open:]
		valid := subscript == "[]" ||
			(strings.HasPrefix(subscript, "[") && strings.HasSuffix(subscript, "]") && isDigits(subscript[1:len(subscript)-1]))
		if !valid {
			return fmt.Errorf("适配器 %s 的 %s 路径 %q 里的下标 %q 不合法——只允许 [] 或 [N]（N 是非负整数，[14 §5.5]）",
				id, field, trimmed, subscript)
		}
		if !allowIndex {
			return fmt.Errorf("适配器 %s 的 %s 路径 %q 里有下标 %q——该字段取的是标量，不得写 [] 或 [N]（[14 §5.5]）",
				id, field, trimmed, subscript)
		}
	}
	return nil
}

// isDigits 判断整串是否全为 ASCII 数字（空串不算）。
func isDigits(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// checkDeclarationText 校验一条公开声明文本：不得夹带地址与凭据（A-107）、
// 去空白后非空、长度不超过 declarationTextMaxLen。
func checkDeclarationText(id, field, value string) error {
	if err := checkPublicText(id, field, value); err != nil {
		return err
	}
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return fmt.Errorf("适配器 %s 的 %s 里有只有空白的条目——空白条目取不到任何值，写了不起作用（契约 A-119、[14 §5.5]）",
			id, field)
	}
	if n := utf8.RuneCountInString(trimmed); n > declarationTextMaxLen {
		return fmt.Errorf("适配器 %s 的 %s 里的条目长度 %d 超过上限 %d（[14 §5.5]）",
			id, field, n, declarationTextMaxLen)
	}
	return nil
}

// checkPublicText 执行契约 A-107：适配器随程序分发、属于**公开内容**，
// 因此声明文本里不得出现完整 URL 或凭据（cookie）。
//
// 这一条针对的是"声明写得对不对"，不是防攻击者：自己把地址或凭据写进
// 随包发布的文件里，必须在下一次提交前就看得见。
func checkPublicText(id, field, value string) error {
	lower := strings.ToLower(value)
	if strings.Contains(lower, "://") {
		return fmt.Errorf("适配器 %s 的 %s 里出现了完整 URL %q——声明随程序分发，不得夹带地址与凭据（契约 A-107）",
			id, field, value)
	}
	if strings.Contains(lower, "cookie") {
		return fmt.Errorf("适配器 %s 的 %s 里出现了 cookie %q——声明随程序分发，不得夹带地址与凭据（契约 A-107）",
			id, field, value)
	}
	return nil
}

func hasExtension(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, "extension.js"))
	return err == nil
}

// checkHostPattern 校验一条主机规则：不支持协议、路径与端口，只支持 `*`、`*.` 前缀通配。
func checkHostPattern(id, host string) error {
	trimmed := strings.TrimSpace(host)
	switch {
	case trimmed == "":
		return fmt.Errorf("适配器 %s 的 match.hosts 里有空规则", id)
	case trimmed == "*":
		return nil
	case strings.HasPrefix(trimmed, "*."):
		if strings.ContainsAny(trimmed[2:], "*/:") {
			return fmt.Errorf("适配器 %s 的主机规则 %q 不合法：只支持 *.example.com 这一种通配（[14 §5]）", id, host)
		}
		return nil
	case strings.ContainsAny(trimmed, "*/:"):
		return fmt.Errorf("适配器 %s 的主机规则 %q 不合法：不得包含协议、路径或端口（[14 §5]）", id, host)
	default:
		return nil
	}
}

// checkHostConflicts 执行契约 A-115：同一域名被两个适配器以相同优先级声明时启动失败。
//
// 禁止静默取其一——那会让"某站点行为忽然变了"变成无法定位的问题。
func checkHostConflicts(adapters []Adapter) error {
	owner := make(map[string]string)
	for i := range adapters {
		a := adapters[i]
		// `surface: "capture"` 的适配器声明的域名不参与下载路径选择（A-118 / A-123），
		// 因此也不该因为它们与下载适配器写了同一个域名就让启动失败——那会把
		// "捕获侧记录负责哪些主机"变成下载侧的限制。
		if a.IsCaptureOnly() {
			continue
		}
		for _, host := range a.Match.Hosts {
			key := strings.ToLower(strings.TrimSpace(host)) + "|" + strconv.Itoa(a.Match.Priority)
			if previous, ok := owner[key]; ok && previous != a.ID {
				return fmt.Errorf("适配器 %s 与 %s 以相同优先级 %d 声明了同一个域名 %q（契约 A-115：同一域名不得同优先级重复声明）",
					previous, a.ID, a.Match.Priority, host)
			}
			owner[key] = a.ID
		}
	}
	return nil
}

// All 返回全部适配器（按目录名排序，顺序稳定）。
func (s *Set) All() []Adapter {
	out := make([]Adapter, len(s.adapters))
	copy(out, s.adapters)
	return out
}

// Len 是适配器数量。
func (s *Set) Len() int { return len(s.adapters) }

// ByID 按 id 取一个适配器。
func (s *Set) ByID(id string) (*Adapter, bool) {
	for i := range s.adapters {
		if s.adapters[i].ID == id {
			return &s.adapters[i], true
		}
	}
	return nil, false
}
