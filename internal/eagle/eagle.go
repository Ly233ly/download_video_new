// Package eagle 是 Eagle 本机 API 的最小客户端（阶段 4，[02 B-211]/[08]）。
//
// 设计边界（照 [05 §3.1] 与 [02 B-503]）：
//
//   - **只连本机**：Eagle 的本地 HTTP 服务固定监听 127.0.0.1:41595，客户端拒绝
//     任何非回环地址，避免把文件路径当成 SSRF 入口。
//   - **不可用不是错误**：Eagle 是可选软件；`Available` 在没装/没启动时返回 false，
//     调用方据此禁用补导入口并保留本机文件（B-211），不写"假装导入成功"的记录。
//   - **两代接口**：Eagle 新版本提供 `/api/v2/*`，旧版本只有 `/api/*`。客户端先打
//     v2，遇到 404/405 再回退旧接口；两条路径的语义等价（参考实现见 upstream
//     `src/idm_eagle_bridge/eagle.py`）。
package eagle

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// DefaultBaseURL 是 Eagle 本地服务的默认地址。
const DefaultBaseURL = "http://127.0.0.1:41595"

// 超时：探测要快（健康接口每 3 秒可被问一次，见 `healthProbeTimeout`），
// 导入允许稍长（Eagle 可能要读文件、生成缩略图）。
const (
	probeTimeout  = 2 * time.Second
	importTimeout = 8 * time.Second
)

// ErrUnavailable 表示 Eagle 没启动或本机接口不通。
var ErrUnavailable = errors.New("eagle unavailable")

// ErrEndpointUnavailable 表示 Eagle 在跑，但没有这个接口（版本过旧）。
var ErrEndpointUnavailable = errors.New("eagle endpoint unavailable")

// ErrImport 表示 Eagle 明确拒绝了这次导入（文件不存在、格式不支持等）。
var ErrImport = errors.New("eagle rejected import")

// Client 是 Eagle 本机 API 客户端。
type Client struct {
	baseURL string
	http    *http.Client
}

// Option 用于测试与少量定制。
type Option func(*Client)

// WithBaseURL 覆盖默认地址（只用于测试；生产必须留在 127.0.0.1）。
func WithBaseURL(base string) Option {
	return func(c *Client) { c.baseURL = strings.TrimRight(base, "/") }
}

// WithHTTPClient 注入 HTTP 客户端（测试用）。
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http = h }
}

// New 构造客户端。base URL 不是回环地址时 panic——这是编程错误，不是运行时状况：
// 生产装配只允许默认值，测试必须用 httptest 的本机地址。
func New(opts ...Option) *Client {
	c := &Client{baseURL: DefaultBaseURL, http: &http.Client{Timeout: probeTimeout}}
	for _, opt := range opts {
		opt(c)
	}
	if c.http == nil {
		c.http = &http.Client{Timeout: probeTimeout}
	}
	if err := assertLoopback(c.baseURL); err != nil {
		panic(fmt.Sprintf("eagle: 非回环地址 %q：%v", c.baseURL, err))
	}
	return c
}

// assertLoopback 校验 base URL 指向本机。
func assertLoopback(base string) error {
	parsed, err := url.Parse(base)
	if err != nil {
		return err
	}
	host := parsed.Hostname()
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("host %q 不是回环地址", host)
	}
	return nil
}

// Available 报告 Eagle 是否可用（[02 B-503] 的 `eagleAvailable` 来源）。
func (c *Client) Available(ctx context.Context) bool {
	_, err := c.appInfo(ctx)
	return err == nil
}

// AddFromPath 把一个本机文件导入 Eagle，返回 Eagle 条目 id（可能为空）。
func (c *Client) AddFromPath(ctx context.Context, filePath, website string) (string, error) {
	payload := map[string]any{
		"path":       filePath,
		"name":       fileStem(filePath),
		"tags":       []string{},
		"annotation": "",
	}
	if website != "" {
		payload["website"] = website
	}

	result, err := c.post(ctx, "/api/v2/item/add", "/api/item/addFromPath", payload)
	if err != nil {
		return "", err
	}
	data, _ := result["data"].(map[string]any)
	if id, ok := data["id"].(string); ok && id != "" {
		return id, nil
	}
	if id, ok := data["itemId"].(string); ok && id != "" {
		return id, nil
	}
	return "", nil
}

