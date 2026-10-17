package api

import (
	"encoding/json"
	"net/http"
	"testing"
)

// 本文件覆盖 `/api/sites`（[04 §2.3]）的第一阶段行为。
//
// 它存在的理由不是"接口该有测试"，而是这条调用链**曾经静默断掉**：
// 501 让扩展的 `eagleBridgeCandidate` 在 `if (!state?.enabled) return;` 处返回，
// 候选永不入队，界面上没有任何可下载的媒体 —— 而所有单元测试当时都是绿的。
// 因此这里钉住两件事：状态必须是 `enabled: true`，且响应必须是成功信封。

// siteStatusPayload 解析 `GET /api/sites` 的 data。
type siteStatusPayload struct {
	Enabled bool   `json:"enabled"`
	Domain  string `json:"domain"`
}

// TestSitesGet_EnablesCandidateCollection：状态必须是 `enabled: true`。
//
// 这是"扩展能不能上报候选"的唯一开关。返回 false 与修复前的 501 后果相同
// （候选被标成 `site_disabled` 丢弃），因此这个断言不能放宽成"只要 200 就行"。
func TestSitesGet_EnablesCandidateCollection(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	res, payload := doRequest(t, handler, http.MethodGet, PathSites+"?domain=www.bilibili.com", testOrigin, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200（修复前是 501），实际 %d：%s", res.StatusCode, payload)
	}

	data := decodeSuccess(t, payload)
	var status siteStatusPayload
	if err := json.Unmarshal(data, &status); err != nil {
		t.Fatalf("data 必须是站点状态对象：%v（%s）", err, data)
	}
	if !status.Enabled {
		t.Fatal("`enabled` 必须为 true，否则扩展会把每一次候选上报都丢掉")
	}
	if status.Domain != "www.bilibili.com" {
		t.Fatalf("必须回显规范化后的域名，实际 %q", status.Domain)
	}
}

// TestSitesGet_RequiresOrigin：站点状态不是公开接口，仍要过 Origin 白名单
// （[04 §2.2] 只有 `/health` 例外）。
func TestSitesGet_RequiresOrigin(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	res, payload := doRequest(t, handler, http.MethodGet, PathSites+"?domain=example.com", "", nil)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("缺 Origin 应被 403 拒绝，实际 %d：%s", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != CodeForbiddenOrigin {
		t.Fatalf("错误码应为 %s，实际 %s", CodeForbiddenOrigin, code)
	}
}

// TestSitesPost_EchoesRequestedState：POST 回显本次设置的结果。
//
// 当前**不落盘**（见 sites.go 的已知缺口），因此这里刻意只断言"回显一致"，
// 不断言"下次 GET 变成 false" —— 把缺口写成通过的测试会让缺口永远修不掉。
// 缺口接线后，这个用例应当改成"设置生效并持久"的正向断言。
func TestSitesPost_EchoesRequestedState(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	body := []byte(`{"domain":"Example.COM:443","enabled":false,"includeSubdomains":true}`)
	res, payload := doRequest(t, handler, http.MethodPost, PathSites, testOrigin, body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200，实际 %d：%s", res.StatusCode, payload)
	}

	var status siteStatusPayload
	if err := json.Unmarshal(decodeSuccess(t, payload), &status); err != nil {
		t.Fatalf("data 必须是站点状态对象：%v", err)
	}
	if status.Enabled {
		t.Fatal("请求里 enabled=false 时必须回显 false")
	}
	if status.Domain != "example.com" {
		t.Fatalf("域名必须归一（小写、去端口），实际 %q", status.Domain)
	}
}

// TestSitesPost_DefaultsToEnabled：缺 `enabled` 时按"允许"处理 ——
// 扩展的 `setSite` 永远带上它，但桌面端自身的调用点可能不带；
// 默认拒绝会让一次省略字段的调用静默关掉整个抓取。
func TestSitesPost_DefaultsToEnabled(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	res, payload := doRequest(t, handler, http.MethodPost, PathSites, testOrigin, []byte(`{"domain":"example.com"}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200，实际 %d：%s", res.StatusCode, payload)
	}
	var status siteStatusPayload
	if err := json.Unmarshal(decodeSuccess(t, payload), &status); err != nil {
		t.Fatalf("data 必须是站点状态对象：%v", err)
	}
	if !status.Enabled {
		t.Fatal("缺 enabled 字段时必须默认允许")
	}
}

// TestSitesPost_InvalidJSONIsBadRequest：请求体不是 JSON 时按统一规则报
// `invalid_request`（[04 §2.4]），不回显原始解析错误。
func TestSitesPost_InvalidJSONIsBadRequest(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	res, payload := doRequest(t, handler, http.MethodPost, PathSites, testOrigin, []byte(`{`))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 JSON 应返回 400，实际 %d：%s", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != CodeInvalidRequest {
		t.Fatalf("错误码应为 %s，实际 %s", CodeInvalidRequest, code)
	}
}

// TestNormalizeSiteDomain：域名归一的取值表。
//
// 这些形态都来自扩展的真实调用点：`eagleBridgeSiteStatus` 传的是
// `new URL(pageUrl).hostname`（已归一），但 `sourceClick` 与桌面端自身的调用点
// 可能把整条 URL 或带端口的 host 传进来。
func TestNormalizeSiteDomain(t *testing.T) {
	cases := map[string]string{
		"example.com":                    "example.com",
		"  Example.COM  ":                "example.com",
		"example.com:8443":               "example.com",
		"https://example.com/path?q=1":   "example.com",
		"http://user@example.com:8080/a": "user@example.com",
		"[::1]:8080":                     "::1",
		"":                               "",
		"   ":                            "",
	}
	for input, want := range cases {
		if got := normalizeSiteDomain(input); got != want {
			t.Errorf("normalizeSiteDomain(%q) 应为 %q，实际 %q", input, want, got)
		}
	}

	// 超长输入按"未给域名"处理：截断出来的域名会匹配到别的站点。
	long := make([]byte, maxSiteDomainRunes+1)
	for i := range long {
		long[i] = 'a'
	}
	if got := normalizeSiteDomain(string(long)); got != "" {
		t.Fatalf("超长域名应返回空串，实际长度 %d", len(got))
	}
}
