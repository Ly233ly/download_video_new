package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// 本文件钉住 [03 §2.4] 的设置键语义与 [04 §3.3.5] 的读写契约：
// 读取**永不失败**（逐键回退默认值并夹取范围），写入**要么全部生效、要么一个键都不写**。
//
// 与本文件配套的两条不变式：
//   - 读：库里可以有脏值（旧版本写的、用户手工改的），界面拿到的必须是合法值；
//   - 写：补丁里一个字段非法时整批拒绝，且广播 `settingsChanged` 只发生在真正写库之后。

// settingsIntPtr / settingsStrPtr 取地址助手：补丁字段全是指针，"写 0" 与"没写"必须能区分。
func settingsIntPtr(value int) *int       { return &value }
func settingsStrPtr(value string) *string { return &value }

// settingsFakePublisher 同时实现 Publisher 与可选接口 SettingsPublisher（[04 §4.1]）。
type settingsFakePublisher struct {
	mu       sync.Mutex
	settings int
	plans    int
}

func (p *settingsFakePublisher) PlanChanged(string)               { p.planCount() }
func (p *settingsFakePublisher) PlansChanged()                    {}
func (p *settingsFakePublisher) AppNotice(string, string, string) {}
func (p *settingsFakePublisher) SettingsChanged()                 { p.settingsCount() }
func (p *settingsFakePublisher) planCount()                       { p.mu.Lock(); p.plans++; p.mu.Unlock() }
func (p *settingsFakePublisher) settingsCount()                   { p.mu.Lock(); p.settings++; p.mu.Unlock() }

func (p *settingsFakePublisher) settingsEvents() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.settings
}

// settingsPlainPublisher 只实现 Publisher：可选接口缺席时不得 panic，也不得凭空报错。
type settingsPlainPublisher struct{ called int }

func (p *settingsPlainPublisher) PlanChanged(string)               {}
func (p *settingsPlainPublisher) PlansChanged()                    {}
func (p *settingsPlainPublisher) AppNotice(string, string, string) { p.called++ }

// newSettingsService 装配一个带假发布者的 Service。
func newSettingsService(t *testing.T, pub Publisher) *Service {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	svc, err := New(Deps{Store: db, Publisher: pub})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	return svc
}

// 一次都没写过库时，读出来必须是 [03 §2.4] 的默认值。
func TestSettings_Defaults(t *testing.T) {
	svc := newSettingsService(t, nil)

	view, err := svc.Settings(context.Background())
	if err != nil {
		t.Fatalf("Settings 不应报错: %v", err)
	}
	if view.Theme != ThemeLight || view.ProxyMode != ProxyModeAuto || view.ProxyURL != "" {
		t.Errorf("主题/代理默认值不对: %+v", view)
	}
	if view.CacheRetentionDays != 3 {
		t.Errorf("cacheRetentionDays = %d，期望 3", view.CacheRetentionDays)
	}
	if view.DownloadConcurrency != defaultDownloadConcurrency || view.RetryMax != defaultRetryMax {
		t.Errorf("并发/重试默认值不对: %+v", view)
	}
	if view.ProgressThrottleMS != defaultProgressThrottleMS || view.UploadSessionLimit != defaultUploadSessionLimit {
		t.Errorf("节流/上传默认值不对: %+v", view)
	}
	if view.OutputDir != "" || view.BrowserDownloadMode || view.ExtensionOrigin != "" || view.LastUpdateCheck != 0 {
		t.Errorf("输出目录/浏览器模式/扩展来源/更新时间的默认值不对: %+v", view)
	}
}