// UpdateSource 把条目来源网址补写进 Eagle（导入后才知道来源时的补写）。
func (c *Client) UpdateSource(ctx context.Context, itemID, sourceURL string) error {
	if itemID == "" || sourceURL == "" {
		return nil
	}
	_, err := c.post(ctx, "/api/v2/item/update", "/api/item/update", map[string]any{
		"id":  itemID,
		"url": sourceURL,
	})
	return err
}

// appInfo 读 Eagle 的应用信息；v2 缺失时回退旧接口。
func (c *Client) appInfo(ctx context.Context) (map[string]any, error) {
	result, err := c.get(ctx, "/api/v2/app/info", "/api/application/info")
	if err != nil {
		return nil, err
	}
	data, _ := result["data"].(map[string]any)
	return data, nil
}

// get 先打首选路径，遇到 404/405 回退备选路径。
func (c *Client) get(ctx context.Context, primary, fallback string) (map[string]any, error) {
	result, err := c.do(ctx, http.MethodGet, primary, nil)
	if errors.Is(err, ErrEndpointUnavailable) {
		return c.do(ctx, http.MethodGet, fallback, nil)
	}
	return result, err
}

// post 同 get，但用于写入类接口。
func (c *Client) post(ctx context.Context, primary, fallback string, payload map[string]any) (map[string]any, error) {
	result, err := c.do(ctx, http.MethodPost, primary, payload)
	if errors.Is(err, ErrEndpointUnavailable) {
		return c.do(ctx, http.MethodPost, fallback, payload)
	}
	return result, err
}

// do 发一次请求并把响应解成 {status, data, message}。
func (c *Client) do(ctx context.Context, method, path string, payload map[string]any) (map[string]any, error) {
	reqCtx, cancel := context.WithTimeout(ctx, importTimeout)
	defer cancel()

	var body io.Reader
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("%w: 编码请求失败", ErrImport)
		}
		body = bytes.NewReader(encoded)
	}

	req, err := http.NewRequestWithContext(reqCtx, method, c.baseURL+path, body)
	if err != nil {
		return nil, fmt.Errorf("%w: 构造请求失败", ErrImport)
	}
	req.Header.Set("Accept", "application/json")
	if payload != nil {
		req.Header.Set("Content-Type", "application/json; charset=utf-8")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		// 连不上 = 没启动/端口被占；对调用方来说都是"不可用"。
		return nil, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed {
		return nil, fmt.Errorf("%w: HTTP %d", ErrEndpointUnavailable, resp.StatusCode)
	}

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: 读取响应失败", ErrImport)
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("%w: HTTP %d", ErrImport, resp.StatusCode)
	}

	var result map[string]any
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, fmt.Errorf("%w: 响应不是 JSON", ErrImport)
	}
	if !statusOK(result["status"]) {
		message, _ := result["message"].(string)
		if message == "" {
			message = "Eagle 未接受该请求"
		}
		return nil, fmt.Errorf("%w: %s", ErrImport, message)
	}
	return result, nil
}

// statusOK 兼容 Eagle 两代接口的 `status`：`"success"` 或 `true`。
func statusOK(value any) bool {
	switch typed := value.(type) {
	case string:
		return strings.EqualFold(typed, "success")
	case bool:
		return typed
	default:
		return false
	}
}

// fileStem 取文件名（不含扩展名）。Windows 路径与 URL 混用时都能工作。
func fileStem(path string) string {
	normalized := strings.ReplaceAll(path, "\\", "/")
	base := normalized
	if index := strings.LastIndex(normalized, "/"); index >= 0 {
		base = normalized[index+1:]
	}
	if dot := strings.LastIndex(base, "."); dot > 0 {
		base = base[:dot]
	}
	if base == "" {
		return "未命名"
	}
	return base
}
