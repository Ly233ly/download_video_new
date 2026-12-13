package adapter

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 视频号适配器的桌面侧门禁（[11 §2.11] 的 T-ADP-11 / T-ADP-12）。
//
// 依据：[14 §5.7]（契约 A-123 的原文与视频号声明）、[14 §6.2]（契约 A-109：内置处理器
// 必须落在 internal/adapter/<name>.go 且与适配器目录一一对应）、A-102（域名只出现在
// adapter.json 里）、A-118（适配器不得改变下载路径选择）。
//
// 这里的断言分两类，都要"正面成立"而不是"缺失即通过"：
//
//  1. **声明确实存在**：适配器目录与 adapter.json 必须真的在（否则"不进生成物"这类
//     负数断言会在目录被删掉时平凡通过，那是最容易骗过自己的绿）；
//  2. **契约确实生效**：加载集合里有它、两组主机可读、下载匹配里没有它、
//     生成物里没有它、捕获代码里没有硬编码域名。

const (
	wechatChannelsTestID = "wechat-channels"

	generatedAdaptersPath = "../../extension/site-adapters.json"
	captureSourceDir      = "../../internal/capture"
	proxySourceDir        = "../../internal/proxy"
)

// wechatChannelsTestHosts 是 [14 §5.7] 原文点名的三组域名（含子域）。
var (
	wechatTLSDomains    = []string{"channels.weixin.qq.com", "res.wx.qq.com"}
	wechatBypassDomains = []string{"finder.video.qq.com"}
)

// loadWechatChannels 加载仓库里的真实声明并取出视频号适配器。
func loadWechatChannels(t *testing.T) (*Set, *Adapter) {
	t.Helper()
	set, err := Load(repoAdapters)
	if err != nil {
		t.Fatalf("加载 %s 失败：%v", repoAdapters, err)
	}
	site, ok := set.ByID(wechatChannelsTestID)
	if !ok {
		t.Fatalf("加载集合里找不到 %q（T-ADP-11 的正向形式：适配器目录必须真的存在）", wechatChannelsTestID)
	}
	return set, site
}

// TestWechatChannels_Declaration 钉住 [14 §5.7] 的视频号声明。
func TestWechatChannels_Declaration(t *testing.T) {
	// 先正向确认文件真的在：目录缺失时后面的断言不该"平凡通过"。
	declarationPath := filepath.Join(repoAdapters, wechatChannelsTestID, FileName)
	if _, err := os.Stat(declarationPath); err != nil {
		t.Fatalf("视频号声明必须存在：%v", err)
	}
	if _, err := os.Stat(filepath.Join(repoAdapters, wechatChannelsTestID, "README.md")); err != nil {
		t.Fatalf("适配器目录必须有 README.md（契约 A-110）：%v", err)
	}

	_, site := loadWechatChannels(t)

	if site.SurfaceOrExtension() != SurfaceCapture {
		t.Errorf("surface = %q，期望 %q（[14 §5.7]：视频号只服务桌面端捕获子系统）", site.Surface, SurfaceCapture)
	}
	if !site.IsCaptureOnly() {
		t.Error("视频号适配器必须是 IsCaptureOnly")
	}
	if site.UpdatedFor != nil {
		t.Errorf("updatedFor = %q，期望 null（尚未按真实页面核对）", *site.UpdatedFor)
	}
	if site.Resolve == nil || site.Resolve.Engine != "builtin" || site.Resolve.Builtin != wechatChannelsBuiltinName {
		t.Fatalf("resolve 声明不合期望（[14 §5.7]：[14 §6.2] 的桌面侧内置处理器）：%+v", site.Resolve)
	}
	if site.Identity != nil || site.Title != nil || site.Metadata != nil || site.PageData != nil {
		t.Errorf("视频号不得声明页面侧的 identity/title/metadata/pageData——候选来自捕获会话，不是页面解析：identity=%v title=%v metadata=%v pageData=%v",
			site.Identity, site.Title, site.Metadata, site.PageData)
	}

	tlsHosts, bypassHosts := site.CaptureHosts()
	if got, want := strings.Join(tlsHosts, ","), strings.Join([]string{
		"channels.weixin.qq.com", "*.channels.weixin.qq.com", "res.wx.qq.com", "*.res.wx.qq.com",
	}, ","); got != want {
		t.Errorf("capture.tlsHosts = %v，期望 %v（[14 §5.7]：channels.weixin.qq.com 与 res.wx.qq.com，含子域）", tlsHosts, want)
	}
	if got, want := strings.Join(bypassHosts, ","), "finder.video.qq.com,*.finder.video.qq.com"; got != want {
		t.Errorf("capture.bypassHosts = %v，期望 %s（[14 §5.7]：媒体 CDN 不终止 TLS，B-704）", bypassHosts, want)
	}

	// match.hosts 是"本适配器负责哪些主机"的集合（§5.7：为捕获域名），
	// 必须至少覆盖两组捕获主机，否则声明自相矛盾。
	covered := func(host string) bool {
		exact := strings.TrimPrefix(host, "*.")
		for _, declared := range site.Match.Hosts {
			if strings.EqualFold(declared, host) || strings.EqualFold(strings.TrimPrefix(declared, "*."), exact) {
				return true
			}
		}
		return false
	}
	for _, host := range append(append([]string{}, tlsHosts...), bypassHosts...) {
		if !covered(host) {
			t.Errorf("capture 主机 %q 不在 match.hosts %v 里（[14 §5.7]：match.hosts 为捕获域名）", host, site.Match.Hosts)
		}
	}
}

