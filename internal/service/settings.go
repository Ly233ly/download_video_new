package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/platform"
)

// 设置业务（[04 §3.3.5]、[03 §2.4]）。
//
// 两条贯穿本文件的规则：
//
//  1. **读取永不失败**：单个键解码失败只回退该键的默认值（[03 §2.4]：
//     "解码失败必须回退到调用方默认值，不得中断启动"）。整页设置因为一个键
//     读不出来而报错，会让用户连主题都改不了。
//  2. **写入先校验再落库**：取值域只在 [03 §2.4] 定义，本文件不自己发明范围；
//     越界一律 `invalid_setting`（不可重试，输入错误直接拒绝）。

// 配置键（[03 §2.4] 的已知键）。与 plans.go 里已有的键常量合并使用。
const (
	// SettingTheme 是主题键。它被 internal/ui 引用（首帧注入与 GetTheme/SetTheme），
	// 因此在这里导出：取值域与键名的唯一出处是本包，界面层只做别名。
	SettingTheme = "theme"

	settingProxyMode          = "proxy_mode"
	settingProxyURL           = "proxy_url"
	settingCacheRetentionDays = "cache_retention_days"
	settingUploadSessionLimit = "upload_session_limit"
	settingExtensionOrigin    = "extension_origin"
	settingLastUpdateCheck    = "last_update_check"
)

// 主题取值（[03 §2.4]：`light` / `dark`）。
const (
	ThemeLight = "light"
	ThemeDark  = "dark"
)

// ThemeDefault 是首次启动的默认主题（B-804：首启为浅色）。
const ThemeDefault = ThemeLight

// 代理模式取值（[03 §2.4]：`auto` / `direct` / `manual`）。
const (
	ProxyModeAuto   = "auto"
	ProxyModeDirect = "direct"
	ProxyModeManual = "manual"
)

const (
	// CacheRetentionMaxDays 是自动保留期的上限（[09 §3.4]：`0–365`）。
	CacheRetentionMaxDays = 365
	// defaultCacheRetentionDays 是保留期默认值（[03 §2.4]：3 天，0 表示关闭自动清理）。
	//
	// 2026-10-17 从 30 天改为 3 天：缓存现在也包含开发者调试采集（debug/），
	// 那类素材只在排错时有用，默认不该压着一个月。
	defaultCacheRetentionDays = 3
	// defaultUploadSessionLimit / maxUploadSessionLimit 是上传会话数的默认与上限
	// （[03 §2.4]；上限与下载并发同为 32 量级，防止配置写出一个跑不动的值）。
	defaultUploadSessionLimit = 3
	maxUploadSessionLimit     = 32
)

// SettingsView 是设置的对外投影（[04 §3.3.5]）：**覆盖 `settings` 表的全部 12 个已知键**，
// 字段名与前端 `SettingsView` 逐字对应，且全部**不带** `omitempty`——
// 界面要能区分"值是空串"与"字段没给"。
type SettingsView struct {
	Theme               string  `json:"theme"`
	ProxyMode           string  `json:"proxyMode"`
	ProxyURL            string  `json:"proxyUrl"`
	CacheRetentionDays  int     `json:"cacheRetentionDays"`
	DownloadConcurrency int     `json:"downloadConcurrency"`
	RetryMax            int     `json:"retryMax"`
	ProgressThrottleMS  int     `json:"progressThrottleMs"`
	UploadSessionLimit  int     `json:"uploadSessionLimit"`
	OutputDir           string  `json:"outputDir"`
	BrowserDownloadMode bool    `json:"browserDownloadMode"`
	ExtensionOrigin     string  `json:"extensionOrigin"`
	LastUpdateCheck     float64 `json:"lastUpdateCheck"`
	// Autostart 是「登录系统后自动启动」的**当前系统状态**（不是库里的配置项）：
	// 由 `platform.Autostart` 现场查询，用户可能在任务管理器里手动关掉。
	Autostart bool `json:"autostart"`
}

