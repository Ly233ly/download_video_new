package ui

import (
	"context"
	"errors"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// 计划相关的绑定方法（[04 §3.2]）。
//
// 本层**只做参数校验与转发**（[04 §1.1] 的 G5、[01 §9] 的 N9）：状态校验、
// 重试决策、降级逻辑一律在 internal/service。所以这里应当一直很薄——
// 一旦出现"判断业务状态"的 if，就说明逻辑放错了层。

// PlansListRequest 是 PlansList 的入参（[04 §3.2] 的 `{status[], offset, limit}`）。
type PlansListRequest struct {
	// Statuses 为空表示不按状态过滤。
	Statuses []string `json:"statuses"`
	Offset   int      `json:"offset"`
	Limit    int      `json:"limit"`
}

// AppStatus 返回应用状态与能力（[04 §3.2]）。
//
// 绑定方法叫 `AppStatus`、业务侧叫 `Health`——同一件事的两个视角（一个面向
// 界面、一个面向 HTTP 的 `/health`），Service 只实现一次（[04 §1.2]）。
// 绑定方法的第一个参数**不得**是 `context.Context`：Wails v2 把它当作一个真实的
// 输入参数生成 JS 绑定（实测 v2.16.0：`WithCtx(ctx, req)` → `WithCtx(arg1, arg2)`），
// 而前端按"只有业务参数"调用，于是每次调用都报
// `received 1 arguments to method 'ui.UI.PlansList', expected 2`。
// 因此这里用 `context.Background()`：绑定层不做按调用取消，
// 超时与取消由 Service 自己负责。
func (u *UI) AppStatus() (service.HealthView, error) {
	return u.svc.Health(context.Background())
}

// PlansList 返回计划列表。
//
// B-310：任务列表不用页码翻页，界面按 offset/limit 连续读取。
func (u *UI) PlansList(req PlansListRequest) (service.Paged[service.PlanView], error) {
	return u.svc.PlansList(context.Background(), req.Statuses, req.Offset, req.Limit)
}

// PlanGet 返回单个计划详情。
func (u *UI) PlanGet(id string) (service.PlanView, error) {
	return u.svc.PlanGet(context.Background(), id)
}

// PlanCreate 创建下载计划。
//
// `req.Streams[].URL` 是媒体地址，**只在内存使用**：它不会写进 `plans` 表
// （[03 §2.1]：本表没有媒体地址列、也不得新增；B-722 禁止媒体 URL 进入
// 数据库、日志与诊断）。
func (u *UI) PlanCreate(req service.CreatePlanRequest) (service.PlanView, error) {
	return u.svc.PlanCreate(context.Background(), req)
}

// PlanStop 停止计划。B-308：停止之后，后续的完成回调不得覆盖取消状态。
func (u *UI) PlanStop(id string) (service.PlanView, error) {
	return u.svc.PlanStop(context.Background(), id)
}

// PlanRetry 重试计划。
//
// 阶段 2 的媒体地址只在内存，重启后上下文不可重建——此时 Service 会以
// `context_expired` 拒绝，而不是让它在队列里空转（[03 §2.1]、05 §9）。
func (u *UI) PlanRetry(id string) (service.PlanView, error) {
	return u.svc.PlanRetry(context.Background(), id)
}

// PlanRemove 删除计划记录。
//
// **只删记录，不删文件**——「已完成」目录里的交付副本是用户资产（B-402/B-405）。
func (u *UI) PlanRemove(id string) error {
	return u.svc.PlanRemove(context.Background(), id)
}

// PlanImportEagle 把一条已完成计划补导进 Eagle（A4）。
//
// 与 PlanOpenOutput 同一套"把 Service 错误转成人话"的处理：Wails 直接把
// error 字符串抛给前端，界面上不应出现 `eagle_unavailable:` 这种码前缀。
func (u *UI) PlanImportEagle(id string) error {
	if err := u.svc.RetryEagleImport(context.Background(), id); err != nil {
		var serviceErr *service.Error
		if errors.As(err, &serviceErr) && serviceErr.Message != "" {
			return errors.New(serviceErr.Message)
		}
		return err
	}
	return nil
}

// PlanOpenOutput 打开计划输出所在的文件夹（B-309）。
//
// 走 `Service.PlanOpen` 而不是自己 `PlanGet` + `platform.OpenFolder`：归属校验
// （路径必须在「已完成」目录内）、文件是否被外部删除、以及"没有交付文件"这三种
// 情况必须与 HTTP 侧返回同一套错误码，桌面端与扩展才不会出现"一边能开一边报错"。
//
// Wails 把 error 的 `Error()` 字符串直接抛给前端，而 Service 错误是
// `code: message` 形式；这里剥出可读消息，界面上不出现 `plan_file_missing:`。
func (u *UI) PlanOpenOutput(id string) error {
	_, err := u.svc.PlanOpen(context.Background(), id, service.OpenTargetFolder)
	if err == nil {
		return nil
	}
	var serviceErr *service.Error
	if errors.As(err, &serviceErr) && serviceErr.Message != "" {
		return errors.New(serviceErr.Message)
	}
	return err
}
