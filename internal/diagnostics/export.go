package diagnostics

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Ly233ly/download_video_new/internal/platform"
)

// 导出物的形态与落盘（[ADR-006] D1 / D7 / D8）。
//
// 三条不可协商的性质：
//   - **单文件 UTF-8 JSON**，顶层 schema 固定 1，不做 ZIP；
//   - **体积硬上限 2 MiB**，超限按可变分组截断并显式标记；
//   - **单飞**：同一时刻只跑一次，重复调用复用进行中的结果。

const (
	// exportSchemaVersion 是导出文件的结构版本（[09 §3.5]：顶层 schema 固定为 1）。
	exportSchemaVersion = 1
	// maxExportBytes 是体积硬上限：2 MiB = 2097152 字节（[09 §3.5]、[12 §4.6.4]）。
	maxExportBytes = 2 << 20
)

// Export 是导出文件的**唯一**顶层结构（[12 §4.6.5] 点名的专用投影结构）。
//
// 它的字段集合就是 [09 §3.5] 的 14 个分组键；每个子结构都只放"可以进导出"的
// 字段，因此不存在"先整份序列化再字符串替换"的漏项风险。
type Export struct {
	Schema      int          `json:"schema"`
	GeneratedAt string       `json:"generatedAt"`
	Truncated   bool         `json:"truncated"`
	Truncations []Truncation `json:"truncations"`

	App          AppInfo          `json:"app"`
	Process      ProcessInfo      `json:"process"`
	MediaTools   MediaToolsInfo   `json:"mediaTools"`
	Adapters     AdaptersInfo     `json:"adapters"`
	Proxy        ProxySection     `json:"proxy"`
	Storage      StorageInfo      `json:"storage"`
	Plans        PlansInfo        `json:"plans"`
	Errors       ErrorsInfo       `json:"errors"`
	Logs         LogsInfo         `json:"logs"`
	Cache        CacheInfo        `json:"cache"`
	DebugCapture DebugCaptureInfo `json:"debugCapture"`
	Eagle        EagleSection     `json:"eagle"`
	Capture      CaptureInfo      `json:"capture"`
	Frontend     FrontendInfo     `json:"frontend"`
}

// Truncation 记录一次因体积上限发生的截断（[12 §4.6.4]：组名 + 保留字节数）。
type Truncation struct {
	Group     string `json:"group"`
	KeptBytes int    `json:"keptBytes"`
	KeptItems int    `json:"keptItems"`
}

// AppInfo 是 A 组：环境与版本。
type AppInfo struct {
	Version          string  `json:"version"`
	APIProtocol      *int    `json:"apiProtocol"`
	APIProtocolNote  string  `json:"apiProtocolNote,omitempty"`
	GoVersion        string  `json:"goVersion"`
	OS               string  `json:"os"`
	Arch             string  `json:"arch"`
	WailsVersion     *string `json:"wailsVersion"`
	WailsVersionNote string  `json:"wailsVersionNote,omitempty"`
}

// ProcessInfo 是 B 组：进程与生命周期。
type ProcessInfo struct {
	PID                 int      `json:"pid"`
	StartedAt           *string  `json:"startedAt"`
	UptimeSeconds       *int64   `json:"uptimeSeconds"`
	StartedAtNote       string   `json:"startedAtNote,omitempty"`
	StartupWarnings     []string `json:"startupWarnings"`
	StartupWarningsNote string   `json:"startupWarningsNote,omitempty"`
	APIPort             *int     `json:"apiPort"`
	APIPortFilePID      *int     `json:"apiPortFilePid"`
	APIFileNote         string   `json:"apiFileNote,omitempty"`
	SingleInstance      *string  `json:"singleInstance"`
	SingleInstanceNote  string   `json:"singleInstanceNote,omitempty"`
}

// MediaToolsInfo 是 C 组：媒体工具。没有 Path 字段（[09 §3.5]）。
type MediaToolsInfo struct {
	Available bool       `json:"available"`
	Note      string     `json:"note,omitempty"`
	Tools     []ToolItem `json:"tools"`
}