// SettingsPatch 是设置补丁（[04 §3.3.5]）：**只含要改的键**，未出现的键保持不变。
//
// 用指针而不是零值表达"没给"：`cacheRetentionDays` 的 `0` 是合法取值（关闭自动清理），
// 用零值会让"没给"和"给了 0"变成同一件事。
//
// 只有前端 `SettingsPatch` 声明的那 9 个键：`browserDownloadMode` / `extensionOrigin` /
// `lastUpdateCheck` 的写入方分别是扩展弹窗（B-220）与后端自身，桌面端不回写。
type SettingsPatch struct {
	Theme               *string `json:"theme,omitempty"`
	ProxyMode           *string `json:"proxyMode,omitempty"`
	ProxyURL            *string `json:"proxyUrl,omitempty"`
	CacheRetentionDays  *int    `json:"cacheRetentionDays,omitempty"`
	DownloadConcurrency *int    `json:"downloadConcurrency,omitempty"`
	RetryMax            *int    `json:"retryMax,omitempty"`
	ProgressThrottleMS  *int    `json:"progressThrottleMs,omitempty"`
	UploadSessionLimit  *int    `json:"uploadSessionLimit,omitempty"`
	OutputDir           *string `json:"outputDir,omitempty"`
	// Autostart 只写系统启动项（HKCU Run），不落 `settings` 表（[09 §3.5]）。
	Autostart *bool `json:"autostart,omitempty"`
}

// UnmarshalJSON 让**未知键直接失败**（[04 §3.3.5]："未知键拒绝"）。
//
// 必须在这里做：绑定层与 HTTP handler 都只是把 JSON 反序列化成这个结构，
// 默认的 `encoding/json` 会静默丢掉不认识的键——那会让前端把键名拼错时
// 得到一个"保存成功但什么也没变"的假象（[12 §3.3]：不静默降级）。
func (p *SettingsPatch) UnmarshalJSON(data []byte) error {
	type alias SettingsPatch // 去掉方法集，避免递归调用本函数
	var decoded alias
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&decoded); err != nil {
		return errors.New("设置补丁包含未知字段或类型不符")
	}
	*p = SettingsPatch(decoded)
	return nil
}

// empty 判断补丁是否一个键都没给。
func (p SettingsPatch) empty() bool {
	return p.Theme == nil && p.ProxyMode == nil && p.ProxyURL == nil &&
		p.CacheRetentionDays == nil && p.DownloadConcurrency == nil && p.RetryMax == nil &&
		p.ProgressThrottleMS == nil && p.UploadSessionLimit == nil && p.OutputDir == nil &&
		p.Autostart == nil
}

// Settings 读取全部已知键的当前值（[04 §3.3.5]）。
func (s *Service) Settings(ctx context.Context) (SettingsView, error) {
	raw, err := s.store.AllSettings(ctx)
	if err != nil {
		return SettingsView{}, mapStoreError(err)
	}
	view := defaultSettings()

	// 逐键独立回退（本文件开头的规则 1），并且读出来的值也要**夹到范围内**：
	// 库里可能存在旧版本写下的越界值（用户手工改过库、或降级安装），
	// 界面拿到一个 `cacheRetentionDays = 99999` 只会让用户困惑。
	view.Theme = normalizeTheme(decodeStringSetting(raw, SettingTheme, view.Theme))
	view.ProxyMode = normalizeProxyMode(decodeStringSetting(raw, settingProxyMode, view.ProxyMode))
	view.ProxyURL = strings.TrimSpace(decodeStringSetting(raw, settingProxyURL, view.ProxyURL))
	view.CacheRetentionDays = clampInt(
		decodeIntSetting(raw, settingCacheRetentionDays, view.CacheRetentionDays), 0, CacheRetentionMaxDays)
	view.DownloadConcurrency = clampInt(
		decodeIntSetting(raw, settingDownloadConcurrency, view.DownloadConcurrency), 1, maxDownloadConcurrency)
	view.RetryMax = clampInt(decodeIntSetting(raw, settingRetryMax, view.RetryMax), 0, maxRetryMax)
	view.ProgressThrottleMS = clampInt(
		decodeIntSetting(raw, settingProgressThrottleMS, view.ProgressThrottleMS), minProgressThrottleMS, maxProgressThrottleMS)
	view.UploadSessionLimit = clampInt(
		decodeIntSetting(raw, settingUploadSessionLimit, view.UploadSessionLimit), 1, maxUploadSessionLimit)
	view.OutputDir = strings.TrimSpace(decodeStringSetting(raw, settingOutputDir, view.OutputDir))
	view.BrowserDownloadMode = decodeBoolSetting(raw, settingBrowserDownloadMode, view.BrowserDownloadMode)
	view.ExtensionOrigin = strings.TrimSpace(decodeStringSetting(raw, settingExtensionOrigin, view.ExtensionOrigin))
	view.LastUpdateCheck = decodeFloatSetting(raw, settingLastUpdateCheck, view.LastUpdateCheck)
	// 开机自启来自系统（HKCU Run），不是库里的键：查询失败不影响其余设置（规则 1）。
	if s.autostart != nil {
		if enabled, err := s.autostart.Enabled(ctx); err == nil {
			view.Autostart = enabled
		}
	}
	return view, nil
}