// 库里的合法值要如实读出来；越界值要**夹到范围内**而不是原样透出（[03 §2.4]）。
func TestSettings_ReadsStoredValuesAndClamps(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	rows := map[string]string{
		SettingTheme:               `"dark"`,
		settingProxyMode:           `"manual"`,
		settingProxyURL:            `"http://127.0.0.1:7890"`,
		settingCacheRetentionDays:  "9999",
		settingDownloadConcurrency: "100",
		settingRetryMax:            "-3",
		settingProgressThrottleMS:  "1",
		settingUploadSessionLimit:  "0",
		settingBrowserDownloadMode: "true",
		settingExtensionOrigin:     `"chrome-extension://abcdef"`,
		settingLastUpdateCheck:     "1750000000",
	}
	for key, value := range rows {
		if err := svc.store.SetSetting(ctx, key, value); err != nil {
			t.Fatalf("写 %s 失败: %v", key, err)
		}
	}

	view, err := svc.Settings(ctx)
	if err != nil {
		t.Fatalf("Settings 不应报错: %v", err)
	}
	if view.Theme != ThemeDark {
		t.Errorf("theme = %q，期望 dark", view.Theme)
	}
	if view.ProxyMode != ProxyModeManual || view.ProxyURL != "http://127.0.0.1:7890" {
		t.Errorf("代理读错: %+v", view)
	}
	if view.CacheRetentionDays != CacheRetentionMaxDays {
		t.Errorf("cacheRetentionDays = %d，期望夹到 %d", view.CacheRetentionDays, CacheRetentionMaxDays)
	}
	if view.DownloadConcurrency != maxDownloadConcurrency {
		t.Errorf("downloadConcurrency = %d，期望夹到 %d", view.DownloadConcurrency, maxDownloadConcurrency)
	}
	if view.RetryMax != 0 {
		t.Errorf("retryMax = %d，期望夹到 0", view.RetryMax)
	}
	if view.ProgressThrottleMS != minProgressThrottleMS {
		t.Errorf("progressThrottleMs = %d，期望夹到 %d", view.ProgressThrottleMS, minProgressThrottleMS)
	}
	if view.UploadSessionLimit != 1 {
		t.Errorf("uploadSessionLimit = %d，期望夹到 1", view.UploadSessionLimit)
	}
	if !view.BrowserDownloadMode || view.ExtensionOrigin != "chrome-extension://abcdef" {
		t.Errorf("浏览器模式/扩展来源读错: %+v", view)
	}
	if view.LastUpdateCheck != 1750000000 {
		t.Errorf("lastUpdateCheck = %v，期望 1750000000", view.LastUpdateCheck)
	}
}

// 脏值（类型不符、取值非法）逐键回退默认值，读取**不得**因此报错（[03 §2.4]）。
func TestSettings_DirtyValuesFallBackPerKey(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	dirty := map[string]string{
		SettingTheme:               "123",
		settingCacheRetentionDays:  `{"days":30}`,
		settingDownloadConcurrency: `"many"`,
		settingProxyMode:           `"sneaky"`,
	}
	for key, value := range dirty {
		if err := svc.store.SetSetting(ctx, key, value); err != nil {
			t.Fatalf("写 %s 失败: %v", key, err)
		}
	}

	view, err := svc.Settings(ctx)
	if err != nil {
		t.Fatalf("脏值不应让读取失败: %v", err)
	}
	if view.Theme != ThemeDefault {
		t.Errorf("theme = %q，期望回退 %q", view.Theme, ThemeDefault)
	}
	if view.ProxyMode != ProxyModeAuto {
		t.Errorf("proxyMode = %q，期望回退 %q", view.ProxyMode, ProxyModeAuto)
	}
	if view.CacheRetentionDays != 3 {
		t.Errorf("cacheRetentionDays = %d，期望回退 3", view.CacheRetentionDays)
	}
	if view.DownloadConcurrency != defaultDownloadConcurrency {
		t.Errorf("downloadConcurrency = %d，期望回退 %d", view.DownloadConcurrency, defaultDownloadConcurrency)
	}
}

// 手动模式 + 空地址是"库里旧值不合法"，读取照原样给出（读不判合法性），
// 由写入路径的**合并校验**兜住——见 TestSettingsUpdate_ProxyGroupIsValidatedAfterMerge。
func TestSettings_ManualModeWithoutURLStillReads(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	if err := svc.store.SetSetting(ctx, settingProxyMode, `"manual"`); err != nil {
		t.Fatalf("写 proxyMode 失败: %v", err)
	}
	view, err := svc.Settings(ctx)
	if err != nil {
		t.Fatalf("读取不应报错: %v", err)
	}
	if view.ProxyMode != ProxyModeManual || view.ProxyURL != "" {
		t.Errorf("读取应当如实返回: %+v", view)
	}
}

// 补丁只写用户改过的键，其余键在库里**不得**出现（最小写入，[04 §3.3.5]）。
func TestSettingsUpdate_WritesOnlyPatchedKeys(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	view, err := svc.SettingsUpdate(ctx, SettingsPatch{Theme: settingsStrPtr(ThemeDark)})
	if err != nil {
		t.Fatalf("SettingsUpdate 失败: %v", err)
	}
	if view.Theme != ThemeDark {
		t.Errorf("theme = %q，期望 dark", view.Theme)
	}

	raw, err := svc.store.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings 失败: %v", err)
	}
	if len(raw) != 1 || raw[SettingTheme] != `"dark"` {
		t.Fatalf("应当只写入 theme 一个键，实际 %+v", raw)
	}
}

