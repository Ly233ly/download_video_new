// liudi-capture 是视频号捕获子进程（[06 §1]、[01 §1] 的第二个可执行文件）。
//
// 它只做捕获：MITM 代理、页面 bridge 注入与脚本插桩、候选登记与上报拦截、
// 证书生成装载。**不做**下载、数据库、Eagle 与系统代理的写方向（[01 §9] N2）。
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/Ly233ly/download_video_new/internal/cert"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

func main() {
	capturePort := flag.Int("capture-port", 0, "回环监听端口（0 表示由系统分配）")
	certDir := flag.String("cert-dir", "", "证书目录（默认 %LOCALAPPDATA%\\LiudiDownloader\\certs）")
	parentPID := flag.Int("parent-pid", 0, "父进程 PID（仅用于日志定位；父进程消失以 stdin EOF 判定）")
	flag.Parse()

	child := wechat.NewChild(wechat.Options{
		CapturePort:  *capturePort,
		CertDir:      *certDir,
		ParentPID:    *parentPID,
		Certificates: certificateProvider{authority: cert.NewAuthority()},
	})
	if err := child.Run(); err != nil {
		// stderr 只写日志，不参与协议，也不得写入秘密（[04 §5.6] 的 stderr 行）。
		_, _ = fmt.Fprintln(os.Stderr, "捕获子进程异常退出")
		os.Exit(1)
	}
}

// certificateProvider 把 [cert.Authority] 适配成子进程需要的**最小**接口。
//
// 适配层放在这里而不是 internal/wechat：cert 包为了错误码别名已经导入 wechat
// （见 cert.CodeCertInvalid），wechat 再反向导入 cert 就成导入环。
type certificateProvider struct {
	authority cert.Authority
}

// Prepare 装载/生成根证书并按主机清单签发叶证书（[06 §3]）。
func (p certificateProvider) Prepare(dir string, hosts []string) (wechat.PreparedCertificate, error) {
	root, err := p.authority.EnsureRoot(dir)
	if err != nil {
		return wechat.PreparedCertificate{}, classifyCertError(err)
	}
	leaf, err := p.authority.IssueLeaf(root, hosts)
	if err != nil {
		return wechat.PreparedCertificate{}, classifyCertError(err)
	}
	return wechat.PreparedCertificate{
		CertPEM:     leaf.CertPEM,
		KeyPEM:      leaf.KeyPEM,
		Fingerprint: root.Fingerprint,
	}, nil
}

// classifyCertError 把证书错误收敛成 wechat.ErrCertInvalid：协议层只认这一个哨兵，
// 用来给出 capture_cert_invalid（不可重试，[04 §5.5]）。
func classifyCertError(err error) error {
	if errors.Is(err, cert.ErrCertInvalid) {
		return fmt.Errorf("%w", wechat.ErrCertInvalid)
	}
	return err
}
