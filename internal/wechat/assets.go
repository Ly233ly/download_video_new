// bridge 资产的嵌入点。资产本身**逐字节复用**参考实现 1.6.3（[06 §4.3]、
// [ADR-005] 决策 2）：改行为必须同时改 tests/js/test_wechat_channels_bridge.js，
// 那是近千行真实断言，不是待迁移的占位。
package wechat

import _ "embed"

// BridgeJS 是注入视频号页面的 bridge 脚本（`/__download_station_wechat__/bridge.js`，
// [06 §4.1]）。
//
// **不得**为绕过「源文件升级」判定或其他页面行为修改内容（[06 §4.1] 末段）：
// 上报协议与路径常量保持不变是复用该资产的前提。
//
//go:embed assets/wechat_channels_bridge.js
var BridgeJS []byte
