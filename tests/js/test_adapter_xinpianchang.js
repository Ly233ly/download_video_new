"use strict";

// 新片场适配器（L1）离线测试 —— [14 §8] 的 A-112 落点。
//
// 依据（2026-10-17 调试采集，`debug/capture-20261017.jsonl`）：
// 视频页 `https://www.xinpianchang.com/a13825133` 的 `<video src>` 是**真实 MP4 直链**
// （`us-xpc5-l2.xpccdn.com/.../*.mp4?e=…`，响应头 `application/octet-stream`），
// 裸 UA 即可 206 分段下载；页面本身对非浏览器请求回 403（[handover §3.3]）。
//
// 本适配器只声明 `identity` + `capture`：没有 `pageData`（页面没有可读的内联清单）、
// 没有 `title`/`metadata`（标题走通用启发式）、没有 `resolve`（P4 页面解析在该站不可行）、
// 没有 `unboundStreamRoles`（直链是单文件完整 MP4，拆轨会丢音轨——见 README §2）。

const assert = require("assert");
const fs = require("fs");
const path = require("path");

const repoRoot = path.resolve(__dirname, "..", "..");
const logic = require(path.join(repoRoot, "extension", "js", "eagle-bridge-candidate-logic.js"));

const adapterDir = path.join(repoRoot, "adapters", "xinpianchang");
const source = JSON.parse(fs.readFileSync(path.join(adapterDir, "adapter.json"), "utf8"));
const generated = JSON.parse(fs.readFileSync(path.join(repoRoot, "extension", "site-adapters.json"), "utf8"));
const declared = generated.adapters.find((item) => item.id === "xinpianchang");
const generic = generated.adapters.find((item) => item.id === "generic");

const ID = "13825133";
const PAGE = `https://www.xinpianchang.com/a${ID}`;

{
    // —— 声明层：L1、生成物与唯一事实源一致（A-101/A-104/A-105/A-114）——
    assert.ok(declared, "生成物里必须有 xinpianchang");
    assert.strictEqual(source.id, path.basename(adapterDir), "id 必须等于目录名（A-114）");
    assert.strictEqual(source.codeReason, undefined, "L1 适配器不得有 codeReason");
    assert.strictEqual(fs.existsSync(path.join(adapterDir, "extension.js")), false,
        "L1 适配器不得有 extension.js（A-101：能用 L1 表达就禁止写 L2）");
    for (const field of ["id", "name", "version", "updatedFor", "match", "identity", "capture"]) {
        assert.deepStrictEqual(declared[field], source[field], `生成物的 ${field} 应与 adapter.json 一致`);
    }
    assert.strictEqual(declared.resolve, undefined, "扩展侧不需要 resolve（[14 §4] 的字段分配）");
    assert.strictEqual(declared.errors, undefined, "扩展侧不需要 errors（[14 §4] 的字段分配）");
    assert.strictEqual(declared.pageData, undefined, "页面没有可读的内联清单，不得声明 pageData");
    // 生成器把缺省段写成 `null`（与 `adapter.json` 里"没有这个键"等价），两者都接受。
    assert.ok(declared.title == null, "不声明 title，标题走通用启发式");
    assert.ok(declared.metadata == null, "不声明 metadata");
    console.log("A 声明层 OK");
}

{
    // —— 匹配范围：主域与全部子域（含 edu 编辑器子域），其它落回 generic（[14 §5.3]）——
    for (const host of ["xinpianchang.com", "www.xinpianchang.com", "edu.xinpianchang.com",
        "WWW.XINPIANCHANG.COM", "www.xinpianchang.com:443", "www.xinpianchang.com."]) {
        assert.strictEqual(logic.matchAdapter(generated.adapters, host)?.id, "xinpianchang", `${host} 应命中新片场`);
    }
    for (const host of ["notxinpianchang.com", "xinpianchang.com.evil.test", "example.com"]) {
        assert.strictEqual(logic.matchAdapter(generated.adapters, host)?.id, "generic", `${host} 应落回 generic`);
    }
    console.log("B 匹配 OK");
}

