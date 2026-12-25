package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/service"
)

// 测试的整体策略（[12 §5]）：
//
//   - 用 `httptest` 与本地回环，**不依赖外网**（T3）；
//   - 数据目录用 `t.TempDir()` 重定向，**不污染用户目录**（T2）——
//     端口发现文件就落在 `%LOCALAPPDATA%\LiudiDownloader\` 下，
//     不重定向就会真的去动用户机器上的文件；
//   - 命名一律 `Test<被测>_<场景>`（[12 §2]）。
//
// 关于 Service：本包只需要它满足一张方法表。测试里的 stub **只承载测试所需行为**，
// 不含任何业务规则——业务规则在 internal/service，本包不复制也不模拟它们
// （[04 §1.2]：Handler 不含业务逻辑，那么它的测试也不该造一份业务规则）。

// testOrigin 是测试用的白名单值。
//
// 刻意**不复用** `DefaultExtensionOrigin`：白名单是否真的生效，只有在一个
// "不等于默认值"的取值上才能测出来（用默认值测，即使比较逻辑被写成恒真也会通过）。
// 真实 ID 的正确性由 [07 §1.1] 的文档对照与编译常量本身保证。
const testOrigin = "chrome-extension://test-only-origin"

// TestMain 把数据目录重定向到临时目录（T2）。
//
// `platform.DataDir()` 走 `os.UserCacheDir()`，Windows 上即 `%LocalAppData%`。
// 在 Windows 上环境变量名大小写不敏感，Go 的 `os.Getenv` 因此能命中 `LocalAppData`。
func TestMain(m *testing.M) {
	temp, err := os.MkdirTemp("", "liudi-api-test-*")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.RemoveAll(temp) }()

	original, had := os.LookupEnv("LocalAppData")
	if err := os.Setenv("LocalAppData", temp); err != nil {
		panic(err)
	}
	code := m.Run()
	if had {
		_ = os.Setenv("LocalAppData", original)
	} else {
		_ = os.Unsetenv("LocalAppData")
	}
	os.Exit(code)
}

// stubService 是 Service 的最小替身：每个方法返回预置的结果。
//
// 它不实现任何业务判断（不校验状态、不决定重试），因为那正是本包**不该有**的东西；
// 测试要验证的是"错误被原样转发成什么格式"，而不是"业务规则对不对"。
type stubService struct {
	// settingValue / settingErr 承载 `settings.extension_origin` 的读取
	// （[04 §2.2] 的开发调试覆盖值）。
	settingValue string
	settingErr   error

	// settings 让用例**按键**给值。
	//
	// 必须存在的原因：`New` 在装配期会读 `settings.extension_origin` 并把返回值
	// 当作 Origin 白名单覆盖（server.go:116 的 resolveOrigin）。若某个用例为了测
	// 别的键而写 `settingValue`，它同时会把 Origin 白名单改掉，之后所有请求都成
	// 403 —— 那是测试替身的耦合，不是被测代码的行为。
	settings map[string]string

	// setSettingIntErr / settingsErr 让 `/api/mode` 的两条失败路径可测：
	// 写入失败与读取失败（数据库不可用等）。
	setSettingIntErr error
	settingsErr      error

	healthErr    error
	healthView   service.HealthView
	planView     service.PlanView
	planErr      error
	page         service.Paged[service.PlanView]
	plansListErr error
	createErr    error
	removeErr    error
	// openTarget / openErr 供 `/api/plan/open` 回放：空 target 视为 folder。
	openTarget string
	openErr    error
	// importErr 供 `/api/plan/import`（补导 Eagle）回放失败路径。
	importErr error

	// 浏览器中转（P6，[04 §2.5]）的预置返回：本包只验证"请求被正确解析、
	// 结果被正确序列化、错误被正确转发"，会话/上限/校验的规则由
	// internal/service 的测试覆盖。
	uploadBeginView  service.UploadSessionView
	uploadBeginErr   error
	uploadChunkView  service.UploadChunkView
	uploadChunkErr   error
	uploadFinishView service.UploadFinishView
	uploadFinishErr  error
	// uploadFinishReq 记下 handler 实际交给 Service 的入参：可选字段（如 `reason`）
	// 必须原样转发，丢字段只有在这里才测得出来。
	uploadFinishReq service.UploadFinishRequest
}

// Setting 复刻 `*service.Service` 的读取语义（[03 §2.4]）：
// 键不存在或值不是字符串时返回 fallback，且**不报错**。
//
// 查找顺序：按键的 settings → settingValue（历史用例的"任意键都答这个值"）→ fallback。
func (s *stubService) Setting(_ context.Context, key string, fallback string) (string, error) {
	if s.settingErr != nil {
		return fallback, s.settingErr
	}
	if value, ok := s.settings[key]; ok && value != "" {
		return value, nil
	}
	if s.settingValue == "" {
		return fallback, nil
	}
	return s.settingValue, nil
}

