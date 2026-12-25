package media

import (
	"context"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

// 本文件只盯一件事：P1 截断判据的**口径**。
//
// [streamTo] 返回的 written 是"写完之后分片应有的总长"（含续传起点 resumeAt），
// 而 206 续传时 `Content-Length` 只是**本次分段**的长度。两者不同口径，
// 拿 written 去比 `Content-Length`，判据恒为假——只有短读超过 resumeAt 字节
// 才会被发现，resumeAt 越大漏检窗口越大，残缺分片会直接进结构校验并被交付。

// truncatingTransport 把真实响应体换成"读到 cut 字节就干净结束"的读取器：
// 响应头（`Content-Length` / `Content-Range`）原样保留，只有 body 提前 EOF。
//
// 为什么需要它：Go 的 http 客户端对"声明了 `Content-Length` 却读不满"的响应体
// 会直接报 io.ErrUnexpectedEOF，走的是写入错误那条路径，根本压不到长度判据。
// "body 提前结束却不带传输层错误"来自中间层（代理 / CDN 改写分帧）或自定义
// 传输层，这里用注入的 RoundTripper 复现它；字节仍来自 httptest 起的本地假服务
// （[12 §5.2] 的 T3：不依赖外网）。
type truncatingTransport struct {
	base http.RoundTripper
	cut  int64
}

func (t truncatingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	resp.Body = &cutBody{src: resp.Body, remaining: t.cut}
	return resp, nil
}

// cutBody 最多再放行 remaining 字节，之后**干净地**返回 io.EOF（不带错误）。
type cutBody struct {
	src       io.ReadCloser
	remaining int64
}

func (r *cutBody) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:int(r.remaining)]
	}
	n, err := r.src.Read(p)
	r.remaining -= int64(n)
	if err != nil {
		return n, err
	}
	if r.remaining <= 0 {
		return n, io.EOF
	}
	return n, nil
}

func (r *cutBody) Close() error { return r.src.Close() }

// truncatingClient 造一个"响应体会提前干净结束"的下载客户端。
func truncatingClient(cut int64) *http.Client {
	return &http.Client{
		Transport:     truncatingTransport{base: &http.Transport{DisableCompression: true}, cut: cut},
		CheckRedirect: sameHostRedirectOnly,
	}
}

// 206 续传 + body 提前结束（短读**小于** resumeAt）→ 必须判截断，不得交付。
func TestResumeTruncation_ShortReadSmallerThanResumeOffsetFails(t *testing.T) {
	body := mediaBody(4096)
	server := startMedia(t, &fakeMedia{body: body})

	dirs := newLayout(t, "plan-resume-truncated")
	dirs.writePartial(t, body[:3072]) // resumeAt = 3072

	// 本次分段声明 1024 字节，实际只放行 100 字节：短读 100 < resumeAt 3072。
	d := newDownloader(t, Options{HTTPClient: truncatingClient(100)})
	result, err := d.Run(context.Background(), dirs.request(server.URL, int64(len(body))), nil)
	if err == nil {
		t.Fatalf("206 续传短读必须判截断并失败，却交付了 %s（%d 字节）", result.FinalPath, result.Bytes)
	}
	if result.FinalPath != "" {
		t.Errorf("失败时不得返回交付路径，实得 %q", result.FinalPath)
	}
	if code, ok := CodeOf(err); !ok || code != CodeDownloadFailed {
		t.Errorf("错误码 = %v，期望 %s", err, CodeDownloadFailed)
	}
	if entries, readErr := os.ReadDir(dirs.outputDir); readErr != nil || len(entries) != 0 {
		t.Errorf("「已完成」目录必须为空，实得 %v（err=%v）", entries, readErr)
	}
	// 保留分片：它就是下次续传的起点（[05 §4.1]）。
	if _, statErr := os.Stat(dirs.staging()); statErr != nil {
		t.Errorf("截断失败时应保留分片以便续传，实际 %v", statErr)
	}
}

// 206 续传 + body 完整 → 成功（回归：判据换口径不得误伤正常续传）。
func TestResumeTruncation_CompleteSegmentStillSucceeds(t *testing.T) {
	body := mediaBody(4096)
	server := startMedia(t, &fakeMedia{body: body})

	dirs := newLayout(t, "plan-resume-complete")
	dirs.writePartial(t, body[:3072])

	d := newDownloader(t, Options{})
	result, err := d.Run(context.Background(), dirs.request(server.URL, int64(len(body))), nil)
	if err != nil {
		t.Fatalf("完整分段必须成功: %v", err)
	}
	if got := string(readFile(t, result.FinalPath)); got != string(body) {
		t.Fatalf("续传结果与源文件不一致：长度 %d，期望 %d", len(got), len(body))
	}
	if result.Bytes != int64(len(body)) {
		t.Errorf("交付字节数 = %d，期望 %d", result.Bytes, len(body))
	}
}

// 200 全量 + 短读 → 仍判截断（回归：非追加分支的口径不变）。
func TestResumeTruncation_FullDownloadShortReadFails(t *testing.T) {
	body := mediaBody(4096)
	server := startMedia(t, &fakeMedia{body: body})

	dirs := newLayout(t, "plan-full-truncated")

	d := newDownloader(t, Options{HTTPClient: truncatingClient(1024)})
	result, err := d.Run(context.Background(), dirs.request(server.URL, int64(len(body))), nil)
	if err == nil {
		t.Fatalf("200 全量短读必须判截断并失败，却交付了 %s（%d 字节）", result.FinalPath, result.Bytes)
	}
	if result.FinalPath != "" {
		t.Errorf("失败时不得返回交付路径，实得 %q", result.FinalPath)
	}
	if code, ok := CodeOf(err); !ok || code != CodeDownloadFailed {
		t.Errorf("错误码 = %v，期望 %s", err, CodeDownloadFailed)
	}
	if entries, readErr := os.ReadDir(dirs.outputDir); readErr != nil || len(entries) != 0 {
		t.Errorf("「已完成」目录必须为空，实得 %v（err=%v）", entries, readErr)
	}
	if _, statErr := os.Stat(dirs.staging()); statErr != nil {
		t.Errorf("截断失败时应保留分片以便续传，实际 %v", statErr)
	}
}

// `Content-Length` 未知（chunked）→ **不得**凭长度判截断
// （[05 §4.1]：长度未知时只能靠连接错误 / EOF）。
func TestResumeTruncation_UnknownLengthIsNotJudgedByLength(t *testing.T) {
	body := mediaBody(64 * 1024)

	t.Run("完整 body 必须成功", func(t *testing.T) {
		server := startMedia(t, &fakeMedia{body: body, noLength: true})
		dirs := newLayout(t, "plan-unknown-length")

		d := newDownloader(t, Options{})
		result, err := d.Run(context.Background(), dirs.request(server.URL, 0), nil)
		if err != nil {
			t.Fatalf("长度未知时完整响应必须成功: %v", err)
		}
		if result.Bytes != int64(len(body)) {
			t.Errorf("交付字节数 = %d，期望 %d", result.Bytes, len(body))
		}
	})

	t.Run("提前结束不得落到长度判据", func(t *testing.T) {
		server := startMedia(t, &fakeMedia{body: body, noLength: true})
		dirs := newLayout(t, "plan-unknown-length-cut")

		d := newDownloader(t, Options{HTTPClient: truncatingClient(1024)})
		_, err := d.Run(context.Background(), dirs.request(server.URL, 0), nil)
		if err != nil && strings.Contains(err.Error(), "长度不足") {
			t.Errorf("`Content-Length` 未知时不得凭长度判截断，实得 %v", err)
		}
	})
}
