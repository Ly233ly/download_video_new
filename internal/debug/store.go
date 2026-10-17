// Package debug 是"开发者调试模式"的落盘端：把扩展上报的页面快照追加成 JSONL。
//
// 它刻意**不**复用 internal/logging：日志是运行期诊断（[12 §4]），而调试快照是
// 用户显式打开扩展开关后产生的页面结构素材（每行一条、按天切分、可整目录删除）。
// 分开的好处是清日志不会顺手删掉调试素材，反之亦然。
//
// 隐私边界（[12 §4.3] 的唯一显式例外、B-303、B-722）：调试模式是用户**显式开启**的
// 本地排障工具，快照按原值记录完整 URL（含签名 query）、请求头 / 响应头值、Cookie、
// Authorization、document.cookie、Web Storage 与页面 HTML——半脱敏的快照无法定位
// 签名、Cookie 或请求头相关的问题（[04 §2.7]）。落盘文件因此是**本地敏感文件**：
// 只允许本地排障、不要分享或提交，排障后建议清空 debug/。本包不解析、不改写内容，
// 只负责"有界地追加字节"，唯一防线是目录/文件权限 + 单条与单文件上限 + 保留期。
//
// 与 [12 §4.5] 的关系：日志的 10 MB / 5 份保留量只约束 logs/，本包按
// "单文件 8 MB、单天最多 9 个文件、保留 7 天、目录最多 12 个文件"独立约束，
// 保证调试目录永远有界且可一键删除。
package debug

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 默认上限。取值是"足够一次页面排错、又不至于让目录失控"的组合：
//
//   - 单条 1 MB：调试模式完整采集（请求/响应头、Cookie、HTML、localStorage、
//     性能条目），扩展侧裁剪到 960 KB 以内（UTF-8 字节），留出编码余量；
//   - 单文件 8 MB：约 8～64 条完整快照，够重现一次问题页面的多轮采集；
//   - 保留 7 天、目录最多 12 个文件：最坏约 96 MB，用户可直接删除整个 debug 目录。
//
// 注意：调试文件包含完整 Cookie / Authorization / 签名 URL，是**敏感文件**，
// 只允许本地排障使用，不要分享或提交（[04 §2.7]、[12 §4.3]）。
const (
	// DefaultMaxEntryBytes 是单条快照上限：1 MB。
	DefaultMaxEntryBytes = 1 << 20

	// DefaultMaxFileBytes 是单个 JSONL 文件的上限：8 MB。
	DefaultMaxFileBytes = 8 << 20

	// DefaultMaxAgeDays 是文件保留天数（按文件名里的日期算）。
	DefaultMaxAgeDays = 7

	// DefaultMaxFiles 是 debug 目录内 capture-*.jsonl 的文件数上限。
	DefaultMaxFiles = 12

	// maxFilesPerDay 是同一天因单文件上限而切分的段数上限。
	//
	// 正常情况一天一个文件；只有排障时反复采集才可能切分。给到 9 是为了让
	// 文件名形如 `capture-20261017-02.jsonl` 塞得下两位序号，且不会无限增长。
	maxFilesPerDay = 9
)

const (
	entryFilePrefix = "capture-"
	entryFileExt    = ".jsonl"
)

// 本包的哨兵错误：handler 按它们映射 HTTP 状态，**不靠错误文本判断**
// （[12 §3.3] 的 E5）。
var (
	// ErrUnavailable 表示没有可写目录（装配失败或平台路径取不到）。
	ErrUnavailable = errors.New("调试采集目录不可用")

	// ErrEmptyEntry 表示请求体（去掉空白后）为空。
	ErrEmptyEntry = errors.New("调试采集内容为空")

	// ErrEntryTooLarge 表示单条快照超过上限。
	ErrEntryTooLarge = errors.New("调试采集内容过大")
)

// Result 是一次成功追加的结果。
//
// File 只返回**文件名**（`capture-20261017.jsonl`），不返回绝对路径：
// 响应会进入扩展与用户视野，而绝对路径属于本地排错细节（[12 §4.3] 的边界；
// 路径只允许进本地日志）。需要看文件时按 [09] 的"打开数据目录"去 debug/ 下找。
type Result struct {
	File  string
	Bytes int64
}

