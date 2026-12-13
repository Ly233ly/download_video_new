package adapter

import (
	"strings"
	"testing"
)

// 契约 A-123（[14 §5.7]）的桌面端落点：`surface` 与两组捕获主机的**加载与校验**。
//
// 这里只钉住加载器的行为——声明怎么被读、什么时候报错、谁能读这两组主机、
// 以及"它不参与下载路径选择"。捕获子系统怎么消费它们属于另一侧
// （wechat_channels_test.go 按 T-ADP-12 断言捕获代码里不出现域名）。

// surfaceTestCapture 是一份最小的 `surface: "capture"` 声明（用于临时目录里的加载测试）。
const surfaceTestCapture = `{
  "id": "capture-site", "name": "捕获站", "version": 1, "updatedFor": null,
  "surface": "capture",
  "match": { "hosts": ["capture.example.com", "*.capture.example.com"], "priority": 100 },
  "capture": { "tlsHosts": ["capture.example.com", "*.capture.example.com"], "bypassHosts": ["cdn.example.com"] },
  "resolve": { "engine": "yt-dlp" }
}`

// surfaceTestPlain 是不写 `surface` 的普通下载适配器：缺省等价于 `extension`。
const surfaceTestPlain = `{
  "id": "plain", "name": "普通站", "version": 1, "updatedFor": null,
  "match": { "hosts": ["plain.example.com"], "priority": 100 }
}`

const surfaceTestGeneric = `{
  "id": "generic", "name": "通用", "version": 1, "updatedFor": null,
  "match": { "hosts": ["*"], "priority": 0 }
}`

// TestSurface_DefaultIsExtension：缺省 surface 等价于 `extension`，行为与新增字段之前一致。
func TestSurface_DefaultIsExtension(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "plain", surfaceTestPlain)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	plain, ok := set.ByID("plain")
	if !ok {
		t.Fatal("找不到 plain 适配器")
	}
	if plain.Surface != "" {
		t.Errorf("surface = %q，期望空串（adapter.json 里没写这个键）", plain.Surface)
	}
	if got := plain.SurfaceOrExtension(); got != SurfaceExtension {
		t.Errorf("SurfaceOrExtension() = %q，期望 %q（缺省等价于 extension，A-123）", got, SurfaceExtension)
	}
	if plain.IsCaptureOnly() {
		t.Error("没写 surface 的适配器不得被当成捕获适配器")
	}
	if tlsHosts, bypassHosts := plain.CaptureHosts(); len(tlsHosts) != 0 || len(bypassHosts) != 0 {
		t.Errorf("普通适配器的 CaptureHosts() = %v / %v，期望都为空", tlsHosts, bypassHosts)
	}
	if tlsHosts, bypassHosts := set.CaptureHosts(); len(tlsHosts) != 0 || len(bypassHosts) != 0 {
		t.Errorf("集合里没有捕获适配器时 Set.CaptureHosts() = %v / %v，期望都为 nil", tlsHosts, bypassHosts)
	}
}

// TestSurface_CaptureAdapterLoadsAndExposesHosts：`surface: "capture"` 加载成功，
// 两组主机可读、且是**副本**（捕获侧拿不到改声明内部状态的口子）。
func TestSurface_CaptureAdapterLoadsAndExposesHosts(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "capture-site", surfaceTestCapture)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("加载 surface: capture 的适配器失败：%v", err)
	}
	site, ok := set.ByID("capture-site")
	if !ok {
		t.Fatal("找不到 capture-site 适配器")
	}
	if got := site.SurfaceOrExtension(); got != SurfaceCapture {
		t.Errorf("SurfaceOrExtension() = %q，期望 %q", got, SurfaceCapture)
	}
	if !site.IsCaptureOnly() {
		t.Error("surface: capture 的适配器必须是 IsCaptureOnly")
	}

	wantTLS := []string{"capture.example.com", "*.capture.example.com"}
	wantBypass := []string{"cdn.example.com"}
	tlsHosts, bypassHosts := site.CaptureHosts()
	if strings.Join(tlsHosts, ",") != strings.Join(wantTLS, ",") {
		t.Errorf("CaptureHosts() 的 tlsHosts = %v，期望 %v", tlsHosts, wantTLS)
	}
	if strings.Join(bypassHosts, ",") != strings.Join(wantBypass, ",") {
		t.Errorf("CaptureHosts() 的 bypassHosts = %v，期望 %v", bypassHosts, wantBypass)
	}

	// 只读：返回的是副本，改动不影响已加载的声明。
	tlsHosts[0] = "mutated.example.com"
	if site.Capture.TLSHosts[0] != "capture.example.com" {
		t.Errorf("CaptureHosts() 返回的不是副本：声明里的 tlsHosts[0] 被改成了 %q", site.Capture.TLSHosts[0])
	}

	setTLS, setBypass := set.CaptureHosts()
	if strings.Join(setTLS, ",") != strings.Join(wantTLS, ",") ||
		strings.Join(setBypass, ",") != strings.Join(wantBypass, ",") {
		t.Errorf("Set.CaptureHosts() = %v / %v，期望 %v / %v", setTLS, setBypass, wantTLS, wantBypass)
	}
}

