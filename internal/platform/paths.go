// Package platform 是 Windows 平台封装：路径、单实例、命名事件。
// 上层只调用这里，不直接碰 syscall（[01 §3] 的依赖方向）。
package platform

import (
	"os"
	"path/filepath"
)

// DataDir 返回运行期数据目录：%LOCALAPPDATA%\LiudiDownloader（[01 §8]）。
//
// 注意：**不是**安装目录——安装目录是 %LOCALAPPDATA%\Programs\LiudiDownloader
// （[10 §8] 的 V1），两者刻意分开，否则"卸载保留数据"会误伤程序文件。
func DataDir() (string, error) {
	base, err := os.UserCacheDir() // Windows 上即 %LocalAppData%
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "LiudiDownloader"), nil
}

// DatabasePath 返回主库路径 %LOCALAPPDATA%\LiudiDownloader\data.db（[01 §8]）。
func DatabasePath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "data.db"), nil
}

// LogDir 返回日志目录（D5 结构化日志使用）。
func LogDir() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "logs"), nil
}

// CertsDir 返回视频号捕获的证书目录：%LOCALAPPDATA%\LiudiDownloader\certs（[06 §3] 的「存放」行）。
//
// 根证书、私钥与叶证书都落在这里，私钥只允许当前用户读取（[06 §3] 的「私钥权限」行）。
// 与其余路径函数一致，**只给布局位置、不创建目录**：目录由首次捕获时的证书生成流程
// 建立（[06 §3] 的「生成」行），没开过捕获的用户不该凭空多出一个空目录。
func CertsDir() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "certs"), nil
}

// ExportsDir 返回诊断导出的落盘目录：%LOCALAPPDATA%\LiudiDownloader\exports（[09 §3.5] 的导出操作行）。
//
// 导出文件名形如 diagnostics-<版本>-<YYYYMMDD-HHMMSS>.json，先写 .tmp 再 rename；
// 不创建目录（写入方负责），且刻意与 logs/ 分开：清日志与清缓存都不该顺手删掉
// 用户为排错导出的文件（[12 §4.5] 的保留量只约束 logs/）。
func ExportsDir() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "exports"), nil
}

// DebugCaptureDir 返回开发者调试模式的采集落盘目录：%LOCALAPPDATA%\LiudiDownloader\debug。
//
// 它只在用户**显式打开**扩展设置里的"开发者调试"开关后才有写入（见
// docs/07 的扩展设置页与 [12 §4.3] 的显式例外）。内容是扩展侧**完整采集**
// 的页面快照（JSONL）：完整 URL、Cookie / Authorization / 请求头值、HTML 等
// 都会按原值写入（[04 §2.7]）——因此该目录是**本地敏感目录**，本函数只负责
// 给出布局位置，不参与任何清洗：采集与裁剪是采集端（扩展）的职责，见
// extension/js/debug-capture-logic.js。
//
// 单独一个子目录而不是塞进 logs/：清日志时不该顺手删掉用户为排错采到的素材，
// 反之清理调试素材也不该影响运行期日志（[12 §4.5] 的保留量只约束 logs/）。
func DebugCaptureDir() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "debug"), nil
}

// ProxyRestorePath 返回代理恢复凭据路径（[01 §6]，D6 使用）。
func ProxyRestorePath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "proxy-restore.json"), nil
}

// APIPortPath 返回本地 API 的端口发现文件路径（[01 §2.1] 的 S4）。
//
// 内容形如 `{"port":47652,"pid":1234}`，**在服务开始监听之后**写入。
// 扩展按其中的 `pid` 校验进程仍在，再使用该端口——这是"装完即用、
// 无需配对"在端口层面的落点（B-214 的发现机制）。
func APIPortPath() (string, error) {
	dir, err := DataDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "api-port.json"), nil
}
