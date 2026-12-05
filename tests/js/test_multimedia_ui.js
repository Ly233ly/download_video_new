// 轮播帖子（Instagram carousel 等）的「帖子内视频」拆分与逐条下载文件名。
//
// 引擎给每个候选带 `mediaIndex`（该视频在父帖视频里的 1-based 序号）与 `mediaCount`
// （父帖视频总数），非轮播是 1/1。UI 的 `groupMediaEntries` 按这两个字段把同一条帖子
// 拆成多条「帖子内视频」：详情面板逐条给清晰度与「下载这个」按钮，底部「全部下载」
// 为每条各建一个计划；文件名在 `defaultOutputName` 基础上加 `_<index>` 防止覆盖。
// 旧候选没有这两个字段时必须退化成 1/1（界面行为与旧版完全一致），不能报错。
"use strict";

const assert = require("assert");
const path = require("path");

const logic = require(path.join(__dirname, "..", "..", "extension", "js", "eagle-bridge-ui-logic.js"));

const PAGE_URL = "https://www.instagram.com/p/Cx1y2z3AbCd/";
const GROUP_KEY = "Cx1y2z3AbCd";

function videoCandidate(overrides = {}) {
    return {
        requestId: `request-${Math.random()}`,
        tabId: 11,
        url: "https://scontent.cdninstagram.com/v/t51/media-default.mp4?e=1",
        webUrl: PAGE_URL,
        title: "作者_文案",
        type: "video/mp4",
        role: "video",
        label: "720p",
        duration: 0,
        estimatedSize: 0,
        thumbnailUrl: "https://scontent.cdninstagram.com/v/t51/cover-default.jpg",
        groupKey: GROUP_KEY,
        qualitySource: "page_hook",
        mediaIndex: 1,
        mediaCount: 1,
        ...overrides
    };
}

function carouselCandidate(index, total, overrides = {}) {
    return videoCandidate({
        requestId: `carousel-${index}`,
        url: `https://scontent.cdninstagram.com/v/t51/media-${index}.mp4?e=1`,
        thumbnailUrl: `https://scontent.cdninstagram.com/v/t51/cover-${index}.jpg`,
        mediaIndex: index,
        mediaCount: total,
        ...overrides
    });
}

{
    // A. 单视频帖子（1/1）：仍然只有一条媒体，文件名与旧版完全一致。
    const group = logic.groupCandidates([
        videoCandidate({ requestId: "single-video", duration: 12, estimatedSize: 1024 })
    ])[0];
    assert.ok(group, "single-video post must produce a candidate group");
    const entries = logic.groupMediaEntries(group);
    assert.strictEqual(entries.length, 1, "single-media post yields exactly one media entry");
    assert.strictEqual(entries[0].index, 1);
    assert.strictEqual(entries[0].total, 1);
    assert.strictEqual(entries[0].mode, "tracks", "a standalone video downloads through tracks mode");
    assert.strictEqual(entries[0].duration, 12, "single-media entry keeps its own duration");
    assert.strictEqual(entries[0].size, 1024, "single-media entry keeps its own size");
    assert.strictEqual(entries[0].thumbnailUrl, "https://scontent.cdninstagram.com/v/t51/cover-default.jpg");
    assert.strictEqual(entries[0].items.length, 1);
    const selection = logic.defaultSelectionForMedia(group, entries[0]);
    assert.strictEqual(selection.mode, "tracks");
    assert.strictEqual(selection.videoId, entries[0].items[0].id, "single media selects its only video");
    assert.ok(
        logic.validateSelection(group, selection, { desktopAvailable: true }).ok,
        "single-media selection must pass validation"
    );
    const defaultSelection = logic.createDefaultSelection(group);
    assert.strictEqual(
        logic.outputNameForMedia(group, selection, entries[0]),
        logic.defaultOutputName(group, defaultSelection),
        "total=1 keeps exactly the existing default file name"
    );
}

