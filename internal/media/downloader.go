package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Ly233ly/download_video_new/internal/logging"
	"golang.org/x/net/publicsuffix"
)

// 计划阶段（`plans.phase`，[05 §2]）。只在 `running` 内推进，不改变 `status`。
const (
	// PhaseDownloading：正在取字节。
	PhaseDownloading = "downloading"
	// PhaseMerging：交付落盘。
	//
	// P1 没有 `streamcopy` 合并步骤，所以本包把它用在"把校验过的字节
	// 原子搬进「已完成」"这一刻（[05 §11]）——那正是"让它成为最终文件"的一步。
	// 真正的合并属阶段 3（P3）；P6 复用合并实现时也会复用这个常量。
	PhaseMerging = "merging"
	// PhaseValidating：正在用 FFprobe 校验。
	PhaseValidating = "validating"
)

// 本包的默认取值。**这里只放阶段 2 必需、且权威文档未定义的上限**；
// 已定义的取值一律由调用方传入或读取，不在这里复制：
//   - 重试上限 `retry_max` → [03 §2.4]（调度侧负责，本包不重试）
//   - 进度节流 `progress_throttle_ms` → [03 §2.4]（调用方经 [Options] 传入）
//   - 中转分片/单轨/单计划上限 → [03 §4.6]
const (
	// DefaultToolTimeout 是**单次**工具调用的默认上限。
	//
	// ⚠️ 这是本包自定的兜底值：**05 未定义媒体工具的超时**（[05 §5.2] 只要求
	// "每次调用有超时"），取值待阶段 3 用真实样本核定（[13 §7.4]）。
	// 取 10 分钟的理由：直链本身的时长由调用方 context 决定，
	// 而校验一个已落盘的文件不应比下载它更慢。
	DefaultToolTimeout = 10 * time.Minute

	// ToolWaitDelay 是"强杀之后等子进程回收"的上限（[05 §5.2] 的"等待回收"）。
	ToolWaitDelay = 10 * time.Second

	// DefaultOutputLimit 是工具 stdout/stderr 的默认捕获上限
	// （[05 §5.2]：输出有上限、超限截断）。
	DefaultOutputLimit = 256 * 1024

	// DefaultProgressInterval 是**进程内回调**的默认最小间隔。
	//
	// 与 [03 §2.4] 的 `progress_throttle_ms`（写库节流）是两件事：
	// 那个管"多久写一次数据库"，这个管"多久打扰一次调用方"。
	// 进程内回调比写库便宜，所以默认更密；调用方可用同一参数覆盖。
	DefaultProgressInterval = 100 * time.Millisecond

	// MaxUniqueNameAttempts 是同名冲突时生成唯一名的最大尝试次数。
	// 超过即报 `output_name_exhausted`（[05 §11]："冲突时生成唯一名，过多则报错"）。
	MaxUniqueNameAttempts = 100

	// MaxRedirects 是重定向跳数上限。
	//
	// 取值与 `net/http` 的默认上限一致；显式写出来是因为本包**自带**
	// 重定向策略（[sameHostRedirectOnly]），替换默认策略时容易连上限一起丢掉。
	MaxRedirects = 16

	// downloadChunkSize 是流式写入的分块大小。
	//
	// 必须**分块流式**而不能整文件读进内存：字节在写盘前只过一块缓冲区。
	downloadChunkSize = 256 * 1024

	// stagingName 是 P1 的临时产物名，位于 `临时\<plan_id>\`（[05 §11]）。
	// `main.bin` 在 [05 §11] 里指定给 P6 的单轨中转，P1 用 `direct.bin`
	// 以免两条路径在同一目录里撞名。
	stagingName = "direct.bin"
)

// Request 是一次下载的全部输入。
//
// **媒体 URL 与请求头只在内存：绝不落库、绝不进日志**（B-722/B-303）。
type Request struct {
	PlanID     string
	URL        string
	Headers    http.Header // 页面凭据，只用于本次请求
	OutputName string      // 已按 03 §4.4 清洗
	Container  string
	TempDir    string // ...\临时\<plan_id>\
	OutputDir  string // ...\已完成\
	TotalBytes int64  // 0 表示「长度未知」，不是「长度为零」

	// Kind 是调用方给的**路径提示**（[05 §3.1]、[03 §3.3] 的 `media_kind`）。
	//
	// **零值等于 `direct`**：这样阶段 2 已有的调用方与测试不用改动，
	// 而"没给提示"与"提示是直链"在 [05 §4.0] 第一步里本来就等价。
	// 它只是提示：真实形态由 [directHintMismatch] 在连上之后核实。
	Kind Kind

	// Tracks 是**分离的音视频轨**（[05 §4.6.2] 的 P3）。
	//
	// 长度 ≥ 2 即按 P3 处理：每条轨按 P1 取字节，再 `streamcopy` 合并成一条
	// （[05 §4.6] 的判定表把"输入形态"排在提示之前，所以这条判定不消耗降级机会）。
	// 此时 [Request.URL] 允许为空——地址在每条轨上。
	Tracks []Track

	// BrowserMode 表示这是 [05 §4.4] 的 P6 浏览器中转：字节由扩展分片上传、
	// 已经落在每条轨的 [Track.LocalPath]，本包**不发出任何网络请求**，
	// 只做合并（与 P3 共用）、FFprobe 校验与原子交付。
	//
	// 它必须排在 [Downloader.dispatch] 的判定最前面：P6 的单轨计划
	// 只有一条 [Track]（main），走普通分支会去找 [Request.URL] 下载。
	BrowserMode bool

	// QualityLabel 是创建计划时声明的画质档位（[03 §2.1] 的 `quality_label`）。
	//
	// 清单里选流**只看它**（[05 §5.3]："选择依据只来自创建入参"）；
	// 为空表示用户没指定，按"分辨率最高、并列取带宽最高"这条确定规则选。
	QualityLabel string

	// sniffDisabled 关闭"提示不成立就改路"的核实（**包内使用**）。
	//
	// 只有 P3 取单条轨时用得上：那时地址是另一条路径的**产物**，
	// 不是在替调用方的提示做验证，所以不该在轨道上再触发一次改路。
	sniffDisabled bool

	// Subtitles 表示这次要**顺带下一条旁挂字幕**（[05 §4.3]）。
	//
	// 由调用方从 `merge_mode = subtitles` 派生（[03 §3.3]）：本包不认识
	// "字幕模式"这个概念，它只认"要不要去找文本轨"这一个布尔量。
	// 来源只有清单内的文本轨与 P4 的解析结果——创建入参里没有任何字幕地址。
	Subtitles bool

	// Wechat 是视频号的一次下载上下文（[06 §8]）；nil 表示本次不是视频号。
	//
	// 它与 [Request.URL]、[Request.Headers] 同级敏感：解码键、档位声明与签名地址
	// **只在内存**（[03 §6]、B-722），本包不记录、不持久化任何一项。
	// 该类型自带 String()，全部字段都被遮蔽，`%v` 打不出秘密；
	// `json:"-"` 是第二道闸：任何序列化都不得把秘密写出去（B-722）。
	Wechat *WechatContext `json:"-"`

	// forceRange 让本次请求**从一开始**就带 `Range: bytes=0-`（**包内使用**）。
	//
	// 只服务 [06 §8.2] 第 1 行：首次 400 后对同一地址补一次 Range 重试。
	// 做成字段而不是新形参，是为了不给三条既有调用路径（P1、P3、416 回退）
	// 都加一个恒为 false 的参数。
	forceRange bool
}

