package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// repoAdapters 是仓库里的唯一事实源目录（契约 A-104）。
// 测试的工作目录是本包目录，所以向上两级。
const repoAdapters = "../../adapters"

func TestLoad_RealAdapters(t *testing.T) {
	set, err := Load(repoAdapters)
	if err != nil {
		t.Fatalf("加载 %s 失败：%v", repoAdapters, err)
	}
	if set.Len() != 6 {
		t.Fatalf("适配器数量 = %d，期望 6（bilibili、douyin、generic、instagram、vimeo、xinpianchang）", set.Len())
	}
	// 顺序按目录名排序，是稳定的。
	all := set.All()
	wantOrder := []string{"bilibili", "douyin", GenericID, "instagram", "vimeo", "xinpianchang"}
	for i, want := range wantOrder {
		if all[i].ID != want {
			t.Fatalf("加载顺序第 %d 个 = %q，期望 %q", i, all[i].ID, want)
		}
	}

	douyin, ok := set.ByID("douyin")
	if !ok {
		t.Fatal("找不到 douyin 适配器")
	}
	if douyin.Name != "抖音" {
		t.Errorf("douyin.name = %q，期望 抖音", douyin.Name)
	}
	if douyin.Match.Priority != 100 {
		t.Errorf("douyin.match.priority = %d，期望 100", douyin.Match.Priority)
	}
	if len(douyin.Match.Hosts) != 2 {
		t.Errorf("douyin.match.hosts = %v，期望两条（精确 + 通配）", douyin.Match.Hosts)
	}
	if douyin.Capture == nil || douyin.Capture.PrimarySelection != "current-player" {
		t.Errorf("douyin.capture.primarySelection 不是 current-player：%+v", douyin.Capture)
	}
	if douyin.Resolve == nil || douyin.Resolve.Engine != "yt-dlp" {
		t.Errorf("douyin.resolve.engine 不是 yt-dlp：%+v", douyin.Resolve)
	}
	if douyin.CodeReason != nil {
		t.Errorf("douyin 是 L1（[14 §10]），不得有 codeReason：%q", *douyin.CodeReason)
	}
	if _, err := os.Stat(filepath.Join(repoAdapters, "douyin", "extension.js")); err == nil {
		t.Error("douyin 是 L1，目录里不得有 extension.js（A-101：能用 L1 表达就禁止写 L2）")
	}
	if len(douyin.Identity.URLRules) != 3 {
		t.Errorf("douyin.identity.urlRules 数量 = %d，期望 3（路径、查询参数、文本规则，[14 §5.4]）",
			len(douyin.Identity.URLRules))
	}
	if douyin.UpdatedFor != nil {
		t.Errorf("douyin.updatedFor = %v，期望 null（从未按新架构核对，[14 §10]）", *douyin.UpdatedFor)
	}
	if len(douyin.Errors) != 2 {
		t.Errorf("douyin.errors 数量 = %d，期望 2", len(douyin.Errors))
	}

	generic, ok := set.ByID(GenericID)
	if !ok {
		t.Fatal("找不到 generic 适配器")
	}
	if generic.Match.Priority != 0 {
		t.Errorf("generic.match.priority = %d，期望 0（[14 §5]）", generic.Match.Priority)
	}
	if generic.Capture == nil || !generic.Capture.RequireBlobSource || generic.Capture.AllowDirectStream {
		t.Errorf("generic 的通用约束不对：%+v", generic.Capture)
	}

	// 阶段 3 新增的三个站点适配器（[14 §10]、[14 §11]）。
	// 它们都必须是 L1：只用声明表达，目录里不能有 extension.js（A-101/A-102）。
	for _, id := range []string{"bilibili", "vimeo", "instagram"} {
		site, ok := set.ByID(id)
		if !ok {
			t.Fatalf("找不到 %s 适配器", id)
		}
		if site.Match.Priority != 100 {
			t.Errorf("%s.match.priority = %d，期望 100（[14 §5.3]：站点适配器优先于 generic）", id, site.Match.Priority)
		}
		if _, err := os.Stat(filepath.Join(repoAdapters, id, "extension.js")); err == nil {
			t.Errorf("%s 是 L1，目录里不得有 extension.js（A-101）", id)
		}
	}
	// `updatedFor` 只写"真的按真实页面核对过"的时间：bilibili / vimeo 在 2026-10-08
	// 用匿名会话核对过；instagram 首页只返回 JS 外壳（拿不到 og 标签），所以照实写 null。
	for _, id := range []string{"bilibili", "vimeo"} {
		site, _ := set.ByID(id)
		if site.UpdatedFor == nil || *site.UpdatedFor == "" {
			t.Errorf("%s.updatedFor 是空的：本轮已按真实页面核对，应写 YYYY-MM（[14 §5]）", id)
		}
	}

	bilibili, ok := set.ByID("bilibili")
	if !ok {
		t.Fatal("找不到 bilibili 适配器")
	}
	if bilibili.Capture == nil || len(bilibili.Capture.Containers) != 1 || bilibili.Capture.Containers[0] != "#bilibili-player" {
		t.Errorf("bilibili.capture.containers = %+v，期望逐字 [#bilibili-player]（2026-10-08 实测）", bilibili.Capture)
	}
	// 2026-10-16 实测：B 站首屏已不再内联 `__playinfo__`（抓到的 HTML 里只有两处
	// **引用**：`if (window.__playinfo__)` 与 `playUrl: window.__playinfo__`），DASH
	// 直链只出现在网络请求里。不声明这一条，扩展按 B-205 把无法归属的裸媒体请求
	// 全部隐藏，该站就永远零候选（用户实测反馈即此）。
	if !bilibili.Capture.AllowUnboundStream {
		t.Error("bilibili 必须声明 capture.allowUnboundStream（[14 §5.6]）")
	}
	// 2026-10-17 CDP 实测：B 站裸流的响应头不能用来分轨——PCDN 节点把**音频轨**
	// 也回成 `video/mp4`，主 CDN 回 `application/octet-stream`。扩展按 MIME 推断
	// 会把音频当视频提交，产物因此 `output_no_video`（用户第四测现场）。
	// q 码藏在文件名里且稳定：`-302xx.m4s` 是音频、`-300xx` / `-1xxxxx.m4s` 是视频。
	roles := bilibili.Capture.UnboundStreamRoles
	if len(roles) != 2 {
		t.Fatalf("bilibili.capture.unboundStreamRoles 数量 = %d，期望 2（音频规则在前、视频规则在后）", len(roles))
	}
	if roles[0].Role != "audio" || roles[1].Role != "video" {
		t.Errorf("bilibili 裸流分轨规则的角色顺序不对：%+v", roles)
	}
	for _, tc := range []struct{ pathname, role string }{
		{"/upgcxcode/99/91/137649199/137649199_da2-1-30216.m4s", "audio"},
		{"/upgcxcode/99/91/137649199/137649199_da2-1-30232.m4s", "audio"},
		{"/upgcxcode/99/91/137649199/137649199_da2-1-30280.m4s", "audio"},
		{"/upgcxcode/99/91/137649199/137649199_da2-1-30016.m4s", "video"},
		{"/upgcxcode/99/91/137649199/137649199_da2-1-30032.m4s", "video"},
		{"/upgcxcode/99/91/137649199/137649199_da2x1-1-100110.m4s", "video"},
		{"/upgcxcode/99/91/137649199/137649199_da2x1-1-100022.m4s", "video"},
	} {
		if got := unboundStreamRoleOf(roles, tc.pathname); got != tc.role {
			t.Errorf("裸流分轨：%s 期望 %s，实际 %q（[14 §5.6]）", tc.pathname, tc.role, got)
		}
	}
	if bilibili.Metadata == nil || bilibili.Metadata.Nickname == nil || bilibili.Metadata.Description == nil ||
		bilibili.Metadata.Cover == nil {
		t.Errorf("bilibili.metadata 三段都要有（UP 名、标题、og 封面）：%+v", bilibili.Metadata)
	}
	if bilibili.PageData == nil {
		t.Fatal("bilibili 必须有 pageData 段（DASH 流目录是它的主要抓取来源）")
	}
	if len(bilibili.PageData.Streams) != 3 {
		t.Errorf("bilibili.pageData.streams 数量 = %d，期望 3（DASH 视频 + DASH 音频 + durl 兜底）",
			len(bilibili.PageData.Streams))
	}
	if labels := bilibili.PageData.Streams[0].QualityMap; labels["80"] != "1080P" || labels["127"] != "8K" {
		t.Errorf("bilibili 画质码表不对：80=%q、127=%q", labels["80"], labels["127"])
	}
	if len(bilibili.PageData.DRMPaths) != 2 {
		t.Errorf("bilibili.pageData.drmPaths 数量 = %d，期望 2（pssh / contentProtection）", len(bilibili.PageData.DRMPaths))
	}
	if len(bilibili.Identity.URLRules) != 3 {
		t.Errorf("bilibili.identity.urlRules 数量 = %d，期望 3（BV 路径、av 路径、文本兜底）", len(bilibili.Identity.URLRules))
	}
	// `requireId: true` 只影响**页面解析候选**（`content-script.js` 的 `planAdapterDiscovery`）。
	// 番剧/直播页取不到 BV/av 号，那条"页面已加载"候选会被丢弃；但同一个函数末尾仍会走
	// `reportDeclaredPageData`，`__playinfo__` 里的 DASH 流目录照样产出带角色的候选。
	if !bilibili.Identity.RequireID {
		t.Error("bilibili 的 requireId 应为 true（取不到 ID 的页面不产出无法归属的页面解析候选，[14 §5]）")
	}

	vimeo, ok := set.ByID("vimeo")
	if !ok {
		t.Fatal("找不到 vimeo 适配器")
	}
	if vimeo.Capture == nil || vimeo.Capture.PrimarySelection != "current-player" || !vimeo.Capture.AllowDirectStream {
		t.Errorf("vimeo.capture 不对：%+v", vimeo.Capture)
	}
	if vimeo.PageData == nil || len(vimeo.PageData.Streams) != 3 {
		t.Fatalf("vimeo.pageData.streams 期望 3（HLS + DASH + progressive）：%+v", vimeo.PageData)
	}
	if vimeo.PageData.Streams[0].Path != "playerConfig.request.files.hls.cdns.*" {
		t.Errorf("vimeo HLS 路径 = %q，期望 playerConfig.request.files.hls.cdns.*（通配段取每个 CDN）",
			vimeo.PageData.Streams[0].Path)
	}

	instagram, ok := set.ByID("instagram")
	if !ok {
		t.Fatal("找不到 instagram 适配器")
	}
	// Instagram 只需要展示声明：媒体本身由通用网络层捕获（字节区间 / efg 归一化在后台完成，
	// 见 [14 §5.5] 与 tests/js/test_adapter_page_data.js 的 D 组）。
	if instagram.PageData != nil {
		t.Errorf("instagram 不应有 pageData 段（匿名页面拿不到流目录，写了取不到值）：%+v", instagram.PageData)
	}
	if instagram.Metadata == nil || instagram.Metadata.Description == nil || instagram.Metadata.Cover == nil {
		t.Errorf("instagram.metadata 需要 description 与 cover：%+v", instagram.Metadata)
	}

	// 新片场（2026-10-17 调试采集确认）：视频页的 `<video src>` 是**可直连的真实
	// MP4 直链**（`us-xpc5-l2.xpccdn.com/.../*.mp4?e=…&j=…`），只带浏览器 UA 就能
	// 206 分段下载——所以 `allowDirectStream` 必须为 true：直链候选比"页面解析"候选
	// 更可靠（后者要桌面端再解析页面，而新片场对非浏览器请求回 403）。
	//
	// 这里**刻意不声明 `unboundStreamRoles`**：直链是单文件完整 MP4（视频+音轨在同一
	// 文件里，响应 MIME 是 `application/octet-stream`）。若声明 `.mp4 → video`，候选会
	// 被当成"显式视频轨"走分轨合并（ffmpeg 只 map 视频流），把文件里的音轨丢掉；不声明
	// 时候选落为普通文件、界面默认直链下载（direct），完整文件原样保存。B 站那种音视频
	// **分离**的 DASH 才需要分轨声明（[14 §5.6]）。
	xpc, ok := set.ByID("xinpianchang")
	if !ok {
		t.Fatal("找不到 xinpianchang 适配器")
	}
	if xpc.Name != "新片场" {
		t.Errorf("xinpianchang.name = %q，期望 新片场", xpc.Name)
	}
	if xpc.Match.Priority != 90 {
		t.Errorf("xinpianchang.match.priority = %d，期望 90", xpc.Match.Priority)
	}
	if xpc.Capture == nil || !xpc.Capture.AllowDirectStream || !xpc.Capture.AllowUnboundStream {
		t.Errorf("xinpianchang.capture 必须同时允许直链与裸流：%+v", xpc.Capture)
	}
	if xpc.Capture != nil && xpc.Capture.RequireBlobSource {
		t.Error("xinpianchang 的播放器用 http 直链（非 blob），requireBlobSource 必须为 false")
	}
	if xpc.Capture != nil && len(xpc.Capture.UnboundStreamRoles) != 0 {
		t.Errorf("xinpianchang 是单文件完整 MP4，不应声明裸流分轨（会让 UI 走分轨合并丢音轨）：%+v", xpc.Capture.UnboundStreamRoles)
	}
	if xpc.PageData != nil {
		t.Errorf("xinpianchang 不应有 pageData 段（页面没有可声明的内联视频数据）：%+v", xpc.PageData)
	}
	if xpc.UpdatedFor != nil {
		t.Errorf("xinpianchang.updatedFor = %v，期望 null（只经调试采集核对，未按新架构人工核对页面，[14 §10]）", *xpc.UpdatedFor)
	}
	if len(xpc.Identity.URLRules) != 2 {
		t.Errorf("xinpianchang.identity.urlRules 数量 = %d，期望 2（路径 + 文本兜底）", len(xpc.Identity.URLRules))
	}
}

