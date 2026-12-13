package ui

import (
	"context"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/service"
)

// 视频号捕获的绑定方法（[04 §3.2] 的「视频号捕获」组、[06 §2]）。
//
// 与其余绑定方法一样**只做转发**：状态校验、代理归属、证书确认与建计划规则
// 全在 internal/service 与 internal/capture（[04 §1.2] 的 G5、[01 §9] 的 N9）。
// 这里一旦出现"判断业务状态"的 if，就说明逻辑放错了层。
//
// 入参**不得**声明 `context.Context`（[04 §3.1] 的 B5：Wails v2 会把它当成一个
// 真实入参生成 JS 签名，前端按"只有业务参数"调用就会解析失败）。需要时在方法内部自取。
//
// 这些方法都不返回秘密：`CaptureState` / `CaptureCandidates` 只给视图，
// 媒体地址、请求头与解密键**从不**跨过这条边界（B-721、B-722）。

// CaptureState 返回捕获状态（[04 §3.3.6]）。
func (u *UI) CaptureState() (capture.State, error) {
	return u.svc.CaptureState(context.Background())
}

// CaptureStart 启动捕获（会写系统代理并可能需要用户确认证书，[06 §7.5]）。
func (u *UI) CaptureStart() (capture.State, error) {
	return u.svc.CaptureStart(context.Background())
}

// CaptureStop 停止捕获并恢复代理（[06 §7.4]）。
func (u *UI) CaptureStop() (capture.State, error) {
	return u.svc.CaptureStop(context.Background())
}

// CaptureReacquire 现场核对系统代理后重新接管流量（[04 §3.2]、[06 §7.6.4]）。
//
// 无入参：是否重新接管由用户点击决定，前端不该传任何地址或端点过来。
// 未运行时返回 `capture_bad_request`，上游无法安全解析时返回
// `capture_upstream_unresolvable`——两种情况都不改系统代理。
func (u *UI) CaptureReacquire() (capture.State, error) {
	return u.svc.CaptureReacquire(context.Background())
}

// CaptureCandidates 返回候选列表（**不含 URL 与解密信息**，[04 §3.3.7]）。
func (u *UI) CaptureCandidates() ([]capture.CandidateView, error) {
	return u.svc.CaptureCandidates(context.Background())
}

// CaptureCertStatus 读证书库现场（[04 §3.3.8]）。
func (u *UI) CaptureCertStatus() (capture.CertStatus, error) {
	return u.svc.CaptureCertStatus(context.Background())
}

// CaptureCertInstall 触发证书安装；用户取消 Windows 确认框时返回错误（B-702）。
func (u *UI) CaptureCertInstall() (capture.CertStatus, error) {
	return u.svc.CaptureCertInstall(context.Background())
}

// PlanCreateFromCandidate 从当前绑定的候选项建计划（[04 §3.2]、[06 §5]）。
//
// `variantId` 为空串时按 [06 §6.2] 的规则选默认档；媒体地址与解密上下文
// 由后端从内存会话取，**前端只传两个 ID**（B-721、B-722）。
func (u *UI) PlanCreateFromCandidate(req service.CreatePlanFromCandidateRequest) (service.PlanView, error) {
	return u.svc.PlanCreateFromCandidate(context.Background(), req)
}
