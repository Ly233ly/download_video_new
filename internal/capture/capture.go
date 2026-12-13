// Package capture 是视频号捕获的**父侧协调者**（[06 §2]、[04 §5]）。
//
// 边界（[06 §1]）：启动/停止 `liudi-capture.exe`、代理设置与恢复的**唯一协调者**
// 角色（[06 §7.5]）、证书安装、候选视图与提交入口。**不负责**下载执行、数据库与
// Eagle——那些在 internal/service。
//
// 实现见 coordinator.go（状态机与启动时序）、pipe.go（子进程与管道）、
// session.go（会话内存）。本文件只保留**跨包契约**：类型、接口、常量与构造函数签名。
// 装配顺序、`ready` 等待、代理归属与崩溃恢复都按 [06 §7.5] 与 [04 §5.4] 落地。
package capture

import (
	"context"
	"errors"

	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// ErrNotImplemented 是**历史占位错误**：协调者已实现（见 [New]），本进程不再返回它。
//
// 保留导出只为不改变接缝签名（跨包契约不变）；新代码不要用它表达"未实现"，
// 装配期错误一律在装配层明确报出（[12 §3.3] 的不静默降级）。
var ErrNotImplemented = errors.New("视频号捕获协调者尚未实现")

// Options 是协调者的构造入参。
//
// **捕获域名只能来自适配器**（[14 §5.7] 的 `capture.tlsHosts` / `capture.bypassHosts`）：
// A-102 禁止在捕获代码里写死域名；声明缺失时按「无捕获域名」处理并报错，**不猜默认值**。
type Options struct {
	// CertDir 是证书目录（[06 §3]：%LOCALAPPDATA%\LiudiDownloader\certs，
	// 由 [internal/platform.CertsDir] 给出）。
	CertDir string
	// BinaryPath 是 `liudi-capture.exe` 的路径；缺失或不可执行返回
	// [wechat.CodeSpawnFailed]，且此时**代理未改**（spawn 发生在写代理之前）。
	BinaryPath string
	// TLSHosts 是需终止 TLS 并注入 bridge 的主机（来自适配器）。
	TLSHosts []string
	// BypassHosts 是既不终止 TLS、也写入系统代理绕过列表的主机（B-704，来自适配器）。
	BypassHosts []string
	// Upstream 解析本次捕获要用的上游代理地址（[06 §7.1] 的优先级）；返回空串表示直连。
	// 子进程**不再自行解析**（[06 §7.5] 第 2 步），因此解析与「不可解析则失败」都在装配层。
	//
	// 它是**函数**而不是固定字符串：用户的代理可能在程序运行期间改变，每次 `Start`
	// 都重新解析一次，父子两侧对「上游是什么」才只有一个当前答案。返回错误即
	// 「无法安全解析」，协调者据此在**写代理之前**中止（[06 §7.2]）。
	Upstream func() (string, error)

	// PlanCreator 是**唯一**的建计划入口：与桌面候选页、页内下载按钮共用同一个
	// `PlanCreateFromCandidate`（[04 §5.7] 的「创建逻辑」行）。它返回的回执原样
	// 交给子进程，`delivery` 按**实际**结果给（Eagle 不可用或导入失败即 local）。
	PlanCreator func(ctx context.Context, objectID, variantID string) (wechat.PlanReceipt, error)
	// StateSink 接收状态变化（对应 `captureState` 事件，[04 §4.1]）：实现负责
	// 推送 **完整** [State]（前端直接覆盖）。
	StateSink func(State)
	// CandidateSink 接收候选变化（对应 `captureCandidate` 事件，[04 §4.1]）：
	// 每登记或更新一条候选后推送**该条** [CandidateView]（前端追加或覆盖该条）。
	// 可为 nil——为 nil 时不推事件，界面只能靠 `CaptureCandidates()` 重取。
	CandidateSink func(CandidateView)
	// BrowserModeNotice 返回浏览器下载模式下的提示文案（B-226、[06 §1]）。
	// 可为 nil——为 nil 时 [State.BrowserModeNotice] 恒为 nil（不渲染提示条）。
	BrowserModeNotice func() string
}

// Coordinator 是父侧捕获协调者。
//
// 所有方法都必须在**已停止**状态下也安全可调（幂等）：界面会在 `stopped` 时
// 读状态与候选（[09 §3.2] 的主操作四态）。
type Coordinator interface {
	// State 返回当前状态视图（[04 §3.3.6]），不触发任何副作用。
	State() State
	// Start 启动捕获：写代理快照 → 校验上游 → spawn → 等 ready → 写代理 → 推状态
	// （[06 §7.5] 的顺序不可调换）。任何一步失败都**不得**留下半成品代理。
	Start(ctx context.Context) (State, error)
	// Stop 停止捕获并恢复代理（[06 §7.4]）。只恢复程序**仍拥有**的设置（B-719）。
	Stop(ctx context.Context) (State, error)
	// Candidates 返回候选视图列表（[04 §3.3.7]）：**不含** URL、封面、`decodeKey`、
	// `token`、`encfilekey`。顺序与页内默认档同源（[06 §6.2]）。
	Candidates() []CandidateView
	// CertStatus 读证书库现场状态（[04 §3.3.8]）；读取失败时返回未安装的零值，
	// 不返回错误——界面必须有东西可渲染（[09 §3.2] 的证书区）。
	CertStatus() CertStatus
	// CertInstall 触发安装（会弹 Windows 确认框，B-702）：用户取消时返回
	// [wechat.CodeCertInstallFailed] 对应的错误，保留原状。
	CertInstall() (CertStatus, error)
	// Reacquire 现场核对系统代理后**重新接管**流量（[04 §3.2]、[06 §7.6.4] 的七步）：
	// 已被其他软件改写时由用户点击「重新接管流量」触发，检测本身**不得**自动调用它。
	// 未运行时返回 [wechat.CodeBadRequest]，上游无法安全解析时返回
	// [wechat.CodeUpstreamUnresolvable] 且**不改系统代理**。
	Reacquire(ctx context.Context) (State, error)
	// ResolveCandidate 从**当前内存会话**取出建计划所需的资源（[04 §3.2]：
	// 地址与解密上下文不经前端）。`variantID` 为空串时按 [06 §6.2] 选默认档。
	// 候选或档位不存在/已过期返回 [wechat.CodeCandidateUnavailable]。
	ResolveCandidate(candidateID, variantID string) (CandidateSource, error)
	// Close 释放子进程与管道（不碰代理：代理归属由 [Coordinator.Stop] 收尾）。
	Close() error
}

// State 是视频号页的状态视图（[04 §3.3.6] 的 **14 个字段**，JSON 名逐字一致）。
//
// `phase` 的取值与 [wechat.StateResult.Phase] 是同一套（[wechat.PhaseStopped] 起六个）；
// `lastErrorMessage` 必须可直接展示且不含路径、URL 或秘密。
// 可空字段一律用指针：`null` 与空串是**两种事实**（[04 §3.3.6]：不得用空串冒充 null）。
type State struct {
	Phase            string  `json:"phase"`
	CandidateCount   int     `json:"candidateCount"`
	ObservationCount int     `json:"observationCount"`
	ActiveObjectID   *string `json:"activeObjectId"`
	ActiveTitle      *string `json:"activeTitle"`
	CertInstalled    bool    `json:"certInstalled"`
	CertFingerprint  *string `json:"certFingerprint"`
	// ProxyApplied 是**写入事实**：「本程序写过，且凭据仍归我们」。它是启动时的快照，
	// 不代表现场（现场看 [State.ProxyLost]）。
	ProxyApplied bool `json:"proxyApplied"`
	// ProxyLost 是**现场事实**：捕获运行期现读系统代理，发现已不是本程序写入的值
	// （[06 §7.6]）。仅当 [State.ProxyApplied] 为真**且**子进程运行时可能为 true；
	// 未运行时恒 false。
	ProxyLost bool `json:"proxyLost"`
	// ProxyNotice 是 [State.ProxyLost] 为真时后端给出的**固定文案**，界面**逐字**显示；
	// 否则为 null。文案不含地址、路径、URL 与秘密（[06 §7.6.1]）。
	ProxyNotice *string `json:"proxyNotice"`
	// ProxyStats 是代理侧十项计数（[04 §3.3.6.1]），与 `state.result.proxyStats`
	// 是**同一个类型**；未运行时十项全 0。
	ProxyStats        wechat.ProxyStats `json:"proxyStats"`
	LastErrorCode     *string           `json:"lastErrorCode"`
	LastErrorMessage  *string           `json:"lastErrorMessage"`
	BrowserModeNotice *string           `json:"browserModeNotice"`
}

// CandidateView 是桌面候选视图（[04 §3.3.7]）。
//
// **不含任何 URL（含封面）、`decodeKey`、`token`、`encfilekey`**：媒体地址与解密
// 上下文只驻内存（B-721、B-722），提交时只传 `candidateId` + `variantId`。
// 本轮封面**不展示**，前端用占位图。
//
// **ID 与 ObjectID 是同一个标识**（会话内唯一）：因此 `downloadRequest` 的
// `objectId`（[04 §5.7]）与绑定的 `candidateId`（[04 §3.2]）指向**同一候选**——
// 两侧都用它查同一份内存登记，不存在两套映射。
//
// `UpdatedAt` 在协议侧没有来源（`candidate` 事件只带 `createdAt`，[04 §5.3]）：
// 由协调者在登记/更新候选时赋值，界面只把它用于默认排序（[09 §3.2]）。
type CandidateView struct {
	ID           string        `json:"id"`
	ObjectID     string        `json:"objectId"`
	Title        string        `json:"title"`
	Author       string        `json:"author"`
	AuthorID     string        `json:"authorId"`
	DurationMs   int64         `json:"durationMs"`
	CreatedAt    string        `json:"createdAt"`
	UpdatedAt    string        `json:"updatedAt"`
	VariantCount int           `json:"variantCount"`
	Variants     []VariantView `json:"variants"`
}

// VariantView 是桌面侧的档位视图：字段与 [04 §3.3.7] 的 Variant **一一对应**。
//
// 与协议侧的 [wechat.Variant] 刻意分成两个类型：后者多一个 `durationMs`（事件侧
// 附带声明），而视图是**逐字契约**——不得多字段少字段。字段名两岸一致，
// 转换由协调者负责（桥接侧用 [wechat.Variant.Bridge]）。
type VariantView struct {
	// ID 是提交时的 `variantId`。
	ID string `json:"id"`
	// QualityLabel 必须如实：未经验证不得标为高清（B-714、B-723）。
	QualityLabel string `json:"qualityLabel"`
	// Width / Height 是声明分辨率，不是验真结果。
	Width  int `json:"width"`
	Height int `json:"height"`
	// FileSize 是声明字节数。
	FileSize int64 `json:"fileSize"`
	// Format 是 `spec[].fileFormat` 原样字符串。
	Format string `json:"format"`
	// DeliverySpec 是明确档的 `X-snsvideoflag` 值；原画候选为空串。
	DeliverySpec string `json:"deliverySpec"`
	// IsOriginal 表示走原画路径；默认 false，feature-gate 关闭时恒为 false（[06 §6.7]）。
	IsOriginal bool `json:"isOriginal"`
	// Bitrate 是声明码率（b/s），未知为 0。
	Bitrate int64 `json:"bitrate"`
	// Encrypted 表示需要前缀解密（[06 §8.1]）。
	Encrypted bool `json:"encrypted"`
}

// CertStatus 是证书视图（[04 §3.3.8]）。`fingerprint` / `notAfter` 可空用指针。
type CertStatus struct {
	Installed bool `json:"installed"`
	// Fingerprint 是根证书 DER 的 SHA-1（大写十六进制）；未安装为 null。
	Fingerprint *string `json:"fingerprint"`
	// Subject 是证书主体名（CN）。
	Subject string `json:"subject"`
	// NotAfter 是到期时间（RFC 3339）；未知为 null。
	NotAfter *string `json:"notAfter"`
	// NeedsUserConfirm 表示安装还需要用户亲自确认 Windows 警告（B-702、M2）。
	NeedsUserConfirm bool `json:"needsUserConfirm"`
}

// CandidateSource 是建计划所需的资源集合，**只在进程内传递、绝不序列化**。
//
// 它是 [Coordinator.ResolveCandidate] 的返回值，由 Service 用来建计划：媒体地址、
// 请求头与解密键都从这里取出，**不经前端、不进协议**（B-721、B-722）。
// 因此 String 返回固定占位串，避免 `%v` 把秘密打进日志。
type CandidateSource struct {
	// MediaURL 是本次要取的媒体地址（含签名参数）。
	MediaURL string
	// Headers 是取字节时要带的会话头。
	Headers map[string]string
	// DecodeKey 是 ISAAC64 种子（[06 §8.1]）；`0`/空串表示明文。
	DecodeKey string
	// DeclaredSize 是 feed 声明的字节数；0 表示未知（不得当成 0 字节）。
	DeclaredSize int64
	// SessionID 是捕获会话标识：候选只在本会话内有效（[06 §4.1] 的一次性 token）。
	SessionID string
	// Spec 是该档位的规格标识（`spec[].fileFormat` 或 `X-snsvideoflag`，取决于档位来源）。
	Spec string
	// ObjectID 是内容 ID（与 [CandidateView.ID] 同一个标识）。
	ObjectID string
	Title    string
	Author   string
	// DurationMs 是声明时长（毫秒）。
	DurationMs int64
	// VariantID 是实际选中的档位 ID（默认档已解析，不会是空串）。
	VariantID string
	// IsOriginal 表示该档位走原画路径；只有双验真通过的档位才为 true（[06 §6.7]）。
	IsOriginal bool
	// DeliverySpec 是明确档的 `X-snsvideoflag` 值；原画为空串。
	DeliverySpec string
	Width        int
	Height       int
	Format       string
	Bitrate      int64
	// Encrypted 表示需要前缀解密（[06 §8.1]）。
	Encrypted bool
	// AlternativeURLs 是**同一签名资产**的其他内存地址（[06 §8.2]）：与 MediaURL
	// 同级敏感，只在进程内交给下载层做有界重试，**不落盘、不进日志**（B-721、B-722）。
	AlternativeURLs []string
}

// String 遮蔽全部秘密（媒体地址、请求头、解密键、会话标识）。
func (CandidateSource) String() string { return "capture.CandidateSource{已遮蔽}" }

// New 构造协调者。
//
// 装配期就失败的三种情况（都返回明确错误，不猜默认值）：
//   - `CertDir` 为空；
//   - `TLSHosts` 为空——A-102 要求捕获域名只来自适配器声明（[14 §5.7]）；
//   - `PlanCreator` 为空——没有建计划入口时页内下载只能失败，不能等到用户点击才发现。
//
// 构造时还会读一次证书库现场（界面要能立刻渲染证书区，[09 §3.2]）。
func New(opts Options) (Coordinator, error) {
	return newCoordinator(opts)
}