// ---------------------------------------------------------------------------
// 匹配（[14 §5.3]）
// ---------------------------------------------------------------------------

func TestMatch_RealSet(t *testing.T) {
	set, err := Load(repoAdapters)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}

	cases := []struct {
		host string
		want string
		why  string
	}{
		{"www.douyin.com", "douyin", "精确域名"},
		{"douyin.com", "douyin", "精确域名（裸域在 hosts 里显式列出）"},
		{"v.douyin.com", "douyin", "子域命中 *.douyin.com"},
		{"WWW.DOUYIN.COM", "douyin", "大小写不敏感"},
		{"www.douyin.com:443", "douyin", "带端口也要命中"},
		{"www.douyin.com.", "douyin", "末尾点归一化"},
		{"example.com", GenericID, "没有适配器时用 generic 兜底"},
		{"sub.example.com", GenericID, "generic 的 hosts 是 *"},
		{"", "", "空主机名不匹配任何适配器"},
	}
	for _, tc := range cases {
		t.Run(tc.host+"/"+tc.why, func(t *testing.T) {
			got := set.Match(tc.host)
			if tc.want == "" {
				if got != nil {
					t.Fatalf("匹配到 %q，期望 nil", got.ID)
				}
				return
			}
			if got == nil {
				t.Fatalf("没有匹配到适配器，期望 %q", tc.want)
			}
			if got.ID != tc.want {
				t.Fatalf("匹配到 %q，期望 %q", got.ID, tc.want)
			}
		})
	}
}

