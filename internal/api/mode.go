package api

import (
	"context"
	"net/http"
)

// 本文件实现 `/api/mode`（[04 §2.3]）：**浏览器下载模式**的读写。
//
// 为什么它必须存在（而不是留 501）：扩展弹窗里的"浏览器下载模式"开关通过它
// 落库，而桌面端 `resolveMediaKind`（plans_validate.go:243）在**创建计划**时读的
// 正是同一个键。缺了写路径，开关在界面上会翻过去、库里却永远是旧值 —— 用户看到
// "已开启"，真正下载时仍走桌面端出站获取，对握手校验严格的站点就是下载失败。
//
// 键名必须与 `service.settingBrowserDownloadMode`（plans.go:21）一致。
// 那里是未导出常量，这里重复一次字面量：两处不一致会让开关静默失效，
// 所以两边都带注释点名对方。
const settingBrowserDownloadMode = "browser_download_mode"

// modeState 是 `/api/mode` 的载荷（[04 §2.3]）：一律 JSON `bool`。
//
// 库里的形态是裸 `1`/`0`（[03 §2.4] 把该键定义为 int）：写入走
// `Service.SetSettingInt`，读取走 `Settings` 视图里的 `decodeBoolSetting`
// （settings.go:416）—— 它是 int ↔ bool 的唯一转换点，本文件不自己解析字面量。
type modeState struct {
	BrowserDownloadMode bool `json:"browserDownloadMode"`
}

// handleModeGet 是 `GET /api/mode`：回答当前的浏览器下载模式。
//
// 读取失败与"键不存在"同样按**关闭**处理：这是查询当前模式，不是校验输入。
// 数据库短暂不可用时把它答成"开启"会让下载走进需要浏览器会话的分支并失败
// （[05 §3.1] 的 browser 模式要求扩展中转字节）。
func (s *Server) handleModeGet(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	enabled := false
	if s.service != nil {
		if view, err := s.service.Settings(ctx); err == nil {
			enabled = view.BrowserDownloadMode
		}
	}
	writeData(w, modeState{BrowserDownloadMode: enabled})
}

// handleModePost 是 `POST /api/mode`：写入浏览器下载模式。
//
// 请求体是 `{browserDownloadMode: bool}`，与 GET 的载荷同形 —— 扩展的
// `eagleBridgeWriteMode`（eagle-bridge.js:760-766）两种方法共用一个解析路径。
//
// 落库必须是**裸数字** `1`/`0`（`SetSettingInt`）：该键在 [03 §2.4] 里是 int，
// 而 `settingInt` 在创建计划的热路径上按整数解析它。写成带引号的 `"1"` 会让
// 浏览器下载模式静默失效（实测症状：GET 回答 true，建计划仍是 `direct`）。
func (s *Server) handleModePost(w http.ResponseWriter, r *http.Request) {
	var body modeState
	if err := decodeJSON(r, &body); err != nil {
		s.writeDecodeError(w, r, err)
		return
	}

	value := 0
	if body.BrowserDownloadMode {
		value = 1
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	if s.service != nil {
		if err := s.service.SetSettingInt(ctx, settingBrowserDownloadMode, value); err != nil {
			s.writeServiceError(w, r, err)
			return
		}
	}
	writeData(w, modeState{BrowserDownloadMode: body.BrowserDownloadMode})
}
