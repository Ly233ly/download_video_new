package service

import (
	"context"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// 视频号上下文透传的测试（[05 §9]、[06 §8]、[03 §6]）。
//
// 三件事必须成立：创建期把上下文留在**内存**注册表、重启后**不可重建**、
// 交给引擎时字段与秘密边界都不走样。

// TestEngineRequest_MapsWechatContext 断言 service 与 media 两侧的类型在边界上显式映射。
func TestEngineRequest_MapsWechatContext(t *testing.T) {
	alternatives := []string{"https://finder.video.qq.com/stodownload?encfilekey=K&token=T&idx=2"}
	req := DownloadRequest{
		PlanID:    "p_wx",
		MediaURL:  "https://finder.video.qq.com/stodownload?encfilekey=K&token=T",
		MediaKind: store.PlanMediaWechat,
		Wechat: &WechatContext{
			Spec: "xWT111", DecodeKey: "394253653", DeclaredSize: 50833261,
			DeclaredWidth: 720, DeclaredHeight: 960, SessionID: "sess-1",
			AlternativeURLs: alternatives,
		},
	}

	got := EngineRequest(req, `C:\out\临时`).Wechat
	if got == nil {
		t.Fatal("视频号上下文没有映射到引擎请求")
	}
	if got.DecodeKey != "394253653" || got.Spec != "xWT111" {
		t.Errorf("解密键或档位未搬运：%+v", got)
	}
	if got.DeclaredSize != 50833261 || got.DeclaredWidth != 720 || got.DeclaredHeight != 960 {
		t.Errorf("声明大小或声明分辨率未搬运：%+v", got)
	}
	if len(got.AlternativeURLs) != 1 || got.AlternativeURLs[0] != alternatives[0] {
		t.Errorf("其他签名地址未搬运：%v", got.AlternativeURLs)
	}
	// 切片必须是副本：引擎在一次执行里持有它，而捕获快照可能被原地复用。
	alternatives[0] = "https://other.example.com/x"
	if got.AlternativeURLs[0] == "https://other.example.com/x" {
		t.Error("其他签名地址与调用方共享底层数组")
	}
}

// 非视频号请求不得凭空造出上下文（nil 进、nil 出）。
func TestEngineRequest_NilWechatStaysNil(t *testing.T) {
	if got := EngineRequest(DownloadRequest{PlanID: "p"}, "").Wechat; got != nil {
		t.Fatalf("非视频号请求带上了上下文：%+v", got)
	}
}

// TestRebuildSource_WechatNotRebuildable 落实 [05 §9]：重启后视频号无法重建 → context_expired。
func TestRebuildSource_WechatNotRebuildable(t *testing.T) {
	plan := store.Plan{
		ID:        "p_wx",
		MediaKind: store.PlanMediaWechat,
		SourceURL: "https://channels.weixin.qq.com/web/pages/feed",
	}
	if source, ok := rebuildSource(plan); ok {
		t.Fatalf("视频号不应可重建，实得 %+v", source)
	}
}

// TestPlanCreate_KeepsWechatContextInMemoryOnly 断言解密键只进内存注册表：
// 落库字段里一个字节都不能出现，内存里则必须完整（否则下载期无处取键）。
func TestPlanCreate_KeepsWechatContextInMemoryOnly(t *testing.T) {
	const decodeKey = "394253653"
	env := newPlanTestEnv(t, nil)
	ctx := context.Background()

	req := baseRequest()
	req.MediaKind = store.PlanMediaWechat
	req.QualityLabel = "xWT111"
	req.Wechat = &WechatContext{
		Spec:         "xWT111",
		DecodeKey:    decodeKey,
		DeclaredSize: 4096,
		SessionID:    "sess-1",
		AlternativeURLs: []string{
			"https://finder.video.qq.com/stodownload?encfilekey=K&token=T&idx=2",
		},
	}

	view, err := env.svc.PlanCreate(ctx, req)
	if err != nil {
		t.Fatalf("视频号计划创建失败: %v", err)
	}

	row := env.planRow(t, view.ID)
	for name, field := range map[string]string{
		"source_url":  row.SourceURL,
		"stream_plan": row.StreamPlan,
		"quality":     row.QualityLabel,
	} {
		if strings.Contains(field, decodeKey) {
			t.Errorf("%s 落库内容含解密键（B-722）：%q", name, field)
		}
	}

	source, ok := env.svc.plan.lookupSource(view.ID)
	if !ok {
		t.Fatal("内存注册表里没有这条计划的上下文")
	}
	if source.wechat == nil {
		t.Fatal("内存注册表里缺视频号上下文")
	}
	if source.wechat.DecodeKey != decodeKey || source.wechat.Spec != "xWT111" {
		t.Errorf("内存上下文不完整：%+v", source.wechat)
	}
	if len(source.wechat.AlternativeURLs) != 1 {
		t.Errorf("其他签名地址未登记：%v", source.wechat.AlternativeURLs)
	}

	// 创建之后改调用方的对象，**不得**影响已登记的计划（深拷贝）。
	req.Wechat.DecodeKey = "tampered"
	req.Wechat.AlternativeURLs[0] = "https://other.example.com/x"
	again, _ := env.svc.plan.lookupSource(view.ID)
	if again.wechat.DecodeKey != decodeKey {
		t.Error("计划上下文与调用方共享了解密键")
	}
	if again.wechat.AlternativeURLs[0] != source.wechat.AlternativeURLs[0] {
		t.Error("计划上下文与调用方共享了地址切片")
	}
}