func TestMatch_PriorityBeatsPrecision(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "generic", `{"id":"generic","name":"通用","version":1,"updatedFor":null,
		"match":{"hosts":["*"],"priority":0},
		"capture":{"primarySelection":"all","allowDirectStream":false,"requireBlobSource":true}}`)
	writeAdapter(t, root, "precise", `{"id":"precise","name":"精确","version":1,"updatedFor":null,
		"match":{"hosts":["video.example.com"],"priority":10}}`)
	writeAdapter(t, root, "wild", `{"id":"wild","name":"通配","version":1,"updatedFor":null,
		"match":{"hosts":["*.example.com"],"priority":50}}`)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if got := set.Match("video.example.com"); got == nil || got.ID != "wild" {
		t.Fatalf("匹配到 %v，期望 wild——优先级高的先胜（[14 §5.3] 第 1 条）", got)
	}
	if got := set.Match("other.example.com"); got == nil || got.ID != "wild" {
		t.Fatalf("匹配到 %v，期望 wild", got)
	}
}

func TestMatch_ExactBeatsWildcardAtSamePriority(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "generic", `{"id":"generic","name":"通用","version":1,"updatedFor":null,
		"match":{"hosts":["*"],"priority":0},
		"capture":{"primarySelection":"all","allowDirectStream":false,"requireBlobSource":true}}`)
	writeAdapter(t, root, "exact", `{"id":"exact","name":"精确","version":1,"updatedFor":null,
		"match":{"hosts":["video.example.com"],"priority":100}}`)
	writeAdapter(t, root, "wild", `{"id":"wild","name":"通配","version":1,"updatedFor":null,
		"match":{"hosts":["*.example.com"],"priority":100}}`)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	if got := set.Match("video.example.com"); got == nil || got.ID != "exact" {
		t.Fatalf("匹配到 %v，期望 exact——同优先级下精确域名优先（[14 §5.3] 第 2 条）", got)
	}
	if got := set.Match("other.example.com"); got == nil || got.ID != "wild" {
		t.Fatalf("匹配到 %v，期望 wild", got)
	}
}

