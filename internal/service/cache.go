package service

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Ly233ly/download_video_new/internal/debug"
	"github.com/Ly233ly/download_video_new/internal/logging"
	"github.com/Ly233ly/download_video_new/internal/platform"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// 缓存管理（[05 §11]、[09 §3.4]、B-405）。
//
// 本文件管三样东西，都是**由程序自己创建**的：
//
//   - `临时\<plan_id>\`：下载过程中的分段与合并中间文件；
//   - `预览\<plan_id>.jpg`：任务列表缩略图（删掉后回写 `preview_path = NULL`）；
//   - `debug\capture-*.jsonl`：开发者调试模式的采集快照（[04 §2.7]；用户显式开启
//     调试模式后由扩展写入，位于数据目录而不是输出目录）。
//
// 第四样**只统计、不清理**：`logs\liudi*.log`（当前活动日志与轮转文件）。依据是
// [12 §4.5] 的 Z4 决定——日志由"单文件 10 MB × 保留 5 个轮转文件"（总量上限约
// 60 MB）**按大小**控制，全篇没有按时间的日志规则，[03 §2.4] 的
// `cache_retention_days` 作用域只覆盖缓存目录。因此 `CacheStatus` 会报出日志的
// 全部占用（含正在写的 `liudi.log`，[09 §3.4] 的"缓存统计"含日志），但清理动作
// 一根手指都不碰它：删掉轮转日志只会让排错可用的历史变短。
//
// 三条硬约束贯穿全文件：
//
//  1. **绝不进入 `已完成`**（B-405，[12 §9]）。本文件里根本没有引用
//     `dirs.Completed` —— 这是最可靠的守法方式：不是"记得别删"，而是"根本没有那个路径"。
//  2. **删之前必须证明归属**（设计原则 2）：只处理缓存根目录的**直接子项**，
//     名字必须是合法路径段，删目录前再用 `Lstat` 确认它仍是普通目录而不是链接。
//     调试采集目录额外只认 `capture-*.jsonl` 这个形状（[debug.IsCaptureFileName]）。
//     符号链接、junction 一律不跟随、不统计、不删除 —— 一个指向用户文档目录的链接，
//     跟进去删就是"删了用户自己的文件"。
//  3. **活动计划不动**（旧版 `ACTIVE_CACHE_STATUSES` 的等价物）：`queued`/`running`
//     计划的临时目录与预览都跳过并计数，留给计划自己收尾。调试采集与计划无关，不做这层判断。
const (
	// CacheClearModeManual 是手动清理：不管保留期，清掉全部程序缓存（除活动计划）。
	CacheClearModeManual = "manual"
	// CacheClearModeAuto 是按保留期清理。
	CacheClearModeAuto = "auto"
)

const (
	// defaultCacheAutoCleanInterval 是自动清理的检查间隔。
	//
	// 取 1 小时：保留期以"天"为单位，检查再密也没有意义，只会白白扫目录；
	// 又不能让用户把保留期从 30 改成 1 之后等一整天 —— 一次设置保存后
	// 界面上的"清理缓存"按钮可以立刻手动清一次（[09 §3.4] 的手动清理）。
	defaultCacheAutoCleanInterval = time.Hour

	// cacheAutoCleanFirstDelay 是启动后第一次自动清理的延迟。
	//
	// 刻意**不**在启动瞬间扫：那时计划列表刚读出来、界面还在首帧，
	// 磁盘遍历会把冷启动的 p50（`PF-A4`）推上去。等一分钟，各种启动动作都做完了。
	cacheAutoCleanFirstDelay = time.Minute

	// maxCacheScanEntries 是单次统计/清理允许遍历的最大条目数。
	//
	// 这是个**刹车**，不是限制：正常缓存目录是"几十个计划目录 × 每目录几个文件"，
	// 几万个条目说明这里已经被别的东西塞满了（用户手工放进去的大树、或某个 bug
	// 把文件名打成了循环）。发现这种情况就停下并如实报错，而不是把内存和磁盘
	// 拖进无底洞（[12 §9 C1]：一切等待都要有上界）。
	maxCacheScanEntries = 200_000

	// maxActivePlanScan 是活动计划扫描的分页上限。
	//
	// 活动计划数正常情况下就是个位数；这个上限保证"数据库里有几十万条排队计划"
	// 时清理动作也不会跑成一趟全表扫描。
	maxActivePlanScan = 10_000
)

