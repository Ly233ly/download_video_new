package cert

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// 当前用户根证书库的"有没有这一张"（[06 §3] 的「复用」「移除」两行）。
//
// 为什么读注册表而不是 crypt32 枚举：
//   - 当前用户证书库在注册表里有稳定布局
//     （\HKEY_CURRENT_USER\Software\Microsoft\SystemCertificates\Root\Certificates\<SHA-1>），
//     key 名就是指纹，因此"某个指纹在不在"是一次**精确查询**，不需要枚举；
//   - 枚举 CERT_CONTEXT 要在 Go 里解释 C 结构体指针（uintptr → unsafe.Pointer 的转换），
//     那类代码写错的后果是"删错证书/读错名字"级别的事故，而收益只是省一次 key 打开。
//
// 本文件**只读**：删除走 certutil 的指纹参数，不在本进程里操作证书句柄。

// userCertificateStoreKey 是当前用户根证书库的注册表位置（B-702：只碰 CurrentUser）。
const userCertificateStoreKey = `Software\Microsoft\SystemCertificates\Root\Certificates`

// windowsCertStore 读当前用户根证书库。
type windowsCertStore struct{}

// Has 判断该指纹的证书是否存在当前用户根库。
//
// 只按指纹查：同名证书完全无法区分（[06 §3] 的「移除」行要求精确匹配）。
func (windowsCertStore) Has(fingerprint string) (bool, error) {
	normalized := strings.ToUpper(strings.TrimSpace(fingerprint))
	if normalized == "" {
		return false, nil
	}

	key, err := registry.OpenKey(
		registry.CURRENT_USER, userCertificateStoreKey+`\`+normalized, registry.QUERY_VALUE)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("读取当前用户根证书库失败: %w", err)
	}
	_ = key.Close()
	return true, nil
}

// execRunner 是 [CommandRunner] 的生产实现。
//
// 输出**丢弃**：certutil 的回显里有本机路径与证书库位置，属于 E3 禁止进入用户可见
// 消息的内容；失败只由退出码表达，调用方据此给稳定错误码。
func execRunner(name string, args ...string) error {
	command := exec.Command(name, args...)
	if err := command.Run(); err != nil {
		return err
	}
	return nil
}
