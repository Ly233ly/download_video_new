package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// serviceAPI 是本包用到的 Service 方法集。
//
// 为什么用接口而不是直接把 `*service.Service` 写进 `Server` 字段：
//
//   - `*service.Service` **隐式**满足它（Go 的鸭子类型），生产装配一个字符都不用改；
//   - 测试可以注入替身（[12 §5] 要求覆盖错误响应格式与转发行为，而真造一个
//     Service 就要造数据库与业务规则——那既慢又把本包的测试变成集成测试）；
//   - 下面那条编译期断言把"Service 必须提供这些方法"钉死在编译期：
//     `internal/service` 少一个方法，本包立刻编译失败并点名到方法。
//
// 接口**只列本包真正调用的方法**（[12 §2]：接口是名词，按使用方需要定义），
// 多一个方法就会让"Service 该提供什么"的边界变模糊。
type serviceAPI interface {
	Health(ctx context.Context) (service.HealthView, error)
	PlanCreate(ctx context.Context, req service.CreatePlanRequest) (service.PlanView, error)
	PlanGet(ctx context.Context, id string) (service.PlanView, error)
	PlansList(ctx context.Context, statuses []string, offset, limit int) (service.Paged[service.PlanView], error)
	PlanStop(ctx context.Context, id string) (service.PlanView, error)
	PlanRetry(ctx context.Context, id string) (service.PlanView, error)
	PlanRemove(ctx context.Context, id string) error
	// PlanOpen 是 `/api/plan/open`（[04 §2.3.2]）：返回实际打开的 target。
	// 归属、存在性与状态判定都在 Service（Handler 只解析与转发）。
	PlanOpen(ctx context.Context, id, target string) (string, error)

	// RetryEagleImport 是 `/api/plan/import`（补导 Eagle，[04 §2.3]）：把已完成
	// 计划重新入队并立即跑一轮。是否已完成、Eagle 是否可用、是否已导入都在
	// Service 判定（与桌面端「导入 Eagle」按钮共用同一方法）。
	RetryEagleImport(ctx context.Context, id string) error

	// Setting 只在**装配期**用一次：读 `settings.extension_origin` 这个
	// 开发调试覆盖值（[04 §2.2]）。请求路径上不读它——Origin 判定因此不依赖
	// 数据库，数据库暂时不可用时也不会把已放行的调用方踢出去。
	Setting(ctx context.Context, key, fallback string) (string, error)

	// SetSettingInt 与 Settings 供 `/api/mode`（[04 §2.3]）读写
	// `browser_download_mode`：该键的写入方是**扩展弹窗**（B-220），桌面端设置页
	// 不回写它，所以它进不了 `SettingsPatch`（[04 §3.3.5] 的补丁只含桌面端可改的
	// 9 个键）。
	//
	// 写入必须用 **int** 版本：该键在 [03 §2.4] 里声明为 int，用字符串写入会落成
	// `"1"`（带引号），而读取方 `settingInt`（plans.go:425）按裸数字解析 ——
	// 开关会"界面翻了、行为没变"，这正是浏览器下载模式曾经失效的原因。
	//
	// 读取用 `Settings` 而不是 `Setting`：`decodeBoolSetting`（settings.go:416）是
	// [03 §2.4] → [04 §3.3.5] 的**唯一**转换点，`Setting` 只解字符串键，
	// 读裸数字会回退成空串。
	SetSettingInt(ctx context.Context, key string, value int) error
	Settings(ctx context.Context) (service.SettingsView, error)

	// 浏览器中转（P6，[04 §2.5]）的分片协议：开始/追加/结束。
	//
	// 三个方法都只做**会话与准入**；字节落盘、上限判定、完整性校验都在
	// Service 的会话表里（`internal/service/upload.go`），本包只转发。
	// 它们必须出现在这里而不是另开一个接口：`/api/upload` 与其余端点走
	// 同一条 Origin 闸门与同一份 Server 装配，另开接口只会让装配层多一处遗漏。
	UploadBegin(ctx context.Context, req service.UploadBeginRequest) (service.UploadSessionView, error)
	UploadChunk(ctx context.Context, req service.UploadChunkRequest) (service.UploadChunkView, error)
	UploadFinish(ctx context.Context, req service.UploadFinishRequest) (service.UploadFinishView, error)
}

