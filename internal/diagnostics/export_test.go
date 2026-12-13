package diagnostics

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/logging"
	"github.com/Ly233ly/download_video_new/internal/store"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// T-DIAG-01：结构与落盘（[11 §2.12]）。
func TestExport_StructureAndResult(t *testing.T) {
	f := newFixture(t)
	f.seedPlan(t, "p-done", store.PlanStatusCompleted, "", fixedNow.Add(-time.Minute))

	result, data, doc := f.mustExport(t)

	if result.Bytes != int64(len(data)) {
		t.Fatalf("bytes = %d，文件实际 %d 字节", result.Bytes, len(data))
	}
	if !regexp.MustCompile(`^diagnostics-2\.0\.0-\d{8}-\d{6}\.json$`).MatchString(result.FileName) {
		t.Fatalf("文件名格式不符合 diagnostics-<版本>-<YYYYMMDD-HHMMSS>.json: %q", result.FileName)
	}
	if strings.ContainsAny(result.FileName, `/\:`) {
		t.Fatalf("返回值含路径分隔符或盘符: %q", result.FileName)
	}
	if !json.Valid(data) {
		t.Fatal("导出文件不是合法 JSON")
	}

	var schema int
	if err := json.Unmarshal(doc["schema"], &schema); err != nil || schema != 1 {
		t.Fatalf("schema = %d (err=%v)，期望 1", schema, err)
	}
	for _, key := range exportKeys {
		if _, ok := doc[key]; !ok {
			t.Fatalf("缺少分组键 %q", key)
		}
	}

	var generatedAt string
	if err := json.Unmarshal(doc["generatedAt"], &generatedAt); err != nil {
		t.Fatalf("generatedAt 解析失败: %v", err)
	}
	parsed, err := time.Parse(time.RFC3339, generatedAt)
	if err != nil {
		t.Fatalf("generatedAt 不是 ISO8601: %q", generatedAt)
	}
	if parsed.Location() == time.UTC {
		t.Fatalf("generatedAt 缺少时区偏移: %q", generatedAt)
	}
	if result.CreatedAt != generatedAt {
		t.Fatalf("createdAt = %q 与 generatedAt %q 不一致", result.CreatedAt, generatedAt)
	}
}

// T-DIAG-02：禁止项零命中。
func TestExport_NoForbiddenContent(t *testing.T) {
	f := newFixture(t)
	f.seedPlan(t, "p-done", store.PlanStatusCompleted, "", fixedNow.Add(-2*time.Minute))
	f.seedPlan(t, "p-fail", store.PlanStatusFailed, "download_failed", fixedNow.Add(-time.Minute))

	lines := []string{
		"level=INFO msg=bootstrapped component=app event=ready",
		"level=ERROR msg=db component=store event=open_failed path=" + filepath.Join(f.data, "data.db"),
		"level=INFO msg=fetch url=https://v26-web.douyinvod.com/v/x.mp4?sign=SECRET&encfilekey=KEY",
		"level=INFO msg=auth Authorization=Bearer SECRET",
		"level=INFO msg=done component=media event=delivered",
	}
	writeFile(t, filepath.Join(f.log, logging.ActiveLogFileName), strings.Join(lines, "\n")+"\n")

	_, data, doc := f.mustExport(t)

	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		t.Fatalf("解析导出失败: %v", err)
	}

	var texts []string
	collectStrings(value, &texts)
	forbidden := []string{
		"set-cookie", "authorization", "sign=", "token=", "encfilekey",
		"decode_key", "sourceurl", "autoconfigurl",
	}
	for _, text := range texts {
		lower := strings.ToLower(text)
		for _, pattern := range forbidden {
			if strings.Contains(lower, pattern) {
				t.Fatalf("导出里出现禁止项 %q: %q", pattern, text)
			}
		}
		if strings.Contains(text, "C:") || strings.Contains(text, "c:") {
			t.Fatalf("导出里出现盘符路径: %q", text)
		}
		if strings.Contains(lower, "\\users\\") {
			t.Fatalf("导出里出现用户目录路径: %q", text)
		}
	}

	var keys []string
	collectKeys(value, &keys)
	banned := map[string]bool{
		"sourceUrl": true, "source_url": true, "finalPath": true,
		"previewPath": true, "outputName": true, "errorMessage": true,
	}
	for _, key := range keys {
		if banned[key] {
			t.Fatalf("导出里出现禁止字段 %q", key)
		}
	}

	var plans struct {
		Terminal []json.RawMessage `json:"terminal"`
	}
	if err := json.Unmarshal(doc["plans"], &plans); err != nil {
		t.Fatalf("解析 plans 失败: %v", err)
	}
	if len(plans.Terminal) != 2 {
		t.Fatalf("终态明细 = %d 条，期望 2", len(plans.Terminal))
	}

	var tools struct {
		Tools []map[string]any `json:"tools"`
	}
	if err := json.Unmarshal(doc["mediaTools"], &tools); err != nil {
		t.Fatalf("解析 mediaTools 失败: %v", err)
	}
	if len(tools.Tools) != 4 {
		t.Fatalf("媒体工具 = %d 项，期望 4", len(tools.Tools))
	}
	for _, tool := range tools.Tools {
		for key := range tool {
			if strings.Contains(strings.ToLower(key), "path") {
				t.Fatalf("媒体工具条目出现路径型键 %q", key)
			}
		}
	}
}

