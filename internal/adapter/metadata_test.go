package adapter

// 本文件覆盖 [14 §5.5] 增补的两段声明：`metadata` 与 `pageData`。
//
// 正向用例断言"一份同时含这两段的声明能加载通过，且每个字段逐个对得上"；
// 反向用例按契约 A-119 的口径逐条断言"写了却不起作用"的形态会报错，
// 且错误里能看出是**哪一条**（沿用本包既有测试的断言风格）。

import (
	"reflect"
	"strings"
	"testing"
)

// metadataAndPageDataBody 是一份同时含 metadata 与 pageData 的完整声明。
const metadataAndPageDataBody = `{
  "id": "example",
  "name": "示例",
  "version": 1,
  "updatedFor": null,
  "match": {"hosts": ["example.com"], "priority": 10},
  "title": {"template": "{nickname} - {description}", "fallback": "示例视频 {id}"},
  "metadata": {
    "nickname": {"selectors": ["[data-owner-name]", ".owner__name"]},
    "description": {"selectors": ["[data-media-title]"]},
    "cover": {"selectors": ["[data-cover] img"], "attribute": "src"}
  },
  "pageData": {
    "globals": ["__PLAYER_STATE__", "player.config"],
    "scriptMarkers": ["window.__PLAYER_STATE__="],
    "titlePaths": ["video.title", "data.title"],
    "coverPaths": ["video.cover"],
    "groupKeyPaths": ["video.id", "clip.id"],
    "drmPaths": ["drm", "protection"],
    "streams": [
      {
        "role": "video",
        "path": "streams.video[]",
        "urlPaths": ["url", "backupUrl[0]"],
        "idPath": "quality",
        "qualityMap": {"80": "1080P", "64": "720P"},
        "ext": "m4s"
      },
      {
        "role": "audio",
        "path": "streams.audio[0]",
        "urlPaths": ["baseUrl"],
        "idPath": "id",
        "qualityMap": {"30280": "192K"},
        "ext": "m4s"
      }
    ]
  },
  "resolve": {"engine": "yt-dlp", "canonicalizePageUrl": true}
}`

// loadDecl 用给定的额外片段拼一份最小声明并加载；片段是 `metadata` / `pageData`
// 等键的 JSON 文本（不含外层花括号）。
func loadDecl(t *testing.T, body string) (*Set, error) {
	t.Helper()
	root := t.TempDir()
	writeAdapter(t, root, "example", `{"id":"example","name":"示例","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":10},`+body+`}`)
	return Load(root)
}

