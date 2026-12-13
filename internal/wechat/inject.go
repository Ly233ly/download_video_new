package wechat

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"
)

// 本地路径与参数名（[06 §4.1] 的两条路径；/__liudi/report 是已作废的早期占位名）。
const (
	// CapturePath 是本地投递/拦截的路径前缀。
	CapturePath = "/__download_station_wechat__"
	// BridgePath 投递 bridge 资产（不转发）。
	BridgePath = CapturePath + "/bridge.js"
	// CandidatePath 拦截 bridge 上报（不转发）。
	CandidatePath = CapturePath + "/candidate"
	// SessionQuery 是会话参数名：**只放在 query 里**（[06 §4.1] 的「扁平形状」）。
	SessionQuery = "token"
	// SessionPlaceholder 是 bridge 资产里的会话占位符。资产原样复用（[06 §4.3]），
	// 投递时**只替换这一处**，其余字节保持不变。
	SessionPlaceholder = "__DOWNLOAD_STATION_SESSION__"
	// CacheBustParam 是页面脚本的破缓存参数名（[06 §4.4] 的「破缓存」行）。
	CacheBustParam = "__download_station_session"
	// ObserveGlobal 是插桩调用的全局函数名（[06 §4.4] 逐字要求，不得改名）。
	ObserveGlobal = "__DOWNLOAD_STATION_WECHAT_OBSERVE__"
	// observeErrorName 是插桩里 catch 绑定的变量名。
	observeErrorName = "_download_station_observe_error__"
	// observeResultName 是插桩里暂存原方法返回值的变量名。
	observeResultName = "__download_station_finder_result__"
)

// FinderMethods 是插桩的方法名清单（[06 §4.4]：「以参考实现 wechat_channels_proxy.py
// 的常量为准」）。
//
// **逐条核对过参考实现的 _FINDER_METHODS 元组，顺序一致**：新增条目必须先核对参考
// 实现，不凭印象加；文档刻意不抄这份清单，避免两处漂移（[06 §4.4] 的「方法名清单」行）。
// 离线测试 TestInject_InstrumentJS_EveryMethodName 逐条验证本表。
var FinderMethods = []string{
	"finderInit",
	"finderPcFlow",
	"finderGetRecommend",
	"finderGetCommentDetail",
	"finderGetCommentList",
	"finderUserPage",
	"finderGetInteractionedFeedList",
	"finderSearch",
	"finderGetLiveInfo",
	"joinLive",
	"goToNextFlowFeed",
	"goToPrevFlowFeed",
	"loadLocalPlaylist",
	"finderGetFeedH5Url",
	"finderGetFollowList",
}

var (
	// nonceRe 抓页面已有的 CSP nonce（[06 §4.4]：必须复用）。
	nonceRe = regexp.MustCompile("(?i)\\bnonce=[\"']([^\"']{1,256})[\"']")
	// attributeScriptRe 匹配 HTML 里 src=/href= 指向的 .js（要追加会话参数）。
	//
	// Go 的 regexp 不支持反向引用，因此单双引号写成两个分支（第 2 组 / 第 3 组）。
	attributeScriptRe = regexp.MustCompile("(?i)(\\b(?:src|href)\\s*=\\s*)(?:\"([^\"<>]*\\.js[^\"<>]*)\"|'([^'<>]*\\.js[^'<>]*)')")
	// quotedScriptRe 匹配 JS 里以字符串字面量出现的 .js 地址（模块/动态 import）。
	quotedScriptRe = regexp.MustCompile("\"([^\"'\\r\\n]*\\.js[^\"'\\r\\n]*)\"|'([^'\\r\\n]*\\.js[^'\\r\\n]*)'")
)

// BridgeScript 返回**已绑定当前会话**的 bridge 资产（[06 §4.1] 的本地投递行）。
//
// 资产本身逐字节复用（[06 §4.3]），这里只把会话占位符换成一次性 token——bridge 的
// ENDPOINT 常量由这一处派生，所以不能漏。
func BridgeScript(session string) []byte {
	if session == "" {
		return BridgeJS
	}
	return bytes.ReplaceAll(BridgeJS, []byte(SessionPlaceholder), []byte(session))
}

// InjectHTML 在页面里注入 bridge 脚本并给已引用的 .js 追加会话参数（[06 §4.4]）。
//
// 三条要求：CSP nonce 存在时**必须复用**；插在 head 里（没有 head 就造一个）；
// 同一响应只注入一次。
func InjectHTML(body []byte, session string) []byte {
	if len(body) == 0 || session == "" {
		return body
	}
	tag := []byte(BridgePath + "?" + SessionQuery + "=" + session)
	if bytes.Contains(body, tag) {
		return body
	}
	script := bridgeTag(body, session)
	body = bustAttributeScriptURLs(body, session)

	lowered := bytes.ToLower(body)
	if index := bytes.Index(lowered, []byte("<head")); index >= 0 {
		if end := bytes.IndexByte(body[index:], '>'); end >= 0 {
			at := index + end + 1
			return splice(body, at, script)
		}
	}
	if index := bytes.Index(lowered, []byte("<html")); index >= 0 {
		if end := bytes.IndexByte(body[index:], '>'); end >= 0 {
			at := index + end + 1
			return splice(body, at, append(append([]byte("<head>"), script...), []byte("</head>")...))
		}
	}
	return append(append([]byte{}, script...), body...)
}

