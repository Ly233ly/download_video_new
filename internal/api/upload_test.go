package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/media"
	"github.com/Ly233ly/download_video_new/internal/service"
)

// 浏览器中转（P6，[04 §2.5]）的协议层测试。
//
// 本包只负责三件事：把请求解析成 Service 入参、把结果序列化成信封、
// 把错误原样转成错误码（含 offset 不匹配时多带的 `received`）。
// 会话、上限、完整性校验的规则属于 internal/service，不在这里测。

// doRawRequest 发一个**非 JSON** 请求。
//
// 分片是裸字节（[04 §2.5]）：它的 Content-Type 是 application/octet-stream，
// 用 doRequest 会被塞成 application/json，测不到真实的协议形状。
func doRawRequest(t *testing.T, handler http.Handler, method, target, origin, contentType string, body []byte) (*http.Response, []byte) {
	t.Helper()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()

	payload, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("读取响应体失败: %v", err)
	}
	return res, payload
}

// offsetError 复刻 `internal/service` 里 offsetMismatchError 的对外形状：
// 它是唯一同时实现 `Code()` / `Message()` / `Received()` 的错误
// （[04 §2.5] 的 `upload_offset_mismatch`）。真实类型未导出，所以这里复刻。
type offsetError struct {
	received int64
}

func (e *offsetError) Error() string   { return service.CodeUploadOffsetMismatch }
func (e *offsetError) Code() string    { return service.CodeUploadOffsetMismatch }
func (e *offsetError) Message() string { return "上传偏移不匹配" }
func (e *offsetError) Received() int64 { return e.received }

// TestUploadBegin_ReturnsReceivedForResume：PUT 的返回必须含 `received`。
//
// 这个字段是断点续传的全部依据（[04 §2.5]）：扩展重试时从它开始续，
// 少写它就等于每次重试都从头传一遍。
func TestUploadBegin_ReturnsReceivedForResume(t *testing.T) {
	svc := &stubService{
		uploadBeginView: service.UploadSessionView{
			File:     `C:\Users\dsh\AppData\Local\Temp\p_1\video.bin`,
			Received: 4096,
		},
	}
	_, handler := newServer(t, svc)

	body, err := json.Marshal(map[string]any{
		"planId":        "p_1",
		"track":         "video",
		"declaredBytes": 8192,
		"contentType":   "video/mp4",
		"sourceUrl":     "https://example.invalid/a.mp4",
	})
	if err != nil {
		t.Fatalf("序列化请求体失败: %v", err)
	}

	res, payload := doRequest(t, handler, http.MethodPut, PathUpload, testOrigin, body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200；响应 %s", res.StatusCode, payload)
	}

	var view struct {
		File     string `json:"file"`
		Received int64  `json:"received"`
	}
	if err := json.Unmarshal(decodeSuccess(t, payload), &view); err != nil {
		t.Fatalf("解析返回失败: %v", err)
	}
	if view.Received != 4096 {
		t.Errorf("received = %d，期望 4096", view.Received)
	}
	if !strings.HasSuffix(view.File, "video.bin") {
		t.Errorf("file = %q，期望指向轨道文件", view.File)
	}
}

// TestUploadBegin_ForwardsServiceError：Service 的拒绝必须原样转发成错误码。
func TestUploadBegin_ForwardsServiceError(t *testing.T) {
	svc := &stubService{uploadBeginErr: errCoded(service.CodePlanStateChanged, "计划已结束")}
	_, handler := newServer(t, svc)

	body, _ := json.Marshal(map[string]any{"planId": "p_1", "track": "main", "declaredBytes": 1})
	res, payload := doRequest(t, handler, http.MethodPut, PathUpload, testOrigin, body)
	if res.StatusCode == http.StatusOK {
		t.Fatalf("失败请求返回了 200：%s", payload)
	}
	if got := decodeError(t, payload); got.Code != service.CodePlanStateChanged {
		t.Errorf("code = %q，期望 %q", got.Code, service.CodePlanStateChanged)
	}
}

// TestUploadChunk_RequiresQueryParameters：三条 query 缺一不可（[04 §2.5]）。
func TestUploadChunk_RequiresQueryParameters(t *testing.T) {
	cases := []struct {
		name   string
		target string
	}{
		{"缺 planId", PathUpload + "?track=video&offset=0"},
		{"缺 track", PathUpload + "?planId=p_1&offset=0"},
		{"缺 offset", PathUpload + "?planId=p_1&track=video"},
		{"offset 非法", PathUpload + "?planId=p_1&track=video&offset=abc"},
		{"offset 为负", PathUpload + "?planId=p_1&track=video&offset=-1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, handler := newServer(t, &stubService{})
			res, payload := doRawRequest(t, handler, http.MethodPost, tc.target, testOrigin, "application/octet-stream", []byte("xx"))
			if res.StatusCode != http.StatusBadRequest {
				t.Fatalf("状态码 = %d，期望 400；响应 %s", res.StatusCode, payload)
			}
			if got := decodeError(t, payload); got.Code != CodeInvalidRequest {
				t.Errorf("code = %q，期望 %q", got.Code, CodeInvalidRequest)
			}
		})
	}
}

