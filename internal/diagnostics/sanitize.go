package diagnostics

import (
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// 脱敏（[12 §4.6]）。三步，与 [12 §4.6.3] 的顺序一致：
//
//  1. 命中敏感键 → 整行写成 [已过滤]（行号保留，由调用方给出行号）；
//  2. 剥离 URL 的 query；命中**外部**（非回环）URL 的行整行过滤；
//  3. 绝对路径 → 六种占位符（长前缀优先），残余绝对路径 → <路径>。
//
// 第 2 步为什么用「非回环 URL」而不是一份媒体域名清单：[12 §4.6.3] 要求
// 「命中媒体域名的行整行过滤」，但文档没有给出媒体域名清单，也不在
// [diagnostics.Options] 的注入范围内。日志里媒体地址与页面地址同形
// （都是 http(s)://host/path），维护一份必然不全的 CDN 清单等于漏掉未知 CDN 的
// 媒体地址（[12 §4.6.1] 禁止媒体地址本身进导出）。因此只放行回环地址
// （本机 API、Eagle），其余 URL 一律整行过滤：宁可少一行日志，不可漏一条媒体地址。
// 代价写在报告里（含页面地址的日志行会被整行过滤，行号仍在）。
const (
	// filteredLine 是被整行过滤时的占位文本（[12 §4.6.3]）。
	filteredLine = "[已过滤]"
	// placeholderPath 是六种占位符之外的兜底：日志里可能出现不属于这六个目录的
	// 绝对路径（系统目录、用户自选输出目录等），[12 §4.6.1] 一律禁止出现。
	placeholderPath = "<路径>"
)

// 六种占位符（[12 §4.6.2]）。取值固定，顺序不代表优先级——优先级由路径长度决定。
const (
	phDataDir     = "<数据目录>"
	phDownloadDir = "<下载目录>"
	phInstallDir  = "<安装目录>"
	phLogDir      = "<日志目录>"
	phDebugDir    = "<调试目录>"
	phExportsDir  = "<导出目录>"
)

// sensitiveKeys 与 internal/logging 的 sensitiveKeys 是**同一份清单**
// （[12 §4.6.3] 要求复用，不另写一份）。
//
// 现状：logging 的清单是未导出变量、也没有导出的访问器，而本包不得修改
// internal/logging。因此这里复制了**逐字相同**的取值，并在报告里把它登记为接缝：
// 建议 logging 导出 SensitiveKeys() 后由本包直接引用，去掉这份副本。
var sensitiveKeys = []string{
	"cookie", "authorization", "decode_key", "decrypt",
	"token", "secret", "password", "credential",
}

var (
	// urlPattern 抓日志里出现的 http(s) 地址（到空白或引号为止）。
	urlPattern = regexp.MustCompile("(?i)https?://[^\\s\"'<>]+")
	// queryPattern 只保留 scheme + host + path，丢掉 ? 之后的全部 query。
	queryPattern = regexp.MustCompile("(?i)(https?://[^\\s\"'<>?#]+)\\?[^\\s\"'<>]*")
	// drivePattern 抓盘符开头的绝对路径（C:\... / C:/...）。
	drivePattern = regexp.MustCompile("(?i)(^|[^A-Za-z0-9])[A-Z]:[\\\\/][^\\s\"'<>|]*")
	// uncPattern 抓 UNC 路径（\\server\share\...）。
	uncPattern = regexp.MustCompile("\\\\\\\\[^\\s\"'<>|]+")
)

// placeholderDir 是一个「目录 → 占位符」的绑定。
type placeholderDir struct {
	path        string
	placeholder string
}

// sanitizer 持有本进程的六个目录。零值可用（不做任何替换）。
type sanitizer struct {
	dirs []placeholderDir
}

// newSanitizer 构造替换表：**长前缀优先**，否则 <数据目录> 会吞掉它的子目录
// <调试目录> / <日志目录> / <导出目录>（[12 §4.6.2]）。
func newSanitizer(d dirs) *sanitizer {
	items := []placeholderDir{
		{path: d.data, placeholder: phDataDir},
		{path: d.download, placeholder: phDownloadDir},
		{path: d.install, placeholder: phInstallDir},
		{path: d.log, placeholder: phLogDir},
		{path: d.debug, placeholder: phDebugDir},
		{path: d.exports, placeholder: phExportsDir},
	}
	out := make([]placeholderDir, 0, len(items))
	for _, item := range items {
		if item.path == "" {
			continue
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].path) > len(out[j].path) })
	return &sanitizer{dirs: out}
}

