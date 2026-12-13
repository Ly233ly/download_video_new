package wechat

import (
	"strings"
	"testing"
)

const sampleCandidateBody = `{
  "action": "candidate",
  "objectId": "object-1234",
  "nonceId": "nonce-1",
  "title": "标题",
  "author": "作者",
  "authorId": "author-1",
  "authorAvatar": "https://avatar.example.test/a.png",
  "sourceUrl": "https://page.example.test/detail?objectId=object-1234",
  "createdAt": 1700000000,
  "current": false,
  "unknownField": "should be dropped",
  "media": [{
    "url": "https://cdn.example.test/stodownload?encfilekey=abc&token=tok&X-snsvideoflag=xWT111",
    "urlToken": "&extra=1",
    "decodeKey": "394253653",
    "mediaType": 4,
    "width": 1080,
    "height": 1440,
    "durationMs": 30000,
    "fileSize": 50833261,
    "coverUrl": "https://cover.example.test/c.jpg",
    "issuedOriginalUrls": ["https://cdn.example.test/stodownload?encfilekey=abc&token=tok"],
    "specs": [
      {"width": 720, "height": 960, "durationMs": 30000, "fileFormat": "xWT111", "videoBitrate": 1000},
      {"width": 576, "height": 768, "durationMs": 30000, "fileFormat": "xWT112"}
    ]
  }]
}`

// TestParseReport_CandidateWhitelist 覆盖 [06 §4.1] 的字段白名单：已知字段入表，
// 未知字段（含 sourceUrl / authorAvatar）直接丢弃，绝不整体透传。
func TestParseReport_CandidateWhitelist(t *testing.T) {
	report, err := ParseReport([]byte(sampleCandidateBody))
	if err != nil {
		t.Fatalf("解析上报失败: %v", err)
	}
	if report.Action != ActionCandidate || report.ObjectID != "object-1234" {
		t.Fatalf("候选身份不符: %+v", report)
	}
	if report.Title != "标题" || report.Author != "作者" || report.NonceID != "nonce-1" {
		t.Fatalf("文案字段不符: %+v", report)
	}
	if len(report.Media) != 1 {
		t.Fatalf("应登记 1 条媒体，实际 %d", len(report.Media))
	}
	media := report.Media[0]
	if media.DecodeKey != "394253653" || media.FileSize != 50833261 {
		t.Fatalf("媒体秘密字段不符: %+v", media)
	}
	if len(media.Specs) != 2 {
		t.Fatalf("spec 应解析出 2 条，实际 %d", len(media.Specs))
	}
	if media.Specs[0].Bitrate != 1000 {
		t.Fatalf("videoBitrate 应回落到 bitrate，实际 %d", media.Specs[0].Bitrate)
	}
	if len(media.IssuedOriginalURLs) != 1 {
		t.Fatalf("原画签发地址应保留 1 条，实际 %d", len(media.IssuedOriginalURLs))
	}
}

// TestParseReport_RejectsUnknownAction：action 取值域固定为四种（[06 §4.1]）。
func TestParseReport_RejectsUnknownAction(t *testing.T) {
	_, err := ParseReport([]byte(`{"action":"evil"}`))
	if err == nil || err.Code != CodeBadRequest {
		t.Fatalf("未知 action 必须按 capture_bad_request 拒绝，实际 %v", err)
	}
}

// TestParseReport_DiagnosticReasons 覆盖 [04 §5.3] 的九个取值：全收，其余拒。
func TestParseReport_DiagnosticReasons(t *testing.T) {
	reasons := []string{
		DiagInternalAPIObserved,
		DiagOriginalIssuerReady,
		DiagOriginalIssuerFailed,
		DiagOriginalPageSessionReady,
		DiagOriginalPageSessionFailed,
		DiagOriginalRefreshReady,
		DiagOriginalRefreshFailed,
		DiagCurrentVideoAmbiguous,
		DiagMissingObjectID,
	}
	for _, reason := range reasons {
		report, err := ParseReport([]byte(`{"action":"diagnostic","reason":"` + reason + `","count":2}`))
		if err != nil {
			t.Fatalf("已登记的 reason %s 应被接受: %v", reason, err)
		}
		if report.Count != 2 {
			t.Fatalf("count 应原样保留，实际 %d", report.Count)
		}
	}
	if _, err := ParseReport([]byte(`{"action":"diagnostic","reason":"made_up"}`)); err == nil {
		t.Fatal("未登记的 reason 必须拒绝")
	}
}

// TestParseReport_RejectsBadIdentity：内容标识形状不符必须拒绝。
func TestParseReport_RejectsBadIdentity(t *testing.T) {
	for _, objectID := range []string{"", "ab", "has space", "has/slash", "有中文"} {
		body := `{"action":"active","objectId":"` + objectID + `","version":1}`
		if _, err := ParseReport([]byte(body)); err == nil {
			t.Fatalf("非法内容标识必须拒绝: %q", objectID)
		}
	}
}

