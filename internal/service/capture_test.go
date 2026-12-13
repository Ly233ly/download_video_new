package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/store"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 视频号捕获的服务层用例（[04 §3.2]、[04 §5.7]、[06 §5]、[06 §8]）。
//
// 协调者在这里是替身：本层只负责"把候选解析成建计划入参"和"把错误码透出"，
// 进程、代理与证书的时序在 internal/capture 的用例里（[12 §5.1] 的分层）。

// fakeCoordinator 是可编排的协调者替身。
type fakeCoordinator struct {
	state      capture.State
	candidates []capture.CandidateView
	certStatus capture.CertStatus

	source     capture.CandidateSource
	resolveErr error
	startErr   error
	stopErr    error
	certErr    error

	started      bool
	stopped      bool
	installed    bool
	reacquired   bool
	reacquireErr error
	resolveArg   struct {
		candidateID string
		variantID   string
	}
}

func (f *fakeCoordinator) State() capture.State { return f.state }

func (f *fakeCoordinator) Start(context.Context) (capture.State, error) {
	f.started = true
	return f.state, f.startErr
}

func (f *fakeCoordinator) Stop(context.Context) (capture.State, error) {
	f.stopped = true
	return f.state, f.stopErr
}

func (f *fakeCoordinator) Reacquire(context.Context) (capture.State, error) {
	f.reacquired = true
	return f.state, f.reacquireErr
}

func (f *fakeCoordinator) Candidates() []capture.CandidateView { return f.candidates }

func (f *fakeCoordinator) CertStatus() capture.CertStatus { return f.certStatus }

func (f *fakeCoordinator) CertInstall() (capture.CertStatus, error) {
	f.installed = true
	return f.certStatus, f.certErr
}

func (f *fakeCoordinator) ResolveCandidate(candidateID, variantID string) (capture.CandidateSource, error) {
	f.resolveArg.candidateID = candidateID
	f.resolveArg.variantID = variantID
	if f.resolveErr != nil {
		return capture.CandidateSource{}, f.resolveErr
	}
	return f.source, nil
}

func (f *fakeCoordinator) Close() error { return nil }

// usableSource 是一份填齐全部接缝字段的候选资源（[06 §8] 的上下文）。
func usableSource() capture.CandidateSource {
	return capture.CandidateSource{
		MediaURL:     "https://media.example/stodownload?encfilekey=KEY1&token=TOK1&x-snsvideoflag=xWT111",
		Headers:      map[string]string{"Referer": "https://page.example/"},
		DecodeKey:    "394253653",
		DeclaredSize: 4096,
		SessionID:    "sess-1",
		Spec:         "xWT111",
		ObjectID:     "obj-1",
		Title:        "示例视频",
		Author:       "示例作者",
		DurationMs:   61000,
		VariantID:    "v-xwt111",
		DeliverySpec: "xWT111",
		Width:        720,
		Height:       1280,
		Format:       "xWT111",
		Encrypted:    true,
	}
}

func TestCaptureBindings_NilCoordinatorReturnsExplicitError(t *testing.T) {
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()

	calls := map[string]func() error{
		"CaptureState":       func() error { _, err := env.svc.CaptureState(ctx); return err },
		"CaptureStart":       func() error { _, err := env.svc.CaptureStart(ctx); return err },
		"CaptureStop":        func() error { _, err := env.svc.CaptureStop(ctx); return err },
		"CaptureReacquire":   func() error { _, err := env.svc.CaptureReacquire(ctx); return err },
		"CaptureCandidates":  func() error { _, err := env.svc.CaptureCandidates(ctx); return err },
		"CaptureCertStatus":  func() error { _, err := env.svc.CaptureCertStatus(ctx); return err },
		"CaptureCertInstall": func() error { _, err := env.svc.CaptureCertInstall(ctx); return err },
	}
	for name, call := range calls {
		err := call()
		if err == nil {
			t.Errorf("%s：协调者为 nil 时必须返回明确错误（不静默降级）", name)
			continue
		}
		if code := CodeOf(err); code != CodeInternal {
			t.Errorf("%s：错误码 = %q，期望 %q", name, code, CodeInternal)
		}
		if message := err.Error(); !strings.Contains(message, "未启用") {
			t.Errorf("%s：错误消息不够明确：%q", name, message)
		}
	}
}

