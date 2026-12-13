package cert

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// TestAuthority_EnsureRoot_GeneratesAndReuses 覆盖 [06 §3] 的「生成」「复用」两行：
// 首次生成、再次装载复用**同一个指纹**（不为每次捕获重新生成）。
func TestAuthority_EnsureRoot_GeneratesAndReuses(t *testing.T) {
	dir := t.TempDir()
	subject := NewAuthority()

	first, err := subject.EnsureRoot(dir)
	if err != nil {
		t.Fatalf("首次生成根证书失败: %v", err)
	}
	if got := len(first.Fingerprint); got != 40 {
		t.Fatalf("指纹长度应为 40（SHA-1 大写十六进制），实际 %d", got)
	}
	if first.Fingerprint != strings.ToUpper(first.Fingerprint) {
		t.Fatalf("指纹必须是大写十六进制: %s", first.Fingerprint)
	}
	if first.Subject != RootCommonName {
		t.Fatalf("主体名应为 %q，实际 %q", RootCommonName, first.Subject)
	}
	for _, name := range []string{RootDERFile, RootPEMFile, RootKeyFile, MetaFile} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("缺少证书文件 %s: %v", name, err)
		}
	}

	second, err := subject.EnsureRoot(dir)
	if err != nil {
		t.Fatalf("复用根证书失败: %v", err)
	}
	if second.Fingerprint != first.Fingerprint {
		t.Fatalf("复用不应更换根证书：%s != %s", first.Fingerprint, second.Fingerprint)
	}
	if string(second.KeyPEM) != string(first.KeyPEM) {
		t.Fatal("复用应返回同一份私钥")
	}
}

// TestAuthority_Load_MissingRootIsRegenerable 区分"尚未生成"与"已损坏"：
// 前者要继续生成，后者必须报错（[06 §3] 的「失败」行：不得静默换根）。
func TestAuthority_Load_MissingRootIsRegenerable(t *testing.T) {
	dir := t.TempDir()
	_, err := NewAuthority().Load(dir)
	if !errors.Is(err, errRootMissing) {
		t.Fatalf("空目录应返回可继续的 errRootMissing，实际 %v", err)
	}
	if errors.Is(err, ErrCertInvalid) {
		t.Fatal("空目录不得被当成证书损坏")
	}
	if _, err := NewAuthority().EnsureRoot(dir); err != nil {
		t.Fatalf("空目录应能直接生成: %v", err)
	}
}