// TestWechatChannels_BuiltinProcessorRegistered 契约 A-109：处理器名真的登记了，
// 且登记在视频号适配器名下。
func TestWechatChannels_BuiltinProcessorRegistered(t *testing.T) {
	processor, ok := BuiltinProcessorByName(wechatChannelsBuiltinName)
	if !ok {
		t.Fatalf("内置处理器 %q 没有登记（[14 §6.2] 契约 A-109：代码落 internal/adapter/wechat_channels.go 并登记）",
			wechatChannelsBuiltinName)
	}
	if processor.AdapterID != wechatChannelsTestID {
		t.Errorf("内置处理器 %q 登记在 %q 下，期望 %q（契约 A-109）",
			processor.Name, processor.AdapterID, wechatChannelsTestID)
	}
	if strings.TrimSpace(processor.Summary) == "" {
		t.Error("内置处理器应有一句话说明它做什么、不做什么")
	}
	// 声明侧与注册表侧必须指向同一个名字（两边漂移就是最难查的那类问题）。
	_, site := loadWechatChannels(t)
	if site.Resolve == nil || site.Resolve.Builtin != processor.Name {
		t.Errorf("adapter.json 的 resolve.builtin = %v，注册表里的名字是 %q", site.Resolve, processor.Name)
	}
}

// TestBuiltinProcessors_HaveAdapterDirectories 契约 A-109 的反向要求：
// 不允许存在没有对应适配器目录的内置处理器。
func TestBuiltinProcessors_HaveAdapterDirectories(t *testing.T) {
	processors := BuiltinProcessors()
	if len(processors) == 0 {
		t.Fatal("没有任何内置处理器——视频号的 wechat_channels 至少应当在册")
	}
	for _, processor := range processors {
		path := filepath.Join(repoAdapters, processor.AdapterID, FileName)
		if _, err := os.Stat(path); err != nil {
			t.Errorf("内置处理器 %q 登记在 %q，但 %s 不存在（契约 A-109：不允许存在没有适配器目录的处理器）",
				processor.Name, processor.AdapterID, path)
		}
	}
}

// TestWechatChannels_NotPartOfDownloadPathSelection A-118 / A-123：
// 三个捕获域名不改变"页面地址交给谁解析"——命中一律落到 generic（集合里没有别的声明）。
func TestWechatChannels_NotPartOfDownloadPathSelection(t *testing.T) {
	set, site := loadWechatChannels(t)

	hosts := []string{
		"channels.weixin.qq.com", "a.channels.weixin.qq.com",
		"res.wx.qq.com", "b.res.wx.qq.com",
		"finder.video.qq.com", "c.finder.video.qq.com",
	}
	for _, host := range hosts {
		matched := set.Match(host)
		if matched == nil {
			t.Fatalf("Match(%q) 返回 nil——集合里必须有 generic 兜底", host)
		}
		if matched.ID == site.ID {
			t.Errorf("Match(%q) 选中了视频号适配器（A-118 / A-123：surface: capture 的适配器不参与下载路径选择）", host)
		}
		if matched.ID != GenericID {
			t.Errorf("Match(%q) = %q，期望 %q", host, matched.ID, GenericID)
		}
	}
}

