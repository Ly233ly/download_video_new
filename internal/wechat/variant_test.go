package wechat

import (
	"strings"
	"testing"
)

// sampleFeed 是 [06 §6.6] 的样本形状：外层声明 1080×1440 与更大字节数，
// spec 里是两档 720×960 / 576×768，地址上带当前播放档的 X-snsvideoflag。
func sampleFeed() MediaSecret {
	return MediaSecret{
		URL:        "https://cdn.example.test/stodownload?encfilekey=abc&token=tok&X-snsvideoflag=xWT111",
		Width:      1080,
		Height:     1440,
		FileSize:   50833261,
		DurationMs: 30000,
		MediaType:  4,
		DecodeKey:  "394253653",
		Specs: []MediaSpec{
			{Width: 720, Height: 960, DurationMs: 30000, FileFormat: "xWT111", Bitrate: 1000},
			{Width: 576, Height: 768, DurationMs: 30000, FileFormat: "xWT112", Bitrate: 800},
		},
	}
}

// TestBuildVariants_PlaybackAndSpecs 覆盖 [06 §6.1]/[06 §6.2]：
// 播放档必须登记（宽高取媒体声明值）、每个 spec 一档、isOriginal 恒为 false、
// 顺序按偏好降序。
func TestBuildVariants_PlaybackAndSpecs(t *testing.T) {
	variants, err := BuildVariants("object-1234", sampleFeed())
	if err != nil {
		t.Fatalf("构造档位失败: %v", err)
	}
	if len(variants) != 3 {
		t.Fatalf("应得到 3 个档位（播放档 + 2 个 spec），实际 %d", len(variants))
	}
	playback := variants[0]
	if playback.DeliverySpec != "xWT111" {
		t.Fatalf("播放档的 deliverySpec 应取地址上的值，实际 %q", playback.DeliverySpec)
	}
	if playback.Width != 1080 || playback.Height != 1440 {
		t.Fatalf("播放档宽高应取媒体声明值 1080×1440，实际 %d×%d", playback.Width, playback.Height)
	}
	if playback.FileSize != 50833261 {
		t.Fatalf("播放档应带媒体声明的字节数，实际 %d", playback.FileSize)
	}
	if !playback.Encrypted {
		t.Fatal("有 decodeKey 时档位必须标记 encrypted")
	}
	for _, variant := range variants {
		if variant.IsOriginal {
			t.Fatal("本轮不得产出原画档位（[06 §6.7] G3）")
		}
		if variant.QualityLabel == "" {
			t.Fatal("quality 不得为空（否则菜单退化成「自动质量」）")
		}
		if strings.Contains(variant.QualityLabel, "高清") || strings.Contains(variant.QualityLabel, "原画") {
			t.Fatalf("档位文案不得宣称高清/原画（B-723）：%q", variant.QualityLabel)
		}
	}
	for index := 1; index < len(variants); index++ {
		previous, current := variants[index-1], variants[index]
		if previous.Width*previous.Height < current.Width*current.Height {
			t.Fatalf("档位必须按面积降序：%+v 排在 %+v 之前", previous, current)
		}
	}
	if variants[1].DeliverySpec != "xWT111" || variants[1].Width != 720 {
		t.Fatalf("第二档应是 spec 的 xWT111(720×960)，实际 %+v", variants[1])
	}
	if !strings.Contains(variants[2].QualityLabel, "明确档 xWT112") {
		t.Fatalf("明确档文案应标注 X-snsvideoflag 值，实际 %q", variants[2].QualityLabel)
	}
}

// TestBuildVariants_StableIDs 保证 bridge 应答与 candidate 事件的 variants[].id
// 逐字一致（[06 §4.1]）：同一份输入必须得到同一组 ID。
func TestBuildVariants_StableIDs(t *testing.T) {
	first, err := BuildVariants("object-1234", sampleFeed())
	if err != nil {
		t.Fatalf("构造档位失败: %v", err)
	}
	second, err := BuildVariants("object-1234", sampleFeed())
	if err != nil {
		t.Fatalf("构造档位失败: %v", err)
	}
	for index := range first {
		if first[index].ID != second[index].ID {
			t.Fatalf("档位 ID 不稳定：%s != %s", first[index].ID, second[index].ID)
		}
	}
	other := sampleFeed()
	other.Specs[1].FileFormat = "xWT113"
	third, err := BuildVariants("object-1234", other)
	if err != nil {
		t.Fatalf("构造档位失败: %v", err)
	}
	if third[2].ID == first[2].ID {
		t.Fatal("不同 spec 必须得到不同档位 ID")
	}
}

