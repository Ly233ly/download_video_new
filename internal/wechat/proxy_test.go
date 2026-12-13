package wechat

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

// bridgeReply 是一条 bridge 应答的解析结果。
type bridgeReply struct {
	status int
	body   map[string]any
	raw    string
}

// performReport 直接驱动上报处理（不经过 TLS，只验证拦截层的行为）。
func performReport(t *testing.T, proxy *Proxy, target, body string) bridgeReply {
	t.Helper()
	client, server := net.Pipe()
	defer client.Close()
	head := requestHead{
		Method: "POST",
		Target: target,
		Proto:  "HTTP/1.1",
		Headers: []header{
			{Name: "Content-Type", Value: "application/json"},
			{Name: "Content-Length", Value: strconv.Itoa(len(body))},
			{Name: "User-Agent", Value: "MicroMessenger/1"},
		},
	}
	reader := bufio.NewReader(strings.NewReader(body))
	go func() {
		proxy.handleCandidateReport(server, reader, head)
		_ = server.Close()
	}()
	raw, err := io.ReadAll(client)
	if err != nil {
		t.Fatalf("读取应答失败: %v", err)
	}
	return parseBridgeReply(t, string(raw))
}

// readReply 拆出状态码与原始应答体（不做 JSON 解析，供资产投递等非 JSON 应答使用）。
func readReply(t *testing.T, raw string) (int, string) {
	t.Helper()
	separator := strings.Index(raw, "\r\n\r\n")
	if separator < 0 {
		t.Fatalf("应答头不完整: %q", raw)
	}
	lines := strings.Split(raw[:separator], "\r\n")
	fields := strings.Fields(lines[0])
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		t.Fatalf("状态码不合法: %q", lines[0])
	}
	return status, raw[separator+4:]
}

func parseBridgeReply(t *testing.T, raw string) bridgeReply {
	t.Helper()
	status, body := readReply(t, raw)
	reply := bridgeReply{status: status, raw: body}
	if body != "" {
		if err := json.Unmarshal([]byte(body), &reply.body); err != nil {
			t.Fatalf("应答体不是 JSON: %q", body)
		}
	}
	return reply
}

// TestProxy_CandidateResponseContract 覆盖 [06 §4.1] 的 candidate 行：
// 200 + {"action":"candidate","candidate":{variants}}，且与 candidate 事件同源。
func TestProxy_CandidateResponseContract(t *testing.T) {
	emitter := &recordingEmitter{}
	proxy := newTestProxy(t, nil, nil, emitter)
	reply := performReport(t, proxy, CandidatePath+"?token=sess01", sampleCandidateBody)
	if reply.status != 200 {
		t.Fatalf("candidate 应回 200，实际 %d（%s）", reply.status, reply.raw)
	}
	if reply.body["action"] != ActionCandidate {
		t.Fatalf("应答 action 不符: %v", reply.body["action"])
	}
	candidate, ok := reply.body["candidate"].(map[string]any)
	if !ok {
		t.Fatalf("candidate 应答缺少 candidate 对象: %s", reply.raw)
	}
	variants, ok := candidate["variants"].([]any)
	if !ok || len(variants) == 0 {
		t.Fatalf("candidate.variants 不得为空（否则页面提示没有可用质量）: %s", reply.raw)
	}
	if len(emitter.candidates) != 1 {
		t.Fatalf("应发出 1 个 candidate 事件，实际 %d", len(emitter.candidates))
	}
	event := emitter.candidates[0]
	if len(event.Variants) != len(variants) {
		t.Fatalf("应答与事件的档位数必须一致：%d != %d", len(variants), len(event.Variants))
	}
	for index, item := range variants {
		entry, ok := item.(map[string]any)
		if !ok {
			t.Fatalf("档位形状不符: %v", item)
		}
		if entry["id"] != event.Variants[index].ID {
			t.Fatalf("应答档位 id 必须与事件逐字一致：%v != %s", entry["id"], event.Variants[index].ID)
		}
		if quality, _ := entry["quality"].(string); quality == "" {
			t.Fatalf("bridge 视图缺少 quality（菜单会退化成自动质量）: %v", entry)
		}
	}
	if len(emitter.candidates[0].Media) == 0 {
		t.Fatal("事件必须带内存媒体信息")
	}
}