// CacheStats 是缓存目录的统计结果（不进 JSON，供界面与测试使用）。
type CacheStats struct {
	TempBytes    int64 `json:"tempBytes"`
	TempPlans    int   `json:"tempPlans"`
	PreviewBytes int64 `json:"previewBytes"`
	PreviewFiles int   `json:"previewFiles"`
	DebugBytes   int64 `json:"debugBytes"`
	DebugFiles   int   `json:"debugFiles"`
	LogBytes     int64 `json:"logBytes"`
	LogFiles     int   `json:"logFiles"`
}

// CacheStatus 是 [04 §3.3] 里 `CacheStatus` 的对外投影。
//
// 字段名与前端 `CacheStatus` 逐字对应；`retentionDays` 一并给出，
// 界面才能在同一屏里说清"当前保留期是多少、0 表示不自动清理"（[09 §3.4]）。
type CacheStatus struct {
	TempBytes     int64 `json:"tempBytes"`
	TempPlans     int   `json:"tempPlans"`
	PreviewBytes  int64 `json:"previewBytes"`
	PreviewFiles  int   `json:"previewFiles"`
	DebugBytes    int64 `json:"debugBytes"`
	DebugFiles    int   `json:"debugFiles"`
	LogBytes      int64 `json:"logBytes"`
	LogFiles      int   `json:"logFiles"`
	RetentionDays int   `json:"retentionDays"`
}

// CacheClearResult 是一次清理的结果（[04 §3.3]）。
//
// 五个字段都是**如实上报**：清不掉的东西不会被算进 `freedBytes`，
// 活动计划被跳过的数量单独给出来 —— 用户看到"释放了 0 字节"时，
// 应该能从 `skippedActive`/`failed` 看出到底是"没有可清的"还是"清不掉"。
type CacheClearResult struct {
	Mode          string `json:"mode"`
	FreedBytes    int64  `json:"freedBytes"`
	RemovedFiles  int    `json:"removedFiles"`
	SkippedActive int    `json:"skippedActive"`
	Failed        int    `json:"failed"`
}

// CacheStatus 返回全部缓存的占用与当前保留期。
func (s *Service) CacheStatus(ctx context.Context) (CacheStatus, error) {
	stats, err := s.CacheStats(ctx)
	if err != nil {
		return CacheStatus{}, err
	}
	retention, err := s.cacheRetentionDays(ctx)
	if err != nil {
		return CacheStatus{}, err
	}
	return CacheStatus{
		TempBytes:     stats.TempBytes,
		TempPlans:     stats.TempPlans,
		PreviewBytes:  stats.PreviewBytes,
		PreviewFiles:  stats.PreviewFiles,
		DebugBytes:    stats.DebugBytes,
		DebugFiles:    stats.DebugFiles,
		LogBytes:      stats.LogBytes,
		LogFiles:      stats.LogFiles,
		RetentionDays: retention,
	}, nil
}

// CacheStats 统计四类缓存（导出是为了让测试能直接断言数字）。
//
// 统计口径与清理口径**必须一致**（同一对 `listCacheNodes`/`isLogFile`），
// 否则界面会出现"显示 12 MB，清理释放 0 字节"这种自相矛盾的画面。
func (s *Service) CacheStats(ctx context.Context) (CacheStats, error) {
	dirs, err := s.outputDirs(ctx)
	if err != nil {
		return CacheStats{}, err
	}

	var stats CacheStats

	tempNodes, _, err := listCacheNodes(ctx, dirs.Temp)
	if err != nil {
		return CacheStats{}, cacheScanError(err)
	}
	for _, node := range tempNodes {
		// 临时目录下程序只创建"计划临时目录"；直接的散文件不是我们的东西，不统计。
		if !node.dir {
			continue
		}
		stats.TempPlans++
		stats.TempBytes += node.bytes
	}

	previewNodes, _, err := listCacheNodes(ctx, dirs.Preview)
	if err != nil {
		return CacheStats{}, cacheScanError(err)
	}
	for _, node := range previewNodes {
		if node.dir {
			continue
		}
		stats.PreviewFiles++
		stats.PreviewBytes += node.bytes
	}

	// 开发者调试采集：位置在数据目录（platform.DebugCaptureDir）而不是输出目录；
	// 只认程序自己的 `capture-*.jsonl`（[debug.IsCaptureFileName]）。
	debugDir, err := platform.DebugCaptureDir()
	if err != nil {
		return CacheStats{}, cacheScanError(err)
	}
	debugNodes, _, err := listCacheNodes(ctx, debugDir)
	if err != nil {
		return CacheStats{}, cacheScanError(err)
	}
	for _, node := range debugNodes {
		if node.dir || !debug.IsCaptureFileName(node.name) {
			continue
		}
		stats.DebugFiles++
		stats.DebugBytes += node.bytes
	}

	logBytes, logFiles, err := logUsage(ctx)
	if err != nil {
		return CacheStats{}, cacheScanError(err)
	}
	stats.LogBytes, stats.LogFiles = logBytes, logFiles

	return stats, nil
}