func TestMatch_WildcardDoesNotCoverBareDomain(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "generic", `{"id":"generic","name":"通用","version":1,"updatedFor":null,
		"match":{"hosts":["*"],"priority":0},
		"capture":{"primarySelection":"all","allowDirectStream":false,"requireBlobSource":true}}`)
	writeAdapter(t, root, "wild", `{"id":"wild","name":"通配","version":1,"updatedFor":null,
		"match":{"hosts":["*.example.com"],"priority":100}}`)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	// `*.example.com` 只覆盖子域；裸域要写一条精确规则。这条语义必须在
	// adapters/<id>/README.md 的「匹配范围」里说明（[14 §7.2]）。
	if got := set.Match("example.com"); got == nil || got.ID != GenericID {
		t.Fatalf("裸域匹配到 %v，期望 generic（通配不覆盖裸域）", got)
	}
	if got := set.Match("a.example.com"); got == nil || got.ID != "wild" {
		t.Fatalf("子域匹配到 %v，期望 wild", got)
	}
}

// ---------------------------------------------------------------------------
// 加载期校验（A-101 / A-103 / A-114 / A-115 / A-116）
// ---------------------------------------------------------------------------

func TestLoad_RejectsIDMismatch(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "douyin", `{"id":"douyin-video","name":"抖音","version":1,"updatedFor":null,
		"match":{"hosts":["douyin.com"],"priority":100}}`)

	_, err := Load(root)
	if err == nil {
		t.Fatal("id 与目录名不一致却加载成功（契约 A-114）")
	}
	if !strings.Contains(err.Error(), "douyin-video") || !strings.Contains(err.Error(), "douyin") {
		t.Errorf("错误里应同时指出两个值，实际：%v", err)
	}
}