// TestProxy_ActiveResponseContract 覆盖 [06 §4.1] 的 active 行：
// accepted 只表示候选已知且 version 未过期，并发出 feed 事件。
func TestProxy_ActiveResponseContract(t *testing.T) {
	emitter := &recordingEmitter{}
	proxy := newTestProxy(t, nil, nil, emitter)
	performReport(t, proxy, CandidatePath+"?token=sess01", sampleCandidateBody)

	reply := performReport(t, proxy, CandidatePath+"?token=sess01", `{"action":"active","objectId":"object-1234","version":100}`)
	if reply.status != 200 {
		t.Fatalf("active 应回 200，实际 %d（%s）", reply.status, reply.raw)
	}
	if reply.body["accepted"] != true {
		t.Fatalf("首次激活应 accepted=true，实际 %v", reply.body["accepted"])
	}
	if _, ok := reply.body["candidate"].(map[string]any); !ok {
		t.Fatalf("active 应答必须带候选视图: %s", reply.raw)
	}
	if len(emitter.feeds) != 1 || !emitter.feeds[0].Bound {
		t.Fatalf("应发出 bound=true 的 feed 事件，实际 %+v", emitter.feeds)
	}

	stale := performReport(t, proxy, CandidatePath+"?token=sess01", `{"action":"active","objectId":"object-1234","version":50}`)
	if stale.status != 200 || stale.body["accepted"] != false {
		t.Fatalf("过期 version 必须 accepted=false，实际 %d %v", stale.status, stale.body["accepted"])
	}
	if len(emitter.feeds) != 2 || emitter.feeds[1].Bound {
		t.Fatalf("过期上报必须发 bound=false 的 feed 事件，实际 %+v", emitter.feeds)
	}
	if emitter.feeds[1].Reason != FeedReasonStaleVersion {
		t.Fatalf("过期上报的 reason 应为 %q，实际 %q", FeedReasonStaleVersion, emitter.feeds[1].Reason)
	}

	unknown := performReport(t, proxy, CandidatePath+"?token=sess01", `{"action":"active","objectId":"object-9999","version":100}`)
	if unknown.status < 400 {
		t.Fatalf("未登记的候选必须非 2xx，实际 %d", unknown.status)
	}
	errorBody, ok := unknown.body["error"].(map[string]any)
	if !ok || errorBody["code"] != CodeCandidateUnavailable {
		t.Fatalf("失败应答必须带稳定码: %s", unknown.raw)
	}
	if unknown.body["action"] != ActionActive {
		t.Fatalf("失败应答必须回填原 action: %s", unknown.raw)
	}
}

// TestProxy_DiagnosticContract 覆盖 [06 §4.1] 的 diagnostic 行与 reason 取值域。
func TestProxy_DiagnosticContract(t *testing.T) {
	emitter := &recordingEmitter{}
	proxy := newTestProxy(t, nil, nil, emitter)
	reply := performReport(t, proxy, CandidatePath+"?token=sess01", `{"action":"diagnostic","reason":"internal_api_observed","count":2}`)
	if reply.status != 200 || reply.body["action"] != ActionDiagnostic {
		t.Fatalf("diagnostic 应回 200 diagnostic，实际 %d %s", reply.status, reply.raw)
	}
	if len(emitter.diagnostics) != 1 || emitter.diagnostics[0].Count != 2 {
		t.Fatalf("应发出 1 条 diagnostic 事件，实际 %+v", emitter.diagnostics)
	}
	if proxy.registry.ObservationCount() != 2 {
		t.Fatalf("观察计数应累加 2，实际 %d", proxy.registry.ObservationCount())
	}
	bad := performReport(t, proxy, CandidatePath+"?token=sess01", `{"action":"diagnostic","reason":"made_up"}`)
	if bad.status != 400 {
		t.Fatalf("未登记的 reason 必须 400，实际 %d", bad.status)
	}
}

