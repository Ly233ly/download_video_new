package capture

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/wechat"
)

// 会话内存的用例（[06 §4.1]、[06 §5.3]、[06 §8.2]、B-721、B-722）。
//
// 这些用例全部用**示例域名**：捕获侧的 .go 文件里不得出现真实的视频号域名（A-102）。

func exampleCandidate() wechat.Candidate {
	return wechat.Candidate{
		ObjectID:   "obj-1",
		Title:      "示例标题",
		Author:     "示例作者",
		AuthorID:   "author-1",
		DurationMs: 61000,
		CreatedAt:  1_760_000_000_000,
		Variants: []wechat.Variant{
			{
				ID: "v-xwt111", QualityLabel: "720p · 明确档 xWT111",
				Width: 720, Height: 1280, FileSize: 4096, Format: "xWT111",
				DeliverySpec: "xWT111", Bitrate: 1_500_000, Encrypted: true,
			},
			{
				ID: "v-play", QualityLabel: "720p · 当前播放档",
				Width: 720, Height: 1280, FileSize: 4096, Format: "", Encrypted: true,
			},
		},
		Media: []wechat.MediaSecret{{
			URL:        "https://media.example/stodownload",
			URLToken:   "?encfilekey=KEY1&token=TOK1&x-snsvideoflag=xWT111",
			DecodeKey:  "394253653",
			EncfileKey: "KEY1",
			Token:      "TOK1",
			Headers:    map[string]string{"Referer": "https://page.example/"},
			Width:      720,
			Height:     1280,
			FileSize:   4096,
			DurationMs: 61000,
		}},
	}
}

func TestSession_ResolveFillsContextFields(t *testing.T) {
	registry := newSession()
	registry.upsert(exampleCandidate(), time.Now())

	source, err := registry.resolve("obj-1", "", "session-1")
	if err != nil {
		t.Fatalf("resolve 失败: %v", err)
	}

	// 默认档按 [06 §6.2] 取最高明确档（顺序已由 wechat.SortVariants 排好）。
	if source.VariantID != "v-xwt111" {
		t.Errorf("默认档 = %q，期望明确档 v-xwt111", source.VariantID)
	}
	if source.Spec != "xWT111" || source.DeliverySpec != "xWT111" {
		t.Errorf("档位规格 = %q / %q", source.Spec, source.DeliverySpec)
	}
	if source.DecodeKey != "394253653" {
		t.Errorf("解密键没有带出：%q", source.DecodeKey)
	}
	if source.DeclaredSize != 4096 {
		t.Errorf("声明字节数 = %d，期望 4096", source.DeclaredSize)
	}
	if source.Width != 720 || source.Height != 1280 {
		t.Errorf("声明分辨率 = %dx%d", source.Width, source.Height)
	}
	if source.SessionID != "session-1" {
		t.Errorf("会话标识 = %q", source.SessionID)
	}
	if source.ObjectID != "obj-1" || source.Title != "示例标题" || source.Author != "示例作者" {
		t.Errorf("元数据不完整：%+v", source)
	}
	if source.Encrypted != true || !strings.Contains(source.MediaURL, "x-snsvideoflag=xWT111") {
		t.Errorf("加密标记或地址不对：%v %q", source.Encrypted, source.MediaURL)
	}
	if source.Headers["Referer"] == "" {
		t.Error("会话头没有带出")
	}
	if source.DurationMs != 61000 {
		t.Errorf("时长 = %d", source.DurationMs)
	}
}

