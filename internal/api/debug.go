package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/debug"
)

// maxDebugCaptureBytes 是单条调试快照的上限：1 MB。
//
// 调试模式是用户显式开启的排障通道，扩展侧完整采集请求/响应头、Cookie、
// HTML、localStorage 与性能条目，再把快照裁剪到 960 KB（UTF-8 字节）以内
// （见 extension/js/debug-capture-logic.js 的 `MAX_SNAPSHOT_BYTES`）；
// 超出 1 MB 只可能是调用方不是本扩展、或载荷失控。注意快照**含完整敏感值**，
// 落盘文件只允许本地排障使用，不要分享或提交（[04 §2.7]、[12 §4.3]）。
// 在**读取前**设限（[01 §2.1.1] 的 S7）：读完再判断等于已经把整个体读进内存。
const maxDebugCaptureBytes = int64(debug.DefaultMaxEntryBytes)

// handleDebugCapture 是 `POST /api/debug/capture`：把扩展开关上送的页面快照
// 追加到 `%LOCALAPPDATA%\LiudiDownloader\debug\capture-YYYYMMDD.jsonl`
// （按大小切分、按天保留，见 internal/debug）。
//
// 边界（[04 §1.2]、[12 §4.3]、B-303、B-722）：
//   - 鉴权**沿用现有 middleware**：路由表里 gate=true，走 `originGate`
//     （无 Origin + `X-Liudi-Client: 1`，或 Origin 命中白名单）；它没有、
//     也不该有自己的认证分支；
//   - 请求体是**用户显式开启调试模式后完整采集的快照**（含 Cookie/Authorization/
//     签名 URL 等敏感值，见 [04 §2.7]）；本包不解析字段语义、不回显内容，
//     唯一的结构校验是"必须是 JSON 对象"，用于挡住误投的日志/表单；
//   - 拒绝路径不把请求体写日志：`logEvent` 只带 route/status/code 与非敏感细节；
//   - 不经过 Service：这里没有业务判断，也不产生下载计划。[04 §1.2] 的 G5
//     约束的是"业务规则只能在 Service"，调试快照是纯运维数据（类比日志）。
//
// 它不在 [04 §2.3] 的现行端点表里：属新增端点（契约变更需回填 docs/04 §2.3
// 与 docs/07 的 AD-3）。本实现的注释与测试已按表内端点的同样规格写，
// 便于文档补齐后逐条核对。
func (s *Server) handleDebugCapture(w http.ResponseWriter, r *http.Request) {
	// 04 §2.3.1：有请求体必须声明 JSON。这里**只要求前缀**（允许带 charset
	// 参数），与扩展侧 eagleBridgeApi 自动补的 `application/json` 一致。
	if rawType := strings.TrimSpace(r.Header.Get("Content-Type")); rawType != "" &&
		!strings.HasPrefix(strings.ToLower(rawType), "application/json") {
		markCode(r, CodeInvalidRequest)
		logEvent(r.Context(), slog.LevelWarn, "debug_capture_invalid_content_type",
			r.Method, s.routeOf(r), http.StatusBadRequest, CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}

	body := http.MaxBytesReader(w, r.Body, maxDebugCaptureBytes)
	raw, err := io.ReadAll(body)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			markCode(r, CodeRequestTooLarge)
			logEvent(r.Context(), slog.LevelWarn, "debug_capture_too_large",
				r.Method, s.routeOf(r), http.StatusRequestEntityTooLarge, CodeRequestTooLarge)
			writeError(w, http.StatusRequestEntityTooLarge, CodeRequestTooLarge, "")
			return
		}
		markCode(r, CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}

	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		// 空体、数组、字符串、数字、null 都不是一条快照：不落盘、不回显内容。
		markCode(r, CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}
	var entry map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entry); err != nil {
		markCode(r, CodeInvalidRequest)
		logEvent(r.Context(), slog.LevelWarn, "debug_capture_invalid_json",
			r.Method, s.routeOf(r), http.StatusBadRequest, CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}

	// G1（[04 §1.1]）：跨边界调用必须有预算。Append 是本地文件追加，正常在
	// 微秒级；预算存在是为了让"磁盘卡死"这类异常不把请求线程永久挂住。
	ctx, cancel := ctxWithRequestBudget(r.Context())
	defer cancel()

	result, err := s.debug.Append(ctx, raw)
	if err != nil {
		status := http.StatusInternalServerError
		code := CodeInternalError
		switch {
		case errors.Is(err, debug.ErrEntryTooLarge):
			status, code = http.StatusRequestEntityTooLarge, CodeRequestTooLarge
		case errors.Is(err, debug.ErrEmptyEntry):
			status, code = http.StatusBadRequest, CodeInvalidRequest
		}
		markCode(r, code)
		logEvent(r.Context(), slogLevelFor(status), "debug_capture_failed",
			r.Method, s.routeOf(r), status, code, "detail", err.Error())
		writeError(w, status, code, "")
		return
	}

	// 成功只记 Debug 级：默认日志级别下不产生噪声，需要排查时用 -debug 打开。
	logEvent(ctx, slog.LevelDebug, "debug_capture_written",
		r.Method, s.routeOf(r), http.StatusOK, "", "bytes", result.Bytes)

	writeData(w, map[string]any{
		"accepted": true,
		"bytes":    result.Bytes,
		"file":     result.File,
	})
}
