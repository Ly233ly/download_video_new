package diagnostics

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Ly233ly/download_video_new/internal/debug"
	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// 本文件采集 F / G / H / J / K 五组：数据库与存储、计划与任务、错误码分布、
// 缓存与磁盘、调试采集。
//
// 一条贯穿规则：这里的所有查询都**只读**，且失败只让**本组**降级为一句可读说明，
// 不让整份导出失败——排错时最怕"因为一个统计读不出来，什么也导不出来"。

// 设置键的字面量。权威定义在 internal/service 的未导出常量（SettingTheme /
// settingOutputDir / settingCacheRetentionDays）；本包不能 import service（[12 §1.3]
// 禁止循环依赖），所以这里重复三个字面量。这是已知接缝，见报告。
const (
	settingTheme          = "theme"
	settingOutputDir      = "output_dir"
	settingCacheRetention = "cache_retention_days"
)

// 各组的硬上限（[09 §3.5]、[12 §4.6.4]）。
const (
	// maxTerminalPlans 是终态计划明细的条数上限（[09 §3.5] 的 G 组：200）。
	maxTerminalPlans = 200
	// maxErrorCodes 是错误码 Top N（[09 §3.5] 的 H 组：20）。
	maxErrorCodes = 20
	// maxCacheScanEntries 是单次目录统计的条目刹车（与 [internal/service] 的
	// 同名上限同口径：正常缓存是"几十个计划目录"，几十万条目说明目录被塞满了）。
	maxCacheScanEntries = 200_000
)

// rfc3339FromUnix 把库里 REAL 类型的 Unix 秒转成 RFC 3339（UTC）。
// 0/负数表示"没有这个时间"，返回空串而不是 1970（[03 §2.1]：不用零值冒充）。
func rfc3339FromUnix(seconds float64) string {
	if seconds <= 0 {
		return ""
	}
	sec := int64(seconds)
	nsec := int64((seconds - float64(sec)) * float64(time.Second))
	return time.Unix(sec, nsec).UTC().Format(time.RFC3339)
}

// appendNote 把一句说明拼进已有的 note（用「；」分隔），保证多处分级信息都留得下。
func appendNote(current, extra string) string {
	if extra == "" {
		return current
	}
	if current == "" {
		return extra
	}
	return current + "；" + extra
}

// storage 采集 F 组：schema 版本、user_version、外键开关、库大小、各表行数。
//
// 库路径只用于 os.Stat，**不进导出**（[09 §3.5] 的 F 组「不导库路径」）。
func (s *session) storage() StorageInfo {
	info := StorageInfo{
		SchemaVersion: store.SchemaVersion,
		Tables:        []TableCount{},
	}
	db := s.opts.Store
	if db == nil {
		info.Note = "未接入：装配层未注入数据库"
		return info
	}
	info.Available = true

	var userVersion int
	if err := db.SQL().QueryRowContext(s.ctx, "PRAGMA user_version").Scan(&userVersion); err != nil {
		info.Note = appendNote(info.Note, s.san.text("读取 user_version 失败: "+err.Error()))
	} else {
		info.UserVersion = &userVersion
	}

	if on, err := db.ForeignKeysEnabled(s.ctx); err != nil {
		info.Note = appendNote(info.Note, s.san.text("读取外键开关失败: "+err.Error()))
	} else {
		info.ForeignKeys = &on
	}

	if stat, err := os.Stat(db.Path()); err != nil {
		info.Note = appendNote(info.Note, s.san.text("读取库文件大小失败: "+err.Error()))
	} else {
		size := stat.Size()
		info.DatabaseBytes = &size
	}

	names, err := db.TableNames(s.ctx)
	if err != nil {
		info.Note = appendNote(info.Note, s.san.text("读取表清单失败: "+err.Error()))
		return info
	}
	for _, name := range names {
		var rows int
		// 表名来自 sqlite_master，不是用户输入；仍然按 SQL 标识符规则转义。
		query := "SELECT COUNT(*) FROM \"" + strings.ReplaceAll(name, "\"", "\"\"") + "\""
		if err := db.SQL().QueryRowContext(s.ctx, query).Scan(&rows); err != nil {
			info.Note = appendNote(info.Note, s.san.text("统计表行数失败: "+err.Error()))
			continue
		}
		info.Tables = append(info.Tables, TableCount{Name: name, Rows: rows})
	}
	return info
}