// TestParseReport_MediaCountLimit 覆盖媒体条数上限（超出即拒绝，不截断）。
func TestParseReport_MediaCountLimit(t *testing.T) {
	media := strings.Repeat(`{"url":"https://cdn.example.test/a?encfilekey=k&token=t"},`, maxMediaItems+1)
	body := `{"action":"candidate","objectId":"object-1234","media":[` + strings.TrimSuffix(media, ",") + `]}`
	if _, err := ParseReport([]byte(body)); err == nil {
		t.Fatal("超出媒体条数上限必须拒绝")
	}
}

// TestParseReport_DecodeKeyRules 覆盖 [06 §8.1] D1：0 或缺失＝明文，格式错误必须拒绝。
func TestParseReport_DecodeKeyRules(t *testing.T) {
	cases := []struct {
		key      string
		want     string
		wantFail bool
	}{
		{key: "0", want: ""},
		{key: "", want: ""},
		{key: "394253653", want: "394253653"},
		{key: "0xC0FFEE", want: "0xC0FFEE"},
		{key: "not-a-key", wantFail: true},
		{key: "-1", wantFail: true},
	}
	for _, item := range cases {
		body := `{"action":"candidate","objectId":"object-1234","media":[{"url":"https://cdn.example.test/a?token=t","decodeKey":"` + item.key + `"}]}`
		report, err := ParseReport([]byte(body))
		if item.wantFail {
			if err == nil {
				t.Fatalf("解密键 %q 必须拒绝", item.key)
			}
			continue
		}
		if err != nil {
			t.Fatalf("解密键 %q 应被接受: %v", item.key, err)
		}
		if report.Media[0].DecodeKey != item.want {
			t.Fatalf("解密键 %q 归一化结果应为 %q，实际 %q", item.key, item.want, report.Media[0].DecodeKey)
		}
	}
}

// TestParseReport_PrivateMediaURLRejected 拒绝内网地址：不得让页面驱动本机发请求。
func TestParseReport_PrivateMediaURLRejected(t *testing.T) {
	for _, mediaURL := range []string{
		"http://cdn.example.test/a",
		"https://127.0.0.1/a",
		"https://localhost/a",
		"https://user:pass@cdn.example.test/a",
	} {
		body := `{"action":"candidate","objectId":"object-1234","media":[{"url":"` + mediaURL + `"}]}`
		if _, err := ParseReport([]byte(body)); err == nil {
			t.Fatalf("媒体地址 %q 必须拒绝", mediaURL)
		}
	}
}

// TestBuildCandidate_HeaderSubset：只带 UA / Referer / Accept-Language，不含 Cookie。
func TestBuildCandidate_HeaderSubset(t *testing.T) {
	report, err := ParseReport([]byte(sampleCandidateBody))
	if err != nil {
		t.Fatalf("解析上报失败: %v", err)
	}
	candidate, buildErr := BuildCandidate(report, map[string]string{
		"User-Agent":      "MicroMessenger/1",
		"Referer":         "https://page.example.test/detail",
		"Accept-Language": "zh-CN",
		"Cookie":          "secret=1",
		"X-Extra":         "nope",
	})
	if buildErr != nil {
		t.Fatalf("构造候选失败: %v", buildErr)
	}
	headers := candidate.Media[0].Headers
	if len(headers) != 3 {
		t.Fatalf("会话头应只保留 3 项，实际 %v", headers)
	}
	if _, exists := headers["Cookie"]; exists {
		t.Fatal("页面 Cookie 不得随候选进入内存媒体信息")
	}
	if headers["User-Agent"] != "MicroMessenger/1" {
		t.Fatalf("UA 应保留，实际 %v", headers)
	}
	if len(candidate.Variants) != 3 {
		t.Fatalf("候选应含 3 个档位，实际 %d", len(candidate.Variants))
	}
	// 顺序与 bridge 应答一致：第一个档位是面积最大的播放档。
	if candidate.Variants[0].Width != 1080 {
		t.Fatalf("候选档位应按偏好降序，实际首项 %+v", candidate.Variants[0])
	}
}

// TestPeekActionAndStatus：失败应答的 action 回填与状态码映射。
func TestPeekActionAndStatus(t *testing.T) {
	if got := PeekAction([]byte(`{"action":"download","objectId":"x"}`)); got != ActionDownload {
		t.Fatalf("应取到 action，实际 %q", got)
	}
	if got := PeekAction([]byte("not json")); got != "" {
		t.Fatalf("无法解析时应返回空串，实际 %q", got)
	}
	if StatusForCode(CodeSessionMismatch) != 403 {
		t.Fatal("会话不符必须是 403")
	}
	if StatusForCode(CodePayloadTooLarge) != 413 {
		t.Fatal("超限必须是 413")
	}
	if code := StatusForCode(CodeInternalError); code < 400 || code > 599 {
		t.Fatal("任何错误码都必须映射到非 2xx")
	}
}