// TestProxy_SessionTokenAndReplay 覆盖 [06 §4.1] 的会话绑定与防重放。
func TestProxy_SessionTokenAndReplay(t *testing.T) {
	proxy := newTestProxy(t, nil, nil, nil)
	denied := performReport(t, proxy, CandidatePath+"?token=wrong", sampleCandidateBody)
	if denied.status != 403 {
		t.Fatalf("token 不符必须 403，实际 %d", denied.status)
	}
	errorBody, _ := denied.body["error"].(map[string]any)
	if errorBody["code"] != CodeSessionMismatch {
		t.Fatalf("token 不符应回 capture_session_mismatch，实际 %s", denied.raw)
	}
	missing := performReport(t, proxy, CandidatePath, sampleCandidateBody)
	if missing.status != 403 {
		t.Fatalf("缺少 token 必须 403，实际 %d", missing.status)
	}
	ok := performReport(t, proxy, CandidatePath+"?token=sess01", sampleCandidateBody)
	if ok.status != 200 {
		t.Fatalf("正确 token 应 200，实际 %d", ok.status)
	}
	// 会话变更后旧 token 立即失效（防重放）。
	proxy.session = "sess02"
	replayed := performReport(t, proxy, CandidatePath+"?token=sess01", sampleCandidateBody)
	if replayed.status != 403 {
		t.Fatalf("会话变更后旧 token 必须失效，实际 %d", replayed.status)
	}
}

// TestProxy_PayloadLimit 覆盖 256 KB 上限：超限拒绝、不截断。
func TestProxy_PayloadLimit(t *testing.T) {
	proxy := newTestProxy(t, nil, nil, nil)
	body := `{"action":"candidate","objectId":"object-1234","title":"` + strings.Repeat("x", MaxBridgeBodyBytes) + `"}`
	reply := performReport(t, proxy, CandidatePath+"?token=sess01", body)
	if reply.status != 413 {
		t.Fatalf("超过 256 KB 必须 413，实际 %d", reply.status)
	}
	errorBody, _ := reply.body["error"].(map[string]any)
	if errorBody["code"] != CodePayloadTooLarge {
		t.Fatalf("超限应回 capture_payload_too_large，实际 %s", reply.raw)
	}
	if proxy.registry.Count() != 0 {
		t.Fatal("超限请求不得登记候选")
	}
}

// TestProxy_BridgeScriptDelivery 覆盖本地投递：带正确 token 才给资产，且资产已绑定会话。
func TestProxy_BridgeScriptDelivery(t *testing.T) {
	proxy := newTestProxy(t, nil, nil, nil)
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		proxy.serveBridge(server, requestHead{Method: "GET", Target: BridgePath + "?token=sess01", Proto: "HTTP/1.1"})
		_ = server.Close()
	}()
	raw, err := io.ReadAll(client)
	if err != nil {
		t.Fatalf("读取应答失败: %v", err)
	}
	status, body := readReply(t, string(raw))
	if status != 200 {
		t.Fatalf("bridge.js 应 200，实际 %d", status)
	}
	if !strings.Contains(body, "sess01") || strings.Contains(body, SessionPlaceholder) {
		t.Fatal("投递的资产必须绑定当前会话且不残留占位符")
	}

	client2, server2 := net.Pipe()
	defer client2.Close()
	go func() {
		proxy.serveBridge(server2, requestHead{Method: "GET", Target: BridgePath + "?token=wrong", Proto: "HTTP/1.1"})
		_ = server2.Close()
	}()
	raw2, _ := io.ReadAll(client2)
	if status2, _ := readReply(t, string(raw2)); status2 != 403 {
		t.Fatalf("错误 token 必须 403，实际 %d", status2)
	}
}

// TestProxy_ConnectionLimit 覆盖 [06 §9] 的连接上限 128（不得调低）。
func TestProxy_ConnectionLimit(t *testing.T) {
	if MaxProxyConnections != 128 {
		t.Fatalf("连接上限必须是 128（[06 §9] 实测教训），实际 %d", MaxProxyConnections)
	}
	proxy := newTestProxy(t, nil, nil, nil)
	for index := 0; index < MaxProxyConnections; index++ {
		if !proxy.acquireSlot() {
			t.Fatalf("第 %d 个连接不应被拒绝", index+1)
		}
	}
	if proxy.acquireSlot() {
		t.Fatal("第 129 个连接必须被拒绝")
	}
	if rejected := func() int64 { _, _, value := proxy.Stats(); return value }(); rejected != 0 {
		t.Fatalf("拒绝计数应由连接循环统计，acquireSlot 本身不改计数（实际 %d）", rejected)
	}
	for index := 0; index < MaxProxyConnections; index++ {
		proxy.releaseSlot()
	}
	if active, _, _ := proxy.Stats(); active != 0 {
		t.Fatalf("全部释放后活跃连接应为 0，实际 %d", active)
	}
}