// Track 是 P3 的一条分离轨道。
//
// 与 [Request] 一样：URL 与请求头**只在内存**（B-303）。
type Track struct {
	Kind       string // video / audio / subtitle（[03 §2.1.1] 的 stream_plan.kind）
	URL        string
	Headers    http.Header
	TotalBytes int64 // 0 = 未声明字节数（[04 §3.3.3] 的 bytes 可省略）

	// Container 是该轨声明的容器 / 扩展名（[03 §2.1.1] 的 `container`）。
	// 只用于**字幕轨**的旁挂命名（[05 §4.3]）；音视频轨的合并不看它。
	Container string

	// LocalPath 是 P6 已经落盘的轨道文件（[05 §4.4]，见 [UploadTrackPath]）。
	// 只在 [Request.BrowserMode] 下使用；非空时本包不下载这条轨。
	LocalPath string
}

// kind 返回本次执行的路径提示；零值按 direct 处理（见 [Request.Kind]）。
func (r Request) kind() Kind {
	if r.Kind == "" {
		return KindDirect
	}
	return r.Kind
}

// wantsDirectSniff 判断这次执行要不要在连上之后核实"提示是不是 direct"。
//
// 只有提示是 direct（或没给提示）时才核实：别的提示本来就该走别的路径
// （[05 §4.0] 第一步），而 P3 的每条轨是一次普通取字节，
// 不该在轨道上再触发一次改路。
func (r Request) wantsDirectSniff() bool {
	return !r.sniffDisabled && r.kind() == KindDirect
}

// Progress 是一次进度快照。
//
// **语义约定**（[05 §4.1]，调用方按此决定界面文案）：
//   - `Total > 0`：可以显示 `Downloaded / Total` 的百分比；
//   - `Total == 0`：长度未知，**不得**伪造百分比，改用阶段语义；
//   - `Phase` 离开 `downloading` 之后的两帧只是阶段标记，
//     它们原样重复最后一帧的字节数（便于单调性检查），不再表示新的下载量。
type Progress struct {
	Downloaded int64
	// Total 是**预期总字节**；0 = 未知，不是"长度为 0"。
	Total int64
	Phase string // downloading / merging / validating

	// TimeRatio 是**按时长口径**的完成比例（0..1）；0 表示"这次没有这个口径"。
	//
	// 存在的唯一理由：[05 §4.6.3] 规定 P2（清单）的进度以**媒体时长**为口径，
	// 而它的 `total_bytes` 通常是 `NULL`——不得用估算值填充，于是调用方
	// 拿 `Downloaded / Total` 算不出百分比。那种情况下改用这个值。
	//
	// 其余路径一律留 0：字节口径与时长口径**不得混算**（[05 §4.6.3]）。
	TimeRatio float64
}

// Result 是一次成功下载的产出。
type Result struct {
	FinalPath string
	Bytes     int64
	Probe     ProbeInfo // FFprobe 实测：容器、时长、各流编码与分辨率

	// Subtitles 是这次**一并交付**的旁挂字幕（[05 §4.3]），按选择顺序排列。
	//
	// 为空有两种情况，调用方不必区分：没开字幕模式，或这个来源根本没有文本轨。
	// 它在 [Result] 里而不在计划表里：交付的基名由主文件的最终名字派生，
	// 是**本次执行**的产物（[03 §2.1] 的表结构不为字幕改）。
	Subtitles []Subtitle
}

// PageHints 是站点适配器给页面解析（P4，[05 §4.2]）的两点提示。
//
// 为什么是**窄契约**而不是把适配器的类型搬进来：本包不依赖 `internal/adapter`
// （[01 §3] 的包划分、A-106：适配器只影响发现与解析）。引擎需要知道的只有
// 两件事，"声明数据长什么样、怎么按主机选出声明"都是适配层的知识。
//
// 两个方法都带页面地址：适配器要靠**主机名**才能选出声明（[14 §5.3]），
// 而页面是请求级的——把地址绑进实现体就得为每个页面造一个提示对象，
// 反而把"无状态的声明查询"变成有状态的东西。
type PageHints interface {
	// CanonicalPageURL 返回页面地址的规范形态（[14 §10] 的 M12）。
	// 没有可用的规范化规则时**必须原样返回入参**。
	CanonicalPageURL(pageURL string) string
	// TranslateResolveError 用适配器声明的 `errors` 翻译解析工具的原始输出
	// （一般是 stderr 原文）。未命中时返回 `ok == false`，调用方按
	// `page_resolve_failed` 处置（[05 §4.2] 的追加条款）。
	//
	// `raw` 是**敏感内容**：它可能整条带着媒体地址与签名参数（B-722 / [12 §3.3]
	// 的 E2/E3）。实现方只允许在内存里读它，不得写进日志、错误文本或任何
	// 持久化位置。
	TranslateResolveError(pageURL string, raw string) (code string, message string, ok bool)
}

// Options 是下载器的可调项；零值即合理默认（逐字段说明见下）。
type Options struct {
	// HTTPClient 用于出站取字节；nil 时用 [DefaultHTTPClient]。
	HTTPClient *http.Client
	// ToolRunner 执行 FFprobe；nil 时用 [ProcessRunner]。
	ToolRunner ToolRunner
	// PageHints 是站点适配器的页面解析提示（[05 §4.2]、[14 §5]）。
	// nil 表示未接线：页面地址不规范化、解析失败一律报 `page_resolve_failed`，
	// 与没有适配器的行为完全一致。
	PageHints PageHints
	// ProxyMode 是本次取字节走哪条代理路径的**观测值**（[17 §4.3] 的 `proxy_mode`）：
	// [ProxyModeSystem]（经系统代理）或 [ProxyModeDirect]（直连）。
	//
	// 引擎自己不知道系统代理配置，由装配层（`internal/app`）读一次 Windows 系统
	// 代理后注入（B-314）。零值按直连处理——没有注入就等于没有经系统代理这条
	// 路径（[17 §4.3] 的 R1：日志不允许空串/unknown）。
	ProxyMode string
	// ProxyURL 是系统代理地址（如 `http://127.0.0.1:7890`），供 **FFmpeg/FFprobe
	// 子进程**取网络输入时使用；空串表示直连。
	//
	// 为什么必须单独注入：[HTTPClient] 只覆盖本包自己发起的请求，而 P2 的清单
	// 与独立音频轨是 FFmpeg 自己读的——子进程不继承 Go 的 `transport.Proxy`，
	// 不显式传 `-http_proxy` 就会直连（[17 §4.3] 的 `proxy_mode=system` 也就
	// 只覆盖直链、名不副实）。本地文件输入不加这个参数，见 [Downloader.mergeTracks]。
	ProxyURL string
	// ToolTimeout 是单次工具调用的上限；0 时用 [DefaultToolTimeout]。
	ToolTimeout time.Duration
	// OutputLimit 是工具输出的捕获上限；0 时用 [DefaultOutputLimit]。
	OutputLimit int
	// ProgressInterval 是进度回调的最小间隔；0 时用 [DefaultProgressInterval]。
	ProgressInterval time.Duration
	// DisableRangeResume 关闭 `Range` 断点续传。
	//
	// **零值是"启用续传"**，所以关闭要用这个正向布尔（取反），
	// 而不是 `RangeResume bool`——后者读代码时极易把零值理解成"默认关闭"。
	DisableRangeResume bool
}

