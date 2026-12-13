// Package cert 是视频号捕获所需的**本机根证书**与系统证书库操作（[06 §3]）。
//
// 两种角色，两种能力：
//   - 子进程用 [Authority]：生成/装载根证书，按主机清单签发叶证书——证书装载在写代理
//     之前，失败必须中止捕获（[06 §3] 的「失败」行）；
//   - 父进程用 [Installer]：读写 `Cert:\CurrentUser\Root`，并**按指纹精确**移除。
//
// 本阶段只声明类型与接口，实现在后续 worker 落地。
package cert

import (
	"time"

	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// RootCommonName 是根证书的主体名（[06 §3] 的「名称」行：留底下载器 微信视频号本机捕获根证书）。
//
// 它只用于**生成**与**诊断展示**；移除证书必须按指纹精确匹配，不得按名匹配（[06 §3]）。
const RootCommonName = "留底下载器 微信视频号本机捕获根证书"

// RootKeyBits 是根证书的密钥长度（[06 §3]：RSA-2048 / SHA-256）。
const RootKeyBits = 2048

// 错误码别名。**唯一登记处是 [04 §5.5]**，这里只做别名，避免两处字面量漂移；
// 子进程返回 `ok:false` 时用这些值。
const (
	// CodeCertInvalid：证书或私钥损坏、指纹不符；不可重试，且此时**代理未改**。
	CodeCertInvalid = wechat.CodeCertInvalid
	// CodeCertInstallFailed：用户取消了 Windows 确认框或安装失败；可重试，
	// **不得**以任何方式绕过确认（B-702、[06 §3] 的「安装」行）。
	CodeCertInstallFailed = wechat.CodeCertInstallFailed
)

// Root 是根证书材料。`Fingerprint` 是**根证书 DER 的 SHA-1、大写十六进制**——
// 复用判定与移除定位都只认它（[06 §3] 的「复用」「移除」两行）。
type Root struct {
	// CertPEM / KeyPEM 是 PEM 编码的证书与私钥。私钥只允许当前用户读取（[06 §3]）。
	CertPEM []byte
	KeyPEM  []byte
	// Fingerprint 是 DER 的 SHA-1（大写十六进制），同时用于 [Installer.Remove]。
	Fingerprint string
	// Subject 是证书主体名（CN），供视图展示；不参与匹配。
	Subject string
	// NotAfter 是到期时间。
	NotAfter time.Time
}

// Leaf 是叶证书与私钥：`Hosts` 记录 SAN 覆盖的主机清单（[06 §3]：叶证书 SAN 覆盖
// §2.1 中需终止 TLS 的主机，即适配器声明的 `capture.tlsHosts`）。
type Leaf struct {
	CertPEM []byte
	KeyPEM  []byte
	Hosts   []string
}

// Authority 是**子进程侧**的证书能力。
//
// `dir` 是证书目录（[internal/platform.CertsDir] 给出布局）；`hosts` 只能来自
// 适配器声明（[14 §5.7]、A-102），不得在捕获代码里写死域名。
type Authority interface {
	// EnsureRoot 在 `dir` 下生成或装载根证书：已存在且可用时直接复用，
	// 不为每次捕获重新生成。
	EnsureRoot(dir string) (Root, error)
	// Load 只装载已存在的根证书；缺失或损坏返回 [CodeCertInvalid]。
	Load(dir string) (Root, error)
	// IssueLeaf 按主机清单签发叶证书，SAN 覆盖 `hosts`。
	IssueLeaf(root Root, hosts []string) (Leaf, error)
}

// Installer 是**父进程侧**的系统证书库能力。
//
// 只操作 `Cert:\CurrentUser\Root`（B-702）；安装必须由用户亲自确认 Windows 警告，
// 因此 [Installer.Install] 的返回值可能带 `NeedsUserConfirm`。
type Installer interface {
	// Status 读系统证书库：是否已安装且**指纹匹配**，并给出现在真正生效的那一份。
	Status(dir string) (Status, error)
	// Install 以 `certutil -user -addstore Root <root.cer>` 触发系统确认框（[06 §3]）；
	// 用户取消返回 [CodeCertInstallFailed]，保留原状。
	Install(dir string) (Status, error)
	// Remove 按**指纹精确**定位后删除，绝不触碰其他证书（[06 §3] 的「移除」行）。
	Remove(fingerprint string) error
}

// Status 是证书库的现场状态，供 [internal/capture.CertStatus]（[04 §3.3.8]）投影。
//
// 与视图类型刻意分开：这里用 `time.Time`，视图里是 RFC 3339 字符串。
type Status struct {
	Installed bool
	// Fingerprint 是已安装根证书的 SHA-1（大写十六进制）；未安装为空串。
	Fingerprint string
	// Subject 是证书主体名（CN）。
	Subject string
	// NotAfter 为 nil 表示未安装（或读取不到到期时间）。
	NotAfter *time.Time
	// NeedsUserConfirm 表示安装时还需要用户亲自确认 Windows 警告（B-702、M2）。
	NeedsUserConfirm bool
}
