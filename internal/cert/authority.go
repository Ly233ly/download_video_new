// Authority 的实现（[06 §3]）：生成/装载根证书、按主机清单签发叶证书。
//
// 边界（B-702、[06 §3] 的「安装」行）：**本文件不安装、不删除系统证书库里的任何东西**——
// 那是父进程 [Installer] 的职责，且必须由用户亲自确认 Windows 警告。
//
// 落盘布局（[01 §8] 的 certs\，供父进程的 [Installer] 按同一份文件名定位）：
//
//	root.cer          根证书 DER（`certutil -user -addstore Root` 的输入）
//	root.pem          根证书 PEM（诊断展示用）
//	root.key          根证书私钥 PEM（只允许当前用户读取）
//	certificate.json  指纹与主体名（装载时据此校验，[06 §3] 的「复用」行）
//
// 叶证书**只在内存**：每次 `start` 按 `tlsHosts` 现签，不落盘——它没有独立的复用价值，
// 落盘反而多一份私钥需要收紧权限（[06 §3] 的「私钥权限」行）。
package cert

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 证书目录内的文件名。**父进程的 [Installer] 按这一份名字定位根证书**，
// 因此它们是导出常量而不是私有字面量。
const (
	// RootDERFile 是根证书 DER；安装（`certutil -user -addstore Root`）只吃它。
	RootDERFile = "root.cer"
	// RootPEMFile 是根证书 PEM，供诊断展示与 [Root.CertPEM] 的原样回读。
	RootPEMFile = "root.pem"
	// RootKeyFile 是根证书私钥 PEM：只允许当前用户读取（[06 §3]）。
	RootKeyFile = "root.key"
	// MetaFile 记录指纹（DER 的 SHA-1，大写十六进制）与主体名。
	MetaFile = "certificate.json"
)

const (
	// rootValidity 是根证书有效期。取 10 年：捕获是本机可信根，频繁换根等于频繁
	// 要求用户重新确认 Windows 警告（B-702 的代价由用户承担）。
	rootValidity = 3650 * 24 * time.Hour
	// leafValidity 是叶证书有效期（参考实现的 825 天口径，够长且不夸张）。
	leafValidity = 825 * 24 * time.Hour
	// backdate 是 NotBefore 的回退量：本机时钟与证书签发时间可能有秒级偏差。
	backdate = 24 * time.Hour
)

// ErrCertInvalid 表示证书或私钥缺失元数据、损坏、指纹不符或已过期。
//
// 对应 [wechat.CodeCertInvalid]（不可重试；此时代理未改，[06 §3] 的「失败」行）。
// 错误文本**不含路径**（E3）：路径只允许出现在子进程的 stderr 日志里。
var ErrCertInvalid = errors.New("证书或私钥不可用")

// errRootMissing 是"尚未生成过根证书"这一**可继续**的状态（首次捕获），
// 与 [ErrCertInvalid] 严格区分：前者要生成，后者要报错让用户重装证书。
var errRootMissing = errors.New("根证书尚未生成")