// CacheClear 清理缓存：`manual` 清掉全部可清缓存，`auto` 只清超过保留期的部分。
//
// **作用域只有 `临时` 与 `预览`**（[05 §11] 的"由程序管理"+ B-405）：
// `已完成` 一根手指都不碰，旧日志按 [12 §4.5] 的按大小轮转管理、同样不碰。
//
// 保留期为 0 时 `auto` **什么也不做**（[09 §3.4]：0 关闭自动清理，但不影响手动清理）——
// 这里直接返回空结果，连目录都不扫。
func (s *Service) CacheClear(ctx context.Context, mode string) (CacheClearResult, error) {
	result := CacheClearResult{Mode: mode}
	switch mode {
	case CacheClearModeManual, CacheClearModeAuto:
	default:
		return CacheClearResult{}, newError(CodeInvalidSetting, errors.New("清理模式只能是 manual 或 auto"))
	}

	retention, err := s.cacheRetentionDays(ctx)
	if err != nil {
		return CacheClearResult{}, err
	}
	if mode == CacheClearModeAuto && retention <= 0 {
		return result, nil
	}

	dirs, err := s.outputDirs(ctx)
	if err != nil {
		return CacheClearResult{}, err
	}
	active, err := s.activeCachePlanIDs(ctx)
	if err != nil {
		return CacheClearResult{}, err
	}

	// 保留期判定用"最后修改时间"：下载中的临时文件时间戳是新的，
	// 就算计划卡在 running 也不会被误清（活动计划另有一道状态判断）。
	var cutoff time.Time
	if mode == CacheClearModeAuto {
		cutoff = s.clock().AddDate(0, 0, -retention)
	}
	expired := func(modTime time.Time) bool {
		return cutoff.IsZero() || modTime.Before(cutoff)
	}

	result.Failed += s.clearTemp(ctx, dirs.Temp, active, expired, &result)
	result.Failed += s.clearPreview(ctx, dirs.Preview, active, expired, &result)
	result.Failed += s.clearDebug(ctx, expired, &result)
	// 旧日志**不在这里**：见文件头的 Z4 说明（按大小轮转，不按时间清）。
	return result, nil
}

// clearTemp 清理 `临时` 下的计划目录，返回"没处理成功"的条目数。
func (s *Service) clearTemp(ctx context.Context, root string, active map[string]struct{}, expired func(time.Time) bool, result *CacheClearResult) int {
	nodes, failed, err := listCacheNodes(ctx, root)
	if err != nil {
		slog.Warn("扫描临时缓存失败", "err", err)
		return failed + 1
	}
	for _, node := range nodes {
		if ctx.Err() != nil {
			// 被取消（界面关掉了、程序在退出）：停在原地，已经删掉的数字照实返回。
			// 这时候再"报错"只会让界面把一次部分成功的清理显示成失败。
			break
		}
		if !node.dir {
			// 计划临时目录之外的东西不归我们管（设计原则 2），计入未处理数。
			failed++
			continue
		}
		if _, ok := active[node.name]; ok {
			result.SkippedActive++
			continue
		}
		if !expired(node.modTime) {
			continue
		}
		if err := removeCacheNode(node); err != nil {
			slog.Warn("清理临时目录失败", "name", node.name, "err", err)
			failed++
			continue
		}
		result.FreedBytes += node.bytes
		result.RemovedFiles += node.files
	}
	return failed
}

