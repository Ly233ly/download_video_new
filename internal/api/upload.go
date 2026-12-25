package api

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// 浏览器中转（P6，[04 §2.5]）的请求体与三个 handler。
//
// 为什么单独一个文件：这三条端点的形状与其余端点不同——分片是**裸字节**、
// 错误响应可能多带一个 `received`、请求体上限是 [03 §4.6] 的 1 MB 而不是
// [03 §4.5] 的 256 KB。塞回 handlers.go 会让那个文件的"参数解析 → 调用 →
// 序列化"三行形状失效。

// uploadBeginBody 是 `PUT /api/upload` 的请求体（[04 §2.5]）。
type uploadBeginBody struct {
	PlanID        string `json:"planId"`
	Track         string `json:"track"`
	DeclaredBytes int64  `json:"declaredBytes"`
	ContentType   string `json:"contentType"`
	SourceURL     string `json:"sourceUrl"`
}

// uploadEndBody 是 `DELETE /api/upload` 的请求体（[04 §2.5]）。
type uploadEndBody struct {
	PlanID string `json:"planId"`
	Track  string `json:"track"`
	State  string `json:"state"`
	// Reason 可选：仅 `aborted` 时用于诊断，**只写日志**（[05 §4.4.3]）。
	Reason string `json:"reason"`
}

// handleUploadBegin 处理 `PUT /api/upload`：开始或恢复一条轨道的中转会话。
//
// 幂等：同一条轨道重复 PUT 返回**已经收到的字节数**，扩展据此续传
// （[04 §2.5] 的断点续传约定）。
func (s *Server) handleUploadBegin(w http.ResponseWriter, r *http.Request) {
	var body uploadBeginBody
	if err := decodeJSON(r, &body); err != nil {
		s.writeDecodeError(w, r, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	view, err := s.service.UploadBegin(ctx, service.UploadBeginRequest{
		PlanID:        body.PlanID,
		Track:         body.Track,
		DeclaredBytes: body.DeclaredBytes,
		ContentType:   body.ContentType,
		SourceURL:     body.SourceURL,
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, view)
}

// handleUploadChunk 处理 `POST /api/upload`：追加一个分片。
//
// 分片是**裸字节**，桌面端只读一帧（[04 §2.5] 的 S6：不得把分片以上的数据
// 整体驻留内存）。请求体上限由 bodyLimitMiddleware 按 [03 §4.6] 的 1 MB 设好，
// 超限时 `io.ReadAll` 会拿到 `*http.MaxBytesError`，由 writeDecodeError 映射成 413。
func (s *Server) handleUploadChunk(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	planID := strings.TrimSpace(query.Get("planId"))
	track := strings.TrimSpace(query.Get("track"))
	offsetText := strings.TrimSpace(query.Get("offset"))
	if planID == "" || track == "" || offsetText == "" {
		markCode(r, CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	offset, err := strconv.ParseInt(offsetText, 10, 64)
	if err != nil || offset < 0 {
		markCode(r, CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}

	// 一帧一读：`http.MaxBytesReader`（见 bodyLimitMiddleware）在读到超限时
	// 立即出错，这里不再做第二层缓冲。
	data, err := io.ReadAll(r.Body)
	if err != nil {
		s.writeDecodeError(w, r, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	view, err := s.service.UploadChunk(ctx, service.UploadChunkRequest{
		PlanID: planID,
		Track:  track,
		Offset: offset,
		Data:   data,
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, view)
}

// handleUploadEnd 处理 `DELETE /api/upload`：结束一条轨道的会话。
//
// 两种状态（[04 §2.5]）：`complete` 表示字节传完、桌面端开始合并校验；
// `aborted` 表示浏览器侧主动中止，计划按 `upload_aborted` 结束。
func (s *Server) handleUploadEnd(w http.ResponseWriter, r *http.Request) {
	var body uploadEndBody
	if err := decodeJSON(r, &body); err != nil {
		s.writeDecodeError(w, r, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	view, err := s.service.UploadFinish(ctx, service.UploadFinishRequest{
		PlanID: body.PlanID,
		Track:  body.Track,
		State:  body.State,
		Reason: body.Reason,
	})
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, view)
}
