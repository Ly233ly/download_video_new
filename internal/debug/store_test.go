package debug

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fixedNow 是测试用的固定时钟：2026-10-17 12:00（本地时区，文件按本地日期切分）。
func fixedNow() time.Time {
	return time.Date(2026, 10, 17, 12, 0, 0, 0, time.Local)
}

func newTestStore(dir string, opts Options) *Store {
	if opts.Now == nil {
		opts.Now = fixedNow
	}
	return NewStoreWithOptions(dir, opts)
}

func TestAppendWritesSingleLine(t *testing.T) {
	dir := t.TempDir()
	store := newTestStore(dir, Options{})

	entry := []byte(`{"schema":1,"page":{"url":"https://www.bilibili.com/video/BV1xx"}}`)
	result, err := store.Append(context.Background(), entry)
	if err != nil {
		t.Fatalf("Append 失败: %v", err)
	}
	if result.File != "capture-20261017.jsonl" {
		t.Fatalf("文件名为 %q，期望 capture-20261017.jsonl", result.File)
	}

	content, err := os.ReadFile(filepath.Join(dir, result.File))
	if err != nil {
		t.Fatalf("读取落盘文件失败: %v", err)
	}
	if string(content) != string(entry)+"\n" {
		t.Fatalf("落盘内容不匹配：%q", content)
	}
	if result.Bytes != int64(len(entry)+1) {
		t.Fatalf("Bytes=%d，期望 %d", result.Bytes, len(entry)+1)
	}
}

func TestAppendTrimsWhitespace(t *testing.T) {
	dir := t.TempDir()
	store := newTestStore(dir, Options{})

	result, err := store.Append(context.Background(), []byte("  {\"a\":1}  \r\n"))
	if err != nil {
		t.Fatalf("Append 失败: %v", err)
	}
	content, err := os.ReadFile(filepath.Join(dir, result.File))
	if err != nil {
		t.Fatalf("读取落盘文件失败: %v", err)
	}
	if string(content) != "{\"a\":1}\n" {
		t.Fatalf("落盘内容应去掉首尾空白：%q", content)
	}
}

func TestAppendRotatesWhenFileFull(t *testing.T) {
	dir := t.TempDir()
	// 每条 `{"n":1}` 写 8 字节；上限 10 字节，因此第二条必须落到下一段。
	store := newTestStore(dir, Options{MaxFileBytes: 10})

	first, err := store.Append(context.Background(), []byte(`{"n":1}`))
	if err != nil {
		t.Fatalf("第一次 Append 失败: %v", err)
	}
	second, err := store.Append(context.Background(), []byte(`{"n":2}`))
	if err != nil {
		t.Fatalf("第二次 Append 失败: %v", err)
	}

	if first.File != "capture-20261017.jsonl" {
		t.Fatalf("第一段文件名=%q", first.File)
	}
	if second.File != "capture-20261017-02.jsonl" {
		t.Fatalf("第二段文件名=%q", second.File)
	}
	for _, name := range []string{first.File, second.File} {
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", name, err)
		}
		if strings.Count(string(content), "\n") != 1 {
			t.Fatalf("%s 应恰好一行：%q", name, content)
		}
	}
}

func TestAppendRejectsEmpty(t *testing.T) {
	dir := t.TempDir()
	store := newTestStore(dir, Options{})
	if _, err := store.Append(context.Background(), []byte("  \r\n\t ")); !errors.Is(err, ErrEmptyEntry) {
		t.Fatalf("空内容应返回 ErrEmptyEntry，实际: %v", err)
	}
}

func TestAppendRejectsTooLarge(t *testing.T) {
	dir := t.TempDir()
	store := newTestStore(dir, Options{MaxEntryBytes: 8})
	if _, err := store.Append(context.Background(), []byte(`{"abcdef":1}`)); !errors.Is(err, ErrEntryTooLarge) {
		t.Fatalf("超限应返回 ErrEntryTooLarge，实际: %v", err)
	}
}

func TestAppendRejectsUnavailableStore(t *testing.T) {
	if _, err := NewStore("").Append(context.Background(), []byte(`{}`)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("空目录应返回 ErrUnavailable，实际: %v", err)
	}
	var nilStore *Store
	if _, err := nilStore.Append(context.Background(), []byte(`{}`)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("nil Store 应返回 ErrUnavailable，实际: %v", err)
	}
}

func TestAppendRespectsCanceledContext(t *testing.T) {
	dir := t.TempDir()
	store := newTestStore(dir, Options{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := store.Append(ctx, []byte(`{}`)); !errors.Is(err, context.Canceled) {
		t.Fatalf("已取消的 context 应返回 context.Canceled，实际: %v", err)
	}
}

func TestAppendPrunesExpiredFiles(t *testing.T) {
	dir := t.TempDir()
	stale := filepath.Join(dir, "capture-20200101.jsonl")
	if err := os.WriteFile(stale, []byte("{\"old\":1}\n"), 0o600); err != nil {
		t.Fatalf("准备旧文件失败: %v", err)
	}
	store := newTestStore(dir, Options{})

	if _, err := store.Append(context.Background(), []byte(`{"n":1}`)); err != nil {
		t.Fatalf("Append 失败: %v", err)
	}
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("超过保留期的文件应被删除，实际 err=%v", err)
	}
}

func TestAppendKeepsNewestWhenOverFileCount(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"capture-20261013.jsonl", "capture-20261014.jsonl", "capture-20261015.jsonl"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("{}\n"), 0o600); err != nil {
			t.Fatalf("准备文件 %s 失败: %v", name, err)
		}
	}
	store := newTestStore(dir, Options{MaxFiles: 2, MaxAgeDays: 3650})

	result, err := store.Append(context.Background(), []byte(`{"n":1}`))
	if err != nil {
		t.Fatalf("Append 失败: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("读取目录失败: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("目录应只剩 2 个文件，实际 %d", len(entries))
	}
	names := map[string]bool{}
	for _, entry := range entries {
		names[entry.Name()] = true
	}
	if !names[result.File] {
		t.Fatalf("最新文件应被保留：%v", names)
	}
	if names["capture-20261013.jsonl"] || names["capture-20261014.jsonl"] {
		t.Fatalf("最旧的文件应被删除：%v", names)
	}
}

func TestAppendIsConcurrencySafe(t *testing.T) {
	dir := t.TempDir()
	store := newTestStore(dir, Options{MaxEntryBytes: 64})

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := store.Append(context.Background(), []byte(`{"n":1}`)); err != nil {
				t.Errorf("并发 Append 失败: %v", err)
			}
		}()
	}
	wg.Wait()

	content, err := os.ReadFile(filepath.Join(dir, "capture-20261017.jsonl"))
	if err != nil {
		t.Fatalf("读取落盘文件失败: %v", err)
	}
	if lines := strings.Count(string(content), "\n"); lines != 8 {
		t.Fatalf("应有 8 行，实际 %d 行：%q", lines, content)
	}
}

func TestDirReturnsConfiguredDirectory(t *testing.T) {
	if got := NewStore(`  C:\temp\liudi-debug  `).Dir(); got != `C:\temp\liudi-debug` {
		t.Fatalf("Dir()=%q", got)
	}
	if got := (*Store)(nil).Dir(); got != "" {
		t.Fatalf("nil Store 的 Dir() 应为空串，实际 %q", got)
	}
}
