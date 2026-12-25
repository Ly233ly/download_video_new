/*
 * 弹窗列表控件（搜索框 / 排序开关 / 清空 / 其它标签页 / 捕获与侧边栏）的纯逻辑回归。
 *
 * 弹窗本体（extension/js/eagle-bridge-ui.js）依赖真实 DOM 与 chrome API，Node 里不能直接
 * require；这里只断言它依赖的 ui-logic 纯函数：
 *   - `matchesTextQuery`：新增导出，供组级命中判据复用；
 *   - `groupMatchesTextQuery`：新增导出——组自身的标题 / 来源域名 / 清晰度标签命中，
 *     或组内任一条目命中；只读，不改动原始候选集合（`filterCandidates` 会丢掉
 *     无地址/不支持的候选，因此搜索不走它）。
 * 真实弹窗里的行为（120ms 去抖、Esc 清空、标签页跳转、侧边栏手势）由主会话真机验证。
 */
"use strict";

const assert = require("assert");
const path = require("path");

const logic = require(path.resolve(__dirname, "..", "..", "extension", "js", "eagle-bridge-ui-logic.js"));

function candidate(overrides = {}) {
    return {
        requestId: overrides.requestId || `request-${Math.random()}`,
        tabId: 9,
        url: "https://media.example/video.m4s",
        webUrl: "https://www.example.com/watch?v=1",
        title: "城市之光",
        ext: "m4s",
        type: "video/mp4",
        role: "video",
        label: "1080P",
        codec: "avc1.640028",
        width: 1920,
        height: 1080,
        duration: 120,
        groupKey: "key-1",
        estimatedSize: 1000,
        ...overrides
    };
}

{
    // A. 新增导出必须存在（搜索的命中判据复用它们）。
    assert.strictEqual(typeof logic.matchesTextQuery, "function",
        "matchesTextQuery must be exported for group-level search");
    assert.strictEqual(typeof logic.groupMatchesTextQuery, "function",
        "groupMatchesTextQuery must be exported");
}

{
    // B. 条目级命中：大小写不敏感的子串（不是正则）。
    const item = logic.normalizeCandidate(candidate(), 0);
    assert.ok(logic.matchesTextQuery(item, "城市"), "title substring must match");
    assert.ok(logic.matchesTextQuery(item, "1080p"), "label match must be case-insensitive");
    assert.ok(logic.matchesTextQuery(item, "media.example"), "url host must match");
    assert.ok(!logic.matchesTextQuery(item, "不存在的关键词"), "unrelated query must not match");
}

{
    // C. 组级命中：组自身字段或组内任一条目命中即保留整组；查询为空不过滤。
    const groups = logic.groupCandidates([
        candidate({ requestId: "v1080", label: "1080P", height: 1080 }),
        candidate({
            requestId: "a192",
            role: "audio",
            type: "audio/mp4",
            ext: "m4a",
            label: "192K",
            codec: "mp4a.40.2",
            bitrate: 192000,
            url: "https://media.example/audio.m4a"
        })
    ]);
    assert.strictEqual(groups.length, 1, "one explicit groupKey must form one group");
    const group = groups[0];
    const itemCount = group.items.length;

    assert.strictEqual(logic.groupMatchesTextQuery(group, ""), true, "empty query must not filter");
    assert.strictEqual(logic.groupMatchesTextQuery(group, "   "), true, "blank query must not filter");
    assert.ok(logic.groupMatchesTextQuery(group, group.title), "group title must match");
    assert.ok(logic.groupMatchesTextQuery(group, "192k"), "an item label inside the group must match");
    assert.ok(!logic.groupMatchesTextQuery(group, "zzz-not-present"), "unrelated query must not match");
    assert.strictEqual(group.items.length, itemCount, "group-level matching must not mutate the group");
}

{
    // D. 组自身字段命中（组内条目都不命中时仍保留该组），以及空组/空值的安全兜底。
    const item = logic.normalizeCandidate(candidate({
        requestId: "only-item",
        title: "条目标题",
        label: "480P",
        url: "https://cdn.other/clip.mp4"
    }), 0);
    const group = {
        title: "合集标题",
        sourceDomain: "videos.example",
        playbackQuality: "720p",
        availableQualities: ["1080p", "720p"],
        items: [item]
    };
    assert.ok(logic.groupMatchesTextQuery(group, "合集"), "group title alone must keep the group");
    assert.ok(logic.groupMatchesTextQuery(group, "videos.example"), "group source domain alone must keep the group");
    assert.ok(logic.groupMatchesTextQuery(group, "720p"), "group playback quality alone must keep the group");
    assert.ok(logic.groupMatchesTextQuery(group, "条目"), "an item inside the group must keep the group");
    assert.ok(!logic.groupMatchesTextQuery(group, "zzz-not-present"), "unrelated query must drop the group");
    assert.strictEqual(logic.groupMatchesTextQuery(null, ""), true, "null group with empty query must not throw");
    assert.strictEqual(logic.groupMatchesTextQuery(null, "x"), false, "null group must not match");
    assert.strictEqual(logic.groupMatchesTextQuery({ title: "A", items: [] }, "zzz"), false,
        "a group without matching fields or items must not match");
}