// 编译期断言：真实的 `*service.Service` 必须满足上面的方法集。
//
// 它是本包与 Service 之间唯一的静态耦合点。断言失败时编译器会直接指出
// 缺哪个方法，而不是等到运行期返回一堆 500。
var _ serviceAPI = (*service.Service)(nil)

// 本文件的职责：**参数解析 → 调用 Service → 序列化结果**（[04 §1.2]）。
//
// 每个 handler 都不含业务判断：不做状态校验（"已完成的计划能不能停止"）、
// 不做重试决策（"这个错误该不该重试"）、不做降级逻辑——那些都在 Service 里，
// 违反即触犯 [04 §1.2] 的 G5 与 [01 §9] 的 N9。
//
// 三条所有 handler 共有的形状：
//
//  1. 一律用 `context.WithTimeout` 给 Service 调用一个有界预算（G1、
//     [01 §9] 的 N3/N4：无 context 的调用是禁止项）；
//  2. 一律经 `writeServiceError` 转发失败，码与消息都来自 Service；
//  3. 一律只调一个 Service 方法——需要两次调用才能完成的操作说明业务逻辑
//     泄漏到了 Handler 里。

// handleHealth 是 `GET /health`：健康与能力（[04 §2.3]）。
//
// **免 Origin 校验**（[04 §2.2] 的明确例外）：扩展在发现桌面端时还没有任何上下文，
// 且该端点的响应不含用户数据——它只回答"在不在、能不能用"。这也是
// `B-213`（找不到桌面端时给启动引导）与 `B-214`（低频重探）能工作的前提。
//
// `eagleAvailable` 由 Service 判定（[07 §3] 的 `AD-4`：能力字段全集是待确认项
// `04 I5`，阶段 2 回填）。本包**不自己探测 Eagle**——那会变成第二套业务逻辑。
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	view, err := s.service.Health(ctx)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, view)
}

// handlePlansList 是 `GET /api/plans`：计划列表（[04 §2.3]）。
//
// 入参与 [04 §3.2] 的 `PlansList` 同形：`{status[], offset, limit}`。
// 分页与状态过滤的**取值域判定**在 Service；本包只保证"参数是合法整数、
// 没超过 [03 §4.5] 的上限"。
func (s *Server) handlePlansList(w http.ResponseWriter, r *http.Request) {
	query, err := parseListQuery(r)
	if err != nil {
		markCode(r, CodeInvalidRequest)
		logEvent(r.Context(), slog.LevelWarn, "list_query_invalid",
			r.Method, s.routeOf(r), http.StatusBadRequest, CodeInvalidRequest,
			"detail", err.Error())
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	page, err := s.service.PlansList(ctx, query.statuses, query.offset, query.limit)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, page)
}

// handlePlanGet 是 `GET /api/plan`：单个计划详情（[04 §2.3]）。
func (s *Server) handlePlanGet(w http.ResponseWriter, r *http.Request) {
	id, ok := s.withPlanID(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	view, err := s.service.PlanGet(ctx, id)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, view)
}

// handlePlanCreate 是 `POST /api/plan`：创建下载计划（[04 §2.3]）。
//
// 请求体字段见 data.go（按 [03 §2.1] 的 `plans` 列与 [05 §3.1] 的入参表设计；
// [04 §7] 的 `I1` 回填后以文档为准）。
//
// 媒体地址校验、目标主机检查、容器与合并方式的合法性**全在 Service**
// （[05 §3.2] 的创建期校验表）。本包不预检，也不因为"看起来像本机地址"提前拒绝：
// 那会让 `blocked_local_target` 这类稳定码的归属从 Service 漂到 Handler。
func (s *Server) handlePlanCreate(w http.ResponseWriter, r *http.Request) {
	var body createPlanBody
	if err := decodeJSON(r, &body); err != nil {
		s.writeDecodeError(w, r, err)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	view, err := s.service.PlanCreate(ctx, body.toServiceRequest())
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, view)
}