// clearPreview 清理 `预览` 下的缩略图，并在删掉后把数据库里的路径回写为 NULL。
func (s *Service) clearPreview(ctx context.Context, root string, active map[string]struct{}, expired func(time.Time) bool, result *CacheClearResult) int {
	nodes, failed, err := listCacheNodes(ctx, root)
	if err != nil {
		slog.Warn("扫描预览缓存失败", "err", err)
		return failed + 1
	}
	for _, node := range nodes {
		if ctx.Err() != nil {
			break
		}
		planID := previewPlanID(node.name)
		if node.dir || planID == "" {
			// 预览目录下只应有 `<plan_id>.jpg`；别的形状不认，也不删。
			failed++
			continue
		}
		if _, ok := active[planID]; ok {
			// 活动计划的缩略图正在被（重新）生成，删掉会让列表闪一下空白。
			result.SkippedActive++
			continue
		}
		if !expired(node.modTime) {
			continue
		}
		if err := removeCacheNode(node); err != nil {
			slog.Warn("清理预览图失败", "planId", planID, "err", err)
			failed++
			continue
		}
		result.FreedBytes += node.bytes
		result.RemovedFiles += node.files
		// 文件没了，记录里的路径必须跟着空掉（[05 §11]）。带路径匹配：
		// 如果这条计划的预览已经指向别处，说明有人重新生成过，那里不动。
		if err := s.store.ClearPlanPreview(ctx, planID, node.path); err != nil {
			// 只影响"界面上的旧图可能显示不出来"，不影响清理本身，如实记日志即可。
			slog.Warn("清空预览路径失败", "planId", planID, "err", err)
		}
	}
	return failed
}

// clearDebug 清理开发者调试采集（`debug\capture-*.jsonl`）。
//
// 调试采集与计划无关（不判断活动计划）；只认程序自己的 `capture-*.jsonl` 形状，
// 目录里的其他文件不统计、不删除（归属证明，[12 §9] 设计原则 2）。
// 手动模式删全部；按保留期模式只删修改时间早于 cutOff 的。
func (s *Service) clearDebug(ctx context.Context, expired func(time.Time) bool, result *CacheClearResult) int {
	root, err := platform.DebugCaptureDir()
	if err != nil {
		slog.Warn("定位调试采集目录失败", "err", err)
		return 1
	}
	nodes, failed, err := listCacheNodes(ctx, root)
	if err != nil {
		slog.Warn("扫描调试采集缓存失败", "err", err)
		return failed + 1
	}
	for _, node := range nodes {
		if ctx.Err() != nil {
			break
		}
		if node.dir || !debug.IsCaptureFileName(node.name) {
			// 调试目录下只应有 capture-*.jsonl；别的形状不认，也不删。
			continue
		}
		if !expired(node.modTime) {
			continue
		}
		if err := removeCacheNode(node); err != nil {
			slog.Warn("清理调试采集失败", "name", node.name, "err", err)
			failed++
			continue
		}
		result.FreedBytes += node.bytes
		result.RemovedFiles += node.files
	}
	return failed
}

// cacheRetentionDays 读保留期并夹到 [0, 365]。
//
// 夹取而不是报错：这是**读取**路径，库里可能留着旧版本写下的越界值，
// 界面读不出来比显示一个被夹过的值糟得多（与 `Settings` 同一条规则）。
func (s *Service) cacheRetentionDays(ctx context.Context) (int, error) {
	days, err := s.settingInt(ctx, settingCacheRetentionDays, defaultCacheRetentionDays)
	if err != nil {
		return 0, mapStoreError(err)
	}
	return clampInt(days, 0, CacheRetentionMaxDays), nil
}