func TestLoad_RejectsUnknownField(t *testing.T) {
	root := t.TempDir()
	// `prority` 是拼错的 priority：必须当场报错，而不是安静地按 0 生效。
	writeAdapter(t, root, "typo", `{"id":"typo","name":"错字","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"prority":100}}`)

	_, err := Load(root)
	if err == nil {
		t.Fatal("字段名拼错却加载成功")
	}
	if !strings.Contains(err.Error(), "prority") {
		t.Errorf("错误里应指出拼错的字段，实际：%v", err)
	}
}

func TestLoad_RejectsUncompilableRegex(t *testing.T) {
	root := t.TempDir()
	// 两端共用正则方言（Go RE2 + JS RegExp），lookahead 只有 JS 支持：
	// 这类声明必须在启动时就报错，而不是变成"只有浏览器里抓不到"。
	writeAdapter(t, root, "lookahead", `{"id":"lookahead","name":"前瞻","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":10},
		"identity":{"urlRules":[{"path":"^/v/(\\d+)(?=/x)","id":"$1"}]}}`)

	_, err := Load(root)
	if err == nil {
		t.Fatal("正则用了 lookahead（RE2 不支持）却加载成功（[14 §5.4]）")
	}
	if !strings.Contains(err.Error(), "lookahead") {
		t.Errorf("错误里应指出适配器 id，实际：%v", err)
	}
}

// TestLoad_RejectsBadUnboundStreamRoles 执行 [14 §5.6] 与契约 A-119：裸流分轨规则
// 写了就必须真的能起作用——角色只能 video/audio、正则两端都要能编译、
// 且只能在 allowUnboundStream 声明后使用。
func TestLoad_RejectsBadUnboundStreamRoles(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{
			name: "角色不在白名单",
			body: `"capture":{"allowUnboundStream":true,"unboundStreamRoles":[{"match":"^/a\\.m4s$","role":"subtitle"}]}`,
			want: "subtitle",
		},
		{
			name: "正则无法编译",
			body: `"capture":{"allowUnboundStream":true,"unboundStreamRoles":[{"match":"^/(x","role":"video"}]}`,
			want: "unboundStreamRoles",
		},
		{
			name: "match 为空",
			body: `"capture":{"allowUnboundStream":true,"unboundStreamRoles":[{"match":"  ","role":"audio"}]}`,
			want: "match",
		},
		{
			name: "没有声明 allowUnboundStream",
			body: `"capture":{"unboundStreamRoles":[{"match":"^/a\\.m4s$","role":"audio"}]}`,
			want: "allowUnboundStream",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeAdapter(t, root, "example", `{"id":"example","name":"示例","version":1,"updatedFor":null,
				"match":{"hosts":["example.com"],"priority":10},
				`+tc.body+`}`)

			_, err := Load(root)
			if err == nil {
				t.Fatalf("裸流分轨声明不合规却加载成功：%s", tc.body)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("错误里应指出 %q，实际：%v", tc.want, err)
			}
		})
	}
}