{
    // B. 轮播帖子（3 个视频，1/3、2/3、3/3）：拆成 3 条，各有自己的时长/大小/缩略图，
    //    文件名为 `作者_文案_1.mp4` … `作者_文案_3.mp4`（序号在扩展名之前）。
    const fixtures = [
        carouselCandidate(1, 3, { duration: 10, estimatedSize: 1000 }),
        carouselCandidate(2, 3, { duration: 20, estimatedSize: 2000 }),
        carouselCandidate(3, 3, { duration: 30, estimatedSize: 3000 })
    ];
    const group = logic.groupCandidates(fixtures)[0];
    assert.ok(group, "carousel candidates must stay in one group (same parent group key)");
    assert.strictEqual(group.items.length, 3);
    const entries = logic.groupMediaEntries(group);
    assert.strictEqual(entries.length, 3, "a 3-video carousel yields three media entries");
    assert.deepStrictEqual(entries.map(entry => entry.index), [1, 2, 3]);
    assert.deepStrictEqual(entries.map(entry => entry.total), [3, 3, 3]);
    assert.deepStrictEqual(entries.map(entry => entry.duration), [10, 20, 30], "each entry keeps its own duration");
    assert.deepStrictEqual(entries.map(entry => entry.size), [1000, 2000, 3000], "each entry keeps its own size");
    assert.deepStrictEqual(
        entries.map(entry => entry.thumbnailUrl),
        [
            "https://scontent.cdninstagram.com/v/t51/cover-1.jpg",
            "https://scontent.cdninstagram.com/v/t51/cover-2.jpg",
            "https://scontent.cdninstagram.com/v/t51/cover-3.jpg"
        ],
        "each entry keeps its own thumbnail"
    );
    const names = [];
    for (const entry of entries) {
        assert.strictEqual(entry.items.length, 1, "each media entry only owns its own candidates");
        assert.strictEqual(entry.mode, "tracks");
        const selection = logic.defaultSelectionForMedia(group, entry);
        assert.strictEqual(selection.mode, "tracks");
        assert.strictEqual(selection.videoId, entry.items[0].id, "each entry selects its own video");
        assert.ok(
            logic.validateSelection(group, selection, { desktopAvailable: true }).ok,
            `carousel entry ${entry.index} selection must pass validation`
        );
        const name = logic.outputNameForMedia(group, selection, entry);
        assert.ok(name.endsWith(`_${entry.index}.mp4`), `carousel entry ${entry.index} name must carry the index`);
        names.push(name);
    }
    assert.deepStrictEqual(names, ["作者_文案_1.mp4", "作者_文案_2.mp4", "作者_文案_3.mp4"]);
}

{
    // C. 旧候选（无 mediaIndex/mediaCount）：退化为 1/1，视频 + 音频仍是一个 tracks 媒体。
    const legacyVideo = videoCandidate({
        requestId: "legacy-video",
        url: "https://scontent.cdninstagram.com/v/t51/legacy/video.mp4?e=1",
        duration: 33,
        estimatedSize: 1500
    });
    delete legacyVideo.mediaIndex;
    delete legacyVideo.mediaCount;
    const legacyAudio = {
        requestId: "legacy-audio",
        tabId: 11,
        url: "https://scontent.cdninstagram.com/v/t51/legacy/audio.m4a?e=1",
        webUrl: PAGE_URL,
        title: "作者_文案",
        type: "audio/mp4",
        role: "audio",
        duration: 33,
        estimatedSize: 500,
        groupKey: GROUP_KEY,
        qualitySource: "page_hook"
    };
    const group = logic.groupCandidates([legacyVideo, legacyAudio])[0];
    const entries = logic.groupMediaEntries(group);
    assert.strictEqual(entries.length, 1, "legacy candidates without mediaIndex/mediaCount degrade to 1/1");
    assert.strictEqual(entries[0].index, 1);
    assert.strictEqual(entries[0].total, 1);
    assert.strictEqual(entries[0].mode, "tracks");
    assert.strictEqual(entries[0].items.length, 2, "video + audio stay together as one media");
    assert.strictEqual(entries[0].size, 2000, "legacy media size sums the selected tracks");
    assert.strictEqual(entries[0].duration, 33);
    const selection = logic.defaultSelectionForMedia(group, entries[0]);
    assert.strictEqual(selection.mode, "tracks");
    assert.ok(selection.videoId && selection.audioId);
    assert.strictEqual(logic.outputNameForMedia(group, selection, entries[0]), "作者_文案.mp4");
}

{
    // D. 没有组 / 空组：返回空数组而不是抛错（详情面板直接调用这个函数）。
    assert.deepStrictEqual(logic.groupMediaEntries(null), []);
    assert.deepStrictEqual(logic.groupMediaEntries({}), []);
    assert.deepStrictEqual(logic.groupMediaEntries({ items: [] }), []);
}

console.log("test_multimedia_ui.js: ok");
