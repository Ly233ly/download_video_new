package media

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"unicode"
)

// 本文件钉住旁挂字幕（[05 §4.3]、[05 §5.3]、[03 §3.3] 的 `merge_mode = subtitles`）：
//
//   - 文本轨从哪来：HLS 的 `#EXT-X-MEDIA:TYPE=SUBTITLES`、DASH 的文本 AdaptationSet、
//     P4（yt-dlp）的 `subtitles` 字段；
//   - 多语言怎么选：默认标记 + 语言命中，都没有时取第一条并**如实记录所选语言**；
//   - 文件怎么命名：扩展名白名单（`vtt srt ass ssa ttml`）与跟随主文件最终名字；
//   - 字节怎么取：单条 50 MB 上限、内容类型与空文件的判定、失败不留残留；
//   - 凭据范围（B-304）与交付失败不连坐主文件（[05 §5.3]"/单独下载"）；
//   - 错误码表（[05 §7.1] 可重试 / [05 §7.2] 不可重试）。

// ---------------------------------------------------------------------------
// 假服务：字幕地址是外部输入，测试里一律由本机 httptest 提供（不依赖外网）
// ---------------------------------------------------------------------------

// subtitleServer 是一台可配置的假字幕服务：记录请求次数、路径与收到的请求头。
type subtitleServer struct {
	mu          sync.Mutex
	body        []byte
	contentType string
	status      int
	hits        int
	paths       []string
	lastHeader  http.Header
}

func (s *subtitleServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.hits++
	s.paths = append(s.paths, r.URL.Path)
	s.lastHeader = cloneHeader(r.Header)
	status, body, contentType := s.status, s.body, s.contentType
	s.mu.Unlock()

	if contentType != "" {
		w.Header().Set("Content-Type", contentType)
	}
	if status != 0 {
		w.WriteHeader(status)
	}
	if _, err := w.Write(body); err != nil {
		return
	}
}

func (s *subtitleServer) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.hits
}

func (s *subtitleServer) seenPaths() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.paths...)
}

func (s *subtitleServer) header() http.Header {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneHeader(s.lastHeader)
}

// roundTripFunc 让单个用例直接给出响应，不必真的连一台服务器。
//
// 用例 7 的"声明长度超限"就需要它：那条分支是**读 body 之前**就返回的，
// 用真服务器反而要先准备 50 MB 的响应体。
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

// vttPadReader 无上限地产生字节，供"边下边判断超限"的用例使用（不预先分配 50 MB 内存）。
type vttPadReader struct{}

func (vttPadReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 'x'
	}
	return len(p), nil
}

// vttBody 是一份最小但合法的 WebVTT 内容（[05 §4.3] 的文本轨就是一份完整文件）。
func vttBody() []byte {
	return []byte("WEBVTT\n\n00:00:01.000 --> 00:00:02.000\n留底\n")
}

// mustMkdirAll 建目录，失败直接终止用例。
func mustMkdirAll(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("建目录 %s 失败: %v", dir, err)
	}
}

// assertNoFile 断言路径不存在（"失败后不得留半个字幕文件"）。
func assertNoFile(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err == nil {
		t.Fatalf("%s 不该存在（残留 %d 字节）", path, info.Size())
	}
	if !os.IsNotExist(err) {
		t.Fatalf("检查 %s 失败: %v", path, err)
	}
}

// subtitleLanguages 抽出语言序列，用来断言选择顺序。
func subtitleLanguages(tracks []subtitleTrack) []string {
	out := make([]string, 0, len(tracks))
	for _, track := range tracks {
		out = append(out, track.Language)
	}
	return out
}

// ---------------------------------------------------------------------------
// 用例 1：HLS 文本轨
// ---------------------------------------------------------------------------

// subtitleHLSMaster 覆盖"该认的"与"不该认的"：一条真字幕轨（相对 URI）、
// 一条 AUDIO、一条 CLOSED-CAPTIONS、一条没有 URI 的字幕行。
const subtitleHLSMaster = `#EXTM3U
#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="中文",DEFAULT=YES,AUTOSELECT=YES,LANGUAGE="zh-Hans",URI="subs/zh.vtt"
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="aud",NAME="国语",DEFAULT=YES,LANGUAGE="zh-Hans",URI="audio/a1.m3u8"
#EXT-X-MEDIA:TYPE=CLOSED-CAPTIONS,GROUP-ID="cc",NAME="CC",LANGUAGE="en",INSTREAM-ID="CC1"
#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="无地址",LANGUAGE="en"
#EXT-X-STREAM-INF:BANDWIDTH=1280000,RESOLUTION=1280x720
v0/index.m3u8
`

// TestParseHLSManifest_SubtitleTrack 钉住 [05 §4.3]：字幕地址来自主清单里的文本轨，
// 且**相对 URI 按主清单地址解析成绝对地址**（否则取字节时会去连一个不存在的相对地址）。
func TestParseHLSManifest_SubtitleTrack(t *testing.T) {
	const base = "https://cdn.example.com/hls/master.m3u8"

	variants, tracks, err := parseHLSManifest(subtitleHLSMaster, base)
	if err != nil {
		t.Fatalf("解析 HLS 主清单失败: %v", err)
	}
	if len(variants) == 0 {
		t.Fatal("主清单里的 STREAM-INF 变体不该丢")
	}
	if len(tracks) != 1 {
		t.Fatalf("字幕轨 = %d 条（%+v），期望只有那条 TYPE=SUBTITLES 且带 URI 的", len(tracks), tracks)
	}
	track := tracks[0]
	if track.Language != "zh-Hans" {
		t.Errorf("Language = %q，期望 %q（LANGUAGE 属性）", track.Language, "zh-Hans")
	}
	if track.Name != "中文" {
		t.Errorf("Name = %q，期望 %q（NAME 属性，去引号）", track.Name, "中文")
	}
	if !track.Default {
		t.Error("Default = false，期望 true（DEFAULT=YES）")
	}
	if want := "https://cdn.example.com/hls/subs/zh.vtt"; track.URL != want {
		t.Errorf("URL = %q，期望 %q（相对 URI 按主清单地址解析）", track.URL, want)
	}
	// HLS 行没有独立的扩展名属性：真正的扩展名由 subtitleExt 按 URI 后缀判定。
	if got := subtitleExt(track); got != "vtt" {
		t.Errorf("subtitleExt(track) = %q，期望 %q（按 URI 后缀 subs/zh.vtt 判定）", got, "vtt")
	}
}

// TestParseHLSSubtitles_SkipsNonSubtitleLines 钉住同一条语义的反面：
// AUDIO、CLOSED-CAPTIONS 与没有 URI 的行都**不得**变成字幕轨，
// 否则会去下一个视频/音频地址当字幕交付。
func TestParseHLSSubtitles_SkipsNonSubtitleLines(t *testing.T) {
	const base = "https://cdn.example.com/hls/master.m3u8"

	for _, tc := range []struct {
		name string
		line string
	}{
		{"音频轨", `#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="aud",NAME="国语",DEFAULT=YES,URI="audio/a1.m3u8"`},
		{"隐藏字幕", `#EXT-X-MEDIA:TYPE=CLOSED-CAPTIONS,GROUP-ID="cc",NAME="CC",INSTREAM-ID="CC1"`},
		{"字幕但没有 URI", `#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="无地址",DEFAULT=YES,LANGUAGE="en"`},
		{"字幕但 URI 是空白", `#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="空白",URI="   "`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			master := "#EXTM3U\n" + tc.line + "\n#EXT-X-STREAM-INF:BANDWIDTH=800000\nv0/index.m3u8\n"
			_, tracks, err := parseHLSManifest(master, base)
			if err != nil {
				t.Fatalf("解析 HLS 主清单失败: %v", err)
			}
			if len(tracks) != 0 {
				t.Fatalf("这类行不得成为字幕轨，实际得到 %+v", tracks)
			}
		})
	}
}

