package wechat

import (
	"encoding/json"
	"io"
)

// feed.reason 的取值（[04 §5.3] 要求是枚举，但该节没有给出清单）：这里登记本进程
// 会产出的**闭集**，父进程只做展示与诊断，不得据此改绑定结论。
const (
	// FeedReasonActiveConfirmed：候选已知且 version 未过期，本进程接受为当前项。
	FeedReasonActiveConfirmed = "active_confirmed"
	// FeedReasonStaleVersion：候选已知，但 version 比当前绑定旧，拒绝回退。
	FeedReasonStaleVersion = "stale_version"
	// FeedReasonUnknownCandidate：候选未登记（页面还没提交媒体信息）。
	FeedReasonUnknownCandidate = "unknown_candidate"
)

// bridgeCandidateResponse 是 candidate 的应答体（[06 §4.1] 的应答契约）。
type bridgeCandidateResponse struct {
	Action    string          `json:"action"`
	Candidate BridgeCandidate `json:"candidate"`
}

// bridgeActiveResponse 是 active 的应答体：accepted 只表示"候选已知且 version 未过期"，
// **不等于**主进程已确认绑定（[06 §4.1]）。
type bridgeActiveResponse struct {
	Action    string          `json:"action"`
	Accepted  bool            `json:"accepted"`
	Candidate BridgeCandidate `json:"candidate"`
}

// bridgeDiagnosticResponse 是 diagnostic 的应答体（只有 action）。
type bridgeDiagnosticResponse struct {
	Action string `json:"action"`
}

// bridgePlan 是 download 应答里的计划摘要：bridge **只读** id 与 delivery
// （[06 §4.1] 的 download 行）。
type bridgePlan struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	Title    string `json:"title"`
	Delivery string `json:"delivery"`
}

// bridgeDownloadResponse 是 download 的应答体。
type bridgeDownloadResponse struct {
	Action string     `json:"action"`
	Plan   bridgePlan `json:"plan"`
}

// bridgeErrorBody 是失败应答体：非 2xx + {"action":"<原 action>","error":{...}}
// （[06 §4.1] 的最后一行）。message 不得含路径/URL/秘密。
type bridgeErrorBody struct {
	Action string           `json:"action"`
	Error  bridgeErrorEntry `json:"error"`
}

type bridgeErrorEntry struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// writeJSONResponse 写一条 200 JSON 应答（紧凑编码，单行）。
func writeJSONResponse(writer io.Writer, status int, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		writeSimpleResponse(writer, 500, "text/plain; charset=utf-8", "应答编码失败")
		return
	}
	writeResponse(writer, status, "application/json; charset=utf-8", body)
}

// writeBridgeError 按 [06 §4.1] 的失败行应答：状态码由错误码映射（一律非 2xx）。
func writeBridgeError(writer io.Writer, action string, reportErr *ReportError) {
	if reportErr == nil {
		reportErr = &ReportError{Code: CodeInternalError, Message: "捕获处理失败"}
	}
	body, err := json.Marshal(bridgeErrorBody{
		Action: action,
		Error:  bridgeErrorEntry{Code: reportErr.Code, Message: sanitizeMessage(reportErr.Message)},
	})
	if err != nil {
		writeSimpleResponse(writer, 500, "text/plain; charset=utf-8", "应答编码失败")
		return
	}
	writeResponse(writer, StatusForCode(reportErr.Code), "application/json; charset=utf-8", body)
}

// mustMarshal 把参数编码成 json.RawMessage（编码失败时退化成空对象）。
func mustMarshal(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("{}")
	}
	return encoded
}

// unmarshal 是 json.Unmarshal 的薄封装，避免调用处重复 import。
func unmarshal(raw json.RawMessage, target any) error {
	return json.Unmarshal(raw, target)
}