// SettingsUpdate 应用补丁并返回**保存后**的完整设置（[04 §3.3.5]）。
//
// 顺序刻意是"先校验全部字段 → 再落库"：补丁里的一个键非法时**一个键都不写**，
// 否则用户会看到"一半改了一半没改"的界面，而提示只说了一句"设置无效"。
func (s *Service) SettingsUpdate(ctx context.Context, patch SettingsPatch) (SettingsView, error) {
	if err := validatePatchFields(patch); err != nil {
		return SettingsView{}, err
	}
	if patch.empty() {
		// 空补丁不是错误：前端在"用户什么都没改"时就会提交一个空对象。
		return s.Settings(ctx)
	}

	// 代理的模式与地址是**一组**：只在补丁内校验会把"手动模式 + 库里已有的空地址"
	// 放过去，所以按合并后的结果判定（与前端 `proxyProblem` 同一条规则）。
	current, err := s.Settings(ctx)
	if err != nil {
		return SettingsView{}, err
	}
	merged := applyPatchToView(current, patch)
	if err := validateProxyPair(merged.ProxyMode, merged.ProxyURL); err != nil {
		return SettingsView{}, err
	}

	// 开机自启先做：它写的是系统注册表而不是库，失败时不应留下"库改了一半"的状态。
	// 开关读的是系统真值（`Settings` 每次现场查询），所以成功后无需再落库。
	if patch.Autostart != nil {
		if s.autostart == nil {
			return SettingsView{}, newError(CodeAutostartUnavailable, platform.ErrAutostartUnsupported)
		}
		if err := s.autostart.Set(ctx, *patch.Autostart); err != nil {
			return SettingsView{}, newError(CodeAutostartUnavailable, err)
		}
	}

	if err := s.writeSettings(ctx, patch); err != nil {
		return SettingsView{}, mapStoreError(err)
	}

	// 广播 settingsChanged（[04 §4.1]）：界面据此重读，避免本地副本与权威值漂移
	// （写入方不止桌面设置页——扩展弹窗会改 browser_download_mode）。
	s.publishSettings()
	return s.Settings(ctx)
}

// defaultSettings 返回 [03 §2.4] 的默认值视图：所有键都不在库里时的样子。
func defaultSettings() SettingsView {
	return SettingsView{
		Theme:               ThemeDefault,
		ProxyMode:           ProxyModeAuto,
		ProxyURL:            "",
		CacheRetentionDays:  defaultCacheRetentionDays,
		DownloadConcurrency: defaultDownloadConcurrency,
		RetryMax:            defaultRetryMax,
		ProgressThrottleMS:  defaultProgressThrottleMS,
		UploadSessionLimit:  defaultUploadSessionLimit,
		OutputDir:           "",
		BrowserDownloadMode: false,
		ExtensionOrigin:     "",
		LastUpdateCheck:     0,
	}
}

// settingWrite 是一次待落库的写入。
type settingWrite struct {
	key   string
	value any
}