// TestSurface_CaptureHostsAggregate：多个捕获适配器按加载顺序合并去重。
func TestSurface_CaptureHostsAggregate(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "alpha", `{
  "id": "alpha", "name": "甲", "version": 1, "updatedFor": null,
  "surface": "capture",
  "match": { "hosts": ["alpha.example.com"], "priority": 100 },
  "capture": { "tlsHosts": ["alpha.example.com"], "bypassHosts": ["shared.example.com"] }
}`)
	writeAdapter(t, root, "beta", `{
  "id": "beta", "name": "乙", "version": 1, "updatedFor": null,
  "surface": "capture",
  "match": { "hosts": ["beta.example.com"], "priority": 100 },
  "capture": { "tlsHosts": ["beta.example.com", "ALPHA.example.com"], "bypassHosts": ["shared.example.com"] }
}`)

	set, err := Load(root)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	tlsHosts, bypassHosts := set.CaptureHosts()
	wantTLS := []string{"alpha.example.com", "beta.example.com"}
	if strings.Join(tlsHosts, ",") != strings.Join(wantTLS, ",") {
		t.Errorf("Set.CaptureHosts() 的 tlsHosts = %v，期望 %v（按加载顺序、大小写不敏感去重）", tlsHosts, wantTLS)
	}
	if len(bypassHosts) != 1 || bypassHosts[0] != "shared.example.com" {
		t.Errorf("Set.CaptureHosts() 的 bypassHosts = %v，期望只有一条 shared.example.com", bypassHosts)
	}
}

// TestSurface_ExtensionRejectsCaptureHosts：A-123 的负向——下载适配器上写捕获主机必须报错，
// 否则作者会以为捕获侧读得到它（A-119 的口径：写了就起作用）。
func TestSurface_ExtensionRejectsCaptureHosts(t *testing.T) {
	cases := []struct {
		why          string
		surfaceField string
		captureBody  string
	}{
		{"显式 extension + tlsHosts", `"surface": "extension",`, `"tlsHosts": ["capture.example.com"]`},
		{"缺省 surface + tlsHosts", "", `"tlsHosts": ["capture.example.com"]`},
		{"显式 extension + bypassHosts", `"surface": "extension",`, `"bypassHosts": ["cdn.example.com"]`},
		{"缺省 surface + 两组都有", "", `"tlsHosts": ["capture.example.com"], "bypassHosts": ["cdn.example.com"]`},
	}
	for _, item := range cases {
		t.Run(item.why, func(t *testing.T) {
			root := t.TempDir()
			writeAdapter(t, root, "plain", `{
  "id": "plain", "name": "普通站", "version": 1, "updatedFor": null,
  `+item.surfaceField+`
  "match": { "hosts": ["plain.example.com"], "priority": 100 },
  "capture": { `+item.captureBody+` }
}`)
			if _, err := Load(root); err == nil {
				t.Fatalf("%s 却加载成功（[14 §5.7] 契约 A-123：两组捕获主机只允许出现在 surface: capture 上）", item.why)
			} else if !strings.Contains(err.Error(), "A-123") {
				t.Errorf("错误信息应指出契约 A-123，实际：%v", err)
			}
		})
	}
}

