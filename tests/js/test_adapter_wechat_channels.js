"use strict";

// 微信视频号适配器（`surface: "capture"`）的离线测试 —— [14 §5.7] 契约 A-123、
// [11 §2.11] 的 T-ADP-11 / T-ADP-12 的扩展侧形式。
//
// 本适配器**没有**扩展侧行为可测：它整个不进生成物，扩展也永不按这三个域名采集。
// 所以本文件断言的是"边界"而不是"功能"，并且分成两段：
//
//   A 声明层：`adapter.json` 真的存在、内容与 [14 §5.7] 的规范声明一致。
//     **存在先断言**——目录被删掉时，"生成物里没有它"这类负数断言会平凡通过，
//     那是最容易骗过自己的绿（T-ADP-11 的正向形式）。
//   B 生成物跳过（A-123）：`extension/site-adapters.json` 里没有它，也没有任何
//     `surface: "capture"` 的适配器。
//   C 扩展运行时不会按捕获域名采集（A-102 / T-ADP-12）：三个域名在扩展源码里
//     一次都不出现，域名匹配一律落回通用兜底。
//
// 桌面侧（加载、校验、两组主机的只读访问、下载路径选择）在 Go 侧：
// `internal/adapter/surface_test.go` 与 `internal/adapter/wechat_channels_test.go`。

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

const adapterDir = path.join(repoRoot, "adapters", "wechat-channels");
const declarationPath = path.join(adapterDir, "adapter.json");
const readmePath = path.join(adapterDir, "README.md");
const generatedPath = path.join(repoRoot, "extension", "site-adapters.json");

const TL_HOSTS = [
    "channels.weixin.qq.com",
    "*.channels.weixin.qq.com",
    "res.wx.qq.com",
    "*.res.wx.qq.com"
];
const BYPASS_HOSTS = [
    "finder.video.qq.com",
    "*.finder.video.qq.com"
];

// ---------------------- A 声明层（先断言"存在"，再断言"内容"）

assert.ok(fs.existsSync(declarationPath),
    "adapters/wechat-channels/adapter.json 必须存在（T-ADP-11 的正向形式）");
assert.ok(fs.existsSync(readmePath),
    "适配器目录必须有 README.md（契约 A-110）");

const source = JSON.parse(fs.readFileSync(declarationPath, "utf8"));

{
    assert.strictEqual(source.id, path.basename(adapterDir), "id 必须等于目录名（A-114）");
    assert.strictEqual(source.surface, "capture",
        "视频号只服务桌面端捕获子系统（[14 §5.7] A-123）");
    assert.strictEqual(source.updatedFor, null,
        "尚未按真实页面核对时 updatedFor 必须是 null（[14 §5]，界面显示「尚未核对」）");
    assert.strictEqual(Number.isInteger(source.version) && source.version >= 1, true,
        "version 必须是正整数");

    // 处理器：桌面侧 builtin（不是扩展侧 L2，也不是 yt-dlp——视频号没有上游解析器）。
    assert.deepStrictEqual(source.resolve, { engine: "builtin", builtin: "wechat_channels" },
        "[14 §5.7]：[14 §6.2] 的桌面侧内置处理器，代码落 internal/adapter/wechat_channels.go（A-109）");

    // 页面侧声明一律不写：候选来自捕获会话，不是页面解析（A-119：写了就必须起作用）。
    for (const field of ["identity", "title", "metadata", "pageData", "errors", "codeReason"]) {
        assert.strictEqual(source[field], undefined,
            `${field} 不得声明：视频号的候选来自捕获会话，页面侧声明没有消费方`);
    }
    assert.strictEqual(fs.existsSync(path.join(adapterDir, "extension.js")), false,
        "这不是 L2：桌面内置处理器不需要扩展侧代码（A-101）");

    // 两组捕获主机：唯一来源（A-102 / T-ADP-12 的声明侧）。
    assert.deepStrictEqual(source.capture.tlsHosts, TL_HOSTS,
        "capture.tlsHosts 为 channels.weixin.qq.com 与 res.wx.qq.com（含子域）");
    assert.deepStrictEqual(source.capture.bypassHosts, BYPASS_HOSTS,
        "capture.bypassHosts 为 finder.video.qq.com（含子域，B-704：不终止 TLS）");

    // match.hosts 是"本适配器负责哪些主机"的集合（§5.7：为捕获域名），必须覆盖两组捕获主机。
    const declaredHosts = source.match.hosts.map(host => host.toLowerCase());
    for (const host of TL_HOSTS.concat(BYPASS_HOSTS)) {
        assert.strictEqual(declaredHosts.includes(host), true,
            `match.hosts 应当列出捕获主机 ${host}（[14 §5.7]：match.hosts 为捕获域名）`);
    }
    assert.strictEqual(Number.isInteger(source.match.priority), true, "match.priority 必须是整数");

    // 文档如实交代"没有旧实现可移植"（A-110 的「抓取方法」小节）。
    const readme = fs.readFileSync(readmePath, "utf8");
    assert.strictEqual(readme.includes("没有旧实现可移植"), true,
        "README 必须如实说明字段来自规范声明，而不是移植旧实现");
}