// T-DIAG-04：失败与清理（稳定码、消息不含路径、不留 .tmp、不自动重试）。
func TestExport_FailureIsStableAndCleansTemp(t *testing.T) {
	f := newFixture(t)
	// 用"同名文件占位"让 MkdirAll 必然失败：这比改权限更可移植。
	blocked := filepath.Join(f.root, "blocked")
	writeFile(t, blocked, "not a directory")
	f.exp.opts.ExportsDir = func() (string, error) { return blocked, nil }

	var attempts int32
	f.exp.beforeWrite = func() { atomic.AddInt32(&attempts, 1) }

	_, err := f.exp.Export(context.Background())
	if err == nil {
		t.Fatal("导出目录不可写时应当失败")
	}
	if err.Error() != CodeExportFailed {
		t.Fatalf("错误码 = %q，期望 %q", err.Error(), CodeExportFailed)
	}
	message := err.Error()
	if strings.ContainsAny(message, `/\:`) || strings.Contains(message, "http") {
		t.Fatalf("失败消息含路径或 URL: %q", message)
	}
	if got := atomic.LoadInt32(&attempts); got != 1 {
		t.Fatalf("失败后自动重试了：尝试 %d 次，期望 1 次", got)
	}

	entries, readErr := os.ReadDir(f.root)
	if readErr != nil {
		t.Fatalf("读取夹具根目录失败: %v", readErr)
	}
	for _, entry := range entries {
		if strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("残留临时文件: %q", entry.Name())
		}
	}
	exported, readErr := os.ReadDir(f.exports)
	if readErr != nil {
		t.Fatalf("读取导出目录失败: %v", readErr)
	}
	if len(exported) != 0 {
		t.Fatalf("失败时不应产生新文件，实际 %d 个", len(exported))
	}
}

// T-DIAG-05：单飞（并发两次只产生一个文件、返回同一文件名）。
func TestExport_SingleFlight(t *testing.T) {
	f := newFixture(t)
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	var calls int32
	f.exp.beforeWrite = func() {
		atomic.AddInt32(&calls, 1)
		select {
		case entered <- struct{}{}:
		default:
		}
		<-release
	}

	start := make(chan struct{})
	results := make([]ExportResult, 2)
	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			<-start
			results[index], errs[index] = f.exp.Export(context.Background())
		}(i)
	}
	close(start)
	<-entered
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("第 %d 次导出失败: %v", i+1, err)
		}
	}
	if results[0].FileName != results[1].FileName {
		t.Fatalf("两次返回的文件名不同: %q / %q", results[0].FileName, results[1].FileName)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("实际执行了 %d 次导出，期望 1 次（单飞）", got)
	}
	entries, err := os.ReadDir(f.exports)
	if err != nil {
		t.Fatalf("读取导出目录失败: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("导出目录新增文件 %d 个，期望 1 个", len(entries))
	}
	if strings.HasSuffix(entries[0].Name(), ".tmp") {
		t.Fatalf("导出目录里只有 .tmp: %q", entries[0].Name())
	}
}