// DefaultHTTPClient 返回直链下载用的 HTTP 客户端。
//
// 刻意**不设 Client.Timeout**：直链可能持续几十分钟，固定超时会把大文件
// 误判为失败。超时与取消由调用方的 `context` 承担（[05 §10]、[12 §3.3] 的 E4）。
//
// 刻意**关闭透明解压**：`Content-Length` 是原始字节长度，
// 若传输层自动解压，落盘字节数就与它对不上，会让"断点续传的偏移"
// 与"长度自检"同时失去意义（[05 §4.1] 的两条要求都依赖这个长度）。
//
// 重定向策略见 [sameHostRedirectOnly]——**不能沿用 `net/http` 的默认策略**：
// 实测它按"主机名"判定（`shouldHeaderBeCopiedOnRedirect` 忽略端口），
// `127.0.0.1:8080 → 127.0.0.1:9090` 会被当成同主机，凭据原样带走。
func DefaultHTTPClient() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{DisableCompression: true},
		CheckRedirect: sameHostRedirectOnly,
	}
}

// errCrossOriginRedirect 是"重定向到不同来源、被 [sameHostRedirectOnly] 拒绝"的
// 哨兵错误（[17 §4.2.1]）。
//
// 为什么必须是哨兵：`net/http` 会把 CheckRedirect 返回的错误包进 `*url.Error`
// （文本含完整签名 URL），[scrubURLError] 必须能在洗掉 URL 之后仍用 `errors.Is`
// 认出它（[17 §4.2.2]）；用普通 `errors.New` 就只剩一句无法分类的文本，
// 上层只好落成可重试的 download_failed。文案固定，**不含 URL**（B-303 / [12 §3.3] 的 E3）。
var errCrossOriginRedirect = errors.New("重定向到不同来源，已中止以保护请求凭据")

// redirectDefaultPorts 是各 scheme 的默认端口。
//
// 只在 URL 没有显式端口时用到：否则 https://a.com → https://b.a.com:443
// 会被误判成"换了端口"，而它们其实是同一个端口。
var redirectDefaultPorts = map[string]string{
	"http":  "80",
	"https": "443",
}

// credentialHeaders 是主机名变化时必须从**即将发出的请求**里删掉的凭据头。
//
// net/http 自己会按"是否同域"剥一部分，但剥多少随标准库版本而变；
// 这里显式删掉，保证行为可测、不依赖标准库实现（ADR-007）。
// Referer / User-Agent 等非凭据头保留：它们不含会话秘密，
// 且部分 CDN 按它们判断"这是不是播放器请求"。
var credentialHeaders = []string{"Cookie", "Authorization", "Proxy-Authorization"}

// effectivePort 取 URL 的有效端口：显式端口优先，缺省时按 scheme 归一化。
func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	return redirectDefaultPorts[strings.ToLower(u.Scheme)]
}

// registrableDomain 取主机名的可注册域（eTLD+1），取不到时 ok 为假。
//
// 两种情况刻意**不给** eTLD+1，让调用方退回"主机名必须完全相同"的旧行为
// （ADR-007）：
//   - IP 字面量（含 IPv6）：它没有注册域可言，放宽会让 127.0.0.1 与
//     127.0.0.2、本机与内网地址互相放行；
//   - publicsuffix.EffectiveTLDPlusOne 报错（localhost 这类单标签主机、
//     空标签、带首尾点）：拿不到可注册域就没有"同一个注册域"这个事实。
func registrableDomain(host string) (string, bool) {
	if host == "" || net.ParseIP(host) != nil {
		return "", false
	}
	// publicsuffix 的表是全小写且不做大小写归一化，所以这里先降格。
	domain, err := publicsuffix.EffectiveTLDPlusOne(strings.ToLower(host))
	if err != nil || domain == "" {
		return "", false
	}
	return domain, true
}

// stripCredentialHeaders 从下一跳请求里删掉凭据头（[credentialHeaders]）。
func stripCredentialHeaders(header http.Header) {
	for _, name := range credentialHeaders {
		header.Del(name)
	}
}

// sameHostRedirectOnly 是取字节路径的重定向边界（[05 §4.1]、ADR-007）。
//
// 允许跟随的条件：**scheme 与初始请求相同** 且 **有效端口与初始请求相同** 且
// （**主机名完全相同**，或 **两边的可注册域 eTLD+1 相同且都不为空**）。
//
// 为什么不是"同源（scheme + host + port 全等）"：抖音直链的 CDN 会从
// v11-weba.douyinvod.com 302 到 v26-web.douyinvod.com，同源口径会把详情页 /
// 精选页下载整体判成 download_redirect_cross_origin（docs/17 的 K36）。
// 这两个主机同属 douyinvod.com 这个注册域，与"跳到别的站点"不是一回事；
// 页面凭据本来也不会转发给媒体 CDN（[scopedMediaHeaders] 只在媒体地址与页面
// 地址**同主机**时才带会话头），放宽到 eTLD+1 不涉及凭据泄漏。
//
// 为什么仍然要求 scheme 与端口相同：换 scheme 是降级（https → http），
// 换端口则可能是本机另一个服务（127.0.0.1:8080 → 127.0.0.1:9090），
// 两者都是"地址跳向了别处"，不是 CDN 的分片调度。
//
// 为什么一律相对**初始请求** via[0] 判断而不是上一跳：逐跳放宽会让
// a.com → b.a.com → c.other.com 这种多跳漂移一步步把边界推出去。
//
// 主机名不同（即使放行）时**必须**从即将发出的请求里删掉凭据头
// （[stripCredentialHeaders]）：放行的是"同一个注册域的另一个主机"，
// 会话秘密不该跟着走。
//
// 越界时**中止重定向并报错**，而不是"去掉凭据继续跟随"：后者会把"用户给的地址
// 其实指向别处"这件事藏起来，用户只看到下载失败；而它更可能是链接被改写或
// 链路被劫持，值得报错而不是静默降级。
//
// 越界分支返回**哨兵错误** [errCrossOriginRedirect] 而不是普通 errors.New：
// 上层要能在洗错之后仍用 errors.Is 认出它、映射成专用的不可重试码
// （[17 §4.2]）。文案固定且**不含 URL**（B-303 / [12 §3.3] 的 E3）。
func sameHostRedirectOnly(req *http.Request, via []*http.Request) error {
	if len(via) >= MaxRedirects {
		return errors.New("重定向次数过多")
	}
	origin := via[0].URL
	if !strings.EqualFold(req.URL.Scheme, origin.Scheme) ||
		effectivePort(req.URL) != effectivePort(origin) {
		return errCrossOriginRedirect
	}
	reqHost, originHost := req.URL.Hostname(), origin.Hostname()
	if strings.EqualFold(reqHost, originHost) {
		return nil
	}
	reqDomain, reqOK := registrableDomain(reqHost)
	originDomain, originOK := registrableDomain(originHost)
	if !reqOK || !originOK || reqDomain != originDomain {
		return errCrossOriginRedirect
	}
	stripCredentialHeaders(req.Header)
	return nil
}