// 非当前播放档的默认档必须回到"第一个明确档"，而不是取列表最后一项（[06 §6.2] C1）。
func TestSession_ResolvePlaybackVariantKeepsBaseURL(t *testing.T) {
	registry := newSession()
	registry.upsert(exampleCandidate(), time.Now())

	source, err := registry.resolve("obj-1", "v-play", "session-1")
	if err != nil {
		t.Fatalf("resolve 失败: %v", err)
	}
	if source.DeliverySpec != "" {
		t.Errorf("播放档不该有明确档标记：%q", source.DeliverySpec)
	}
	// 播放档用页面给的原始地址，不额外合成档位参数。
	if !strings.Contains(source.MediaURL, "x-snsvideoflag=xWT111") {
		t.Errorf("播放档地址被改写了：%q", source.MediaURL)
	}
	// 规格为空时回落到 Format，仍为空则 service 会拒绝（不猜档位）。
	if source.Spec != "" {
		t.Errorf("Spec = %q，期望空串（由上层拒绝）", source.Spec)
	}
}

func TestSession_ResolveRejectsUnknownVariant(t *testing.T) {
	registry := newSession()
	registry.upsert(exampleCandidate(), time.Now())

	if _, err := registry.resolve("obj-1", "v-missing", "s"); err == nil {
		t.Fatal("不存在的档位必须拒绝")
	} else if code := codeOf(t, err); code != wechat.CodeCandidateUnavailable {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeCandidateUnavailable)
	}

	if _, err := registry.resolve("obj-missing", "", "s"); err == nil {
		t.Fatal("不存在的候选必须拒绝")
	} else if code := codeOf(t, err); code != wechat.CodeCandidateUnavailable {
		t.Errorf("错误码 = %q，期望 %q", code, wechat.CodeCandidateUnavailable)
	}
}

// 多条媒体项无法唯一确定时**不得猜测**（[06 §5.3]：共用路径靠 encfilekey 区分）。
func TestSession_ResolveRejectsAmbiguousMedia(t *testing.T) {
	candidate := exampleCandidate()
	candidate.Media = append(candidate.Media, wechat.MediaSecret{
		URL:        "https://media.example/stodownload",
		URLToken:   "?encfilekey=KEY2&token=TOK2&x-snsvideoflag=xWT111",
		DecodeKey:  "394253653",
		EncfileKey: "KEY2",
		Token:      "TOK2",
		// 声明分辨率与字节数都与档位一致，因此**无法**用声明值收敛。
		Width: 720, Height: 1280, FileSize: 4096,
	})

	registry := newSession()
	registry.upsert(candidate, time.Now())

	if _, err := registry.resolve("obj-1", "v-xwt111", "s"); err == nil {
		t.Fatal("媒体项不唯一时必须拒绝，而不是挑一个")
	}
}

// 候选视图不得带任何秘密（[04 §3.3.7]、B-721、B-722）。
func TestSession_ViewsCarryNoSecrets(t *testing.T) {
	registry := newSession()
	registry.upsert(exampleCandidate(), time.Now())

	views := registry.views()
	if len(views) != 1 {
		t.Fatalf("候选数 = %d", len(views))
	}
	view := views[0]
	if view.ID != "obj-1" || view.ObjectID != "obj-1" {
		t.Errorf("ID 与 ObjectID 必须是同一个标识：%+v", view)
	}
	if view.VariantCount != 2 || len(view.Variants) != 2 {
		t.Errorf("档位数 = %d / %d，期望 2", view.VariantCount, len(view.Variants))
	}
	if view.Variants[0].IsOriginal {
		t.Error("本轮不得出现原画档（[06 §6.7] G3）")
	}
	if view.UpdatedAt == "" || view.CreatedAt == "" {
		t.Errorf("时间字段为空：created=%q updated=%q", view.CreatedAt, view.UpdatedAt)
	}

	// 序列化后逐个秘密值都不能出现（B-721、B-722）。
	encoded, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("候选视图无法序列化: %v", err)
	}
	for _, secret := range []string{"394253653", "KEY1", "TOK1", "encfilekey", "stodownload", "Referer"} {
		if strings.Contains(string(encoded), secret) {
			t.Errorf("候选视图里出现了秘密 %q：%s", secret, encoded)
		}
	}
}

