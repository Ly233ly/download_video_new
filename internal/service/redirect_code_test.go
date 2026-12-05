package service

import (
	"testing"

	"github.com/Ly233ly/download_video_new/internal/media"
)

// 跨源重定向码在 media 与 service **两处**登记（[17 §4.2.3] 第 5 条）：
// 两边的码字符串必须完全一致、用户文案必须与 [17 §4.2.1] 的契约值一致，
// 否则引擎落库的码与绑定层展示的码/文案会各自漂移。
func TestRedirectCrossOriginCode_MatchesMedia(t *testing.T) {
	const (
		wantCode    = "download_redirect_cross_origin"
		wantMessage = "下载地址跳转到了不同来源，已中止以保护请求凭据"
	)

	if CodeRedirectCrossOrigin != wantCode {
		t.Errorf("service 侧码 = %q，期望 %q（[12 §3.1] 稳定枚举）", CodeRedirectCrossOrigin, wantCode)
	}
	if got := string(media.CodeRedirectCrossOrigin); got != wantCode {
		t.Errorf("media 侧码 = %q，期望 %q（两处必须一致）", got, wantCode)
	}
	if got := MessageForCode(CodeRedirectCrossOrigin); got != wantMessage {
		t.Errorf("service 侧文案 = %q，期望 %q", got, wantMessage)
	}
	if got := media.CodeRedirectCrossOrigin.Message(); got != wantMessage {
		t.Errorf("media 侧文案 = %q，期望 %q", got, wantMessage)
	}

	// 不可重试（[05 §7.2]）：安全策略的主动拒绝，重试只会被再拒绝一次。
	if IsRetryableCode(CodeRedirectCrossOrigin) {
		t.Error("跨源重定向不得参与自动退避重试（service 侧）")
	}
	if media.Retryable(media.CodeRedirectCrossOrigin) {
		t.Error("跨源重定向不得参与自动退避重试（media 侧）")
	}
}