// SetSettingInt 复刻写入语义：真实 Service 用 `json.Marshal(int)` 落成**裸数字**
// （service.go 的 SetSettingInt），所以这里存的也是不带引号的文本 ——
// 用例断言 `"1"` 时比较的正是"裸数字 1"，而带引号的 `"1"` 是必须避免的形态。
//
// **不**写 settingValue：那个字段同时扮演 origin 覆盖值，写它会改动白名单。
func (s *stubService) SetSettingInt(_ context.Context, key string, value int) error {
	if s.setSettingIntErr != nil {
		return s.setSettingIntErr
	}
	if s.settings == nil {
		s.settings = map[string]string{}
	}
	s.settings[key] = strconv.Itoa(value)
	return nil
}

// Settings 复刻视图读取：本包只用到 `browserDownloadMode`（mode.go 的读路径）。
//
// 它读的是**同键在库里的字面量**，再交给 `stubDecodeBool` 还原 —— 这样
// "写入后能读回"才真的走了一遍读写往返，而不是测试自己记了个布尔。
func (s *stubService) Settings(context.Context) (service.SettingsView, error) {
	if s.settingsErr != nil {
		return service.SettingsView{}, s.settingsErr
	}
	return service.SettingsView{BrowserDownloadMode: stubDecodeBool(s.modeSetting())}, nil
}

// stubDecodeBool 复刻 `service.decodeBoolSetting` 认可的形态（裸 `1`/`0`、
// `true`/`false`、以及带引号的历史脏值）。真实解码器的形态表由 internal/service
// 的测试覆盖，这里只保证 handler 用对了入口。
func stubDecodeBool(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if parsed, err := strconv.ParseBool(trimmed); err == nil {
		return parsed
	}
	var quoted string
	if err := json.Unmarshal([]byte(trimmed), &quoted); err != nil {
		return false
	}
	parsed, err := strconv.ParseBool(strings.TrimSpace(quoted))
	return err == nil && parsed
}

// modeSetting 返回替身里 `browser_download_mode` 的当前值（未写过时为空串）。
func (s *stubService) modeSetting() string {
	if s.settings == nil {
		return ""
	}
	return s.settings["browser_download_mode"]
}

func (s *stubService) Health(context.Context) (service.HealthView, error) {
	if s.healthErr != nil {
		return service.HealthView{}, s.healthErr
	}
	return s.healthView, nil
}

func (s *stubService) PlanCreate(context.Context, service.CreatePlanRequest) (service.PlanView, error) {
	if s.createErr != nil {
		return service.PlanView{}, s.createErr
	}
	return s.planView, nil
}

func (s *stubService) PlanGet(context.Context, string) (service.PlanView, error) {
	if s.planErr != nil {
		return service.PlanView{}, s.planErr
	}
	return s.planView, nil
}

func (s *stubService) PlansList(context.Context, []string, int, int) (service.Paged[service.PlanView], error) {
	if s.plansListErr != nil {
		return service.Paged[service.PlanView]{}, s.plansListErr
	}
	return s.page, nil
}

func (s *stubService) PlanStop(context.Context, string) (service.PlanView, error) {
	if s.planErr != nil {
		return service.PlanView{}, s.planErr
	}
	return s.planView, nil
}

func (s *stubService) PlanRetry(context.Context, string) (service.PlanView, error) {
	if s.planErr != nil {
		return service.PlanView{}, s.planErr
	}
	return s.planView, nil
}

func (s *stubService) PlanRemove(context.Context, string) error {
	return s.removeErr
}

// PlanOpen 回放预置结果：`openTarget` 是实际使用的 target，`openErr` 是失败原因。
func (s *stubService) PlanOpen(context.Context, string, string) (string, error) {
	if s.openErr != nil {
		return "", s.openErr
	}
	if s.openTarget == "" {
		return service.OpenTargetFolder, nil
	}
	return s.openTarget, nil
}

// RetryEagleImport 回放 `/api/plan/import` 的预置结果（补导 Eagle）。
func (s *stubService) RetryEagleImport(context.Context, string) error {
	return s.importErr
}

// 浏览器中转（P6，[04 §2.5]）：三个方法只回放预置结果。
//
// 它们存在是为了满足 [serviceAPI]——本包的 handler 必须能被单独测试，
// 不能因为"Service 还没接线"而只能跑整体测试。
func (s *stubService) UploadBegin(context.Context, service.UploadBeginRequest) (service.UploadSessionView, error) {
	if s.uploadBeginErr != nil {
		return service.UploadSessionView{}, s.uploadBeginErr
	}
	return s.uploadBeginView, nil
}

func (s *stubService) UploadChunk(context.Context, service.UploadChunkRequest) (service.UploadChunkView, error) {
	if s.uploadChunkErr != nil {
		return service.UploadChunkView{}, s.uploadChunkErr
	}
	return s.uploadChunkView, nil
}

