package cert

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// [Installer] 的实现（[06 §3] 的「安装」「复用」「移除」三行）。
//
// 三条不可妥协的边界：
//   - 只装到 `Cert:\CurrentUser\Root`（B-702），免管理员、不碰机器级证书库；
//   - **不得以任何方式绕过用户确认**（B-702、M2）：所以调用 `certutil -addstore` 时
//     **绝不加 `-f`**——`-f` 正是"强制覆盖、跳过确认框"的开关；加它就是这条红线的违规；
//   - 移除**只按指纹精确匹配**，不做按名或模糊匹配：同名证书可能属于别人（[06 §3]）。
//
// 本文件不做证书生成（那是 [Authority]），只操作系统证书库。
//
// 依赖收成两个可注入的边界：读库走 [CertStore]，执行 certutil 走 [CommandRunner]。
// 单元测试因此**不需要**真的往开发机证书库里写东西，也不会弹出确认框（[12 §5.2] 的 T2）。

// ErrInstallFailed 表示安装没有完成：用户取消了 Windows 确认框、certutil 失败，
// 或安装后复查仍找不到该指纹。对应 [wechat.CodeCertInstallFailed]（可重试，B-702）。
//
// 它**不**携带原始输出：certutil 的 stdout 里可能有本机路径（E3）。
var ErrInstallFailed = errors.New("证书安装未完成")

// CertStore 是当前用户根证书库的**只读**边界。
//
// 只暴露"某个指纹在不在"，不暴露枚举：本包只需要回答两个问题——
// "装了吗"（[Status]）与"删之前它确实在吗"（[Remove]）。只读也是刻意的：
// 删除一律交给 certutil 的**指纹参数**，不在本进程里操作证书句柄。
type CertStore interface {
	// Has 报告当前用户根库中是否存在该指纹（大写十六进制 SHA-1）的证书。
	Has(fingerprint string) (bool, error)
}

// CommandRunner 执行一条外部命令，失败返回非 nil。
//
// 生产实现是 `exec.Command`；测试替换成记录参数并返回预设错误的桩。
type CommandRunner func(name string, args ...string) error

// systemInstaller 是 [Installer] 的生产实现。
type systemInstaller struct {
	store CertStore
	run   CommandRunner
}

// NewInstaller 构造系统证书库实现。
func NewInstaller() Installer {
	return &systemInstaller{store: windowsCertStore{}, run: execRunner}
}

// Status 读证书库现场：是否已安装且**指纹匹配**（[06 §3] 的「复用」行）。
//
// 指纹来源是证书目录里的根证书材料，而不是库里的名字——按名匹配无法区分
// "同名但被替换过的证书"，那正是 [Remove] 要避免的事。
func (i *systemInstaller) Status(dir string) (Status, error) {
	root, err := NewAuthority().Load(dir)
	if err != nil {
		// 目录里还没有根证书：没装过，且装的时候必然要用户确认（B-702）。
		// 这不是错误：界面要能渲染"未安装"的证书区（[09 §3.2]）。
		return Status{NeedsUserConfirm: true}, nil
	}

	status := Status{
		Subject:          root.Subject,
		NeedsUserConfirm: true,
	}
	if !root.NotAfter.IsZero() {
		notAfter := root.NotAfter
		status.NotAfter = &notAfter
	}

	installed, err := i.store.Has(root.Fingerprint)
	if err != nil {
		return status, fmt.Errorf("读取系统证书库失败: %w", err)
	}
	if installed {
		status.Installed = true
		status.Fingerprint = strings.ToUpper(root.Fingerprint)
		status.NeedsUserConfirm = false
	}
	return status, nil
}

// Install 以 `certutil -user -addstore Root <root.cer>` 触发系统确认框（[06 §3]）。
//
// 已安装且指纹匹配时**直接返回**，不再打扰用户（「复用」行）。
// 用户取消或命令失败返回 [ErrInstallFailed] 并保留原状——绝不做"装不上就降级"。
func (i *systemInstaller) Install(dir string) (Status, error) {
	root, err := NewAuthority().Load(dir)
	if err != nil {
		// 连证书材料都没有：先让用户修证书，谈不上安装（代理此时未被改动）。
		return Status{}, ErrCertInvalid
	}

	path := filepath.Join(dir, RootDERFile)
	if _, statErr := os.Stat(path); statErr != nil {
		return Status{}, ErrCertInvalid
	}

	if status, statusErr := i.Status(dir); statusErr == nil && status.Installed &&
		strings.EqualFold(status.Fingerprint, root.Fingerprint) {
		return status, nil
	}

	// **不加 -f**：见文件头。参数顺序也按 certutil 的用法固定下来。
	if err := i.run("certutil", "-user", "-addstore", "Root", path); err != nil {
		return Status{}, ErrInstallFailed
	}

	installed, err := i.Status(dir)
	if err != nil {
		return Status{}, ErrInstallFailed
	}
	if !installed.Installed {
		// 命令成功但库里没有：确认框很可能被取消了（certutil 的退出码在不同
		// Windows 版本上并不总可靠）。按"没装成"处理，交给用户重试。
		return Status{}, ErrInstallFailed
	}
	return installed, nil
}

// Remove 按**指纹精确**删除根证书（[06 §3] 的「移除」行）。
//
// 先确认指纹确实在库里，再让 certutil 按指纹删除——两道都用指纹，所以
// "同名但不是这一张"的证书不会被碰到。指纹不在库里时返回 nil（幂等：卸载过程可能重入）。
func (i *systemInstaller) Remove(fingerprint string) error {
	normalized, err := normalizeFingerprint(fingerprint)
	if err != nil {
		return err
	}

	found, err := i.store.Has(normalized)
	if err != nil {
		return fmt.Errorf("读取系统证书库失败: %w", err)
	}
	if !found {
		return nil
	}

	// certutil 的 certId 参数按**哈希**解析：给完整 SHA-1 指纹就是精确删除。
	// 不传主体名、不传模糊前缀。
	if err := i.run("certutil", "-user", "-delstore", "Root", normalized); err != nil {
		return fmt.Errorf("删除根证书失败: %w", err)
	}
	return nil
}

// normalizeFingerprint 校验并归一化 SHA-1 指纹（40 个十六进制字符）。
//
// 严格到长度与字符集：模糊输入（名字、前缀、空串）在删除路径上是**危险输入**，
// 必须在动系统之前拒绝，而不是交给 certutil 去解释。
func normalizeFingerprint(raw string) (string, error) {
	value := strings.ToUpper(strings.TrimSpace(raw))
	if len(value) != 40 {
		return "", fmt.Errorf("证书指纹长度无效")
	}
	for _, char := range value {
		if (char < '0' || char > '9') && (char < 'A' || char > 'F') {
			return "", fmt.Errorf("证书指纹含非法字符")
		}
	}
	return value, nil
}
