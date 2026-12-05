package adapter

// 本文件覆盖 [14 §5.5] 页面 API 二次请求（pageData.request）2026-12-05 增补的
// 三项声明：HTML 响应模式（html + scriptMarkers）、凭据口径（credentials），以及
// 扩展端内建 URL 占位 {videoId}。
//
// 与 metadata_test.go 的分工：那边钉住 pageData 的取值来源、路径方言与流目录；
// 这里只钉住 request 段新增字段的结构校验，以及它们与既有字段的搭配。声明是两端
// 共享的事实源（A-105），写错了必须在加载期拒绝（A-119）；产品端不执行请求，
// 因此执行语义（真的去抓 HTML、带 Cookie GET）不在这里测——那属于扩展侧的
// tests/js/test_adapter_vimeo.js。
//
// {videoId} 是扩展端的**内建**占位，产品端不校验占位符集合（现状：
// validateRequestURLTemplate 只校验协议/主机/换行/长度），所以在这里放一个
// 含 {videoId} 的 URL 模板就是「不误伤」的正向用例。

import (
	"reflect"
	"strings"
	"testing"
)

// requestStream 是 pageData.request.streams 的最小合法条目：pageData 至少要有一条
// 流目录（否则产不出候选，A-119），本文件的正向用例都靠这一条满足。
const requestStream = `{"role":"video","path":"files.progressive[]","urlPaths":["url"]}`

// pageDataRequestDecl 拼一份只含 pageData.request 的声明片段：取值来源用
// jsonScripts（request 的模板参数从页面内联 JSON 取，[14 §5.5]）。
func pageDataRequestDecl(request string) string {
	return `"pageData":{"jsonScripts":["__NEXT_DATA__"],"request":` + request + `}`
}

// pageDataRequestJSON 拼一个 request 对象：url 是含扩展端内建占位 {videoId} 的
// 站点 API 模板，streams 至少一条；extra 是以逗号开头的额外字段片段
// （如 `,"html":true`），用于只替换/新增一处声明。
func pageDataRequestJSON(extra string) string {
	return `{"url":"https://example.com/api/media/{videoId}","streams":[` + requestStream + `]` + extra + `}`
}

// markerList 返回 n 条相同标记的 JSON 数组元素（用来构造超条数的声明）。
func markerList(n int) string {
	items := make([]string, n)
	for i := range items {
		items[i] = `"playerConfig"`
	}
	return strings.Join(items, ",")
}

// TestLoad_AcceptsPageDataRequest 正向用例：2026-12-05 增补的字段都是**可选**的，
// 合法形态必须加载通过并逐字段解析出来（A-105：两端共享的事实源不得被静默丢弃）。
func TestLoad_AcceptsPageDataRequest(t *testing.T) {
	longMarker := strings.Repeat("m", pageDataRequestScriptMarkerMaxLen)

	cases := []struct {
		name            string
		extra           string
		wantHTML        bool
		wantMarkers     []string
		wantCredentials string
	}{
		{
			name:            "HTML 模式 + 标记 + include 凭据",
			extra:           `,"html":true,"scriptMarkers":["playerConfig"],"credentials":"include"`,
			wantHTML:        true,
			wantMarkers:     []string{"playerConfig"},
			wantCredentials: "include",
		},
		{
			name:            "凭据显式空串（缺省口径，等价 omit）",
			extra:           `,"credentials":""`,
			wantCredentials: "",
		},
		{
			name:        "html 为假时允许声明 scriptMarkers（当前只有 HTML 模式消费）",
			extra:       `,"html":false,"scriptMarkers":["playerConfig"]`,
			wantMarkers: []string{"playerConfig"},
		},
		{
			name:        "标记恰好 120 字符（长度上限的边界）",
			extra:       `,"html":true,"scriptMarkers":["` + longMarker + `"]`,
			wantHTML:    true,
			wantMarkers: []string{longMarker},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, err := loadDecl(t, pageDataRequestDecl(pageDataRequestJSON(tc.extra)))
			if err != nil {
				t.Fatalf("合法声明加载失败（[14 §5.5] 不该误伤）：%v", err)
			}
			a, ok := set.ByID("example")
			if !ok {
				t.Fatal("加载成功但拿不到适配器")
			}
			if a.PageData == nil || a.PageData.Request == nil {
				t.Fatalf("pageData.request 没有被解析出来：%+v", a.PageData)
			}
			request := a.PageData.Request
			if request.HTML != tc.wantHTML {
				t.Errorf("pageData.request.html = %v，期望 %v", request.HTML, tc.wantHTML)
			}
			if !reflect.DeepEqual(request.ScriptMarkers, tc.wantMarkers) {
				t.Errorf("pageData.request.scriptMarkers = %v，期望 %v", request.ScriptMarkers, tc.wantMarkers)
			}
			if request.Credentials != tc.wantCredentials {
				t.Errorf("pageData.request.credentials = %q，期望 %q", request.Credentials, tc.wantCredentials)
			}
			// URL 模板原样保留：{videoId} 是扩展端内建占位，产品端不做白名单校验。
			if !strings.Contains(request.URL, "{videoId}") {
				t.Errorf("pageData.request.url = %q，期望保留内建占位 {videoId}", request.URL)
			}
			if len(request.Streams) != 1 {
				t.Errorf("pageData.request.streams 数量 = %d，期望 1", len(request.Streams))
			}
		})
	}
}

