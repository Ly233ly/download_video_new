package media

import (
	"errors"
	"net/http"
	"testing"
)

// 本文件钉住 ADR-007 的重定向边界：scheme 与有效端口必须与初始请求相同，
// 主机名可以不同，但只能放宽到**同一个可注册域（eTLD+1）**；
// 主机名一变就必须把凭据头从即将发出的请求里删掉。
//
// 全部直接构造 *http.Request 调 [sameHostRedirectOnly]，不依赖外网
// （[12 §5.2] 的 T2）：策略是纯函数，不需要真起服务。

// 同一个注册域内的换主机必须放行（docs/17 的 K36：抖音 CDN 跨主机 302）。
func TestSameHostRedirectOnly_RegistrableDomainFollows(t *testing.T) {
	cases := []struct {
		name        string
		origin      string
		destination string
	}{
		{"同主机同端口（回归）", "https://v11-weba.douyinvod.com/a.mp4", "https://v11-weba.douyinvod.com/b.mp4"},
		{"抖音 CDN 换主机", "https://v11-weba.douyinvod.com/x", "https://v26-web.douyinvod.com/y"},
		{"同注册域跨子域", "https://a.example.com/m", "https://b.c.example.com/m"},
		{"端口归一化 https", "https://a.example.com/m", "https://b.example.com:443/m"},
		{"端口归一化 http", "http://a.example.com/m", "http://b.example.com:80/m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sameHostRedirectOnly(redirectRequest(t, tc.destination), redirectVia(t, tc.origin))
			if err != nil {
				t.Errorf("同注册域重定向必须放行，实得 %v", err)
			}
		})
	}
}

// 越出边界必须中止，且返回**哨兵错误**（上层靠 errors.Is 分型，不看文本）。
func TestSameHostRedirectOnly_RegistrableDomainRejects(t *testing.T) {
	cases := []struct {
		name        string
		origin      string
		destination string
	}{
		{"跨注册域", "https://a.example.com/m", "https://a.example.org/m"},
		{"同后缀不同注册域", "https://a.example.co.uk/m", "https://b.other.co.uk/m"},
		{"公共后缀托管域", "https://a.github.io/m", "https://b.github.io/m"},
		{"换 scheme", "https://a.example.com/m", "http://b.example.com/m"},
		{"换端口", "https://a.example.com:8443/m", "https://b.example.com:8444/m"},
		{"本机换端口", "http://127.0.0.1:18080/m", "http://127.0.0.1:18081/m"},
		{"IP 字面量换地址", "http://127.0.0.1:18080/m", "http://127.0.0.2:18080/m"},
		{"IPv6 字面量换地址", "http://[::1]:8080/m", "http://[::2]:8080/m"},
		{"IPv6 换端口", "http://[::1]:8080/m", "http://[::1]:8081/m"},
		{"跳向本机 IP（换端口）", "https://a.example.com/m", "https://127.0.0.1:8080/m"},
		{"跳向本机 IP（同端口）", "https://a.example.com/m", "https://127.0.0.1/m"},
		{"跳向 localhost（换端口）", "https://a.example.com/m", "https://localhost:8080/m"},
		{"跳向 localhost（同端口）", "https://a.example.com/m", "https://localhost/m"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := sameHostRedirectOnly(redirectRequest(t, tc.destination), redirectVia(t, tc.origin))
			if err == nil {
				t.Fatal("越出边界的重定向必须中止")
			}
			if !errors.Is(err, errCrossOriginRedirect) {
				t.Fatalf("越界拒绝必须是哨兵错误，实得 %v", err)
			}
			assertNoURL(t, "越界拒绝的错误文本", err.Error(), tc.origin, tc.destination)
		})
	}
}

// 端口归一化只消除"写法差异"，不得顺带放宽注册域：
// a.com 与 b.com 不属同一注册域，即使端口写法不同也必须拒绝。
func TestSameHostRedirectOnly_PortNormalizationDoesNotWidenDomain(t *testing.T) {
	err := sameHostRedirectOnly(redirectRequest(t, "https://b.com:443/m"), redirectVia(t, "https://a.com/m"))
	if !errors.Is(err, errCrossOriginRedirect) {
		t.Fatalf("跨注册域必须拒绝，实得 %v", err)
	}
}

// 跳数上限先于边界判定：超跳数仍是普通失败，不得落成越界哨兵。
func TestSameHostRedirectOnly_HopLimitStillRejects(t *testing.T) {
	via := make([]*http.Request, MaxRedirects)
	for i := range via {
		via[i] = redirectRequest(t, "https://a.example.com/hop")
	}

	err := sameHostRedirectOnly(redirectRequest(t, "https://a.example.com/hop"), via)
	if err == nil {
		t.Fatal("超过跳数上限必须报错")
	}
	if errors.Is(err, errCrossOriginRedirect) {
		t.Fatal("超跳数是普通失败，不能落成越界哨兵")
	}
}

// 主机名变化时（即使放行）必须从**即将发出的请求**里删掉凭据头；
// Referer / User-Agent 等非凭据头保留。
func TestSameHostRedirectOnly_StripsCredentialsOnHostChange(t *testing.T) {
	req := redirectRequest(t, "https://v26-web.douyinvod.com/y")
	req.Header.Set("Cookie", "session=secret")
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Proxy-Authorization", "Basic secret")
	req.Header.Set("Referer", "https://www.douyin.com/video/1")
	req.Header.Set("User-Agent", "test-agent")

	if err := sameHostRedirectOnly(req, redirectVia(t, "https://v11-weba.douyinvod.com/x")); err != nil {
		t.Fatalf("同注册域换主机必须放行，实得 %v", err)
	}
	for _, name := range []string{"Cookie", "Authorization", "Proxy-Authorization"} {
		if got := req.Header.Get(name); got != "" {
			t.Errorf("主机名变化后 %s 必须被删除，实得 %q", name, got)
		}
	}
	for _, name := range []string{"Referer", "User-Agent"} {
		if req.Header.Get(name) == "" {
			t.Errorf("非凭据头 %s 必须保留", name)
		}
	}
}

// 同主机时凭据头原样保留：剥离只发生在主机名变化时。
func TestSameHostRedirectOnly_KeepsHeadersOnSameHost(t *testing.T) {
	req := redirectRequest(t, "https://v11-weba.douyinvod.com/y")
	req.Header.Set("Cookie", "session=secret")
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Proxy-Authorization", "Basic secret")
	req.Header.Set("Referer", "https://www.douyin.com/video/1")
	req.Header.Set("User-Agent", "test-agent")

	if err := sameHostRedirectOnly(req, redirectVia(t, "https://v11-weba.douyinvod.com/x")); err != nil {
		t.Fatalf("同主机重定向必须放行，实得 %v", err)
	}
	for _, name := range []string{"Cookie", "Authorization", "Proxy-Authorization", "Referer", "User-Agent"} {
		if req.Header.Get(name) == "" {
			t.Errorf("同主机时 %s 必须保留", name)
		}
	}
}