// 下面三个用例执行契约 A-119：声明必须**写了就起作用**。
func TestLoad_RejectsErrorRuleWithoutCodeOrMessage(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{
			name: "缺少 code",
			body: `"errors":[{"match":"Fresh cookies","message":"请刷新页面后重试"}]`,
		},
		{
			name: "缺少 message",
			body: `"errors":[{"match":"Fresh cookies","code":"example_session_expired"}]`,
		},
		{
			name: "message 只有空白",
			body: `"errors":[{"match":"Fresh cookies","code":"example_session_expired","message":"  "}]`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeAdapter(t, root, "example", `{"id":"example","name":"示例","version":1,"updatedFor":null,
				"match":{"hosts":["example.com"],"priority":10},
				`+tc.body+`}`)

			_, err := Load(root)
			if err == nil {
				t.Fatalf("错误映射缺字段却加载成功（契约 A-119）：%s", tc.body)
			}
			// 报错要能定位到具体是哪一条，否则整份声明得从头翻一遍。
			if !strings.Contains(err.Error(), "errors") {
				t.Errorf("错误里应指出是 errors 里的问题，实际：%v", err)
			}
		})
	}
}

func TestLoad_RejectsCanonicalWithoutID(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "example", `{"id":"example","name":"示例","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":10},
		"identity":{"canonical":"https://example.com/video/"}}`)

	_, err := Load(root)
	if err == nil {
		t.Fatal("identity.canonical 没有 {id} 占位符却加载成功（契约 A-119）")
	}
	if !strings.Contains(err.Error(), "{id}") {
		t.Errorf("错误里应指出缺 {id}，实际：%v", err)
	}
}

func TestLoad_RejectsCanonicalOnUndeclaredHost(t *testing.T) {
	// 规范化之后的地址会带着本页凭据去请求（B-304）：跨站规范化等于把用户的
	// Cookie 送到适配器自己都没声明的站点，必须在加载期拦住。
	root := t.TempDir()
	writeAdapter(t, root, "example", `{"id":"example","name":"示例","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":10},
		"identity":{"canonical":"https://cdn.example.net/video/{id}"}}`)

	_, err := Load(root)
	if err == nil {
		t.Fatal("canonical 指向未声明主机却加载成功（契约 A-119）")
	}
	if !strings.Contains(err.Error(), "cdn.example.net") {
		t.Errorf("错误里应指出越界的主机，实际：%v", err)
	}
}

func TestLoad_AcceptsCanonicalInsideDeclaredHosts(t *testing.T) {
	cases := []struct {
		name      string
		hosts     string
		canonical string
	}{
		{name: "精确域名", hosts: `["example.com"]`, canonical: "https://example.com/video/{id}"},
		{name: "通配域名的子域", hosts: `["*.example.com"]`, canonical: "https://www.example.com/video/{id}"},
		{name: "同站换路径与查询串", hosts: `["example.com"]`, canonical: "https://example.com/v/{id}?from=web"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeAdapter(t, root, "example", `{"id":"example","name":"示例","version":1,"updatedFor":null,
				"match":{"hosts":`+tc.hosts+`,"priority":10},
				"identity":{"canonical":"`+tc.canonical+`"},
				"resolve":{"engine":"yt-dlp","canonicalizePageUrl":true}}`)

			set, err := Load(root)
			if err != nil {
				t.Fatalf("合法声明加载失败（契约 A-119 不该误伤）：%v", err)
			}
			if _, ok := set.ByID("example"); !ok {
				t.Fatal("加载成功但拿不到适配器")
			}
		})
	}
}