// TestLoad_RejectsBadPageDataRequest 反向用例：每条只坏一处，错误信息必须能看出
// 是**哪一条**（沿用本包既有测试的断言风格：字段路径 + 依据）。
func TestLoad_RejectsBadPageDataRequest(t *testing.T) {
	cases := []struct {
		name  string
		extra string
		want  []string
	}{
		{
			name:  "html 为真但没写 scriptMarkers",
			extra: `,"html":true`,
			want:  []string{"pageData.request.scriptMarkers", "A-119"},
		},
		{
			name:  "html 为真但 scriptMarkers 是空数组",
			extra: `,"html":true,"scriptMarkers":[]`,
			want:  []string{"pageData.request.scriptMarkers", "A-119"},
		},
		{
			name:  "credentials 取值不在白名单",
			extra: `,"credentials":"always"`,
			want:  []string{"pageData.request.credentials", "include"},
		},
		{
			name:  "scriptMarkers 超过 8 条",
			extra: `,"html":true,"scriptMarkers":[` + markerList(pageDataRequestScriptMarkerMaxCount+1) + `]`,
			want:  []string{"pageData.request.scriptMarkers", "超过上限 8"},
		},
		{
			name:  "scriptMarkers 单条超过 120 字符",
			extra: `,"html":true,"scriptMarkers":["` + strings.Repeat("m", pageDataRequestScriptMarkerMaxLen+1) + `"]`,
			want:  []string{"pageData.request.scriptMarkers[0]", "超过上限 120"},
		},
		{
			name:  "scriptMarkers 条目只有空白",
			extra: `,"html":true,"scriptMarkers":["   "]`,
			want:  []string{"pageData.request.scriptMarkers[0]", "只有空白"},
		},
		{
			name:  "scriptMarkers 条目夹带 cookie",
			extra: `,"html":true,"scriptMarkers":["document.cookie"]`,
			want:  []string{"pageData.request.scriptMarkers[0]", "A-107"},
		},
		{
			name:  "scriptMarkers 条目夹带完整 URL",
			extra: `,"html":true,"scriptMarkers":["https://example.com/playerConfig"]`,
			want:  []string{"pageData.request.scriptMarkers[0]", "A-107"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadDecl(t, pageDataRequestDecl(pageDataRequestJSON(tc.extra)))
			if err == nil {
				t.Fatalf("非法声明却加载成功（[14 §5.5] / 契约 A-119）：%+v", tc)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("错误里应指出 %q，实际：%v", want, err)
				}
			}
			// 报错要能定位到适配器，沿用 A-116 的口径。
			if !strings.Contains(err.Error(), "example") {
				t.Errorf("错误里应指出适配器 id，实际：%v", err)
			}
		})
	}
}