// 保留期 0 是**合法取值**（关闭自动清理），指针语义必须能区分"写 0"与"没写"。
func TestSettingsUpdate_RetentionZeroIsWritten(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	view, err := svc.SettingsUpdate(ctx, SettingsPatch{CacheRetentionDays: settingsIntPtr(0)})
	if err != nil {
		t.Fatalf("保留期 0 应当被接受: %v", err)
	}
	if view.CacheRetentionDays != 0 {
		t.Errorf("cacheRetentionDays = %d，期望 0", view.CacheRetentionDays)
	}
	stored, ok, err := svc.store.GetSetting(ctx, settingCacheRetentionDays)
	if err != nil || !ok {
		t.Fatalf("键应当已写入: ok=%v err=%v", ok, err)
	}
	if stored != "0" {
		t.Errorf("库里的值 = %q，期望 0", stored)
	}
}

// 空补丁不是错误：前端"什么都没改"时会提交 `{}`，此时既不改库也不广播。
func TestSettingsUpdate_EmptyPatchDoesNotWrite(t *testing.T) {
	pub := &settingsFakePublisher{}
	svc := newSettingsService(t, pub)
	ctx := context.Background()

	if _, err := svc.SettingsUpdate(ctx, SettingsPatch{Theme: settingsStrPtr(ThemeDark)}); err != nil {
		t.Fatalf("先写一次失败: %v", err)
	}
	if _, err := svc.SettingsUpdate(ctx, SettingsPatch{}); err != nil {
		t.Fatalf("空补丁不应报错: %v", err)
	}

	raw, err := svc.store.AllSettings(ctx)
	if err != nil {
		t.Fatalf("AllSettings 失败: %v", err)
	}
	if len(raw) != 1 {
		t.Fatalf("空补丁不该写库，实际 %+v", raw)
	}
	if got := pub.settingsEvents(); got != 1 {
		t.Errorf("settingsChanged 次数 = %d，期望 1（空补丁不广播）", got)
	}
}

// 越界值一律拒绝，并且**一个键都不写**（先校验全部字段，再落库）。
func TestSettingsUpdate_RejectsOutOfRangeAndWritesNothing(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	for _, tc := range []struct {
		name  string
		patch SettingsPatch
	}{
		{"保留期 366", SettingsPatch{CacheRetentionDays: settingsIntPtr(366)}},
		{"保留期负数", SettingsPatch{CacheRetentionDays: settingsIntPtr(-1)}},
		{"并发 0", SettingsPatch{DownloadConcurrency: settingsIntPtr(0)}},
		{"并发 33", SettingsPatch{DownloadConcurrency: settingsIntPtr(33)}},
		{"重试 21", SettingsPatch{RetryMax: settingsIntPtr(21)}},
		{"节流 99", SettingsPatch{ProgressThrottleMS: settingsIntPtr(99)}},
		{"节流 5001", SettingsPatch{ProgressThrottleMS: settingsIntPtr(5001)}},
		{"上传会话 33", SettingsPatch{UploadSessionLimit: settingsIntPtr(33)}},
		{"主题 blue", SettingsPatch{Theme: settingsStrPtr("blue")}},
		{"代理模式 socks", SettingsPatch{ProxyMode: settingsStrPtr("socks")}},
		{"两类同时越界", SettingsPatch{RetryMax: settingsIntPtr(99), Theme: settingsStrPtr(ThemeDark)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := svc.SettingsUpdate(ctx, tc.patch)
			if err == nil {
				t.Fatal("越界补丁应当被拒绝")
			}
			if code := CodeOf(err); code != CodeInvalidSetting {
				t.Errorf("错误码 = %q，期望 %q", code, CodeInvalidSetting)
			}
			if IsRetryableCode(CodeOf(err)) {
				t.Error("输入类错误不该被标成可重试")
			}
			raw, err := svc.store.AllSettings(ctx)
			if err != nil {
				t.Fatalf("AllSettings 失败: %v", err)
			}
			if len(raw) != 0 {
				t.Fatalf("被拒绝的补丁不得写入任何键，实际 %+v", raw)
			}
		})
	}
}

