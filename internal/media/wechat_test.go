package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// 视频号下载期接入的测试（[06 §8.2]/[06 §8.3]、[05 §6]）。
//
// 覆盖三件事：秘密的字符串化遮蔽、`§8.2` 的有界重试选路、`§8.3` 的交付前置校验
// （字节数、原画分辨率、明确档分辨率）与“校验失败即删除结果、不降级交付”。

// TestWechatContext_StringHidesSecrets 断言上下文被字符串化时**一个字段都不泄露**（B-722）。
func TestWechatContext_StringHidesSecrets(t *testing.T) {
	ctx := &WechatContext{
		DecodeKey:       "394253653",
		Spec:            "original",
		DeclaredSize:    50833261,
		DeclaredWidth:   1080,
		DeclaredHeight:  1440,
		AlternativeURLs: []string{"https://finder.video.qq.com/stodownload?encfilekey=secret&token=secret"},
	}
	printed := fmt.Sprintf("%v|%+v|%s", ctx, ctx, ctx)
	for _, secret := range []string{"394253653", "original", "50833261", "1080", "encfilekey", "stodownload"} {
		if strings.Contains(printed, secret) {
			t.Fatalf("String() 泄露了 %q：%s", secret, printed)
		}
	}
	if !strings.Contains(printed, "视频号上下文已隐藏") {
		t.Fatalf("String() 没有给出遮蔽占位串：%s", printed)
	}
}

// TestWechatParseDecodeKey 落实 [06 §8.1] 的 D1：十进制或 `0x` 十六进制；0 或缺失 = 明文。
func TestWechatParseDecodeKey(t *testing.T) {
	cases := []struct {
		name      string
		raw       string
		wantSeed  uint64
		encrypted bool
		wantErr   bool
	}{
		{name: "缺失即明文", raw: "", wantSeed: 0, encrypted: false},
		{name: "零即明文", raw: "0", wantSeed: 0, encrypted: false},
		{name: "十六进制零即明文", raw: "0x0", wantSeed: 0, encrypted: false},
		{name: "十进制", raw: "394253653", wantSeed: 394253653, encrypted: true},
		{name: "十六进制", raw: "0x9E3779B97F4A7C13", wantSeed: 0x9E3779B97F4A7C13, encrypted: true},
		{name: "十六进制大写前缀", raw: "0X1", wantSeed: 1, encrypted: true},
		{name: "带空白", raw: "  1  ", wantSeed: 1, encrypted: true},
		{name: "非数字", raw: "abc", wantErr: true},
		{name: "负数", raw: "-1", wantErr: true},
		{name: "空十六进制", raw: "0x", wantErr: true},
		{name: "不带前缀的十六进制", raw: "9E3779B9", wantErr: true},
		{name: "溢出 uint64", raw: "18446744073709551616", wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seed, encrypted, err := wechatSeed(&WechatContext{DecodeKey: tc.raw})
			if tc.wantErr {
				if err == nil {
					t.Fatalf("%q 应被拒绝", tc.raw)
				}
				return
			}
			if err != nil {
				t.Fatalf("%q 解析失败: %v", tc.raw, err)
			}
			if seed != tc.wantSeed || encrypted != tc.encrypted {
				t.Fatalf("(%q) → seed=%d encrypted=%v，期望 seed=%d encrypted=%v",
					tc.raw, seed, encrypted, tc.wantSeed, tc.encrypted)
			}
		})
	}
}