// TestBuildVariants_NoIssuedOriginal 覆盖 [06 §6.7]：即使页面重新签发了原画地址、
// 外层字节数更大，也不得产出声明式原画。
func TestBuildVariants_NoIssuedOriginal(t *testing.T) {
	feed := sampleFeed()
	feed.IssuedOriginalURLs = []string{"https://cdn.example.test/stodownload?encfilekey=abc&token=tok"}
	variants, err := BuildVariants("object-1234", feed)
	if err != nil {
		t.Fatalf("构造档位失败: %v", err)
	}
	for _, variant := range variants {
		if variant.IsOriginal {
			t.Fatal("不得因页面签发地址而产出原画档位")
		}
	}
}

// TestBuildVariants_RejectsNonHTTPS 保证只在 https 上登记档位。
func TestBuildVariants_RejectsNonHTTPS(t *testing.T) {
	feed := sampleFeed()
	feed.URL = "http://cdn.example.test/stodownload?token=tok"
	if _, err := BuildVariants("object-1234", feed); err == nil {
		t.Fatal("非 https 地址必须拒绝")
	}
}

// TestDeliveryURL_ReplacesSelectorOnce 覆盖 [06 §6.5]：大小写不敏感替换，且只能存在一次。
func TestDeliveryURL_ReplacesSelectorOnce(t *testing.T) {
	raw := "https://cdn.example.test/stodownload?a=1&X-SNSVIDEOFLAG=old&b=2&x-snsvideoflag=old2#frag"
	got := deliveryURL(raw, "xWT112")
	if strings.Count(strings.ToLower(got), "x-snsvideoflag") != 1 {
		t.Fatalf("档位选择参数必须只出现一次：%s", got)
	}
	if !strings.Contains(got, "x-snsvideoflag=xWT112") {
		t.Fatalf("应写入新的档位值：%s", got)
	}
	if !strings.Contains(got, "a=1") || !strings.Contains(got, "b=2") {
		t.Fatalf("其余查询段必须逐字保留：%s", got)
	}
	if !strings.HasSuffix(got, "#frag") {
		t.Fatalf("片段必须保留：%s", got)
	}
}

// TestDeliverySpecOf_CaseInsensitive 验证从地址上取值的大小写不敏感。
func TestDeliverySpecOf_CaseInsensitive(t *testing.T) {
	if got := deliverySpecOf("https://cdn.example.test/x?X-SnsVideoFlag=xWT128&b=2"); got != "xWT128" {
		t.Fatalf("应大小写不敏感地取到档位值，实际 %q", got)
	}
	if got := deliverySpecOf("https://cdn.example.test/x?a=1"); got != "" {
		t.Fatalf("没有选择参数时应返回空串，实际 %q", got)
	}
}

// TestBridgeView_QualityAlwaysPresent 覆盖 [06 §4.1] 的 bridge 侧字段要求。
func TestBridgeView_QualityAlwaysPresent(t *testing.T) {
	variants, err := BuildVariants("object-1234", sampleFeed())
	if err != nil {
		t.Fatalf("构造档位失败: %v", err)
	}
	view := BridgeView(variants)
	if len(view.Variants) != len(variants) {
		t.Fatalf("视图必须与档位一一对应")
	}
	for index, item := range view.Variants {
		if item.Quality == "" {
			t.Fatalf("bridge 视图的 quality 不得为空（下标 %d）", index)
		}
		if item.ID != variants[index].ID {
			t.Fatalf("bridge 视图的 id 必须与事件侧的 id 逐字一致：%s != %s", item.ID, variants[index].ID)
		}
	}
}

// TestVariantPreference_ExplicitFirst 覆盖 [06 §6.2]：有明确档优先，其次面积。
func TestVariantPreference_ExplicitFirst(t *testing.T) {
	explicit := Variant{DeliverySpec: "xWT111", Width: 720, Height: 960}
	plain := Variant{Width: 1080, Height: 1440}
	ordered := []Variant{plain, explicit}
	SortVariants(ordered)
	if ordered[0].DeliverySpec != "xWT111" {
		t.Fatal("明确档必须排在无 deliverySpec 的档位之前")
	}
}
