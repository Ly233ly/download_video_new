package wechat

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestDownloadBroker_RoundTrip 覆盖 [04 §5.7]：只带两个 ID、成功回执整理成 plan。
func TestDownloadBroker_RoundTrip(t *testing.T) {
	sent := make(chan Request, 1)
	broker := NewDownloadBroker(time.Second, func(request Request) error {
		sent <- request
		return nil
	})
	type outcome struct {
		receipt PlanReceipt
		err     *ProtoError
	}
	results := make(chan outcome, 1)
	go func() {
		receipt, err := broker.Request(context.Background(), "object-1234", "variant-1")
		results <- outcome{receipt: receipt, err: err}
	}()

	request := <-sent
	if request.Method != MethodDownloadRequest {
		t.Fatalf("方法名应为 downloadRequest，实际 %q", request.Method)
	}
	payload := string(request.Params)
	if strings.Contains(payload, "http") || strings.Contains(payload, "decode") ||
		strings.Contains(payload, "token") || strings.Contains(payload, "encfilekey") {
		t.Fatalf("downloadRequest 只能带两个 ID，实际含敏感内容：%s", payload)
	}
	var params DownloadRequestParams
	if err := json.Unmarshal(request.Params, &params); err != nil {
		t.Fatalf("参数解析失败: %v", err)
	}
	if params.ObjectID != "object-1234" || params.VariantID != "variant-1" {
		t.Fatalf("参数不符: %+v", params)
	}

	broker.Complete(request.ID, Response{
		ID:     request.ID,
		OK:     true,
		Result: mustMarshal(PlanReceipt{PlanID: "plan-1", Status: "queued", Title: "标题", Delivery: DeliveryEagle}),
	})

	got := <-results
	if got.err != nil {
		t.Fatalf("成功回执不应报错: %+v", got.err)
	}
	if got.receipt.PlanID != "plan-1" || got.receipt.Delivery != DeliveryEagle {
		t.Fatalf("回执不符: %+v", got.receipt)
	}
	if broker.InFlight() != 0 {
		t.Fatalf("完成后不得残留在途请求，实际 %d", broker.InFlight())
	}
}

// TestDownloadBroker_Timeout 覆盖 10 s 上限对应的超时码（这里用极短超时验证行为）。
func TestDownloadBroker_Timeout(t *testing.T) {
	broker := NewDownloadBroker(20*time.Millisecond, func(Request) error { return nil })
	_, protoError := broker.Request(context.Background(), "object-1234", "variant-1")
	if protoError == nil || protoError.Code != CodeDownloadTimeout {
		t.Fatalf("超时应返回 capture_download_timeout，实际 %+v", protoError)
	}
	if broker.InFlight() != 0 {
		t.Fatal("超时后不得残留在途请求")
	}
}

// TestDownloadBroker_DuplicateObjectRejected 覆盖「同一 objectId 只允许一个在途」。
func TestDownloadBroker_DuplicateObjectRejected(t *testing.T) {
	sent := make(chan Request, 2)
	broker := NewDownloadBroker(time.Second, func(request Request) error {
		sent <- request
		return nil
	})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = broker.Request(context.Background(), "object-1234", "variant-1")
	}()
	<-sent
	_, protoError := broker.Request(context.Background(), "object-1234", "variant-2")
	if protoError == nil {
		t.Fatal("同一 objectId 的第二个在途请求必须被拒绝")
	}
	broker.FailAll("测试结束")
	<-done
}

// TestDownloadBroker_FailAllUnblocks 覆盖「停止/退出/管道断开时不悬挂」。
func TestDownloadBroker_FailAllUnblocks(t *testing.T) {
	broker := NewDownloadBroker(5*time.Second, func(Request) error { return nil })
	done := make(chan *ProtoError, 1)
	go func() {
		_, err := broker.Request(context.Background(), "object-1234", "variant-1")
		done <- err
	}()
	for broker.InFlight() == 0 {
		time.Sleep(time.Millisecond)
	}
	broker.FailAll("捕获已停止")
	select {
	case err := <-done:
		if err == nil || err.Code != CodeInternalError {
			t.Fatalf("停止应让在途请求失败，实际 %+v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("FailAll 之后在途请求必须立即返回，不得悬挂")
	}
}

// TestDownloadBroker_UnknownDeliveryFallsBackToLocal 覆盖 B-720：不得先承诺 Eagle。
func TestDownloadBroker_UnknownDeliveryFallsBackToLocal(t *testing.T) {
	sent := make(chan Request, 1)
	broker := NewDownloadBroker(time.Second, func(request Request) error {
		sent <- request
		return nil
	})
	results := make(chan PlanReceipt, 1)
	go func() {
		receipt, err := broker.Request(context.Background(), "object-1234", "variant-1")
		if err != nil {
			t.Errorf("在途请求不应失败: %+v", err)
		}
		results <- receipt
	}()
	request := <-sent
	broker.Complete(request.ID, Response{
		ID:     request.ID,
		OK:     true,
		Result: mustMarshal(PlanReceipt{PlanID: "plan-1", Delivery: "cloud"}),
	})
	select {
	case receipt := <-results:
		if receipt.Delivery != DeliveryLocal {
			t.Fatalf("未知 delivery 必须按 local 处理（不得先承诺 Eagle），实际 %q", receipt.Delivery)
		}
	case <-time.After(time.Second):
		t.Fatal("回执未被路由到等待方")
	}
}

// TestReceiptFromResponse 覆盖失败回执与 message 脱敏。
func TestReceiptFromResponse(t *testing.T) {
	_, protoError := receiptFromResponse(Response{
		OK:    false,
		Error: &ProtoError{Code: CodePlanRejected, Message: "下载失败 https://cdn.example.test/a?token=1"},
	})
	if protoError == nil || protoError.Code != CodePlanRejected {
		t.Fatalf("失败回执应带父进程的错误码，实际 %+v", protoError)
	}
	if strings.Contains(protoError.Message, "http") || strings.Contains(protoError.Message, "token") {
		t.Fatalf("message 不得含 URL/签名：%q", protoError.Message)
	}
	if _, err := receiptFromResponse(Response{OK: true, Result: mustMarshal(PlanReceipt{})}); err == nil {
		t.Fatal("缺少 planId 的回执必须按失败处理（bridge 只认 plan.id）")
	}
}

// TestSanitizeMessage 覆盖路径与 URL 的兜底脱敏（G2、G3）。
func TestSanitizeMessage(t *testing.T) {
	cleaned := sanitizeMessage("打开 C:\\\\Users\\\\me\\\\Downloads\\\\a.mp4 失败，地址 https://x.test/a?t=1 已拒绝")
	if strings.Contains(cleaned, "C:\\\\Users") || strings.Contains(cleaned, "https://") {
		t.Fatalf("脱敏失败：%q", cleaned)
	}
	if cleaned == "" {
		t.Fatal("脱敏后仍要有可展示文案")
	}
}
