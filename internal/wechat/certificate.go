package wechat

import "errors"

// ErrCertInvalid 是"证书或私钥不可用"的判定哨兵。
//
// 为什么在本包重新定义而不是直接用 cert.ErrCertInvalid：cert 包为了错误码别名
// （[cert.CodeCertInvalid]）已经导入本包，本包再导入 cert 就成了导入环。证书能力的
// 具体实现由 cmd 层注入（见 [CertificateProvider]），错误分类在那一层完成映射。
var ErrCertInvalid = errors.New("证书不可用")

// PreparedCertificate 是**已就绪**的证书材料：叶证书（SAN 覆盖 tlsHosts）与根证书指纹。
type PreparedCertificate struct {
	CertPEM     []byte
	KeyPEM      []byte
	Fingerprint string
}

// CertificateProvider 是子进程对证书能力的**最小**依赖（[06 §3]）。
//
// 一个方法而不是三个：装载根证书与签发叶证书是同一次"为本次捕获准备证书"的动作，
// 拆开只会让调用方多传一层中间状态。实现由 cmd 层提供（包装 [cert.Authority]）。
type CertificateProvider interface {
	// Prepare 装载/生成 `dir` 下的根证书，并按 hosts 签发叶证书。
	// 证书或私钥不可用时返回包裹 [ErrCertInvalid] 的错误。
	Prepare(dir string, hosts []string) (PreparedCertificate, error)
}