// Downloader 执行 P1 直链下载。**必须用 [New] 构造**（依赖在构造期定死）。
//
// 同一个实例可被多个计划并发使用（`http.Client` 本身并发安全）；
// 但**同一个 `plan_id` 的执行体会被串行化**，见 [Downloader.Run]。
type Downloader struct {
	tools      *Toolset
	probePath  string
	ffmpegPath string
	// ytdlpPath 与 denoPath 是 [05 §4.2] 的页面解析工具：yt-dlp 负责解析，
	// Deno 是它解站点脚本挑战时需要的 JS 运行时。
	ytdlpPath string
	denoPath  string
	client    *http.Client
	runner    ToolRunner
	toolWait  time.Duration
	outLimit  int
	progress  time.Duration
	rangeOn   bool
	// proxyURL 是注入的系统代理地址（空 = 直连），只用于 FFmpeg/FFprobe
	// 的网络输入（见 [Options.ProxyURL]）。
	proxyURL string
	// pageHints 是站点适配器的页面解析提示；nil = 未接线（见 [Options.PageHints]）。
	pageHints PageHints
	// obs 是失败日志的固定观测字段（[17 §4.3]）：构造期就归一化，
	// 保证每条 event=download_failed 都带合法枚举（R1）。
	obs FailureObservability

	// plans 是每计划的串行锁，见 [Downloader.Run]。用 `sync.Map` 是因为
	// 它的 `LoadOrStore` 不会出现"先查后插"的窗口——那两个窗口之间
	// 恰好能让两个执行体同时进来，正是要防的情况。
	plans sync.Map // planID -> *sync.Mutex
}

// New 构造下载器。
//
// `tools` 允许为 nil——阶段 1 起"缺工具不阻塞启动"（[internal/media] 的 `Resolve`），
// 但 [Downloader.Run] 在需要 FFprobe 时会报错并**拒绝交付**：
// 缺工具不能成为绕开校验（[05 §1]）的理由。
func New(tools *Toolset, opts Options) (*Downloader, error) {
	if opts.ProgressInterval < 0 || opts.ToolTimeout < 0 || opts.OutputLimit < 0 {
		return nil, ErrorOf(CodeDownloadFailed, errors.New("下载器选项不能为负数"))
	}

	client := opts.HTTPClient
	if client == nil {
		client = DefaultHTTPClient()
	}
	runner := opts.ToolRunner
	if runner == nil {
		runner = ProcessRunner{}
	}
	toolTimeout := opts.ToolTimeout
	if toolTimeout <= 0 {
		toolTimeout = DefaultToolTimeout
	}
	outLimit := opts.OutputLimit
	if outLimit <= 0 {
		outLimit = DefaultOutputLimit
	}
	interval := opts.ProgressInterval
	if interval <= 0 {
		interval = DefaultProgressInterval
	}

	d := &Downloader{
		tools:     tools,
		client:    client,
		runner:    runner,
		toolWait:  toolTimeout,
		outLimit:  outLimit,
		progress:  interval,
		proxyURL:  strings.TrimSpace(opts.ProxyURL),
		pageHints: opts.PageHints,
		obs:       FailureObservability{ProxyMode: opts.ProxyMode}.normalized(),
		// 零值 = 启用续传（见 Options.DisableRangeResume 的说明）。
		rangeOn: !opts.DisableRangeResume,
	}
	if tools != nil {
		d.probePath = tools.FFprobe.Path
		d.ffmpegPath = tools.FFmpeg.Path
		d.ytdlpPath = tools.YtDlp.Path
		d.denoPath = tools.Deno.Path
	}
	return d, nil
}

// httpProxyOption 是 FFmpeg/FFprobe 的 HTTP 代理解析参数名。
//
// 它是**按输入生效**的协议选项（与 `-headers` 同理）：一次调用里有第二个
// `-i` 时，必须在那份输入前再写一次，否则那份输入仍直连。
const httpProxyOption = "-http_proxy"

// appendProxyForInput 在“网络输入”之前追加系统代理参数，返回新的参数切片。
//
// 只对 http(s) 输入追加：本地文件（P1 校验、P3 合并）不经过网络，加了只会
// 让 FFmpeg 把代理当成下一份输入的协议选项，语义混乱。`ProxyURL` 为空时
// 原样返回——无代理环境下的参数与改造前逐字节一致。
func (d *Downloader) appendProxyForInput(args []string, input string) []string {
	if d.proxyURL == "" || !isNetworkInput(input) {
		return args
	}
	return append(args, httpProxyOption, d.proxyURL)
}