// handlePlanStop 是 `POST /api/plan/stop`：停止（[04 §2.3]）。
//
// 停止后的状态写入、取消 context、产物清理全在 Service（[05 §10]，B-308 要求
// 完成状态不得覆盖取消状态）。本包不判断"当前状态能不能停"——那会绕过 Service
// 这个唯一业务入口（G5）。
func (s *Server) handlePlanStop(w http.ResponseWriter, r *http.Request) {
	id, ok := s.withPlanID(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	view, err := s.service.PlanStop(ctx, id)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, view)
}

// handlePlanRetry 是 `POST /api/plan/retry`：重试（[04 §2.3]）。
//
// "这个状态/错误码能不能重试"是 [05 §7.1]/[05 §7.2] 的业务规则，由 Service 判定
// 并返回 `plan_not_retryable`。本包**不**在这里读状态、也不看 `attempt_count`。
func (s *Server) handlePlanRetry(w http.ResponseWriter, r *http.Request) {
	id, ok := s.withPlanID(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	view, err := s.service.PlanRetry(ctx, id)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, view)
}

// handlePlanRemove 是 `POST /api/plan/remove`：删除记录（[04 §2.3]）。
//
// 删的是**记录**，不是文件：文件归属与删除许可由 Service 按 B-401/B-404 判定
// （"无法证明归属的文件永不删除"）。成功时 `data` 为 `null`，扩展只需判 `ok`。
func (s *Server) handlePlanRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := s.withPlanID(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	if err := s.service.PlanRemove(ctx, id); err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, nil)
}

// openPlanBody 是 `POST /api/plan/open` 的请求体（[04 §2.3.2]）。
//
// 两个字段都必填、**不设默认值**：调用方必须明确"打开文件"还是"打开所在目录"，
// 否则扩展的两种入口会共用同一个默认行为，用户分不清自己点的是哪个。
type openPlanBody struct {
	ID     string `json:"id"`
	Target string `json:"target"`
}

// handlePlanOpen 是 `POST /api/plan/open`：打开文件或所在目录（[04 §2.3.2]）。
//
// 归属校验、`final_path` 是否为空、文件是否还在、以及 `explorer.exe`/`rundll32.exe`
// 的调用都在 Service 与平台层（[05 §7.3] 的 `plan_file_missing` /
// `plan_file_not_owned` / `open_folder_unavailable`）。本包只做两件事：
// 校验请求体形态（400 `invalid_request`）、把结果照实写回。
//
// 成功响应 `data` 为 `{ "opened": true, "target": "file" | "folder" }`——
// 回填实际使用的 target，避免调用方以为自己传的生效了。
func (s *Server) handlePlanOpen(w http.ResponseWriter, r *http.Request) {
	var body openPlanBody
	if err := decodeJSON(r, &body); err != nil {
		s.writeDecodeError(w, r, err)
		return
	}
	id := strings.TrimSpace(body.ID)
	target := strings.TrimSpace(body.Target)
	if id == "" || (target != service.OpenTargetFile && target != service.OpenTargetFolder) {
		markCode(r, CodeInvalidRequest)
		writeError(w, http.StatusBadRequest, CodeInvalidRequest, "")
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	opened, err := s.service.PlanOpen(ctx, id, target)
	if err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, map[string]any{"opened": true, "target": opened})
}

// handlePlanImport 是 `POST /api/plan/import`：补导 Eagle（[04 §2.3]、A4）。
//
// 只做参数解析与转发：计划是否存在、是否已完成、Eagle 是否可用、是否已导入
// 都由 Service 判定（G5），与桌面端「导入 Eagle」按钮走同一个 `RetryEagleImport`。
func (s *Server) handlePlanImport(w http.ResponseWriter, r *http.Request) {
	id, ok := s.withPlanID(w, r)
	if !ok {
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), RequestTimeout)
	defer cancel()

	if err := s.service.RetryEagleImport(ctx, id); err != nil {
		s.writeServiceError(w, r, err)
		return
	}
	writeData(w, map[string]any{"queued": true})
}