func TestCaptureBindings_DelegateToCoordinator(t *testing.T) {
	coordinator := &fakeCoordinator{
		state:      capture.State{Phase: wechat.PhaseWaitingWechat},
		candidates: []capture.CandidateView{{ID: "obj-1", ObjectID: "obj-1"}},
		certStatus: capture.CertStatus{Installed: true},
	}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })
	ctx := context.Background()

	if state, err := env.svc.CaptureState(ctx); err != nil || state.Phase != wechat.PhaseWaitingWechat {
		t.Fatalf("CaptureState = (%+v, %v)", state, err)
	}
	if _, err := env.svc.CaptureStart(ctx); err != nil || !coordinator.started {
		t.Fatalf("CaptureStart 没有转发：%v", err)
	}
	if _, err := env.svc.CaptureStop(ctx); err != nil || !coordinator.stopped {
		t.Fatalf("CaptureStop 没有转发：%v", err)
	}
	if _, err := env.svc.CaptureReacquire(ctx); err != nil || !coordinator.reacquired {
		t.Fatalf("CaptureReacquire 没有转发：%v", err)
	}
	if candidates, err := env.svc.CaptureCandidates(ctx); err != nil || len(candidates) != 1 {
		t.Fatalf("CaptureCandidates = (%v, %v)", candidates, err)
	}
	if status, err := env.svc.CaptureCertStatus(ctx); err != nil || !status.Installed {
		t.Fatalf("CaptureCertStatus = (%+v, %v)", status, err)
	}
	if _, err := env.svc.CaptureCertInstall(ctx); err != nil || !coordinator.installed {
		t.Fatalf("CaptureCertInstall 没有转发：%v", err)
	}
}

// 默认档：`variantId` 为空串时原样交给协调者按 [06 §6.2] 选。
func TestPlanCreateFromCandidate_ResolvesDefaultVariant(t *testing.T) {
	coordinator := &fakeCoordinator{source: usableSource()}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })

	view, err := env.svc.PlanCreateFromCandidate(context.Background(), CreatePlanFromCandidateRequest{
		CandidateID: "obj-1",
	})
	if err != nil {
		t.Fatalf("PlanCreateFromCandidate 失败: %v", err)
	}
	if coordinator.resolveArg.candidateID != "obj-1" || coordinator.resolveArg.variantID != "" {
		t.Errorf("解析入参 = (%q,%q)，期望 (obj-1,'')", coordinator.resolveArg.candidateID, coordinator.resolveArg.variantID)
	}
	if view.MediaKind != store.PlanMediaWechat {
		t.Errorf("mediaKind = %q，期望 wechat", view.MediaKind)
	}
	if view.QualityLabel != "xWT111" {
		t.Errorf("qualityLabel = %q，期望 xWT111（创建期只认 original 与 xWT\\d{3}）", view.QualityLabel)
	}
	if view.OutputName != "示例视频" {
		t.Errorf("outputName = %q", view.OutputName)
	}
}