func (s *stubService) UploadFinish(_ context.Context, req service.UploadFinishRequest) (service.UploadFinishView, error) {
	s.uploadFinishReq = req
	if s.uploadFinishErr != nil {
		return service.UploadFinishView{}, s.uploadFinishErr
	}
	return s.uploadFinishView, nil
}

// codedError 复刻"方法形态"的错误（`Code()` / `Message()`）。
//
// 它存在的意义是覆盖本包错误提取的**第二条路径**：实际使用的 `service.Error`
// 把码与消息放在导出字段上，而 `internal/download` 的错误用的是方法。
// 两条路径都要有测试，将来统一成哪一种都不会静默失效。
type codedError struct {
	code    string
	message string
	cause   error
}

func (e *codedError) Error() string   { return e.message }
func (e *codedError) Code() string    { return e.code }
func (e *codedError) Message() string { return e.message }
func (e *codedError) Unwrap() error   { return e.cause }

// errCoded 造一个带稳定码的错误。
//
// 直接用 `*service.Error`（**生产路径的形状**）而不是本包的复刻品：
// 测试要验证的是"真实的 Service 错误被转发成什么"，用自造类型测出来的结果
// 不能代表生产行为。
func errCoded(code, message string) error {
	return &service.Error{Code: code, Message: message}
}

// newServer 造一个只跑路由的 Server，返回它与 handler。
//
// 不调用 `Start`：绝大多数用例要测的是协议层行为，绑定真实端口只会引入
// 端口占用与清理的噪声（那部分由 server_test.go 单独覆盖）。
func newServer(t *testing.T, svc serviceAPI) (*Server, http.Handler) {
	t.Helper()
	srv, err := New(Options{Service: svc, OriginWhitelist: testOrigin})
	if err != nil {
		t.Fatalf("New 失败: %v", err)
	}
	return srv, srv.handler
}

// doRequest 发一个请求到给定的 handler，返回响应与响应体。
//
// origin 为空表示**不带** `Origin` 头——这正是 [04 §2.2] 要求被 403 的情形之一，
// 因此不能给它一个默认值。
func doRequest(t *testing.T, handler http.Handler, method, target, origin string, body []byte) (*http.Response, []byte) {
	t.Helper()

	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	res := rec.Result()
	defer func() { _ = res.Body.Close() }()

	payload, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("读取响应体失败: %v", err)
	}
	return res, payload
}

// decodeError 解析错误信封，并顺带断言它符合 [04 §2.4] 的形状。
func decodeError(t *testing.T, payload []byte) errorBody {
	t.Helper()

	var envelope struct {
		OK    bool `json:"ok"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("错误响应不是合法 JSON: %v（原文 %q）", err, payload)
	}
	if envelope.OK {
		t.Fatalf("失败响应的 ok 必须为 false，实际为 true：%q", payload)
	}
	if envelope.Error == nil {
		t.Fatalf("失败响应缺少 error 对象：%q", payload)
	}
	if envelope.Error.Code == "" {
		t.Fatalf("失败响应缺少稳定错误码：%q", payload)
	}
	if envelope.Error.Message == "" {
		t.Fatalf("失败响应缺少可展示消息：%q", payload)
	}
	return errorBody{Code: envelope.Error.Code, Message: envelope.Error.Message}
}

// decodeSuccess 解析成功信封，返回 data 的原始 JSON。
func decodeSuccess(t *testing.T, payload []byte) json.RawMessage {
	t.Helper()

	var envelope struct {
		OK   bool            `json:"ok"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		t.Fatalf("成功响应不是合法 JSON: %v（原文 %q）", err, payload)
	}
	if !envelope.OK {
		t.Fatalf("成功响应的 ok 必须为 true：%q", payload)
	}
	return envelope.Data
}

// assertNoPathLike 断言消息里没有路径或凭据痕迹（[04 §2.4]、[12 §3.3] 的 E3、B-303）。
//
// 这是**机械检查**而不是措辞检查：它同时覆盖"本包自己写的消息"与
// "从 Service 透传过来的消息"——后者才是容易漏的那一类。
func assertNoPathLike(t *testing.T, message string) {
	t.Helper()
	if pathLike.MatchString(message) {
		t.Fatalf("消息不得包含路径或凭据形态的内容：%q", message)
	}
	if strings.ContainsAny(message, "\r\n\t") {
		t.Fatalf("消息必须是单行短文案：%q", message)
	}
	lower := strings.ToLower(message)
	for _, forbidden := range []string{"cookie", "authorization", "bearer ", "decode_key", "token="} {
		if strings.Contains(lower, forbidden) {
			t.Fatalf("消息不得包含秘密类关键词 %q：%q", forbidden, message)
		}
	}
}
