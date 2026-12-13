package wechat

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

// newTestCertificate 生成自签叶证书（**仅测试**）。
//
// 为什么不复用 internal/cert：cert 包为了错误码别名已经导入 wechat，测试再导入它
// 会形成导入环。测试只需要"一对能握手的证书"，不需要 Authority 的全部语义。
func newTestCertificate(t *testing.T, hosts ...string) PreparedCertificate {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("生成测试私钥失败: %v", err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(now.UnixNano()),
		Subject:      pkix.Name{CommonName: hosts[0]},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     hosts,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("签发测试证书失败: %v", err)
	}
	sum := sha1.Sum(der)
	return PreparedCertificate{
		CertPEM:     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		KeyPEM:      pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}),
		Fingerprint: strings.ToUpper(hex.EncodeToString(sum[:])),
	}
}

// newTestProxy 构造一个不监听的代理（测试用）。
func newTestProxy(t *testing.T, registry *Registry, broker *DownloadBroker, emitter Emitter) *Proxy {
	t.Helper()
	if registry == nil {
		registry = NewRegistry()
	}
	proxy, err := NewProxy(ProxyConfig{
		Session:     "sess01",
		TLSHosts:    []string{"page.example.test", "*.page.example.test"},
		BypassHosts: []string{"cdn.example.test", "*.cdn.example.test"},
		Leaf:        newTestCertificate(t, "page.example.test", "*.page.example.test"),
		Registry:    registry,
		Broker:      broker,
		Emitter:     emitter,
	})
	if err != nil {
		t.Fatalf("构造代理失败: %v", err)
	}
	return proxy
}

// recordingEmitter 记录代理发出的事件（断言"应答与事件同源"）。
type recordingEmitter struct {
	candidates  []Candidate
	feeds       []FeedEvent
	diagnostics []DiagnosticEvent
}

func (e *recordingEmitter) CandidateEvent(candidate Candidate) {
	e.candidates = append(e.candidates, candidate)
}

func (e *recordingEmitter) FeedEvent(event FeedEvent) { e.feeds = append(e.feeds, event) }

func (e *recordingEmitter) DiagnosticEvent(event DiagnosticEvent) {
	e.diagnostics = append(e.diagnostics, event)
}
