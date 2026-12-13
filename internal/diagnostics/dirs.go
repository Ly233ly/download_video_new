package diagnostics

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/platform"
)

// dirs 是导出时用到的六类目录。
//
// 六种占位符的取值固定（[12 §4.6.2]），但 [Options] 只注入其中四类；下载目录与
// 安装目录没有注入点，这里按平台约定补上：下载目录取输出根目录
// （[internal/platform.DefaultOutputRoot]），安装目录取可执行文件所在目录。
//
// 两者都**只为匹配后替换**服务：路径本身永远不进导出。补这两个的来源写成
// [optionsGaps] 已知接缝，见 docs 报告。
type dirs struct {
	data     string
	download string
	install  string
	log      string
	debug    string
	exports  string
}

// resolveDirs 解析六个目录。注入函数为 nil 或返回错误时回退到
// [internal/platform] 的同名函数（[diagnostics.Options] 的约定）。
func resolveDirs(opts Options) dirs {
	d := dirs{
		data:    cleanDir(pathOf(opts.DataDir, platform.DataDir)),
		log:     cleanDir(pathOf(opts.LogDir, platform.LogDir)),
		debug:   cleanDir(pathOf(opts.DebugCaptureDir, platform.DebugCaptureDir)),
		exports: cleanDir(pathOf(opts.ExportsDir, platform.ExportsDir)),
	}
	if root, err := platform.DefaultOutputRoot(); err == nil {
		d.download = cleanDir(root)
	}
	if exe, err := os.Executable(); err == nil {
		d.install = cleanDir(filepath.Dir(exe))
	}
	return d
}

// pathOf 依次尝试注入函数与平台回退，两者都失败时返回空串（该占位符失效，
// 但导出继续——一个目录解析不出来不该让整份诊断失败）。
func pathOf(injected, fallback func() (string, error)) string {
	for _, fn := range []func() (string, error){injected, fallback} {
		if fn == nil {
			continue
		}
		if p, err := fn(); err == nil {
			return p
		}
	}
	return ""
}

// cleanDir 去掉首尾空白与**尾部路径分隔符**：残留的分隔符会让占位替换在
// 结果里留下「<数据目录>\\」这样的残片（[12 §4.6.2] 明确禁止）。
func cleanDir(p string) string {
	return strings.TrimRight(strings.TrimSpace(p), "\\/")
}