// Fingerprint 返回证书 DER 的 SHA-1（**大写十六进制**）。
//
// 复用判定、[Root.Fingerprint] 与 [Installer.Remove] 的定位**只认这个值**
// （[06 §3] 的「复用」「移除」两行）——不按主体名、不做模糊匹配。
func Fingerprint(der []byte) string {
	sum := sha1.Sum(der)
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

// meta 是 certificate.json 的内容。字段只服务于指纹校验与展示。
type meta struct {
	Fingerprint string    `json:"fingerprint"`
	Subject     string    `json:"subject"`
	KeyBits     int       `json:"keyBits"`
	CreatedAt   time.Time `json:"createdAt"`
}

// authority 是 [Authority] 的生产实现。
type authority struct{}

// NewAuthority 构造子进程侧的证书能力实现。
func NewAuthority() Authority { return authority{} }

// EnsureRoot 在 dir 下生成或装载根证书（[06 §3] 的「生成」「复用」两行）。
//
// **已存在但不可用时不重新生成**：系统证书库里可能已经装了这一份根证书，
// 静默换根会让已安装的证书变成孤儿，用户在下次安装时看到一张陌生的证书。
// 这种情况按 [ErrCertInvalid] 返回，由父进程提示重新安装。
func (authority) EnsureRoot(dir string) (Root, error) {
	if strings.TrimSpace(dir) == "" {
		return Root{}, fmt.Errorf("%w: 未提供证书目录", ErrCertInvalid)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Root{}, fmt.Errorf("创建证书目录失败: %w", err)
	}
	root, err := authority{}.Load(dir)
	if err == nil {
		return root, nil
	}
	if !errors.Is(err, errRootMissing) {
		return Root{}, err
	}
	return authority{}.generate(dir)
}

// Load 只装载已存在的根证书，并做三项校验：私钥与证书配对、指纹与元数据一致、未过期。
//
// 任一不满足返回 [ErrCertInvalid]；文件不存在返回包裹 [errRootMissing] 的错误
// （两者对调用方的含义完全不同，不得混用）。
func (authority) Load(dir string) (Root, error) {
	certDER, err := os.ReadFile(filepath.Join(dir, RootDERFile))
	if err != nil {
		return Root{}, missingOr(err, "读取根证书失败")
	}
	keyPEM, err := os.ReadFile(filepath.Join(dir, RootKeyFile))
	if err != nil {
		return Root{}, missingOr(err, "读取根证书私钥失败")
	}
	rawMeta, err := os.ReadFile(filepath.Join(dir, MetaFile))
	if err != nil {
		return Root{}, missingOr(err, "读取根证书元数据失败")
	}

	certificate, err := x509.ParseCertificate(certDER)
	if err != nil {
		return Root{}, fmt.Errorf("%w: 根证书解析失败", ErrCertInvalid)
	}
	key, err := parsePrivateKey(keyPEM)
	if err != nil {
		return Root{}, err
	}
	if !publicKeysEqual(certificate.PublicKey, &key.PublicKey) {
		return Root{}, fmt.Errorf("%w: 根证书与私钥不配对", ErrCertInvalid)
	}

	var recorded meta
	if err := json.Unmarshal(rawMeta, &recorded); err != nil {
		return Root{}, fmt.Errorf("%w: 根证书元数据损坏", ErrCertInvalid)
	}
	fingerprint := Fingerprint(certDER)
	if !strings.EqualFold(recorded.Fingerprint, fingerprint) {
		return Root{}, fmt.Errorf("%w: 根证书指纹不符", ErrCertInvalid)
	}

	now := time.Now()
	if now.Before(certificate.NotBefore) || now.After(certificate.NotAfter) {
		return Root{}, fmt.Errorf("%w: 根证书不在有效期内", ErrCertInvalid)
	}

	return Root{
		CertPEM:     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: certDER}),
		KeyPEM:      keyPEM,
		Fingerprint: fingerprint,
		Subject:     certificate.Subject.CommonName,
		NotAfter:    certificate.NotAfter,
	}, nil
}

// IssueLeaf 按主机清单签发叶证书：SAN 覆盖 hosts（[06 §3] 的「生成」行）。
//
// 主机清单只能来自适配器（A-102）：这里不补任何默认域名，空清单直接报错。
func (authority) IssueLeaf(root Root, hosts []string) (Leaf, error) {
	names := normalizeHosts(hosts)
	if len(names) == 0 {
		return Leaf{}, fmt.Errorf("%w: 未声明需终止 TLS 的主机", ErrCertInvalid)
	}
	rootCert, err := parseCertPEM(root.CertPEM)
	if err != nil {
		return Leaf{}, err
	}
	rootKey, err := parsePrivateKey(root.KeyPEM)
	if err != nil {
		return Leaf{}, err
	}
	leafKey, err := rsa.GenerateKey(rand.Reader, RootKeyBits)
	if err != nil {
		return Leaf{}, fmt.Errorf("生成叶证书私钥失败: %w", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: newSerial(),
		// Subject 取第一个主机，不写死域名（A-102）。
		Subject:            pkix.Name{CommonName: names[0]},
		NotBefore:          now.Add(-backdate),
		NotAfter:           now.Add(leafValidity),
		KeyUsage:           x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:        []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:           names,
		SignatureAlgorithm: x509.SHA256WithRSA,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, rootCert, &leafKey.PublicKey, rootKey)
	if err != nil {
		return Leaf{}, fmt.Errorf("签发叶证书失败: %w", err)
	}
	return Leaf{
		CertPEM: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		KeyPEM:  pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(leafKey)}),
		Hosts:   names,
	}, nil
}