// activeCachePlanIDs 收集"还没结束、缓存不能被碰"的计划 ID。
//
// 状态取自 [03 §2.1]：`queued` 与 `running`。`validating`/`ready_to_import` 之类
// 中间态在当前实现里都属于 `running`（[02 §3] 的状态机只有五个状态），
// 所以这里判断两个就够，不需要旧版那张更长的活动状态表。
//
// 分页读取：`ListPlans` 单页上限 200（`MaxPlanListLimit`），活动计划几百条时
// 一次拿不全，必须翻页——只取第一页会让"第 201 条之后的排队计划"的临时目录被误删。
func (s *Service) activeCachePlanIDs(ctx context.Context) (map[string]struct{}, error) {
	active := make(map[string]struct{})
	scanned := 0
	for _, status := range []string{store.PlanStatusQueued, store.PlanStatusRunning} {
		offset := 0
		for {
			page, err := s.store.ListPlans(ctx, []string{status}, offset, store.MaxPlanListLimit)
			if err != nil {
				return nil, mapStoreError(err)
			}
			for _, plan := range page {
				active[plan.ID] = struct{}{}
			}
			scanned += len(page)
			if len(page) < store.MaxPlanListLimit || scanned >= maxActivePlanScan {
				break
			}
			offset += store.MaxPlanListLimit
		}
	}
	return active, nil
}

// cacheNode 是缓存根目录下的一个直接子项及其占用。
type cacheNode struct {
	path    string
	name    string
	dir     bool
	bytes   int64
	files   int
	modTime time.Time
}

// listCacheNodes 列出缓存根目录的直接子项，并统计每一项的字节数与文件数。
//
// 返回的第二个值是"看得到但没处理"的条目数（名字不合法、读不到信息）：
// 它最终会进入 `CacheClearResult.Failed`，让"没处理的东西"在界面上有数字。
// 根目录不存在时返回空且不报错 —— 用户从没下载过任何东西时，那不是错误。
func listCacheNodes(ctx context.Context, root string) ([]cacheNode, int, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, fmt.Errorf("读取缓存目录失败: %w", err)
	}

	budget := maxCacheScanEntries
	nodes := make([]cacheNode, 0, len(entries))
	failed := 0
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return nodes, failed, err
		}
		name := entry.Name()
		path := filepath.Join(root, name)
		if !safeCacheChildName(name) || !isDirectChild(root, path) {
			failed++
			continue
		}
		info, err := entry.Info()
		if err != nil {
			failed++
			continue
		}
		if skippedCacheMode(info.Mode()) {
			// 链接与非普通文件：不跟随、不统计、不删除。跳过是**故意的**，
			// 所以不记进 failed（用户不该看到一个"失败"却什么也修不了）。
			continue
		}
		node := cacheNode{path: path, name: name, dir: info.IsDir(), modTime: info.ModTime()}
		if node.dir {
			bytes, files, err := directoryUsage(ctx, path, &budget)
			if err != nil {
				failed++
				continue
			}
			node.bytes, node.files = bytes, files
		} else {
			node.bytes, node.files = info.Size(), 1
		}
		nodes = append(nodes, node)
	}
	return nodes, failed, nil
}

