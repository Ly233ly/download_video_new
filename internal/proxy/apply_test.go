package proxy

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 写方向的用例（[01 §6.1]、[06 §7.3]、[06 §7.5]）。
//
// **绝不碰真实系统代理**：所有用例都用内存后端（[12 §5.2] 的 T2）——
// 测试把开发机的代理写坏等于让人断网。

// memoryBackend 是 [Backend] 的内存实现，记录每次写入。
type memoryBackend struct {
	settings Settings
	writes   []Settings
	readErr  error
	writeErr error
}

func (b *memoryBackend) Read() (Settings, error) {
	if b.readErr != nil {
		return Settings{}, b.readErr
	}
	return b.settings, nil
}

func (b *memoryBackend) Write(settings Settings) error {
	if b.writeErr != nil {
		return b.writeErr
	}
	b.settings = settings
	b.writes = append(b.writes, settings)
	return nil
}

func TestBuildOverride_IgnoresBareWildcard(t *testing.T) {
	// 裸 `*` 会把全部公共域名绕过代理（[06 §9] 的实测教训）：必须丢弃。
	got := BuildOverride("*;intranet.example;10.0.0.0/8", []string{"bypass.example"})
	if strings.Contains(got, "*") {
		t.Fatalf("绕过列表里还留着裸通配：%q", got)
	}
	for _, want := range []string{"intranet.example", "10.0.0.0/8", "bypass.example"} {
		if !strings.Contains(got, want) {
			t.Errorf("绕过列表丢了明确规则 %q：%q", want, got)
		}
	}
}

func TestBuildOverride_AppendsBypassAndDedupes(t *testing.T) {
	got := BuildOverride("a.example;<local>", []string{"A.EXAMPLE", "b.example", " "})
	want := "a.example;<local>;b.example"
	if got != want {
		t.Fatalf("BuildOverride() = %q，期望 %q（大小写不敏感去重、空项丢弃）", got, want)
	}
}

func TestBuildOverride_EmptyOriginal(t *testing.T) {
	if got := BuildOverride("", []string{"b.example"}); got != "b.example" {
		t.Fatalf("BuildOverride() = %q，期望只有 bypass 主机", got)
	}
}

func TestSnapshot_DoesNotTouchProxy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	backend := &memoryBackend{settings: Settings{
		ProxyEnable:   1,
		ProxyServer:   "upstream.example:8080",
		ProxyOverride: "intranet.example",
		AutoConfigURL: "http://pac.example/proxy.pac",
	}}

	credential, err := Snapshot(path, backend, "127.0.0.1:9000", []string{"bypass.example"})
	if err != nil {
		t.Fatalf("Snapshot 失败: %v", err)
	}
	if len(backend.writes) != 0 {
		t.Fatalf("快照阶段就写了系统代理（[06 §7.5] 第 1 步只落盘）：%+v", backend.writes)
	}
	if credential.Original.ProxyServer != "upstream.example:8080" {
		t.Errorf("original 没有保存原值：%+v", credential.Original)
	}
	if credential.Applied.ProxyEnable != 1 || credential.Applied.ProxyServer != "127.0.0.1:9000" {
		t.Errorf("applied 不对：%+v", credential.Applied)
	}
	if credential.Applied.AutoConfigURL != "" {
		t.Errorf("applied 没清掉 PAC：%q（PAC 优先于固定代理，会绕过本机代理）", credential.Applied.AutoConfigURL)
	}
	if !strings.Contains(credential.Applied.ProxyOverride, "bypass.example") {
		t.Errorf("applied 的绕过列表缺 bypass 主机：%q", credential.Applied.ProxyOverride)
	}
	if _, statErr := os.Stat(path); statErr != nil {
		t.Fatalf("恢复凭据文件没有落盘: %v", statErr)
	}
}

func TestSnapshot_ReadErrorAborts(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	backend := &memoryBackend{readErr: os.ErrPermission}

	if _, err := Snapshot(path, backend, "127.0.0.1:9000", nil); err == nil {
		t.Fatal("读不到原值时 Snapshot 必须失败（否则无从恢复）")
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Fatalf("失败时不该留下凭据文件：%v", statErr)
	}
}

func TestApplyThenRestore_RestoresOriginal(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	backend := &memoryBackend{settings: Settings{
		ProxyEnable:   0,
		ProxyServer:   "",
		ProxyOverride: "intranet.example",
	}}

	credential, err := Snapshot(path, backend, "127.0.0.1:9000", []string{"bypass.example"})
	if err != nil {
		t.Fatalf("Snapshot 失败: %v", err)
	}
	if err := Apply(backend, credential); err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}
	if backend.settings.ProxyServer != "127.0.0.1:9000" {
		t.Fatalf("Apply 没写进系统代理：%+v", backend.settings)
	}

	outcome, err := Restore(path, backend)
	if err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}
	if outcome != OutcomeRestored {
		t.Fatalf("Restore outcome = %q，期望 %q", outcome, OutcomeRestored)
	}
	if backend.settings.ProxyEnable != 0 || backend.settings.ProxyServer != "" {
		t.Errorf("代理没有逐值恢复：%+v", backend.settings)
	}
	if backend.settings.ProxyOverride != "intranet.example" {
		t.Errorf("绕过列表没有恢复：%q", backend.settings.ProxyOverride)
	}
	if _, statErr := os.Stat(path); !os.IsNotExist(statErr) {
		t.Errorf("恢复后凭据文件应被删除：%v", statErr)
	}
}

func TestRestore_SkipsWhenOtherSoftwareChanged(t *testing.T) {
	path := filepath.Join(t.TempDir(), FileName)
	backend := &memoryBackend{settings: Settings{ProxyServer: "old.example:1"}}

	credential, err := Snapshot(path, backend, "127.0.0.1:9000", nil)
	if err != nil {
		t.Fatalf("Snapshot 失败: %v", err)
	}
	if err := Apply(backend, credential); err != nil {
		t.Fatalf("Apply 失败: %v", err)
	}

	// 其他软件在我们之后改了代理（B-719：不得覆盖）。
	backend.settings = Settings{ProxyEnable: 1, ProxyServer: "vpn.example:7890"}

	outcome, err := Restore(path, backend)
	if err != nil {
		t.Fatalf("Restore 失败: %v", err)
	}
	if outcome != OutcomeSkipped {
		t.Fatalf("outcome = %q，期望 %q", outcome, OutcomeSkipped)
	}
	if backend.settings.ProxyServer != "vpn.example:7890" {
		t.Errorf("覆盖了其他软件的代理设置：%+v", backend.settings)
	}
	if len(backend.writes) != 1 {
		t.Errorf("跳过时不该再写系统代理：%d 次写入", len(backend.writes))
	}
}

func TestEndpoint_AcceptsLoopbackAndRejectsOthers(t *testing.T) {
	got, err := Endpoint("127.0.0.1:53210")
	if err != nil {
		t.Fatalf("Endpoint 拒绝了回环地址: %v", err)
	}
	if got != "127.0.0.1:53210" {
		t.Errorf("Endpoint() = %q", got)
	}

	for _, bad := range []string{"", "127.0.0.1", "10.1.2.3:8080", "proxy.example:8080", "127.0.0.1:0"} {
		if _, err := Endpoint(bad); err == nil {
			t.Errorf("Endpoint(%q) 应被拒绝（捕获代理只监听回环）", bad)
		}
	}
}
