package platform

import (
	"net/url"
	"strings"
	"testing"
)

// TestFileURI 覆盖路径 → file:// URI 的转换。
//
// 表驱动是必要的：百分号编码的坑全在特殊字符上（空格、中文、#、%、&），
// 只测一个正常路径等于没测。
func TestFileURI(t *testing.T) {
	cases := []struct {
		name string
		path string
		want string
	}{
		{"盘符路径", `C:\a b\中文`, "file:///C:/a%20b/%E4%B8%AD%E6%96%87"},
		{"已是正斜杠", "C:/Users/ MSI/下载", "file:///C:/Users/%20MSI/%E4%B8%8B%E8%BD%BD"},
		{"包含 &", `D:\a&b`, "file:///D:/a&b"},
		{"包含 #", `D:\a#b`, "file:///D:/a%23b"},
		{"包含 %", `D:\100%`, "file:///D:/100%25"},
		{"UNC 路径", `\\server\share\x`, "file://server/share/x"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := fileURI(tc.path)
			if err != nil {
				t.Fatalf("fileURI(%q) 失败: %v", tc.path, err)
			}
			if got != tc.want {
				t.Errorf("fileURI(%q) = %q，期望 %q", tc.path, got, tc.want)
			}
			// 转义后必须还是合法的 XML 属性值。
			assertXMLAttrSafe(t, escapeXMLAttr(got))
		})
	}
}

// TestFileURIRejectsUnusablePath 保证拿不到确定目标时直接报错。
func TestFileURIRejectsUnusablePath(t *testing.T) {
	for _, path := range []string{"", "   ", "相对路径/子目录"} {
		if _, err := fileURI(path); err == nil {
			t.Errorf("fileURI(%q) 应当报错，实际返回了 nil", path)
		}
	}
}

// TestFileURIRoundTrip 保证 URI 还能被解回原来的路径。
//
// 编码错了的典型症状就是"看起来是 file:/// 开头，但解出来不是原来那个目录"，
// 光比对字符串容易漏掉这类问题。
func TestFileURIRoundTrip(t *testing.T) {
	const raw = `C:\a b\中文`
	uri, err := fileURI(raw)
	if err != nil {
		t.Fatalf("fileURI 失败: %v", err)
	}
	parsed, err := url.Parse(uri)
	if err != nil {
		t.Fatalf("解析 URI 失败: %v", err)
	}
	if parsed.Scheme != "file" {
		t.Errorf("scheme = %q，期望 file", parsed.Scheme)
	}
	if want := "/C:/a b/中文"; parsed.Path != want {
		t.Errorf("解码后的路径 = %q，期望 %q", parsed.Path, want)
	}
}

// TestEscapeXMLAttr 覆盖 XML 属性转义。
func TestEscapeXMLAttr(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"a&b", "a&amp;b"},
		{"<tag>", "&lt;tag&gt;"},
		{`say "hi"`, "say &quot;hi&quot;"},
		{"it's", "it&apos;s"},
		{"file:///C:/a&amp;b", "file:///C:/a&amp;amp;b"},
	}
	for _, tc := range cases {
		got := escapeXMLAttr(tc.in)
		if got != tc.want {
			t.Errorf("escapeXMLAttr(%q) = %q，期望 %q", tc.in, got, tc.want)
		}
		assertXMLAttrSafe(t, got)
	}
}

// TestSanitizeCDATA 保证 CDATA 段不会被提前截断。
func TestSanitizeCDATA(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"普通正文", "普通正文"},
		{"含 < 与 & 的正文", "含 < 与 & 的正文"},
		{"截断 ]]> 之后", "截断 ]] ＞ 之后"},
	}
	for _, tc := range cases {
		got := sanitizeCDATA(tc.in)
		if got != tc.want {
			t.Errorf("sanitizeCDATA(%q) = %q，期望 %q", tc.in, got, tc.want)
		}
		if strings.Contains(got, "]]>") {
			t.Errorf("sanitizeCDATA(%q) 之后仍含会截断 CDATA 的 ]]>", tc.in)
		}
	}
}

// assertXMLAttrSafe 断言 s 可以直接放进 XML 属性值里。
func assertXMLAttrSafe(t *testing.T, s string) {
	t.Helper()
	if strings.ContainsAny(s, `"'<>`) {
		t.Errorf("属性值 %q 含未转义的敏感字符", s)
	}
	for idx := 0; idx < len(s); {
		amp := strings.Index(s[idx:], "&")
		if amp < 0 {
			break
		}
		amp += idx
		rest := s[amp:]
		if !strings.HasPrefix(rest, "&amp;") && !strings.HasPrefix(rest, "&lt;") &&
			!strings.HasPrefix(rest, "&gt;") && !strings.HasPrefix(rest, "&quot;") &&
			!strings.HasPrefix(rest, "&apos;") {
			t.Errorf("属性值 %q 里的 & 不是合法实体", s)
			break
		}
		idx = amp + len("&amp;")
	}
}
