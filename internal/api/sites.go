package api

import (
	"net/http"
	"strings"
)

// 本文件是 `/api/sites` 的第一阶段实现（[04 §2.3] 的站点开关端点）。
//
// 为什么现在必须实现它（而不是继续返回 501）：扩展在**每一次候选上报**前都会
// 问一次站点状态——`extension/js/eagle-bridge.js` 的 `eagleBridgeCandidate`
// 里 `const state = await eagleBridgeSiteStatus(domain)` 之后紧跟
// `if (!state?.enabled) return;`。该调用在 501 时抛错，被同一函数的 try/catch
// 静默吞掉 → **候选永不入队** → 界面里没有可下载的媒体。
// 实测证据（`%LOCALAPPDATA%\LiudiDownloader\logs\liudi.log`，2026-10-08）：
// 连续 214 条 `POST /api/sites status=501 code=not_implemented origin_present=true`。
//
// 本阶段**不引入站点规则表**：桌面端阶段 2 没有"按域名禁用"的持久化需求
// （[03 §2.1] 的 `plans` 表没有站点列），而扩展需要的只是"这个域现在能不能抓"。
// 因此 GET 恒定回答"可以"，POST 只回显本次设置并从缓存侧生效
// ——扩展在 POST 后会自己清掉本地站点缓存（`eagleBridgeSiteCache.delete`）。
//
// **已知缺口（下一阶段接线时补）**：POST 的 `enabled=false` 当前**不落盘**，
// 重启后回到"全部允许"。补法是给 Service 加一对站点开关读写方法并由本包转发
// （Handler 不自己存状态：[04 §1.2] 的 G5）。

// maxSiteDomainRunes 是域名长度上限（[03 §4.5] 的地址类字段同量级）。
//
// 它挡的是"把一整条 URL 或超长串当域名发过来"：域名本身有 DNS 的 253 字节
// 硬上限，这里取 253 个字符与之一致，超出的按未给域名处理（不做截断——
// 截断出来的域名会匹配到别的站点）。
const maxSiteDomainRunes = 253

// siteStatus 是 `GET /api/sites` 的响应（[04 §2.3]）。
//
// 字段名跟着**扩展的读法**走：`eagleBridgeCandidate` 判的是 `state?.enabled`。
// 多给的 `domain` 是回显规范化结果，便于在扩展侧直接建缓存键。
type siteStatus struct {
	Enabled bool   `json:"enabled"`
	Domain  string `json:"domain"`
}

// siteUpdate 是 `POST /api/sites` 的请求体。
//
// `includeSubdomains` 目前**不参与判定**：没有规则表就没有"哪些子域被覆盖"
// 这个事实。保留字段是为了让扩展的载荷能被完整解析，并把缺口写在契约里。
type siteUpdate struct {
	Domain            string `json:"domain"`
	Enabled           *bool  `json:"enabled"`
	IncludeSubdomains *bool  `json:"includeSubdomains"`
}

// handleSitesGet 是 `GET /api/sites`：回答"这个域现在能不能抓"。
//
// 恒为 `enabled: true` 的理由见文件头：本阶段没有禁用规则，而返回
// `enabled: false` 会让扩展把每一次候选都标成 `site_disabled` 丢弃
// ——正是修复前 501 造成的同一个后果。
func (s *Server) handleSitesGet(w http.ResponseWriter, r *http.Request) {
	writeData(w, siteStatus{
		Enabled: true,
		Domain:  normalizeSiteDomain(r.URL.Query().Get("domain")),
	})
}

// handleSitesPost 是 `POST /api/sites`：接受一次站点开关设置。
//
// 只做**回显**（见文件头的已知缺口），因此它不读也不写任何持久状态：
// 这样它不需要 Origin 之外的任何校验，也不会因为并发写产生竞态。
// 请求体非法（非 JSON）仍按统一规则报 `invalid_request`（[04 §2.4]）。
func (s *Server) handleSitesPost(w http.ResponseWriter, r *http.Request) {
	var body siteUpdate
	if err := decodeJSON(r, &body); err != nil {
		s.writeDecodeError(w, r, err)
		return
	}

	enabled := true
	if body.Enabled != nil {
		enabled = *body.Enabled
	}
	writeData(w, siteStatus{
		Enabled: enabled,
		Domain:  normalizeSiteDomain(body.Domain),
	})
}

// normalizeSiteDomain 归一化域名字符串：去空白、去端口、转小写。
//
// 与 `service.normalizeHostname`（[03 §4.1]）的区别：这里**不做 IDNA 与长度校验**
// ——站点状态查询是只读问答，非法域名只需回答"允许"并由后续的地址校验拦住
// （[05 §3.2] 的 `invalid_url`）。在这里复制一份域名校验会变成第二处事实。
func normalizeSiteDomain(raw string) string {
	domain := strings.ToLower(strings.TrimSpace(raw))
	if domain == "" {
		return ""
	}
	// 去掉可能被带上的协议与路径：扩展偶尔会把整条 URL 当域名发过来。
	if _, after, found := strings.Cut(domain, "://"); found {
		domain = after
	}
	if index := strings.IndexAny(domain, "/?#"); index >= 0 {
		domain = domain[:index]
	}
	// 去端口。IPv6 与主机名必须分开处理，否则 `[::1]:8080` 会被切在第 1 个冒号上：
	// 带方括号时端口在 `]` 之后（且 `]` 之后的都是端口），否则端口在第 1 个冒号处
	// （`user@example.com:8080` 这类带用户信息的形态也要正确得到 `user@example.com`）。
	if close := strings.Index(domain, "]"); close >= 0 {
		domain = domain[:close]
	} else if host, _, found := strings.Cut(domain, ":"); found {
		domain = host
	}
	domain = strings.Trim(domain, "[]")
	if len([]rune(domain)) > maxSiteDomainRunes {
		return ""
	}
	return domain
}