// TestParseHLSSubtitles_AttributeNamesAreCaseInsensitive 钉住属性名大小写不敏感、
// 以及 `DEFAULT=no` 不能被当成默认轨（[05 §5.3] 的第一级选择依据就是它）。
func TestParseHLSSubtitles_AttributeNamesAreCaseInsensitive(t *testing.T) {
	const master = `#EXTM3U
#ext-x-media:type=subtitles,group-id="subs",name="English",default=no,language="en",uri="subs/en.ttml"
#EXT-X-STREAM-INF:BANDWIDTH=800000
v0/index.m3u8
`

	_, tracks, err := parseHLSManifest(master, "https://cdn.example.com/hls/master.m3u8")
	if err != nil {
		t.Fatalf("解析 HLS 主清单失败: %v", err)
	}
	if len(tracks) != 1 {
		t.Fatalf("字幕轨 = %d 条（%+v），期望 1 条", len(tracks), tracks)
	}
	if tracks[0].Default {
		t.Error("DEFAULT=no 不该被当成默认轨")
	}
	if want := "https://cdn.example.com/hls/subs/en.ttml"; tracks[0].URL != want {
		t.Errorf("URL = %q，期望 %q（小写的 uri 属性同样要解析出来）", tracks[0].URL, want)
	}
	if tracks[0].Language != "en" {
		t.Errorf("Language = %q，期望 %q", tracks[0].Language, "en")
	}
	// 扩展名跟着 URI 后缀走，不是写死的 vtt（[03 §3.3] 白名单内归一化）。
	if got := subtitleExt(tracks[0]); got != "ttml" {
		t.Errorf("subtitleExt = %q，期望 %q", got, "ttml")
	}
}

// TestParseHLSManifest_SkipsNonWhitelistedSubtitleExtension 钉住 [03 §3.3] 的
// 扩展名白名单：`URI="subs/zh.json3"` 这种格式不在白名单里的文本轨**必须整条跳过**。
//
// 修的是这个坑：放它进队列，最后由 [subtitleExt] 兜底成 `.vtt`，交付出去的文件
// 后缀是 vtt、内容却是 JSON3——播放器读不了，也没有任何错误码兜住。HLS/DASH 与
// P4（[pageSubtitles]）现在用同一条判据：格式挑不出来就不交付。
func TestParseHLSManifest_SkipsNonWhitelistedSubtitleExtension(t *testing.T) {
	const master = `#EXTM3U
#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="中文",LANGUAGE="zh",URI="subs/zh.json3"
#EXT-X-STREAM-INF:BANDWIDTH=800000
v0/index.m3u8
`

	_, tracks, err := parseHLSManifest(master, "https://cdn.example.com/hls/master.m3u8")
	if err != nil {
		t.Fatalf("解析 HLS 主清单失败: %v", err)
	}
	if len(tracks) != 0 {
		t.Fatalf("字幕轨 = %d 条（%+v），期望 0 条（json3 不在 [03 §3.3] 白名单里，必须跳过）", len(tracks), tracks)
	}

	// 反面：`webvtt` 是 WebVTT 的标准后缀（[subtitleExtAliases]），照样要认。
	const withWebVTT = `#EXTM3U
#EXT-X-MEDIA:TYPE=SUBTITLES,GROUP-ID="subs",NAME="中文",LANGUAGE="zh",URI="subs/zh.webvtt"
#EXT-X-STREAM-INF:BANDWIDTH=800000
v0/index.m3u8
`

	_, aliased, err := parseHLSManifest(withWebVTT, "https://cdn.example.com/hls/master.m3u8")
	if err != nil {
		t.Fatalf("解析 HLS 主清单失败: %v", err)
	}
	if len(aliased) != 1 {
		t.Fatalf("字幕轨 = %d 条（%+v），期望 1 条（.webvtt 是 WebVTT 的别名）", len(aliased), aliased)
	}
	if got := subtitleExt(aliased[0]); got != "vtt" {
		t.Fatalf("subtitleExt = %q，期望 %q", got, "vtt")
	}
}

// ---------------------------------------------------------------------------
// 用例 2：DASH 文本轨
// ---------------------------------------------------------------------------

// subtitleDASHManifest 覆盖 BaseURL 解析的三种形态 + 一条必须被跳过的形态：
// rep 级、set 级、set+rep 两级、以及"只有 SegmentTemplate 没有 BaseURL"。
const subtitleDASHManifest = `<?xml version="1.0" encoding="utf-8"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static" mediaPresentationDuration="PT10M">
  <Period>
    <AdaptationSet contentType="video" mimeType="video/mp4">
      <Representation id="v0" bandwidth="1280000" width="1280" height="720" codecs="avc1.4d401f">
        <BaseURL>v0.mp4</BaseURL>
      </Representation>
    </AdaptationSet>
    <AdaptationSet contentType="audio" mimeType="audio/mp4" lang="zh-Hans">
      <Representation id="a0" bandwidth="128000">
        <BaseURL>a0.m4a</BaseURL>
      </Representation>
    </AdaptationSet>
    <AdaptationSet contentType="text" mimeType="text/vtt" lang="zh-Hans">
      <Representation id="s-zh" bandwidth="1200">
        <BaseURL>subs/zh.vtt</BaseURL>
      </Representation>
    </AdaptationSet>
    <AdaptationSet mimeType="text/vtt" lang="en">
      <BaseURL>caps/</BaseURL>
      <Representation id="s-en" bandwidth="1200">
        <BaseURL>en.vtt</BaseURL>
      </Representation>
    </AdaptationSet>
    <AdaptationSet contentType="text" lang="ko">
      <BaseURL>subs/ko.vtt</BaseURL>
      <Representation id="s-ko" bandwidth="1200" />
    </AdaptationSet>
    <AdaptationSet contentType="text" lang="ja">
      <Representation id="s-ja" bandwidth="1200">
        <SegmentTemplate media="seg-$Number$.vtt" initialization="init.vtt" />
      </Representation>
    </AdaptationSet>
    <AdaptationSet mimeType="application/ttml+xml" lang="fr">
      <Representation id="s-fr" bandwidth="1200">
        <BaseURL>subs/fr.ttml</BaseURL>
      </Representation>
    </AdaptationSet>
  </Period>
</MPD>
`

// TestParseDASHManifest_SubtitleTracks 钉住 [05 §4.3] 的第二条来源：DASH 的文本
// AdaptationSet（`contentType="text"` 或 `mimeType="text/vtt"`），`lang` 进 Language，
// 地址按 set.BaseURL → rep.BaseURL **两级**解析；没有 BaseURL 的（只有 SegmentTemplate）
// 必须整条跳过——那种轨的地址是分片序列，交付出来只会是半份文件。
//
// `Ext` 存的是**归一化后**的白名单值（`vtt`，不带点）：[subtitleExt] 直接用，
// 交付的文件名形如 `片子.zh.vtt`。
func TestParseDASHManifest_SubtitleTracks(t *testing.T) {
	const base = "https://cdn.example.com/movie/manifest.mpd"

	variants, tracks, err := parseDASHManifest(subtitleDASHManifest, base)
	if err != nil {
		t.Fatalf("解析 DASH 清单失败: %v", err)
	}
	if len(variants) == 0 {
		t.Fatal("清单里有视频轨，变体不该为空")
	}

	byLang := make(map[string]subtitleTrack, len(tracks))
	for _, track := range tracks {
		byLang[track.Language] = track
	}
	if len(tracks) != 4 {
		t.Fatalf("字幕轨 = %d 条（%+v），期望 4 条", len(tracks), tracks)
	}
	if track, ok := byLang["ja"]; ok {
		t.Fatalf("只有 SegmentTemplate、没有 BaseURL 的字幕 Representation 必须被跳过，实际得到 %+v", track)
	}

	for _, tc := range []struct {
		name string
		lang string
		url  string
		ext  string
	}{
		{"rep 级 BaseURL", "zh-Hans", "https://cdn.example.com/movie/subs/zh.vtt", "vtt"},
		{"set 级 BaseURL", "ko", "https://cdn.example.com/movie/subs/ko.vtt", "vtt"},
		{"set + rep 两级拼接", "en", "https://cdn.example.com/movie/caps/en.vtt", "vtt"},
		{"mimeType=application/ttml+xml", "fr", "https://cdn.example.com/movie/subs/fr.ttml", "ttml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			track, ok := byLang[tc.lang]
			if !ok {
				t.Fatalf("缺少语言 %q 的字幕轨: %+v", tc.lang, tracks)
			}
			if track.URL != tc.url {
				t.Errorf("URL = %q，期望 %q", track.URL, tc.url)
			}
			if track.Ext != tc.ext {
				t.Errorf("Ext = %q，期望 %q", track.Ext, tc.ext)
			}
		})
	}
}