// writeSettings 把补丁里的每个键按 [03 §2.4] 的"value 一律 JSON 编码"写入。
func (s *Service) writeSettings(ctx context.Context, patch SettingsPatch) error {
	writes := make([]settingWrite, 0, 9)
	if patch.Theme != nil {
		writes = append(writes, settingWrite{SettingTheme, normalizeTheme(*patch.Theme)})
	}
	if patch.ProxyMode != nil {
		writes = append(writes, settingWrite{settingProxyMode, normalizeProxyMode(*patch.ProxyMode)})
	}
	if patch.ProxyURL != nil {
		writes = append(writes, settingWrite{settingProxyURL, strings.TrimSpace(*patch.ProxyURL)})
	}
	if patch.CacheRetentionDays != nil {
		writes = append(writes, settingWrite{settingCacheRetentionDays, *patch.CacheRetentionDays})
	}
	if patch.DownloadConcurrency != nil {
		writes = append(writes, settingWrite{settingDownloadConcurrency, *patch.DownloadConcurrency})
	}
	if patch.RetryMax != nil {
		writes = append(writes, settingWrite{settingRetryMax, *patch.RetryMax})
	}
	if patch.ProgressThrottleMS != nil {
		writes = append(writes, settingWrite{settingProgressThrottleMS, *patch.ProgressThrottleMS})
	}
	if patch.UploadSessionLimit != nil {
		writes = append(writes, settingWrite{settingUploadSessionLimit, *patch.UploadSessionLimit})
	}
	if patch.OutputDir != nil {
		writes = append(writes, settingWrite{settingOutputDir, strings.TrimSpace(*patch.OutputDir)})
	}

	for _, write := range writes {
		encoded, err := json.Marshal(write.value)
		if err != nil {
			return fmt.Errorf("编码配置值失败: %w", err)
		}
		if err := s.store.SetSetting(ctx, write.key, string(encoded)); err != nil {
			return err
		}
	}
	return nil
}

// applyPatchToView 把补丁盖到视图上（只用于校验合并后的结果，不落库）。
func applyPatchToView(view SettingsView, patch SettingsPatch) SettingsView {
	if patch.Theme != nil {
		view.Theme = *patch.Theme
	}
	if patch.ProxyMode != nil {
		view.ProxyMode = *patch.ProxyMode
	}
	if patch.ProxyURL != nil {
		view.ProxyURL = strings.TrimSpace(*patch.ProxyURL)
	}
	if patch.CacheRetentionDays != nil {
		view.CacheRetentionDays = *patch.CacheRetentionDays
	}
	if patch.DownloadConcurrency != nil {
		view.DownloadConcurrency = *patch.DownloadConcurrency
	}
	if patch.RetryMax != nil {
		view.RetryMax = *patch.RetryMax
	}
	if patch.ProgressThrottleMS != nil {
		view.ProgressThrottleMS = *patch.ProgressThrottleMS
	}
	if patch.UploadSessionLimit != nil {
		view.UploadSessionLimit = *patch.UploadSessionLimit
	}
	if patch.OutputDir != nil {
		view.OutputDir = strings.TrimSpace(*patch.OutputDir)
	}
	return view
}

