// Package wechat 是微信视频号捕获的**跨进程协议与共享资产**（[06]、[04 §5]）。
//
// 本包只放两类东西，**不含业务逻辑**：
//   - 协议类型与常量：父进程与 `liudi-capture` 子进程共用同一份 JSON 形状
//     （[04 §5.2] 方法、[04 §5.3] 事件、[04 §5.5] 错误码、[04 §5.6] 消息格式、
//     [04 §5.7] download 往返）；
//   - bridge 资产：//go:embed 的参考实现 JS（[06 §4.3]、[ADR-005] 决策 2）。
//
// **JSON tag 就是契约**：字段名与 [04 §5] 逐字一致，改一个都要先改文档。
package wechat

import (
	"encoding/json"
	"time"
)

// 父 → 子方法（[04 §5.2]）：父 → 子**只有**这五个。
const (
	MethodStart = "start"
	MethodStop  = "stop"
	MethodState = "state"
	// MethodSetUpstream 热替换上游，**只影响替换之后新建的连接**（[04 §5.2]）。
	// 只有重新接管流程会调用它（[06 §7.6.4]），子进程**不碰系统代理**。
	MethodSetUpstream = "set_upstream"
	MethodShutdown    = "shutdown"
)

// MethodDownloadRequest 是子 → 父**唯一**的请求方法（[04 §5.7]）；
// 其余子 → 父消息都是不带 id 的单向事件（[04 §5.3]）。
const MethodDownloadRequest = "downloadRequest"

// 事件名（[04 §5.3]）。单向，不带 id，父进程不回执。
const (
	EventReady      = "ready"
	EventState      = "state"
	EventCandidate  = "candidate"
	EventFeed       = "feed"
	EventDiagnostic = "diagnostic"
	EventFatal      = "fatal"
)

// 协议错误码（[04 §5.5] 是本表的**唯一登记处**）。`ok:false` 的 `error.code` 与
// `fatal` 事件的 `code` 都取这里的值；与 [05 §7] 的下载错误码是**两套**，不得混用。
const (
	CodeCertInvalid          = "capture_cert_invalid"
	CodeCertInstallFailed    = "capture_cert_install_failed"
	CodeListenFailed         = "capture_listen_failed"
	CodeUpstreamUnresolvable = "capture_upstream_unresolvable"
	CodeBadRequest           = "capture_bad_request"
	CodeSessionMismatch      = "capture_session_mismatch"
	CodePayloadTooLarge      = "capture_payload_too_large"
	CodeInternalError        = "capture_internal_error"
	CodeCandidateUnavailable = "capture_candidate_unavailable"
	CodePlanRejected         = "capture_plan_rejected"
	CodeDownloadTimeout      = "capture_download_timeout"
	CodeSpawnFailed          = "capture_spawn_failed"
)

// `diagnostic.reason` 的全集（[04 §5.3]）。**新增取值必须先改文档**，此处不另造。
const (
	DiagInternalAPIObserved       = "internal_api_observed"
	DiagOriginalIssuerReady       = "original_issuer_ready"
	DiagOriginalIssuerFailed      = "original_issuer_failed"
	DiagOriginalPageSessionReady  = "original_page_session_ready"
	DiagOriginalPageSessionFailed = "original_page_session_failed"
	DiagOriginalRefreshReady      = "original_refresh_ready"
	DiagOriginalRefreshFailed     = "original_refresh_failed"
	DiagCurrentVideoAmbiguous     = "current_video_ambiguous"
	DiagMissingObjectID           = "missing_object_id"
)

// `phase` 的六个取值（[04 §3.3.6]）：与 `state.result.phase` 是**同一套**，
// 因此也适用于桌面视图 `capture.State.phase`。
const (
	PhaseStopped       = "stopped"
	PhaseStarting      = "starting"
	PhaseWaitingWechat = "waiting_wechat"
	PhaseCapturing     = "capturing"
	PhaseStopping      = "stopping"
	PhaseFailed        = "failed"
)

// `delivery` 的两个取值（[04 §5.7]）。按**实际**结果给：Eagle 不可用或导入失败
// 即 `local`，不得先承诺 `eagle`。
const (
	DeliveryLocal = "local"
	DeliveryEagle = "eagle"
)