// InstrumentJS 对页面已引用的 finder* 脚本做方法体插桩（[06 §4.4]）。
//
// 顺序固定：先给 .js 地址追加会话参数（破缓存），再判断是否已经插桩过——已含
// __DOWNLOAD_STATION_WECHAT_OBSERVE__ 的脚本**不再二次包装**（幂等）。
func InstrumentJS(body []byte, session string) []byte {
	if len(body) == 0 {
		return body
	}
	if session != "" {
		body = bustQuotedScriptURLs(body, session)
	}
	if bytes.Contains(body, []byte(ObserveGlobal)) {
		return body
	}
	instrumented, _ := instrumentFinderMethods(body, FinderMethods)
	return instrumented
}

// bridgeTag 造注入的 <script>：页面已有 CSP nonce 时复用同一个值（[06 §4.4]）。
func bridgeTag(body []byte, session string) []byte {
	var builder strings.Builder
	builder.WriteString("<script src=\"")
	builder.WriteString(BridgePath)
	builder.WriteString("?")
	builder.WriteString(SessionQuery)
	builder.WriteString("=")
	builder.WriteString(session)
	builder.WriteString("\" data-download-station=\"wechat\"")
	if match := nonceRe.FindSubmatch(body); match != nil {
		builder.WriteString(" nonce=\"")
		builder.WriteString(string(bytes.ReplaceAll(match[1], []byte("\""), nil)))
		builder.WriteString("\"")
	}
	builder.WriteString("></script>")
	return []byte(builder.String())
}

// bustAttributeScriptURLs 给 HTML 属性里的 .js 追加会话参数（[06 §4.4] 的破缓存行）。
func bustAttributeScriptURLs(body []byte, session string) []byte {
	return attributeScriptRe.ReplaceAllFunc(body, func(match []byte) []byte {
		groups := attributeScriptRe.FindSubmatch(match)
		if len(groups) != 4 {
			return match
		}
		prefix, quote, raw := groups[1], []byte("\""), groups[2]
		if len(groups[3]) > 0 {
			quote, raw = []byte("'"), groups[3]
		}
		target := withCacheBust(string(raw), session)
		out := append([]byte{}, prefix...)
		out = append(out, quote...)
		out = append(out, target...)
		return append(out, quote...)
	})
}

// bustQuotedScriptURLs 给 JS 里以字符串字面量出现的 .js 追加会话参数。
//
// 这一条覆盖"页面引用的脚本再由脚本自己加载"的情况：只改 HTML 属性会漏掉它们，
// 而脚本升级后必须能取到新版（[06 §4.2]、[06 §4.4]）。
func bustQuotedScriptURLs(body []byte, session string) []byte {
	if bytes.Contains(body, []byte(CacheBustParam+"=")) {
		return body
	}
	return quotedScriptRe.ReplaceAllFunc(body, func(match []byte) []byte {
		groups := quotedScriptRe.FindSubmatch(match)
		if len(groups) != 3 {
			return match
		}
		quote, raw := []byte("\""), groups[1]
		if len(groups[2]) > 0 {
			quote, raw = []byte("'"), groups[2]
		}
		target := withCacheBust(string(raw), session)
		out := append([]byte{}, quote...)
		out = append(out, target...)
		return append(out, quote...)
	})
}

// withCacheBust 在 URL 的查询串末尾追加会话参数；已带则原样返回（幂等）。
func withCacheBust(raw, session string) string {
	if session == "" || strings.Contains(raw, CacheBustParam+"=") {
		return raw
	}
	fragment := ""
	if hash := strings.IndexByte(raw, '#'); hash >= 0 {
		fragment = raw[hash:]
		raw = raw[:hash]
	}
	separator := "?"
	if strings.Contains(raw, "?") {
		separator = "&"
	}
	return raw + separator + CacheBustParam + "=" + session + fragment
}