// isNetworkInput 判断工具输入是不是 http(s) 网络地址。
func isNetworkInput(input string) bool {
	lower := strings.ToLower(strings.TrimSpace(input))
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

// Run 执行一次 P1 直链下载：取字节 → FFprobe 校验 → 原子交付。
//
// 返回的错误一定是带稳定错误码的错误（[*Error]，或站点适配器声明翻译出来的
// [*SiteError]；目录参数非法除外），其 `Error()` 是**可安全展示的中文消息**（[05 §7.4]）。
//
// 失败时的产物处置遵循"无法证明归属的文件永不删除"（[05 §1]）：
//   - `disk_full`、调用方取消、**校验不通过**：清理本次临时产物
//     （[05 §4.1]、[05 §10]；校验不通过的字节已证明是坏的，留着会被下次续传误用）；
//   - 其他失败（网络中断等）：**保留**已下载的分片供重试续传（[05 §4.1]）。
//     它的归属明确（`临时\<plan_id>\`），由启动恢复流程统一清理（[05 §9] 第 3 步）。
//
// **同一个 `plan_id` 会被串行化**：两次并发执行会同时往
// `临时\<plan_id>\direct.bin` 追加，拼出一个两边都不认识的坏文件——
// 而它**能通过结构校验**（容器头还在），于是坏文件被交付。这个后果太重，
// 不能只靠"上层会按信号量调度"的约定（[05 §1] 的并发约束在别的模块）。
// 调用方即使重复提交同一个计划，这里也只会顺序执行两次。
func (d *Downloader) Run(ctx context.Context, req Request, onProgress func(Progress)) (Result, error) {
	if req.PlanID != "" {
		lock := d.planLock(req.PlanID)
		lock.Lock()
		defer lock.Unlock()
	}

	// 关键操作记录耗时，阈值与字段格式复用 [internal/logging] 的既有实现
	// （[12 §4.4]），免得本包再造一套阈值。
	defer logging.Slow("download", "download_run", time.Now())()

	dirs, err := resolveDirs(req)
	if err != nil {
		return Result{}, err
	}

	// 只在创建前记一次"目录是否已存在"，用于结束后回收自己造出来的空目录（[05 §11]）。
	planDirExisted := dirExists(dirs.planDir)
	if mkErr := os.MkdirAll(dirs.planDir, 0o700); mkErr != nil {
		return Result{}, d.fail(req, CodeDownloadFailed, fmt.Errorf("创建任务临时目录失败: %w", mkErr))
	}

	// "结束后回收自己造出来的临时目录"（[05 §11]）分两半：失败时按
	// [cleanupAfterFailure] 的规则删/留，成功时整个目录都可以回收——
	// 交付完成后，P1 的残余分片、P2 的合并片、P3 的各轨文件、P6 的上传文件
	// 都不再有归属方，留着只会在下次计划时占满磁盘。
	defer func() {
		if err != nil {
			d.cleanupAfterFailure(req, dirs, err, planDirExisted)
			return
		}
		d.cleanupAfterSuccess(req, dirs)
	}()

	result, err := d.dispatch(ctx, req, dirs, onProgress)
	if err != nil {
		return Result{}, err
	}
	return result, nil
}

// dispatch 按**输入形态**选一条路径（[05 §4.0] 第一步 + [05 §4.6] 的判定表）。
//
// 判定顺序不是随意的：先看"是不是两条各自独立的轨道"（[Request.Tracks]），
// 再看提示。因为两条独立轨是**输入形态**，它比提示更硬——[05 §4.0] 明确
// 这条改判**不消耗**那次降级机会。
//
// 这里选出的只是**本次执行的路径**。真去连了之后发现提示不成立，
// 由各路径返回 [RouteMismatch]（P1 见 [directHintMismatch]，P2 见
// [Downloader.resolveManifest]），改不改路、能不能改由调用方按 [05 §4.0]
// 第二步决定——本包不替它降级。
func (d *Downloader) dispatch(
	ctx context.Context, req Request, dirs workDirs, onProgress func(Progress),
) (Result, error) {
	switch {
	case req.BrowserMode:
		// P6（[05 §4.4]）：字节已经在盘上，一条也不下载、不出站。
		// 必须在判定最前面：P6 的单轨计划只有一条 Track，走普通分支会去找 URL。
		return d.executeUploaded(ctx, req, dirs, onProgress)
	case len(req.Tracks) >= 2:
		return d.executeTracks(ctx, req, dirs, onProgress)
	case req.kind() == KindHLS || req.kind() == KindDASH:
		return d.executeManifest(ctx, req, dirs, onProgress)
	case req.kind() == KindPage:
		return d.executePage(ctx, req, dirs, onProgress)
	default:
		return d.execute(ctx, req, dirs, onProgress)
	}
}

// planLock 返回该计划的串行锁；同一 planID 永远拿到同一把。
//
// 锁**刻意不从表里删除**：`plan_id` 的数量以用户自己的计划数为界
// （[03 §2.1] 的计划是有终态的有限集合），一把 `sync.Mutex` 只有 8 字节，
// 而"删锁"必然引入"释放时另一个执行体正好在等这把锁"的窗口。
func (d *Downloader) planLock(planID string) *sync.Mutex {
	lock, _ := d.plans.LoadOrStore(planID, &sync.Mutex{})
	return lock.(*sync.Mutex)
}

// execute 是 [Downloader.Run] 的主体：拆出来是为了让上面的清理 defer 只盯一个 err。
//
// 阶段顺序刻意是 downloading → validating → merging，而不是 [05 §2] 列出的
// downloading → merging → validating：本包没有 `streamcopy`，硬凑顺序只会让
// 阶段的含义变成假话。这里 merging 表示"把**已校验**的字节原子搬进「已完成」"，
// 正好落在 [05 §6] 的"校验是交付的唯一门槛"之后——**校验没过就绝不会碰交付目录**。
func (d *Downloader) execute(
	ctx context.Context, req Request, dirs workDirs, onProgress func(Progress),
) (Result, error) {
	probe, err := d.acquire(ctx, req, dirs, onProgress)
	if err != nil {
		return Result{}, err
	}

	if ctxErr := ctx.Err(); ctxErr != nil {
		// 校验期间用户按了停止。此刻还**没有任何东西**落到「已完成」目录，
		// 直接按取消返回最干净：既不会交付（[05 §1]），
		// 也不会把 `canceled` 覆盖成完成（B-308）。
		return Result{}, d.fail(req, CodeDownloadFailed, ctxErr)
	}

	reportPhase(onProgress, PhaseMerging, probe.Size, req.TotalBytes)

	delivered, err := deliverFile(req.OutputDir, req.OutputName, dirs.staging, probe.Size)
	if err != nil {
		// 交付失败时**保留**临时文件：字节已校验通过，重试可直接复用。
		return Result{}, err
	}

	result := Result{FinalPath: delivered.Path, Bytes: delivered.Bytes, Probe: probe}
	d.attachSubtitles(req, dirs, &result)
	return result, nil
}

// acquire 拿到一个**已通过校验**的本地文件，返回它的实测信息。
func (d *Downloader) acquire(
	ctx context.Context, req Request, dirs workDirs, onProgress func(Progress),
) (ProbeInfo, error) {
	existing := existingBytes(dirs.staging)

	// 已有分片且长度正好等于预期总长：不重复取字节，直接校验。
	// 这条分支对应**续传的最后一跳**——上次在 `Content-Length` 恰好读满时被中断。
	// 它不构成"跳过校验"：下面仍旧走 [05 §6]。
	if existing > 0 && req.TotalBytes > 0 && existing == req.TotalBytes {
		slog.Info("临时分片已完整，跳过下载",
			"component", "download", "event", "resume_complete", "plan_id", req.PlanID)
		reportProgress(onProgress, Progress{
			Downloaded: existing, Total: req.TotalBytes, Phase: PhaseDownloading,
		})
	} else {
		// 每次尝试都以一帧零进度开场：调用方按进度写库（节流见 [03 §2.4] 的
		// `progress_throttle_ms`），不给它这一帧的话，上一轮尝试的旧值会一直挂着。
		reportProgress(onProgress, Progress{Total: req.TotalBytes, Phase: PhaseDownloading})
		if err := d.fetchBytes(ctx, req, dirs, existing, onProgress); err != nil {
			return ProbeInfo{}, err
		}
	}

	// 视频号的字节数前置校验（[06 §8.3]）：先比字节数，再花钱探测。
	if err := d.checkWechatBytes(req, dirs); err != nil {
		return ProbeInfo{}, err
	}

	probe, err := d.validate(ctx, req, dirs, onProgress)
	if err != nil {
		return ProbeInfo{}, err
	}
	return probe, nil
}

// fetchBytes 选“怎么取字节”：视频号走 [06 §8.2] 的有界重试，其余仍是 P1 主流程。
//
// 视频号的 400/403 需要“换 Range / 换同一资产的其他内存地址”才有意义，
// 而那段判定只属于视频号——放进 P1 会让别的站点也莫名其妙地重试同一地址。
func (d *Downloader) fetchBytes(
	ctx context.Context, req Request, dirs workDirs, existing int64, onProgress func(Progress),
) error {
	if req.Wechat != nil {
		return d.downloadWechat(ctx, req, dirs, existing, onProgress)
	}
	return d.downloadDirect(ctx, req, dirs, existing, onProgress)
}

// downloadDirect 是 [05 §4.1] 的 P1 主流程。
func (d *Downloader) downloadDirect(
	ctx context.Context, req Request, dirs workDirs, existing int64, onProgress func(Progress),
) error {
	// 只有"分片严格短于预期总长"才敢续传。分片比预期还长说明这次的预期值
	// 与生成分片时的那次不是同一个文件（远端换了内容），此时必须从头取。
	resumeAt := int64(0)
	if d.rangeOn && existing > 0 && (req.TotalBytes <= 0 || existing < req.TotalBytes) {
		resumeAt = existing
	}

	// 视频号的解密种子（[06 §8.1] 的 D1）：**发请求之前**解析，
	// 键非法就不必浪费一次取字节（那可是一条一次性签名地址）。
	seed, encrypted, keyErr := wechatSeed(req.Wechat)
	if keyErr != nil {
		return d.fail(req, CodeWechatKeyInvalid, keyErr)
	}

	resp, rangeSent, err := d.openMedia(ctx, req, resumeAt)
	if err != nil {
		// 码从错误链里取（跨源重定向 → 不可重试的专用码），缺省才是 download_failed
		// （[17 §4.2.3] 的第 4 条）。
		return d.fail(req, fetchErrorCode(err, CodeDownloadFailed), err)
	}
	defer func() { _ = resp.Body.Close() }()

	// total 是**本次结束后分片应有的总长**；0 表示未知（[05 §4.1] 的进度语义）。
	// 下面每个状态码分支都会显式赋值，这里的零值只是兜底。
	var total int64
	appendMode := false
	// rangeTotal 是 206 响应里 `Content-Range` 给出的**文件总长**（0 = 服务端没给）。
	// 截断判据优先用它：那是服务端对"整个文件"的声明，与 written 同口径。
	var rangeTotal int64

	switch resp.StatusCode {
	case http.StatusPartialContent:
		// 206：只有确实要了 Range 才接受，且必须从请求的偏移开始——
		// 偏移不符说明服务端给了另一段字节，追加会拼出一个坏文件。
		if !rangeSent {
			return d.fail(req, CodeDownloadFailed, errors.New("未请求分段却收到 206 响应"))
		}
		start, size, ok := parseContentRange(resp.Header.Get("Content-Range"))
		if !ok || start != resumeAt {
			return d.fail(req, CodeDownloadFailed, errors.New("206 响应的 Content-Range 与请求偏移不符"))
		}
		// 只有"接着上次的分片写"才是追加；`bytes=0-` 的 206 是整段内容，
		// 从头写与全量下载等价（新片场 CDN 就要求用这种请求换 206）。
		appendMode = resumeAt > 0
		rangeTotal = size
		switch {
		case size > 0:
			total = size
		case resp.ContentLength >= 0:
			total = resumeAt + resp.ContentLength
		default:
			total = req.TotalBytes
		}

	case http.StatusOK:
		// 200：全量。首次请求与服务端**不支持/忽略 Range** 都走这里，
		// 两种情况都从头写（[05 §4.1] 的"服务器不支持时从头下载"）。
		if resp.ContentLength >= 0 {
			total = resp.ContentLength
		} else {
			// 无 `Content-Length`：预期总长回到"未知"，进度只报阶段语义。
			total = 0
		}

	case http.StatusRequestedRangeNotSatisfiable:
		// 416：范围无效，回退全量（[05 §4.1]）。
		return d.restartFromScratch(ctx, req, dirs, onProgress,
			errors.New("服务端拒绝了请求的字节范围（416）"))

	default:
		// 排查 403 需要知道"请求的是页面还是 CDN 文件"：只记 host 与 path，
		// **不含 query**——直链常带一次性签名参数，写进日志违反 B-722。
		host, path := requestTarget(req.URL)
		slog.Warn("直链请求被拒绝",
			"component", "download", "event", "direct_rejected", "plan_id", req.PlanID,
			"status", resp.StatusCode, "target_host", host, "target_path", path)
		// 视频号的 400/403 按 [06 §8.2] 有界重试（补 Range / 换同一资产的其他内存地址）：
		// 这里只回报“这个地址被拒绝”，要不要再试由 [Downloader.downloadWechat] 决定。
		if req.Wechat != nil && (resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusForbidden) {
			return &wechatAddressRejected{status: resp.StatusCode}
		}
		return d.fail(req, CodeDownloadFailed, statusCause(resp.StatusCode))
	}

	if !appendMode {
		resumeAt = 0
	}

	// [05 §4.0] 第一步：调用方说"这是一条自足媒体地址"。真去连的时候，形态可能不是。
	//
	// 只在**磁盘上还没有字节**时核实（`existing == 0 && resumeAt == 0`）——这正是
	// §4.0 第二步那条"必须在尚未写入任何字节之前"的纪律。
	//
	// 为什么连上次剩下的分片也算数：那些字节说明**这条直链本来能下**，
	// 此时改路等于把已经下到的部分当成新路径的分片。宁可这次失败去走 §8 的重试，
	// 也不要在有进展的情况下换路。
	//
	// 返回 [*RouteMismatch] 时**不记失败日志**：它不是失败，是同一次执行内的
	// 改路信号（B-315：降级不增加 `attempt_count`）。改不改、能不能改由调用方按
	// §4.0 第二步决定，本包只如实报告观察到的形态。
	if existing == 0 && resumeAt == 0 && req.wantsDirectSniff() {
		if mismatch := directHintMismatch(resp); mismatch != nil {
			return mismatch
		}
	}

	// 打开临时文件：206 走追加，其余截断重写。
	flags := os.O_WRONLY | os.O_CREATE
	if appendMode {
		flags |= os.O_APPEND
	} else {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(dirs.staging, flags, 0o600)
	if err != nil {
		return d.fail(req, CodeDownloadFailed, fmt.Errorf("打开临时文件失败: %w", err))
	}

	body := io.Reader(resp.Body)
	if encrypted {
		// 流式解密器包在响应体外面（[06 §8.1] 的 D7）：按块读、按块 XOR、按块写，
		// 整文件不进内存；`resumeAt` 让它跳过已经落盘的密钥流字节（D8）。
		body = newWechatDecryptReader(resp.Body, seed, resumeAt)
	}
	written, copyErr := streamTo(body, file, resumeAt, total, d.progress, onProgress)
	closeErr := file.Close()
	if copyErr != nil {
		return d.mapWriteError(req, copyErr)
	}
	if closeErr != nil {
		return d.mapWriteError(req, fmt.Errorf("关闭临时文件失败: %w", closeErr))
	}

	// expected 是"写完之后分片**应有**的总长"——与 [streamTo] 返回的 written
	// **同口径**（written 含续传起点 resumeAt，不是本次读到的字节数）。
	//
	// 为什么必须换算：206 续传时 `Content-Length` 只是**本次分段**的长度。
	// 拿累计落盘长度去比它，判据恒为假（只有短读超过 resumeAt 字节才会被发现），
	// resumeAt 越大漏检窗口越大——残缺分片会直接进 [Downloader.validate]，
	// 而结构校验拦不住 moov 在前的残缺 MP4，于是残缺文件被标记为已完成。
	//
	// -1 表示本次响应**没给** `Content-Length`：此时不得凭长度判截断
	// （[05 §4.1]：长度未知时只能靠连接错误 / EOF）。
	expected := int64(-1)
	if resp.ContentLength >= 0 {
		if appendMode {
			// 追加：本次分段接在 resumeAt 之后，应有总长 = 续传起点 + 本次分段长度；
			// `Content-Range` 给了文件总长就优先用它（那是服务端对整个文件的声明）。
			expected = resumeAt + resp.ContentLength
			if rangeTotal > 0 {
				expected = rangeTotal
			}
		} else {
			// 非追加（200，或 `bytes=0-` 的 206）：resumeAt 已归零、从头写，
			// 累计长度与本次 `Content-Length` 本来就是同一个口径。
			expected = resp.ContentLength
		}
	}

	// 响应声明了长度、实际却读少了：说明连接被截断。
	// 此时**保留**分片——它就是下次续传的起点（[05 §4.1]）。
	//
	// 只在"读少了"时报错：`resp.Uncompressed` 为真表示传输层做过透明解压，
	// 那时 `Content-Length` 说的是压缩后长度，"读多了"是正常的。
	// 反向的要求（必须读满 `Content-Length`）不成立——服务端本来就允许发更少。
	if expected >= 0 && written < expected {
		// 视频号读短了就是“下载不完整”（[05 §6] 的 `wechat_incomplete`）：
		// 它与“字节数与 feed 声明不符”是两件事，分开记才知道该重试还是该换地址。
		code := CodeDownloadFailed
		if req.Wechat != nil {
			code = CodeWechatIncomplete
		}
		return d.fail(req, code,
			fmt.Errorf("响应体长度不足：应有 %d 字节，实得 %d 字节", expected, written))
	}

	slog.Info("直链下载完成",
		"component", "download", "event", "direct_downloaded",
		"plan_id", req.PlanID, "bytes", written)
	return nil
}

// restartFromScratch 是 416 的回退：丢掉已下载的分片，无条件全量重取
// （[05 §4.1] 的"416 范围无效时回退全量"）。
//
// **必须先删掉分片再重发**：只把 Range 去掉的话，磁盘上那段字节仍会被
// 后续逻辑当作续传起点。
func (d *Downloader) restartFromScratch(
	ctx context.Context, req Request, dirs workDirs, onProgress func(Progress), cause error,
) error {
	slog.Info("范围请求无效，回退全量下载",
		"component", "download", "event", "range_fallback_full",
		"plan_id", req.PlanID, "cause", cause.Error())

	removeOwnedFile(dirs.staging)

	fallback := req
	// 回退后预期长度回到"未知"：把上一轮的预期值留着会误导进度
	// （服务端可能连 `Content-Length` 都不给）。真正的值从新响应的头里取。
	fallback.TotalBytes = 0
	return d.downloadDirect(ctx, fallback, dirs, 0, onProgress)
}

// send 发一次可能带 Range 的请求。
//
// `forceRange` 为真时即使 `resumeAt == 0` 也发 `Range: bytes=0-`：这是
// [openMedia] 在"CDN 把无 Range 的请求当成非播放器请求"时的重试指纹。
//
// 请求头来自 [Request.Headers]（页面凭据）**只用于本次请求**；
// 本函数不记录、不返回、不持久化它们（B-303 / B-722）。
func (d *Downloader) send(ctx context.Context, req Request, resumeAt int64, forceRange bool) (*http.Response, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if err != nil {
		// 刻意不把 err 往上带：它的文本含完整 URL（[12 §3.3] 的 E3）。
		return nil, errors.New("构造下载请求失败")
	}
	for key, values := range req.Headers {
		for _, value := range values {
			httpReq.Header.Add(key, value)
		}
	}
	// 浏览器发媒体请求时**必定**带这两个头（Chrome 实测：`Accept: */*` 与
	// `Accept-Encoding: identity;q=1, *;q=0`）。部分 CDN 按它们判断"这是不是
	// 播放器"：缺了会得到与浏览器不同的响应（新片场直链 403 的排查项之一）。
	// 扩展给了同名头就不覆盖——它的值才是真实浏览器发过的那一次。
	if httpReq.Header.Get("Accept") == "" {
		httpReq.Header.Set("Accept", "*/*")
	}
	if httpReq.Header.Get("Accept-Encoding") == "" {
		httpReq.Header.Set("Accept-Encoding", "identity;q=1, *;q=0")
	}
	if resumeAt > 0 || forceRange {
		httpReq.Header.Set("Range", fmt.Sprintf("bytes=%d-", resumeAt))
	}

	resp, err := d.client.Do(httpReq)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		// `net/http` 的错误文本内嵌完整 URL（常含签名参数），
		// 因此这里只保留错误的**类型**，绝不带上原始文本（B-303）。
		return nil, fmt.Errorf("网络请求失败: %w", scrubURLError(err))
	}
	return resp, nil
}

// openMedia 发第一次媒体请求，并在"CDN 拒绝无 Range 的请求"时补一次带
// `Range: bytes=0-` 的重试。
//
// 实测（新片场 xpccdn，2026-10-17）：同一签名直链，裸请求、带 UA 与 Accept
// 的请求都 403，带上 `Range: bytes=0-` 立即 206。浏览器 `<video>` 元素总是带
// Range，所以 CDN 把"没有 Range"当成非播放器请求。这不是签名/时效问题——同一
// 时刻同一 URL 只换这一个请求头就能下。
//
// 返回的 `rangeSent` 表示这次响应是"发过 Range 的请求"换来的：206 分支要靠它
// 区分"我们确实请求了分段"与"服务端莫名其妙回了 206"。
func (d *Downloader) openMedia(
	ctx context.Context, req Request, resumeAt int64,
) (resp *http.Response, rangeSent bool, err error) {
	// `req.forceRange` 是 [06 §8.2] 第 1 行的“从一开始就带 Range”重试（**包内使用**）；
	// 已经带了 Range 却仍是 403 时**不再**重复一次同样的请求。
	resp, err = d.send(ctx, req, resumeAt, req.forceRange)
	if err != nil {
		return nil, false, err
	}
	if resp.StatusCode != http.StatusForbidden || resumeAt > 0 || req.forceRange {
		return resp, resumeAt > 0 || req.forceRange, nil
	}
	// 把 403 的响应体读完再关，避免占用连接（响应很小，加个上限防御）。
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()

	retry, retryErr := d.send(ctx, req, 0, true)
	if retryErr != nil {
		return nil, false, retryErr
	}
	slog.Info("补 Range 请求头重试直链",
		"component", "download", "event", "direct_range_retry",
		"plan_id", req.PlanID)
	return retry, true, nil
}

// requestTarget 取请求目标的 host 与 path，**不含 query**。
//
// 直链常带一次性签名参数（B-722 规定媒体 URL 不进日志），而排查 403 只需要
// 知道"请求的是页面地址还是 CDN 文件"，host + path 已足够。
func requestTarget(rawURL string) (string, string) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return "", ""
	}
	return parsed.Host, parsed.Path
}