// TestParseDASHManifest_AudioAdaptationSetIsNotSubtitle 钉住反面：
// 带 `lang` 的音视频 AdaptationSet 不是字幕轨（否则会把整部片子当字幕再下一遍）。
func TestParseDASHManifest_AudioAdaptationSetIsNotSubtitle(t *testing.T) {
	const manifest = `<?xml version="1.0" encoding="utf-8"?>
<MPD xmlns="urn:mpeg:dash:schema:mpd:2011" type="static">
  <Period>
    <AdaptationSet contentType="video" mimeType="video/mp4">
      <Representation id="v0" bandwidth="1000" width="640" height="360">
        <BaseURL>v0.mp4</BaseURL>
      </Representation>
    </AdaptationSet>
    <AdaptationSet contentType="audio" mimeType="audio/mp4" lang="zh-Hans">
      <Representation id="a0" bandwidth="1000">
        <BaseURL>a0.m4a</BaseURL>
      </Representation>
    </AdaptationSet>
  </Period>
</MPD>
`

	_, tracks, err := parseDASHManifest(manifest, "https://cdn.example.com/movie/manifest.mpd")
	if err != nil {
		t.Fatalf("解析 DASH 清单失败: %v", err)
	}
	if len(tracks) != 0 {
		t.Fatalf("音视频 AdaptationSet 不该出字幕轨，实际 %+v", tracks)
	}
}

// ---------------------------------------------------------------------------
// 用例 3：P4（yt-dlp）解析结果里的字幕
// ---------------------------------------------------------------------------

// TestParsePageInfo_MapsSubtitlesKey 钉住与 yt-dlp `-J` 输出之间的**字段契约**：
// 键名是 `subtitles`，每条含 `url` / `ext` / `name`。改字段名这条必须红。
func TestParsePageInfo_MapsSubtitlesKey(t *testing.T) {
	raw := `{"subtitles":{"zh-Hans":[{"url":"https://cdn.example.com/s/zh.vtt","ext":"vtt","name":"中文"}]}}`

	info, err := parsePageInfo([]byte(raw))
	if err != nil {
		t.Fatalf("解析 yt-dlp 输出失败: %v", err)
	}
	tracks := pageSubtitles(info)
	if len(tracks) != 1 {
		t.Fatalf("字幕轨 = %d 条（%+v），期望 1 条", len(tracks), tracks)
	}
	if tracks[0].Language != "zh-Hans" || tracks[0].URL != "https://cdn.example.com/s/zh.vtt" ||
		tracks[0].Ext != "vtt" || tracks[0].Name != "中文" {
		t.Fatalf("字段映射不对: %+v", tracks[0])
	}
}

// TestPageSubtitles_OneTrackPerLanguage 钉住 [05 §5.3] 的多语言选择依据来自解析结果本身：
// 每种语言**只出一条**；同语言有 vtt 与 srt 时按 [subtitleExtRank] 取 vtt；
// 只提供 `json3` 的语言被跳过（[03 §3.3] 的白名单里没有它）；无扩展名的地址按声明的 `ext` 认。
func TestPageSubtitles_OneTrackPerLanguage(t *testing.T) {
	raw := `{
	  "subtitles": {
	    "zh-Hans": [
	      {"url": "https://cdn.example.com/s/zh.srt", "ext": "srt", "name": "中文（简）"},
	      {"url": "https://cdn.example.com/s/zh.vtt", "ext": "vtt", "name": "中文（简）"}
	    ],
	    "ja": [{"url": "https://cdn.example.com/s/ja.json3", "ext": "json3", "name": "日本語"}],
	    "en": [{"url": "https://cdn.example.com/s/en.vtt", "ext": "vtt", "name": "English"}],
	    "ko": [{"url": "https://cdn.example.com/s/ko", "ext": "srt", "name": "한국어"}],
	    "de": [
	      {"url": "https://cdn.example.com/s/de.ttml", "ext": "ttml", "name": "Deutsch"},
	      {"url": "https://cdn.example.com/s/de.ass", "ext": "ass", "name": "Deutsch"}
	    ]
	  }
	}`

	info, err := parsePageInfo([]byte(raw))
	if err != nil {
		t.Fatalf("解析 yt-dlp 输出失败: %v", err)
	}
	tracks := pageSubtitles(info)

	if len(tracks) != 4 {
		t.Fatalf("字幕轨 = %d 条（%+v），期望 4 条（ja 只有 json3，应被跳过）", len(tracks), tracks)
	}
	byLang := make(map[string]subtitleTrack, len(tracks))
	for _, track := range tracks {
		if _, dup := byLang[track.Language]; dup {
			t.Fatalf("语言 %q 出了不止一条: %+v", track.Language, tracks)
		}
		byLang[track.Language] = track
	}
	if track, ok := byLang["ja"]; ok {
		t.Fatalf("只有 json3 的语言应被跳过，实际 %+v", track)
	}
	for _, tc := range []struct{ lang, url, ext string }{
		{"zh-Hans", "https://cdn.example.com/s/zh.vtt", "vtt"},
		{"en", "https://cdn.example.com/s/en.vtt", "vtt"},
		{"ko", "https://cdn.example.com/s/ko", "srt"},
		{"de", "https://cdn.example.com/s/de.ass", "ass"},
	} {
		track, ok := byLang[tc.lang]
		if !ok {
			t.Fatalf("缺少语言 %q 的字幕轨: %+v", tc.lang, tracks)
		}
		if track.URL != tc.url || track.Ext != tc.ext {
			t.Errorf("%s = {URL:%q Ext:%q}，期望 {URL:%q Ext:%q}", tc.lang, track.URL, track.Ext, tc.url, tc.ext)
		}
	}
}

// TestPageSubtitles_LanguageOrderIsStable 钉住"顺序与 map 遍历顺序无关"：
// 产出顺序是排序过的，否则同一次下载会因为 Go 的 map 随机化给出不同语言的字幕。
func TestPageSubtitles_LanguageOrderIsStable(t *testing.T) {
	raw := `{
	  "subtitles": {
	    "zh-Hans": [{"url": "https://cdn.example.com/s/zh.vtt", "ext": "vtt"}],
	    "zh-Hant": [{"url": "https://cdn.example.com/s/zh-hant.vtt", "ext": "vtt"}],
	    "en": [{"url": "https://cdn.example.com/s/en.vtt", "ext": "vtt"}],
	    "ja": [{"url": "https://cdn.example.com/s/ja.vtt", "ext": "vtt"}],
	    "ko": [{"url": "https://cdn.example.com/s/ko.vtt", "ext": "vtt"}],
	    "de": [{"url": "https://cdn.example.com/s/de.vtt", "ext": "vtt"}]
	  }
	}`

	info, err := parsePageInfo([]byte(raw))
	if err != nil {
		t.Fatalf("解析 yt-dlp 输出失败: %v", err)
	}
	first := strings.Join(subtitleLanguages(pageSubtitles(info)), ",")
	if want := "de,en,ja,ko,zh-Hans,zh-Hant"; first != want {
		t.Fatalf("首次顺序 = %q，期望 %q", first, want)
	}
	for i := 0; i < 20; i++ {
		got := strings.Join(subtitleLanguages(pageSubtitles(info)), ",")
		if got != first {
			t.Fatalf("第 %d 次的顺序 = %q，与首次 %q 不同（与 map 遍历顺序有关）", i+1, got, first)
		}
	}
}

