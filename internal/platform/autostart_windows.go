//go:build windows

package platform

import (
	"context"
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	// autostartRunKey 是当前用户的登录自启注册表位置（HKCU，无需管理员）。
	// 用 HKCU 而不是 HKLM：本程序按用户安装，提权写 HKLM 会触发 UAC。
	autostartRunKey = `Software\Microsoft\Windows\CurrentVersion\Run`
	// autostartValueName 是自启项的显示名称；卸载/关闭时按同名字删除。
	autostartValueName = "LiudiDownloader"
)

// registryAutostart 是 Windows 上的实现：读写 HKCU 的 Run 键。
type registryAutostart struct {
	exe string
}

// NewAutostart 返回基于当前可执行文件路径的 Windows 自启实现。
func NewAutostart() (Autostart, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("读取程序路径失败：%w", err)
	}
	if strings.TrimSpace(exe) == "" {
		return nil, fmt.Errorf("读取程序路径失败：路径为空")
	}
	return registryAutostart{exe: exe}, nil
}

// Enabled 报告 Run 键里是否已有本程序的自启项。
//
// 判据是「值存在」而不是「值等于当前路径」：用户把程序挪到别的目录后，
// 旧值仍会在登录时启动旧路径——那种情况下界面显示"开启"但实际启动的是别的文件，
// 更容易误导。因此这里额外比较路径，路径不一致视为"未开启"（由 Set 覆盖修复）。
func (a registryAutostart) Enabled(_ context.Context) (bool, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, autostartRunKey, registry.QUERY_VALUE)
	if err != nil {
		if err == registry.ErrNotExist {
			return false, nil
		}
		return false, fmt.Errorf("读取自启项失败：%w", err)
	}
	defer func() { _ = key.Close() }()

	value, _, err := key.GetStringValue(autostartValueName)
	if err != nil {
		if err == registry.ErrNotExist {
			return false, nil
		}
		return false, fmt.Errorf("读取自启项失败：%w", err)
	}
	return strings.EqualFold(strings.TrimSpace(value), autostartCommand(a.exe)), nil
}

// Set 登记或撤销自启项；enabled=false 时删除值（删不存在的值不算错）。
func (a registryAutostart) Set(_ context.Context, enabled bool) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, autostartRunKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开自启注册表失败：%w", err)
	}
	defer func() { _ = key.Close() }()

	if enabled {
		if err := key.SetStringValue(autostartValueName, autostartCommand(a.exe)); err != nil {
			return fmt.Errorf("写入自启项失败：%w", err)
		}
		return nil
	}
	if err := key.DeleteValue(autostartValueName); err != nil && err != registry.ErrNotExist {
		return fmt.Errorf("删除自启项失败：%w", err)
	}
	return nil
}
