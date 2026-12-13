package diagnostics

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// fixedNow 是夹具时钟（[12 §5.2] 的 T4：时间相关逻辑可注入）。
var fixedNow = time.Date(2026, 12, 13, 18, 30, 5, 0, time.Local)

// fixture 是诊断导出的测试环境：所有目录都在 t.TempDir() 下，绝不碰用户目录
// （[12 §5.2] 的 T2）。
type fixture struct {
	root    string
	data    string
	log     string
	debug   string
	exports string
	db      *store.DB
	exp     *exporter
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	root := t.TempDir()
	f := &fixture{
		root:    root,
		data:    filepath.Join(root, "data"),
		log:     filepath.Join(root, "data", "logs"),
		debug:   filepath.Join(root, "data", "debug"),
		exports: filepath.Join(root, "exports"),
	}
	for _, dir := range []string{f.data, f.log, f.debug, f.exports} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatalf("创建夹具目录失败: %v", err)
		}
	}
	db, err := store.Open(filepath.Join(f.data, "data.db"))
	if err != nil {
		t.Fatalf("打开夹具数据库失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	f.db = db

	// 把输出目录钉在夹具内：默认输出根目录是**用户真实下载文件夹**，
	// 测试绝不能去统计它（[12 §5.2] 的 T2）。
	outputRoot := filepath.Join(root, "output")
	encoded, err := json.Marshal(outputRoot)
	if err != nil {
		t.Fatalf("编码输出目录失败: %v", err)
	}
	if err := db.SetSetting(context.Background(), settingOutputDir, string(encoded)); err != nil {
		t.Fatalf("写入输出目录设置失败: %v", err)
	}

	f.exp = newExporter(Options{
		Store:     db,
		Version:   "2.0.0",
		StartedAt: fixedNow.Add(-90 * time.Minute),
		Toolset: func() ToolsetInfo {
			return ToolsetInfo{Tools: []ToolInfo{
				{Name: "ffmpeg", Version: "6.1", Ready: true},
				{Name: "ffprobe", Version: "6.1", Ready: true},
				{Name: "yt-dlp", Version: "2026.01.01", Ready: true},
				{Name: "deno", Version: "2.0.0", Ready: false},
			}}
		},
		Adapters: func() []AdapterInfo {
			return []AdapterInfo{
				{ID: "generic", HostRuleCount: 1, ReviewStatus: AdapterUnreviewed, Generic: true},
				{ID: "douyin", HostRuleCount: 2, UpdatedFor: "2026-12", ReviewStatus: AdapterReviewed},
			}
		},
		ProxyState: func() ProxyInfo {
			return ProxyInfo{Mode: "system", Enabled: true, FetchProxyMode: "http", FetchRedirectPolicy: "same_host"}
		},
		EagleStatus: func() EagleInfo {
			return EagleInfo{Available: true, BaseURL: "http://127.0.0.1:41595"}
		},
		CaptureState: func() *capture.State {
			return &capture.State{
				Phase:             "capturing",
				CandidateCount:    3,
				ObservationCount:  12,
				ActiveObjectID:    strPtr("obj-1"),
				ActiveTitle:       strPtr("示例视频"),
				CertInstalled:     true,
				CertFingerprint:   strPtr("ABCDEF0123456789"),
				ProxyApplied:      true,
				LastErrorMessage:  strPtr("采集会话已过期"),
				BrowserModeNotice: strPtr(""),
			}
		},
		DataDir:         func() (string, error) { return f.data, nil },
		LogDir:          func() (string, error) { return f.log, nil },
		DebugCaptureDir: func() (string, error) { return f.debug, nil },
		ExportsDir:      func() (string, error) { return f.exports, nil },
	})
	f.exp.now = func() time.Time { return fixedNow }
	return f
}

func strPtr(value string) *string { return &value }

// writeFile 覆盖写入一个文本文件（LF）。
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatalf("创建父目录失败: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
}

// seedPlan 插入一条计划。status 必须是五个取值之一；completed 会自动补 final_path，
// failed 会自动补 error_code（[03 §2.1] 的写入不变量）。
func (f *fixture) seedPlan(t *testing.T, id, status, errorCode string, updated time.Time) store.Plan {
	t.Helper()
	total := int64(2048)
	plan := store.Plan{
		ID: id,
		// 来源地址带签名参数：它绝不能出现在导出里（[12 §4.6.1]）。
		SourceURL:       "https://www.douyin.com/video/" + id + "?sign=SECRET&token=SECRET",
		SourceTitle:     "示例标题",
		MediaKind:       store.PlanMediaDirect,
		OutputName:      "示例产物",
		OutputContainer: store.PlanContainerMP4,
		MergeMode:       store.PlanMergeSingle,
		QualityLabel:    "1080p",
		Status:          status,
		AttemptCount:    1,
		DownloadedBytes: 1024,
		TotalBytes:      &total,
		ErrorCode:       errorCode,
		ErrorMessage:    "失败详情 https://cdn.example.com/v.mp4?sign=SECRET",
		CreatedAt:       float64(updated.Add(-time.Hour).Unix()),
		UpdatedAt:       float64(updated.Unix()),
	}
	switch status {
	case store.PlanStatusCompleted:
		plan.FinalPath = filepath.Join(f.root, "已完成", id+".mp4")
	case store.PlanStatusFailed:
		if plan.ErrorCode == "" {
			plan.ErrorCode = "download_failed"
		}
	}
	if err := f.db.InsertPlan(context.Background(), plan); err != nil {
		t.Fatalf("插入夹具计划失败: %v", err)
	}
	return plan
}

// mustExport 执行一次导出并读回文件，返回结果、原始字节与按顶层键解析的 JSON。
func (f *fixture) mustExport(t *testing.T) (ExportResult, []byte, map[string]json.RawMessage) {
	t.Helper()
	result, err := f.exp.Export(context.Background())
	if err != nil {
		t.Fatalf("Export 失败: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(f.exports, result.FileName))
	if err != nil {
		t.Fatalf("读回导出文件失败: %v", err)
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("导出不是合法 JSON: %v", err)
	}
	return result, data, doc
}

// session 构造一次采集上下文（供 logs / storage 等分组的单测直接调用）。
func (f *fixture) session() *session {
	resolved := resolveDirs(f.exp.opts)
	return &session{
		ctx:  context.Background(),
		opts: f.exp.opts,
		dirs: resolved,
		san:  newSanitizer(resolved),
		now:  fixedNow,
	}
}

// exportKeys 是 14 个顶层分组键（[09 §3.5]、[11 §2.12] 的 T-DIAG-01）。
var exportKeys = []string{
	"app", "process", "mediaTools", "adapters", "proxy", "storage",
	"plans", "errors", "logs", "cache", "debugCapture", "eagle", "capture", "frontend",
}

// collectStrings 递归收集 JSON 值里的全部字符串（断言"全文零命中"用）。
func collectStrings(value any, out *[]string) {
	switch v := value.(type) {
	case string:
		*out = append(*out, v)
	case []any:
		for _, item := range v {
			collectStrings(item, out)
		}
	case map[string]any:
		for _, item := range v {
			collectStrings(item, out)
		}
	}
}

// collectKeys 递归收集 JSON 对象里的全部键名（断言"没有 sourceUrl 键"用）。
func collectKeys(value any, out *[]string) {
	switch v := value.(type) {
	case []any:
		for _, item := range v {
			collectKeys(item, out)
		}
	case map[string]any:
		for key, item := range v {
			*out = append(*out, key)
			collectKeys(item, out)
		}
	}
}