// ToolItem 是单个工具的投影：名称、版本、是否就绪、版本新鲜度。
type ToolItem struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Ready   bool   `json:"ready"`
	// Freshness 是版本新鲜度；nil = 判断不了（版本号里没有日期）。
	Freshness *ToolFreshness `json:"freshness"`
}

// ToolFreshness 是单个工具的版本新鲜度（2026-12-26，[09 §3.5] 的「可能过期」）。
//
// 导出它是为了让"为什么这个站点突然下不动"能被回答：随包解析器过期时，
// 解析仍然成功、失败发生在取字节那一步（[17 §3.8] 的 K66）。
type ToolFreshness struct {
	AgeDays        int  `json:"ageDays"`
	Stale          bool `json:"stale"`
	StaleAfterDays int  `json:"staleAfterDays"`
}

// AdaptersInfo 是 D 组：站点适配器。
type AdaptersInfo struct {
	Available bool          `json:"available"`
	Note      string        `json:"note,omitempty"`
	Total     *int          `json:"total"`
	Generic   *int          `json:"generic"`
	Items     []AdapterItem `json:"items"`
}

// AdapterItem 是单个适配器的投影：只有规模与核对状态，没有主机清单与声明文件路径。
type AdapterItem struct {
	ID            string `json:"id"`
	HostRuleCount int    `json:"hostRuleCount"`
	UpdatedFor    string `json:"updatedFor"`
	ReviewStatus  string `json:"reviewStatus"`
	Generic       bool   `json:"generic"`
}

// ProxySection 是 E 组：系统代理。只有枚举，没有地址、PAC URL 与认证信息。
type ProxySection struct {
	Available           bool   `json:"available"`
	Note                string `json:"note,omitempty"`
	Mode                string `json:"mode,omitempty"`
	Enabled             *bool  `json:"enabled"`
	FetchProxyMode      string `json:"fetchProxyMode,omitempty"`
	FetchRedirectPolicy string `json:"fetchRedirectPolicy,omitempty"`
}

// StorageInfo 是 F 组：数据库与存储。没有库路径。
type StorageInfo struct {
	Available     bool         `json:"available"`
	Note          string       `json:"note,omitempty"`
	SchemaVersion int          `json:"schemaVersion"`
	UserVersion   *int         `json:"userVersion"`
	ForeignKeys   *bool        `json:"foreignKeys"`
	DatabaseBytes *int64       `json:"databaseBytes"`
	Tables        []TableCount `json:"tables"`
}

// TableCount 是一张表的行数。
type TableCount struct {
	Name string `json:"name"`
	Rows int    `json:"rows"`
}

// PlansInfo 是 G 组：计划与任务。终态明细不含 sourceUrl / 输出路径 / 错误消息。
type PlansInfo struct {
	Available       bool           `json:"available"`
	Note            string         `json:"note,omitempty"`
	Counts          *PlanCounts    `json:"counts"`
	Terminal        []TerminalPlan `json:"terminal"`
	EagleImport     map[string]int `json:"eagleImport"`
	EagleImportNote string         `json:"eagleImportNote,omitempty"`
}

// PlanCounts 是五状态计数加总数。
type PlanCounts struct {
	Queued    int `json:"queued"`
	Running   int `json:"running"`
	Completed int `json:"completed"`
	Failed    int `json:"failed"`
	Canceled  int `json:"canceled"`
	Total     int `json:"total"`
}