// Options 覆盖 Store 的默认上限（**仅供测试**；生产路径用 NewStore）。
type Options struct {
	MaxEntryBytes int64
	MaxFileBytes  int64
	MaxAgeDays    int
	MaxFiles      int
	// Now 覆盖时钟（测试用）。nil 表示 time.Now。
	Now func() time.Time
}

// Store 是调试目录的追加写入器：并发安全，同一进程内所有请求共用。
//
// 所有写入串行化（Mutex）：轮转与清理都需要"先看目录再决定写哪个文件"，
// 并发写入会让两条快照同时命中同一个满文件。调试采集本来就不是高频路径，
// 串行化的代价可以忽略。
type Store struct {
	dir           string
	maxEntryBytes int64
	maxFileBytes  int64
	maxAgeDays    int
	maxFiles      int
	now           func() time.Time
	mu            sync.Mutex
}

// NewStore 用默认上限构造 Store；dir 为空时所有写入返回 ErrUnavailable。
func NewStore(dir string) *Store {
	return NewStoreWithOptions(dir, Options{})
}

// NewStoreWithOptions 构造可定制上限的 Store（测试专用）。
func NewStoreWithOptions(dir string, opts Options) *Store {
	store := &Store{
		dir:           strings.TrimSpace(dir),
		maxEntryBytes: opts.MaxEntryBytes,
		maxFileBytes:  opts.MaxFileBytes,
		maxAgeDays:    opts.MaxAgeDays,
		maxFiles:      opts.MaxFiles,
		now:           opts.Now,
	}
	if store.maxEntryBytes <= 0 {
		store.maxEntryBytes = DefaultMaxEntryBytes
	}
	if store.maxFileBytes <= 0 {
		store.maxFileBytes = DefaultMaxFileBytes
	}
	if store.maxAgeDays <= 0 {
		store.maxAgeDays = DefaultMaxAgeDays
	}
	if store.maxFiles <= 0 {
		store.maxFiles = DefaultMaxFiles
	}
	if store.now == nil {
		store.now = time.Now
	}
	return store
}

// Dir 返回落盘目录（可能为空串，表示不可用）。
func (s *Store) Dir() string {
	if s == nil {
		return ""
	}
	return s.dir
}

// Append 把一条**已经是单行 JSON** 的快照追加到当天文件，必要时按大小切分并清理旧文件。
//
// 入参不做 JSON 校验——那是 HTTP 层（internal/api）的边界职责：Store 只保证
// "一行一条、不带换行、大小有界"。这样 Store 的测试不需要造合法业务 JSON，
// 将来快照结构演进也不必改这里。
func (s *Store) Append(ctx context.Context, entry []byte) (Result, error) {
	if s == nil || s.dir == "" {
		return Result{}, ErrUnavailable
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
	}

	payload := bytes.TrimSpace(entry)
	if len(payload) == 0 {
		return Result{}, ErrEmptyEntry
	}
	if int64(len(payload)) > s.maxEntryBytes {
		return Result{}, ErrEntryTooLarge
	}
	line := make([]byte, 0, len(payload)+1)
	line = append(line, payload...)
	line = append(line, '\n')

	s.mu.Lock()
	defer s.mu.Unlock()

	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return Result{}, fmt.Errorf("创建调试目录失败: %w", err)
	}

	now := s.now()
	day := now.Format("20060102")
	path, err := s.chooseFile(day, int64(len(line)))
	if err != nil {
		return Result{}, err
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return Result{}, fmt.Errorf("打开调试文件失败: %w", err)
	}
	written, writeErr := file.Write(line)
	closeErr := file.Close()
	if writeErr != nil {
		return Result{}, fmt.Errorf("写入调试文件失败: %w", writeErr)
	}
	if closeErr != nil {
		return Result{}, fmt.Errorf("关闭调试文件失败: %w", closeErr)
	}

	s.prune(now)

	return Result{File: filepath.Base(path), Bytes: int64(written)}, nil
}

