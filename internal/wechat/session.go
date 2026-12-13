package wechat

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
)

// sessionTokenBytes 是会话标识的熵（16 字节 = 32 个十六进制字符，等价参考实现的
// uuid4().hex，[06 §12] 的 W9）。
const sessionTokenBytes = 16

// NewSessionToken 生成**一次性**会话标识（[06 §12] W9：代理实例一次性随机值，
// 随投递脚本 URL 与破缓存参数下发，停止即失效）。
//
// 它同时是 /__download_station_wechat__/bridge.js?token= 与上报路径的凭据
// （[06 §4.1] 的「会话绑定」「防重放」两行），因此只来自 crypto/rand。
func NewSessionToken() (string, error) {
	buffer := make([]byte, sessionTokenBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", fmt.Errorf("生成会话标识失败: %w", err)
	}
	return hex.EncodeToString(buffer), nil
}

// sessionMatches 用常量时间比较会话标识：逐字节短路比较等于把 token 一个字一个字
// 地泄露给能计时的本地请求方。
func sessionMatches(expected, actual string) bool {
	if expected == "" || actual == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(expected), []byte(actual)) == 1
}
