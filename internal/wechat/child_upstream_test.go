package wechat

import "testing"

// set_upstream 的协议行为（[04 §5.2]、[11 T-WX-22]、[06 §7.6.4] 第 4 步）。

// TestChild_SetUpstreamBeforeStartIsBadRequest 覆盖「子进程未运行 → capture_bad_request」。
func TestChild_SetUpstreamBeforeStartIsBadRequest(t *testing.T) {
	harness := newChildHarness(t, Options{CapturePort: 0})

	harness.send(t, map[string]any{
		"id":     21,
		"method": "set_upstream",
		"params": map[string]any{"upstream": "http://127.0.0.1:8080"},
	})
	assertErrorCode(t, harness.response(t, 21), CodeBadRequest)
}

// TestChild_SetUpstreamRejectsIllegalShapes 覆盖 [11 T-WX-22] 的四类形状错误。
//
// 这些情况下**不得**写系统代理（[06 §7.5] 的「子进程边界」行）。
func TestChild_SetUpstreamRejectsIllegalShapes(t *testing.T) {
	harness := newChildHarness(t, Options{CapturePort: 0})
	harness.startCapture(t)
	before := len(harness.backend.writes)

	cases := map[string]map[string]any{
		"非 http 协议":    {"upstream": "ftp://127.0.0.1:8080"},
		"缺端口":          {"upstream": "http://127.0.0.1"},
		"端口为 0":        {"upstream": "http://127.0.0.1:0"},
		"缺 upstream 键": {},
	}
	id := 30
	for name, params := range cases {
		harness.send(t, map[string]any{"id": id, "method": "set_upstream", "params": params})
		reply := harness.response(t, id)
		if reply["ok"] == true {
			t.Fatalf("%s：形状非法时必须失败", name)
		}
		errorBody, _ := reply["error"].(map[string]any)
		if errorBody["code"] != CodeUpstreamUnresolvable {
			t.Errorf("%s：错误码 = %v，期望 %q", name, errorBody["code"], CodeUpstreamUnresolvable)
		}
		id++
	}

	// params 不是对象：同属形状非法（[11 T-WX-22]）。
	harness.sendRaw(t, `{"id":95,"method":"set_upstream","params":[1,2]}`)
	assertErrorCode(t, harness.response(t, 95), CodeUpstreamUnresolvable)

	if len(harness.backend.writes) != before {
		t.Errorf("set_upstream 不得读写系统代理，写次数从 %d 变成 %d", before, len(harness.backend.writes))
	}
}

// TestChild_SetUpstreamSucceeds 覆盖合法形状（含空串 = 直连）与 state 事件。
func TestChild_SetUpstreamSucceeds(t *testing.T) {
	harness := newChildHarness(t, Options{CapturePort: 0})
	harness.startCapture(t)

	harness.send(t, map[string]any{
		"id":     41,
		"method": "set_upstream",
		"params": map[string]any{"upstream": "http://127.0.0.1:8080"},
	})
	reply := harness.response(t, 41)
	if reply["ok"] != true {
		t.Fatalf("合法上游必须成功: %v", reply)
	}
	result, ok := reply["result"].(map[string]any)
	if !ok || len(result) != 0 {
		t.Fatalf("result 必须是空对象（[04 §5.2]），实际 %v", reply["result"])
	}
	// 成功后要推一次 state（同 start / stop 的既有行为）。
	if event := harness.event(t, EventState); event["data"] == nil {
		t.Fatalf("set_upstream 成功后必须推 state 事件: %v", event)
	}

	// 空串 = 直连（PAC 指向直连时传空串，[06 §7.5]），同样成功。
	harness.send(t, map[string]any{"id": 42, "method": "set_upstream", "params": map[string]any{"upstream": ""}})
	if reply := harness.response(t, 42); reply["ok"] != true {
		t.Fatalf("空串（直连）必须成功: %v", reply)
	}
}

// TestChild_StateCarriesProxyStats 覆盖 [11 T-WX-23]：state.result 带十项计数，未运行时全 0。
func TestChild_StateCarriesProxyStats(t *testing.T) {
	harness := newChildHarness(t, Options{CapturePort: 0})

	// 未 start：十项全 0。
	harness.send(t, map[string]any{"id": 51, "method": "state", "params": map[string]any{}})
	stats := proxyStatsOf(t, harness.response(t, 51))
	for name, value := range stats {
		if value != float64(0) {
			t.Errorf("未运行时 %s = %v，期望 0", name, value)
		}
	}

	// start 之后仍然十项全 0（还没有任何代理流量）。
	harness.startCapture(t)
	harness.send(t, map[string]any{"id": 52, "method": "state", "params": map[string]any{}})
	stats = proxyStatsOf(t, harness.response(t, 52))
	if len(stats) != 10 {
		t.Fatalf("proxyStats 必须十项齐全，实际 %d 项: %v", len(stats), stats)
	}
	for name, value := range stats {
		if value != float64(0) {
			t.Errorf("空闲时 %s = %v，期望 0", name, value)
		}
	}
}

// proxyStatsOf 取出 state 应答里的 proxyStats 十项（断言键是否齐全）。
func proxyStatsOf(t *testing.T, reply map[string]any) map[string]any {
	t.Helper()
	if reply["ok"] != true {
		t.Fatalf("state 应成功: %v", reply)
	}
	result, ok := reply["result"].(map[string]any)
	if !ok {
		t.Fatalf("state 应答缺少 result: %v", reply)
	}
	stats, ok := result["proxyStats"].(map[string]any)
	if !ok {
		t.Fatalf("state.result 必须带 proxyStats（[04 §5.3]）: %v", result)
	}
	for _, key := range []string{
		"connectionsHandled", "activeConnections", "peakConnections", "rejectedConnections",
		"tlsIntercepted", "tlsFailed", "bridgeServed", "htmlInjected",
		"scriptsInstrumented", "upstreamFailures",
	} {
		if _, present := stats[key]; !present {
			t.Errorf("proxyStats 缺字段 %q（[04 §3.3.6.1] 十项缺一即失败）", key)
		}
	}
	return stats
}