// T-DIAG-06：日志尾部脱敏（路径占位、签名行与凭据行整行过滤、行号保留、≤1000 行）。
func TestExport_LogTailSanitized(t *testing.T) {
	f := newFixture(t)
	lines := []string{
		"level=INFO msg=bootstrapped component=app event=ready",
		"level=ERROR msg=open component=store event=failed path=" + filepath.Join(f.data, "data.db"),
		"level=INFO msg=fetch url=https://v26-web.douyinvod.com/v/x.mp4?sign=SECRET&encfilekey=KEY",
		"level=INFO msg=auth Authorization=Bearer SECRET",
		"level=INFO msg=delivered component=media event=done",
	}
	writeFile(t, filepath.Join(f.log, logging.ActiveLogFileName), strings.Join(lines, "\n")+"\n")

	_, _, doc := f.mustExport(t)

	var logs struct {
		Tail []struct {
			Source string `json:"source"`
			Line   int    `json:"line"`
			Text   string `json:"text"`
		} `json:"tail"`
		TailLines int `json:"tailLines"`
	}
	if err := json.Unmarshal(doc["logs"], &logs); err != nil {
		t.Fatalf("解析 logs 失败: %v", err)
	}
	if logs.TailLines != 5 || len(logs.Tail) != 5 {
		t.Fatalf("尾部行数 = %d，期望 5", len(logs.Tail))
	}
	if logs.Tail[0].Text != lines[0] || logs.Tail[0].Line != 1 {
		t.Fatalf("正常行被改写: %+v", logs.Tail[0])
	}
	if !strings.Contains(logs.Tail[1].Text, phDataDir) {
		t.Fatalf("路径行未替换为 %s: %q", phDataDir, logs.Tail[1].Text)
	}
	if strings.Contains(logs.Tail[1].Text, f.data) {
		t.Fatalf("路径行仍含原始绝对路径: %q", logs.Tail[1].Text)
	}
	if logs.Tail[2].Text != filteredLine || logs.Tail[3].Text != filteredLine {
		t.Fatalf("签名/凭据行未整行过滤: %q / %q", logs.Tail[2].Text, logs.Tail[3].Text)
	}
	if logs.Tail[2].Line != 3 || logs.Tail[3].Line != 4 {
		t.Fatalf("被过滤行的行号未保留: %d / %d", logs.Tail[2].Line, logs.Tail[3].Line)
	}
	if logs.Tail[4].Text != lines[4] {
		t.Fatalf("正常行被改写: %q", logs.Tail[4].Text)
	}
}

