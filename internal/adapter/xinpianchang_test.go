package adapter

import (
	"strings"
	"testing"
)

// 本文件是新片场适配器的桌面侧落点（[14 §8] 的 A-112）。
//
// 与 adapter_test.go 的分工：那边按字段做数据驱动断言（数量、顺序、capture 开关）；
// 这里钉住**声明消费者**的行为——身份规则收敛、规范地址、取不到 ID 时的丢弃，
// 以及"单文件 MP4 不拆轨"这个本适配器最关键的取舍（见 §2）。
//
// 依据（2026-10-17 调试采集，`debug/capture-20261017.jsonl`）：
// `https://www.xinpianchang.com/a13825133` 的 `<video src>` 是真实 MP4 直链
// （`us-xpc5-l2.xpccdn.com/.../*.mp4?e=…`，响应头 application/octet-stream），
// 裸 UA 即可 206 分段下载；页面本身对非浏览器请求回 403。

const xinpianchangVideoURL = "https://www.xinpianchang.com/a13825133"

// TestXinpianchang_ResolveID 身份规则：内容页地址 `/a<数字>` 收敛到同一个 ID。
func TestXinpianchang_ResolveID(t *testing.T) {
	xpc := loadXinpianchang(t)

	cases := []struct {
		why string
		url string
		id  string
		ok  bool
	}{
		{"内容页", xinpianchangVideoURL, "13825133", true},
		{"尾斜杠", "https://www.xinpianchang.com/a13825133/", "13825133", true},
		{"带查询串", "https://www.xinpianchang.com/a13825133?from=xpc", "13825133", true},
		{"带锚点", "https://www.xinpianchang.com/a13825133#comments", "13825133", true},
		{"编辑器子域", "https://edu.xinpianchang.com/a13825133", "13825133", true},
		{"首页不取 ID", "https://www.xinpianchang.com/recommend", "", false},
		{"数字太短不像内容 ID", "https://www.xinpianchang.com/a123", "", false},
		{"非 a 前缀路径", "https://www.xinpianchang.com/video/13825133", "", false},
		{"空地址", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.why, func(t *testing.T) {
			id, ok := xpc.ResolveID(tc.url)
			if ok != tc.ok || id != tc.id {
				t.Fatalf("ResolveID(%q) = (%q, %v)，期望 (%q, %v)", tc.url, id, ok, tc.id, tc.ok)
			}
		})
	}
}

// TestXinpianchang_CanonicalURL 规范地址：ID 填进 `identity.canonical`，
// 且规范地址是不动点（再解析仍取到同一个 ID）。
func TestXinpianchang_CanonicalURL(t *testing.T) {
	xpc := loadXinpianchang(t)
	if xpc.Identity == nil || !strings.Contains(xpc.Identity.Canonical, "{id}") {
		t.Fatalf("identity.canonical = %+v，必须带 {id} 占位符", xpc.Identity)
	}

	id, ok := xpc.ResolveID("https://edu.xinpianchang.com/a13825133")
	if !ok {
		t.Fatal("子域地址取不到 ID")
	}
	canonical := canonicalOf(xpc, id)
	if canonical != xinpianchangVideoURL {
		t.Fatalf("规范化地址 = %q，期望 %q", canonical, xinpianchangVideoURL)
	}
	again, ok := xpc.ResolveID(canonical)
	if !ok || again != id {
		t.Fatalf("规范地址再解析 = (%q, %v)，期望仍为 %q", again, ok, id)
	}
}

// TestXinpianchang_CaptureIsDirectOnly 抓取栏：允许直连流（不走页面解析）、
// 不要求 blob 源、**不声明裸流分轨**。
//
// 最后一条是本适配器最重要的取舍：直链是单文件完整 MP4（视频+音轨在同一文件里），
// 若声明 `unboundStreamRoles`（`.mp4 → video`），候选会被当成"显式视频轨"走分轨
// 合并，ffmpeg 只 map 视频流，文件里的音轨反而被丢掉。不声明时候选落为普通文件，
// 界面默认直链下载（direct），完整文件原样保存。B 站那种音视频**分离**的 DASH
// 才需要分轨声明（[14 §5.6]）。
func TestXinpianchang_CaptureIsDirectOnly(t *testing.T) {
	xpc := loadXinpianchang(t)
	if xpc.Capture == nil {
		t.Fatal("xinpianchang 必须声明 capture 段")
	}
	if !xpc.Capture.AllowDirectStream {
		t.Error("必须允许直连流：页面播放器给的是 http 直链，不是 blob")
	}
	if xpc.Capture.RequireBlobSource {
		t.Error("不能要求 blob 源：新片场播放器是 http 直链")
	}
	if !xpc.Capture.AllowUnboundStream {
		t.Error("必须允许网络层裸流：播放器请求的直链会计入 webRequest 候选")
	}
	if len(xpc.Capture.UnboundStreamRoles) != 0 {
		t.Errorf("单文件完整 MP4 不应声明裸流分轨（会让 UI 走分轨合并丢音轨）：%+v", xpc.Capture.UnboundStreamRoles)
	}
	if len(xpc.Capture.Containers) != 1 || xpc.Capture.Containers[0] != "video" {
		t.Errorf("capture.containers = %v，期望只认 video 容器", xpc.Capture.Containers)
	}
	if xpc.Capture.PrimarySelection != "current-player" {
		t.Errorf("capture.primarySelection = %q，期望 current-player（页面上只有一个主播放器）", xpc.Capture.PrimarySelection)
	}
}

// loadXinpianchang 从真实适配器集合里取新片场声明（失败即测试失败）。
func loadXinpianchang(t *testing.T) *Adapter {
	t.Helper()
	set, err := Load(repoAdapters)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	xpc, ok := set.ByID("xinpianchang")
	if !ok {
		t.Fatal("找不到 xinpianchang 适配器")
	}
	return xpc
}
