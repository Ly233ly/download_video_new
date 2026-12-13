package cert

import (
	"errors"
	"strings"
	"testing"
)

// 证书库操作（[06 §3]、B-702）。
//
// 三条铁律在用例里必须可断言：
//   - 安装**不得绕过** Windows 确认框 → 命令行里出现 `-f` 就是违规；
//   - 已安装且指纹匹配时**不再打扰用户**；
//   - 移除**只按指纹精确**匹配 → 同名但不是这一张的证书绝不能被删。
//
// 全部用例都走内存证书库与假命令，不碰开发机证书库（[12 §5.2] 的 T2）。

// fakeStore 用一组指纹模拟当前用户根库。
type fakeStore struct {
	installed map[string]bool
	err       error
}

func newFakeStore(fingerprints ...string) *fakeStore {
	store := &fakeStore{installed: make(map[string]bool, len(fingerprints))}
	for _, fingerprint := range fingerprints {
		store.installed[strings.ToUpper(fingerprint)] = true
	}
	return store
}

func (f *fakeStore) Has(fingerprint string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.installed[strings.ToUpper(fingerprint)], nil
}

type recordedCommand struct {
	name string
	args []string
}

// newTestInstaller 造一个装了假命令的安装器；recorded 收集每次调用的 argv。
func newTestInstaller(store *fakeStore, onRun func(argv recordedCommand) error) (Installer, *[]recordedCommand) {
	recorded := make([]recordedCommand, 0, 2)
	installer := &systemInstaller{
		store: store,
		run: func(name string, args ...string) error {
			call := recordedCommand{name: name, args: append([]string(nil), args...)}
			recorded = append(recorded, call)
			if onRun == nil {
				return nil
			}
			return onRun(call)
		},
	}
	return installer, &recorded
}

// rootMaterial 生成一份真实的根证书材料（[Authority] 是另一侧的职责，这里只借用它造夹具）。
func rootMaterial(t *testing.T) (string, Root) {
	t.Helper()
	dir := t.TempDir()
	root, err := NewAuthority().EnsureRoot(dir)
	if err != nil {
		t.Fatalf("生成根证书失败: %v", err)
	}
	return dir, root
}

func TestStatus_NotInstalledWhenStoreEmpty(t *testing.T) {
	dir, _ := rootMaterial(t)
	installer, _ := newTestInstaller(newFakeStore(), nil)

	status, err := installer.Status(dir)
	if err != nil {
		t.Fatalf("Status 失败: %v", err)
	}
	if status.Installed {
		t.Fatal("空证书库不该报已安装")
	}
	if !status.NeedsUserConfirm {
		t.Error("未安装时应当提示安装需要用户确认（B-702）")
	}
	if status.Fingerprint != "" {
		t.Errorf("未安装时不该有指纹：%q", status.Fingerprint)
	}
}

func TestStatus_MatchesFingerprint(t *testing.T) {
	dir, root := rootMaterial(t)
	installer, _ := newTestInstaller(newFakeStore(
		strings.Repeat("A", 40), // 别人的证书
		root.Fingerprint,
	), nil)

	status, err := installer.Status(dir)
	if err != nil {
		t.Fatalf("Status 失败: %v", err)
	}
	if !status.Installed {
		t.Fatal("指纹在库里时应报已安装（[06 §3] 的「复用」行）")
	}
	if !strings.EqualFold(status.Fingerprint, root.Fingerprint) {
		t.Errorf("指纹 = %q，期望 %q", status.Fingerprint, root.Fingerprint)
	}
	if status.NeedsUserConfirm {
		t.Error("已安装时不该再要求确认")
	}
	if status.NotAfter == nil {
		t.Error("已安装时应给出到期时间")
	}
}

func TestStatus_FailsAsNotInstalledWithoutRootMaterial(t *testing.T) {
	// 目录里还没有根证书：没装过，且装的时候必然要用户确认。
	installer, _ := newTestInstaller(newFakeStore(), nil)
	status, err := installer.Status(t.TempDir())
	if err != nil {
		t.Fatalf("Status 不该报错（界面要能渲染证书区）: %v", err)
	}
	if status.Installed {
		t.Fatal("没有根证书材料却报已安装")
	}
	if !status.NeedsUserConfirm {
		t.Error("未安装时应提示需要确认")
	}
}

func TestInstall_SkipsWhenAlreadyInstalled(t *testing.T) {
	dir, root := rootMaterial(t)
	installer, recorded := newTestInstaller(newFakeStore(root.Fingerprint), nil)

	status, err := installer.Install(dir)
	if err != nil {
		t.Fatalf("Install 失败: %v", err)
	}
	if !status.Installed {
		t.Fatal("已安装时应直接返回已安装状态")
	}
	if len(*recorded) != 0 {
		t.Fatalf("已安装且指纹匹配时不得再调 certutil（会白弹一次确认框）：%+v", *recorded)
	}
}