// TestPageSubtitles_PrefersTopLevelThenFirstEntry 钉住 `entries` 嵌套：
// 顶层没有 `subtitles` 时取**第一条 entry**（播放列表页面的解析结果），
// 顶层有时以顶层为准。
func TestPageSubtitles_PrefersTopLevelThenFirstEntry(t *testing.T) {
	const nested = `{
	  "entries": [
	    {"subtitles": {"zh-Hans": [{"url": "https://cdn.example.com/s/zh.vtt", "ext": "vtt"}]}},
	    {"subtitles": {"en": [{"url": "https://cdn.example.com/s/en.vtt", "ext": "vtt"}]}}
	  ]
	}`

	info, err := parsePageInfo([]byte(nested))
	if err != nil {
		t.Fatalf("解析 yt-dlp 输出失败: %v", err)
	}
	tracks := pageSubtitles(info)
	if len(tracks) != 1 || tracks[0].Language != "zh-Hans" {
		t.Fatalf("expected 嵌套时取第一条 entry 的 zh-Hans，实际 %+v", tracks)
	}

	const both = `{
	  "subtitles": {"en": [{"url": "https://cdn.example.com/s/en.vtt", "ext": "vtt"}]},
	  "entries": [{"subtitles": {"zh-Hans": [{"url": "https://cdn.example.com/s/zh.vtt", "ext": "vtt"}]}}]
	}`

	info, err = parsePageInfo([]byte(both))
	if err != nil {
		t.Fatalf("解析 yt-dlp 输出失败: %v", err)
	}
	tracks = pageSubtitles(info)
	if len(tracks) != 1 || tracks[0].Language != "en" {
		t.Fatalf("顶层有 subtitles 时应以顶层为准，实际 %+v", tracks)
	}
}

// TestPageSubtitles_SkipsItemsWithoutUsableAddress 钉住脏输入：没有地址、
// 地址是空白、扩展名不在白名单的条目都要跳过；能用的那条地址去空白后原样保留。
func TestPageSubtitles_SkipsItemsWithoutUsableAddress(t *testing.T) {
	raw := `{
	  "subtitles": {
	    "zh-Hans": [
	      {"url": "", "ext": "vtt"},
	      {"url": "   ", "ext": "vtt"},
	      {"url": "https://cdn.example.com/s/zh.mkv", "ext": "mkv"},
	      {"url": "  https://cdn.example.com/s/zh.vtt  ", "ext": "VTT"}
	    ],
	    "fr": [{"url": "https://cdn.example.com/s/fr.json3", "ext": "json3"}]
	  }
	}`

	info, err := parsePageInfo([]byte(raw))
	if err != nil {
		t.Fatalf("解析 yt-dlp 输出失败: %v", err)
	}
	tracks := pageSubtitles(info)
	if len(tracks) != 1 {
		t.Fatalf("字幕轨 = %d 条（%+v），期望 1 条", len(tracks), tracks)
	}
	if tracks[0].Language != "zh-Hans" {
		t.Errorf("Language = %q，期望 %q", tracks[0].Language, "zh-Hans")
	}
	if want := "https://cdn.example.com/s/zh.vtt"; tracks[0].URL != want {
		t.Errorf("URL = %q，期望 %q（去掉首尾空白）", tracks[0].URL, want)
	}
	if tracks[0].Ext != "vtt" {
		t.Errorf("Ext = %q，期望 %q（声明 .VTT 归一化）", tracks[0].Ext, "vtt")
	}
}

// TestPageSubtitles_EmptyInfoIsNotAPanic 钉住"来源没有文本轨"是正常情况（返回空、不 panic）。
func TestPageSubtitles_EmptyInfoIsNotAPanic(t *testing.T) {
	for _, raw := range []string{`{}`, `{"subtitles":{}}`, `{"subtitles":null}`, `{"entries":[]}`} {
		info, err := parsePageInfo([]byte(raw))
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", raw, err)
		}
		if tracks := pageSubtitles(info); len(tracks) != 0 {
			t.Fatalf("%s 不该产出字幕轨，实际 %+v", raw, tracks)
		}
	}
}

// ---------------------------------------------------------------------------
// 用例 4：多语言选择规则（[05 §5.3]）
// ---------------------------------------------------------------------------

// TestSelectSubtitle_FourLevelPriority 钉住 [05 §5.3] 的四级次序：
// default + 语言命中 > default > 语言命中 > 第一条；接口语言固定取 [defaultSubtitleLanguage]（zh）。
func TestSelectSubtitle_FourLevelPriority(t *testing.T) {
	en := subtitleTrack{Language: "en", URL: "https://cdn.example.com/en.vtt"}
	zhDefault := subtitleTrack{Language: "zh-Hans", Default: true, URL: "https://cdn.example.com/zh-Hans.vtt"}
	frDefault := subtitleTrack{Language: "fr", Default: true, URL: "https://cdn.example.com/fr.vtt"}
	zhCN := subtitleTrack{Language: "zh-CN", URL: "https://cdn.example.com/zh-CN.vtt"}
	de := subtitleTrack{Language: "de", URL: "https://cdn.example.com/de.vtt"}

	for _, tc := range []struct {
		name   string
		tracks []subtitleTrack
		ui     string
		want   string
		wantOK bool
	}{
		{"第 1 级 default + 语言命中", []subtitleTrack{en, zhDefault, frDefault, zhCN, de}, "zh", zhDefault.URL, true},
		{"第 2 级 只有 default", []subtitleTrack{en, frDefault, zhCN}, "zh", frDefault.URL, true},
		{"第 3 级 只有语言命中", []subtitleTrack{en, zhCN, de}, "zh", zhCN.URL, true},
		{"第 4 级 都不命中取第一条", []subtitleTrack{en, de}, "zh", en.URL, true},
		{"第 4 级 取的是第一条不是最后一条", []subtitleTrack{de, en}, "zh", de.URL, true},
		{"一条都没有", nil, "zh", "", false},
		{"所有轨都没有地址", []subtitleTrack{{Language: "zh-Hans"}, {Language: "en"}}, "zh", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := selectSubtitle(tc.tracks, tc.ui)
			if ok != tc.wantOK {
				t.Fatalf("ok = %v，期望 %v（选中 %+v）", ok, tc.wantOK, got)
			}
			if !tc.wantOK {
				return
			}
			if got.URL != tc.want {
				t.Fatalf("选中 %q，期望 %q", got.URL, tc.want)
			}
		})
	}
}

// TestSelectSubtitle_RecordsTheChosenLanguage 钉住 [05 §5.3] 的"如实记录所选语言"：
// 返回的语言标签是**清单里那条轨**的语言，不是界面语言。
func TestSelectSubtitle_RecordsTheChosenLanguage(t *testing.T) {
	zhDefault := subtitleTrack{Language: "zh-Hans", Default: true, URL: "https://cdn.example.com/zh-Hans.vtt"}
	en := subtitleTrack{Language: "en", URL: "https://cdn.example.com/en.vtt"}

	got, ok := selectSubtitle([]subtitleTrack{en, zhDefault}, "zh")
	if !ok || got.Language != "zh-Hans" {
		t.Fatalf("选中 %+v（ok=%v），期望清单里的 zh-Hans", got, ok)
	}
	got, ok = selectSubtitle([]subtitleTrack{en, {Language: "de", URL: "https://cdn.example.com/de.vtt"}}, "zh")
	if !ok || got.Language != "en" {
		t.Fatalf("没有语言命中时应取第一条并记成 en，实际 %+v（ok=%v）", got, ok)
	}
}

// TestLanguageMatches_SubtagForms 钉住语言命中的口径：只看主语言子标签，
// `zh-Hans` / `zh_CN` / `ZH` 都算 `zh`；空标签不命中任何语言。
func TestLanguageMatches_SubtagForms(t *testing.T) {
	for _, tc := range []struct {
		tag  string
		ui   string
		want bool
	}{
		{"zh-Hans", "zh", true},
		{"zh_CN", "zh", true},
		{"ZH", "zh", true},
		{"  zh-Hant  ", "zh", true},
		{"zh", "zh-Hans", true},
		{"zh-CN", "zh-Hant", true},
		{"en", "zh", false},
		{"zh-Hans", "en", false},
		{"", "zh", false},
		{"zh", "", false},
		{"", "", false},
	} {
		if got := languageMatches(tc.tag, tc.ui); got != tc.want {
			t.Errorf("languageMatches(%q, %q) = %v，期望 %v", tc.tag, tc.ui, got, tc.want)
		}
	}
}