// 协议与代理的上限（[04 §5.6]、[04 §2.1]、[04 §5.7]、[06 §9]）。
const (
	// MaxLineBytes 是单行 JSON 的上限 **1 MiB**。超限即 CodePayloadTooLarge，
	// **不截断、不拼接**（[04 §5.6]）。
	MaxLineBytes = 1 << 20
	// MaxBridgeBodyBytes 是 bridge 上报请求体的上限 **256 KB**（[06 §4.1] 的
	// 「长度上限」行；超限拒绝，不截断）。
	MaxBridgeBodyBytes = 256 << 10
	// DownloadAckTimeout 是子进程等 downloadRequest 回执的上限 **10 s**（[04 §5.7]；
	// 真机校核项登记为 [04 §7] 的 I9）。
	DownloadAckTimeout = 10 * time.Second
	// MaxProxyConnections 是捕获代理的连接上限 **128**（[06 §9]：参考实现 32 个槽
	// 会在首个媒体 CDN 请求前耗尽，实测教训，**不得调低**）。
	MaxProxyConnections = 128
)

// Request 是任一方向的请求信封（[04 §5.6]）：
//
//	{"id":<int>,"method":"<方法名>","params":{…}}
//
// `id` 由**发起方**分配、单调递增，接收方原样回填；父 → 子与子 → 父是两个
// 互不干扰的 id 空间。
type Request struct {
	ID     int             `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Response 是请求的应答（[04 §5.6]）：成功带 `result`，失败带 `error`。
type Response struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *ProtoError     `json:"error,omitempty"`
}

// Event 是单向事件信封（[04 §5.6]）：`{"event":"<事件名>","data":{…}}`，**不带** id。
type Event struct {
	Event string          `json:"event"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// ProtoError 是协议错误体（[04 §5.5]、[04 §5.6]）。`message` 必须可直接展示，
// **不得**含路径、URL 或秘密（G2、G3）。
type ProtoError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// StartParams 是 `start` 的 params（[04 §5.2]）。
//
// 主机清单**来自适配器**（[14 §5.7] 的 `capture.tlsHosts` / `capture.bypassHosts`）：
// A-102 禁止在捕获代码里写死域名。端口、证书目录与父 PID 只经 [04 §5.1] 的启动
// 参数传递，**不进** params。
type StartParams struct {
	// TLSHosts 是需终止 TLS 注入 bridge 的主机（支持 `*.` 通配）。
	TLSHosts []string `json:"tlsHosts"`
	// BypassHosts 是既不终止 TLS、也写入系统代理绕过列表的主机（B-704）。
	BypassHosts []string `json:"bypassHosts"`
	// Upstream 是主进程解析好的上游代理地址；空串表示直连。子进程**不再自行解析**，
	// 避免父子对上游判断不一致（[06 §7.5] 第 2 步）。
	Upstream string `json:"upstream"`
}

// StartResult 是 `start` 的 result，也是 `ready` 事件的 data（[04 §5.2]、[04 §5.3]）。
type StartResult struct {
	ListenAddr      string `json:"listenAddr"`
	CertFingerprint string `json:"certFingerprint"`
}

// SetUpstreamParams 是 `set_upstream` 的 params（[04 §5.2]）。
//
// 上游由主进程按 [06 §7.1] 解析后传进来（子进程**不再自行解析**，避免父子判断不一致）；
// 空串表示直连，PAC 指向直连时也传空串——**不得**把 PAC URL 传进来（[06 §7.5]）。
type SetUpstreamParams struct {
	Upstream string `json:"upstream"`
}

// ProxyStats 是代理侧计数（[04 §3.3.6.1]，[06 §7.6.3]）。
//
// 十项**全部是整数计数**：不含主机名、地址、URL、路径与秘密。它是代理层可观测性的
// **唯一**出口——子进程 stderr 只写日志、父进程不解析（[04 §5.6] 的 E3 口径）。
// 字段名与 [04 §3.3.6.1] 逐字一致，改一个都要先改文档。
type ProxyStats struct {
	// ConnectionsHandled 是已处理的代理请求数。
	ConnectionsHandled int `json:"connectionsHandled"`
	// ActiveConnections 是当前活动连接数。
	ActiveConnections int `json:"activeConnections"`
	// PeakConnections 是峰值连接数。
	PeakConnections int `json:"peakConnections"`
	// RejectedConnections 是因为超过连接上限被拒的连接数。
	RejectedConnections int `json:"rejectedConnections"`
	// TLSIntercepted 是成功终止 TLS 并解析出请求的次数。
	TLSIntercepted int `json:"tlsIntercepted"`
	// TLSFailed 是终止 TLS 握手失败的次数。
	TLSFailed int `json:"tlsFailed"`
	// BridgeServed 是 `bridge.js` 投递次数（403 会话不匹配不计）。
	BridgeServed int `json:"bridgeServed"`
	// HTMLInjected 是已注入 bridge 的 HTML 响应数。
	HTMLInjected int `json:"htmlInjected"`
	// ScriptsInstrumented 是已插桩的 JS 响应数。
	ScriptsInstrumented int `json:"scriptsInstrumented"`
	// UpstreamFailures 是上游或隧道建立失败次数。
	UpstreamFailures int `json:"upstreamFailures"`
}

// StateResult 是 `state` 的 result，也是 `state` 事件的 data（[04 §5.2]、[04 §5.3]）。
//
// 它与桌面视图 [internal/capture.State] 的字段来自同一份定义（[04 §3.3.6]）；
// 这里少掉的 `activeTitle` / `certInstalled` / `proxyApplied` / `browserModeNotice`
// 由父进程自己掌握（证书状态、代理归属、浏览器下载模式都在主进程侧）。
type StateResult struct {
	Phase            string      `json:"phase"`
	CandidateCount   int         `json:"candidateCount"`
	ObservationCount int         `json:"observationCount"`
	ActiveObjectID   *string     `json:"activeObjectId"`
	LastError        *ProtoError `json:"lastError"`
	// ProxyStats 是代理侧十项计数（[04 §3.3.6.1]）；未运行时全 0。
	ProxyStats ProxyStats `json:"proxyStats"`
}

// Candidate 是父进程内存里的候选项（`candidate` 事件的 data，[04 §5.3]）。
//
// **它含秘密**（[Candidate.Media] 里的媒体地址、`decodeKey`、`encfilekey`、`token`）：
// 父进程**不得落盘**（B-721、B-722），对外只暴露 [internal/capture.CandidateView]。
// 为避免误用 `%v` 打进日志，String 返回固定占位串。
type Candidate struct {
	ObjectID   string    `json:"objectId"`
	NonceID    string    `json:"nonceId,omitempty"`
	Title      string    `json:"title"`
	Author     string    `json:"author"`
	AuthorID   string    `json:"authorId"`
	CreatedAt  int64     `json:"createdAt,omitempty"`
	DurationMs int64     `json:"durationMs"`
	Variants   []Variant `json:"variants"`
	// Media 是**内存媒体信息**：媒体地址、解密键与请求头只经这条通道传递，
	// 永不进协议的其他字段、日志或诊断（B-721、B-722）。
	Media []MediaSecret `json:"media,omitempty"`
}

// String 遮蔽全部秘密：Candidate 含媒体地址与解密键，**不得**被 `%v` 打进日志
// （[03 §6]、B-722）。要排查候选数、绑定等事实请用 [internal/capture.CandidateView]。
func (Candidate) String() string { return "wechat.Candidate{已遮蔽}" }

// Variant 是**桌面侧 / 事件侧**的画质档位（字段与 [04 §3.3.7] 的 Variant 一一对应）。
//
// `ID` 是提交时的 `variantId`：bridge 与桌面两侧必须**逐字一致**（[06 §4.1]），
// 否则主进程查不到档位。`DurationMs` 是 [04 §3.3.7] 之外的附加声明（与候选时长
// 同源，供父进程建计划时使用），不进桌面视图。
type Variant struct {
	ID string `json:"id"`
	// QualityLabel 是可读档位标签，**必须如实**（B-714、B-723）。
	QualityLabel string `json:"qualityLabel"`
	// Width / Height 是声明分辨率，不是验真结果。
	Width  int `json:"width"`
	Height int `json:"height"`
	// FileSize 是声明字节数。
	FileSize int64 `json:"fileSize"`
	// Format 是 `spec[].fileFormat` 的原样字符串（[06 §6.6]）。
	Format string `json:"format"`
	// DeliverySpec 是明确档的 `X-snsvideoflag` 值；原画候选为空串。
	DeliverySpec string `json:"deliverySpec"`
	// IsOriginal 为真表示走原画路径；**默认 false**，feature-gate 关闭时恒为 false
	// （[06 §6.7]）。
	IsOriginal bool `json:"isOriginal"`
	// Bitrate 是声明码率（b/s），未知为 0。
	Bitrate int64 `json:"bitrate"`
	// Encrypted 表示需要前缀解密（`decodeKey` 非 0，[06 §8.1]）。
	Encrypted bool `json:"encrypted"`
	// DurationMs 是声明的时长（毫秒）；0 表示未知。
	DurationMs int64 `json:"durationMs,omitempty"`
}

// Bridge 投影成 **bridge 侧**视图（[06 §4.1] 的「bridge 侧候选视图的字段」）。
//
// 两套字段名刻意不同：bridge 只认 `quality`，桌面侧才叫 `qualityLabel`。
// 顺序由调用方保证（见 [BridgeCandidate]）。
func (v Variant) Bridge() BridgeVariant {
	return BridgeVariant{
		ID:           v.ID,
		Quality:      v.QualityLabel,
		IsOriginal:   v.IsOriginal,
		DeliverySpec: v.DeliverySpec,
		Width:        v.Width,
		Height:       v.Height,
		FileSize:     v.FileSize,
	}
}

// BridgeVariant 是 bridge 资产认识的档位形状（[06 §4.1]）。
//
// `Quality` 对应 `variants[].quality`（**不是** `qualityLabel`）：缺失时 bridge 的
// 菜单项显示「自动质量」，而且**不会**报错——这类缺陷只能靠两侧字段名一致避免。
// 同时它是「源文件升级」判定（[06 §4.1]）的输入，因此 `IsOriginal`、`DeliverySpec`、
// `Width`、`Height`、`FileSize` 都必须给全。
type BridgeVariant struct {
	ID           string `json:"id"`
	Quality      string `json:"quality"`
	IsOriginal   bool   `json:"isOriginal"`
	DeliverySpec string `json:"deliverySpec"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	FileSize     int64  `json:"fileSize"`
}

// BridgeCandidate 是 `candidate` / `active` 应答里的候选形状（[06 §4.1] 的应答契约）。
//
// **顺序是语义的一部分**：bridge 的默认档选择取**第一个**匹配项（`deliverySpec` 非空
// 者优先，其次非原画），所以 `Variants` 必须按 [06 §6.2] 的偏好**降序**排列
// （有明确档, 非原画, 面积, 码率, 字节数）。桌面候选列表用同一顺序，界面默认档与
// 页内默认档才是同一个。
type BridgeCandidate struct {
	Variants []BridgeVariant `json:"variants"`
}

// MediaSecret 是**内存媒体信息**（`candidate` 事件的 `media[]`，[04 §5.3]、[06 §4.1]）。
//
// 字段形状与参考实现 bridge 上报的 `mediaItem` 一致（[06 §4.3] 的资产原样复用）。
// 这里承载的全部是**秘密**：媒体地址、`urlToken`、`decodeKey`、`encfilekey`、`token`。
// 它只允许存在于子进程与父进程的内存中（B-721、B-722），String 返回固定占位串。
type MediaSecret struct {
	URL string `json:"url,omitempty"`
	// URLToken 是地址上的短期令牌；也不能记录。
	URLToken string `json:"urlToken,omitempty"`
	// IssuedOriginalURLs 是页面为原画**重新签发**的完整地址（[06 §6.3]）：
	// 是唯一合法的原画来源，禁止合成（[06 §6.6] 的教训）。
	IssuedOriginalURLs []string `json:"issuedOriginalUrls,omitempty"`
	// DecodeKey 是 ISAAC64 种子（[06 §8.1]）：`0` 或空串表示明文，不解密。
	DecodeKey string `json:"decodeKey,omitempty"`
	// EncfileKey 是共用 CDN 路径下的身份凭证（[06 §5.3]、B-709）。
	EncfileKey string `json:"encfilekey,omitempty"`
	Token      string `json:"token,omitempty"`
	// Headers 是取字节时要带的会话头（B-722：只驻内存）。
	Headers map[string]string `json:"headers,omitempty"`
	// MediaType 是 bridge 上报的媒体类型数值（原样透传，不做解释）。
	MediaType int `json:"mediaType,omitempty"`
	// CoverURL 是封面地址；本轮**不展示**封面（[04 §3.3.7]），但它必须随内存信息
	// 保留——它是「当前视频」的强证据之一（[06 §5.1]）。
	CoverURL string `json:"coverUrl,omitempty"`
	// Specs 是 feed 的 `spec[]` 声明（[06 §6.6]）：档位与尺寸都从这里来。
	Specs []MediaSpec `json:"specs,omitempty"`
	// Width / Height / FileSize / DurationMs 是**该媒体项的声明值**（外层那组元数据）：
	// 「源文件升级」判定要逐媒体比对面积与声明大小（[06 §4.1]），
	// 因此它们不能只留在 [Variant] 里。
	Width      int   `json:"width,omitempty"`
	Height     int   `json:"height,omitempty"`
	FileSize   int64 `json:"fileSize,omitempty"`
	DurationMs int64 `json:"durationMs,omitempty"`
}

// String 遮蔽全部秘密（媒体地址、`urlToken`、`decodeKey`、`encfilekey`、`token`、
// 请求头、封面地址）。**任何**日志都不得出现这些值（[12 §4.3]、B-722）。
func (MediaSecret) String() string { return "wechat.MediaSecret{已遮蔽}" }

// MediaSpec 是 feed `spec[]` 的一项（[06 §6.6] 的样本：`fileFormat` / `width` /
// `height` / `durationMs`，另有码率）。`FileFormat` 是**任意字符串**，原样作为
// 档位标签的一部分（[06 §12] 的 W1：真实取值域未采样）。
type MediaSpec struct {
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	FileFormat string `json:"fileFormat,omitempty"`
	Bitrate    int64  `json:"bitrate,omitempty"`
}

// DownloadRequestParams 是子 → 父 `downloadRequest` 的 params（[04 §5.7]）。
//
// **只带两个 ID**：媒体地址、解密键与请求头一律不进协议（B-721、B-722）。
type DownloadRequestParams struct {
	ObjectID  string `json:"objectId"`
	VariantID string `json:"variantId"`
}

// PlanReceipt 是 `downloadRequest` 的成功回执（[04 §5.7]）。
//
// `Delivery` 只取 [DeliveryLocal] / [DeliveryEagle]，且按**实际**结果给。
// 它是建计划的回执，不带地址与解密信息，但 `Title` 来自页面，String 仍整体遮蔽。
type PlanReceipt struct {
	PlanID   string `json:"planId"`
	Status   string `json:"status"`
	Title    string `json:"title"`
	Delivery string `json:"delivery"`
}

// String 遮蔽计划内容（标题来自页面、状态属运行期事实）。
func (PlanReceipt) String() string { return "wechat.PlanReceipt{已遮蔽}" }

// FeedEvent 是 `feed` 事件的 data（[04 §5.3]）：当前绑定的上报。
//
// 绑定证据与冲突规则见 [06 §5]；`bound` 只表示**本进程**的绑定结论，
// 冲突时一律拒绝（B-707）。
type FeedEvent struct {
	ObjectID string `json:"objectId"`
	Version  int64  `json:"version"`
	Bound    bool   `json:"bound"`
	Reason   string `json:"reason"`
}

// DiagnosticEvent 是 `diagnostic` 事件的 data（[04 §5.3]）：只报计数，**无秘密**。
// `Reason` 必须是 [DiagInternalAPIObserved] 起的九值之一（全集固定，新增先改文档）。
type DiagnosticEvent struct {
	Reason string `json:"reason"`
	Count  int    `json:"count"`
}

// FatalEvent 是 `fatal` 事件的 data（[04 §5.3]）：不可恢复错误，随后进程退出。
type FatalEvent struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}