// TestProxy_MatchesHostPatterns 覆盖主机清单匹配（*. 只覆盖子域）。
func TestProxy_MatchesHostPatterns(t *testing.T) {
	proxy := newTestProxy(t, nil, nil, nil)
	cases := []struct {
		host   string
		tls    bool
		bypass bool
	}{
		{host: "page.example.test", tls: true},
		{host: "sub.page.example.test", tls: true},
		{host: "cdn.example.test", bypass: true},
		{host: "x.cdn.example.test", bypass: true},
		{host: "other.example.test"},
	}
	for _, item := range cases {
		if got := proxy.matchTLSHost(item.host); got != item.tls {
			t.Fatalf("%s 的 TLS 终止判定应为 %v，实际 %v", item.host, item.tls, got)
		}
		if got := proxy.matchBypassHost(item.host); got != item.bypass {
			t.Fatalf("%s 的绕过判定应为 %v，实际 %v", item.host, item.bypass, got)
		}
	}
}

// TestProxy_DownloadRoundTrip 覆盖 [04 §5.7]：等回执、只带两个 ID、只回 plan 四字段。
func TestProxy_DownloadRoundTrip(t *testing.T) {
	sent := make(chan Request, 1)
	broker := NewDownloadBroker(time.Second, func(request Request) error {
		sent <- request
		return nil
	})
	proxy := newTestProxy(t, nil, broker, nil)
	performReport(t, proxy, CandidatePath+"?token=sess01", sampleCandidateBody)
	variantID := proxy.registry.Snapshot()[0].Variants[0].ID

	reply := make(chan bridgeReply, 1)
	go func() {
		reply <- performReport(t, proxy, CandidatePath+"?token=sess01",
			`{"action":"download","objectId":"object-1234","variantId":"`+variantID+`"}`)
	}()

	request := <-sent
	if strings.Contains(string(request.Params), "http") {
		t.Fatalf("downloadRequest 不得带地址：%s", request.Params)
	}
	broker.Complete(request.ID, Response{
		ID:     request.ID,
		OK:     true,
		Result: mustMarshal(PlanReceipt{PlanID: "plan-9", Status: "queued", Title: "标题", Delivery: DeliveryLocal}),
	})

	got := <-reply
	if got.status != 200 {
		t.Fatalf("download 应 200，实际 %d（%s）", got.status, got.raw)
	}
	plan, ok := got.body["plan"].(map[string]any)
	if !ok {
		t.Fatalf("download 应答必须有 plan: %s", got.raw)
	}
	for _, field := range []string{"id", "status", "title", "delivery"} {
		if _, exists := plan[field]; !exists {
			t.Fatalf("plan 缺少字段 %s: %s", field, got.raw)
		}
	}
	if plan["delivery"] != DeliveryLocal {
		t.Fatalf("delivery 应按回执原样给 %q，实际 %v", DeliveryLocal, plan["delivery"])
	}
}

// TestProxy_DownloadTimeout 覆盖 10 s 上限：超时给 bridge 失败应答且不悬挂。
func TestProxy_DownloadTimeout(t *testing.T) {
	broker := NewDownloadBroker(20*time.Millisecond, func(Request) error { return nil })
	proxy := newTestProxy(t, nil, broker, nil)
	performReport(t, proxy, CandidatePath+"?token=sess01", sampleCandidateBody)
	variantID := proxy.registry.Snapshot()[0].Variants[0].ID
	reply := performReport(t, proxy, CandidatePath+"?token=sess01",
		`{"action":"download","objectId":"object-1234","variantId":"`+variantID+`"}`)
	if reply.status != 504 {
		t.Fatalf("超时应回 504，实际 %d", reply.status)
	}
	errorBody, _ := reply.body["error"].(map[string]any)
	if errorBody["code"] != CodeDownloadTimeout {
		t.Fatalf("超时应回 capture_download_timeout，实际 %s", reply.raw)
	}
}

// TestProxy_DownloadUnknownCandidate 覆盖候选失效时立即失败（不必等 10 s）。
func TestProxy_DownloadUnknownCandidate(t *testing.T) {
	broker := NewDownloadBroker(time.Second, func(Request) error {
		t.Fatal("候选未知时不得发起 downloadRequest")
		return nil
	})
	proxy := newTestProxy(t, nil, broker, nil)
	reply := performReport(t, proxy, CandidatePath+"?token=sess01",
		`{"action":"download","objectId":"object-1234","variantId":"v1"}`)
	if reply.status != 404 {
		t.Fatalf("候选未知应 404，实际 %d", reply.status)
	}
}