// plans 采集 G 组：五状态计数、终态明细（≤200）、Eagle 导入状态分布。
//
// 终态明细**逐字段挑选**（[12 §4.6.5]）：source_url、output_name、final_path、
// preview_path、error_message 一律不进投影——它们分别属于"不得进导出"与
// "可能夹带路径/URL"的两类。
func (s *session) plans() PlansInfo {
	info := PlansInfo{Available: true, Terminal: []TerminalPlan{}}
	db := s.opts.Store
	if db == nil {
		info.Available = false
		info.Note = "未接入：装配层未注入数据库"
		info.EagleImportNote = "未接入：装配层未注入数据库"
		return info
	}

	counts := PlanCounts{}
	statuses := []struct {
		value string
		field *int
	}{
		{store.PlanStatusQueued, &counts.Queued},
		{store.PlanStatusRunning, &counts.Running},
		{store.PlanStatusCompleted, &counts.Completed},
		{store.PlanStatusFailed, &counts.Failed},
		{store.PlanStatusCanceled, &counts.Canceled},
	}
	for _, item := range statuses {
		n, err := db.CountPlans(s.ctx, []string{item.value})
		if err != nil {
			info.Note = appendNote(info.Note, s.san.text("统计计划数量失败: "+err.Error()))
			continue
		}
		*item.field = n
	}
	if total, err := db.CountPlans(s.ctx, nil); err != nil {
		info.Note = appendNote(info.Note, s.san.text("统计计划总数失败: "+err.Error()))
	} else {
		counts.Total = total
	}
	info.Counts = &counts

	terminal, err := db.ListPlans(s.ctx, []string{
		store.PlanStatusCompleted, store.PlanStatusFailed, store.PlanStatusCanceled,
	}, 0, maxTerminalPlans)
	if err != nil {
		info.Note = appendNote(info.Note, s.san.text("读取终态计划失败: "+err.Error()))
	} else {
		for _, plan := range terminal {
			item := TerminalPlan{
				Status:          plan.Status,
				Phase:           plan.Phase,
				MediaKind:       plan.MediaKind,
				QualityLabel:    s.san.text(plan.QualityLabel),
				AttemptCount:    plan.AttemptCount,
				DownloadedBytes: plan.DownloadedBytes,
				TotalBytes:      plan.TotalBytes,
				ErrorCode:       s.san.text(plan.ErrorCode),
				CreatedAt:       rfc3339FromUnix(plan.CreatedAt),
				UpdatedAt:       rfc3339FromUnix(plan.UpdatedAt),
			}
			if plan.ResolvedKind != nil {
				resolved := s.san.text(*plan.ResolvedKind)
				item.ResolvedKind = &resolved
			}
			info.Terminal = append(info.Terminal, item)
		}
	}

	if distribution, err := s.jobStatusDistribution(); err != nil {
		info.EagleImportNote = s.san.text("读取导入任务分布失败: " + err.Error())
	} else {
		info.EagleImport = distribution
	}
	return info
}

// jobStatusDistribution 返回 jobs.status 的分布（Eagle 导入的六个状态）。
func (s *session) jobStatusDistribution() (map[string]int, error) {
	db := s.opts.Store
	rows, err := db.SQL().QueryContext(s.ctx, "SELECT status, COUNT(*) FROM jobs GROUP BY status")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[string]int)
	for rows.Next() {
		var status string
		var count int
		if err := rows.Scan(&status, &count); err != nil {
			return nil, err
		}
		out[s.san.text(status)] = count
	}
	return out, rows.Err()
}

