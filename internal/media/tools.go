// Package media 是下载引擎（[01 §3]）。本阶段（D7）实现随包媒体工具的解析。
//
// 工具是**运行时资产**：开发时在仓库的 `media-tools/`，发行时由安装器复制到安装根的
// `media-tools/`（[10 §5.2]）。二进制不入库（`.gitignore` 的 `*.exe`），
// 版本与校验和记在同目录的 `*-VERSION.json` 里。
package media

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ToolsetDirName 是随包工具目录名（[10 §5.2]）。
const ToolsetDirName = "media-tools"

// ToolsDirEnv 允许显式指定**包含** media-tools 的目录。
//
// 开发时必需：`wails build` 的产物在 `build/bin/`，而工具在仓库根，
// 两者不同级。发行布局下不需要它（exe 与 media-tools 同在安装根）。
const ToolsDirEnv = "LIUDI_TOOLS_DIR"

// 工具逻辑名。
const (
	ToolFFmpeg  = "ffmpeg"
	ToolFFprobe = "ffprobe"
	ToolYtDlp   = "yt-dlp"
	ToolDeno    = "deno"
)

// 版本记录文件名（沿用旧项目 media-tools/ 的既有命名，见其 README）。
const (
	ffmpegVersionFile   = "FFMPEG-VERSION.json"
	resolverVersionFile = "YOUTUBE-RESOLVER-VERSION.json"
)

// Tool 是一个外部媒体工具。
type Tool struct {
	Name    string // 逻辑名
	Path    string // 可执行文件绝对路径
	Version string // 版本号；版本文件缺失或字段为空时为空串
}

// Toolset 是随包的四个工具。
type Toolset struct {
	FFmpeg  Tool
	FFprobe Tool
	YtDlp   Tool
	Deno    Tool
}

// All 按固定顺序返回四个工具（供界面与诊断展示）。
func (t *Toolset) All() []Tool {
	if t == nil {
		return nil
	}
	return []Tool{t.FFmpeg, t.FFprobe, t.YtDlp, t.Deno}
}

// Resolve 在 baseDir 下解析四个工具（即找 `baseDir/media-tools/`）。
//
// 返回的 Toolset 里**已找到的工具仍然带路径**，err 只说明缺了哪些——
// 调用方既能报出缺失，也能继续用现有的。阶段 1 缺工具不阻塞启动，
// 但**缺失必须可见**（README 设计原则：不静默降级）。
func Resolve(baseDir string) (*Toolset, error) {
	dir := filepath.Join(baseDir, ToolsetDirName)
	ffmpegVersion := readFFmpegVersion(dir)
	ytdlpVersion, denoVersion := readResolverVersions(dir)

	set := &Toolset{
		FFmpeg:  Tool{Name: ToolFFmpeg, Version: ffmpegVersion},
		FFprobe: Tool{Name: ToolFFprobe, Version: ffmpegVersion},
		YtDlp:   Tool{Name: ToolYtDlp, Version: ytdlpVersion},
		Deno:    Tool{Name: ToolDeno, Version: denoVersion},
	}

	var missing []string
	for _, item := range []struct {
		tool *Tool
		exe  string
	}{
		{&set.FFmpeg, "ffmpeg.exe"},
		{&set.FFprobe, "ffprobe.exe"},
		{&set.YtDlp, "yt-dlp.exe"},
		{&set.Deno, "deno.exe"},
	} {
		path := filepath.Join(dir, item.exe)
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			missing = append(missing, item.exe)
			continue
		}
		item.tool.Path = path
	}

	if len(missing) > 0 {
		return set, fmt.Errorf("缺少媒体工具 %s（应在 %s 目录下）",
			strings.Join(missing, "、"), ToolsetDirName)
	}
	return set, nil
}

// ResolveDefault 按发行布局解析：优先环境变量 ToolsDirEnv 指定的目录，
// 否则在可执行文件所在目录下查找。
//
// **刻意不向上级目录搜索**：那会在工具缺失时悄悄用上别处的副本，
// 属于静默降级。开发时请显式设置 `LIUDI_TOOLS_DIR`。
func ResolveDefault(exePath string) (*Toolset, error) {
	if dir := os.Getenv(ToolsDirEnv); dir != "" {
		return Resolve(dir)
	}
	return Resolve(filepath.Dir(exePath))
}

// readFFmpegVersion 读 FFmpeg 版本；ffmpeg 与 ffprobe 同属一个发布包，版本相同。
func readFFmpegVersion(dir string) string {
	var info struct {
		Version string `json:"version"`
	}
	if !readVersionFile(filepath.Join(dir, ffmpegVersionFile), &info) {
		return ""
	}
	return info.Version
}

func readResolverVersions(dir string) (ytdlp, deno string) {
	var info struct {
		YtDlpVersion string `json:"ytDlpVersion"`
		DenoVersion  string `json:"denoVersion"`
	}
	if !readVersionFile(filepath.Join(dir, resolverVersionFile), &info) {
		return "", ""
	}
	return info.YtDlpVersion, info.DenoVersion
}

// readVersionFile 读取并解析版本文件；任何失败都返回 false。
//
// 版本只是展示信息，**缺版本不算错误**——工具本身在不在才是。
// 容忍 UTF-8 BOM：这类文件被编辑器写过就会带 BOM（[internal/proxy] 踩过同一个坑）。
func readVersionFile(path string, dst any) bool {
	raw, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	return json.Unmarshal(raw, dst) == nil
}

// ResolverStaleAfterDays 是"随包解析器可能已过期"的天数阈值。
//
// **这是本项目自定的阈值**：yt-dlp 自身没有"版本过期"这个概念，它只管发布。
// 取 90 天的依据有两条：①yt-dlp 按月发布，90 天约等于错过三个发布周期；
// ②2026-12-26 的实测（[17 §3.8] 的 K66）里，随包 2026.06.09 在约 200 天后
// 已经**必然**产出取不到字节的地址——阈值取在它之前，是为了让用户在"还只是可能"
// 的时候就看到提示，而不是等到彻底下不动。
//
// 它只是**提示**，不阻断任何下载：过期不等于一定不能用，新鲜也不等于一定能用。
const ResolverStaleAfterDays = 90

// VersionFreshness 是一个工具版本的新鲜度判断。
type VersionFreshness struct {
	// Released 是版本号里读出的发布日期（UTC 零点）。
	Released time.Time
	// AgeDays 是发布日期距 now 的整天数；版本日期在未来时为 0。
	AgeDays int
	// Stale 表示 AgeDays 已超过 [ResolverStaleAfterDays]。
	Stale bool
}

// FreshnessOf 从 `YYYY.MM.DD` 形式的版本号里判断新鲜度。
//
// 读不出日期（空串、语义化版本、构建号）时返回 ok=false——**不猜、不编造**：
// 调用方据此写「未知」而不是「新鲜」。now 与发布日期都按 UTC 计，
// 因此天数与本机时区无关。
func FreshnessOf(version string, now time.Time) (VersionFreshness, bool) {
	trimmed := strings.TrimSpace(version)
	if trimmed == "" {
		return VersionFreshness{}, false
	}
	released, err := time.Parse("2006.01.02", trimmed)
	if err != nil {
		return VersionFreshness{}, false
	}
	age := int(now.UTC().Sub(released).Hours() / 24)
	if age < 0 {
		// 版本日期在未来（时钟不准或版本号写错）：不判过期，也不报负天数。
		return VersionFreshness{Released: released}, true
	}
	return VersionFreshness{
		Released: released,
		AgeDays:  age,
		Stale:    age > ResolverStaleAfterDays,
	}, true
}