{
    // —— 身份：`/a<数字>` 收敛；首页、短数字、非 a 前缀一律不取（[14 §5.4]）——
    // 用例来自夹具（A-112：适配器必须有 fixtures/ 且测试离线消费它）。
    const fixtures = JSON.parse(fs.readFileSync(path.join(adapterDir, "fixtures", "identity.json"), "utf8"));
    assert.ok(Array.isArray(fixtures.cases) && fixtures.cases.length, "identity 夹具有用例");
    for (const item of fixtures.cases) {
        assert.strictEqual(logic.videoIdFromAdapterSignals(declared, { pageUrl: item.pageUrl, signals: item.signals }), item.id,
            `${item.why}：${item.pageUrl} + ${JSON.stringify(item.signals)} 应得到 ${item.id || "（空）"}`);
    }
    assert.strictEqual(logic.adapterRequiresId(declared), true, "取不到 ID 就必须丢弃候选（requireId）");
    assert.strictEqual(logic.adapterRequiresId(generic), false, "通用路径没有这条约束");
    console.log("C 身份 OK");
}

{
    // —— 规范化：任意入口形态收敛到 www 的规范内容页地址 ——
    assert.strictEqual(logic.canonicalPageUrlFromAdapter(declared, ID, `https://edu.xinpianchang.com/a${ID}`),
        PAGE);
    assert.strictEqual(logic.canonicalPageUrlFromAdapter(declared, "", "https://www.xinpianchang.com/recommend"),
        "https://www.xinpianchang.com/recommend", "没有 ID 时原样退回");
    assert.strictEqual(logic.canonicalPageUrlFromAdapter(declared, ID, PAGE), PAGE, "规范地址是不动点");
    console.log("D 规范化 OK");
}

{
    // —— 抓取栏：直连流必须放行，且不要求 blob 源（[14 §5.2]）——
    assert.strictEqual(source.capture.allowDirectStream, true, "播放器给的是 http 直链");
    assert.strictEqual(source.capture.requireBlobSource, false, "不要求 blob 源");
    assert.strictEqual(source.capture.allowUnboundStream, true, "网络层裸流要进候选");
    assert.strictEqual(source.capture.unboundStreamRoles, undefined,
        "单文件完整 MP4 不得声明裸流分轨（会让 UI 走分轨合并丢音轨）");
    assert.strictEqual(source.capture.primarySelection, "current-player", "页面只有一个主播放器");
    assert.deepStrictEqual(source.capture.containers, ["video"]);

    const direct = { hasDirectSource: true, hasBlobSource: false };
    assert.strictEqual(logic.adapterAllowsCapture(declared, direct), true, "直链必须允许抓取");
    assert.strictEqual(logic.adapterAllowsCapture(declared, { hasDirectSource: false, hasBlobSource: false }), false,
        "没有任何源的容器不得上报");
    assert.strictEqual(logic.adapterAllowsCapture(declared, { hasDirectSource: false, hasBlobSource: true }), true,
        "blob 源同样允许（MSE 播放器不会误伤）");
    assert.strictEqual(logic.adapterAllowsCapture(generic, direct), false,
        "通用路径仍只认 blob 源（本适配器不改变它）");
    console.log("E 抓取栏 OK");
}

{
    // —— 裸流分轨：未声明即不分轨（全走 MIME 推断，单文件场景落为普通文件）——
    assert.strictEqual(logic.unboundStreamRoleOf(declared, "https://cdn.example/video.mp4"), "");
    assert.strictEqual(logic.unboundStreamRoleOf(declared, "https://cdn.example/audio.mp3"), "");
    console.log("F 裸流 OK");
}

console.log("Xinpianchang adapter logic OK");
