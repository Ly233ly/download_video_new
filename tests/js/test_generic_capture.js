"use strict";

/*
 * 未适配站点的通用捕获契约（2026-12-19）。
 *
 * 背景：后台嗅探（`background.js` 的 `findMedia`）本来就是通用的，候选也全量推给弹窗；
 * 未适配站点「抓不到」的真正原因在分组层——它把「没有播放器归属」整类当成传输分片隐藏，
 * 外加页面占位候选只认纯数字内容 ID。本文件锁住放宽后的判据：
 *   A. 未归属但**结构完整**的媒体（完整容器 / 清单 / 有时长）是候选，可提交；
 *   B. 结构上不完整的裸请求（`.m4s`/`.ts`、固定字节区间、无扩展名、无时长小文件）仍是分片；
 *   C. 已绑定播放器的候选行为一字不变；
 *   D. 页面占位：末段不透明 ID 或 ID 查询参数放行，纯字母路径段与列表页仍然拒绝。
 */

const assert = require("assert");
const path = require("path");

const logic = require(path.resolve(__dirname, "..", "..", "extension", "js", "eagle-bridge-ui-logic.js"));

function unbound(overrides = {}) {
    return {
        requestId: overrides.requestId || `unbound-${Math.random()}`,
        tabId: 7,
        webUrl: "https://unadapted.example/watch",
        title: "未适配站点",
        groupKey: "",
        role: undefined,
        type: "video/mp4",
        unboundPageMedia: true,
        ...overrides
    };
}

function groupOf(candidate) {
    return logic.groupCandidates([candidate])[0];
}

function visibleCount(candidate) {
    return logic.partitionGroups(logic.groupCandidates([candidate])).visible.length;
}

// A. 未归属但结构完整的媒体：可见、可提交、整组标记为未归属。
{
    for (const complete of [
        { url: "https://cdn.example/v/full.mp4", ext: "mp4", estimatedSize: 18_100_000, duration: 223 },
        { url: "https://cdn.example/v/full.webm", ext: "webm", type: "video/webm", estimatedSize: 4_000_000, duration: 0 },
        { url: "https://cdn.example/v/audio.m4a", ext: "m4a", type: "audio/mp4", estimatedSize: 2_000_000, duration: 0 },
        { url: "https://cdn.example/v/master.m3u8", ext: "m3u8", type: "application/vnd.apple.mpegurl", estimatedSize: 0, duration: 0 },
        { url: "https://cdn.example/v/manifest.mpd", ext: "mpd", type: "application/dash+xml", estimatedSize: 0, duration: 0 }
    ]) {
        const group = groupOf(unbound(complete));
        assert.strictEqual(group.segmentOnly, false, `complete unbound media must be a candidate: ${complete.url}`);
        assert.strictEqual(group.unboundOnly, true, `unbound groups must stay marked: ${complete.url}`);
        assert.strictEqual(visibleCount(unbound(complete)), 1, `complete unbound media must be visible: ${complete.url}`);
        const verdict = logic.validateSelection(group, logic.createDefaultSelection(group), { desktopAvailable: true });
        assert.strictEqual(verdict.ok, true, `complete unbound media must be downloadable: ${complete.url} (${verdict.code})`);
    }
}

// B. 结构上不完整的裸请求：仍是传输分片，默认隐藏且不可提交。
{
    for (const fragment of [
        { url: "https://cdn.example/v/seg.m4s", ext: "m4s", estimatedSize: 2_000_000, duration: 0 },
        { url: "https://cdn.example/v/seg.ts", ext: "ts", estimatedSize: 2_000_000, duration: 0 },
        { url: "https://cdn.example/v/clip.mp4?bytestart=886&byteend=173864", ext: "mp4", estimatedSize: 172_979, duration: 0 },
        { url: "https://cdn.example/videoplayback?id=abc", ext: "", estimatedSize: 50_000_000, duration: 0 },
        { url: "https://cdn.example/v/probe.m4a", ext: "m4a", estimatedSize: 7 * 1024, duration: 0 }
    ]) {
        const group = groupOf(unbound(fragment));
        assert.strictEqual(group.segmentOnly, true, `an incomplete unbound request must stay a fragment: ${fragment.url}`);
        assert.strictEqual(visibleCount(unbound(fragment)), 0, `fragments stay hidden by default: ${fragment.url}`);
        const verdict = logic.validateSelection(group, logic.createDefaultSelection(group), { desktopAvailable: true });
        assert.strictEqual(verdict.code, "segment_only", `fragments must never be submitted: ${fragment.url}`);
    }
}

// C. 已绑定播放器的候选：判据一字不变（`.m4s` 仍是分片，组不会被标成未归属）。
{
    const bound = {
        requestId: "bound-m4s",
        tabId: 7,
        url: "https://cdn.example/v/seg.m4s",
        webUrl: "https://unadapted.example/watch",
        title: "已绑定",
        groupKey: "frame-0:player",
        role: undefined,
        type: "video/mp4",
        ext: "m4s",
        estimatedSize: 2_000_000,
        duration: 91
    };
    const group = groupOf(bound);
    assert.strictEqual(group.segmentOnly, true, "bound transport fragments keep their existing verdict");
    assert.strictEqual(group.unboundOnly, false, "a bound group must never be marked as unbound");
}

// D. 页面占位：内容页形态放宽到不透明 ID 与 ID 查询参数，列表页仍然拒绝。
{
    const placeholder = url => ({
        requestId: `page-${url}`,
        tabId: 7,
        url,
        webUrl: "https://unadapted.example/",
        title: "内容页",
        groupKey: "page:player",
        resolver: "page",
        role: "video",
        duration: 76
    });
    for (const accepted of [
        "https://unadapted.example/video/7523401234567890123",
        "https://unadapted.example/shorts/QCZrgDgM6Ic",
        "https://unadapted.example/p/Da9rBuVjAGK",
        "https://unadapted.example/watch?v=QCZrgDgM6Ic"
    ]) {
        const groups = logic.groupCandidates([placeholder(accepted)]);
        assert.strictEqual(groups.length, 1, `a content permalink must stay eligible: ${accepted}`);
        const verdict = logic.validateSelection(groups[0], logic.createDefaultSelection(groups[0]), { desktopAvailable: true });
        assert.strictEqual(verdict.ok, true, `a content permalink must be submittable: ${accepted} (${verdict.code})`);
        assert.strictEqual(verdict.resolver, "page");
    }
    for (const rejected of [
        "https://unadapted.example/",
        "https://unadapted.example/feed",
        "https://unadapted.example/explore",
        "https://unadapted.example/user/profile",
        "https://unadapted.example/watch",
        "https://unadapted.example/search?q=iphone15"
    ]) {
        assert.strictEqual(logic.groupCandidates([placeholder(rejected)]).length, 0, `a non-content page must not become a resolver candidate: ${rejected}`);
    }
}

console.log("test_generic_capture.js: ok");