// TestSurface_UnknownValueRejected：surface 只认 extension / capture 两个字面量。
func TestSurface_UnknownValueRejected(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "plain", `{
  "id": "plain", "name": "普通站", "version": 1, "updatedFor": null,
  "surface": "capture-lite",
  "match": { "hosts": ["plain.example.com"], "priority": 100 }
}`)
	if _, err := Load(root); err == nil {
		t.Fatal("surface 取值不在 extension / capture 之内却加载成功（[14 §5.7]）")
	} else if !strings.Contains(err.Error(), "surface") {
		t.Errorf("错误信息应指出 surface，实际：%v", err)
	}
}

// TestSurface_CaptureHostPatternValidated：两组主机的形态与 match.hosts 同一口径
// （不写协议/路径/端口，只支持 *. 前缀）。
func TestSurface_CaptureHostPatternValidated(t *testing.T) {
	for _, host := range []string{"https://capture.example.com", "capture.example.com/path", "capture.example.com:8443"} {
		t.Run(host, func(t *testing.T) {
			root := t.TempDir()
			writeAdapter(t, root, "capture-site", `{
  "id": "capture-site", "name": "捕获站", "version": 1, "updatedFor": null,
  "surface": "capture",
  "match": { "hosts": ["capture.example.com"], "priority": 100 },
  "capture": { "tlsHosts": ["`+host+`"] }
}`)
			if _, err := Load(root); err == nil {
				t.Fatalf("capture.tlsHosts 写成 %q 却加载成功（[14 §5]：不写协议、路径、端口）", host)
			} else if !strings.Contains(err.Error(), "tlsHosts") {
				t.Errorf("错误信息应指出是 capture.tlsHosts 的问题，实际：%v", err)
			}
		})
	}
}

// TestSetMatch_SkipsCaptureAdapters：捕获适配器**不参与**下载路径选择（A-118 / A-123）。
//
// 即使它声明的域名比通用适配器更精确、优先级更高，命中的也必须是能服务的那个适配器
// （或 generic）——否则"页面地址交给谁解析"会被捕获侧声明改变。
func TestSetMatch_SkipsCaptureAdapters(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, GenericID, surfaceTestGeneric)
	writeAdapter(t, root, "plain", surfaceTestPlain)
	writeAdapter(t, root, "capture-site", strings.Replace(surfaceTestCapture,
		`"capture.example.com", "*.capture.example.com"`, `"plain.example.com", "capture.example.com"`, 1))

	set, err := Load(root)
	if err != nil {
		t.Fatalf("加载失败：%v", err)
	}
	// 捕获适配器与下载适配器抢同一个域名、且优先级更高：不得因此启动失败（A-123），
	// 匹配也仍然落在下载适配器上。
	if got := set.Match("plain.example.com"); got == nil || got.ID != "plain" {
		t.Errorf("Match(plain.example.com) = %v，期望 plain（捕获适配器的声明不改变下载路径选择）", got)
	}
	if got := set.Match("capture.example.com"); got == nil || got.ID != GenericID {
		t.Errorf("Match(capture.example.com) = %v，期望 generic（捕获适配器不参与匹配）", got)
	}
}

// TestSetMatch_CaptureHostsDoNotConflict：捕获侧声明了下载适配器已用的域名时，
// 不得触发 A-115 的启动失败——它不参与路径选择，就不构成"抢域名"。
func TestSetMatch_CaptureHostsDoNotConflict(t *testing.T) {
	root := t.TempDir()
	writeAdapter(t, root, "plain", surfaceTestPlain)
	writeAdapter(t, root, "capture-site", `{
  "id": "capture-site", "name": "捕获站", "version": 1, "updatedFor": null,
  "surface": "capture",
  "match": { "hosts": ["plain.example.com"], "priority": 100 },
  "capture": { "tlsHosts": ["plain.example.com"] }
}`)
	set, err := Load(root)
	if err != nil {
		t.Fatalf("捕获适配器与下载适配器写了同一域名时加载失败：%v（A-123：它不参与路径选择）", err)
	}
	if got := set.Match("plain.example.com"); got == nil || got.ID != "plain" {
		t.Errorf("Match(plain.example.com) = %v，期望 plain", got)
	}
}