// 重复上报同一候选是常态：变体按 ID 合并而不是整条覆盖。
func TestSession_UpsertMergesVariants(t *testing.T) {
	registry := newSession()
	registry.upsert(exampleCandidate(), time.Now())

	partial := wechat.Candidate{
		ObjectID: "obj-1",
		Variants: []wechat.Variant{{
			ID: "v-new", QualityLabel: "1080p · 明确档 xWT120",
			Width: 1080, Height: 1920, DeliverySpec: "xWT120",
		}},
	}
	registry.upsert(partial, time.Now().Add(time.Second))

	views := registry.views()
	if len(views[0].Variants) != 3 {
		t.Fatalf("合并后档位数 = %d，期望 3（旧的不能消失）", len(views[0].Variants))
	}
	// 后到的更高档应当排到最前（偏好降序），默认档因此变成它。
	if views[0].Variants[0].ID != "v-new" {
		t.Errorf("偏好排序没生效：首个 = %q", views[0].Variants[0].ID)
	}
}

// 同资产地址的三个条件（[06 §8.2]）。
func TestAlternativeURLs_RequireSameAssetAndCredentials(t *testing.T) {
	chosen := wechat.MediaSecret{
		URL:        "https://media.example/stodownload",
		URLToken:   "?encfilekey=KEY1&token=TOK1",
		EncfileKey: "KEY1",
		Token:      "TOK1",
		IssuedOriginalURLs: []string{
			"https://media.example/stodownload?encfilekey=KEY1&token=TOK1&idx=1",
			"https://media.example/stodownload?encfilekey=KEY2&token=TOK1&idx=2",
			"https://other.example/stodownload?encfilekey=KEY1&token=TOK1",
		},
	}
	media := []wechat.MediaSecret{
		chosen,
		{
			URL:        "https://media.example/stodownload",
			URLToken:   "?encfilekey=KEY1&token=TOK1&idx=3",
			EncfileKey: "KEY1",
			Token:      "TOK1",
		},
		{
			URL:      "https://media.example/stodownload",
			URLToken: "?encfilekey=KEY1&token=TOK9&idx=4",
		},
	}

	got := alternativeURLs("https://media.example/stodownload?encfilekey=KEY1&token=TOK1", chosen, media)
	if len(got) != 2 {
		t.Fatalf("同资产地址数 = %d，期望 2：%v", len(got), got)
	}
	for _, raw := range got {
		if !strings.Contains(raw, "encfilekey=KEY1") || !strings.Contains(raw, "token=TOK1") {
			t.Errorf("候选地址缺 encfilekey/token：%q", raw)
		}
		if !strings.HasPrefix(raw, "https://media.example/stodownload") {
			t.Errorf("候选地址主机/路径不一致：%q", raw)
		}
	}
}

// 没有 encfilekey 的共用路径不构成身份（[06 §5.3]），因此不存在"同资产"备胎。
func TestAlternativeURLs_EmptyWithoutEncfileKey(t *testing.T) {
	chosen := wechat.MediaSecret{URL: "https://media.example/stodownload", URLToken: "?token=TOK1", Token: "TOK1"}
	media := []wechat.MediaSecret{chosen, {
		URL:      "https://media.example/stodownload",
		URLToken: "?token=TOK1&idx=1",
	}}

	if got := alternativeURLs("https://media.example/stodownload?token=TOK1", chosen, media); len(got) != 0 {
		t.Fatalf("没有 encfilekey 时不该给出备胎地址：%v", got)
	}
}

// 没有 objectId 的上报不得成为候选（[06 §5]：不按"最后到达的一条"猜测）。
func TestSession_IgnoresCandidateWithoutObjectID(t *testing.T) {
	registry := newSession()
	registry.upsert(wechat.Candidate{Title: "没有标识"}, time.Now())
	if registry.count() != 0 {
		t.Fatalf("无 objectId 的上报被登记了：%d", registry.count())
	}
}

// codeOf 取捕获层错误码。
func codeOf(t *testing.T, err error) string {
	t.Helper()
	var captureErr *Error
	if !errors.As(err, &captureErr) {
		t.Fatalf("不是捕获层错误：%v", err)
	}
	return captureErr.Code
}