func TestLoad_RejectsBrokenJSONWithPath(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "broken", `{"id":"broken","name":`)

	_, err := Load(root)
	if err == nil {
		t.Fatal("坏 JSON 却加载成功（契约 A-116）")
	}
	// 契约 A-116：报错必须**指出文件路径**，否则"这个站点突然抓不到了"无从排查。
	if !strings.Contains(err.Error(), FileName) {
		t.Errorf("错误里应指出文件名，实际：%v", err)
	}
	if !strings.Contains(err.Error(), "broken") {
		t.Errorf("错误里应指出是哪个适配器，实际：%v", err)
	}
}

func TestLoad_RejectsHostConflict(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "alpha", `{"id":"alpha","name":"甲","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":100}}`)
	writeAdapter(t, root, "beta", `{"id":"beta","name":"乙","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":100}}`)

	_, err := Load(root)
	if err == nil {
		t.Fatal("同域名同优先级却加载成功（契约 A-115）")
	}
	if !strings.Contains(err.Error(), "alpha") || !strings.Contains(err.Error(), "beta") {
		t.Errorf("错误里应列出两个目录名，实际：%v", err)
	}
}

func TestLoad_AllowsSameHostDifferentPriority(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "alpha", `{"id":"alpha","name":"甲","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":100}}`)
	writeAdapter(t, root, "beta", `{"id":"beta","name":"乙","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":10}}`)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("不同优先级不该冲突：%v", err)
	}
	if got := set.Match("example.com"); got == nil || got.ID != "alpha" {
		t.Fatalf("匹配到 %v，期望 alpha", got)
	}
}

func TestLoad_RejectsExtraEntries(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "extra", `{"id":"extra","name":"多余文件","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":100}}`)
	if err := os.WriteFile(filepath.Join(root, "extra", "helper.js"), []byte("// 不该在这里\n"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}

	_, err := Load(root)
	if err == nil {
		t.Fatal("目录里出现约定之外的文件却加载成功（契约 A-103）")
	}
	if !strings.Contains(err.Error(), "helper.js") {
		t.Errorf("错误里应指出多出来的文件，实际：%v", err)
	}
}

func TestLoad_RejectsExtensionWithoutCodeReason(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "coded", `{"id":"coded","name":"带代码","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":100}}`)
	if err := os.WriteFile(filepath.Join(root, "coded", "extension.js"), []byte("export function videoIdFromSignals() { return ''; }\n"), 0o644); err != nil {
		t.Fatalf("写文件失败：%v", err)
	}

	_, err := Load(root)
	if err == nil {
		t.Fatal("带 extension.js 却没写 codeReason 却加载成功（契约 A-101）")
	}
	if !strings.Contains(err.Error(), "codeReason") {
		t.Errorf("错误里应指出缺 codeReason，实际：%v", err)
	}
}

func TestLoad_RejectsEmptyRoot(t *testing.T) {
	if _, err := Load(t.TempDir()); err == nil {
		t.Fatal("空目录却加载成功——那样任何站点都抓不到，且原因不可见")
	}
}

func TestLoad_RejectsBadPrimarySelection(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "bad", `{"id":"bad","name":"坏取值","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":100},
		"capture":{"primarySelection":"newest"}}`)

	if _, err := Load(root); err == nil {
		t.Fatal("primarySelection 取值非法却加载成功（[14 §5.1]）")
	}
}

func TestLoad_RejectsBuiltinWithoutName(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "builtin", `{"id":"builtin","name":"内置","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":100},
		"resolve":{"engine":"builtin"}}`)

	if _, err := Load(root); err == nil {
		t.Fatal("engine 是 builtin 却没写 builtin 名却加载成功（[14 §5]）")
	}
}

// ---------------------------------------------------------------------------
// 身份规则与错误映射：用抖音的离线夹具（A-112）
// ---------------------------------------------------------------------------

type identityFixture struct {
	Note  string `json:"note"`
	Cases []struct {
		URL string `json:"url"`
		ID  string `json:"id"`
		Why string `json:"why"`
	} `json:"cases"`
}

type errorFixture struct {
	Note  string `json:"note"`
	Cases []struct {
		Upstream string `json:"upstream"`
		Code     string `json:"code"`
		Why      string `json:"why"`
	} `json:"cases"`
}