func TestLoad_AcceptsMetadataAndPageData(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "example", metadataAndPageDataBody)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("合法声明加载失败（[14 §5.5] 不该误伤）：%v", err)
	}
	a, ok := set.ByID("example")
	if !ok {
		t.Fatal("加载成功但拿不到适配器")
	}

	if a.Metadata == nil {
		t.Fatal("metadata 段没有被解析出来")
	}
	if a.Metadata.Nickname == nil || a.Metadata.Description == nil || a.Metadata.Cover == nil {
		t.Fatalf("metadata 的三个子键没有全部解析出来：%+v", a.Metadata)
	}
	if want := []string{"[data-owner-name]", ".owner__name"}; !reflect.DeepEqual(a.Metadata.Nickname.Selectors, want) {
		t.Errorf("metadata.nickname.selectors = %v，期望 %v", a.Metadata.Nickname.Selectors, want)
	}
	if a.Metadata.Nickname.Attribute != "" {
		t.Errorf("metadata.nickname.attribute = %q，期望保留缺省的空串（消费方按 text 处理）",
			a.Metadata.Nickname.Attribute)
	}
	if want := []string{"[data-media-title]"}; !reflect.DeepEqual(a.Metadata.Description.Selectors, want) {
		t.Errorf("metadata.description.selectors = %v，期望 %v", a.Metadata.Description.Selectors, want)
	}
	if want := []string{"[data-cover] img"}; !reflect.DeepEqual(a.Metadata.Cover.Selectors, want) {
		t.Errorf("metadata.cover.selectors = %v，期望 %v", a.Metadata.Cover.Selectors, want)
	}
	if a.Metadata.Cover.Attribute != "src" {
		t.Errorf("metadata.cover.attribute = %q，期望 src", a.Metadata.Cover.Attribute)
	}

	if a.PageData == nil {
		t.Fatal("pageData 段没有被解析出来")
	}
	if want := []string{"__PLAYER_STATE__", "player.config"}; !reflect.DeepEqual(a.PageData.Globals, want) {
		t.Errorf("pageData.globals = %v，期望 %v", a.PageData.Globals, want)
	}
	if want := []string{"window.__PLAYER_STATE__="}; !reflect.DeepEqual(a.PageData.ScriptMarkers, want) {
		t.Errorf("pageData.scriptMarkers = %v，期望 %v", a.PageData.ScriptMarkers, want)
	}
	if want := []string{"video.title", "data.title"}; !reflect.DeepEqual(a.PageData.TitlePaths, want) {
		t.Errorf("pageData.titlePaths = %v，期望 %v", a.PageData.TitlePaths, want)
	}
	if want := []string{"video.cover"}; !reflect.DeepEqual(a.PageData.CoverPaths, want) {
		t.Errorf("pageData.coverPaths = %v，期望 %v", a.PageData.CoverPaths, want)
	}
	if want := []string{"video.id", "clip.id"}; !reflect.DeepEqual(a.PageData.GroupKeyPaths, want) {
		t.Errorf("pageData.groupKeyPaths = %v，期望 %v", a.PageData.GroupKeyPaths, want)
	}
	if want := []string{"drm", "protection"}; !reflect.DeepEqual(a.PageData.DRMPaths, want) {
		t.Errorf("pageData.drmPaths = %v，期望 %v", a.PageData.DRMPaths, want)
	}
	if len(a.PageData.Streams) != 2 {
		t.Fatalf("pageData.streams 数量 = %d，期望 2", len(a.PageData.Streams))
	}

	video := a.PageData.Streams[0]
	if video.Role != "video" {
		t.Errorf("streams[0].role = %q，期望 video", video.Role)
	}
	if video.Path != "streams.video[]" {
		t.Errorf("streams[0].path = %q，期望 streams.video[]", video.Path)
	}
	if want := []string{"url", "backupUrl[0]"}; !reflect.DeepEqual(video.URLPaths, want) {
		t.Errorf("streams[0].urlPaths = %v，期望 %v", video.URLPaths, want)
	}
	if video.IDPath != "quality" {
		t.Errorf("streams[0].idPath = %q，期望 quality", video.IDPath)
	}
	if want := map[string]string{"80": "1080P", "64": "720P"}; !reflect.DeepEqual(video.QualityMap, want) {
		t.Errorf("streams[0].qualityMap = %v，期望 %v", video.QualityMap, want)
	}
	if video.Ext != "m4s" {
		t.Errorf("streams[0].ext = %q，期望 m4s", video.Ext)
	}

	audio := a.PageData.Streams[1]
	if audio.Role != "audio" {
		t.Errorf("streams[1].role = %q，期望 audio", audio.Role)
	}
	if audio.Path != "streams.audio[0]" {
		t.Errorf("streams[1].path = %q，期望 streams.audio[0]", audio.Path)
	}
	if want := []string{"baseUrl"}; !reflect.DeepEqual(audio.URLPaths, want) {
		t.Errorf("streams[1].urlPaths = %v，期望 %v", audio.URLPaths, want)
	}
	if audio.IDPath != "id" {
		t.Errorf("streams[1].idPath = %q，期望 id", audio.IDPath)
	}
	if want := map[string]string{"30280": "192K"}; !reflect.DeepEqual(audio.QualityMap, want) {
		t.Errorf("streams[1].qualityMap = %v，期望 %v", audio.QualityMap, want)
	}
	if audio.Ext != "m4s" {
		t.Errorf("streams[1].ext = %q，期望 m4s", audio.Ext)
	}
}