// TestSubtitleScore_Levels 钉住四级次序的分数本身（1 < 2 < 3 < 4 且严格递增）。
func TestSubtitleScore_Levels(t *testing.T) {
	if got := subtitleScore(subtitleTrack{Language: "zh-Hans", Default: true}, "zh"); got != 1 {
		t.Errorf("default + 命中 = %d，期望 1", got)
	}
	if got := subtitleScore(subtitleTrack{Language: "fr", Default: true}, "zh"); got != 2 {
		t.Errorf("只有 default = %d，期望 2", got)
	}
	if got := subtitleScore(subtitleTrack{Language: "zh-CN"}, "zh"); got != 3 {
		t.Errorf("只有命中 = %d，期望 3", got)
	}
	if got := subtitleScore(subtitleTrack{Language: "de"}, "zh"); got != 4 {
		t.Errorf("都不命中 = %d，期望 4", got)
	}
}

// ---------------------------------------------------------------------------
// 用例 5：命名与扩展名白名单（[03 §3.3]）
// ---------------------------------------------------------------------------

// TestSubtitleExtOf_WhitelistOnly 钉住白名单 `vtt srt ass ssa ttml`（[03 §3.3]）：
// 表外一律返回空串（调用方据此跳过该条），表内归一化成小写去点。
func TestSubtitleExtOf_WhitelistOnly(t *testing.T) {
	for _, tc := range []struct {
		name     string
		rawURL   string
		declared string
		want     string
	}{
		{"按地址路径识别", "https://cdn.example.com/s/zh.vtt", "", "vtt"},
		{"大写归一化", "https://cdn.example.com/s/zh.VTT", "", "vtt"},
		{"声明优先且归一化", "https://cdn.example.com/s/zh", ".VTT", "vtt"},
		{"声明不在白名单时回落到地址", "https://cdn.example.com/s/zh.srt", "json3", "srt"},
		{"都不在白名单", "https://cdn.example.com/s/zh.mkv", "json3", ""},
		{"地址没有扩展名", "https://cdn.example.com/s/zh", "", ""},
		{"查询串不算扩展名", "https://cdn.example.com/s?fmt=vtt", "", ""},
		{"空地址", "", "", ""},
		{"srt", "https://cdn.example.com/s/zh.srt", "", "srt"},
		{"ass", "https://cdn.example.com/s/zh.ass", "", "ass"},
		{"ssa", "https://cdn.example.com/s/zh.ssa", "", "ssa"},
		{"ttml", "https://cdn.example.com/s/zh.ttml", "", "ttml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := subtitleExtOf(tc.rawURL, tc.declared); got != tc.want {
				t.Fatalf("subtitleExtOf(%q, %q) = %q，期望 %q", tc.rawURL, tc.declared, got, tc.want)
			}
		})
	}
}

// TestSubtitleExt_FallsBackToVTT 钉住兜底：已经选出一条轨之后再取不到扩展名时用 `vtt`，
// 而不是放弃（[subtitleExt] 的注释说明了这个取舍）。
func TestSubtitleExt_FallsBackToVTT(t *testing.T) {
	if got := subtitleExt(subtitleTrack{URL: "https://cdn.example.com/s/zh.mkv", Ext: "mkv"}); got != "vtt" {
		t.Fatalf("subtitleExt = %q，期望兜底成 vtt", got)
	}
	if got := subtitleExt(subtitleTrack{URL: "https://cdn.example.com/s/zh.srt"}); got != "srt" {
		t.Fatalf("subtitleExt = %q，期望 srt", got)
	}
}