// mapWriteError 把写入/关闭失败映射成错误码：磁盘满是**独立错误码**，
// 且不自动重试（[05 §4.1]）；其余算可重试的下载失败。
func (d *Downloader) mapWriteError(req Request, err error) error {
	if isDiskFull(err) {
		return d.fail(req, CodeDiskFull, err)
	}
	return d.fail(req, CodeDownloadFailed, err)
}

// validate 用 FFprobe 校验已落盘的临时文件（[05 §6]）。
//
// **本阶段只做结构校验**（有无可用流、所选轨道是否齐备）。时长容差阈值
// 必须在阶段 3 用真实样本测定（[05 §6.1] 的 `N1`），所以本阶段**不写死任何阈值**，
// 只保留 [Downloader.validateDuration] 接口与 `output_duration_mismatch` 码。
func (d *Downloader) validate(
	ctx context.Context, req Request, dirs workDirs, onProgress func(Progress),
) (ProbeInfo, error) {
	// 校验阶段的进度帧沿用最后一帧的字节数（见 [reportPhase]）。
	reportPhase(onProgress, PhaseValidating, existingBytes(dirs.staging), req.TotalBytes)

	info, err := d.probe(ctx, dirs.staging)
	if err != nil {
		return ProbeInfo{}, d.fail(req, CodeDownloadFailed, err)
	}

	// 到了这一步容器里已经有可解析的内容，但可能不是我们承诺交付的轨道组合。
	if info.StreamCount == 0 || (!info.HasVideo && !info.HasAudio) {
		return ProbeInfo{}, d.fail(req, CodeOutputNoStreams,
			errors.New("FFprobe 未在输出中找到任何音视频流"))
	}

	// P1 交付的是"用户所选的那一条流"。是否必须有视频/音频由**输出容器**决定：
	// 纯音频容器（m4a/mp3）要求音频流，其余要求视频流；
	// 视频容器里没有音轨不算失败（无声视频是合法媒体）。
	if wantsVideo(req.Container) && !info.HasVideo {
		return ProbeInfo{}, d.fail(req, CodeOutputNoVideo, errors.New("输出中没有视频流"))
	}
	if wantsAudio(req.Container) && !info.HasAudio {
		return ProbeInfo{}, d.fail(req, CodeOutputNoAudio, errors.New("输出中没有音频流"))
	}

	// 时长校验：接口已就位，阈值等 `N1`（[05 §6.1]）。
	if err := d.validateDuration(req, info); err != nil {
		return ProbeInfo{}, err
	}

	// 视频号的分辨率验真（[05 §6.2]、[06 §8.3]）：判据只来自**真实 FFprobe**，
	// 不符即在这里拦下——校验是交付的唯一门槛，所以文件不会进「已完成」。
	if err := d.checkWechatResolution(req, info); err != nil {
		return ProbeInfo{}, err
	}
	return info, nil
}

