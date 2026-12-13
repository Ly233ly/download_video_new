package diagnostics

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ly233ly/download_video_new/internal/logging"
)

func TestTailOfFile_KeepsLastLinesWithNumbers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "liudi.log")
	var builder strings.Builder
	for i := 1; i <= 600; i++ {
		fmt.Fprintf(&builder, "line %03d\n", i)
	}
	writeFile(t, path, builder.String())

	lines, first, total, err := tailOfFile(path, 500)
	if err != nil {
		t.Fatalf("tailOfFile 失败: %v", err)
	}
	if total != 600 {
		t.Fatalf("总行数 = %d，期望 600", total)
	}
	if len(lines) != 500 {
		t.Fatalf("尾部行数 = %d，期望 500", len(lines))
	}
	if first != 101 {
		t.Fatalf("首行行号 = %d，期望 101", first)
	}
	if lines[0] != "line 101" || lines[499] != "line 600" {
		t.Fatalf("尾部内容不对: 首 %q 末 %q", lines[0], lines[499])
	}
}

func TestLogs_ReadsCurrentAndNewestBackupOnly(t *testing.T) {
	f := newFixture(t)

	var current strings.Builder
	for i := 1; i <= 600; i++ {
		fmt.Fprintf(&current, "cur-%03d\n", i)
	}
	writeFile(t, filepath.Join(f.log, logging.ActiveLogFileName), current.String())

	// 两个备份：只有最近的那个进尾部（[09 §3.5]：最近 1 个备份）。
	oldPath := filepath.Join(f.log, "liudi-20261212-120000.000.log")
	writeFile(t, oldPath, "old-001\nold-002\n")
	oldTime := time.Date(2026, 12, 12, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(oldPath, oldTime, oldTime); err != nil {
		t.Fatalf("设置旧备份时间失败: %v", err)
	}

	var newest strings.Builder
	for i := 1; i <= 600; i++ {
		fmt.Fprintf(&newest, "bak-%03d\n", i)
	}
	newPath := filepath.Join(f.log, "liudi-20261213-120000.000.log")
	writeFile(t, newPath, newest.String())
	newTime := time.Date(2026, 12, 13, 12, 0, 0, 0, time.Local)
	if err := os.Chtimes(newPath, newTime, newTime); err != nil {
		t.Fatalf("设置新备份时间失败: %v", err)
	}

	info := f.session().logs()
	if info.BackupCount != 2 {
		t.Fatalf("备份数 = %d，期望 2", info.BackupCount)
	}
	if info.ActiveBytes == nil {
		t.Fatal("当前日志字节为空")
	}
	if info.TailLines != 1000 || len(info.Tail) != 1000 {
		t.Fatalf("尾部行数 = %d，期望 1000（500 + 500）", len(info.Tail))
	}
	if info.Tail[0].Source != "current" || info.Tail[0].Line != 101 {
		t.Fatalf("当前日志首行 = %+v，期望 current/101", info.Tail[0])
	}
	last := info.Tail[len(info.Tail)-1]
	if last.Source != "backup" || last.Line != 600 || last.Text != "bak-600" {
		t.Fatalf("备份末行 = %+v，期望 backup/600/bak-600", last)
	}
	for _, item := range info.Tail {
		if strings.Contains(item.Text, "old-") {
			t.Fatalf("更早的备份不该进尾部: %+v", item)
		}
	}
}