// chooseFile 在当天的文件里选一个"写了这条之后仍不超上限"的文件。
//
// 顺序：`capture-YYYYMMDD.jsonl`、`capture-YYYYMMDD-02.jsonl`、`-03`……
// 不存在的文件直接新建；都满了就继续写最后一段（宁可超出上限也不丢当前这条，
// 因为已经走到这里说明用户正需要这次采集）。
func (s *Store) chooseFile(day string, entryBytes int64) (string, error) {
	for seq := 1; seq <= maxFilesPerDay; seq++ {
		path := filepath.Join(s.dir, s.fileName(day, seq))
		info, err := os.Stat(path)
		if errors.Is(err, os.ErrNotExist) {
			return path, nil
		}
		if err != nil {
			return "", fmt.Errorf("读取调试文件状态失败: %w", err)
		}
		if info.Size() == 0 || info.Size()+entryBytes <= s.maxFileBytes {
			return path, nil
		}
	}
	return filepath.Join(s.dir, s.fileName(day, maxFilesPerDay)), nil
}

// fileName 生成第 seq 段的文件名（seq 从 1 开始）。
func (s *Store) fileName(day string, seq int) string {
	if seq <= 1 {
		return entryFilePrefix + day + entryFileExt
	}
	return fmt.Sprintf("%s%s-%02d%s", entryFilePrefix, day, seq, entryFileExt)
}

// captureFileName 解析本包自己生成的文件名，供清理逻辑取日期与段号。
var captureFileName = regexp.MustCompile(`^capture-(\d{8})(?:-(\d{2}))?\.jsonl$`)

// IsCaptureFileName 判断文件名是否本包生成的采集文件（`capture-YYYYMMDD[-NN].jsonl`）。
//
// 供缓存统计/清理（internal/service/cache.go）判断"哪些文件归调试采集所有"：
// 别的名字的文件不统计、不删除（归属证明，[12 §9] 设计原则 2）。
func IsCaptureFileName(name string) bool {
	return captureFileName.MatchString(name)
}

// captureFile 是清理时用到的文件信息。
type captureFile struct {
	name string
	date time.Time
	seq  int
}

// prune 删除超过保留期的文件，并把目录内的文件数收敛到 maxFiles。
//
// 判据用**文件名里的日期**而不是 mtime：文件被复制、同步工具碰过之后 mtime 不可信，
// 而文件名是本包自己生成的、格式固定。删除失败只忽略——清理是尽力而为，
// 不能因为它让一次本来成功的采集报错（[12 §3.3] 的 E1 针对的是"吞掉真实失败"，
// 清理失败有日志兜底，见 internal/api 的写失败日志）。
func (s *Store) prune(now time.Time) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}

	files := make([]captureFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		match := captureFileName.FindStringSubmatch(entry.Name())
		if match == nil {
			continue
		}
		date, err := time.ParseInLocation("20060102", match[1], time.Local)
		if err != nil {
			continue
		}
		seq := 1
		if match[2] != "" {
			if parsed, err := strconv.Atoi(match[2]); err == nil {
				seq = parsed
			}
		}
		files = append(files, captureFile{name: entry.Name(), date: date, seq: seq})
	}

	cutoff := now.AddDate(0, 0, -s.maxAgeDays)
	kept := files[:0]
	for _, file := range files {
		if file.date.Before(cutoff) {
			_ = os.Remove(filepath.Join(s.dir, file.name))
			continue
		}
		kept = append(kept, file)
	}

	if len(kept) <= s.maxFiles {
		return
	}
	sort.Slice(kept, func(i, j int) bool {
		if kept[i].date.Equal(kept[j].date) {
			return kept[i].seq < kept[j].seq
		}
		return kept[i].date.Before(kept[j].date)
	})
	for _, file := range kept[:len(kept)-s.maxFiles] {
		_ = os.Remove(filepath.Join(s.dir, file.name))
	}
}