console.log("A 声明层 OK");

// ---------------------- B 生成物跳过（A-123 / T-ADP-11）

const generatedRaw = fs.readFileSync(generatedPath, "utf8");
const generated = JSON.parse(generatedRaw);

{
    assert.ok(Array.isArray(generated.adapters) && generated.adapters.length > 0,
        "生成物里应当有扩展侧的声明（否则下面的负数断言会平凡通过）");

    assert.strictEqual(generatedRaw.includes("wechat-channels"), false,
        "生成物全文不得出现 wechat-channels（A-123：surface: capture 的适配器不进生成物）");
    assert.strictEqual(generated.adapters.some(item => item.id === "wechat-channels"), false,
        "生成物的 adapters[] 里不得有 wechat-channels");

    // 生成器也不透传 surface：扩展侧没有"surface"这个概念，读到它只会诱发误判。
    for (const entry of generated.adapters) {
        assert.strictEqual(entry.surface, undefined,
            `生成物里的 ${entry.id} 不该带 surface（[14 §4] 的字段分配表）`);
    }

    // 通用形式：以后再出现 surface: capture 的适配器，也自动落在这条断言里。
    const captureAdapters = fs.readdirSync(path.join(repoRoot, "adapters"), { withFileTypes: true })
        .filter(item => item.isDirectory())
        .map(item => path.join(repoRoot, "adapters", item.name, "adapter.json"))
        .filter(file => fs.existsSync(file))
        .map(file => JSON.parse(fs.readFileSync(file, "utf8")))
        .filter(item => item.surface === "capture");
    assert.ok(captureAdapters.length > 0,
        "适配器目录里应当至少有一份 surface: capture 的声明（视频号）");
    for (const item of captureAdapters) {
        assert.strictEqual(generated.adapters.some(entry => entry.id === item.id), false,
            `生成物里出现了 surface: capture 的适配器 ${item.id}（A-123）`);
    }
}

console.log("B 生成物跳过 OK");

// ---------------------- C 扩展运行时不会按捕获域名采集（A-102 / T-ADP-12）

/** 递归收集目录下的全部 .js 文件。 */
function collectScripts(directory) {
    const out = [];
    for (const entry of fs.readdirSync(directory, { withFileTypes: true })) {
        const full = path.join(directory, entry.name);
        if (entry.isDirectory()) {
            out.push(...collectScripts(full));
        } else if (entry.name.endsWith(".js")) {
            out.push(full);
        }
    }
    return out;
}

{
    // 域名匹配在扩展侧一定落回 generic：生成物里没有能服务这些主机的声明。
    const hosts = [
        "channels.weixin.qq.com",
        "finder-preview.channels.weixin.qq.com",
        "res.wx.qq.com",
        "res.wx.qq.com:443",
        "finder.video.qq.com",
        "a.b.finder.video.qq.com"
    ];
    for (const host of hosts) {
        const matched = logic.matchAdapter(generated.adapters, host);
        assert.ok(matched, `扩展侧匹配 ${host} 应有结果（generic 兜底）`);
        assert.strictEqual(matched.id, "generic",
            `${host} 在扩展侧必须落回 generic（A-123：扩展永不按捕获域名采集）`);
    }

    // 扩展源码里不得出现这三个域名（A-102：域名只在 adapter.json）。
    // 注释里出现也算——扩展包是随程序分发的产物，不该带一个它并不使用的站点名。
    const domains = ["channels.weixin.qq.com", "res.wx.qq.com", "finder.video.qq.com"];
    const scripts = collectScripts(path.join(repoRoot, "extension"));
    assert.ok(scripts.length > 0, "应当扫到扩展源码");
    for (const file of scripts) {
        const body = fs.readFileSync(file, "utf8");
        for (const domain of domains) {
            assert.strictEqual(body.includes(domain), false,
                `${path.relative(repoRoot, file)} 里出现了 ${domain}（A-102：域名只在 adapter.json 的 capture 段）`);
        }
    }
}

console.log("C 扩展不按捕获域名采集 OK");

console.log("Wechat channels adapter surface OK");