// validatePatchFields 按 [03 §2.4] 的取值域逐个判定。
//
// 失败一律返回 `invalid_setting`（[05 §7.2] 的输入类码，不可重试）：
// 界面的先行校验只是少跑一趟往返，**判定权在这里**（[12 §3] 的分类：
// 输入错误直接拒绝，不重试、不降级）。
func validatePatchFields(patch SettingsPatch) error {
	if patch.Theme != nil && !validTheme(*patch.Theme) {
		return newError(CodeInvalidSetting, errors.New("theme 取值不在 light/dark"))
	}
	if patch.ProxyMode != nil && !validProxyMode(*patch.ProxyMode) {
		return newError(CodeInvalidSetting, errors.New("proxy_mode 取值不在 auto/direct/manual"))
	}
	if patch.CacheRetentionDays != nil && !inRange(*patch.CacheRetentionDays, 0, CacheRetentionMaxDays) {
		return newError(CodeInvalidSetting, errors.New("cache_retention_days 超出 0–365"))
	}
	if patch.DownloadConcurrency != nil && !inRange(*patch.DownloadConcurrency, 1, maxDownloadConcurrency) {
		return newError(CodeInvalidSetting, errors.New("download_concurrency 超出 1–32"))
	}
	if patch.RetryMax != nil && !inRange(*patch.RetryMax, 0, maxRetryMax) {
		return newError(CodeInvalidSetting, errors.New("retry_max 超出 0–20"))
	}
	if patch.ProgressThrottleMS != nil && !inRange(*patch.ProgressThrottleMS, minProgressThrottleMS, maxProgressThrottleMS) {
		return newError(CodeInvalidSetting, errors.New("progress_throttle_ms 超出 100–5000"))
	}
	if patch.UploadSessionLimit != nil && !inRange(*patch.UploadSessionLimit, 1, maxUploadSessionLimit) {
		return newError(CodeInvalidSetting, errors.New("upload_session_limit 超出 1–32"))
	}
	if patch.OutputDir != nil {
		if err := validateOutputDir(*patch.OutputDir); err != nil {
			return err
		}
	}
	return nil
}

// validateProxyPair 判定"模式 + 地址"这一组的相容性（[03 §2.4]）。
//
// 与前端 `lib/settings.ts` 的 `proxyProblem` 是**同一条规则**：手动模式必须有地址，
// 地址非空时必须是 http/https。前端那份是为了少跑一趟往返，这里才是判定。
func validateProxyPair(mode, rawURL string) error {
	trimmed := strings.TrimSpace(rawURL)
	if mode == ProxyModeManual && trimmed == "" {
		return newError(CodeInvalidSetting, errors.New("手动代理模式缺少地址"))
	}
	if trimmed == "" {
		return nil
	}
	if hasControlChars(trimmed) {
		return newError(CodeInvalidSetting, errors.New("代理地址含控制字符"))
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return newError(CodeInvalidSetting, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return newError(CodeInvalidSetting, errors.New("代理地址必须是 http/https"))
	}
	if parsed.Host == "" {
		return newError(CodeInvalidSetting, errors.New("代理地址缺少主机"))
	}
	if parsed.User != nil {
		// [03 §6] 的 B2：设置里不得出现秘密。把账号密码写进这一行，
		// 它就会随诊断导出、日志与界面回显一起外泄——拒绝比"记得过滤"可靠。
		return newError(CodeInvalidSetting, errors.New("代理地址不得内嵌账号密码"))
	}
	return nil
}

// validateOutputDir 判定输出目录：空 = 默认目录；非空必须是绝对路径。
//
// 相对路径会被解析到**进程当前目录**（安装目录），把用户的成品写进程序目录，
// 卸载时就一起没了（[10 §8] 的 V1/V4 前提）。这类错误必须在保存时就拦下。
func validateOutputDir(raw string) error {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	if hasControlChars(trimmed) {
		return newError(CodeInvalidSetting, errors.New("输出目录含控制字符"))
	}
	if !filepath.IsAbs(trimmed) {
		return newError(CodeInvalidSetting, errors.New("输出目录必须是绝对路径"))
	}
	return nil
}

// decodeStringSetting 读一个字符串键；键不存在或不是字符串 JSON 都回退默认值。
func decodeStringSetting(raw map[string]string, key, fallback string) string {
	text, ok := raw[key]
	if !ok {
		return fallback
	}
	var value string
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return fallback
	}
	return value
}

// decodeIntSetting 读一个整数键。
func decodeIntSetting(raw map[string]string, key string, fallback int) int {
	text, ok := raw[key]
	if !ok {
		return fallback
	}
	return parseIntSettingText(text, fallback)
}

