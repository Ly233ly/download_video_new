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

// extPattern 是 `pageData.streams[].ext` 的合法形态：小写字母与数字，1~8 位。
var extPattern = regexp.MustCompile(`^[a-z0-9]{1,8}$`)

// unboundStreamRoleMaxCount 是 `capture.unboundStreamRoles` 的条数上限。
// 规则是按地址特征分轨的兜底声明，正常一两条就够；一长串基本说明想写代码。
const unboundStreamRoleMaxCount = 16

// unboundStreamMatchMaxLen 是 `capture.unboundStreamRoles[].match` 的长度上限（字符数）。
const unboundStreamMatchMaxLen = 200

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
}

// UnboundStreamRole 是裸流分轨声明里的一条（[14 §5.6]）。
type UnboundStreamRole struct {
	// Match 是匹配媒体 URL pathname 的正则，两端共用 RE2/JS 的公共方言。
	Match string `json:"match"`
	// Role 只允许 `video` / `audio`。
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
type PageData struct {
	// Globals 是允许只读读取的页面全局名（点路径，如 `a.b`）。
	Globals []string `json:"globals"`
	// ScriptMarkers 是内联脚本里的赋值标记；全局取不到时按括号配平抽 JSON。
	ScriptMarkers []string `json:"scriptMarkers"`
	// TitlePaths / CoverPaths / GroupKeyPaths / DRMPaths 是对取到的页面 JSON
	// 求值的路径（`a.b`、`a[]`、`a[0]`），第一个非空结果生效。
	TitlePaths    []string `json:"titlePaths"`
	CoverPaths    []string `json:"coverPaths"`
	GroupKeyPaths []string `json:"groupKeyPaths"`
	DRMPaths      []string `json:"drmPaths"`
	// Streams 是流目录，至少一条（否则这段声明产不出任何候选，A-119）。
	Streams []StreamDecl `json:"streams"`
}

// StreamDecl 是流目录里的一条流（[14 §5.5]）。
type StreamDecl struct {
	// Role 只允许 `video` / `audio`；带 role 的候选不是传输分片（[07]）。
	Role string `json:"role"`
	// Path 是按 `path` 迭代数组的路径（`a.b[]`、`a.b[0]`）。
	Path string `json:"path"`
	// URLPaths 是按序取第一个非空地址的路径。
	URLPaths []string `json:"urlPaths"`
	// IDPath 是取画质标识的路径；它取的是**标量**，因此不得含下标。
	IDPath string `json:"idPath"`
	// QualityMap 把 IDPath 取到的值映射成画质标签。
	QualityMap map[string]string `json:"qualityMap"`
	// Ext 是后缀；缺省（空串）按地址推断。
	Ext string `json:"ext"`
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
	}
	// `metadata` / `pageData` 是阶段 3 增补的两段展示与发现声明（[14 §5.5]）。
	if err := a.validateMetadata(); err != nil {
		return err
	}
	if err := a.validatePageData(); err != nil {
		return err
	}
	if a.Resolve != nil {
		switch a.Resolve.Engine {
		case "", "yt-dlp":
		case "builtin":
			if a.Resolve.Builtin == "" {
				return fmt.Errorf("适配器 %s 的 resolve.engine 是 builtin，但没有写 resolve.builtin（[14 §5]）", a.ID)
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

// validateUnboundStreamRoles 校验 `capture.unboundStreamRoles`（[14 §5.6]）。
//
// 与 identity.urlRules 同理：正则必须是两端都能编译的方言，编不过就在这里失败，
// 否则会变成"只有浏览器里分错轨"这种看不见的错。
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
		case "video", "audio":
		default:
			return fmt.Errorf("适配器 %s 的 capture.unboundStreamRoles[%d].role 取值 %q 不在 video / audio 之内（[14 §5.6]）",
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
func (a *Adapter) validatePageData() error {
	if a.PageData == nil {
		return nil
	}
	// 两个取值来源都空，这段声明永远取不到页面 JSON（A-121 的两种来源）。
	if len(a.PageData.Globals) == 0 && len(a.PageData.ScriptMarkers) == 0 {
		return fmt.Errorf("适配器 %s 的 pageData 里 globals 与 scriptMarkers 都是空的——至少要有一个取值来源，否则这段声明永远取不到页面 JSON（契约 A-119、[14 §5.5]）",
			a.ID)
	}
	if len(a.PageData.Streams) == 0 {
		return fmt.Errorf("适配器 %s 的 pageData 里 streams 是空的——没有流目录就产不出任何候选，写了不起作用（契约 A-119、[14 §5.5]）",
			a.ID)
	}
	for i, global := range a.PageData.Globals {
		if err := checkDeclarationText(a.ID, fmt.Sprintf("pageData.globals[%d]", i), global); err != nil {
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

// validateStream 校验流目录里的一条流（[14 §5.5]）。
func (a *Adapter) validateStream(prefix string, stream *StreamDecl) error {
	switch stream.Role {
	case "video", "audio":
	default:
		return fmt.Errorf("适配器 %s 的 %s.role 取值 %q 不在 video / audio 之内（[14 §5.5]）", a.ID, prefix, stream.Role)
	}
	if err := validatePathExpression(a.ID, prefix+".path", stream.Path, true); err != nil {
		return err
	}
	if len(stream.URLPaths) == 0 {
		return fmt.Errorf("适配器 %s 的 %s.urlPaths 是空的——取不到地址就产不出候选（契约 A-119、[14 §5.5]）", a.ID, prefix)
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
	for _, a := range adapters {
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
