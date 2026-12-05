package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ly233ly/download_video_new/internal/store"
)

// openedCall 记录一次打开调用，替代真实的 explorer/rundll32。
type openedCall struct {
	path     string
	openFile bool
}

// errorFor 造一个只带码的错误实例，供 errors.Is 按码比较（见 Error.Is）。
func errorFor(code string) error { return newError(code, nil) }

// withOpenRecorder 注入打开替身；返回的切片按调用顺序累积。
func withOpenRecorder(t *testing.T, calls *[]openedCall) func(*Deps) {
	t.Helper()
	return func(deps *Deps) {
		deps.OpenTarget = func(path string, openFile bool) error {
			*calls = append(*calls, openedCall{path: path, openFile: openFile})
			return nil
		}
	}
}

// envWithOpen 建一套带打开替身的测试环境。
func envWithOpen(t *testing.T) (*planTestEnv, *[]openedCall) {
	t.Helper()
	calls := &[]openedCall{}
	env := newPlanTestEnv(t, withOpenRecorder(t, calls))
	return env, calls
}

// completedWithPath 建一条 completed 计划并写入指定交付路径。
func (e *planTestEnv) completedWithPath(t *testing.T, finalPath string) string {
	t.Helper()
	ctx := context.Background()
	created, err := e.svc.PlanCreate(ctx, baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}
	if err := e.db.MarkPlanRunning(ctx, created.ID, store.PlanPhaseValidating, store.PlanMediaDirect); err != nil {
		t.Fatalf("置运行失败: %v", err)
	}
	if err := e.db.MarkPlanCompleted(ctx, created.ID, finalPath, 1, nil); err != nil {
		t.Fatalf("置完成失败: %v", err)
	}
	return created.ID
}

// completedFile 在「已完成」目录里造一个真实文件（名字带空格与「·」，
// 与真实产物一致——这正是 explorer 命令行最容易切碎的形状）。
func (e *planTestEnv) completedFile(t *testing.T) string {
	t.Helper()
	dirs, err := e.svc.outputDirs(context.Background())
	if err != nil {
		t.Fatalf("解析输出目录失败: %v", err)
	}
	if err := os.MkdirAll(dirs.Completed, 0o755); err != nil {
		t.Fatalf("创建已完成目录失败: %v", err)
	}
	file := filepath.Join(dirs.Completed, "作者 · 视频 1.mp4")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
	return file
}

func TestPlanOpen_FolderOpensContainingDirectory(t *testing.T) {
	env, calls := envWithOpen(t)
	file := env.completedFile(t)
	id := env.completedWithPath(t, file)

	target, err := env.svc.PlanOpen(context.Background(), id, OpenTargetFolder)
	if err != nil {
		t.Fatalf("打开所在文件夹失败: %v", err)
	}
	if target != OpenTargetFolder {
		t.Fatalf("应回填 folder，实际 %q", target)
	}
	if len(*calls) != 1 {
		t.Fatalf("应当只打开一次，实际 %d 次", len(*calls))
	}
	if (*calls)[0].path != file {
		t.Fatalf("应打开交付文件（平台层再取所在目录），实际 %q", (*calls)[0].path)
	}
	if (*calls)[0].openFile {
		t.Fatal("folder 目标不应走「打开文件」")
	}
}

func TestPlanOpen_FileOpensItself(t *testing.T) {
	env, calls := envWithOpen(t)
	file := env.completedFile(t)
	id := env.completedWithPath(t, file)

	target, err := env.svc.PlanOpen(context.Background(), id, OpenTargetFile)
	if err != nil {
		t.Fatalf("打开文件失败: %v", err)
	}
	if target != OpenTargetFile {
		t.Fatalf("应回填 file，实际 %q", target)
	}
	if len(*calls) != 1 || !(*calls)[0].openFile {
		t.Fatalf("应走「打开文件」一次，实际 %+v", *calls)
	}
}