// TestWechatAlternateAddresses_RequiresSameAsset 落实 [06 §8.2] 第 2 行与 B-709：
// 只接受“主机/端口/路径一致 + encfilekey 与 token 一致”的候选，且必须有声明字节数。
func TestWechatAlternateAddresses_RequiresSameAsset(t *testing.T) {
	base := "https://finder.video.qq.com/stodownload?encfilekey=KEY&token=TOKEN&idx=1"
	cases := []struct {
		name      string
		declared  int64
		candidate string
		want      bool
	}{
		{name: "仅多余参数不同", declared: 100, candidate: "https://finder.video.qq.com/stodownload?encfilekey=KEY&token=TOKEN&idx=1&hy=2", want: true},
		{name: "换主机", declared: 100, candidate: "https://other.example.com/stodownload?encfilekey=KEY&token=TOKEN", want: false},
		{name: "换端口", declared: 100, candidate: "https://finder.video.qq.com:8443/stodownload?encfilekey=KEY&token=TOKEN", want: false},
		{name: "换路径", declared: 100, candidate: "https://finder.video.qq.com/other?encfilekey=KEY&token=TOKEN", want: false},
		{name: "换 encfilekey", declared: 100, candidate: "https://finder.video.qq.com/stodownload?encfilekey=OTHER&token=TOKEN", want: false},
		{name: "换 token", declared: 100, candidate: "https://finder.video.qq.com/stodownload?encfilekey=KEY&token=OTHER", want: false},
		{name: "缺 encfilekey", declared: 100, candidate: "https://finder.video.qq.com/stodownload?token=TOKEN", want: false},
		{name: "没有声明字节数", declared: 0, candidate: "https://finder.video.qq.com/stodownload?encfilekey=KEY&token=TOKEN&idx=2", want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := Request{URL: base, Wechat: &WechatContext{
				DeclaredSize:    tc.declared,
				AlternativeURLs: []string{tc.candidate},
			}}
			got := wechatAlternateAddresses(req)
			if tc.want && len(got) != 1 {
				t.Fatalf("候选应被接受，实得 %v", got)
			}
			if !tc.want && len(got) != 0 {
				t.Fatalf("候选应被拒绝，实得 %v", got)
			}
		})
	}
}

// wechatRetryServer 是本地假 CDN：按查询参数或 Range 头决定是否拒绝。
type wechatRetryServer struct {
	body []byte

	// rejectQuery 非空时，请求带了该参数就回 400（模拟“这个签名地址被拒”）。
	rejectQuery string
	// requireRange 为真时，不带 `Range` 的请求回 400（模拟 [06 §8.2] 第 1 行）。
	requireRange bool

	mu       sync.Mutex
	requests int
	ranges   []string
}

func (s *wechatRetryServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.requests++
	s.ranges = append(s.ranges, r.Header.Get("Range"))
	s.mu.Unlock()

	if s.rejectQuery != "" && r.URL.Query().Get(s.rejectQuery) != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if s.requireRange && r.Header.Get("Range") == "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(s.body)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(s.body)
}

func (s *wechatRetryServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests
}

func startWechatServer(t *testing.T, handler *wechatRetryServer) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server
}