// T-DIAG-03：体积上限与截断。
func TestExport_TruncatesOverLimit(t *testing.T) {
	f := newFixture(t)
	for i := 0; i < 200; i++ {
		f.seedPlan(t, fmt.Sprintf("p-%03d", i), store.PlanStatusCompleted, "", fixedNow.Add(-time.Duration(i)*time.Minute))
	}

	var builder strings.Builder
	noise := "level=INFO msg=tick component=media event=tick pad=" + strings.Repeat("x", 4000)
	for i := 0; i < 500; i++ {
		builder.WriteString(noise)
		builder.WriteString("\n")
	}
	writeFile(t, filepath.Join(f.log, logging.ActiveLogFileName), builder.String())

	result, data, doc := f.mustExport(t)

	if len(data) > maxExportBytes {
		t.Fatalf("导出 %d 字节，超过上限 %d", len(data), maxExportBytes)
	}
	if string(doc["truncated"]) != "true" {
		t.Fatalf("truncated = %s，期望 true", doc["truncated"])
	}
	var truncations []Truncation
	if err := json.Unmarshal(doc["truncations"], &truncations); err != nil {
		t.Fatalf("解析 truncations 失败: %v", err)
	}
	if len(truncations) == 0 {
		t.Fatal("truncations 为空")
	}
	found := false
	for _, item := range truncations {
		if item.Group == "" || item.KeptBytes <= 0 {
			t.Fatalf("截断项信息不全: %+v", item)
		}
		if item.Group == "logs" {
			found = true
		}
	}
	if !found {
		t.Fatalf("截断项里没有 logs: %+v", truncations)
	}

	if !json.Valid(data) {
		t.Fatal("截断后不是合法 JSON")
	}
	for _, key := range exportKeys {
		if _, ok := doc[key]; !ok {
			t.Fatalf("截断后缺少分组键 %q", key)
		}
	}
	var logs struct {
		Tail      []json.RawMessage `json:"tail"`
		TailLines int               `json:"tailLines"`
	}
	if err := json.Unmarshal(doc["logs"], &logs); err != nil {
		t.Fatalf("解析 logs 失败: %v", err)
	}
	if logs.TailLines != len(logs.Tail) || logs.TailLines >= 500 {
		t.Fatalf("日志尾部未按预期截断: tailLines=%d len=%d", logs.TailLines, len(logs.Tail))
	}
	if result.Bytes != int64(len(data)) {
		t.Fatalf("bytes = %d，实际 %d", result.Bytes, len(data))
	}

	// 绑定层返回值必须带回截断事实（[04 §3.3.9]）：界面据此呈现「已截断」与明细，
	// 既不去读文件，也不臆造结论。
	if !result.Truncated {
		t.Fatal("ExportResult.Truncated = false，期望 true")
	}
	if len(result.Truncations) == 0 {
		t.Fatal("ExportResult.Truncations 为空，期望给出截断明细")
	}
	sawLogs := false
	for _, item := range result.Truncations {
		if item.Group == "" || item.Bytes <= 0 {
			t.Fatalf("绑定层截断项信息不全: %+v", item)
		}
		if item.Group == "logs" {
			sawLogs = true
		}
	}
	if !sawLogs {
		t.Fatalf("绑定层截断明细里没有 logs: %+v", result.Truncations)
	}
}