// 解密层接缝：字段必须**逐项**到位，否则下载期要么解不开、要么校验不出原画。
func TestPlanCreateFromCandidate_FillsWechatContext(t *testing.T) {
	coordinator := &fakeCoordinator{source: usableSource()}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })

	view, err := env.svc.PlanCreateFromCandidate(context.Background(), CreatePlanFromCandidateRequest{
		CandidateID:       "obj-1",
		VariantID:         "v-xwt111",
		ImportToEagle:     true,
		DeleteAfterImport: true,
	})
	if err != nil {
		t.Fatalf("PlanCreateFromCandidate 失败: %v", err)
	}

	source, ok := env.svc.plan.lookupSource(view.ID)
	if !ok {
		t.Fatal("内存注册表里没有这条计划的上下文")
	}
	if source.wechat == nil {
		t.Fatal("内存注册表里缺视频号上下文")
	}
	context := source.wechat
	if context.DecodeKey != "394253653" {
		t.Errorf("DecodeKey = %q", context.DecodeKey)
	}
	if context.Spec != "xWT111" {
		t.Errorf("Spec = %q", context.Spec)
	}
	if context.DeclaredSize != 4096 {
		t.Errorf("DeclaredSize = %d", context.DeclaredSize)
	}
	if context.DeclaredWidth != 720 || context.DeclaredHeight != 1280 {
		t.Errorf("声明分辨率 = %dx%d", context.DeclaredWidth, context.DeclaredHeight)
	}
	if context.SessionID != "sess-1" {
		t.Errorf("SessionID = %q（原画创建期校验依赖它）", context.SessionID)
	}
	if len(source.headers) != 1 {
		t.Errorf("会话头没有带进内存：%v", source.headers)
	}
	if !strings.Contains(source.mediaURL, "x-snsvideoflag=xWT111") {
		t.Errorf("媒体地址不对：%q", source.mediaURL)
	}

	// 落库内容不得含解密键（B-722）。
	row := env.planRow(t, view.ID)
	for name, field := range map[string]string{
		"source_url":  row.SourceURL,
		"stream_plan": row.StreamPlan,
		"quality":     row.QualityLabel,
	} {
		if strings.Contains(field, "394253653") {
			t.Errorf("%s 含解密键（B-722）：%q", name, field)
		}
	}
	if row.ImportToEagle != true || row.DeleteAfterImport != true {
		t.Errorf("导入偏好没有透传：%+v", row)
	}
}

// 明文素材：`decodeKey` 为空且未加密时归一成 "0"（[06 §8.1] 的 D1：0 = 明文）。
func TestPlanCreateFromCandidate_PlaintextKeyNormalized(t *testing.T) {
	source := usableSource()
	source.DecodeKey = ""
	source.Encrypted = false
	coordinator := &fakeCoordinator{source: source}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })

	view, err := env.svc.PlanCreateFromCandidate(context.Background(), CreatePlanFromCandidateRequest{CandidateID: "obj-1"})
	if err != nil {
		t.Fatalf("明文素材应可创建: %v", err)
	}
	registered, _ := env.svc.plan.lookupSource(view.ID)
	if registered.wechat.DecodeKey != "0" {
		t.Errorf("DecodeKey = %q，期望 \"0\"（明文）", registered.wechat.DecodeKey)
	}
}

// 只有当前内容可提交：协调者拒绝时，码必须原样透出（[06 §5]、B-707）。
func TestPlanCreateFromCandidate_PropagatesRejection(t *testing.T) {
	coordinator := &fakeCoordinator{
		resolveErr: &capture.Error{Code: wechat.CodePlanRejected, Message: "只能提交当前播放的视频"},
	}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })

	_, err := env.svc.PlanCreateFromCandidate(context.Background(), CreatePlanFromCandidateRequest{CandidateID: "obj-1"})
	if err == nil {
		t.Fatal("非当前内容必须被拒绝")
	}
	if code := CodeOf(err); code != wechat.CodePlanRejected {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodePlanRejected)
	}
	if env.countPlans(t) != 0 {
		t.Error("被拒绝时不得落库（[05 §3.2]）")
	}
}

// 档位缺规格时不猜、不合成（[06 §6.6] 的教训），直接拒绝。
func TestPlanCreateFromCandidate_RejectsVariantWithoutSpec(t *testing.T) {
	source := usableSource()
	source.Spec = "720p · 当前播放档"
	coordinator := &fakeCoordinator{source: source}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })

	_, err := env.svc.PlanCreateFromCandidate(context.Background(), CreatePlanFromCandidateRequest{CandidateID: "obj-1"})
	if err == nil {
		t.Fatal("没有可提交规格的档位必须被拒绝")
	}
	if code := CodeOf(err); code != wechat.CodePlanRejected {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodePlanRejected)
	}
}

