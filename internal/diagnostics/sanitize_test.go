package diagnostics

import "testing"

// 脱敏的单元测试（[12 §4.6]）。这一层是纯函数，先在这里把每一步单独钉死，
// 端到端用例（export_test.go）只断言"全文零命中"。

func TestSanitizer_SensitiveKeysAndQuery(t *testing.T) {
	san := newSanitizer(dirs{})
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"敏感键 token", "level=INFO msg=fetch token=abc", filteredLine},
		{"敏感键大小写不敏感", "Authorization: Bearer abc", filteredLine},
		{"敏感键 decode_key", "event=decrypt decode_key=0x1234", filteredLine},
		{"敏感键 cookie", "Cookie: a=b", filteredLine},
		{"回环地址只剥 query", "fetch http://127.0.0.1:47652/api/plans?limit=1 ok", "fetch http://127.0.0.1:47652/api/plans ok"},
		{"外部地址整行过滤", "url=https://cdn.example.com/v.mp4", filteredLine},
		{"外部地址带 query 也整行过滤", "url=https://cdn.example.com/v.mp4?sign=x", filteredLine},
		{"普通行逐字保留", "level=INFO msg=ready component=app event=bootstrapped", "level=INFO msg=ready component=app event=bootstrapped"},
		{"空串保持空串", "", ""},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := san.line(item.in); got != item.want {
				t.Fatalf("line(%q) = %q，期望 %q", item.in, got, item.want)
			}
		})
	}
}

func TestSanitizer_PathPlaceholders(t *testing.T) {
	dataDir := `C:\Users\U\AppData\Local\LiudiDownloader`
	d := dirs{
		data:     dataDir,
		download: `D:\Downloads\留底下载器`,
		install:  `C:\Program Files\Liudi`,
		log:      dataDir + `\logs`,
		debug:    dataDir + `\debug`,
		exports:  dataDir + `\exports`,
	}
	san := newSanitizer(d)

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"数据目录", `open C:\Users\U\AppData\Local\LiudiDownloader\data.db failed`, `open <数据目录>\data.db failed`},
		{"下载目录", `D:\Downloads\留底下载器\已完成\a.mp4`, `<下载目录>\已完成\a.mp4`},
		{"安装目录", `C:\Program Files\Liudi\tools\ffmpeg.exe`, `<安装目录>\tools\ffmpeg.exe`},
		{"日志目录（长前缀优先于数据目录）", `C:\Users\U\AppData\Local\LiudiDownloader\logs\liudi.log`, `<日志目录>\liudi.log`},
		{"调试目录（长前缀优先于数据目录）", `C:\Users\U\AppData\Local\LiudiDownloader\debug\capture-1.jsonl`, `<调试目录>\capture-1.jsonl`},
		{"导出目录", `C:\Users\U\AppData\Local\LiudiDownloader\exports\diagnostics-2.0.0.json`, `<导出目录>\diagnostics-2.0.0.json`},
		{"大小写不敏感", `c:\users\u\appdata\local\liudidownloader\data.db`, `<数据目录>\data.db`},
		{"分隔符正斜杠", `C:/Users/U/AppData/Local/LiudiDownloader/data.db`, `<数据目录>/data.db`},
		{"残余绝对路径", `C:\Windows\System32\x.dll`, `<路径>`},
		{"UNC 路径", `\\server\share\file.txt`, `<路径>`},
		{"无路径的行不动", "level=INFO msg=ok", "level=INFO msg=ok"},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			if got := san.line(item.in); got != item.want {
				t.Fatalf("line(%q) = %q，期望 %q", item.in, got, item.want)
			}
		})
	}
}

// TestSanitizer_LongestPrefixWins 单独钉死"长前缀优先"（[12 §4.6.2] 的显式要求）。
func TestSanitizer_LongestPrefixWins(t *testing.T) {
	base := `C:\Liudi`
	san := newSanitizer(dirs{data: base, debug: base + `\debug`, log: base + `\logs`})
	got := san.line(base + `\debug\deep\capture-2.jsonl`)
	if want := `<调试目录>\deep\capture-2.jsonl`; got != want {
		t.Fatalf("长前缀优先失效: got %q，want %q", got, want)
	}
}

// TestSanitizer_KeepsHiddenValuesAsIs 验证 logging 已写入的 [已隐藏] 不被二次处理
// （[12 §4.6.3] 的最后一条）。
func TestSanitizer_KeepsHiddenValuesAsIs(t *testing.T) {
	san := newSanitizer(dirs{})
	in := "level=INFO msg=ok note=[已隐藏]"
	if got := san.line(in); got != in {
		t.Fatalf("已隐藏的值被改写: %q", got)
	}
}