// 这两段都是**可选**声明（[14 §5] 的字段表把它们标为可选）：
// 不写它们、只写其一、或只给最小形态，都必须照旧加载通过。
func TestLoad_MetadataAndPageDataAreOptional(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"两段都不写", `"title":{"fallback":"示例视频 {id}"}`},
		{"只有 metadata 的 cover", `"metadata":{"cover":{"selectors":["img"]}}`},
		{"metadata 用 text 属性", `"metadata":{"nickname":{"selectors":["h1"],"attribute":"text"}}`},
		{"metadata 用 data-src 属性", `"metadata":{"cover":{"selectors":["img"],"attribute":"data-src"}}`},
		{"pageData 只给 scriptMarkers", `"pageData":{"scriptMarkers":["__X__="],"streams":[
			{"role":"video","path":"a.b[]","urlPaths":["url"]}]}`},
		{"pageData 只给 globals 且不含可选路径", `"pageData":{"globals":["__X__"],"streams":[
			{"role":"video","path":"a.b[]","urlPaths":["url"]}]}`},
		{"pageData 含音频流且不带 ext", `"pageData":{"globals":["__X__"],"streams":[
			{"role":"audio","path":"a[]","urlPaths":["url","backup[1]"],"qualityMap":{"0":"示例画质"}}]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			set, err := loadDecl(t, tc.body)
			if err != nil {
				t.Fatalf("合法声明加载失败：%v", err)
			}
			a, ok := set.ByID("example")
			if !ok {
				t.Fatal("加载成功但拿不到适配器")
			}
			if tc.name == "两段都不写" && (a.Metadata != nil || a.PageData != nil) {
				t.Errorf("两段都没写却被解析出内容：metadata=%+v pageData=%+v", a.Metadata, a.PageData)
			}
		})
	}
}

// TestValidatePathExpression 直接测路径方言（两端共用，[14 §5.5]）。
func TestValidatePathExpression(t *testing.T) {
	valid := []struct {
		path       string
		allowIndex bool
	}{
		{"videoData.title", true},
		{"data.dash.video[]", true},
		{"a.b[0].url", true},
		{"streams[10]", true},
		{"id", false},
		{"a.b.c", false},
	}
	for _, tc := range valid {
		t.Run("合法/"+tc.path, func(t *testing.T) {
			if err := validatePathExpression("example", "pageData.streams[0].path", tc.path, tc.allowIndex); err != nil {
				t.Errorf("合法路径 %q 被判为非法：%v", tc.path, err)
			}
		})
	}

	invalid := []struct {
		name       string
		path       string
		allowIndex bool
		want       string
	}{
		{"空路径", "", true, "空路径"},
		{"只有空白", "   ", true, "空路径"},
		{"连续的点", "a..b[]", true, "空的段"},
		{"首部有点", ".a.b", true, "空的段"},
		{"尾部有点", "a.b.", true, "空的段"},
		{"下标未闭合", "a[", true, "下标"},
		{"下标非数字", "a[x]", true, "下标"},
		{"下标为负", "a[-1]", true, "下标"},
		{"两个下标", "a[0][1]", true, "下标"},
		{"落单的右括号", "a]", true, "落单"},
		{"只有下标没有字段名", "[0].a", true, "没有字段名"},
		{"idPath 不得含迭代", "a[]", false, "不得写"},
		{"idPath 不得含下标", "a[0]", false, "不得写"},
	}
	for _, tc := range invalid {
		t.Run("非法/"+tc.name, func(t *testing.T) {
			err := validatePathExpression("example", "pageData.streams[0].path", tc.path, tc.allowIndex)
			if err == nil {
				t.Fatalf("非法路径 %q 却通过了校验", tc.path)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("错误里应指出 %q，实际：%v", tc.want, err)
			}
			if !strings.Contains(err.Error(), "pageData.streams[0].path") {
				t.Errorf("错误里应指出是哪个字段，实际：%v", err)
			}
		})
	}
}

// TestLoad_RejectsBadMetadataAndPageData 覆盖 [14 §5.5] 的每一条校验：
// 每条用例只坏一处，断言错误信息里能看出是**哪一条**（A-119 的口径）。
func TestLoad_RejectsBadMetadataAndPageData(t *testing.T) {
	longSelector := strings.Repeat("x", declarationTextMaxLen+1)
	longGlobal := strings.Repeat("g", declarationTextMaxLen+1)
	longLabel := strings.Repeat("画", qualityLabelMaxLen+1)

	const videoStream = `{"role":"video","path":"a.b[]","urlPaths":["url"]}`

	cases := []struct {
		name string
		body string
		want []string
	}{
		{
			name: "selectors 是空数组",
			body: `"metadata":{"nickname":{"selectors":[]}}`,
			want: []string{"metadata.nickname", "selectors"},
		},
		{
			name: "selectors 项只有空白",
			body: `"metadata":{"cover":{"selectors":["   "]}}`,
			want: []string{"metadata.cover.selectors[0]", "只有空白"},
		},
		{
			name: "selectors 项超长",
			body: `"metadata":{"description":{"selectors":["` + longSelector + `"]}}`,
			want: []string{"metadata.description.selectors[0]", "超过上限"},
		},
		{
			name: "metadata 子对象没有 selectors",
			body: `"metadata":{"nickname":{}}`,
			want: []string{"metadata.nickname", "selectors"},
		},
		{
			name: "attribute 非法",
			body: `"metadata":{"cover":{"selectors":["img"],"attribute":"dataset"}}`,
			want: []string{"metadata.cover.attribute", "data-src"},
		},
		{
			name: "selectors 里夹带完整 URL",
			body: `"metadata":{"cover":{"selectors":["https://example.com/a.png"]}}`,
			want: []string{"metadata.cover.selectors[0]", "A-107"},
		},
		{
			name: "selectors 里夹带 cookie",
			body: `"metadata":{"nickname":{"selectors":["[data-COOKIE-name]"]}}`,
			want: []string{"metadata.nickname.selectors[0]", "cookie"},
		},
		{
			name: "pageData 只有 globals 没有 streams",
			body: `"pageData":{"globals":["__PLAYER_STATE__"]}`,
			want: []string{"streams", "A-119"},
		},
		{
			name: "pageData 的 streams 是空数组",
			body: `"pageData":{"globals":["__X__"],"streams":[]}`,
			want: []string{"streams"},
		},
		{
			name: "pageData 两个取值来源都是空的",
			body: `"pageData":{"titlePaths":["video.title"],"streams":[` + videoStream + `]}`,
			want: []string{"globals", "scriptMarkers"},
		},
		{
			name: "streams 的 role 不在白名单",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"text","path":"a[]","urlPaths":["url"]}]}`,
			want: []string{"pageData.streams[0].role", "video / audio / subtitle"},
		},
		{
			name: "streams 的 role 缺失",
			body: `"pageData":{"globals":["__X__"],"streams":[{"path":"a[]","urlPaths":["url"]}]}`,
			want: []string{"pageData.streams[0].role"},
		},
		{
			name: "streams 的 path 语法非法（连续的点）",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a..b[]","urlPaths":["url"]}]}`,
			want: []string{"pageData.streams[0].path", "空的段"},
		},
		{
			name: "streams 的 path 语法非法（下标未闭合）",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[","urlPaths":["url"]}]}`,
			want: []string{"pageData.streams[0].path", "下标"},
		},
		{
			name: "streams 的 path 是空的",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"  ","urlPaths":["url"]}]}`,
			want: []string{"pageData.streams[0].path", "空路径"},
		},
		{
			name: "streams 的 urlPaths 是空的",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":[]}]}`,
			want: []string{"pageData.streams[0].urlPaths"},
		},
		{
			name: "streams 的 urlPaths 项为空",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":["url","  "]}]}`,
			want: []string{"pageData.streams[0].urlPaths[1]", "空路径"},
		},
		{
			name: "streams 的 idPath 含 []",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":["url"],"idPath":"quality[]"}]}`,
			want: []string{"pageData.streams[0].idPath", "不得写"},
		},
		{
			name: "streams 的 idPath 含 [0]",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":["url"],"idPath":"q[0]"}]}`,
			want: []string{"pageData.streams[0].idPath", "不得写"},
		},
		{
			name: "qualityMap 的值是空的",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":["url"],"idPath":"q","qualityMap":{"80":""}}]}`,
			want: []string{`qualityMap["80"]`, "空的"},
		},
		{
			name: "qualityMap 的键是空的",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":["url"],"idPath":"q","qualityMap":{"":"1080P"}}]}`,
			want: []string{"qualityMap", "空键"},
		},
		{
			name: "qualityMap 的值超长",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":["url"],"idPath":"q","qualityMap":{"80":"` + longLabel + `"}}]}`,
			want: []string{`qualityMap["80"]`, "超过上限"},
		},
		{
			name: "streams 的 ext 非法",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":["url"],"ext":"M4S"}]}`,
			want: []string{"pageData.streams[0].ext", "小写字母"},
		},
		{
			name: "streams 的 ext 超长",
			body: `"pageData":{"globals":["__X__"],"streams":[{"role":"video","path":"a[]","urlPaths":["url"],"ext":"m4sxxxxxxxxx"}]}`,
			want: []string{"pageData.streams[0].ext"},
		},
		{
			name: "globals 里夹带完整 URL",
			body: `"pageData":{"globals":["https://example.com/state"],"streams":[` + videoStream + `]}`,
			want: []string{"pageData.globals[0]", "A-107"},
		},
		{
			name: "globals 项只有空白",
			body: `"pageData":{"globals":["   "],"streams":[` + videoStream + `]}`,
			want: []string{"pageData.globals[0]", "只有空白"},
		},
		{
			name: "globals 项超长",
			body: `"pageData":{"globals":["` + longGlobal + `"],"streams":[` + videoStream + `]}`,
			want: []string{"pageData.globals[0]", "超过上限"},
		},
		{
			name: "scriptMarkers 里夹带 cookie",
			body: `"pageData":{"scriptMarkers":["document.cookie="],"streams":[` + videoStream + `]}`,
			want: []string{"pageData.scriptMarkers[0]", "cookie"},
		},
		{
			name: "titlePaths 语法非法",
			body: `"pageData":{"globals":["__X__"],"titlePaths":["video.title["],"streams":[` + videoStream + `]}`,
			want: []string{"pageData.titlePaths[0]", "下标"},
		},
		{
			name: "drmPaths 项为空",
			body: `"pageData":{"globals":["__X__"],"drmPaths":[""],"streams":[` + videoStream + `]}`,
			want: []string{"pageData.drmPaths[0]", "空路径"},
		},
		{
			name: "groupKeyPaths 语法非法",
			body: `"pageData":{"globals":["__X__"],"groupKeyPaths":["video..id"],"streams":[` + videoStream + `]}`,
			want: []string{"pageData.groupKeyPaths[0]", "空的段"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadDecl(t, tc.body)
			if err == nil {
				t.Fatalf("非法声明却加载成功（[14 §5.5] / 契约 A-119）：%s", tc.body)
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