// 页内往返：回执按**实际**结果给 delivery（[04 §5.7]：不得先承诺 eagle）。
func TestCreatePlanFromCapture_ReceiptIsHonest(t *testing.T) {
	coordinator := &fakeCoordinator{source: usableSource()}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })

	receipt, err := env.svc.CreatePlanFromCapture(context.Background(), "obj-1", "")
	if err != nil {
		t.Fatalf("CreatePlanFromCapture 失败: %v", err)
	}
	if receipt.PlanID == "" {
		t.Error("回执缺 planId")
	}
	if receipt.Delivery != wechat.DeliveryLocal {
		t.Errorf("delivery = %q，期望 %q（导入要等下载完成，此刻不得承诺 eagle）", receipt.Delivery, wechat.DeliveryLocal)
	}
	if receipt.Status != store.PlanStatusQueued {
		t.Errorf("status = %q", receipt.Status)
	}
	if receipt.Title != "示例视频" {
		t.Errorf("title = %q", receipt.Title)
	}

	// 页内下载走的是同一条创建逻辑：计划确实落库了。
	if env.countPlans(t) != 1 {
		t.Errorf("计划数 = %d，期望 1", env.countPlans(t))
	}
}

// 重新接管（[04 §3.2]、[06 §7.6.4]、[12 §5.2] 的 T7）：
// 成功时原样返回协调者给的状态；失败时把**协议码与文案**原样透出，不再包一层。
func TestCaptureReacquire_ProjectsCoordinatorStateAndErrors(t *testing.T) {
	coordinator := &fakeCoordinator{
		state: capture.State{Phase: wechat.PhaseCapturing, ProxyApplied: true},
	}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })

	state, err := env.svc.CaptureReacquire(context.Background())
	if err != nil {
		t.Fatalf("CaptureReacquire 失败: %v", err)
	}
	if state.Phase != wechat.PhaseCapturing || !state.ProxyApplied {
		t.Errorf("状态没有原样透出: %+v", state)
	}

	// 上游无法安全解析：码取 [04 §5.5] 的已登记值，文案来自捕获层。
	coordinator.reacquireErr = &capture.Error{
		Code:    wechat.CodeUpstreamUnresolvable,
		Message: "上游代理无法安全解析，已中止以免断网",
	}
	_, err = env.svc.CaptureReacquire(context.Background())
	if err == nil {
		t.Fatal("协调者失败时绑定方法必须失败")
	}
	if code := CodeOf(err); code != wechat.CodeUpstreamUnresolvable {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeUpstreamUnresolvable)
	}
	if message := err.Error(); !strings.Contains(message, "上游代理") {
		t.Errorf("文案必须原样透出（界面逐字显示）: %q", message)
	}
}

// Eagle 可用但**没有导入客户端**时仍是 local：没有可写入的通道，就不能承诺导入。
func TestCreatePlanFromCapture_EagleProbeWithoutClientStaysLocal(t *testing.T) {
	coordinator := &fakeCoordinator{source: usableSource()}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })
	env.eagle.ok = true

	receipt, err := env.svc.CreatePlanFromCapture(context.Background(), "obj-1", "")
	if err != nil {
		t.Fatalf("CreatePlanFromCapture 失败: %v", err)
	}
	if receipt.Delivery != wechat.DeliveryLocal {
		t.Errorf("delivery = %q，期望 %q", receipt.Delivery, wechat.DeliveryLocal)
	}

	row := env.planRow(t, receipt.PlanID)
	if row.ImportToEagle {
		t.Error("没有导入客户端时不该把计划标记为导入 Eagle（会建一个注定失败的任务）")
	}
}

// 回执里不得出现秘密（[04 §5.7] 的「秘密」行）。
func TestCreatePlanFromCapture_ReceiptHasNoSecrets(t *testing.T) {
	coordinator := &fakeCoordinator{source: usableSource()}
	env := newPlanTestEnv(t, func(deps *Deps) { deps.Capture = coordinator })

	receipt, err := env.svc.CreatePlanFromCapture(context.Background(), "obj-1", "")
	if err != nil {
		t.Fatalf("CreatePlanFromCapture 失败: %v", err)
	}
	encoded, marshalErr := json.Marshal(receipt)
	if marshalErr != nil {
		t.Fatalf("回执无法序列化: %v", marshalErr)
	}
	for _, secret := range []string{"394253653", "KEY1", "TOK1", "http", "encfilekey"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("回执里出现了 %q：%s", secret, encoded)
		}
	}
}
