package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// 本文件覆盖 `/api/mode`（[04 §2.3]）。
//
// 核心断言是"**写入能被读回**"：这个键决定 `resolveMediaKind` 是否把计划改写成
// `browser` 模式（plans_validate.go:243-249），只回显不落库的实现在界面上看不出来，
// 但下载会走错分支。

// decodeModePayload 解析 `/api/mode` 的 data。
func decodeModePayload(t *testing.T, payload []byte) modeState {
	t.Helper()

	var state modeState
	if err := json.Unmarshal(decodeSuccess(t, payload), &state); err != nil {
		t.Fatalf("data 必须是 {browserDownloadMode:bool}：%v", err)
	}
	return state
}

// TestModeGet_DefaultsToDisabled：键不存在时必须是 `false`。
//
// 默认开启会让每一笔下载都要求扩展中转字节（[05 §3.1]），而扩展没在跑时
// 计划就永远停在等待上传 —— 默认值必须取"桌面端自己出站"。
func TestModeGet_DefaultsToDisabled(t *testing.T) {
	for _, stub := range []*stubService{{}, {settings: map[string]string{}}} {
		_, handler := newServer(t, stub)

		res, payload := doRequest(t, handler, http.MethodGet, PathMode, testOrigin, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("状态码应为 200，实际 %d：%s", res.StatusCode, payload)
		}
		if state := decodeModePayload(t, payload); state.BrowserDownloadMode {
			t.Fatal("未设置时必须回答 false")
		}
	}
}

// TestModeGet_ReadsEachStoredForm：库里的字面量有几种历史形态，都要读对。
//
// 读路径走 `Settings` 视图（`decodeBoolSetting`），所以裸 `1` 是权威形态
// （[03 §2.4] 声明该键为 int）；`"1"` 是必须容忍的脏值 —— 曾经用字符串写入的
// 版本会留下它，读不出来就等于"开关翻了、行为没变"；`true` 同理。
func TestModeGet_ReadsEachStoredForm(t *testing.T) {
	cases := map[string]bool{
		`"1"`:    true,
		`1`:      true,
		`true`:   true,
		`"0"`:    false,
		`0`:      false,
		`false`:  false,
		``:       false,
		`"yes"`:  false,
		`"TRUE"`: true,
	}
	for stored, want := range cases {
		stub := &stubService{settings: map[string]string{settingBrowserDownloadMode: stored}}
		_, handler := newServer(t, stub)

		res, payload := doRequest(t, handler, http.MethodGet, PathMode, testOrigin, nil)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("库里是 %q 时应 200，实际 %d：%s", stored, res.StatusCode, payload)
		}
		if got := decodeModePayload(t, payload).BrowserDownloadMode; got != want {
			t.Errorf("库里是 %q 时应答 %v，实际 %v", stored, want, got)
		}
	}
}

// TestModeGet_DatabaseFailureAnswersDisabled：读库失败按关闭回答，不返回 5xx。
//
// 这是查询当前模式，不是校验输入；把数据库抖动变成一个让扩展弹窗报错的响应，
// 只会让用户以为"扩展连不上桌面端"。
func TestModeGet_DatabaseFailureAnswersDisabled(t *testing.T) {
	stub := &stubService{settingsErr: errPlain("database is locked")}
	_, handler := newServer(t, stub)

	res, payload := doRequest(t, handler, http.MethodGet, PathMode, testOrigin, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("读库失败也应 200（按关闭回答），实际 %d：%s", res.StatusCode, payload)
	}
	if state := decodeModePayload(t, payload); state.BrowserDownloadMode {
		t.Fatal("读库失败时必须回答 false")
	}
}

