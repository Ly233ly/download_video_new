// 页面声明通道（pageData.streams / pageData.hooks）产出的候选带 `resolver: "page"`，
// 但地址是真实媒体。UI 曾经把它当"待解析的页面地址"，用 `isSupportedPageResolverCandidate`
// 的"内容页必须带数字 ID"规则整条丢掉——2026-12-05 实测 Behance 页内嵌 Vimeo 与
// Adobe CCV 的清单候选因此全部消失，popup 里只剩被隐藏的分片，用户看到"什么都抓不到"。
// 这里锁住区分：声明媒体按扩展名/MIME/qualitySource 判型，页面占位仍按内容页规则过滤。
"use strict";

const assert = require("assert");
const path = require("path");

const logic = require(path.join(__dirname, "..", "..", "extension", "js", "eagle-bridge-ui-logic.js"));

function candidate(overrides = {}) {
    return {
        requestId: `request-${Math.random()}`,
        tabId: 5,
        url: "https://cdn.example/video.m3u8",
        webUrl: "https://www.behance.net/gallery/210339353/Bringing-Popular-Brands-To-Life",
        title: "Bringing Popular Brands To Life",
        type: "video/mp4",
        role: "video",
        label: "最高 2160p",
        duration: 31,
        groupKey: "1020129780",
        estimatedSize: 0,
        ...overrides
    };
}

{
    // A. 声明通道的 HLS 候选：不是页面占位，必须成组且可见。
    const declared = candidate({
        requestId: "page-data-1020129780:video:2",
        url: "https://skyfire.vimeocdn.com/1796407443-0xabc/psid=c797/v2/playlist/av/primary/prot/cXNyPTE/playlist.m3u8?locale=en&pathsig=8c95&rh=2pqP9f&sf=fmp4",
        resolver: "page",
        qualitySource: "page_data"
    });
    const group = logic.groupCandidates([declared])[0];
    assert.ok(group, "declared pageData candidate must not be dropped as a page placeholder");
    assert.strictEqual(group.manifests.length, 1, "m3u8 declared address is a manifest");
    assert.strictEqual(group.manifests[0].kind, "hls");
    assert.strictEqual(group.segmentOnly, false);
    const partition = logic.partitionGroups([group]);
    assert.strictEqual(partition.visible.length, 1, "manifest group stays visible in the popup");
}

{
    // B. 回放/旧数据没有 qualitySource：地址后缀本身足以证明是媒体。
    const replay = candidate({
        requestId: "page-data-replay",
        url: "https://cdn.example/video/master.m3u8?token=signed",
        resolver: "page"
    });
    const group = logic.groupCandidates([replay])[0];
    assert.ok(group, "media-suffixed URL must not be treated as a page placeholder");
    assert.strictEqual(group.manifests.length, 1);
}

{
    // C. 页面占位候选仍是 resolver，并且在同标签页已有真实媒体时被收敛掉。
    const placeholder = candidate({
        requestId: "generic-page-resolver",
        url: "https://www.behance.net/gallery/210339353/",
        webUrl: "https://www.behance.net/",
        title: "内容页视频",
        groupKey: "frame-0:page:player-36hh38",
        resolver: "page",
        label: "页面视频 · 最佳可用"
    });
    const manifest = candidate({
        requestId: "page-data-manifest",
        url: "https://cdn.example/stream/master.m3u8",
        resolver: "page",
        qualitySource: "page_data"
    });
    const groups = logic.groupCandidates([placeholder, manifest]);
    assert.strictEqual(groups.length, 2, "placeholder and real media form separate groups");
    const placeholderGroup = groups.find(item => item.items.some(entry => entry.kind === "resolver"));
    assert.ok(placeholderGroup, "page URL keeps resolver kind");
    assert.strictEqual(placeholderGroup.items[0].kind, "resolver");
    const partition = logic.partitionGroups(groups);
    assert.strictEqual(partition.visible.length, 1, "resolver-only group is folded away when real media exists");
    assert.strictEqual(partition.hiddenResolverCount, 1);
}

{
    // D. 非内容页的页面占位（没有数字 ID）依旧不得进入候选。
    const stale = candidate({
        requestId: "stale-feed",
        url: "https://www.behance.net/",
        title: "首页",
        resolver: "page",
        groupKey: ""
    });
    assert.deepStrictEqual(logic.groupCandidates([stale]), [], "feed/home pages are not a resolution target");
}

console.log("test_declared_media_kind.js: ok");