// TestAuthority_Load_RejectsTamperedFingerprint 是「复用」行的反例：
// 元数据指纹与根证书实际指纹不符 → [ErrCertInvalid]，绝不按名字匹配放行。
func TestAuthority_Load_RejectsTamperedFingerprint(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewAuthority().EnsureRoot(dir); err != nil {
		t.Fatalf("生成根证书失败: %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, MetaFile))
	if err != nil {
		t.Fatalf("读取元数据失败: %v", err)
	}
	var recorded meta
	if err := json.Unmarshal(raw, &recorded); err != nil {
		t.Fatalf("解析元数据失败: %v", err)
	}
	recorded.Fingerprint = strings.Repeat("0", 40)
	tampered, err := json.Marshal(recorded)
	if err != nil {
		t.Fatalf("序列化元数据失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, MetaFile), tampered, 0o600); err != nil {
		t.Fatalf("写入元数据失败: %v", err)
	}

	if _, err := NewAuthority().Load(dir); !errors.Is(err, ErrCertInvalid) {
		t.Fatalf("指纹不符应返回 ErrCertInvalid，实际 %v", err)
	}
	// 已损坏时 EnsureRoot 不得静默重新生成（会让已安装的根证书变成孤儿）。
	if _, err := NewAuthority().EnsureRoot(dir); !errors.Is(err, ErrCertInvalid) {
		t.Fatalf("损坏的根证书不得被静默替换，实际 %v", err)
	}
}

// TestAuthority_Load_RejectsCorruptedKey 覆盖 [06 §3]「失败」行的另一半：私钥损坏。
func TestAuthority_Load_RejectsCorruptedKey(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewAuthority().EnsureRoot(dir); err != nil {
		t.Fatalf("生成根证书失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, RootKeyFile), []byte("not a key"), 0o600); err != nil {
		t.Fatalf("写入损坏私钥失败: %v", err)
	}
	if _, err := NewAuthority().Load(dir); !errors.Is(err, ErrCertInvalid) {
		t.Fatalf("私钥损坏应返回 ErrCertInvalid，实际 %v", err)
	}
}

// TestAuthority_IssueLeaf_CoversHosts 覆盖 [06 §3] 的「生成」行：
// 叶证书 SAN 覆盖传入的主机清单（含通配），且由根证书签发。
func TestAuthority_IssueLeaf_CoversHosts(t *testing.T) {
	dir := t.TempDir()
	subject := NewAuthority()
	root, err := subject.EnsureRoot(dir)
	if err != nil {
		t.Fatalf("生成根证书失败: %v", err)
	}
	hosts := []string{"page.example.test", "*.page.example.test", "Page.Example.Test."}
	leaf, err := subject.IssueLeaf(root, hosts)
	if err != nil {
		t.Fatalf("签发叶证书失败: %v", err)
	}
	certificate := parseLeaf(t, leaf.CertPEM)
	if err := certificate.VerifyHostname("page.example.test"); err != nil {
		t.Fatalf("叶证书应覆盖裸域: %v", err)
	}
	if err := certificate.VerifyHostname("cdn.page.example.test"); err != nil {
		t.Fatalf("叶证书应覆盖子域: %v", err)
	}
	if err := certificate.VerifyHostname("other.example.test"); err == nil {
		t.Fatal("叶证书不得覆盖清单外主机")
	}
	if got := len(leaf.Hosts); got != 2 {
		t.Fatalf("主机清单应去重去尾点后为 2 项，实际 %d（%v）", got, leaf.Hosts)
	}
	rootCert := parseLeaf(t, root.CertPEM)
	if err := certificate.CheckSignatureFrom(rootCert); err != nil {
		t.Fatalf("叶证书应由根证书签发: %v", err)
	}
	if !rootCert.IsCA {
		t.Fatal("根证书必须是 CA")
	}
}

// TestAuthority_IssueLeaf_RejectsEmptyHosts 保证不在捕获代码里补默认域名（A-102）。
func TestAuthority_IssueLeaf_RejectsEmptyHosts(t *testing.T) {
	dir := t.TempDir()
	subject := NewAuthority()
	root, err := subject.EnsureRoot(dir)
	if err != nil {
		t.Fatalf("生成根证书失败: %v", err)
	}
	if _, err := subject.IssueLeaf(root, nil); err == nil {
		t.Fatal("空主机清单必须报错，不得回退到默认域名")
	}
}

// TestAuthority_KeyFile_RestrictedToCurrentUser 覆盖 [06 §3] 的「私钥权限」行：
// 显式 DACL（非继承）且只有一条当前用户的 FULL 授权。
func TestAuthority_KeyFile_RestrictedToCurrentUser(t *testing.T) {
	dir := t.TempDir()
	if _, err := NewAuthority().EnsureRoot(dir); err != nil {
		t.Fatalf("生成根证书失败: %v", err)
	}
	path := filepath.Join(dir, RootKeyFile)
	descriptor, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil {
		t.Fatalf("读取私钥安全描述符失败: %v", err)
	}
	dacl, _, err := descriptor.DACL()
	if err != nil {
		t.Fatalf("读取私钥 DACL 失败: %v", err)
	}
	if dacl == nil {
		t.Fatal("私钥必须有显式 DACL")
	}
	if count := dacl.AceCount; count != 1 {
		t.Fatalf("私钥 DACL 应只有 1 条授权，实际 %d", count)
	}
	var ace *windows.ACCESS_ALLOWED_ACE
	if err := windows.GetAce(dacl, 0, &ace); err != nil {
		t.Fatalf("读取 ACE 失败: %v", err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatalf("读取当前用户失败: %v", err)
	}
	// SID 紧随 ACE 头与掩码（即 SidStart 位置）：Windows 的 ACCESS_ALLOWED_ACE 布局如此。
	aceSid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
	if !windows.EqualSid(aceSid, user.User.Sid) {
		t.Fatal("私钥授权主体必须是当前用户")
	}
	control, _, err := descriptor.Control()
	if err != nil {
		t.Fatalf("读取安全描述符控制位失败: %v", err)
	}
	if control&windows.SE_DACL_PROTECTED == 0 {
		t.Fatal("私钥 DACL 必须断开继承（PROTECTED_DACL），否则仍会继承其他账户的授权")
	}
	// GENERIC_ALL 在 DACL 里被映射成具体权限（FILE_ALL_ACCESS = 0x1F01FF），
	// 不保留泛型位，所以按具体掩码断言。
	const fileAllAccess = 0x1F01FF
	if ace.Mask&fileAllAccess != fileAllAccess {
		t.Fatalf("私钥授权应包含完整访问权限，实际掩码 %#x", ace.Mask)
	}
}

func parseLeaf(t *testing.T, certPEM []byte) *x509.Certificate {
	t.Helper()
	block, _ := pem.Decode(certPEM)
	if block == nil {
		t.Fatal("证书 PEM 解析失败")
	}
	certificate, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatalf("解析证书失败: %v", err)
	}
	return certificate
}