// validateDuration 是时长校验的**预留接口**（[05 §6.1]）。
//
// 现在恒返回 nil，且刻意**不在代码里写任何阈值**：`N1` 明确要求阈值在阶段 3
// 用真实样本测定、"不得凭猜测写死"。等 `N1` 落定后在这里用实测容差
// 对比预期时长，不符即返回 `output_duration_mismatch`。
//
// 参数已经够用（`req` 将来承载预期时长、`actual` 是 FFprobe 实测），
// 阶段 3 只需补一个来源与一次比较，不用改签名。
func (d *Downloader) validateDuration(_ Request, _ ProbeInfo) error { return nil }

// fail 记一条失败事件并返回带码错误。
//
// 观测字段来自构造期归一化过的 `d.obs`（[17 §4.3]），与 map 里的码一起落日志。
func (d *Downloader) fail(req Request, code Code, cause error) error {
	logFailure(code, req.PlanID, d.obs, cause)
	return ErrorOf(code, cause)
}

// reportProgress 安全地回调进度：`onProgress` 允许为 nil（调用方不关心进度时）。
func reportProgress(onProgress func(Progress), p Progress) {
	if onProgress != nil {
		onProgress(p)
	}
}

// reportPhase 报一帧纯阶段标记。
//
// 刻意**重复最后一帧的字节数**而不清零：`Downloaded` 对调用方是单调量
// （它直接写进 `plans.downloaded_bytes`），中途归零会让界面进度条倒退。
// 也刻意**不改写 Total**：总长只由服务端的响应决定，阶段推进不产生新的长度事实。
func reportPhase(onProgress func(Progress), phase string, downloaded, total int64) {
	reportProgress(onProgress, Progress{Downloaded: downloaded, Total: total, Phase: phase})
}