// TestUploadChunk_AppendsAndReturnsReceived：正常分片回 `received`。
func TestUploadChunk_AppendsAndReturnsReceived(t *testing.T) {
	svc := &stubService{uploadChunkView: service.UploadChunkView{Received: 1024}}
	_, handler := newServer(t, svc)

	target := PathUpload + "?planId=p_1&track=video&offset=0"
	res, payload := doRawRequest(t, handler, http.MethodPost, target, testOrigin, "application/octet-stream", bytes.Repeat([]byte("a"), 1024))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200；响应 %s", res.StatusCode, payload)
	}

	var view struct {
		Received int64 `json:"received"`
	}
	if err := json.Unmarshal(decodeSuccess(t, payload), &view); err != nil {
		t.Fatalf("解析返回失败: %v", err)
	}
	if view.Received != 1024 {
		t.Errorf("received = %d，期望 1024", view.Received)
	}
}

// TestUploadChunk_OffsetMismatchCarriesReceived：偏移不匹配必须带回
// **已接收字节数**（[04 §2.5]）。
//
// 这是整个中断续传协议里唯一需要额外字段的错误：没有它，扩展只能把
// 整个文件从头重传——那正是这个端点的设计要避免的。
func TestUploadChunk_OffsetMismatchCarriesReceived(t *testing.T) {
	svc := &stubService{uploadChunkErr: &offsetError{received: 500}}
	_, handler := newServer(t, svc)

	target := PathUpload + "?planId=p_1&track=video&offset=1024"
	res, payload := doRawRequest(t, handler, http.MethodPost, target, testOrigin, "application/octet-stream", []byte("tail"))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("状态码 = %d，期望 400；响应 %s", res.StatusCode, payload)
	}

	var envelope struct {
		OK    bool `json:"ok"`
		Error struct {
			Code     string `json:"code"`
			Message  string `json:"message"`
			Received *int64 `json:"received"`
		} `json:"error"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("错误响应不是合法 JSON: %v（原文 %q）", err, payload)
	}
	if envelope.OK {
		t.Fatalf("失败响应 ok 应为 false：%q", payload)
	}
	if envelope.Error.Code != service.CodeUploadOffsetMismatch {
		t.Errorf("code = %q，期望 %q", envelope.Error.Code, service.CodeUploadOffsetMismatch)
	}
	if envelope.Error.Received == nil {
		t.Fatalf("错误响应缺少 received 字段：%q", payload)
	}
	if *envelope.Error.Received != 500 {
		t.Errorf("received = %d，期望 500", *envelope.Error.Received)
	}
}

// TestUploadChunk_RejectsOversizedBody：单帧超过 1 MB 时按体积上限 413，
// 而不是被当成普通错误 400（[03 §4.6]）。
//
// 这条**必须**在 HTTP 层验证：上限正是由 bodyLimitMiddleware 按路径放行的，
// 换成 256 KB 就会在合法分片上误报。
func TestUploadChunk_RejectsOversizedBody(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	target := PathUpload + "?planId=p_1&track=video&offset=0"
	oversized := bytes.Repeat([]byte("a"), int(media.UploadChunkLimit)+1)
	res, payload := doRawRequest(t, handler, http.MethodPost, target, testOrigin, "application/octet-stream", oversized)
	if res.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("状态码 = %d，期望 413；响应 %s", res.StatusCode, payload)
	}
}

// TestUploadFinish_CompleteAndAborted：两种终态的返回形状。
func TestUploadFinish_CompleteAndAborted(t *testing.T) {
	svc := &stubService{uploadFinishView: service.UploadFinishView{OK: true}}
	_, handler := newServer(t, svc)

	for _, state := range []string{"complete", "aborted"} {
		t.Run(state, func(t *testing.T) {
			body, _ := json.Marshal(map[string]any{"planId": "p_1", "track": "video", "state": state})
			res, payload := doRequest(t, handler, http.MethodDelete, PathUpload, testOrigin, body)
			if res.StatusCode != http.StatusOK {
				t.Fatalf("状态码 = %d，期望 200；响应 %s", res.StatusCode, payload)
			}
			var view struct {
				OK bool `json:"ok"`
			}
			if err := json.Unmarshal(decodeSuccess(t, payload), &view); err != nil {
				t.Fatalf("解析返回失败: %v", err)
			}
			if !view.OK {
				t.Errorf("ok = false，期望 true")
			}
		})
	}
}

// TestUpload_RequiresOriginGate：三条端点都在 Origin 闸门之内（gate=true）。
//
// 它们会往本地磁盘写字节，绝不能像 /health 那样免校验（[04 §2.2]）。
func TestUpload_RequiresOriginGate(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	body, _ := json.Marshal(map[string]any{"planId": "p_1", "track": "main", "declaredBytes": 1})
	res, payload := doRequest(t, handler, http.MethodPut, PathUpload, "", body)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("状态码 = %d，期望 403；响应 %s", res.StatusCode, payload)
	}
}

// TestUploadFinish_ForwardsReason：可选的 `reason` 必须原样交给 Service
// （它只写日志，[05 §4.4.3]）——handler 丢字段的话，扩展报上来的失败原因就查不到了。
func TestUploadFinish_ForwardsReason(t *testing.T) {
	svc := &stubService{uploadFinishView: service.UploadFinishView{OK: true}}
	_, handler := newServer(t, svc)

	body, _ := json.Marshal(map[string]any{
		"planId": "p_1", "track": "video", "state": "aborted", "reason": "媒体地址返回 403",
	})
	res, payload := doRequest(t, handler, http.MethodDelete, PathUpload, testOrigin, body)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200；响应 %s", res.StatusCode, payload)
	}
	if svc.uploadFinishReq.State != "aborted" {
		t.Errorf("state = %q，期望 aborted", svc.uploadFinishReq.State)
	}
	if svc.uploadFinishReq.Reason != "媒体地址返回 403" {
		t.Errorf("reason = %q，期望原样转发", svc.uploadFinishReq.Reason)
	}
}