// TestWechatChannels_GeneratedFileOmitsCaptureAdapters T-ADP-11：
// 生成物里不得出现任何 surface: capture 的适配器 id。
func TestWechatChannels_GeneratedFileOmitsCaptureAdapters(t *testing.T) {
	raw, err := os.ReadFile(generatedAdaptersPath)
	if err != nil {
		t.Fatalf("读不到生成物（先跑 ./build/gen-site-adapters.ps1）：%v", err)
	}
	if strings.Contains(string(raw), wechatChannelsTestID) {
		t.Fatalf("%s 里出现了 %q（契约 A-123：surface: capture 的适配器不得写入生成物）",
			generatedAdaptersPath, wechatChannelsTestID)
	}

	var generated struct {
		Adapters []struct {
			ID string `json:"id"`
		} `json:"adapters"`
	}
	if err := json.Unmarshal(raw, &generated); err != nil {
		t.Fatalf("生成物解析失败：%v", err)
	}
	if len(generated.Adapters) == 0 {
		t.Fatal("生成物里没有任何适配器——负数断言会平凡通过，先确认生成链路")
	}
	inGenerated := make(map[string]bool, len(generated.Adapters))
	for _, entry := range generated.Adapters {
		inGenerated[entry.ID] = true
	}

	// 通用形式：以后再出现 surface: capture 的适配器，也自动被这条覆盖。
	dirs, err := os.ReadDir(repoAdapters)
	if err != nil {
		t.Fatalf("读不到适配器目录：%v", err)
	}
	captureCount := 0
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		body, err := os.ReadFile(filepath.Join(repoAdapters, dir.Name(), FileName))
		if err != nil {
			continue
		}
		var declaration struct {
			ID      string `json:"id"`
			Surface string `json:"surface"`
		}
		if err := json.Unmarshal(body, &declaration); err != nil {
			continue
		}
		if declaration.Surface != SurfaceCapture {
			continue
		}
		captureCount++
		if inGenerated[declaration.ID] {
			t.Errorf("生成物里出现了 surface: capture 的适配器 %q（契约 A-123）", declaration.ID)
		}
	}
	if captureCount == 0 {
		t.Fatal("适配器目录里没有任何 surface: capture 的声明——本测试应当至少覆盖视频号")
	}
}

// TestCaptureSubsystem_NoHardcodedHosts T-ADP-12 / A-102：捕获链路的代码里不得出现
// 这三个域名——唯一来源是 adapter.json 的 capture.tlsHosts / bypassHosts。
//
// 注释里出现域名是"记录依据"，出现在代码里才是第二个事实源，因此扫描前先去掉注释
// （但保留字符串字面量：硬编码域名通常就写在那里）。
func TestCaptureSubsystem_NoHardcodedHosts(t *testing.T) {
	domains := append(append([]string{}, wechatTLSDomains...), wechatBypassDomains...)
	scanned := 0
	for _, dir := range []string{captureSourceDir, proxySourceDir} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				// 捕获子系统由别的工作项并行落地；目录还不存在时没有可断言的代码。
				t.Logf("%s 还不存在，跳过（捕获子系统尚未落地）", dir)
				continue
			}
			t.Fatalf("读不到 %s：%v", dir, err)
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读不到 %s：%v", path, err)
			}
			code := stripGoComments(string(raw))
			scanned++
			for _, domain := range domains {
				if strings.Contains(code, domain) {
					t.Errorf("%s 的代码里出现了域名 %q（A-102 / T-ADP-12：域名只在 adapter.json 的 capture 段）",
						path, domain)
				}
			}
		}
	}
	if scanned == 0 {
		t.Log("没有扫到捕获侧 .go 文件（捕获子系统尚未落地），本断言目前是空转")
	}
}

// stripGoComments 去掉 Go 注释，保留代码与字符串字面量。
func stripGoComments(source string) string {
	var out strings.Builder
	const (
		code = iota
		lineComment
		blockComment
		doubleQuoted
		rawQuoted
		runes
	)
	state := code
	for i := 0; i < len(source); i++ {
		c := source[i]
		var next byte
		if i+1 < len(source) {
			next = source[i+1]
		}
		switch state {
		case code:
			switch {
			case c == '/' && next == '/':
				state = lineComment
				i++
			case c == '/' && next == '*':
				state = blockComment
				i++
			case c == '"':
				state = doubleQuoted
				out.WriteByte(c)
			case c == 0x60: // 反引号
				state = rawQuoted
				out.WriteByte(c)
			case c == 0x27: // 单引号
				state = runes
				out.WriteByte(c)
			default:
				out.WriteByte(c)
			}
		case lineComment:
			if c == '\n' {
				state = code
				out.WriteByte(c)
			}
		case blockComment:
			if c == '*' && next == '/' {
				state = code
				i++
			}
		case doubleQuoted:
			out.WriteByte(c)
			if c == '\\' && i+1 < len(source) {
				out.WriteByte(source[i+1])
				i++
			} else if c == '"' {
				state = code
			}
		case rawQuoted:
			out.WriteByte(c)
			if c == 0x60 { // 反引号
				state = code
			}
		case runes:
			out.WriteByte(c)
			if c == '\\' && i+1 < len(source) {
				out.WriteByte(source[i+1])
				i++
			} else if c == 0x27 { // 单引号
				state = code
			}
		}
	}
	return out.String()
}