// TestRunWechat_DecryptsAndDelivers 是不走解密就会解出坏文件的最小证明：
// 交付到「已完成」的字节必须是**明文**，而不是服务端给的密文。
func TestRunWechat_DecryptsAndDelivers(t *testing.T) {
	const seed = uint64(394253653)
	plain := wechatPlainForTest(int(wechatEncryptedPrefix) + 512)
	cipher := wechatCipherForTest(plain, seed)

	server := startMedia(t, &fakeMedia{body: cipher})
	dirs := newLayout(t, "plan-wechat-decrypt")
	req := dirs.request(server.URL, int64(len(cipher)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{
		DecodeKey:    strconv.FormatUint(seed, 10),
		Spec:         "xWT111",
		DeclaredSize: int64(len(cipher)),
	}

	d := newDownloader(t, Options{})
	result, err := d.Run(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("视频号下载失败: %v", err)
	}
	delivered := readFile(t, result.FinalPath)
	if len(delivered) != len(plain) {
		t.Fatalf("交付长度 %d，期望 %d", len(delivered), len(plain))
	}
	if string(delivered) != string(plain) {
		t.Fatal("交付的字节不是明文：解密没有生效或前缀之外的字节被改动")
	}
	// 临时目录在成功交付后必须被回收（[05 §11]）。
	if _, statErr := os.Stat(dirs.planDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("交付后临时目录应被回收，实际 %v", statErr)
	}
}

// TestRunWechat_SizeMismatchDeletesResult 落实 [06 §8.3]：声明字节数不符即拒绝，
// 删除结果、**不交付**，并且不留可分片（否则下次会被当作续传起点）。
func TestRunWechat_SizeMismatchDeletesResult(t *testing.T) {
	body := mediaBody(4096)
	server := startMedia(t, &fakeMedia{body: body})
	dirs := newLayout(t, "plan-wechat-size")
	req := dirs.request(server.URL, int64(len(body)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{Spec: "xWT111", DeclaredSize: int64(len(body)) + 1}

	d := newDownloader(t, Options{})
	if _, err := d.Run(context.Background(), req, nil); err == nil {
		t.Fatal("声明字节数不符必须报错")
	} else if code, ok := CodeOf(err); !ok || code != CodeWechatSizeMismatch {
		t.Fatalf("错误码 = %v，期望 %s", err, CodeWechatSizeMismatch)
	}
	assertNothingDelivered(t, dirs)
	if _, statErr := os.Stat(dirs.staging()); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("字节数不符后应删除临时产物，实际 %v", statErr)
	}
}

// TestRunWechat_OriginalResolutionMismatchDeletesResult 落实 B-713/B-716：
// 原画路径只有真实 FFprobe 的 max>1280 且 min>720 才算命中，否则删结果、不降级交付。
func TestRunWechat_OriginalResolutionMismatchDeletesResult(t *testing.T) {
	body := mediaBody(4096)
	server := startMedia(t, &fakeMedia{body: body})
	dirs := newLayout(t, "plan-wechat-original")
	req := dirs.request(server.URL, int64(len(body)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{Spec: "original", DeclaredSize: int64(len(body))}

	runner := &probeRunner{respond: func(int64) ([]byte, error) {
		return probeJSON(t, "mov,mp4,m4a,3gp,3g2,mj2", 1.0, videoStream(1280, 720), audioStream()), nil
	}}
	d := newDownloader(t, Options{ToolRunner: runner})
	if _, err := d.Run(context.Background(), req, nil); err == nil {
		t.Fatal("原画分辨率不达标必须报错")
	} else if code, ok := CodeOf(err); !ok || code != CodeWechatOriginalResolutionMismatch {
		t.Fatalf("错误码 = %v，期望 %s", err, CodeWechatOriginalResolutionMismatch)
	}
	assertNothingDelivered(t, dirs)
	if _, statErr := os.Stat(dirs.staging()); !errors.Is(statErr, os.ErrNotExist) {
		t.Errorf("原画验真失败后应删除结果，实际 %v", statErr)
	}
}

// TestRunWechat_OriginalResolutionPasses 断言原画门槛“双向”：1440×1080 竖屏命中，
// 1280×720 不命中（上面的用例）。生成方向不因横竖屏而变（[05 §6.2]）。
func TestRunWechat_OriginalResolutionPasses(t *testing.T) {
	body := mediaBody(4096)
	server := startMedia(t, &fakeMedia{body: body})
	dirs := newLayout(t, "plan-wechat-original-ok")
	req := dirs.request(server.URL, int64(len(body)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{Spec: "original", DeclaredSize: int64(len(body))}

	runner := &probeRunner{respond: func(int64) ([]byte, error) {
		return probeJSON(t, "mov,mp4,m4a,3gp,3g2,mj2", 1.0, videoStream(1080, 1440), audioStream()), nil
	}}
	d := newDownloader(t, Options{ToolRunner: runner})
	if _, err := d.Run(context.Background(), req, nil); err != nil {
		t.Fatalf("1440×1080 应通过原画验真: %v", err)
	}
}

// TestRunWechat_QualityResolutionMismatchRejects 覆盖明确档的分辨率比对（[05 §6.2]）：
// 声明 1920×1080 却拿到 1280×720 时拒绝，**不得**降级交付。
func TestRunWechat_QualityResolutionMismatchRejects(t *testing.T) {
	body := mediaBody(4096)
	server := startMedia(t, &fakeMedia{body: body})
	dirs := newLayout(t, "plan-wechat-quality")
	req := dirs.request(server.URL, int64(len(body)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{
		Spec: "xWT111", DeclaredSize: int64(len(body)),
		DeclaredWidth: 1920, DeclaredHeight: 1080,
	}

	runner := &probeRunner{respond: func(int64) ([]byte, error) {
		return probeJSON(t, "mov,mp4,m4a,3gp,3g2,mj2", 1.0, videoStream(1280, 720), audioStream()), nil
	}}
	d := newDownloader(t, Options{ToolRunner: runner})
	if _, err := d.Run(context.Background(), req, nil); err == nil {
		t.Fatal("分辨率与所选档不符必须报错")
	} else if code, ok := CodeOf(err); !ok || code != CodeWechatQualityResolutionMismatch {
		t.Fatalf("错误码 = %v，期望 %s", err, CodeWechatQualityResolutionMismatch)
	}
	assertNothingDelivered(t, dirs)
}

// TestRunWechat_BadRequestRetriesOnceWithRange 落实 [06 §8.2] 第 1 行：
// 首次 400 后对同一地址补一次 `Range: bytes=0-`，成功即交付（恰好两次请求）。
func TestRunWechat_BadRequestRetriesOnceWithRange(t *testing.T) {
	body := mediaBody(4096)
	handler := &wechatRetryServer{body: body, requireRange: true}
	server := startWechatServer(t, handler)

	dirs := newLayout(t, "plan-wechat-range")
	req := dirs.request(server.URL, int64(len(body)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{DeclaredSize: int64(len(body))}

	d := newDownloader(t, Options{})
	if _, err := d.Run(context.Background(), req, nil); err != nil {
		t.Fatalf("补 Range 重试后应成功: %v", err)
	}
	if got := handler.count(); got != 2 {
		t.Fatalf("请求次数 = %d，期望 2（首次 + 一次 Range 重试）", got)
	}
}

// TestRunWechat_AlternateAddressAfterRejection 落实 [06 §8.2] 第 2 行：
// 同一签名资产的其他内存地址在“同主机/端口/路径 + encfilekey/token 一致”时才被使用。
func TestRunWechat_AlternateAddressAfterRejection(t *testing.T) {
	body := mediaBody(4096)
	handler := &wechatRetryServer{body: body, rejectQuery: "bad"}
	server := startWechatServer(t, handler)

	base := server.URL + "/stodownload?encfilekey=KEY&token=TOKEN&bad=1"
	alternative := server.URL + "/stodownload?encfilekey=KEY&token=TOKEN"

	dirs := newLayout(t, "plan-wechat-alt")
	req := dirs.request(base, int64(len(body)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{
		DeclaredSize:    int64(len(body)),
		AlternativeURLs: []string{alternative},
	}

	d := newDownloader(t, Options{})
	if _, err := d.Run(context.Background(), req, nil); err != nil {
		t.Fatalf("换用同一资产的地址后应成功: %v", err)
	}
	if got := handler.count(); got != 3 {
		t.Fatalf("请求次数 = %d，期望 3（首次 + Range 重试 + 换地址）", got)
	}
}

// TestRunWechat_InvalidDecodeKeyFailsBeforeFetch：键非法时**不发请求**（地址可能一次性，B-706）。
func TestRunWechat_InvalidDecodeKeyFailsBeforeFetch(t *testing.T) {
	media := &fakeMedia{body: mediaBody(512)}
	server := startMedia(t, media)
	dirs := newLayout(t, "plan-wechat-key")
	req := dirs.request(server.URL, int64(len(media.body)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{DecodeKey: "not-a-number"}

	d := newDownloader(t, Options{})
	if _, err := d.Run(context.Background(), req, nil); err == nil {
		t.Fatal("非法解密键必须报错")
	} else if code, ok := CodeOf(err); !ok || code != CodeWechatKeyInvalid {
		t.Fatalf("错误码 = %v，期望 %s", err, CodeWechatKeyInvalid)
	}
	if got := media.requestCount(); got != 0 {
		t.Errorf("解密键非法时不应发出请求，实际 %d 次", got)
	}
	assertNothingDelivered(t, dirs)
}

// TestRunWechat_ZeroDecodeKeyKeepsPlaintext 落实 [06 §8.1] 的 D1 最后一句：
// `decode_key` 为 `0` 或缺失表示**明文**，下载期一个字节都不得 XOR。
func TestRunWechat_ZeroDecodeKeyKeepsPlaintext(t *testing.T) {
	body := mediaBody(2048)
	server := startMedia(t, &fakeMedia{body: body})
	dirs := newLayout(t, "plan-wechat-plain")
	req := dirs.request(server.URL, int64(len(body)))
	req.Kind = KindWechat
	req.Wechat = &WechatContext{DecodeKey: "0", Spec: "xWT111", DeclaredSize: int64(len(body))}

	d := newDownloader(t, Options{})
	result, err := d.Run(context.Background(), req, nil)
	if err != nil {
		t.Fatalf("明文视频号下载失败: %v", err)
	}
	if got := readFile(t, result.FinalPath); !bytes.Equal(got, body) {
		t.Fatal("decode_key = 0 时不得解密：交付字节与源字节不同")
	}
}
