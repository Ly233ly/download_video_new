// Package diagnostics 是「导出诊断信息」的内容生产者（[09 §3.5]、[12 §4.6]、
// [ADR-006]）。
//
// 两条硬边界：
//   - **不得** import internal/service 或 internal/app（否则成环）：现场数据一律由
//     [Options] 的注入函数提供，本包只做「挑选 + 脱敏 + 序列化」；
//   - **不得**直接序列化带秘密或路径的既有结构（`PlanView` 的 `sourceUrl`、
//     `media.Toolset` 的绝对路径、调试采集条目、原始 `error`）——必须用专用投影
//     结构逐字段挑选（[12 §4.6.5]）。
//
// 本阶段只声明类型与接口，实现与投影结构（[12 §4.6.5] 点名的 `diagnostics.Export`）
// 留给后续 worker。
package diagnostics

import (
	"context"
	"time"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// CodeExportFailed 是导出失败的稳定码（[12 §3.4] 的绑定层错误码，**不可重试**）。
//
// 面向用户的固定文案是「导出失败，请确认导出目录可写后重试」；消息**不含路径、
// URL 或秘密**，也不附带原始错误（E2、E3）。
const CodeExportFailed = "diagnostics_export_failed"

// 适配器的核对状态：**内部投影取值**，不是 [04 §3.2] 的绑定契约。
//
// 判定规则以 [14] 为准、界面不另定阈值：「尚未核对」= 无 `updatedFor`；
// 「可能过期」= `updatedFor` 超出有效期（[09 §3.5] 的站点适配器卡片）。
const (
	AdapterReviewed   = "reviewed"
	AdapterUnreviewed = "unreviewed"
	AdapterMaybeStale = "maybe_stale"
)

// Options 是导出器的依赖与现场数据来源。
//
// 全部用**注入**而不是直接读 service/app：路径与工具状态在装配层已经知道，
// 由它注入既避免循环依赖（[12 §1.3]），也让测试不必碰真实目录。
// 四个路径函数为 nil 时回退到 [internal/platform] 的同名函数。
type Options struct {
	// Store 读库内计数与终态计划明细（[09 §3.5] 的 G 组）。缺它属装配错误。
	Store *store.DB
	// Version 是产品版本（A 组）。
	Version string
	// StartedAt 是进程启动时刻，用于 B 组的 uptime。
	StartedAt time.Time

	// Toolset 返回四项外部工具的名称 / 版本 / 是否就绪（[05 §5.1]、C 组）。
	// **不含 Path**：绝对路径不得进入界面与导出（[09 §3.5] 的「明确不显示」列）。
	Toolset func() ToolsetInfo
	// Adapters 返回站点适配器的核对状态（D 组）。
	Adapters func() []AdapterInfo
	// ProxyState 返回系统代理的模式与本次取字节的策略（E 组）：**不含代理地址与
	// PAC URL**（[12 §4.6.1]）。
	ProxyState func() ProxyInfo
	// EagleStatus 返回 Eagle 可用性与最近失败码（L 组）：**不含请求头与令牌**。
	EagleStatus func() EagleInfo
	// CaptureState 返回捕获与证书的现场视图（M 组，[04 §3.3.6]、[04 §3.3.8]）；
	// 未接入（返回 nil）时导出里显式写「未接入」，不是留空或写 0（[09 §3.5]）。
	CaptureState func() *capture.State

	// 以下四个路径函数给出四类目录，用于**占位替换**与体积统计
	// （[12 §4.6.2] 的六种占位符）；路径本身**不得**出现在导出内容里。
	// 为 nil 时回退到 internal/platform 的同名函数。
	DataDir         func() (string, error) // 回退 platform.DataDir
	LogDir          func() (string, error) // 回退 platform.LogDir
	DebugCaptureDir func() (string, error) // 回退 platform.DebugCaptureDir
	ExportsDir      func() (string, error) // 回退 platform.ExportsDir
}

// Exporter 是诊断导出器（[04 §3.2] 的两个绑定方法都落在它身上）。
type Exporter interface {
	// Export 生成**单个 UTF-8 JSON 文件**（[ADR-006] 决策 D1）：先写 `.tmp` 再 rename，
	// 失败清理 `.tmp`。同一时刻只允许一次导出，重复调用复用进行中的结果（单飞）。
	// 体积硬上限 2 MiB（2097152 字节），超限按分组顺序截断并写 `truncated`。
	// 失败返回稳定码 [CodeExportFailed]（[12 §3.4]，不可重试）。
	Export(ctx context.Context) (ExportResult, error)
	// OpenDir 打开导出目录。只按「进程是否成功启动」判成功（[09 §3.5]）。
	OpenDir() error
}

// ExportResult 是 `DiagnosticsExport` 的返回值（[04 §3.3.9]）。
//
// **绝不含绝对路径**：路径会泄露用户名，且 [03 §6] 禁止路径进入诊断导出；
// 用户要定位文件请用 [Exporter.OpenDir]。
type ExportResult struct {
	// FileName 是导出文件名（不含目录）。
	FileName string `json:"fileName"`
	// CreatedAt 是生成时间（RFC 3339）。
	CreatedAt string `json:"createdAt"`
	// Bytes 是文件字节数。
	Bytes int64 `json:"bytes"`
	// Truncated 表示导出内容因 2 MiB 硬上限被截断（[09 §3.5]：界面要呈现「已截断」）。
	Truncated bool `json:"truncated"`
	// Truncations 给出被截断的分组与各自保留的字节数；未截断时为**空数组**。
	Truncations []ExportTruncation `json:"truncations"`
}

// ExportTruncation 是绑定层返回的截断明细（[04 §3.3.9]）：组名 + 保留字节数。
//
// 与文件内的 [Truncation] 分开：文件里还要给「保留条数」，界面只需要组名与字节数
// （[09 §3.5] 的「截断明细」行）。两者同源，不会各说各话。
type ExportTruncation struct {
	Group string `json:"group"`
	Bytes int    `json:"bytes"`
}

// ToolsetInfo 是外部工具的四项投影（[09 §3.5] 的「媒体工具」卡片、C 组）。
type ToolsetInfo struct {
	Tools []ToolInfo
}

// ToolInfo 是单个工具的投影：名称、版本、是否就绪。**没有 Path 字段**——
// 投影结构里不存在的字段，就不会被序列化出去（[12 §4.6.5]）。
type ToolInfo struct {
	Name    string
	Version string
	Ready   bool
}

// AdapterInfo 是单个适配器的投影（D 组）。
type AdapterInfo struct {
	ID string
	// HostRuleCount 是主机规则数（不是主机清单本身）。
	HostRuleCount int
	// UpdatedFor 是最后按真实页面核对的时间（`YYYY-MM`）；空串表示从未核对。
	UpdatedFor string
	// ReviewStatus 取 [AdapterReviewed] / [AdapterUnreviewed] / [AdapterMaybeStale]。
	ReviewStatus string
	// Generic 表示是否通用适配器。
	Generic bool
}

// ProxyInfo 是系统代理的投影（E 组）。**不含代理地址、PAC URL 与认证信息**。
type ProxyInfo struct {
	// Mode 是当前的系统代理模式。
	Mode string
	// Enabled 表示系统代理是否启用。
	Enabled bool
	// FetchProxyMode 是本次取字节使用的代理模式枚举。
	FetchProxyMode string
	// FetchRedirectPolicy 是本次取字节使用的重定向策略枚举。
	FetchRedirectPolicy string
}

// EagleInfo 是 Eagle 的投影（L 组）：可用性、base URL 常量、最近导入失败码。
// **不含请求头与令牌**。
type EagleInfo struct {
	Available bool
	// BaseURL 是常量基址（不是现场探测到的地址）。
	BaseURL string
	// LastFailureCode 是最近一条导入失败码；无失败为空串。
	LastFailureCode string
}