// TestModePost_PersistsAndReadsBack：写入必须落库，且后续 GET 读得到。
//
// 这是本文件的重点用例：修复前 `/api/mode` 返回 501，扩展的开关写不进桌面端，
// 用户打开开关后下载仍走桌面端出站 —— 界面上完全看不出来。
func TestModePost_PersistsAndReadsBack(t *testing.T) {
	stub := &stubService{}
	_, handler := newServer(t, stub)

	res, payload := doRequest(t, handler, http.MethodPost, PathMode, testOrigin, []byte(`{"browserDownloadMode":true}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200，实际 %d：%s", res.StatusCode, payload)
	}
	if state := decodeModePayload(t, payload); !state.BrowserDownloadMode {
		t.Fatal("回包必须回显 true")
	}
	// 落库形态必须是**裸数字** `1`：[03 §2.4] 定义该键为 int，创建计划的热路径
	// `settingInt`（plans.go:425）按整数解析它。写成带引号的 `"1"` 会让
	// `resolveMediaKind` 读到 0，浏览器下载模式静默失效 —— 这是实测过的故障，
	// 所以这里断言的是"不带引号的 1"，不是"值里含有 1"。
	if got := stub.modeSetting(); got != "1" {
		t.Fatalf("落库值应为裸数字 1（不带引号），实际 %q", got)
	}

	res, payload = doRequest(t, handler, http.MethodGet, PathMode, testOrigin, nil)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("再次 GET 应 200，实际 %d：%s", res.StatusCode, payload)
	}
	if state := decodeModePayload(t, payload); !state.BrowserDownloadMode {
		t.Fatal("写入后 GET 必须读到 true")
	}
}

// TestModePost_DisableWritesZero：关闭同样要落库（否则"关不掉"）。
func TestModePost_DisableWritesZero(t *testing.T) {
	stub := &stubService{settings: map[string]string{settingBrowserDownloadMode: `"1"`}}
	_, handler := newServer(t, stub)

	res, payload := doRequest(t, handler, http.MethodPost, PathMode, testOrigin, []byte(`{"browserDownloadMode":false}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200，实际 %d：%s", res.StatusCode, payload)
	}
	if got := stub.modeSetting(); got != "0" {
		t.Fatalf("落库值应为裸数字 0（不带引号），实际 %q", got)
	}
	if state := decodeModePayload(t, payload); state.BrowserDownloadMode {
		t.Fatal("回包必须回显 false")
	}
}

// TestModePost_MissingFieldMeansDisabled：`{}` 按"关闭"处理 —— 载荷是单个
// 布尔字段，缺字段唯一合理的解读就是 false（与 GET 的默认值一致）。
func TestModePost_MissingFieldMeansDisabled(t *testing.T) {
	stub := &stubService{settings: map[string]string{settingBrowserDownloadMode: `"1"`}}
	_, handler := newServer(t, stub)

	res, payload := doRequest(t, handler, http.MethodPost, PathMode, testOrigin, []byte(`{}`))
	if res.StatusCode != http.StatusOK {
		t.Fatalf("状态码应为 200，实际 %d：%s", res.StatusCode, payload)
	}
	if got := stub.modeSetting(); got != "0" {
		t.Fatalf("缺字段应落库裸数字 0，实际 %q", got)
	}
}

// TestModePost_StoreFailureIsMapped：落库失败必须走统一错误映射（[04 §2.4]），
// 而不是回 200 —— 否则扩展以为模式已切换，实际没有。
func TestModePost_StoreFailureIsMapped(t *testing.T) {
	stub := &stubService{
		setSettingIntErr: errCoded(service.CodeInvalidSetting, "设置项取值非法"),
	}
	_, handler := newServer(t, stub)

	res, payload := doRequest(t, handler, http.MethodPost, PathMode, testOrigin, []byte(`{"browserDownloadMode":true}`))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid_setting 应映射成 400，实际 %d：%s", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != service.CodeInvalidSetting {
		t.Fatalf("错误码应为 %s，实际 %s", service.CodeInvalidSetting, code)
	}
}

// TestModePost_InvalidJSONIsBadRequest：请求体非法时报 `invalid_request`。
func TestModePost_InvalidJSONIsBadRequest(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	res, payload := doRequest(t, handler, http.MethodPost, PathMode, testOrigin, []byte(`{"browserDownloadMode":`))
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("非法 JSON 应 400，实际 %d：%s", res.StatusCode, payload)
	}
	if code := decodeError(t, payload).Code; code != CodeInvalidRequest {
		t.Fatalf("错误码应为 %s，实际 %s", CodeInvalidRequest, code)
	}
}

// TestMode_RequiresOrigin：两个方法都要过 Origin 白名单（[04 §2.2] 只有
// `/health` 例外）——`/api/mode` 能改下载行为，不能对任意网页开放。
func TestMode_RequiresOrigin(t *testing.T) {
	_, handler := newServer(t, &stubService{})

	for _, tc := range []struct {
		method string
		body   []byte
	}{
		{http.MethodGet, nil},
		{http.MethodPost, []byte(`{"browserDownloadMode":true}`)},
	} {
		res, payload := doRequest(t, handler, tc.method, PathMode, "", tc.body)
		if res.StatusCode != http.StatusForbidden {
			t.Fatalf("%s 缺 Origin 应 403，实际 %d：%s", tc.method, res.StatusCode, payload)
		}
		if code := decodeError(t, payload).Code; code != CodeForbiddenOrigin {
			t.Fatalf("%s 错误码应为 %s，实际 %s", tc.method, CodeForbiddenOrigin, code)
		}
	}
}