// 未知字段与类型不符在解码阶段就被拒（`DisallowUnknownFields`）。
func TestSettingsPatch_DecodeRejectsUnknownAndMistypedKeys(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"未知字段", `{"nope":1}`},
		{"类型不符", `{"cacheRetentionDays":"三十"}`},
		{"主题类型不符", `{"theme":123}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var patch SettingsPatch
			if err := json.Unmarshal([]byte(tc.body), &patch); err == nil {
				t.Fatal("应当解码失败")
			}
		})
	}

	// 合法补丁仍要能解码（别把门关死）。
	var ok SettingsPatch
	if err := json.Unmarshal([]byte(`{"retention":1,"cacheRetentionDays":0}`), &ok); err == nil {
		t.Error("未知字段 retention 也应当被拒")
	}
	var fine SettingsPatch
	if err := json.Unmarshal([]byte(`{"cacheRetentionDays":0,"proxyMode":"direct"}`), &fine); err != nil {
		t.Fatalf("合法补丁解码失败: %v", err)
	}
	if fine.CacheRetentionDays == nil || *fine.CacheRetentionDays != 0 || fine.ProxyMode == nil {
		t.Fatalf("解码结果不对: %+v", fine)
	}
}

// 代理模式与地址是**一组**：按补丁与库里旧值合并后的结果判定。
func TestSettingsUpdate_ProxyGroupIsValidatedAfterMerge(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seed    map[string]string
		patch   SettingsPatch
		wantErr bool
	}{
		{
			name:    "手动模式但地址为空",
			patch:   SettingsPatch{ProxyMode: settingsStrPtr(ProxyModeManual)},
			wantErr: true,
		},
		{
			name:    "手动模式 + socks5 地址",
			patch:   SettingsPatch{ProxyMode: settingsStrPtr(ProxyModeManual), ProxyURL: settingsStrPtr("socks5://127.0.0.1:1080")},
			wantErr: true,
		},
		{
			name:    "地址里带账号密码",
			patch:   SettingsPatch{ProxyMode: settingsStrPtr(ProxyModeManual), ProxyURL: settingsStrPtr("http://user:pass@127.0.0.1:7890")},
			wantErr: true,
		},
		{
			name:    "地址里带控制字符",
			patch:   SettingsPatch{ProxyMode: settingsStrPtr(ProxyModeManual), ProxyURL: settingsStrPtr("http://127.0.0.1:7890\nX: y")},
			wantErr: true,
		},
		{
			name:  "手动模式 + http 地址",
			patch: SettingsPatch{ProxyMode: settingsStrPtr(ProxyModeManual), ProxyURL: settingsStrPtr("http://127.0.0.1:7890")},
		},
		{
			// 关键一条：库里已经是手动模式且地址为空，这时只改别的键也必须被拦下
			// （只在补丁内校验就会把这种组合放过去）。
			name:    "库里手动模式空地址，补丁只改重试次数",
			seed:    map[string]string{settingProxyMode: `"manual"`},
			patch:   SettingsPatch{RetryMax: settingsIntPtr(3)},
			wantErr: true,
		},
		{
			name:  "手动模式补上地址（分两次保存也能救回来）",
			seed:  map[string]string{settingProxyMode: `"manual"`},
			patch: SettingsPatch{ProxyURL: settingsStrPtr("http://127.0.0.1:7890")},
		},
		{
			name:  "直连模式下留着旧地址不算错",
			seed:  map[string]string{settingProxyMode: `"manual"`, settingProxyURL: `"http://127.0.0.1:7890"`},
			patch: SettingsPatch{ProxyMode: settingsStrPtr(ProxyModeDirect)},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			svc := newSettingsService(t, nil)
			ctx := context.Background()
			for key, value := range tc.seed {
				if err := svc.store.SetSetting(ctx, key, value); err != nil {
					t.Fatalf("预置 %s 失败: %v", key, err)
				}
			}

			_, err := svc.SettingsUpdate(ctx, tc.patch)
			if tc.wantErr {
				if err == nil {
					t.Fatal("应当被拒绝")
				}
				if code := CodeOf(err); code != CodeInvalidSetting {
					t.Errorf("错误码 = %q，期望 %q", code, CodeInvalidSetting)
				}
				return
			}
			if err != nil {
				t.Fatalf("应当被接受: %v", err)
			}
		})
	}
}

// 输出目录：空串 = 用默认位置；非空必须是绝对路径。
func TestSettingsUpdate_OutputDirMustBeAbsolute(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	if _, err := svc.SettingsUpdate(ctx, SettingsPatch{OutputDir: settingsStrPtr(`E:\Downloads\留底`)}); err != nil {
		t.Fatalf("绝对路径应当被接受: %v", err)
	}
	if _, err := svc.SettingsUpdate(ctx, SettingsPatch{OutputDir: settingsStrPtr(`relative\path`)}); err == nil {
		t.Fatal("相对路径应当被拒绝")
	}
	// 空串表示"回到默认根目录"，是合法值。
	if view, err := svc.SettingsUpdate(ctx, SettingsPatch{OutputDir: settingsStrPtr("")}); err != nil {
		t.Fatalf("空串应当被接受: %v", err)
	} else if view.OutputDir != "" {
		t.Errorf("outputDir = %q，期望空串", view.OutputDir)
	}
}

// 真正写库之后必须广播一次 `settingsChanged`（[04 §4.1]）。
func TestSettingsUpdate_PublishesSettingsChanged(t *testing.T) {
	pub := &settingsFakePublisher{}
	svc := newSettingsService(t, pub)

	if _, err := svc.SettingsUpdate(context.Background(), SettingsPatch{RetryMax: settingsIntPtr(2)}); err != nil {
		t.Fatalf("SettingsUpdate 失败: %v", err)
	}
	if got := pub.settingsEvents(); got != 1 {
		t.Errorf("settingsChanged 次数 = %d，期望 1", got)
	}
	if pub.plans != 0 {
		t.Errorf("设置写入不该触发计划事件，实际 %d 次", pub.plans)
	}
}

// 发布者没实现可选接口时：照常写入，不 panic（可选扩展的存在意义就是可以缺席）。
func TestSettingsUpdate_PlainPublisherIsFine(t *testing.T) {
	pub := &settingsPlainPublisher{}
	svc := newSettingsService(t, pub)

	view, err := svc.SettingsUpdate(context.Background(), SettingsPatch{Theme: settingsStrPtr(ThemeDark)})
	if err != nil {
		t.Fatalf("SettingsUpdate 失败: %v", err)
	}
	if view.Theme != ThemeDark {
		t.Errorf("theme = %q，期望 dark", view.Theme)
	}
	if pub.called != 0 {
		t.Errorf("设置写入不该触发 AppNotice，实际 %d 次", pub.called)
	}
}

// 写入的消息不得回显路径/原始错误这类内部信息（[05 §7.4]）。
func TestSettingsUpdate_ErrorMessageIsSafe(t *testing.T) {
	svc := newSettingsService(t, nil)

	_, err := svc.SettingsUpdate(context.Background(), SettingsPatch{OutputDir: settingsStrPtr("rel")})
	if err == nil {
		t.Fatal("应当被拒绝")
	}
	if strings.Contains(err.Error(), "rel") && strings.Contains(err.Error(), `\`) {
		t.Errorf("错误消息不应回显用户输入的路径: %q", err.Error())
	}
	if !strings.Contains(err.Error(), MessageForCode(CodeInvalidSetting)) {
		t.Errorf("错误消息应当是登记过的中文文案，实际 %q", err.Error())
	}
}

// 前端 `SettingsView` 的字段名是逐字契约：JSON 名一个都不能变（[04 §3.3.5]）。
func TestSettingsView_JSONFieldNames(t *testing.T) {
	raw, err := json.Marshal(SettingsView{})
	if err != nil {
		t.Fatalf("Marshal 失败: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("Unmarshal 失败: %v", err)
	}
	for _, key := range []string{
		"theme", "proxyMode", "proxyUrl", "cacheRetentionDays", "downloadConcurrency",
		"retryMax", "progressThrottleMs", "uploadSessionLimit", "outputDir",
		"browserDownloadMode", "extensionOrigin", "lastUpdateCheck", "autostart",
	} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("SettingsView 缺少字段 %q（前端逐字依赖）", key)
		}
	}
	if len(decoded) != 13 {
		t.Errorf("SettingsView 字段数 = %d，期望 13", len(decoded))
	}
}

// 本组用例钉住 [03 §2.4] 的**字面量形态契约**：库是 TEXT 列，同一个整数键可能以
// 裸数字、带引号数字、JSON 布尔三种形态存在。
//
// 为什么要单独钉：`browser_download_mode` 的写入曾经走 `Service.SetSetting`
// （只接受 string，落成 `"1"`），而读取方 `settingInt` 按裸数字解析 —— 开关在界面上
// 翻得动、`GET /api/mode` 也回答 true，创建计划时却仍被当成关闭，浏览器下载模式
// 静默失效。写入形态与读取形态必须由同一组用例锁死。

// TestSetSettingInt_WritesBareNumberAndBothReadersSeeIt：写入 → 两条读取路径都要读到。
func TestSetSettingInt_WritesBareNumberAndBothReadersSeeIt(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	if err := svc.SetSettingInt(ctx, settingBrowserDownloadMode, 1); err != nil {
		t.Fatalf("SetSettingInt 失败: %v", err)
	}

	raw, ok, err := svc.store.GetSetting(ctx, settingBrowserDownloadMode)
	if err != nil || !ok {
		t.Fatalf("读库失败: ok=%v err=%v", ok, err)
	}
	if raw != "1" {
		t.Fatalf("落库形态应为裸数字 1，实际 %q（带引号会让 settingInt 读到 0）", raw)
	}

	if got, err := svc.settingInt(ctx, settingBrowserDownloadMode, 0); err != nil || got != 1 {
		t.Fatalf("settingInt = %d, err = %v；期望 1", got, err)
	}

	view, err := svc.Settings(ctx)
	if err != nil {
		t.Fatalf("Settings 失败: %v", err)
	}
	if !view.BrowserDownloadMode {
		t.Fatal("Settings 视图必须读到 BrowserDownloadMode = true")
	}
}

// TestSettingInt_ReadsQuotedNumber：带引号的 `"1"` 是历史脏值，也要读出来。
//
// 与 `decodeIntSetting`（settings.go）同一条规则：读不出来就等于"用户改了没反应"，
// 而这正是浏览器下载模式失效的症状。
func TestSettingInt_ReadsQuotedNumber(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	if err := svc.store.SetSetting(ctx, settingBrowserDownloadMode, `"1"`); err != nil {
		t.Fatalf("写库失败: %v", err)
	}
	if got, err := svc.settingInt(ctx, settingBrowserDownloadMode, 0); err != nil || got != 1 {
		t.Fatalf("settingInt = %d, err = %v；带引号的 1 必须读出 1", got, err)
	}
}

// TestDecodeBoolSetting_StoredForms：布尔键的字面量形态表。
func TestDecodeBoolSetting_StoredForms(t *testing.T) {
	cases := map[string]bool{
		`1`:      true,
		`0`:      false,
		`true`:   true,
		`false`:  false,
		`"1"`:    true,
		`"0"`:    false,
		`"true"`: true,
		`"TRUE"`: true,
		`"yes"`:  false,
		`""`:     false,
	}
	for stored, want := range cases {
		raw := map[string]string{settingBrowserDownloadMode: stored}
		if got := decodeBoolSetting(raw, settingBrowserDownloadMode, false); got != want {
			t.Errorf("库里是 %q 时应读成 %v，实际 %v", stored, want, got)
		}
	}
	if !decodeBoolSetting(map[string]string{}, settingBrowserDownloadMode, true) {
		t.Error("键不存在时应回退 fallback")
	}
}

// TestResolveMediaKind_BrowserModeRewritesDirect：模式开启时扩展报来的 `direct`
// 必须被改写成 `browser`（B-220/B-221），视频号不受影响（B-226）。
//
// 这条用例是"开关真的生效"的最后一环：`/api/plan` 的契约层会把普通分片流标成
// `direct`，若它逃过改写，用户打开浏览器下载模式后下载仍走桌面端出站。
func TestResolveMediaKind_BrowserModeRewritesDirect(t *testing.T) {
	svc := newSettingsService(t, nil)
	ctx := context.Background()

	if err := svc.SetSettingInt(ctx, settingBrowserDownloadMode, 1); err != nil {
		t.Fatalf("SetSettingInt 失败: %v", err)
	}
	for _, kind := range []string{"", store.PlanMediaDirect} {
		got, err := svc.resolveMediaKind(ctx, CreatePlanRequest{MediaKind: kind})
		if err != nil {
			t.Fatalf("resolveMediaKind(%q) 失败: %v", kind, err)
		}
		if got != store.PlanMediaBrowser {
			t.Errorf("MediaKind = %q 时 kind = %q，期望 %q", kind, got, store.PlanMediaBrowser)
		}
	}

	got, err := svc.resolveMediaKind(ctx, CreatePlanRequest{MediaKind: store.PlanMediaWechat})
	if err != nil {
		t.Fatalf("resolveMediaKind(wechat) 失败: %v", err)
	}
	if got != store.PlanMediaWechat {
		t.Errorf("视频号不得被模式改写：kind = %q", got)
	}
}