func TestInstall_NeverBypassesUserConfirmation(t *testing.T) {
	dir, root := rootMaterial(t)
	store := newFakeStore()
	installer, recorded := newTestInstaller(store, func(recordedCommand) error {
		// 模拟用户点了"是"：证书进入当前用户根库。
		store.installed[strings.ToUpper(root.Fingerprint)] = true
		return nil
	})

	status, err := installer.Install(dir)
	if err != nil {
		t.Fatalf("Install 失败: %v", err)
	}
	if !status.Installed {
		t.Fatal("安装后复查应当看到证书")
	}
	if len(*recorded) != 1 {
		t.Fatalf("应当只调用一次 certutil，实得 %d 次", len(*recorded))
	}
	call := (*recorded)[0]
	if call.name != "certutil" {
		t.Errorf("命令 = %q，期望 certutil", call.name)
	}
	joined := strings.Join(call.args, " ")
	for _, required := range []string{"-user", "-addstore", "Root"} {
		if !strings.Contains(joined, required) {
			t.Errorf("命令缺少 %q：%s", required, joined)
		}
	}
	// **红线**：`-f` 会强制覆盖并跳过系统确认框（B-702、M2）。
	for _, arg := range call.args {
		if strings.TrimSpace(arg) == "-f" {
			t.Fatalf("安装命令出现了 -f（会绕过用户确认，B-702）：%s", joined)
		}
	}
	if strings.Contains(joined, "LocalMachine") || strings.Contains(joined, "-machine") {
		t.Errorf("只允许装到当前用户证书库（B-702）：%s", joined)
	}
}

func TestInstall_CancelReturnsInstallFailed(t *testing.T) {
	dir, _ := rootMaterial(t)
	installer, _ := newTestInstaller(newFakeStore(), func(recordedCommand) error {
		return errors.New("用户取消")
	})

	if _, err := installer.Install(dir); !errors.Is(err, ErrInstallFailed) {
		t.Fatalf("取消安装应返回 ErrInstallFailed，实得 %v", err)
	}
}

func TestInstall_SilentSuccessWithoutCertificateIsFailure(t *testing.T) {
	dir, _ := rootMaterial(t)
	// certutil 退出码 0 但库里没有（确认框被取消的常见表现）：必须按失败处理。
	installer, _ := newTestInstaller(newFakeStore(), nil)

	if _, err := installer.Install(dir); !errors.Is(err, ErrInstallFailed) {
		t.Fatalf("复查不到证书时应返回 ErrInstallFailed，实得 %v", err)
	}
}

func TestInstall_MissingMaterialIsCertInvalid(t *testing.T) {
	// 目录里没有根证书：安装无从谈起，且此时代理未改。
	installer, recorded := newTestInstaller(newFakeStore(), nil)
	if _, err := installer.Install(t.TempDir()); !errors.Is(err, ErrCertInvalid) {
		t.Fatalf("缺证书材料时应返回 ErrCertInvalid，实得 %v", err)
	}
	if len(*recorded) != 0 {
		t.Error("材料缺失时不该调用 certutil")
	}
}

func TestRemove_DeletesOnlyExactFingerprint(t *testing.T) {
	target := strings.Repeat("B", 40)
	other := strings.Repeat("C", 40)
	installer, recorded := newTestInstaller(newFakeStore(other, target), nil)

	if err := installer.Remove(strings.ToLower(target)); err != nil {
		t.Fatalf("Remove 失败: %v", err)
	}
	if len(*recorded) != 1 {
		t.Fatalf("应当只删除一次，实得 %d 次", len(*recorded))
	}
	joined := strings.Join((*recorded)[0].args, " ")
	if !strings.Contains(joined, "-delstore") {
		t.Errorf("没有走 delstore：%s", joined)
	}
	if !strings.Contains(strings.ToUpper(joined), target) {
		t.Errorf("删除参数不是目标指纹：%s", joined)
	}
	if strings.Contains(strings.ToUpper(joined), other) {
		t.Errorf("删除参数里出现了别的证书指纹：%s", joined)
	}
	if strings.Contains(joined, RootCommonName) {
		t.Errorf("参数里出现了主体名（按名删除会碰到同名证书）：%s", joined)
	}
}

func TestRemove_UnknownFingerprintIsNoop(t *testing.T) {
	installer, recorded := newTestInstaller(newFakeStore(strings.Repeat("D", 40)), nil)

	if err := installer.Remove(strings.Repeat("E", 40)); err != nil {
		t.Fatalf("指纹不在库里应返回 nil（幂等），实得 %v", err)
	}
	if len(*recorded) != 0 {
		t.Errorf("指纹不在库里却调用了 certutil：%+v", *recorded)
	}
}

func TestRemove_RejectsMalformedFingerprint(t *testing.T) {
	installer, recorded := newTestInstaller(newFakeStore(strings.Repeat("F", 40)), nil)

	for _, bad := range []string{"", RootCommonName, "ABCDEF", strings.Repeat("G", 40)} {
		if err := installer.Remove(bad); err == nil {
			t.Errorf("Remove(%q) 应被拒绝（模糊输入不得进入删除路径）", bad)
		}
	}
	if len(*recorded) != 0 {
		t.Errorf("非法指纹不该产生任何 certutil 调用：%+v", *recorded)
	}
}
