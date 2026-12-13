package diagnostics

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/logging"
)

// 日志尾部的范围（[09 §3.5]、[12 §4.6.3]）：当前文件 500 行 + 最近 1 个备份 500 行。
const (
	logTailLines   = 500
	logBackupLimit = 1
)

// isLogBackup 判定轮转备份：lumberjack 的命名是 liudi-<时间戳>.log
// （当前活动文件见 [logging.ActiveLogFileName]）。
func isLogBackup(name string) bool {
	if name == logging.ActiveLogFileName {
		return false
	}
	if strings.HasSuffix(name, ".tmp") {
		return false
	}
	return strings.HasPrefix(name, "liudi") && strings.HasSuffix(name, ".log")
}

// tailOfFile 返回文件最后 limit 行的原文（保留时它们仍是原始行），以及这些行在
// 文件里的**绝对行号**起点与文件总行数。
//
// 日志由 [12 §4.5] 按大小轮转为 10 MB，整读是可控的：导出是用户手动触发的
// 单飞操作，读两份 10 MB 文件的代价远小于"按字节反读、行号对不齐"的复杂度。
func tailOfFile(path string, limit int) (lines []string, firstLine, total int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, 0, err
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil, 0, 0, nil
	}
	all := strings.Split(text, "\n")
	total = len(all)
	start := 0
	if total > limit && limit > 0 {
		start = total - limit
	}
	return all[start:], start + 1, total, nil
}

// logs 采集 I 组：当前日志字节、备份数、尾部（逐行脱敏后）。
func (s *session) logs() LogsInfo {
	info := LogsInfo{
		Available: true,
		Tail:      []LogLine{},
	}
	if s.dirs.log == "" {
		info.Available = false
		info.Note = "未接入：无法定位日志目录"
		return info
	}

	entries, err := os.ReadDir(s.dirs.log)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			info.Note = "日志目录不存在（本次运行可能未启用文件日志）"
			return info
		}
		info.Available = false
		info.Note = s.san.text("读取日志目录失败: " + err.Error())
		return info
	}

	type backup struct {
		name    string
		modTime int64
	}
	backups := make([]backup, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if name == logging.ActiveLogFileName {
			if fi, statErr := entry.Info(); statErr == nil {
				size := fi.Size()
				info.ActiveBytes = &size
			}
			continue
		}
		if !isLogBackup(name) {
			continue
		}
		item := backup{name: name}
		if fi, statErr := entry.Info(); statErr == nil {
			item.modTime = fi.ModTime().UnixNano()
		}
		backups = append(backups, item)
	}
	info.BackupCount = len(backups)

	// 当前文件在前、最近一个备份在后：尾部按「越新越靠后」聚合，和日志本身的
	// 时间顺序一致，读的人不必在脑内换序。
	sources := make([]string, 0, 1+logBackupLimit)
	if info.ActiveBytes != nil {
		sources = append(sources, logging.ActiveLogFileName)
	}
	sort.SliceStable(backups, func(i, j int) bool { return backups[i].modTime > backups[j].modTime })
	if len(backups) > logBackupLimit {
		backups = backups[:logBackupLimit]
	}
	for _, item := range backups {
		sources = append(sources, item.name)
	}

	for _, name := range sources {
		path := filepath.Join(s.dirs.log, name)
		lines, firstLine, _, readErr := tailOfFile(path, logTailLines)
		if readErr != nil {
			info.Note = s.san.text("读取日志尾部失败: " + readErr.Error())
			continue
		}
		source := "backup"
		if name == logging.ActiveLogFileName {
			source = "current"
		}
		for i, line := range lines {
			info.Tail = append(info.Tail, LogLine{
				Source: source,
				Line:   firstLine + i,
				Text:   s.san.line(line),
			})
		}
	}

	info.TailLines = len(info.Tail)
	return info
}
