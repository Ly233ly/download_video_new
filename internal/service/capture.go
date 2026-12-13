package service

import (
	"context"
	"errors"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/store"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 视频号捕获的业务入口（[04 §3.2] 的「视频号捕获」组、[06 §2]）。
//
// 本文件只做三件事：把协调者的稳定错误投影成 Service 的错误、把候选解析成
// 建计划入参、把页内下载的往返（[04 §5.7]）接到**同一条**创建逻辑上。
// 进程、代理与证书的规则全在 internal/capture（[04 §1.2] 的 G5：业务只有一个入口）。
//
// **秘密边界**：候选视图不含 URL/解密键；`PlanCreateFromCandidate` 只接受两个 ID，
// 地址与解密上下文由协调者从内存会话取出、直接进 [CreatePlanRequest]（B-721、B-722）。

// CreatePlanFromCandidateRequest 是 `PlanCreateFromCandidate` 的入参（[04 §3.2]）。
//
// 字段名与绑定契约逐字一致：`variantId` 为空串时按 [06 §6.2] 选默认档
// （2026-12-13 由 `qualityLabel` 改为 `variantId`）。
type CreatePlanFromCandidateRequest struct {
	CandidateID       string `json:"candidateId"`
	VariantID         string `json:"variantId"`
	ImportToEagle     bool   `json:"importToEagle"`
	DeleteAfterImport bool   `json:"deleteAfterImport"`
}

// requireCapture 取协调者；未装配时**明确报错**而不是返回"已停止"的空状态
// （[12 §3.3] 的不静默降级）。
func (s *Service) requireCapture() (capture.Coordinator, error) {
	if s.capture == nil {
		return nil, &Error{
			Code:    CodeInternal,
			Message: "视频号捕获组件未启用，请重新安装后重试",
		}
	}
	return s.capture, nil
}

// CaptureState 返回捕获状态（[04 §3.3.6]）。
func (s *Service) CaptureState(ctx context.Context) (capture.State, error) {
	coordinator, err := s.requireCapture()
	if err != nil {
		return capture.State{}, err
	}
	return coordinator.State(), nil
}

// CaptureStart 启动捕获（会写系统代理，[06 §7.5]）。
func (s *Service) CaptureStart(ctx context.Context) (capture.State, error) {
	coordinator, err := s.requireCapture()
	if err != nil {
		return capture.State{}, err
	}
	state, startErr := coordinator.Start(ctx)
	if startErr != nil {
		return state, captureError(startErr)
	}
	return state, nil
}

// CaptureStop 停止捕获并恢复代理（[06 §7.4]）。
func (s *Service) CaptureStop(ctx context.Context) (capture.State, error) {
	coordinator, err := s.requireCapture()
	if err != nil {
		return capture.State{}, err
	}
	state, stopErr := coordinator.Stop(ctx)
	if stopErr != nil {
		return state, captureError(stopErr)
	}
	return state, nil
}

// CaptureReacquire 现场核对系统代理后重新接管流量（[04 §3.2]、[06 §7.6.4]）。
//
// 与其余捕获方法同一套投影：协调者的稳定码与**可直接展示**的文案原样透出
// （[04 §5.5] 的那套码），不再经 codeMessages（那里登记的是下载/计划类码）。
func (s *Service) CaptureReacquire(ctx context.Context) (capture.State, error) {
	coordinator, err := s.requireCapture()
	if err != nil {
		return capture.State{}, err
	}
	state, reacquireErr := coordinator.Reacquire(ctx)
	if reacquireErr != nil {
		return state, captureError(reacquireErr)
	}
	return state, nil
}

// CaptureCandidates 返回候选视图（**不含 URL 与解密信息**，[04 §3.3.7]）。
func (s *Service) CaptureCandidates(ctx context.Context) ([]capture.CandidateView, error) {
	coordinator, err := s.requireCapture()
	if err != nil {
		return nil, err
	}
	return coordinator.Candidates(), nil
}

// CaptureCertStatus 读证书库现场（[04 §3.3.8]）。
func (s *Service) CaptureCertStatus(ctx context.Context) (capture.CertStatus, error) {
	coordinator, err := s.requireCapture()
	if err != nil {
		return capture.CertStatus{}, err
	}
	return coordinator.CertStatus(), nil
}

// CaptureCertInstall 触发安装（会弹 Windows 确认框，B-702）。
func (s *Service) CaptureCertInstall(ctx context.Context) (capture.CertStatus, error) {
	coordinator, err := s.requireCapture()
	if err != nil {
		return capture.CertStatus{}, err
	}
	status, installErr := coordinator.CertInstall()
	if installErr != nil {
		return status, captureError(installErr)
	}
	return status, nil
}

// PlanCreateFromCandidate 从**当前绑定**的候选建计划（[04 §3.2]、[06 §5]）。
//
// 三条约束：
//  1. 只有当前内容可提交（协调者按 active 判定，非当前一律拒绝，B-707）；
//  2. 媒体地址与解密上下文由后端从内存会话取，**不经前端**（B-721、B-722）；
//  3. 与页内按钮走同一条路径（[04 §5.7] 的「创建逻辑」行）。
func (s *Service) PlanCreateFromCandidate(ctx context.Context, req CreatePlanFromCandidateRequest) (PlanView, error) {
	coordinator, err := s.requireCapture()
	if err != nil {
		return PlanView{}, err
	}

	source, err := coordinator.ResolveCandidate(strings.TrimSpace(req.CandidateID), strings.TrimSpace(req.VariantID))
	if err != nil {
		return PlanView{}, captureError(err)
	}

	return s.planCreateFromSource(ctx, source, req.ImportToEagle, req.DeleteAfterImport)
}

// CreatePlanFromCapture 是协调者 `PlanCreator` 的实现（[04 §5.7]）。
//
// 页内"下载"按钮要求同步拿到计划：这里复用桌面候选页的同一套创建逻辑，
// 只把结果收敛成协议要求的回执。
//
// `delivery` 按**实际**结果给：计划刚创建、导入要等下载完成之后才发生，
// 此刻没有任何"已进 Eagle"的事实，因此一律如实回 local（不得先承诺 eagle）。
func (s *Service) CreatePlanFromCapture(ctx context.Context, objectID, variantID string) (wechat.PlanReceipt, error) {
	importToEagle := s.eagleReadyForCapture(ctx)

	view, err := s.PlanCreateFromCandidate(ctx, CreatePlanFromCandidateRequest{
		CandidateID:   objectID,
		VariantID:     variantID,
		ImportToEagle: importToEagle,
		// 不删本地文件：页内下载没有"导入后清理"的授权，删除是不可逆操作（[02 B-402]）。
		DeleteAfterImport: false,
	})
	if err != nil {
		return wechat.PlanReceipt{}, err
	}

	return wechat.PlanReceipt{
		PlanID:   view.ID,
		Status:   view.Status,
		Title:    view.SourceTitle,
		Delivery: wechat.DeliveryLocal,
	}, nil
}

// planCreateFromSource 把协调者给出的资源装成既有的建计划入参。
//
// 字段映射是**解密与校验层的接缝**（[06 §8]）：
//   - `Spec` 既是画质档位也是 `QualityLabel`——创建期只认 `original` 与 `xWT\d{3}`（[05 §3.2]）；
//   - `DecodeKey` 为空且未加密时归一成 `"0"`：`0` 在 [06 §8.1] 的 D1 里就是"明文、不解密"，
//     而创建期校验不接受空串（`wechat_key_invalid`）；
//   - `DeclaredWidth/Height` 为 0 表示未声明，下载期**不做**明确档分辨率比对（不猜）。
func (s *Service) planCreateFromSource(ctx context.Context, source capture.CandidateSource, importToEagle, deleteAfterImport bool) (PlanView, error) {
	spec := strings.TrimSpace(source.Spec)
	if spec != "original" && !wechatSpecPattern.MatchString(spec) {
		// 档位缺少可提交的规格：不猜、不合成（[06 §6.6] 的教训），直接拒绝。
		return PlanView{}, &Error{
			Code:    wechat.CodePlanRejected,
			Message: "该画质档位缺少可提交的规格，请换一个档位",
		}
	}
	if strings.TrimSpace(source.MediaURL) == "" {
		return PlanView{}, &Error{
			Code:    wechat.CodeCandidateUnavailable,
			Message: "候选的媒体地址已失效，请重新进入视频号页面",
		}
	}

	decodeKey := strings.TrimSpace(source.DecodeKey)
	if decodeKey == "" && !source.Encrypted {
		decodeKey = "0"
	}

	request := CreatePlanRequest{
		URL:             source.MediaURL,
		MediaKind:       store.PlanMediaWechat,
		SourceTitle:     source.Title,
		OutputName:      source.Title,
		OutputContainer: store.PlanContainerMP4,
		MergeMode:       store.PlanMergeSingle,
		QualityLabel:    spec,
		Headers:         source.Headers,
		ImportToEagle:   importToEagle,
		// delete_after_import 只在 import_to_eagle 时有意义（[05 §3.1]）。
		DeleteAfterImport: importToEagle && deleteAfterImport,
		Wechat: &WechatContext{
			Spec:           spec,
			DecodeKey:      decodeKey,
			DeclaredSize:   source.DeclaredSize,
			DeclaredWidth:  source.Width,
			DeclaredHeight: source.Height,
			SessionID:      source.SessionID,
			// 同一签名资产的其他内存地址（[06 §8.2]）：深拷贝，不与捕获会话共享底层数组。
			AlternativeURLs: append([]string(nil), source.AlternativeURLs...),
		},
	}

	return s.PlanCreate(ctx, request)
}

// eagleReadyForCapture 判断页内下载要不要顺手导入 Eagle（B-720）。
//
// 两个依赖都必须在：探测（有没有 Eagle）与导入客户端（能不能写入）。缺一个就按
// "Eagle 不可用"处理——页内下载降级为本机保留，而不是建一个注定导入失败的计划。
func (s *Service) eagleReadyForCapture(ctx context.Context) bool {
	// 运行时对象总是存在（装配时构造），真正决定"能不能写"的是它里面的客户端。
	if s.plan == nil || s.plan.eagle == nil || s.eagleImport == nil || s.eagleImport.client == nil {
		return false
	}
	return s.plan.eagle.Available(ctx)
}

// captureError 把协调者的稳定错误投影成 Service 错误。
//
// 捕获层已经给了机器码与**可直接展示**的文案（它是 [04 §5.5] 的那套码），
// 因此这里原样透出码与文案，不再经过 codeMessages（那里登记的是下载/计划类码）。
func captureError(err error) error {
	if err == nil {
		return nil
	}
	var captureErr *capture.Error
	if errors.As(err, &captureErr) {
		return &Error{Code: captureErr.Code, Message: captureErr.Message, cause: err}
	}
	return &Error{Code: CodeInternal, Message: "视频号捕获操作失败", cause: err}
}