// TestSubtitleLabel_FallsBackToUnd 钉住文件名标签只保留字母/数字/连字符
// （清单里是外部输入，不能把路径穿越带进文件名），取不出内容时回落 `und`。
func TestSubtitleLabel_FallsBackToUnd(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{"正常标签", "zh-Hans", "zh-Hans"},
		{"空", "", "und"},
		{"空白", "   ", "und"},
		{"纯中文", "中文", "und"},
		{"路径穿越被剔除", "../../etc/passwd", "etcpasswd"},
		{"下划线不在白名单", "zh_CN", "zhCN"},
		{"超长截断", strings.Repeat("a", 40), strings.Repeat("a", 24)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := subtitleLabel(tc.raw)
			if got != tc.want {
				t.Fatalf("subtitleLabel(%q) = %q，期望 %q", tc.raw, got, tc.want)
			}
			if strings.ContainsAny(got, `/\`) || strings.Contains(got, "..") {
				t.Fatalf("subtitleLabel(%q) = %q，仍含路径分隔符或 ..", tc.raw, got)
			}
		})
	}
}

// TestSubtitleStagingPath 钉住临时产物的命名：`<planDir>\subtitle.<语言>.<扩展名>`
// ——它必须留在计划目录内（[05 §11] 的归属要求）。
func TestSubtitleStagingPath(t *testing.T) {
	planDir := filepath.Join("C:\\", "临时", "plan-1")
	for _, tc := range []struct {
		name  string
		track subtitleTrack
		want  string
	}{
		{"语言与扩展名都取到", subtitleTrack{Language: "zh-Hans", URL: "https://cdn.example.com/s/zh.vtt"},
			filepath.Join(planDir, "subtitle.zh-Hans.vtt")},
		{"没有语言回落 und", subtitleTrack{Language: "", URL: "https://cdn.example.com/s/zh.vtt"},
			filepath.Join(planDir, "subtitle.und.vtt")},
		{"声明的扩展名", subtitleTrack{Language: "ja", URL: "https://cdn.example.com/s/ja", Ext: "srt"},
			filepath.Join(planDir, "subtitle.ja.srt")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := subtitleStagingPath(planDir, tc.track); got != tc.want {
				t.Fatalf("subtitleStagingPath = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// TestSubtitleTargetName_FollowsMainFile 钉住 [05 §5.3] 的交付命名：
// 字幕跟随**主文件最终的名字**（同名冲突后主文件会变成 `片子 (2).mp4`），
// 否则一次下载会分裂成两个基名。
func TestSubtitleTargetName_FollowsMainFile(t *testing.T) {
	artifact := &subtitleArtifact{language: "zh", ext: "vtt"}
	for _, tc := range []struct {
		name     string
		mainPath string
		want     string
	}{
		{"同名冲突后的主文件名", filepath.Join("C:\\", "已完成", "片子 (2).mp4"), "片子 (2).zh.vtt"},
		{"相对路径也只看基名", filepath.Join("out", "片子.mp4"), "片子.zh.vtt"},
		{"多点主文件名", "a.b.mkv", "a.b.zh.vtt"},
		{"主文件名只有扩展名时兜底", ".mp4", "subtitle.zh.vtt"},
		// 注意：mainPath 为空串时 filepath.Base("") == "."，TrimSpace(".") 非空，
		// 于是得到 "..zh.vtt"（见报告里的产品代码瑕疵）。attachSubtitles 对
		// result.FinalPath 空白有早退，生产路径到不了这里，故不在此钉住该行为。
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := subtitleTargetName(tc.mainPath, artifact); got != tc.want {
				t.Fatalf("subtitleTargetName(%q) = %q，期望 %q", tc.mainPath, got, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 用例 6：acquireSubtitles（要不要下、下到哪）
// ---------------------------------------------------------------------------

// TestAcquireSubtitles_DisabledSendsNoRequest 钉住 [05 §4.3] 的触发条件：
// `merge_mode = subtitles` 之外**一个请求都不发**（清单里就算有文本轨也一样）。
func TestAcquireSubtitles_DisabledSendsNoRequest(t *testing.T) {
	server := &subtitleServer{body: vttBody(), contentType: "text/vtt"}
	srv := newHTTPTestServer(t, server)
	d := newDownloader(t, Options{})

	l := newLayout(t, "sub-off")
	mustMkdirAll(t, l.planDir)
	req := l.request(srv.URL+"/watch", 0) // Subtitles 是零值 false
	dirs := workDirs{planDir: l.planDir, outputDir: l.outputDir}
	tracks := []subtitleTrack{{Language: "zh-Hans", URL: srv.URL + "/s/zh.vtt", Ext: "vtt"}}

	artifact, err := d.acquireSubtitles(context.Background(), req, dirs, tracks)
	if err != nil {
		t.Fatalf("没开字幕模式不该报错: %v", err)
	}
	if artifact != nil {
		t.Fatalf("没开字幕模式不该有产物: %+v", artifact)
	}
	if got := server.count(); got != 0 {
		t.Fatalf("没开字幕模式发了 %d 个请求，期望 0", got)
	}
	if files := dirFiles(t, l.planDir); len(files) != 0 {
		t.Fatalf("没开字幕模式不该落任何文件: %v", files)
	}
}

// TestAcquireSubtitles_EnabledWithoutTracksIsNotAnError 钉住 [05 §4.3] 的边界：
// 开了字幕模式但这个来源没有文本轨（或文本轨都没有地址）时是**正常结束**，
// 主文件照常交付，不报 `subtitle_download_failed`。
func TestAcquireSubtitles_EnabledWithoutTracksIsNotAnError(t *testing.T) {
	server := &subtitleServer{body: vttBody(), contentType: "text/vtt"}
	srv := newHTTPTestServer(t, server)
	d := newDownloader(t, Options{})

	for _, tc := range []struct {
		name   string
		tracks []subtitleTrack
	}{
		{"没有文本轨", nil},
		{"文本轨都没有地址", []subtitleTrack{{Language: "zh-Hans"}, {Language: "en"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLayout(t, "sub-none")
			mustMkdirAll(t, l.planDir)
			req := l.request(srv.URL+"/watch", 0)
			req.Subtitles = true
			dirs := workDirs{planDir: l.planDir, outputDir: l.outputDir}

			artifact, err := d.acquireSubtitles(context.Background(), req, dirs, tc.tracks)
			if err != nil {
				t.Fatalf("没有可用文本轨不该报错: %v", err)
			}
			if artifact != nil {
				t.Fatalf("没有可用文本轨不该有产物: %+v", artifact)
			}
			if got := server.count(); got != 0 {
				t.Fatalf("没有可用文本轨却发了 %d 个请求", got)
			}
		})
	}
}

// TestAcquireSubtitles_StagesIntoPlanDir 钉住成功路径：字节落在
// `临时\<plan_id>\subtitle.<语言>.<扩展名>`，**不直接进 `已完成\`**
// （[05 §5.3] 的"单独下载"= 在主文件交付之后再交付，临时产物先在计划目录里等）。
func TestAcquireSubtitles_StagesIntoPlanDir(t *testing.T) {
	body := vttBody()
	server := &subtitleServer{body: body, contentType: "text/vtt; charset=utf-8"}
	srv := newHTTPTestServer(t, server)
	d := newDownloader(t, Options{})

	l := newLayout(t, "sub-ok")
	mustMkdirAll(t, l.planDir)
	req := l.request(srv.URL+"/watch", 0)
	req.Subtitles = true
	dirs := workDirs{planDir: l.planDir, outputDir: l.outputDir}
	tracks := []subtitleTrack{{Language: "zh-Hans", Name: "中文", URL: srv.URL + "/s/zh.vtt", Ext: "vtt"}}

	artifact, err := d.acquireSubtitles(context.Background(), req, dirs, tracks)
	if err != nil {
		t.Fatalf("下载字幕失败: %v", err)
	}
	if artifact == nil {
		t.Fatal("期望有字幕产物")
	}
	if want := filepath.Join(l.planDir, "subtitle.zh-Hans.vtt"); artifact.staging != want {
		t.Fatalf("staging = %q，期望 %q", artifact.staging, want)
	}
	if artifact.language != "zh-Hans" || artifact.ext != "vtt" {
		t.Fatalf("产物记录 = {language:%q ext:%q}，期望 {zh-Hans vtt}", artifact.language, artifact.ext)
	}
	if artifact.bytes != int64(len(body)) {
		t.Fatalf("bytes = %d，期望 %d", artifact.bytes, len(body))
	}
	if got := readFile(t, artifact.staging); string(got) != string(body) {
		t.Fatalf("落盘内容 = %q，期望 %q", got, body)
	}
	if names := dirFiles(t, l.outputDir); len(names) != 0 {
		t.Fatalf("字幕此刻不该出现在输出目录: %v", names)
	}
	if got := server.count(); got != 1 {
		t.Fatalf("请求次数 = %d，期望 1（每种语言只下一条）", got)
	}
}

// TestAcquireSubtitles_RecordsChosenLanguage 钉住 [05 §5.3] 的"如实记录所选语言"：
// 命中的语言优先于第一条；都不命中时取第一条，产物与交付名里记的就是那一条的语言。
func TestAcquireSubtitles_RecordsChosenLanguage(t *testing.T) {
	server := &subtitleServer{body: vttBody(), contentType: "text/vtt"}
	srv := newHTTPTestServer(t, server)
	d := newDownloader(t, Options{})

	for _, tc := range []struct {
		name   string
		tracks []subtitleTrack
		want   string
	}{
		{"界面语言命中", []subtitleTrack{
			{Language: "en", URL: srv.URL + "/s/en.vtt", Ext: "vtt"},
			{Language: "zh-Hans", URL: srv.URL + "/s/zh.vtt", Ext: "vtt"},
		}, "zh-Hans"},
		{"没有命中就取第一条", []subtitleTrack{
			{Language: "en", URL: srv.URL + "/s/en.vtt", Ext: "vtt"},
			{Language: "de", URL: srv.URL + "/s/de.vtt", Ext: "vtt"},
		}, "en"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLayout(t, "sub-lang")
			mustMkdirAll(t, l.planDir)
			req := l.request(srv.URL+"/watch", 0)
			req.Subtitles = true
			dirs := workDirs{planDir: l.planDir, outputDir: l.outputDir}

			artifact, err := d.acquireSubtitles(context.Background(), req, dirs, tc.tracks)
			if err != nil {
				t.Fatalf("下载字幕失败: %v", err)
			}
			if artifact == nil || artifact.language != tc.want {
				t.Fatalf("记录的语言 = %+v，期望 %q", artifact, tc.want)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 用例 7：fetchSubtitle 的失败路径（上限、内容类型、空文件）
// ---------------------------------------------------------------------------

// TestFetchSubtitle_DeclaredLengthOverLimit 钉住 [05 §4.3] 的单条 50 MB 上限：
// 服务端声明的长度就超限时直接报 `subtitle_too_large`，**一个字节都不落盘**。
func TestFetchSubtitle_DeclaredLengthOverLimit(t *testing.T) {
	d := newDownloader(t, Options{HTTPClient: &http.Client{Transport: roundTripFunc(
		func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: maxSubtitleBytes + 1,
				Header:        http.Header{"Content-Type": {"text/vtt"}},
				Body:          io.NopCloser(strings.NewReader("WEBVTT\n")),
			}, nil
		})}})

	l := newLayout(t, "sub-big")
	mustMkdirAll(t, l.planDir)
	req := l.request("https://cdn.example.com/watch", 0)
	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")

	_, err := d.fetchSubtitle(context.Background(), req, subtitleTrack{Language: "zh", URL: "https://cdn.example.com/s/zh.vtt"}, staging)
	assertCode(t, err, CodeSubtitleTooLarge)
	assertNoFile(t, staging)
}

// TestFetchSubtitle_StreamedBodyOverLimit 钉住另一条判据：长度**没声明**、
// 但实际写出的字节超过上限时同样报 `subtitle_too_large`，并且删掉已经写下的部分
// （否则临时目录里会留一份 50 MB 的半个文件）。
func TestFetchSubtitle_StreamedBodyOverLimit(t *testing.T) {
	if testing.Short() {
		t.Skip("要真的写 50 MB 临时文件，-short 下跳过")
	}
	body := io.NopCloser(io.LimitReader(vttPadReader{}, maxSubtitleBytes+1))
	d := newDownloader(t, Options{HTTPClient: &http.Client{Transport: roundTripFunc(
		func(*http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode:    http.StatusOK,
				ContentLength: -1, // 未声明长度：只能靠实际写出的字节数判定
				Header:        http.Header{"Content-Type": {"text/vtt"}},
				Body:          body,
			}, nil
		})}})

	l := newLayout(t, "sub-big-stream")
	mustMkdirAll(t, l.planDir)
	req := l.request("https://cdn.example.com/watch", 0)
	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")

	_, err := d.fetchSubtitle(context.Background(), req, subtitleTrack{Language: "zh", URL: "https://cdn.example.com/s/zh.vtt"}, staging)
	assertCode(t, err, CodeSubtitleTooLarge)
	assertNoFile(t, staging)
}

// TestFetchSubtitle_HTMLContentTypeIsDownloadFailed 钉住 [05 §4.3] 的失败码分工：
// 拿到的是网页（登录页/错误页）时是 `subtitle_download_failed`（**可重试**），
// 不是"太大"，也不能把网页当成字幕交付。
func TestFetchSubtitle_HTMLContentTypeIsDownloadFailed(t *testing.T) {
	server := &subtitleServer{body: []byte("<html><body>请先登录</body></html>"), contentType: "text/html; charset=utf-8"}
	srv := newHTTPTestServer(t, server)
	d := newDownloader(t, Options{})

	l := newLayout(t, "sub-html")
	mustMkdirAll(t, l.planDir)
	req := l.request(srv.URL+"/watch", 0)
	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")

	_, err := d.fetchSubtitle(context.Background(), req, subtitleTrack{Language: "zh", URL: srv.URL + "/s/zh.vtt"}, staging)
	assertCode(t, err, CodeSubtitleDownloadFailed)
	assertNoFile(t, staging)
}

// TestFetchSubtitle_EmptyBodyIsDownloadFailed 钉住空响应体：报
// `subtitle_download_failed` 并**删掉刚创建的空文件**（失败后 staging 不得残留）。
func TestFetchSubtitle_EmptyBodyIsDownloadFailed(t *testing.T) {
	server := &subtitleServer{body: nil, contentType: "text/vtt"}
	srv := newHTTPTestServer(t, server)
	d := newDownloader(t, Options{})

	l := newLayout(t, "sub-empty")
	mustMkdirAll(t, l.planDir)
	req := l.request(srv.URL+"/watch", 0)
	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")

	_, err := d.fetchSubtitle(context.Background(), req, subtitleTrack{Language: "zh", URL: srv.URL + "/s/zh.vtt"}, staging)
	assertCode(t, err, CodeSubtitleDownloadFailed)
	assertNoFile(t, staging)
}

// TestFetchSubtitle_HTTPErrorIsDownloadFailed 钉住非 2xx：同样归 `subtitle_download_failed`
// （可重试），且不落盘。
func TestFetchSubtitle_HTTPErrorIsDownloadFailed(t *testing.T) {
	server := &subtitleServer{body: []byte("gone"), contentType: "text/plain", status: http.StatusNotFound}
	srv := newHTTPTestServer(t, server)
	d := newDownloader(t, Options{})

	l := newLayout(t, "sub-404")
	mustMkdirAll(t, l.planDir)
	req := l.request(srv.URL+"/watch", 0)
	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")

	_, err := d.fetchSubtitle(context.Background(), req, subtitleTrack{Language: "zh", URL: srv.URL + "/s/zh.vtt"}, staging)
	assertCode(t, err, CodeSubtitleDownloadFailed)
	assertNoFile(t, staging)
}

// TestFetchSubtitle_Success 钉住成功路径：字节数就是写入的字节数，
// `text/vtt; charset=utf-8` 这类带参数的内容类型不能被误判成网页。
func TestFetchSubtitle_Success(t *testing.T) {
	body := vttBody()
	server := &subtitleServer{body: body, contentType: "text/vtt; charset=utf-8"}
	srv := newHTTPTestServer(t, server)
	d := newDownloader(t, Options{})

	l := newLayout(t, "sub-ok-fetch")
	mustMkdirAll(t, l.planDir)
	req := l.request(srv.URL+"/watch", 0)
	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")

	written, err := d.fetchSubtitle(context.Background(), req, subtitleTrack{Language: "zh", URL: srv.URL + "/s/zh.vtt"}, staging)
	if err != nil {
		t.Fatalf("下载字幕失败: %v", err)
	}
	if written != int64(len(body)) {
		t.Fatalf("written = %d，期望 %d", written, len(body))
	}
	if got := readFile(t, staging); string(got) != string(body) {
		t.Fatalf("落盘内容 = %q，期望 %q", got, body)
	}
}

// ---------------------------------------------------------------------------
// 用例 8：凭据范围（B-304）——字幕地址只在与主媒体同主机时才带会话请求头
// ---------------------------------------------------------------------------

// hostRouteTransport 把 URL 上的主机名映射到真实测试服务器。
//
// 为什么需要它：本机能起的 httptest 服务器都是 `127.0.0.1`，而 [sameHost] 的比较
// **只看主机名、不看端口**，所以两台 127.0.0.1 的服务器在实现眼里是同一个主机。
// 要覆盖"跨主机不带凭据"，就必须让 URL 上的主机名真的不同——于是用替身把
// `page.example.com` / `cdn.example.net` 分别接到两台服务器上，再断言服务端收到了什么。
type hostRouteTransport struct {
	targets map[string]string // 小写主机名 → 真实服务器地址
}

func (t *hostRouteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	host := strings.ToLower(req.URL.Hostname())
	target, ok := t.targets[host]
	if !ok {
		return nil, fmt.Errorf("测试没有为主机 %q 配路由", host)
	}
	parsed, err := url.Parse(target)
	if err != nil {
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.URL.Scheme = parsed.Scheme
	clone.URL.Host = parsed.Host
	return http.DefaultTransport.RoundTrip(clone)
}

// TestFetchSubtitle_CredentialsFollowMediaHost 钉住 B-304 在字幕上的落地：
// 字幕地址与**主媒体**同主机时带会话请求头；跨主机时不带。
// 端口不参与判定（同主机名不同端口仍算同主机）。
func TestFetchSubtitle_CredentialsFollowMediaHost(t *testing.T) {
	pageHost := &subtitleServer{body: vttBody(), contentType: "text/vtt"}
	cdnHost := &subtitleServer{body: vttBody(), contentType: "text/vtt"}
	pageSrv := newHTTPTestServer(t, pageHost)
	cdnSrv := newHTTPTestServer(t, cdnHost)

	transport := &hostRouteTransport{targets: map[string]string{
		"page.example.com": pageSrv.URL,
		"cdn.example.net":  cdnSrv.URL,
	}}
	d := newDownloader(t, Options{HTTPClient: &http.Client{Transport: transport}})

	for _, tc := range []struct {
		name        string
		subtitleURL string
		recorder    *subtitleServer
		want        bool
	}{
		{"同主机", "https://page.example.com/s/zh.vtt", pageHost, true},
		{"同主机不同端口", "https://page.example.com:8443/s/zh.vtt", pageHost, true},
		{"跨主机", "https://cdn.example.net/s/zh.vtt", cdnHost, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := newLayout(t, "sub-cred")
			mustMkdirAll(t, l.planDir)
			req := l.request("https://page.example.com/watch", 0)
			req.Headers = http.Header{"Cookie": {"sid=secret"}, "Authorization": {"Bearer token"}}
			staging := filepath.Join(l.planDir, "subtitle.zh.vtt")

			// 同一个 recorder 会被多个子用例命中，所以只比较本次请求的增量。
			before := tc.recorder.count()
			if _, err := d.fetchSubtitle(context.Background(), req, subtitleTrack{Language: "zh", URL: tc.subtitleURL}, staging); err != nil {
				t.Fatalf("下载字幕失败: %v", err)
			}
			if got := tc.recorder.count() - before; got != 1 {
				t.Fatalf("目标主机本次收到 %d 个请求，期望 1（否则下面的断言语义为空）", got)
			}
			header := tc.recorder.header()
			gotCookie := header.Get("Cookie")
			gotAuth := header.Get("Authorization")
			if tc.want {
				if gotCookie != "sid=secret" || gotAuth != "Bearer token" {
					t.Fatalf("同主机时该带会话凭据，实际 Cookie=%q Authorization=%q", gotCookie, gotAuth)
				}
				return
			}
			if gotCookie != "" || gotAuth != "" {
				t.Fatalf("跨主机时不得带会话凭据，实际 Cookie=%q Authorization=%q", gotCookie, gotAuth)
			}
		})
	}
}

// ---------------------------------------------------------------------------
// 用例 9：attachSubtitles（交付）
// ---------------------------------------------------------------------------

// TestAttachSubtitles_DeliversNextToMainFile 钉住交付：字幕落到 `req.OutputDir`，
// 基名跟随主文件的最终名字，并写进 `Result.Subtitles`（Language/Path/Bytes）。
func TestAttachSubtitles_DeliversNextToMainFile(t *testing.T) {
	body := vttBody()
	l := newLayout(t, "sub-attach")
	mustMkdirAll(t, l.planDir)
	req := l.request("https://cdn.example.com/watch", 0)

	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")
	if err := os.WriteFile(staging, body, 0o600); err != nil {
		t.Fatalf("预置字幕失败: %v", err)
	}
	artifact := &subtitleArtifact{language: "zh", ext: "vtt", staging: staging, bytes: int64(len(body))}
	dirs := workDirs{planDir: l.planDir, outputDir: l.outputDir, subtitle: artifact}

	d := newDownloader(t, Options{})
	result := Result{FinalPath: filepath.Join(l.outputDir, "片子 (2).mp4")}
	d.attachSubtitles(req, dirs, &result)

	wantPath := filepath.Join(l.outputDir, "片子 (2).zh.vtt")
	if len(result.Subtitles) != 1 {
		t.Fatalf("Result.Subtitles = %+v，期望 1 条", result.Subtitles)
	}
	got := result.Subtitles[0]
	if got.Language != "zh" || got.Path != wantPath || got.Bytes != int64(len(body)) {
		t.Fatalf("交付记录 = %+v，期望 {Language:zh Path:%s Bytes:%d}", got, wantPath, len(body))
	}
	if content := readFile(t, wantPath); string(content) != string(body) {
		t.Fatalf("交付内容 = %q，期望 %q", content, body)
	}
	assertNoFile(t, staging) // 交付用的是改名，临时产物不该留第二份
	if names := dirFiles(t, l.outputDir); len(names) != 1 || names[0] != "片子 (2).zh.vtt" {
		t.Fatalf("输出目录 = %v，期望只有 片子 (2).zh.vtt", names)
	}
}

// TestAttachSubtitles_NilArtifactIsNoop 钉住没有字幕时的正常路径（不能因为没字幕就动 Result）。
func TestAttachSubtitles_NilArtifactIsNoop(t *testing.T) {
	l := newLayout(t, "sub-attach-nil")
	req := l.request("https://cdn.example.com/watch", 0)
	dirs := workDirs{planDir: l.planDir, outputDir: l.outputDir}

	d := newDownloader(t, Options{})
	result := Result{FinalPath: filepath.Join(l.outputDir, "片子.mp4")}
	d.attachSubtitles(req, dirs, &result)

	if len(result.Subtitles) != 0 {
		t.Fatalf("没有字幕产物时不该写 Result.Subtitles: %+v", result.Subtitles)
	}
	if names := dirFiles(t, l.outputDir); len(names) != 0 {
		t.Fatalf("输出目录不该有东西: %v", names)
	}
}

// TestAttachSubtitles_DeliveryFailureDoesNotFailTheDownload 钉住 [05 §5.3] 的分工：
// 字幕交付失败**不得**让整次下载变成失败——函数正常返回（不 panic）、
// `Result.Subtitles` 为空，临时产物留在原处（不删也不搬）。
func TestAttachSubtitles_DeliveryFailureDoesNotFailTheDownload(t *testing.T) {
	body := vttBody()
	l := newLayout(t, "sub-attach-fail")
	mustMkdirAll(t, l.planDir)
	req := l.request("https://cdn.example.com/watch", 0)

	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")
	if err := os.WriteFile(staging, body, 0o600); err != nil {
		t.Fatalf("预置字幕失败: %v", err)
	}
	artifact := &subtitleArtifact{language: "zh", ext: "vtt", staging: staging, bytes: int64(len(body))}
	// 输出目录不存在：交付一定失败（[deliverFile] 不会替调用方建目录）。
	// 注意 attachSubtitles 交付到 req.OutputDir，所以两处都要指向这个不存在的目录。
	missing := filepath.Join(l.base, "不存在的输出目录")
	req.OutputDir = missing
	dirs := workDirs{planDir: l.planDir, outputDir: missing, subtitle: artifact}

	d := newDownloader(t, Options{})
	finalPath := filepath.Join(missing, "片子.mp4")
	result := Result{FinalPath: finalPath}
	d.attachSubtitles(req, dirs, &result)

	if len(result.Subtitles) != 0 {
		t.Fatalf("交付失败时 Result.Subtitles 应为空，实际 %+v", result.Subtitles)
	}
	if result.FinalPath != finalPath {
		t.Fatalf("交付失败不该改动主文件结果: %q", result.FinalPath)
	}
	if got := readFile(t, staging); string(got) != string(body) {
		t.Fatalf("交付失败时临时产物该留在原处，实际内容 = %q", got)
	}
}

// TestAttachSubtitles_StreamedArtifactBytesAreVerified 钉住交付前会核对字节数：
// 产物记录与实际文件对不上时按交付失败处理（[deliverFile] 的长度校验），
// 主文件结果同样不受影响。
func TestAttachSubtitles_StreamedArtifactBytesAreVerified(t *testing.T) {
	body := vttBody()
	l := newLayout(t, "sub-attach-len")
	mustMkdirAll(t, l.planDir)
	req := l.request("https://cdn.example.com/watch", 0)

	staging := filepath.Join(l.planDir, "subtitle.zh.vtt")
	if err := os.WriteFile(staging, body, 0o600); err != nil {
		t.Fatalf("预置字幕失败: %v", err)
	}
	artifact := &subtitleArtifact{language: "zh", ext: "vtt", staging: staging, bytes: int64(len(body)) + 1}
	dirs := workDirs{planDir: l.planDir, outputDir: l.outputDir, subtitle: artifact}

	d := newDownloader(t, Options{})
	result := Result{FinalPath: filepath.Join(l.outputDir, "片子.mp4")}
	d.attachSubtitles(req, dirs, &result)

	if len(result.Subtitles) != 0 {
		t.Fatalf("字节数对不上时不该交付，实际 %+v", result.Subtitles)
	}
	if names := dirFiles(t, l.outputDir); len(names) != 0 {
		t.Fatalf("输出目录不该有东西: %v", names)
	}
}

// ---------------------------------------------------------------------------
// 用例 10：错误码表（[05 §7.1]/[05 §7.2]/[05 §7.4]）
// ---------------------------------------------------------------------------

// containsHan 判断字符串里有没有汉字（[05 §7.4] 要求消息是可安全展示的中文）。
func containsHan(text string) bool {
	for _, r := range text {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// TestSubtitleErrorCodes_MatchSpecTable 钉住错误码表：
// `subtitle_download_failed` 可重试、`subtitle_too_large` **不可**重试，
// 两者的界面消息都是非空中文（消息不许直接暴露底层错误）。
func TestSubtitleErrorCodes_MatchSpecTable(t *testing.T) {
	if CodeSubtitleDownloadFailed != "subtitle_download_failed" {
		t.Errorf("CodeSubtitleDownloadFailed = %q，期望 %q", CodeSubtitleDownloadFailed, "subtitle_download_failed")
	}
	if CodeSubtitleTooLarge != "subtitle_too_large" {
		t.Errorf("CodeSubtitleTooLarge = %q，期望 %q", CodeSubtitleTooLarge, "subtitle_too_large")
	}

	if !Retryable(CodeSubtitleDownloadFailed) {
		t.Errorf("[05 §7.1] 要求 %s 可重试", CodeSubtitleDownloadFailed)
	}
	if Retryable(CodeSubtitleTooLarge) {
		t.Errorf("[05 §7.2] 要求 %s 不可重试（重试只会再下一遍超限的文件）", CodeSubtitleTooLarge)
	}

	for _, code := range []Code{CodeSubtitleDownloadFailed, CodeSubtitleTooLarge} {
		message := code.Message()
		if strings.TrimSpace(message) == "" {
			t.Fatalf("%s 的消息为空", code)
		}
		if !containsHan(message) {
			t.Errorf("%s 的消息 %q 不是中文（[05 §7.4]）", code, message)
		}
	}

	// 码要能穿过 error 包装被调用方取到（界面按它决定"重试"按钮）。
	wrapped := fmt.Errorf("外层: %w", ErrorOf(CodeSubtitleTooLarge, errors.New("超过 50 MB")))
	got, ok := CodeOf(wrapped)
	if !ok || got != CodeSubtitleTooLarge {
		t.Fatalf("CodeOf(包装后的错误) = %v/%v，期望 %s", got, ok, CodeSubtitleTooLarge)
	}
}