// directoryUsage 统计一棵目录树里的字节数与文件数。
//
// 用显式栈而不是递归：深目录不会把调用栈吃穿（缓存目录里可能有嵌套的
// 用户产物）。读不到的子树**只跳过它自己**，不放弃整棵树 ——
// 一个权限不对的子目录不该让整块缓存统计变成错误。
func directoryUsage(ctx context.Context, root string, budget *int) (int64, int, error) {
	var bytes int64
	var files int
	stack := []string{root}
	for len(stack) > 0 {
		if err := ctx.Err(); err != nil {
			return bytes, files, err
		}
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(dir)
		if err != nil {
			return bytes, files, err
		}
		for _, entry := range entries {
			if *budget <= 0 {
				return bytes, files, errors.New("缓存目录条目过多，统计提前结束")
			}
			*budget--
			info, err := entry.Info()
			if err != nil || skippedCacheMode(info.Mode()) {
				continue
			}
			if info.IsDir() {
				stack = append(stack, filepath.Join(dir, entry.Name()))
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			bytes += info.Size()
			files++
		}
	}
	return bytes, files, nil
}

// logUsage 统计日志目录里全部日志文件的占用（含正在写的 `liudi.log`）。
//
// 只统计、不清理：日志保留量由 [12 §4.5] 的大小轮转（10 MB × 5 个文件）控制，
// 不归 `cache_retention_days` 管。把活动日志也算进来是 2026-10-17 的调整——
// 旧口径只报轮转文件，用户会看到"旧日志 0 B"而磁盘上明明有日志，统计失真。
func logUsage(ctx context.Context) (int64, int, error) {
	if err := ctx.Err(); err != nil {
		return 0, 0, err
	}
	root, err := platform.LogDir()
	if err != nil {
		return 0, 0, fmt.Errorf("定位日志目录失败: %w", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return 0, 0, nil
		}
		return 0, 0, fmt.Errorf("读取日志目录失败: %w", err)
	}
	var bytes int64
	var files int
	for _, entry := range entries {
		if !isLogFile(entry.Name()) {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		bytes += info.Size()
		files++
	}
	return bytes, files, nil
}

// removeCacheNode 删除一个缓存条目。
//
// 目录在删之前**再确认一次**：`Lstat` 看到的必须是普通目录。这一眼挡的是
// "统计与删除之间被换成了链接"的窗口（同机恶意进程不在威胁模型里，
// 但一个自己写坏的符号链接会在同一秒内造成同样的后果，而这一眼是免费的）。
func removeCacheNode(node cacheNode) error {
	if !node.dir {
		return os.Remove(node.path)
	}
	info, err := os.Lstat(node.path)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("缓存条目已被替换，跳过")
	}
	// RemoveAll 对树内的链接只删链接本身，不跟进目标。
	return os.RemoveAll(node.path)
}

// skippedCacheMode 判断一个条目是否属于"不跟随、不统计、不删除"的类型。
func skippedCacheMode(mode os.FileMode) bool {
	return mode&os.ModeSymlink != 0 ||
		mode&(os.ModeDevice|os.ModeNamedPipe|os.ModeSocket|os.ModeCharDevice|os.ModeIrregular) != 0
}

// safeCacheChildName 判断名字是否是一个"正常的直接子项名"。
func safeCacheChildName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsAny(name, `/\`) {
		return false
	}
	if hasControlChars(name) {
		return false
	}
	return name == filepath.Base(name)
}

// isDirectChild 判断 path 是否正好是 root 的直接子项。
//
// 这是"归属证明"最便宜也最有效的一条：清理只处理缓存根目录的第一层，
// 不递归用户树、不跟着 `..` 跑出去（[12 §4] 的路径穿越防护）。
func isDirectChild(root, path string) bool {
	return filepath.Dir(filepath.Clean(path)) == filepath.Clean(root)
}

// previewPlanID 从预览文件名反推计划 ID。
func previewPlanID(name string) string {
	const suffix = ".jpg"
	if !strings.HasSuffix(name, suffix) {
		return ""
	}
	id := strings.TrimSuffix(name, suffix)
	if id == "" || id != filepath.Base(id) {
		return ""
	}
	return id
}

// isLogFile 判断是否日志文件（活动日志或轮转文件）。
//
// 活动日志用 `logging.ActiveLogFileName`（`liudi.log`），轮转文件形如
// `liudi-20260101-000000.log`。两者都算进统计；清理不碰日志（Z4）。
func isLogFile(name string) bool {
	if name == logging.ActiveLogFileName {
		return true
	}
	return strings.HasPrefix(name, "liudi-") && strings.HasSuffix(name, ".log")
}

// clock 取当前时间。测试通过 `Deps.Now` 注入固定时钟。
func (s *Service) clock() time.Time {
	if s.plan != nil && s.plan.now != nil {
		return s.plan.now()
	}
	return time.Now()
}

// cacheScanError 把扫描错误转成服务错误码。
//
// 一律归 `internal_error`：缓存目录读不出来不是用户输入错，也不是可重试的下载问题；
// 这条路径的原始错误只进本地日志（[05 §7.4]：用户可见消息不含路径）。
func cacheScanError(err error) error {
	return newError(CodeInternal, err)
}

// startCacheAutoClean 按间隔跑自动清理（保留期为 0 时自动变成空转）。
//
// 它跟随运行时的 context 退出，不额外持有资源；每次执行都重新读保留期，
// 所以用户在设置页改了保留期**不需要重启**就生效。
func (s *Service) startCacheAutoClean(ctx context.Context) {
	if s.plan == nil {
		return
	}
	s.plan.wg.Add(1)
	go func() {
		defer s.plan.wg.Done()
		timer := time.NewTimer(cacheAutoCleanFirstDelay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if _, err := s.CacheClear(ctx, CacheClearModeAuto); err != nil && ctx.Err() == nil {
				slog.Warn("自动清理缓存失败", "err", err)
			}
			timer.Reset(defaultCacheAutoCleanInterval)
		}
	}()
}