// 未接入的分组必须显式写「未接入」，不留空、不写 0 冒充（[09 §3.5]）。
func TestExport_NotConnectedSections(t *testing.T) {
	f := newFixture(t)
	bare := newExporter(Options{
		Store:           f.db,
		Version:         "2.0.0",
		DataDir:         func() (string, error) { return f.data, nil },
		LogDir:          func() (string, error) { return f.log, nil },
		DebugCaptureDir: func() (string, error) { return f.debug, nil },
		ExportsDir:      func() (string, error) { return f.exports, nil },
	})
	bare.now = func() time.Time { return fixedNow }

	result, err := bare.Export(context.Background())
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(f.exports, result.FileName))
	if err != nil {
		t.Fatalf("读回失败: %v", err)
	}
	if !strings.Contains(string(data), "未接入") {
		t.Fatal("导出里没有「未接入」标记")
	}

	var doc struct {
		MediaTools struct {
			Available bool  `json:"available"`
			Tools     []any `json:"tools"`
		} `json:"mediaTools"`
		Adapters struct {
			Available bool `json:"available"`
			Total     *int `json:"total"`
		} `json:"adapters"`
		Proxy struct {
			Available bool `json:"available"`
		} `json:"proxy"`
		Eagle struct {
			Available bool `json:"available"`
		} `json:"eagle"`
		Capture struct {
			Available bool            `json:"available"`
			State     json.RawMessage `json:"state"`
		} `json:"capture"`
		Frontend struct {
			Connection     *string `json:"connection"`
			ConnectionNote string  `json:"connectionNote"`
		} `json:"frontend"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("解析导出失败: %v", err)
	}
	if doc.MediaTools.Available || len(doc.MediaTools.Tools) != 0 {
		t.Fatalf("mediaTools 应为未接入: %+v", doc.MediaTools)
	}
	if doc.Adapters.Available || doc.Adapters.Total != nil {
		t.Fatalf("adapters 应为未接入且 total 为 null: %+v", doc.Adapters)
	}
	if doc.Proxy.Available {
		t.Fatal("proxy 应为未接入")
	}
	if doc.Eagle.Available {
		t.Fatal("eagle 应为未接入")
	}
	if doc.Capture.Available || string(doc.Capture.State) != "null" {
		t.Fatalf("capture 应为未接入且 state 为 null: %+v", doc.Capture)
	}
	if doc.Frontend.Connection != nil || doc.Frontend.ConnectionNote == "" {
		t.Fatalf("frontend.connection 应为 null 且有说明: %+v", doc.Frontend)
	}
}

// T-WX-23 / [12 §4.6.1]：捕获分组的**允许项**只有 proxyLost（布尔）与 proxyStats（十项计数）。
//
// 这条用例同时钉住两件事：十项字段名逐字齐全（[04 §3.3.6.1]），
// 以及序列化结果里**零命中**地址类字面量（含 `://`、主机、端口、URL、路径）。
func TestExport_CaptureProxyStatsOnlyCounts(t *testing.T) {
	f := newFixture(t)
	stats := wechat.ProxyStats{
		ConnectionsHandled:  11,
		ActiveConnections:   2,
		PeakConnections:     4,
		RejectedConnections: 1,
		TLSIntercepted:      9,
		TLSFailed:           1,
		BridgeServed:        3,
		HTMLInjected:        2,
		ScriptsInstrumented: 1,
		UpstreamFailures:    0,
	}
	snapshot := capture.State{
		Phase:        wechat.PhaseCapturing,
		ProxyApplied: true,
		ProxyLost:    true,
		ProxyStats:   stats,
	}
	exporter := newExporter(Options{
		Store:           f.db,
		Version:         "2.0.0",
		DataDir:         func() (string, error) { return f.data, nil },
		LogDir:          func() (string, error) { return f.log, nil },
		DebugCaptureDir: func() (string, error) { return f.debug, nil },
		ExportsDir:      func() (string, error) { return f.exports, nil },
		CaptureState:    func() *capture.State { return &snapshot },
	})
	exporter.now = func() time.Time { return fixedNow }

	result, err := exporter.Export(context.Background())
	if err != nil {
		t.Fatalf("导出失败: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(f.exports, result.FileName))
	if err != nil {
		t.Fatalf("读回失败: %v", err)
	}

	var doc struct {
		Capture struct {
			Available bool `json:"available"`
			State     struct {
				ProxyLost  bool           `json:"proxyLost"`
				ProxyStats map[string]any `json:"proxyStats"`
			} `json:"state"`
		} `json:"capture"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("解析导出失败: %v", err)
	}
	if !doc.Capture.Available {
		t.Fatal("注入了捕获状态时 capture 必须可用")
	}
	if !doc.Capture.State.ProxyLost {
		t.Error("proxyLost 必须如实导出")
	}
	want := map[string]float64{
		"connectionsHandled":  11,
		"activeConnections":   2,
		"peakConnections":     4,
		"rejectedConnections": 1,
		"tlsIntercepted":      9,
		"tlsFailed":           1,
		"bridgeServed":        3,
		"htmlInjected":        2,
		"scriptsInstrumented": 1,
		"upstreamFailures":    0,
	}
	if len(doc.Capture.State.ProxyStats) != len(want) {
		t.Fatalf("proxyStats 必须只有十项计数，实际 %d 项: %v", len(doc.Capture.State.ProxyStats), doc.Capture.State.ProxyStats)
	}
	for key, expected := range want {
		value, present := doc.Capture.State.ProxyStats[key]
		if !present {
			t.Errorf("proxyStats 缺字段 %q（[04 §3.3.6.1]）", key)
			continue
		}
		if value != expected {
			t.Errorf("proxyStats[%q] = %v，期望 %v", key, value, expected)
		}
	}

	// 序列化结果里不得出现任何地址类字面量（[12 §4.6.1]）。
	captureText := string(data)
	for _, forbidden := range []string{"://", "ProxyServer", "127.0.0.1", "localhost:", `<数据目录>\\`} {
		if strings.Contains(captureText, forbidden) {
			t.Errorf("导出里出现了 %q（捕获分组只允许计数）", forbidden)
		}
	}
}
