package wechat

import (
	"strings"
	"testing"
)

// referenceFinderMethods 是参考实现 wechat_channels_proxy.py 的 _FINDER_METHODS 元组
// （[06 §4.4]：「以参考实现的常量为准」）。它写死在测试里就是为了防止实现表悄悄漂移。
var referenceFinderMethods = []string{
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

// TestInject_FinderMethodsMatchReference 逐条比对方法表（[06 §4.4] 的「方法名清单」行）。
func TestInject_FinderMethodsMatchReference(t *testing.T) {
	if len(FinderMethods) != len(referenceFinderMethods) {
		t.Fatalf("方法表条目数应为 %d，实际 %d", len(referenceFinderMethods), len(FinderMethods))
	}
	for index, name := range referenceFinderMethods {
		if FinderMethods[index] != name {
			t.Fatalf("第 %d 项应为 %q，实际 %q", index, name, FinderMethods[index])
		}
	}
}

// TestInject_InstrumentJS_EveryMethodName 逐条验证：方法体被 IIFE 包住、返回值原样
// return、观察调用带方法名/this/args.slice(0,1)。
func TestInject_InstrumentJS_EveryMethodName(t *testing.T) {
	for _, name := range FinderMethods {
		body := []byte("var o={" + name + "(a,b){return a+b}};")
		out := string(InstrumentJS(body, "sess01"))
		wantCall := "globalThis." + ObserveGlobal + "(" + observeResultName + ",\"" + name + "\",this,Array.prototype.slice.call(arguments,0,1))"
		if !strings.Contains(out, wantCall) {
			t.Fatalf("方法 %s 未插桩或观察调用形状不符：%s", name, out)
		}
		if !strings.Contains(out, "var "+observeResultName+"=(() => {return a+b})();") {
			t.Fatalf("方法 %s 的返回值必须由同步 IIFE 承载：%s", name, out)
		}
		if !strings.Contains(out, "return "+observeResultName+"}") {
			t.Fatalf("方法 %s 必须原样 return 原返回值：%s", name, out)
		}
		if !strings.Contains(out, name+"(a,b){") {
			t.Fatalf("方法 %s 的形参表必须原样保留：%s", name, out)
		}
	}
}

// TestInject_InstrumentJS_AsyncKeepsAsync 覆盖 async 方法：保留 async 关键字并 await 结果。
func TestInject_InstrumentJS_AsyncKeepsAsync(t *testing.T) {
	body := []byte("var o={async finderGetFeedH5Url(a){return await a}};")
	out := string(InstrumentJS(body, "sess01"))
	if !strings.Contains(out, "async finderGetFeedH5Url(a){var "+observeResultName+"=await (async () => {return await a})();") {
		t.Fatalf("async 方法形状不符：%s", out)
	}
	if !strings.Contains(out, "this,Array.prototype.slice.call(arguments,0,1))") {
		t.Fatalf("async 方法也必须带 this 与首参：%s", out)
	}
}

// TestInject_InstrumentJS_CallSiteUntouched 保证只包装方法定义，不动调用点。
func TestInject_InstrumentJS_CallSiteUntouched(t *testing.T) {
	body := []byte("function run(){return finderInit(obj, 1)}")
	out := string(InstrumentJS(body, "sess01"))
	if out != string(body) {
		t.Fatalf("调用点不得被包装：%s", out)
	}
}

// TestInject_InstrumentJS_Idempotent 覆盖 [06 §4.4] 的幂等行：已含观察函数的脚本不再包装。
func TestInject_InstrumentJS_Idempotent(t *testing.T) {
	body := []byte("var o={finderInit(a){return a}};")
	first := InstrumentJS(body, "sess01")
	second := InstrumentJS(first, "sess01")
	if string(first) != string(second) {
		t.Fatalf("二次插桩必须幂等：\n%s\n---\n%s", first, second)
	}
	if strings.Count(string(second), ObserveGlobal) != strings.Count(string(first), ObserveGlobal) {
		t.Fatalf("二次插桩不得新增观察调用：%s", second)
	}
	if strings.Count(string(second), "var "+observeResultName+"=") != 1 {
		t.Fatalf("同一方法只能包装一次：%s", second)
	}
}

// TestInject_InstrumentJS_BustsQuotedScripts 覆盖 [06 §4.4] 的破缓存行（脚本内引用）。
func TestInject_InstrumentJS_BustsQuotedScripts(t *testing.T) {
	body := []byte("import(\"./finder-extra.js\")")
	out := string(InstrumentJS(body, "sess01"))
	if !strings.Contains(out, "./finder-extra.js?__download_station_session=sess01") {
		t.Fatalf("脚本地址应追加会话参数：%s", out)
	}
	if strings.Count(out, CacheBustParam) != 1 {
		t.Fatalf("破缓存参数只应追加一次：%s", out)
	}
}

// TestInject_InjectHTML_ReusesNonce 覆盖 [06 §4.4] 的 HTML 注入行：插在 head 里、
// 复用页面已有的 CSP nonce、并给已引用的 .js 追加会话参数。
func TestInject_InjectHTML_ReusesNonce(t *testing.T) {
	body := []byte("<html><head><script nonce=\"n-123\" src=\"/static/app.js\"></script></head><body></body></html>")
	out := string(InjectHTML(body, "sess01"))
	want := "<script src=\"/__download_station_wechat__/bridge.js?token=sess01\" data-download-station=\"wechat\" nonce=\"n-123\"></script>"
	if !strings.Contains(out, want) {
		t.Fatalf("注入的脚本标签不符（含 nonce 复用）：%s", out)
	}
	if !strings.Contains(out, "/static/app.js?__download_station_session=sess01") {
		t.Fatalf("已引用的 .js 必须加会话参数：%s", out)
	}
	if strings.Index(out, want) < strings.Index(out, "<head>") {
		t.Fatal("脚本应注入在 head 开始标签之后")
	}
}

// TestInject_InjectHTML_WithoutHead 覆盖没有 head 的页面：造一个 head 包住脚本。
func TestInject_InjectHTML_WithoutHead(t *testing.T) {
	body := []byte("<html><body>hi</body></html>")
	out := string(InjectHTML(body, "sess01"))
	if !strings.Contains(out, "<head><script src=\"/__download_station_wechat__/bridge.js?token=sess01\"") {
		t.Fatalf("没有 head 时应补一个：%s", out)
	}
}

// TestInject_InjectHTML_Idempotent 保证同一响应只注入一次。
func TestInject_InjectHTML_Idempotent(t *testing.T) {
	body := []byte("<html><head></head></html>")
	first := InjectHTML(body, "sess01")
	second := InjectHTML(first, "sess01")
	if string(first) != string(second) {
		t.Fatalf("二次注入必须幂等：\n%s\n---\n%s", first, second)
	}
}

// TestInject_BridgeScript_ReplacesSession 保证投递的资产把会话占位符替换成当前 token，
// 其余字节保持不变（[06 §4.3]：资产原样复用）。
func TestInject_BridgeScript_ReplacesSession(t *testing.T) {
	served := string(BridgeScript("sess01"))
	if strings.Contains(served, SessionPlaceholder) {
		t.Fatal("投递时不得残留会话占位符")
	}
	// 资产的 ENDPOINT 由 SESSION 常量派生，因此替换常量即绑定了会话。
	if !strings.Contains(served, "const SESSION = ") || !strings.Contains(served, "sess01") {
		t.Fatalf("bridge 的 SESSION 常量必须换成当前会话：%s", served[:200])
	}
	if len(served) != len(string(BridgeJS))-len(SessionPlaceholder)+len("sess01") {
		t.Fatalf("除占位符外不得改动资产字节：%d", len(served))
	}
}