// errors 采集 H 组：error_code 的 Top 20 + 计数 + 最近一次时间。
//
// 两张表各查一次再合并：plans.error_code 是下载失败，jobs.error_code 是导入失败，
// 同一个码可能在两边都出现（如 disk_full），合并后的计数才是真实分布。
func (s *session) errors() ErrorsInfo {
	info := ErrorsInfo{Available: true, Top: []ErrorEntry{}}
	db := s.opts.Store
	if db == nil {
		info.Available = false
		info.Note = "未接入：装配层未注入数据库"
		return info
	}

	merged := make(map[string]*ErrorEntry)
	queries := []string{
		"SELECT error_code, COUNT(*), MAX(updated_at) FROM plans " +
			"WHERE error_code IS NOT NULL AND TRIM(error_code) <> '' GROUP BY error_code",
		"SELECT error_code, COUNT(*), MAX(updated_at) FROM jobs " +
			"WHERE error_code IS NOT NULL AND TRIM(error_code) <> '' GROUP BY error_code",
	}
	for _, query := range queries {
		rows, err := db.SQL().QueryContext(s.ctx, query)
		if err != nil {
			info.Note = appendNote(info.Note, s.san.text("读取错误码分布失败: "+err.Error()))
			continue
		}
		for rows.Next() {
			var code string
			var count int
			var last float64
			if err := rows.Scan(&code, &count, &last); err != nil {
				info.Note = appendNote(info.Note, s.san.text("读取错误码分布失败: "+err.Error()))
				break
			}
			key := s.san.text(code)
			entry, ok := merged[key]
			if !ok {
				entry = &ErrorEntry{Code: key, LastAt: rfc3339FromUnix(last)}
				merged[key] = entry
			}
			entry.Count += count
			if at := rfc3339FromUnix(last); at > entry.LastAt {
				entry.LastAt = at
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			info.Note = appendNote(info.Note, s.san.text("读取错误码分布失败: "+err.Error()))
		}
	}

	for _, entry := range merged {
		info.Top = append(info.Top, *entry)
	}
	sort.Slice(info.Top, func(i, j int) bool {
		if info.Top[i].Count != info.Top[j].Count {
			return info.Top[i].Count > info.Top[j].Count
		}
		return info.Top[i].Code < info.Top[j].Code
	})
	if len(info.Top) > maxErrorCodes {
		info.Top = info.Top[:maxErrorCodes]
	}
	return info
}

// cache 采集 J 组：临时 / 预览 / 调试素材 / 日志四组的字节与文件数、保留期、磁盘剩余。
func (s *session) cache() CacheInfo {
	info := CacheInfo{}

	root := ""
	if value, ok := s.settingString(settingOutputDir); ok {
		root = value
	}
	outputRoot := ""
	if resolved, err := platform.ResolveOutputDirs(root); err == nil {
		outputRoot = resolved.Root
		info.Temp = dirStats(resolved.Temp)
		info.Preview = dirStats(resolved.Preview)
	} else {
		info.Note = appendNote(info.Note, s.san.text("解析输出目录失败: "+err.Error()))
	}
	info.DebugMaterials = dirStats(s.dirs.debug)
	info.Logs = dirStats(s.dirs.log)

	if days, ok := s.settingInt(settingCacheRetention); ok {
		info.RetentionDays = &days
	} else {
		info.RetentionNote = "未设置保留期（[03 §2.4] 默认 3 天、0 表示关闭自动清理）"
	}

	// 磁盘剩余按**输出所在卷**算：缓存与产物都落在那里，用户关心的就是"还剩多少能下载"。
	for _, candidate := range []string{outputRoot, s.dirs.data} {
		if candidate == "" {
			continue
		}
		free, err := diskFreeBytes(candidate)
		if err == nil {
			info.DiskFreeBytes = &free
			break
		}
	}
	if info.DiskFreeBytes == nil {
		info.Note = appendNote(info.Note, "磁盘剩余未接入：无法读取所在卷的可用空间")
	}
	return info
}

// dirStats 统计一个目录的直接与深层占用，**不跟随符号链接/junction**
// （跟进去统计等于把用户自己的目录算成程序缓存）。
func dirStats(root string) CacheGroup {
	group := CacheGroup{}
	if root == "" {
		group.Note = "目录未解析"
		return group
	}
	visited := 0
	walkErr := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			if group.Note == "" {
				group.Note = "部分子目录不可读"
			}
			if entry != nil && entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		visited++
		if visited > maxCacheScanEntries {
			group.Note = "统计达到条目上限，数字为下限"
			return filepath.SkipAll
		}
		if entry.IsDir() {
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		stat, statErr := entry.Info()
		if statErr != nil {
			return nil
		}
		group.Bytes += stat.Size()
		group.Files++
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, fs.ErrNotExist) && group.Note == "" {
		group.Note = "统计失败"
	}
	return group
}

// debugCapture 采集 K 组：只报文件数、字节与最新文件名。
//
// 原始 capture-*.jsonl 是**敏感文件**（[12 §4.3]：完整 URL / Cookie / 请求头），
// 绝不搬进导出，也不做 ZIP（[ADR-006] D5）。
func (s *session) debugCapture() DebugCaptureInfo {
	info := DebugCaptureInfo{}
	if s.dirs.debug == "" {
		info.Note = "未接入：无法定位调试采集目录"
		return info
	}
	entries, err := os.ReadDir(s.dirs.debug)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			info.Note = "调试采集目录不存在（未开启开发者调试）"
			return info
		}
		info.Note = s.san.text("读取调试采集目录失败: " + err.Error())
		return info
	}
	info.DirExists = true

	var latestMod int64
	var latestName string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !debug.IsCaptureFileName(name) {
			continue
		}
		stat, statErr := entry.Info()
		if statErr != nil {
			continue
		}
		info.Files++
		info.Bytes += stat.Size()
		if mod := stat.ModTime().UnixNano(); mod >= latestMod {
			latestMod = mod
			latestName = name
		}
	}
	if latestName != "" {
		safe := s.san.text(latestName)
		info.LatestFileName = &safe
	}
	return info
}

// settingString 读一个字符串设置。缺失、解码失败、无库都返回 ok=false，
// 由调用方记一句"未设置"，**不把零值当成事实**（[03 §2.4]）。
//
// 返回**原值**、不做脱敏：它也可能被当作路径使用（如 output_dir），脱敏会把
// 含敏感词的目录名（例如用户名里带 token）改写成 [已过滤] 而指向不存在的目录。
// 需要进导出的文本由调用方交给 sanitizer。
func (s *session) settingString(key string) (string, bool) {
	if s.opts.Store == nil {
		return "", false
	}
	raw, ok, err := s.opts.Store.GetSetting(s.ctx, key)
	if err != nil || !ok {
		return "", false
	}
	var value string
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return "", false
	}
	return value, true
}

// settingInt 读一个整数设置（[03 §2.4]：value 是按类型的 JSON 编码，整数是裸数字）。
func (s *session) settingInt(key string) (int, bool) {
	if s.opts.Store == nil {
		return 0, false
	}
	raw, ok, err := s.opts.Store.GetSetting(s.ctx, key)
	if err != nil || !ok {
		return 0, false
	}
	var value int
	if err := json.Unmarshal([]byte(raw), &value); err != nil {
		return 0, false
	}
	return value, true
}
