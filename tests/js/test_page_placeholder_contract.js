/*
 * 页面占位候选的判型、折叠与提交契约（2026-12-09 抖音实测回归）。
 *
 * 背景：抖音精选页一次捕获 14 条候选，popup 显示 10 张卡片，其中
 *   - 3 张是 `<video>` 元素的页面占位（`qualitySource: "desktop_page_resolver"`），
 *   - 6 张是无身份的 CDN 分片（已由 background 按 `ignoreUnboundStream` 拦截），
 *   - 只有 1 张是能正常下载的直链双轨。
 * 三个原因里有两个在这一层：
 *   1. `declaredQualitySource` 用 `startsWith("page_")` 判"声明媒体"。注意这条对现有
 *      取值**没有实际影响**（`desktop_page_resolver` 本来就不以 `page_` 开头），
 *      改成精确白名单是防御性收窄，防止以后新增 `page_*` 占位通道再被误判；
 *   2. 信息流卡片（`catalogItem: true`）的页面占位没有"同一内容"的身份判定，
 *      即使同页已有该视频的直链也会再占一张卡——这才是 10 张卡的主因。
 *
 * 本测试用站点无关的数字内容 ID 锁定行为：同 ID 才折叠，不同 ID 保留。
 */
"use strict";

const assert = require("assert");
const fs = require("fs");
const path = require("path");
const vm = require("vm");

const root = path.resolve(__dirname, "..", "..");
const logic = require(path.join(root, "extension", "js", "eagle-bridge-ui-logic.js"));

const AWEME_A = "7705025228241472768";
const AWEME_B = "7710595187986173234";

function directVideo() {
    return {
        requestId: "hook-media-a",
        tabId: 3,
        url: "https://v95-web-sz.douyinvod.com/abc/video/tos/cn/media-video-hvc1/?a=6383",
        webUrl: "https://www.douyin.com/jingxuan",
        title: "示例视频",
        type: "video/mp4",
        role: "video",
        groupKey: `frame-0:${AWEME_A}`,
        frameId: 0,
        estimatedSize: 24_000_000
    };
}

function pagePlaceholder(awemeId, extra = {}) {
    return {
        requestId: `page-resolver-${awemeId}`,
        tabId: 3,
        url: `https://www.douyin.com/video/${awemeId}`,
        webUrl: "https://www.douyin.com/jingxuan",
        title: "示例视频",
        type: "video/mp4",
        role: "video",
        resolver: "page",
        qualitySource: "desktop_page_resolver",
        label: "页面已加载 · 最佳可用",
        groupKey: `page:player-${awemeId.slice(-6)}`,
        estimatedSize: 0,
        ...extra
    };
}

{
    // A. `desktop_page_resolver` 是页面占位，不是"声明媒体"：必须保持 resolver 判型。
    const group = logic.groupCandidates([pagePlaceholder(AWEME_A)])[0];
    assert.ok(group, "page placeholder must survive candidate filtering");
    assert.strictEqual(group.items[0].kind, "resolver", "desktop_page_resolver must be judged as a page placeholder");
    assert.strictEqual(group.items[0].resolver, "page");
}

{
    // B. 声明通道（page_data）的地址是媒体本体，不能被当成页面占位丢掉。
    const declared = {
        requestId: "page-data-video",
        tabId: 3,
        url: "https://v26-web.douyinvod.com/video/tos/cn/media-video-hvc1/?a=6383",
        webUrl: "https://www.douyin.com/video/1",
        title: "页面声明",
        type: "video/mp4",
        role: "video",
        resolver: "page",
        qualitySource: "page_data",
        groupKey: "declared-1",
        estimatedSize: 1
    };
    const group = logic.groupCandidates([declared])[0];
    assert.ok(group, "declared media must not be dropped");
    assert.strictEqual(group.videos.length, 1, "declared address stays a real video");
}

{
    // C. 普通页面占位：同页已有真实媒体时折叠（原行为）。
    const groups = logic.groupCandidates([
        directVideo(),
        pagePlaceholder(AWEME_A, { catalogItem: false })
    ]);
    const partition = logic.partitionGroups(groups);
    assert.strictEqual(partition.visible.length, 1, "plain placeholder folds when real media exists");
    assert.strictEqual(partition.hiddenResolverCount, 1);
}

