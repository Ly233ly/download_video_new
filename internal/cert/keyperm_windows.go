package cert

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// restrictToCurrentUser 把文件 ACL 收紧到"只有当前用户"（[06 §3] 的「私钥权限」行、
// [01 §8] 的 certs\ 权限要求）。
//
// **为什么不是 os.Chmod**：Windows 上的 POSIX 位只映射到只读属性，0600 不会拒绝其他
// 本机账户读取——而这里放的是能签发任意站点证书的私钥。因此显式写一条 DACL：
// 去掉继承（`PROTECTED_DACL`）后只保留当前用户的一条 FULL 授权。
func restrictToCurrentUser(path string) error {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return fmt.Errorf("读取当前用户标识失败: %w", err)
	}
	acl, err := windows.ACLFromEntries([]windows.EXPLICIT_ACCESS{{
		AccessPermissions: windows.GENERIC_ALL,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       windows.NO_INHERITANCE,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_USER,
			TrusteeValue: windows.TrusteeValueFromSID(user.User.Sid),
		},
	}}, nil)
	if err != nil {
		return fmt.Errorf("构造私钥访问控制列表失败: %w", err)
	}
	if err := windows.SetNamedSecurityInfo(
		path,
		windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION,
		nil, nil, acl, nil,
	); err != nil {
		return fmt.Errorf("设置私钥访问控制失败: %w", err)
	}
	return nil
}