func TestResolveID_DouyinFixtures(t *testing.T) {
	douyin := loadDouyin(t)

	var fixture identityFixture
	readFixture(t, filepath.Join(repoAdapters, "douyin", "fixtures", "identity.json"), &fixture)
	if len(fixture.Cases) == 0 {
		t.Fatal("夹具是空的——那样这条测试什么都没验")
	}

	for _, tc := range fixture.Cases {
		t.Run(tc.URL+"/"+tc.Why, func(t *testing.T) {
			got, ok := douyin.ResolveID(tc.URL)
			if tc.ID == "" {
				if ok {
					t.Fatalf("取到 ID %q，期望取不到（%s）", got, tc.Why)
				}
				return
			}
			if !ok {
				t.Fatalf("取不到 ID，期望 %q（%s）", tc.ID, tc.Why)
			}
			if got != tc.ID {
				t.Fatalf("ID = %q，期望 %q", got, tc.ID)
			}
		})
	}
}

func TestResolveID_NoIdentityDeclared(t *testing.T) {
	generic := loadGeneric(t)
	// generic 没有 identity 段：取不到 ID 是正常结果，不是错误。
	if id, ok := generic.ResolveID("https://example.com/video/123"); ok {
		t.Fatalf("通用适配器不该解析出 ID，实际 %q", id)
	}
}

func TestMapError_DouyinFixtures(t *testing.T) {
	douyin := loadDouyin(t)

	var fixture errorFixture
	readFixture(t, filepath.Join(repoAdapters, "douyin", "fixtures", "errors.json"), &fixture)
	if len(fixture.Cases) == 0 {
		t.Fatal("夹具是空的——那样这条测试什么都没验")
	}

	for _, tc := range fixture.Cases {
		t.Run(tc.Why, func(t *testing.T) {
			code, message, ok := douyin.MapError(tc.Upstream)
			if tc.Code == "" {
				if ok {
					t.Fatalf("未声明的错误被翻译成了 %q", code)
				}
				return
			}
			if !ok {
				t.Fatalf("没有命中任何规则，期望 %q", tc.Code)
			}
			if code != tc.Code {
				t.Fatalf("code = %q，期望 %q", code, tc.Code)
			}
			if message == "" {
				t.Error("翻译出来的提示不得为空——用户看到空提示等于没有提示")
			}
		})
	}
}

func TestMapError_FirstMatchWins(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "ordered", `{"id":"ordered","name":"顺序","version":1,"updatedFor":null,
		"match":{"hosts":["example.com"],"priority":100},
		"errors":[
			{"match":"cookie","code":"first","message":"第一条"},
			{"match":"Fresh cookies","code":"second","message":"第二条"}
		]}`)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	ordered, _ := set.ByID("ordered")
	code, _, ok := ordered.MapError("ERROR: Fresh cookies are needed")
	if !ok || code != "first" {
		t.Fatalf("code = %q（ok=%v），期望 first——按声明顺序首个命中生效（[14 §5]）", code, ok)
	}
}

// ---------------------------------------------------------------------------

// unboundStreamRoleOf 按声明顺序匹配 pathname，首个命中生效——与扩展侧
// `unboundStreamRoleOf`（eagle-bridge-candidate-logic.js）是同一语义（[14 §5.6]）。
func unboundStreamRoleOf(rules []UnboundStreamRole, pathname string) string {
	for _, rule := range rules {
		re, err := regexp.Compile(rule.Match)
		if err != nil {
			continue
		}
		if re.MatchString(pathname) {
			return rule.Role
		}
	}
	return ""
}

func loadDouyin(t *testing.T) *Adapter {
	t.Helper()
	set, err := Load(repoAdapters)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	douyin, ok := set.ByID("douyin")
	if !ok {
		t.Fatal("找不到 douyin 适配器")
	}
	return douyin
}

func loadGeneric(t *testing.T) *Adapter {
	t.Helper()
	set, err := Load(repoAdapters)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	generic, ok := set.ByID(GenericID)
	if !ok {
		t.Fatal("找不到 generic 适配器")
	}
	return generic
}

func writeAdapter(t *testing.T, root, dir, body string) {
	t.Helper()
	dirPath := filepath.Join(root, dir)
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatalf("建目录失败：%v", err)
	}
	if err := os.WriteFile(filepath.Join(dirPath, FileName), []byte(body), 0o644); err != nil {
		t.Fatalf("写声明失败：%v", err)
	}
}

func readFixture(t *testing.T, path string, target any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读夹具失败：%v", err)
	}
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatalf("夹具解析失败：%v", err)
	}
}