// generate 生成根证书并原子落盘（RSA-2048 / SHA-256，[06 §3]）。
func (authority) generate(dir string) (Root, error) {
	key, err := rsa.GenerateKey(rand.Reader, RootKeyBits)
	if err != nil {
		return Root{}, fmt.Errorf("生成根证书私钥失败: %w", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          newSerial(),
		Subject:               pkix.Name{CommonName: RootCommonName},
		NotBefore:             now.Add(-backdate),
		NotAfter:              now.Add(rootValidity),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
		MaxPathLen:            0,
		MaxPathLenZero:        true,
		SignatureAlgorithm:    x509.SHA256WithRSA,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return Root{}, fmt.Errorf("生成根证书失败: %w", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	fingerprint := Fingerprint(der)

	recorded, err := json.MarshalIndent(meta{
		Fingerprint: fingerprint,
		Subject:     RootCommonName,
		KeyBits:     RootKeyBits,
		CreatedAt:   now,
	}, "", "  ")
	if err != nil {
		return Root{}, fmt.Errorf("序列化根证书元数据失败: %w", err)
	}

	if err := writeAtomic(dir, RootDERFile, der, 0o600, false); err != nil {
		return Root{}, err
	}
	if err := writeAtomic(dir, RootPEMFile, certPEM, 0o600, false); err != nil {
		return Root{}, err
	}
	// 私钥：写的同时收紧到当前用户（[06 §3] 的「私钥权限」行）。
	if err := writeAtomic(dir, RootKeyFile, keyPEM, 0o600, true); err != nil {
		return Root{}, err
	}
	// 元数据最后写：它存在即代表前三份已就位。
	if err := writeAtomic(dir, MetaFile, recorded, 0o600, false); err != nil {
		return Root{}, err
	}

	return Root{
		CertPEM:     certPEM,
		KeyPEM:      keyPEM,
		Fingerprint: fingerprint,
		Subject:     RootCommonName,
		NotAfter:    template.NotAfter,
	}, nil
}

// writeAtomic 先写同目录临时文件再 rename：中途失败不会留下半份证书。
func writeAtomic(dir, name string, data []byte, mode os.FileMode, private bool) error {
	final := filepath.Join(dir, name)
	temp := final + ".tmp"
	if err := os.WriteFile(temp, data, mode); err != nil {
		return fmt.Errorf("写入证书文件失败: %w", err)
	}
	if private {
		if err := restrictToCurrentUser(temp); err != nil {
			_ = os.Remove(temp)
			return fmt.Errorf("收紧私钥权限失败: %w", err)
		}
	}
	if err := os.Rename(temp, final); err != nil {
		_ = os.Remove(temp)
		return fmt.Errorf("保存证书文件失败: %w", err)
	}
	return nil
}

func missingOr(err error, action string) error {
	if errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w", errRootMissing)
	}
	return fmt.Errorf("%s: %w", action, err)
}

func parseCertPEM(raw []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(raw)
	if block == nil || block.Type != "CERTIFICATE" {
		return nil, fmt.Errorf("%w: 根证书 PEM 损坏", ErrCertInvalid)
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("%w: 根证书解析失败", ErrCertInvalid)
	}
	return certificate, nil
}

func parsePrivateKey(raw []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("%w: 根证书私钥损坏", ErrCertInvalid)
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: 根证书私钥解析失败", ErrCertInvalid)
		}
		return key, nil
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("%w: 根证书私钥解析失败", ErrCertInvalid)
		}
		key, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("%w: 根证书私钥类型不符", ErrCertInvalid)
		}
		return key, nil
	default:
		return nil, fmt.Errorf("%w: 根证书私钥格式不符", ErrCertInvalid)
	}
}

func publicKeysEqual(certKey, key any) bool {
	certPublic, okCert := certKey.(*rsa.PublicKey)
	keyPublic, okKey := key.(*rsa.PublicKey)
	if !okCert || !okKey {
		return false
	}
	return certPublic.Equal(keyPublic)
}

func newSerial() *big.Int {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	serial, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return big.NewInt(time.Now().UnixNano())
	}
	return serial
}

// normalizeHosts 去重、小写、去掉尾点与端口，并丢弃空项。
// `*.` 通配原样保留（x509 的 SAN 通配语义由使用方负责匹配）。
func normalizeHosts(hosts []string) []string {
	seen := make(map[string]struct{}, len(hosts))
	names := make([]string, 0, len(hosts))
	for _, host := range hosts {
		name := strings.ToLower(strings.TrimSpace(host))
		name = strings.TrimSuffix(name, ".")
		if name == "" {
			continue
		}
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		names = append(names, name)
	}
	return names
}