{
    // D. 信息流卡片（catalogItem）与直链同 ID：是同一内容的重复占位，折叠。
    const groups = logic.groupCandidates([
        directVideo(),
        pagePlaceholder(AWEME_A, { catalogItem: true })
    ]);
    assert.strictEqual(groups.length, 2);
    const partition = logic.partitionGroups(groups);
    assert.strictEqual(partition.visible.length, 1, "catalog placeholder with the same content id is redundant");
    assert.strictEqual(partition.hiddenResolverCount, 1);
}

{
    // E. 信息流卡片与直链不同 ID：是另一个视频的入口，必须保留。
    const groups = logic.groupCandidates([
        directVideo(),
        pagePlaceholder(AWEME_B, { catalogItem: true })
    ]);
    const partition = logic.partitionGroups(groups);
    assert.strictEqual(partition.visible.length, 2, "a different catalog item must stay visible");
    assert.strictEqual(partition.hiddenResolverCount, 0);
}

function bridgeSlice() {
    const source = fs.readFileSync(path.join(root, "extension", "js", "eagle-bridge.js"), "utf8");
    const start = source.indexOf("function eagleBridgeSafeExtension(");
    const end = source.indexOf("function eagleBridgeUploadKey(");
    assert.ok(start > 0 && end > start, "bridge slice boundaries must exist");
    return source.slice(start, end);
}

(async () => {
    {
        // F. 提交契约：整组页面占位 → 直接声明 `mediaKind: "page"`，并带上当前站点 Cookie。
        let submitted = null;
        let cookieQueryUrl = "";
        const context = {
            URL,
            console,
            EAGLE_BRIDGE_UPLOAD_TRACKS: ["main", "video", "audio"],
            chrome: {
                cookies: {
                    getAll: async ({ url }) => {
                        cookieQueryUrl = url;
                        return [
                            { name: "ttwid", value: "1%7Cabc" },
                            { name: "passport_csrf_token", value: "xyz" }
                        ];
                    }
                }
            },
            eagleBridgeApi: async (_path, options) => {
                submitted = JSON.parse(options.body);
                return { id: "p_test", status: "queued" };
            },
            async eagleBridgeUpdateState() {}
        };
        vm.createContext(context);
        vm.runInContext(bridgeSlice(), context);

        await context.eagleBridgeCreatePlan([pagePlaceholder(AWEME_A)], { importToEagle: false });

        assert.strictEqual(submitted.mediaKind, "page", "page placeholders must declare mediaKind=page up front");
        assert.strictEqual(submitted.pageUrl, `https://www.douyin.com/video/${AWEME_A}`);
        assert.strictEqual(cookieQueryUrl, `https://www.douyin.com/video/${AWEME_A}`);
        assert.strictEqual(submitted.runtimeHeaders[0].cookie, "ttwid=1%7Cabc; passport_csrf_token=xyz");
        // Cookie 只出现在 runtimeHeaders，绝不混进 streams。
        assert.strictEqual(submitted.streams[0].cookie, undefined);
    }

    {
        // G. 直链提交不带站点 Cookie，也不声明 page（避免把登录凭据发给 CDN）。
        let submitted = null;
        let cookieAsked = false;
        const context = {
            URL,
            console,
            EAGLE_BRIDGE_UPLOAD_TRACKS: ["main", "video", "audio"],
            chrome: {
                cookies: {
                    getAll: async () => {
                        cookieAsked = true;
                        return [{ name: "secret", value: "1" }];
                    }
                }
            },
            eagleBridgeApi: async (_path, options) => {
                submitted = JSON.parse(options.body);
                return { id: "p_direct", status: "queued" };
            },
            async eagleBridgeUpdateState() {}
        };
        vm.createContext(context);
        vm.runInContext(bridgeSlice(), context);

        const direct = directVideo();
        direct.requestHeaders = { referer: "https://www.douyin.com/" };
        await context.eagleBridgeCreatePlan([direct], { importToEagle: false });

        assert.strictEqual(submitted.mediaKind, undefined, "direct media keeps the shape inference");
        assert.strictEqual(cookieAsked, false, "direct media must not query site cookies");
        assert.strictEqual(submitted.runtimeHeaders[0].cookie, undefined);
    }

    console.log("test_page_placeholder_contract.js: ok");
})().catch(error => {
    console.error(error);
    process.exit(1);
});