// TerminalPlan 是终态计划的摘要（[09 §3.5] 的 G 组字段清单，逐项对应）。
type TerminalPlan struct {
	Status          string  `json:"status"`
	Phase           string  `json:"phase"`
	MediaKind       string  `json:"mediaKind"`
	ResolvedKind    *string `json:"resolvedKind"`
	QualityLabel    string  `json:"qualityLabel"`
	AttemptCount    int     `json:"attemptCount"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	TotalBytes      *int64  `json:"totalBytes"`
	ErrorCode       string  `json:"errorCode,omitempty"`
	CreatedAt       string  `json:"createdAt"`
	UpdatedAt       string  `json:"updatedAt"`
}

// ErrorsInfo 是 H 组：错误码分布（不含原始错误与堆栈）。
type ErrorsInfo struct {
	Available bool         `json:"available"`
	Note      string       `json:"note,omitempty"`
	Top       []ErrorEntry `json:"top"`
}

// ErrorEntry 是一个错误码的计数与最近一次时间。
type ErrorEntry struct {
	Code   string `json:"code"`
	Count  int    `json:"count"`
	LastAt string `json:"lastAt"`
}

// LogsInfo 是 I 组：日志。尾部逐行脱敏后保留行号。
type LogsInfo struct {
	Available   bool      `json:"available"`
	Note        string    `json:"note,omitempty"`
	ActiveBytes *int64    `json:"activeBytes"`
	BackupCount int       `json:"backupCount"`
	TailLines   int       `json:"tailLines"`
	Tail        []LogLine `json:"tail"`
}

// LogLine 是一行日志：来源（current / backup）、行号、脱敏后的文本。
type LogLine struct {
	Source string `json:"source"`
	Line   int    `json:"line"`
	Text   string `json:"text"`
}

// CacheInfo 是 J 组：缓存与磁盘。四组只有字节与文件数，没有目录路径。
type CacheInfo struct {
	Temp           CacheGroup `json:"temp"`
	Preview        CacheGroup `json:"preview"`
	DebugMaterials CacheGroup `json:"debugMaterials"`
	Logs           CacheGroup `json:"logs"`
	RetentionDays  *int       `json:"retentionDays"`
	RetentionNote  string     `json:"retentionNote,omitempty"`
	DiskFreeBytes  *int64     `json:"diskFreeBytes"`
	Note           string     `json:"note,omitempty"`
}

// CacheGroup 是一组缓存的规模。
type CacheGroup struct {
	Bytes int64  `json:"bytes"`
	Files int    `json:"files"`
	Note  string `json:"note,omitempty"`
}

// DebugCaptureInfo 是 K 组：只报文件数、字节、最新文件名，原始内容永不进导出。
type DebugCaptureInfo struct {
	DirExists      bool    `json:"dirExists"`
	Files          int     `json:"files"`
	Bytes          int64   `json:"bytes"`
	LatestFileName *string `json:"latestFileName"`
	Note           string  `json:"note,omitempty"`
}

// EagleSection 是 L 组：Eagle。
type EagleSection struct {
	Available       bool   `json:"available"`
	Note            string `json:"note,omitempty"`
	EagleAvailable  *bool  `json:"eagleAvailable"`
	BaseURL         string `json:"baseUrl,omitempty"`
	LastFailureCode string `json:"lastFailureCode,omitempty"`
}

// CaptureInfo 是 M 组：捕获与证书。
type CaptureInfo struct {
	Available bool              `json:"available"`
	Note      string            `json:"note,omitempty"`
	State     *CaptureStateInfo `json:"state"`
	Cert      *CertInfo         `json:"cert"`
	CertNote  string            `json:"certNote,omitempty"`
}

// CaptureStateInfo 是 capture.State 的 14 个字段（[04 §3.3.6]），逐字段投影。
type CaptureStateInfo struct {
	Phase            string  `json:"phase"`
	CandidateCount   int     `json:"candidateCount"`
	ObservationCount int     `json:"observationCount"`
	ActiveObjectID   *string `json:"activeObjectId"`
	ActiveTitle      *string `json:"activeTitle"`
	CertInstalled    bool    `json:"certInstalled"`
	CertFingerprint  *string `json:"certFingerprint"`
	ProxyApplied     bool    `json:"proxyApplied"`
	// ProxyLost 只报布尔事实（[06 §7.6.1]）：是"现场已被别人改写"，不是秘密。
	ProxyLost bool `json:"proxyLost"`
	// ProxyStats 只报十项计数（[04 §3.3.6.1]）：不含主机名、端口、地址、URL、路径。
	ProxyStats        CaptureProxyStatsInfo `json:"proxyStats"`
	LastErrorCode     *string               `json:"lastErrorCode"`
	LastErrorMessage  *string               `json:"lastErrorMessage"`
	BrowserModeNotice *string               `json:"browserModeNotice"`
}

// CaptureProxyStatsInfo 是代理侧十项计数（[04 §3.3.6.1]）的**专用投影结构**。
//
// 逐字段挑选而不是直接序列化 wechat.ProxyStats：专用投影是 [12 §4.6.5] 的硬要求——
// 字段集合即白名单，将来给协议结构加字段也不会顺手把新东西带进导出。
// 这里全部是整数计数，**没有**主机名、地址、URL 与路径（[12 §4.6.1]）。
type CaptureProxyStatsInfo struct {
	ConnectionsHandled  int `json:"connectionsHandled"`
	ActiveConnections   int `json:"activeConnections"`
	PeakConnections     int `json:"peakConnections"`
	RejectedConnections int `json:"rejectedConnections"`
	TLSIntercepted      int `json:"tlsIntercepted"`
	TLSFailed           int `json:"tlsFailed"`
	BridgeServed        int `json:"bridgeServed"`
	HTMLInjected        int `json:"htmlInjected"`
	ScriptsInstrumented int `json:"scriptsInstrumented"`
	UpstreamFailures    int `json:"upstreamFailures"`
}

// CertInfo 是证书状态投影。subject / notAfter / needsUserConfirm 在没有访问器时
// 保持 null 并由 CertNote 说明（不写 false / 空串冒充）。
type CertInfo struct {
	Installed        bool    `json:"installed"`
	Fingerprint      *string `json:"fingerprint"`
	Subject          *string `json:"subject"`
	NotAfter         *string `json:"notAfter"`
	NeedsUserConfirm *bool   `json:"needsUserConfirm"`
}

// FrontendInfo 是 N 组：前端状态。
type FrontendInfo struct {
	Theme          *string `json:"theme"`
	ThemeNote      string  `json:"themeNote,omitempty"`
	Connection     *string `json:"connection"`
	ConnectionNote string  `json:"connectionNote,omitempty"`
	PlanCount      *int    `json:"planCount"`
	PlanCountNote  string  `json:"planCountNote,omitempty"`
	CandidateCount *int    `json:"candidateCount"`
	CandidateNote  string  `json:"candidateNote,omitempty"`
}

// session 是一次导出的采集上下文：时钟、注入依赖、六个目录、脱敏器。
type session struct {
	ctx  context.Context
	opts Options
	dirs dirs
	san  *sanitizer
	now  time.Time
}

// exporter 是 [Exporter] 的实现。
type exporter struct {
	opts       Options
	now        func() time.Time
	openFolder func(string) error
	// beforeWrite 是测试钩子（单飞与"不自动重试"的断言用）。
	beforeWrite func()

	mu       sync.Mutex
	inflight *exportCall
}

// exportCall 是一次进行中的导出（单飞的等待点）。
type exportCall struct {
	done chan struct{}
	res  ExportResult
	err  error
}

var _ Exporter = (*exporter)(nil)

// New 构造诊断导出器。缺依赖不会在构造期失败：每个分组各自写「未接入」
// （[09 §3.5] 的规则），而不是让整页不可用。
func New(opts Options) Exporter {
	return newExporter(opts)
}

// newExporter 构造具体实现，供同包测试注入时钟与写前钩子。
func newExporter(opts Options) *exporter {
	return &exporter{opts: opts, now: time.Now, openFolder: platform.OpenFolder}
}

// Export 生成并落盘一份诊断文件。
//
// 单飞：并发调用只跑一次，其余等待同一结果（[ADR-006] D8）；失败返回稳定码
// [CodeExportFailed]，消息不含路径（[12 §3.4]）。
func (e *exporter) Export(ctx context.Context) (ExportResult, error) {
	e.mu.Lock()
	if inflight := e.inflight; inflight != nil {
		e.mu.Unlock()
		select {
		case <-inflight.done:
			return inflight.res, inflight.err
		case <-ctx.Done():
			return ExportResult{}, &exportError{cause: ctx.Err()}
		}
	}
	// 兜底错误：即使 exportOnce panic，等待方拿到的也是稳定码而不是零值成功。
	inflight := &exportCall{done: make(chan struct{}), err: &exportError{cause: errors.New("导出中断")}}
	e.inflight = inflight
	e.mu.Unlock()

	// defer 保证 inflight 一定会被清空并唤醒等待方（[12 §9] 的 C1：不留下无界等待）。
	defer func() {
		e.mu.Lock()
		if e.inflight == inflight {
			e.inflight = nil
		}
		e.mu.Unlock()
		close(inflight.done)
	}()

	res, err := e.exportOnce(ctx)
	inflight.res, inflight.err = res, err
	return res, err
}

// OpenDir 打开导出目录。只按"进程是否成功启动"判成功（[09 §3.5]）。
func (e *exporter) OpenDir() error {
	dirs := resolveDirs(e.opts)
	if dirs.exports == "" {
		return &exportError{cause: errors.New("无法定位导出目录")}
	}
	if err := os.MkdirAll(dirs.exports, 0o700); err != nil {
		return &exportError{cause: err}
	}
	open := e.openFolder
	if open == nil {
		open = platform.OpenFolder
	}
	if err := open(dirs.exports); err != nil {
		return &exportError{cause: err}
	}
	return nil
}

// exportError 携带稳定码与内部原因：Error() 只给码，原因留在 Unwrap 里供日志使用。
//
// 这是"消息不含路径"的实现方式：路径只可能出现在 cause 里，而 cause 不会被
// 序列化进任何用户可见的东西（[12 §3.3] 的 E2/E3）。
type exportError struct{ cause error }

func (e *exportError) Error() string { return CodeExportFailed }
func (e *exportError) Unwrap() error { return e.cause }

// exportOnce 是实际的一次导出：采集 → 编码（含截断）→ 原子落盘。
func (e *exporter) exportOnce(ctx context.Context) (ExportResult, error) {
	now := e.now()
	resolved := resolveDirs(e.opts)
	s := &session{
		ctx:  ctx,
		opts: e.opts,
		dirs: resolved,
		san:  newSanitizer(resolved),
		now:  now,
	}

	doc := s.build()
	data, err := encodeDoc(doc)
	if err != nil {
		return ExportResult{}, &exportError{cause: err}
	}
	if e.beforeWrite != nil {
		e.beforeWrite()
	}
	if resolved.exports == "" {
		return ExportResult{}, &exportError{cause: errors.New("无法定位导出目录")}
	}
	name := exportFileName(e.opts.Version, now)
	size, err := writeExport(resolved.exports, name, data)
	if err != nil {
		return ExportResult{}, &exportError{cause: err}
	}
	return ExportResult{
		FileName:    name,
		CreatedAt:   now.Format(time.RFC3339),
		Bytes:       size,
		Truncated:   doc.Truncated,
		Truncations: exportTruncations(doc),
	}, nil
}

// exportTruncations 把文件内的截断记录投影成绑定层明细（[04 §3.3.9]）。
//
// 未截断时返回**空数组**而不是 nil：界面据此区分「没截断」与「后端没给」，不必去猜。
func exportTruncations(doc *Export) []ExportTruncation {
	out := make([]ExportTruncation, 0, len(doc.Truncations))
	for _, item := range doc.Truncations {
		out = append(out, ExportTruncation{Group: item.Group, Bytes: item.KeptBytes})
	}
	return out
}

// build 按 A~N 的顺序采集 14 个分组。
func (s *session) build() *Export {
	doc := &Export{
		Schema:      exportSchemaVersion,
		GeneratedAt: s.now.Format(time.RFC3339),
		Truncations: []Truncation{},
	}
	doc.App = s.app()
	doc.Process = s.process()
	doc.MediaTools = s.mediaTools()
	doc.Adapters = s.adapters()
	doc.Proxy = s.proxy()
	doc.Storage = s.storage()
	doc.Plans = s.plans()
	doc.Errors = s.errors()
	doc.Logs = s.logs()
	doc.Cache = s.cache()
	doc.DebugCapture = s.debugCapture()
	doc.Eagle = s.eagle()
	doc.Capture = s.capture()
	doc.Frontend = s.frontend()
	return doc
}

// encodeDoc 把文档编码成 UTF-8 JSON，并在超过 2 MiB 时按分组截断。
//
// 截断顺序固定（[09 §3.5] 的分组顺序里"允许变长"的三组先动）：logs → plans →
// errors → adapters。每次都落在数组元素边界上，因此产物始终是合法 JSON。
func encodeDoc(doc *Export) ([]byte, error) {
	data, err := marshalDoc(doc)
	if err != nil {
		return nil, err
	}
	for len(data) > maxExportBytes {
		group := shrinkDoc(doc)
		if group == "" {
			return nil, errors.New("导出内容超过体积上限，且没有可继续截断的分组")
		}
		doc.Truncated = true
		recordTruncation(doc, group)
		data, err = marshalDoc(doc)
		if err != nil {
			return nil, err
		}
	}
	return data, nil
}

// shrinkDoc 把某一组减半，返回被截断的组名；没有可截断的内容时返回空串。
func shrinkDoc(doc *Export) string {
	if n := len(doc.Logs.Tail); n > 0 {
		doc.Logs.Tail = doc.Logs.Tail[:n/2]
		doc.Logs.TailLines = len(doc.Logs.Tail)
		return "logs"
	}
	if n := len(doc.Plans.Terminal); n > 0 {
		doc.Plans.Terminal = doc.Plans.Terminal[:n/2]
		return "plans"
	}
	if n := len(doc.Errors.Top); n > 1 {
		doc.Errors.Top = doc.Errors.Top[:n/2]
		return "errors"
	}
	if n := len(doc.Adapters.Items); n > 0 {
		doc.Adapters.Items = doc.Adapters.Items[:n/2]
		return "adapters"
	}
	return ""
}

// recordTruncation 记录（或更新）某一组的截断结果：组名 + 保留字节数 + 保留条数。
func recordTruncation(doc *Export, group string) {
	size := groupProjection(doc, group)
	for i := range doc.Truncations {
		if doc.Truncations[i].Group == group {
			doc.Truncations[i].KeptBytes = size.bytes
			doc.Truncations[i].KeptItems = size.items
			return
		}
	}
	doc.Truncations = append(doc.Truncations, Truncation{
		Group:     group,
		KeptBytes: size.bytes,
		KeptItems: size.items,
	})
}

type projection struct {
	bytes int
	items int
}

// groupProjection 统计某一组在**截断之后**的序列化字节数与条目数。
func groupProjection(doc *Export, group string) projection {
	var value any
	items := 0
	switch group {
	case "logs":
		value, items = doc.Logs, len(doc.Logs.Tail)
	case "plans":
		value, items = doc.Plans, len(doc.Plans.Terminal)
	case "errors":
		value, items = doc.Errors, len(doc.Errors.Top)
	case "adapters":
		value, items = doc.Adapters, len(doc.Adapters.Items)
	default:
		return projection{}
	}
	data, err := json.Marshal(value)
	if err != nil {
		return projection{items: items}
	}
	return projection{bytes: len(data), items: items}
}

// marshalDoc 编码为缩进 JSON，并**关闭 HTML 转义**：
// 否则 <数据目录> 会变成 \u003c数据目录\u003e，人工核对占位符时要先解码。
func marshalDoc(doc *Export) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(doc); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// exportFileName 生成 diagnostics-<版本>-<YYYYMMDD-HHMMSS>.json（[09 §3.5]）。
func exportFileName(version string, now time.Time) string {
	segment := strings.TrimSpace(version)
	if segment == "" {
		segment = "unknown"
	}
	segment = strings.Map(func(r rune) rune {
		if r < 0x20 || strings.ContainsRune("<>:\"/\\|?*", r) {
			return '_'
		}
		return r
	}, segment)
	return fmt.Sprintf("diagnostics-%s-%s.json", segment, now.Format("20060102-150405"))
}

// writeExport 先写 .tmp 再 rename；任何一步失败都清理 .tmp（[ADR-006] D8）。
func writeExport(dir, name string, data []byte) (int64, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	final := filepath.Join(dir, name)
	tmp := final + ".tmp"

	file, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return 0, err
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		_ = os.Remove(tmp)
		return 0, err
	}
	if err := file.Close(); err != nil {
		_ = os.Remove(tmp)
		return 0, err
	}
	if err := os.Rename(tmp, final); err != nil {
		// 同一秒内再导一次会撞同名：覆盖它，文件名格式保持固定（[09 §3.5]）。
		if removeErr := os.Remove(final); removeErr == nil {
			if retryErr := os.Rename(tmp, final); retryErr == nil {
				return statSize(final)
			}
		}
		_ = os.Remove(tmp)
		return 0, err
	}
	return statSize(final)
}

func statSize(path string) (int64, error) {
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	return info.Size(), nil
}