// parseIntSettingText 解析一个整数键的字面量。
//
// 除了 JSON 数字，也接受形如 `"3"` 的字符串：库里是 TEXT 列，历史版本或手工改库
// 都可能留下带引号的数字——回退到默认值会让用户"改了没反应"，而这里能读出来。
func parseIntSettingText(text string, fallback int) int {
	var value int
	if err := json.Unmarshal([]byte(text), &value); err == nil {
		return value
	}
	var quoted string
	if err := json.Unmarshal([]byte(text), &quoted); err != nil {
		return fallback
	}
	var parsed int
	if _, err := fmt.Sscanf(strings.TrimSpace(quoted), "%d", &parsed); err != nil {
		return fallback
	}
	return parsed
}

// decodeBoolSetting 读一个布尔键。
//
// [03 §2.4] 的表里 `browser_download_mode` 是 `int` 0/1，而 [04 §3.3.5] 要求
// 视图与 `/api/mode` 一律给 JSON `bool`——**转换只做一次**，就在这里。
//
// 与 `decodeIntSetting` 同样的容错：除裸 `1`/`0` 与 `true`/`false`，也认带引号的
// `"1"`/`"true"`（TEXT 列的历史脏值）。这一条直接决定"开关翻过去了、下载行为没变"
// 会不会发生：`browser_download_mode` 被以字符串形态写进库时，读不出来就等于没改。
func decodeBoolSetting(raw map[string]string, key string, fallback bool) bool {
	text, ok := raw[key]
	if !ok {
		return fallback
	}
	var value bool
	if err := json.Unmarshal([]byte(text), &value); err == nil {
		return value
	}
	var number int
	if err := json.Unmarshal([]byte(text), &number); err == nil {
		return number != 0
	}
	var quoted string
	if err := json.Unmarshal([]byte(text), &quoted); err != nil {
		return fallback
	}
	trimmed := strings.TrimSpace(quoted)
	if parsed, err := strconv.ParseBool(trimmed); err == nil {
		return parsed
	}
	if parsed, err := strconv.Atoi(trimmed); err == nil {
		return parsed != 0
	}
	return fallback
}

// decodeFloatSetting 读一个浮点键（`last_update_check` 是 REAL 的 Unix 秒）。
func decodeFloatSetting(raw map[string]string, key string, fallback float64) float64 {
	text, ok := raw[key]
	if !ok {
		return fallback
	}
	var value float64
	if err := json.Unmarshal([]byte(text), &value); err != nil {
		return fallback
	}
	return value
}

// validTheme / validProxyMode 是取值域判定（唯一的取值域定义在 [03 §2.4]）。
func validTheme(value string) bool { return value == ThemeLight || value == ThemeDark }
func validProxyMode(value string) bool {
	return value == ProxyModeAuto || value == ProxyModeDirect || value == ProxyModeManual
}

// normalizeTheme 把非法主题收敛到默认值；normalizeProxyMode 同理。
//
// 读取路径用它（读永不失败），写入路径用 valid* 直接拒绝——同一份取值域，
// 两种处置方式：库里已有的脏值不该让界面读不出来，用户新填的脏值不该被悄悄改掉。
func normalizeTheme(value string) string {
	if validTheme(value) {
		return value
	}
	return ThemeDefault
}

func normalizeProxyMode(value string) string {
	if validProxyMode(value) {
		return value
	}
	return ProxyModeAuto
}

// inRange 是闭区间判定。
func inRange(value, min, max int) bool { return value >= min && value <= max }

// hasControlChars 判断是否含控制字符。
//
// 它挡的是**我们自己的拼接错误**：设置值会被写进 HTTP 请求头（代理）、
// 日志与命令行，一个换行就是一个头部注入（设计原则 2）。
func hasControlChars(value string) bool {
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

// publishSettings 通知设置发生变化（[04 §4.1] 的 `settingsChanged`）。
//
// 与进度推送同样用**可选接口**：装配层不实现它时静默跳过，
// 界面仍会在下一次主动读取时对齐（[04 §4.4] 不做事件重放）。
func (s *Service) publishSettings() {
	if s.plan == nil || s.plan.pub == nil {
		return
	}
	if pub, ok := s.plan.pub.(SettingsPublisher); ok {
		pub.SettingsChanged()
	}
}
