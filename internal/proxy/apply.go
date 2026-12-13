package proxy

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// 系统代理的**写方向**（[01 §6.1]、[06 §7.3]、[06 §7.5]）。
//
// 与 restore.go 的分工是刻意的不对称：
//   - 本文件只在**捕获启动**时用，且必须让调用方掌握"先快照、后写入"的两个时刻
//     （[06 §7.5] 的第 1 步与第 5 步之间隔着 spawn 与 ready），所以拆成
//     [Snapshot] / [Apply] 两步，而不是一个 WriteProxy() 一把梭；
//   - 恢复方向只有 [Restore] 一条路径，且判定"当前值是不是我们写的"完全靠凭据文件里的
//     applied（B-719：其他软件后来改过的设置不得覆盖）。
//
// 归属判据因此只有一条：**当前值 == applied 才算我们的**。

// globalWildcard 是"独立全局通配"。
//
// 它必须被忽略（[06 §7.3] 的判定行、[06 §9] 的实测教训）：VPN 类软件常把裸 `*` 写进
// ProxyOverride，而它会让**全部**公共域名的请求绕过代理——页面与内部接口都不过捕获层，
// 表现为"开始捕获后候选恒为 0"，且看日志什么都看不出来。
const globalWildcard = "*"

// Endpoint 把回环监听地址归一成 WinINET 的 `ProxyServer` 值（`host:port`）。
//
// 只接受**本机**地址：捕获代理只监听回环（[06 §1]），把一个非本机地址写进系统代理
// 等于把用户的全部流量指向一台外部主机。
func Endpoint(listenAddr string) (string, error) {
	host, portText, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil {
		return "", fmt.Errorf("代理监听地址无效")
	}
	if !isLocalAddress(host) {
		return "", fmt.Errorf("代理监听地址必须是本机回环地址")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return "", fmt.Errorf("代理监听端口无效")
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// BuildOverride 生成写入的 ProxyOverride（[06 §7.3]）。
//
// 三条规则：
//  1. **裸 `*` 一律丢弃**（见 [globalWildcard]）；
//  2. 既有的明确主机与网段规则继续生效（VPN 绕过列表是用户自己的设置，不该被我们清掉）；
//  3. 追加 `bypassHosts`——它们来自适配器声明（[14 §5.7]，A-102），是"既不终止 TLS、
//     也要直连"的媒体主机（B-704）。
//
// 去重按大小写不敏感：Windows 的绕过匹配本身就是大小写不敏感的。
func BuildOverride(original string, bypassHosts []string) string {
	kept := make([]string, 0, len(bypassHosts)+4)
	seen := make(map[string]bool, len(bypassHosts)+4)

	add := func(entry string) {
		entry = strings.TrimSpace(entry)
		if entry == "" || entry == globalWildcard {
			return
		}
		key := strings.ToLower(entry)
		if seen[key] {
			return
		}
		seen[key] = true
		kept = append(kept, entry)
	}

	for _, entry := range strings.Split(original, ";") {
		add(entry)
	}
	for _, host := range bypassHosts {
		add(host)
	}
	return strings.Join(kept, ";")
}

// Snapshot 读当前系统代理，算出将要写入的 applied，并**原子**写入恢复凭据文件。
//
// 它是 [06 §7.5] 的第 1 步：只落盘、不改系统代理。写入必须等到子进程 ready
// （第 5 步），否则"子进程起不来"会连累用户断网。
func Snapshot(path string, backend Backend, proxyServer string, bypassHosts []string) (Credential, error) {
	original, err := backend.Read()
	if err != nil {
		return Credential{}, fmt.Errorf("读取系统代理设置失败: %w", err)
	}

	applied := original
	applied.ProxyEnable = 1
	applied.ProxyServer = proxyServer
	applied.ProxyOverride = BuildOverride(original.ProxyOverride, bypassHosts)
	// PAC 优先于固定代理（WinINET 语义）：不清掉的话，请求会按 PAC 走，根本不经过
	// 本机代理——捕获看起来"启动成功"，实际一个请求都拦不到。原值已进 original，
	// 停止时逐值写回。
	applied.AutoConfigURL = ""

	cred := Credential{Original: original, Applied: applied}
	if err := Save(path, cred); err != nil {
		return Credential{}, err
	}
	return cred, nil
}

// Save 原子写入恢复凭据文件（先写 .tmp 再 rename，同目录 rename 在 Windows 上是替换）。
//
// 之所以导出：ready 之后子进程可能报告与预留端口不同的实际监听地址，
// 此时要在**写代理之前**把 applied 修正掉——否则凭据文件里的 applied 与真实设置不一致，
// 恢复判定会把它当成"别人改的"而跳过，用户的代理就留在我们写过的值上（B-719 的反面）。
func Save(path string, cred Credential) error {
	raw, err := json.MarshalIndent(cred, "", "  ")
	if err != nil {
		return fmt.Errorf("编码代理恢复凭据失败: %w", err)
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return fmt.Errorf("创建数据目录失败: %w", err)
		}
	}
	tmp := path + ".tmp"
	// 0600：凭据里是用户原来的代理地址（可能含内网主机名），不给其他用户读。
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return fmt.Errorf("写入代理恢复凭据失败: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("提交代理恢复凭据失败: %w", err)
	}
	return nil
}

// Apply 把快照里的 applied 写进系统代理（[06 §7.5] 第 5 步）。
//
// 只写一次：写失败时由调用方决定是恢复还是保留凭据交给下次启动（[01 §6.3] 的 P2）。
func Apply(backend Backend, cred Credential) error {
	if err := backend.Write(cred.Applied); err != nil {
		return fmt.Errorf("写入系统代理失败: %w", err)
	}
	return nil
}

// Discard 删除恢复凭据文件。
//
// **只在"从未写入系统代理"时使用**（spawn 失败、ready 超时、上游不可解析）：
// 此时没有需要回滚的改动，留着凭据文件只会让下次启动白跑一次恢复。
// 代理一旦写过，收尾必须走 [Restore]——它会先比对归属再决定写不写（B-719）。
func Discard(path string) error { return removeQuietly(path) }
