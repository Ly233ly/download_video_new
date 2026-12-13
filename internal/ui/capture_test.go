package ui

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/capture"
	"github.com/Ly233ly/download_video_new/internal/service"
	"github.com/Ly233ly/download_video_new/internal/store"
	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 视频号捕获绑定方法的用例（[04 §3.2]、[12 §5.2] 的 T7：新增绑定方法必须带来用例）。

// stubCoordinator 是可编排的协调者替身：绑定层只做转发，规则在 service / capture 里。
type stubCoordinator struct {
	state      capture.State
	reacquire  func(context.Context) (capture.State, error)
	reacquired bool
	lastCtx    context.Context
}

func (s *stubCoordinator) State() capture.State { return s.state }

func (s *stubCoordinator) Start(context.Context) (capture.State, error) { return s.state, nil }

func (s *stubCoordinator) Stop(context.Context) (capture.State, error) { return s.state, nil }

func (s *stubCoordinator) Reacquire(ctx context.Context) (capture.State, error) {
	s.reacquired = true
	s.lastCtx = ctx
	if s.reacquire != nil {
		return s.reacquire(ctx)
	}
	return s.state, nil
}

func (s *stubCoordinator) Candidates() []capture.CandidateView { return nil }

func (s *stubCoordinator) CertStatus() capture.CertStatus { return capture.CertStatus{} }

func (s *stubCoordinator) CertInstall() (capture.CertStatus, error) {
	return capture.CertStatus{}, nil
}

func (s *stubCoordinator) ResolveCandidate(string, string) (capture.CandidateSource, error) {
	return capture.CandidateSource{}, nil
}

func (s *stubCoordinator) Close() error { return nil }

// newCaptureUI 装配一个带捕获协调者的 UI（数据库落临时目录）。
func newCaptureUI(t *testing.T, coordinator capture.Coordinator) *UI {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "data.db"))
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	svc, err := service.New(service.Deps{Store: db, Capture: coordinator})
	if err != nil {
		t.Fatalf("service.New 失败: %v", err)
	}
	binding, err := New(svc)
	if err != nil {
		t.Fatalf("ui.New 失败: %v", err)
	}
	return binding
}

// TestCaptureReacquire_HasNoContextParameter 钉住 [04 §3.1] 的 B5：
// 绑定方法不得声明 context.Context 形参，否则 Wails 会要求前端多传一个实参。
func TestCaptureReacquire_HasNoContextParameter(t *testing.T) {
	binding := newCaptureUI(t, &stubCoordinator{})
	method := reflect.ValueOf(binding.CaptureReacquire)
	if got := method.Type().NumIn(); got != 0 {
		t.Fatalf("CaptureReacquire 的入参个数 = %d，期望 0（B5）", got)
	}
	if got := method.Type().NumOut(); got != 2 {
		t.Errorf("CaptureReacquire 应返回 (capture.State, error)，实际 %d 个返回值", got)
	}
}

// TestCaptureReacquire_DelegatesAndPassesThroughError：绑定只转发，错误码原样透出。
func TestCaptureReacquire_DelegatesAndPassesThroughError(t *testing.T) {
	coordinator := &stubCoordinator{state: capture.State{Phase: wechat.PhaseCapturing, ProxyApplied: true}}
	binding := newCaptureUI(t, coordinator)

	state, err := binding.CaptureReacquire()
	if err != nil {
		t.Fatalf("CaptureReacquire 失败: %v", err)
	}
	if !coordinator.reacquired {
		t.Fatal("绑定方法没有转发到协调者")
	}
	if state.Phase != wechat.PhaseCapturing || !state.ProxyApplied {
		t.Errorf("状态没有原样返回: %+v", state)
	}
	if coordinator.lastCtx == nil {
		t.Error("内部自取的 context 不得为 nil（B5）")
	}

	// 上游无法安全解析：码与文案都原样透出（界面逐字显示）。
	coordinator.reacquire = func(context.Context) (capture.State, error) {
		return capture.State{}, errors.New(wechat.CodeUpstreamUnresolvable)
	}
	if _, err := binding.CaptureReacquire(); err == nil {
		t.Fatal("协调者失败时绑定方法必须失败")
	} else if code := service.CodeOf(err); code != service.CodeInternal {
		// 裸 errors.New 不是协调者的稳定错误，按 service 的投影归为内部错误。
		t.Errorf("错误码 = %q，期望 %q", code, service.CodeInternal)
	}
}