// line 处理一行日志或任意自由文本字段。空串保持空串（不制造 [已过滤] 假象）。
func (s *sanitizer) line(text string) string {
	if text == "" {
		return ""
	}
	if hasSensitiveKey(text) {
		return filteredLine
	}
	if hasExternalURL(text) {
		return filteredLine
	}
	return s.paths(stripQuery(text))
}

// text 是 [sanitizer.line] 的别名，用于非日志字段（标题、错误码说明、平台错误）。
func (s *sanitizer) text(value string) string { return s.line(value) }

// paths 把已知目录替换成占位符，再把残余的绝对路径替换成 <路径>。
func (s *sanitizer) paths(text string) string {
	out := text
	for _, item := range s.dirs {
		for _, variant := range pathVariants(item.path) {
			out = replaceFold(out, variant, item.placeholder)
		}
	}
	out = drivePattern.ReplaceAllString(out, "$1"+placeholderPath)
	out = uncPattern.ReplaceAllString(out, placeholderPath)
	return out
}

// pathVariants 给出同一个目录的两种分隔符写法（日志里两种都可能出现）。
func pathVariants(p string) []string {
	slashed := strings.ReplaceAll(p, "\\", "/")
	if slashed == p {
		return []string{p}
	}
	return []string{p, slashed}
}

// hasSensitiveKey 按**子串**小写匹配（与 internal/logging 的 redact 同口径，
// [12 §4.6.3]）。刻意不含 url：普通 URL 是排错要用的，签名地址靠第 2 步。
func hasSensitiveKey(text string) bool {
	lower := asciiLower(text)
	for _, key := range sensitiveKeys {
		if strings.Contains(lower, key) {
			return true
		}
	}
	return false
}

// hasExternalURL 报告文本里是否出现非回环的 http(s) 地址。
func hasExternalURL(text string) bool {
	for _, raw := range urlPattern.FindAllString(text, -1) {
		if !isLoopbackURL(raw) {
			return true
		}
	}
	return false
}

// isLoopbackURL 判定地址是否只指向本机。解析失败按外部地址处理（保守）。
func isLoopbackURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	host := strings.TrimSpace(parsed.Hostname())
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") || host == "::1" {
		return true
	}
	return strings.HasPrefix(host, "127.")
}

// stripQuery 去掉 URL 的 query（签名参数都在那里，[12 §4.6.1]）。
func stripQuery(text string) string {
	return queryPattern.ReplaceAllString(text, "$1")
}

// replaceFold 做大小写不敏感的替换（Windows 路径大小写不敏感）。
func replaceFold(text, needle, replacement string) string {
	if needle == "" {
		return text
	}
	for {
		idx := indexFold(text, needle)
		if idx < 0 {
			return text
		}
		text = text[:idx] + replacement + text[idx+len(needle):]
	}
}

// indexFold 返回 needle 在 text 中首次出现的位置（ASCII 大小写不敏感）。
//
// 用逐字节小写而不是 strings.ToLower：后者对非 ASCII 字符可能改变字节长度，
// 位置就对不上原文了。
func indexFold(text, needle string) int {
	return strings.Index(asciiLower(text), asciiLower(needle))
}

// asciiLower 只折叠 ASCII 大写字母，**长度与原文逐字节一致**。
func asciiLower(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); i++ {
		c := text[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}