// 没有交付路径的计划（排队中/失败）不能打开——否则会弹一个空目录，
// 让人以为文件丢了（B-403）。
func TestPlanOpen_NoFinalPathIsFileMissing(t *testing.T) {
	env, calls := envWithOpen(t)
	created, err := env.svc.PlanCreate(context.Background(), baseRequest())
	if err != nil {
		t.Fatalf("创建失败: %v", err)
	}

	_, err = env.svc.PlanOpen(context.Background(), created.ID, OpenTargetFolder)
	if !errors.Is(err, errorFor(CodePlanFileMissing)) {
		t.Fatalf("应返回 %s，实际 %v", CodePlanFileMissing, err)
	}
	if len(*calls) != 0 {
		t.Fatalf("没有交付文件时不应打开任何东西，实际 %+v", *calls)
	}
}

// 归属通过但文件被外部删掉 → plan_file_missing，且不启动 explorer。
func TestPlanOpen_DeletedFileIsFileMissing(t *testing.T) {
	env, calls := envWithOpen(t)
	file := env.completedFile(t)
	id := env.completedWithPath(t, file)
	if err := os.Remove(file); err != nil {
		t.Fatalf("删除文件失败: %v", err)
	}

	_, err := env.svc.PlanOpen(context.Background(), id, OpenTargetFolder)
	if !errors.Is(err, errorFor(CodePlanFileMissing)) {
		t.Fatalf("应返回 %s，实际 %v", CodePlanFileMissing, err)
	}
	if len(*calls) != 0 {
		t.Fatalf("文件不存在时不应打开，实际 %+v", *calls)
	}
}

// 「已完成」目录之外的路径一律拒绝（[04 §2.3.2] 的归属校验）：
// 不得因为库里存了什么路径就去打开什么路径。
func TestPlanOpen_PathOutsideCompletedIsNotOwned(t *testing.T) {
	env, calls := envWithOpen(t)
	outside := filepath.Join(t.TempDir(), "别人 的文件.mp4")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatalf("写文件失败: %v", err)
	}
	id := env.completedWithPath(t, outside)

	_, err := env.svc.PlanOpen(context.Background(), id, OpenTargetFolder)
	if !errors.Is(err, errorFor(CodePlanFileNotOwned)) {
		t.Fatalf("应返回 %s，实际 %v", CodePlanFileNotOwned, err)
	}
	if len(*calls) != 0 {
		t.Fatalf("不属于本程序管理的路径不应打开，实际 %+v", *calls)
	}
}

// 同级的「已完成2」不能被当成「已完成」的子目录。
func TestPathInside_RejectsSiblingPrefix(t *testing.T) {
	root := filepath.Join(t.TempDir(), "已完成")
	sibling := filepath.Join(filepath.Dir(root), "已完成2", "a.mp4")
	if pathInside(root, sibling) {
		t.Fatal("前缀相同的兄弟目录不应判定为 inside")
	}
	if !pathInside(root, filepath.Join(root, "a.mp4")) {
		t.Fatal("已完成目录内的文件应判定为 inside")
	}
	if pathInside(root, root) {
		t.Fatal("目录自身不算 inside")
	}
}

func TestPlanOpen_LauncherFailureIsUnavailable(t *testing.T) {
	env := newPlanTestEnv(t, func(deps *Deps) {
		deps.OpenTarget = func(string, bool) error { return errors.New("boom") }
	})
	file := env.completedFile(t)
	id := env.completedWithPath(t, file)

	_, err := env.svc.PlanOpen(context.Background(), id, OpenTargetFolder)
	if !errors.Is(err, errorFor(CodeOpenFolderUnavailable)) {
		t.Fatalf("应返回 %s，实际 %v", CodeOpenFolderUnavailable, err)
	}
}

// 未知 target 按 folder 处理（API 层已把非法值挡成 400，这里只是兜底，
// 避免"大小写写错"变成一件打不开的事）。
func TestPlanOpen_UnknownTargetFallsBackToFolder(t *testing.T) {
	env, calls := envWithOpen(t)
	file := env.completedFile(t)
	id := env.completedWithPath(t, file)

	target, err := env.svc.PlanOpen(context.Background(), id, "FOLDER")
	if err != nil {
		t.Fatalf("未知 target 不应报错: %v", err)
	}
	if target != OpenTargetFolder {
		t.Fatalf("未知 target 应回填 folder，实际 %q", target)
	}
	if len(*calls) != 1 || (*calls)[0].openFile {
		t.Fatalf("应按 folder 打开一次，实际 %+v", *calls)
	}
}