// instrumentFinderMethods 把方法体包成 IIFE，返回后调用观察函数。
//
// 三条不变量（[06 §4.4] 的「包装方式」行）：
//   - **返回值不变**：原方法体在 IIFE 里跑，返回值先存起来再原样 return；
//   - **this 不变**：IIFE 是箭头函数，this 由外层方法作用域继承，观察函数拿到的
//     也是同一个 this；
//   - **参数不变**：形参表原样搬运，观察函数只拿到 args.slice(0,1)。
func instrumentFinderMethods(body []byte, methods []string) ([]byte, int) {
	pattern := finderMethodRe(methods)
	parts := make([][]byte, 0, 8)
	cursor := 0
	count := 0
	for _, location := range pattern.FindAllIndex(body, -1) {
		methodStart, methodEnd := location[0], location[1]
		if methodStart < cursor {
			// 落在已包装方法体内部（嵌套定义）：不再二次包装，避免重复文本。
			continue
		}
		asyncStart := asyncKeywordStart(body, methodStart)
		isAsync := asyncStart != methodStart
		parenEnd, ok := findMatchingDelimiter(body, methodEnd-1, '(', ')')
		if !ok {
			continue
		}
		arguments := body[methodEnd : parenEnd-1]
		bracePos := parenEnd
		for bracePos < len(body) && isSpaceByte(body[bracePos]) {
			bracePos++
		}
		if bracePos >= len(body) || body[bracePos] != '{' {
			// 这是调用点而不是方法定义（后面没有方法体），跳过。
			continue
		}
		bodyEnd, ok := findMatchingDelimiter(body, bracePos, '{', '}')
		if !ok {
			continue
		}
		originalBody := body[bracePos+1 : bodyEnd-1]
		name := body[methodStart : methodEnd-1]
		parts = append(parts, body[cursor:asyncStart])
		parts = append(parts, wrapMethod(name, arguments, originalBody, isAsync))
		cursor = bodyEnd
		count++
	}
	parts = append(parts, body[cursor:])
	return bytes.Join(parts, nil), count
}

// wrapMethod 产出一条插桩后的方法定义（字节级对齐参考实现的形状）。
func wrapMethod(name, arguments, originalBody []byte, isAsync bool) []byte {
	var builder bytes.Buffer
	if isAsync {
		builder.WriteString("async ")
	}
	builder.Write(name)
	builder.WriteString("(")
	builder.Write(arguments)
	builder.WriteString("){var ")
	builder.WriteString(observeResultName)
	builder.WriteString("=")
	// 返回值类型的唯一差别就在这里：同步方法必须用**同步**箭头函数包，
	// 写成 async 会把返回值悄悄变成 Promise，等于改了原方法的返回值。
	if isAsync {
		builder.WriteString("await (async () => {")
	} else {
		builder.WriteString("(() => {")
	}
	builder.Write(originalBody)
	builder.WriteString("})();try{if(typeof globalThis!==\"undefined\"&&typeof globalThis.")
	builder.WriteString(ObserveGlobal)
	builder.WriteString("===\"function\"){globalThis.")
	builder.WriteString(ObserveGlobal)
	builder.WriteString("(")
	builder.WriteString(observeResultName)
	builder.WriteString(",")
	builder.WriteString(strconv.Quote(string(name)))
	builder.WriteString(",this,Array.prototype.slice.call(arguments,0,1))}}catch(")
	builder.WriteString(observeErrorName)
	builder.WriteString("){}return ")
	builder.WriteString(observeResultName)
	builder.WriteString("}")
	return builder.Bytes()
}

// finderMethodRe 编译「方法名 + (」的匹配式。与参考实现一致：不加词边界，
// 由后续的「后面必须紧跟 {」判定它是不是方法定义。
func finderMethodRe(methods []string) *regexp.Regexp {
	quoted := make([]string, 0, len(methods))
	for _, method := range methods {
		quoted = append(quoted, regexp.QuoteMeta(method))
	}
	return regexp.MustCompile("(?:" + strings.Join(quoted, "|") + ")\\s*\\(")
}

// asyncKeywordStart 回扫方法名之前的空格，判断是否带 async 前缀。
// 返回关键字起点；不是 async 方法时返回 methodStart。
func asyncKeywordStart(body []byte, methodStart int) int {
	scan := methodStart - 1
	for scan >= 0 && (body[scan] == ' ' || body[scan] == '\t') {
		scan--
	}
	if scan >= 4 && string(body[scan-4:scan+1]) == "async" {
		return scan - 4
	}
	return methodStart
}

// findMatchingDelimiter 返回匹配闭合定界符**之后**的位置。
//
// 与参考实现一致地按字节数括号：不解析字符串/正则/模板字面量。这里的取舍是
// **行为对齐优先**——参考实现已在真机跑通，换成"更正确"的 JS 词法分析器反而会
// 改变包装结果，而包装结果一旦偏移就会破坏页面脚本。
func findMatchingDelimiter(body []byte, start int, open, close byte) (int, bool) {
	if start < 0 || start >= len(body) || body[start] != open {
		return 0, false
	}
	depth := 1
	for cursor := start + 1; cursor < len(body); cursor++ {
		switch body[cursor] {
		case open:
			depth++
		case close:
			depth--
			if depth == 0 {
				return cursor + 1, true
			}
		}
	}
	return 0, false
}

func isSpaceByte(value byte) bool {
	return value == ' ' || value == '\t' || value == '\n' || value == '\r'
}

func splice(body []byte, at int, insert []byte) []byte {
	out := make([]byte, 0, len(body)+len(insert))
	out = append(out, body[:at]...)
	out = append(out, insert...)
	out = append(out, body[at:]...)
	return out
}
