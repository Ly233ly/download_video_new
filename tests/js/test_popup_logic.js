"use strict";

/*
 * 候选归组、选择与任务模型的跨站点回归。
 *
 * 迁移说明（对照 07 §7 `AD-1`~`AD-9` 与 §2）：
 *   - `validateSelection` 的选项从 `{ paired }` 改为 `{ desktopAvailable }`，
 *     失败码从 `not_paired` 改为 `desktop_unavailable`（AD-1/AD-2）；
 *   - `deliveryCapabilities` 读 `{ connection, desktopAvailable, eagleAvailable }`；
 *   - `replaceScrollableContent()` 已删除（它正是 P-102 禁止的整体重建），
 *     改用虚拟列表的行复用；只保留滚动位置相关的纯计算工具；
 *   - 站点专用解析（Instagram / 抖音 / Vimeo）已按 §2 移出扩展包，
 *     相关断言改写为**站点无关的等价断言**，覆盖强度不降低。
 */

const assert = require("assert");
const path = require("path");
const { performance } = require("perf_hooks");
const logic = require(path.resolve(__dirname, "..", "..", "extension", "js", "eagle-bridge-ui-logic.js"));

function candidate(overrides = {}) {
    return {
        requestId: overrides.requestId || `request-${Math.random()}`,
        tabId: 9,
        url: overrides.url || "https://media.example/video.m4s",
        webUrl: "https://www.bilibili.com/video/BV1test",
        title: "城市之光 - 哔哩哔哩",
        ext: "m4s",
        type: "video/mp4",
        role: "video",
        label: "1080P",
        codec: "avc1.640028",
        width: 1920,
        height: 1080,
        duration: 120,
        groupKey: "BV1test:123",
        estimatedSize: 1000,
        ...overrides
    };
}

{
    const groups = logic.groupCandidates([
        candidate({ requestId: "v720", label: "720P", height: 720, estimatedSize: 600 }),
        candidate({ requestId: "v1080", label: "1080P", height: 1080, estimatedSize: 900 }),
        candidate({ requestId: "a64", role: "audio", type: "audio/mp4", label: "64K", codec: "mp4a.40.2", bitrate: 64000, estimatedSize: 100 }),
        candidate({ requestId: "a192", role: "audio", type: "audio/mp4", label: "192K", codec: "mp4a.40.2", bitrate: 192000, estimatedSize: 200 }),
        candidate({ requestId: "szh", role: "subtitle", type: "text/vtt", ext: "vtt", language: "zh-CN", label: "简体中文", url: "https://media.example/zh-CN.vtt" })
    ]);
    assert.strictEqual(groups.length, 1, "explicit Bilibili streams must form one content group");
    const selection = logic.createDefaultSelection(groups[0]);
    assert.strictEqual(selection.videoId, "9:v1080", "highest video quality should be recommended");
    assert.strictEqual(selection.audioId, "9:a192", "highest audio bitrate should be recommended");
    selection.subtitleIds = ["9:szh"];
    const selected = logic.selectedCandidates(groups[0], selection);
    assert.deepStrictEqual(selected.map(item => item.kind), ["video", "audio", "subtitle"], "checked subtitles must enter the download plan");
    assert.strictEqual(logic.groupSummary(groups[0], selection), "1080P + 192K");
    const validation = logic.validateSelection(groups[0], selection, { desktopAvailable: true, importToEagle: true });
    assert.strictEqual(validation.ok, true);
    assert.strictEqual(validation.outputContainer, "mp4");
    assert.strictEqual(validation.route, "desktop", "every selected media type must use the desktop downloader");
}

{
    const sharedUrl = "https://rr1---sn.example.googlevideo.com/videoplayback";
    const group = logic.groupCandidates([
        candidate({ requestId: "yt-271", webUrl: "https://www.youtube.com/watch?v=test", title: "YouTube catalog", groupKey: "youtube:test", streamId: "271", role: "video", label: "1440p", codec: "vp9", width: 2560, height: 1440, url: `${sharedUrl}?itag=271` }),
        candidate({ requestId: "yt-137", webUrl: "https://www.youtube.com/watch?v=test", title: "YouTube catalog", groupKey: "youtube:test", streamId: "137", role: "video", label: "1080p", codec: "avc1.640028", width: 1920, height: 1080, url: `${sharedUrl}?itag=137` }),
        candidate({ requestId: "yt-251", webUrl: "https://www.youtube.com/watch?v=test", title: "YouTube catalog", groupKey: "youtube:test", streamId: "251", role: "audio", type: "audio/webm", ext: "weba", label: "160K", codec: "opus", bitrate: 160000, url: `${sharedUrl}?itag=251` })
    ])[0];
    assert.strictEqual(group.videos.length, 2, "different YouTube itags on one CDN path must remain separate quality choices");
    assert.strictEqual(group.audios.length, 1);
    assert.strictEqual(group.videos[0].label, "1440p");
    assert.strictEqual(logic.outputContainer(group, logic.createDefaultSelection(group)), "mkv", "VP9 plus Opus must use a compatible MKV container");
}

{
    const candidates = [{ id: "first" }, { id: "second" }];
    const calls = [];
    const resolved = logic.resolveRawItems(candidates, function (candidate) {
        calls.push([...arguments]);
        return { id: candidate.id };
    });
    assert.deepStrictEqual(resolved, [{ id: "first" }, { id: "second" }]);
    assert.strictEqual(calls.every(call => call.length === 1), true, "raw item resolver must not receive Array.map index/array arguments");
}

{
    const groups = logic.groupCandidates([
        candidate({ requestId: "video-one", groupKey: "BV1:1" }),
        candidate({ requestId: "audio-two", groupKey: "BV2:2", role: "audio", type: "audio/mp4" })
    ]);
    assert.strictEqual(groups.length, 2, "different explicit content IDs must never be merged");
}

{
    const groups = logic.groupCandidates([
        candidate({ requestId: "plain-video", groupKey: "", role: undefined, duration: 0, type: "video/mp4" }),
        candidate({ requestId: "plain-audio", groupKey: "", role: undefined, duration: 0, type: "audio/mp4", url: "https://media.example/audio.m4a" })
    ]);
    assert.strictEqual(groups.length, 2, "unrelated generic direct resources must stay isolated");
}

{
    const rangeToken = Buffer.from("range=9207009-13484176").toString("base64url");
    const rangeFragment = candidate({
        requestId: "fixed-range-mp4",
        groupKey: "frame-0:embedded-player",
        role: undefined,
        duration: 0,
        ext: "mp4",
        type: "video/mp4",
        url: `https://media.example/v2/range/prot/${rangeToken}/avf/video-id.mp4`,
        _size: 4_277_168
    });
    const rangeOnlyGroup = logic.groupCandidates([rangeFragment])[0];
    assert.strictEqual(rangeOnlyGroup.segmentOnly, true, "a fixed byte-range MP4 URL must not be presented as a complete video");
    assert.strictEqual(
        logic.validateSelection(rangeOnlyGroup, logic.createDefaultSelection(rangeOnlyGroup), { desktopAvailable: true }).code,
        "segment_only",
        "a fixed byte-range MP4 URL must be blocked before plan creation"
    );

    const manifestGroup = logic.groupCandidates([
        rangeFragment,
        candidate({
            requestId: "complete-manifest",
            groupKey: "frame-0:embedded-player",
            role: undefined,
            duration: 40,
            ext: "m3u8",
            type: "application/vnd.apple.mpegurl",
            url: "https://media.example/v2/playlist/av/primary/playlist.m3u8"
        })
    ])[0];
    assert.strictEqual(manifestGroup.items.length, 1, "a complete manifest must hide fixed byte-range MP4 fragments from version choices");
    assert.strictEqual(manifestGroup.manifests.length, 1);
}

{
    const youtubeRange = candidate({
        requestId: "youtube-range-probe",
        webUrl: "https://www.youtube.com/watch?v=pIzs1qe-aBc",
        title: "Octane for Houdini - All About Instancing - YouTube",
        groupKey: "",
        role: undefined,
        duration: 0,
        ext: "mp4",
        type: "audio/mp4",
        url: "https://rr1---sn.example.googlevideo.com/videoplayback?itag=140&range=0-7134&clen=50000000",
        _size: 50_000_000
    });
    const group = logic.groupCandidates([youtubeRange])[0];
    assert.strictEqual(group.segmentOnly, true, "an explicit URL byte range stays a transport fragment even when Content-Range reports the full file size");

    const tinyProbe = candidate({
        requestId: "youtube-tiny-audio-probe",
        webUrl: "https://www.youtube.com/watch?v=pIzs1qe-aBc",
        title: "YouTube",
        groupKey: "",
        role: undefined,
        duration: 0,
        ext: "m4a",
        type: "audio/mp4",
        url: "https://www.youtube.com/player-audio-probe",
        _size: 7 * 1024
    });
    assert.strictEqual(logic.groupCandidates([tinyProbe])[0].segmentOnly, true, "tiny ungrouped media probes must stay out of the default content list");
}

{
    const instagramFragment = candidate({
        requestId: "instagram-byte-fragment",
        webUrl: "https://www.instagram.com/",
        title: "Instagram",
        groupKey: "",
        role: undefined,
        duration: 0,
        ext: "mp4",
        type: "video/mp4",
        url: "https://scontent-dfw5-2.cdninstagram.com/o1/v/t2/f2/m367/video.mp4?token=signed&bytestart=886&byteend=173864",
        _size: 172_979
    });
    const group = logic.groupCandidates([instagramFragment])[0];
    assert.strictEqual(group.segmentOnly, true, "bytestart/byteend requests are transport fragments, not complete Instagram videos");
    assert.strictEqual(
        logic.validateSelection(group, logic.createDefaultSelection(group), { desktopAvailable: true }).code,
        "segment_only",
        "raw Instagram byte fragments must never reach the desktop downloader"
    );
}

{
    const pageResolver = candidate({
        requestId: "generic-page-resolver",
        url: "https://example.com/video/2078821500099125405",
        webUrl: "https://example.com/",
        title: "内容页视频",
        groupKey: "page:content:2078821500099125405",
        resolver: "page",
        role: "video",
        label: "最佳可用",
        duration: 10.4,
        estimatedSize: 0
    });
    const group = logic.groupCandidates([pageResolver])[0];
    const selection = logic.createDefaultSelection(group);
    assert.strictEqual(selection.mode, "resolver");
    assert.strictEqual(selection.quality, "", "generic page resolution does not invent quality levels");
    const validation = logic.validateSelection(group, selection, { desktopAvailable: true });
    assert.strictEqual(validation.ok, true, "a stable content permalink must be eligible for desktop page resolution");
    assert.strictEqual(validation.resolver, "page");
    assert.match(logic.groupSummary(group, selection), /本机解析/);
}

{
    // 旧版这里断言站点专用的"旧抖音信息流解析候选必须消失"。改写为站点无关的
    // 等价断言：**不是内容页**的 page 解析候选一律不得进入候选组。
    const staleFeedResolver = candidate({
        requestId: "stale-feed-resolver",
        url: "https://example.com/jingxuan",
        webUrl: "https://example.com/jingxuan?modal_id=7662692425235828009",
        title: "示例站点精选页",
        groupKey: "page:stale-player",
        resolver: "page",
        role: "video",
        duration: 49.041
    });
    assert.deepStrictEqual(
        logic.groupCandidates([staleFeedResolver]),
        [],
        "a feed page must not survive as a retryable page resolver after an extension reload"
    );
    // 带明确数字内容 ID 的内容页仍然可用（同一判据的正向对照）。
    const contentPageResolver = candidate({
        requestId: "content-page-resolver",
        url: "https://example.com/video/7662692425235828009",
        webUrl: "https://example.com/",
        title: "内容页视频",
        groupKey: "page:content-player",
        resolver: "page",
        role: "video",
        duration: 49.041
    });
    assert.strictEqual(
        logic.groupCandidates([contentPageResolver]).length,
        1,
        "a numeric content permalink must remain eligible for desktop page resolution"
    );
}

{
    const unboundNetworkCandidate = candidate({
        requestId: "unbound-network-media",
        url: "https://cdn.example/raw/preload.mp4?token=signed",
        webUrl: "https://example.com/feed",
        title: "标签页标题",
        groupKey: "",
        role: undefined,
        ext: "mp4",
        type: "video/mp4",
        estimatedSize: 18_100_000,
        duration: 223.234,
        unboundPageMedia: true
    });
    const groups = logic.groupCandidates([unboundNetworkCandidate]);
    assert.strictEqual(groups.length, 1);
    // 2026-12-19：未归属到播放器**不再**等于分片——结构完整的媒体是候选（否则未适配站点永远 0 候选）。
    assert.strictEqual(groups[0].segmentOnly, false, "a structurally complete unbound media file is a candidate, not a fragment");
    assert.strictEqual(groups[0].unboundOnly, true, "the group must stay marked as unbound so the UI can warn about it");
    assert.strictEqual(logic.partitionGroups(groups).visible.length, 1, "an unbound complete media file must be visible on unadapted sites");
    assert.strictEqual(
        logic.validateSelection(groups[0], logic.createDefaultSelection(groups[0]), { desktopAvailable: true }).ok,
        true,
        "an unbound complete media file must be downloadable"
    );
    // 结构上不完整的裸请求仍然是分片：固定字节区间、传输扩展名、无扩展名、小文件。
    for (const fragment of [
        { url: "https://cdn.example/raw/segment.m4s", ext: "m4s", duration: 0 },
        { url: "https://cdn.example/raw/segment.ts", ext: "ts", duration: 0 },
        { url: "https://cdn.example/raw/clip.mp4?bytestart=886&byteend=173864", ext: "mp4", duration: 0 },
        // 无扩展名（`videoplayback` 这类）+ 无时长：结构上无法证明完整，仍是分片。
        { url: "https://cdn.example/videoplayback?id=abc", ext: "", duration: 0 },
        { url: "https://cdn.example/raw/probe.m4a", ext: "m4a", estimatedSize: 7 * 1024, duration: 0 }
    ]) {
        const fragmentGroup = logic.groupCandidates([{ ...unboundNetworkCandidate, ...fragment, requestId: `unbound-${fragment.url}` }])[0];
        assert.strictEqual(fragmentGroup.segmentOnly, true, `an incomplete unbound request must stay a fragment: ${fragment.url}`);
        assert.strictEqual(logic.partitionGroups([fragmentGroup]).visible.length, 0, `fragments stay hidden by default: ${fragment.url}`);
    }
}

{
    const distinctItems = logic.groupCandidates([
        candidate({
            requestId: "current-7662692425235828009",
            url: "https://example.com/video/7662692425235828009",
            webUrl: "https://example.com/feed?modal_id=7662692425235828009",
            title: "@热话动漫 · 这一集的瑞克，终于不像个疯子，像个外公",
            groupKey: "explicit:7662692425235828009",
            resolver: "page",
            role: "video",
            duration: 223.234
        }),
        candidate({
            requestId: "feed-7653805516250025262",
            url: "https://example.com/video/7653805516250025262",
            webUrl: "https://example.com/feed?modal_id=7662692425235828009",
            title: "@木板解说 · 第7集：深度拆解瑞克和莫蒂 S6E4",
            groupKey: "explicit:7653805516250025262",
            resolver: "page",
            role: "video",
            duration: 532.9
        })
    ]);
    assert.strictEqual(distinctItems.length, 2, "different explicit content IDs must remain separate content groups");
    assert.deepStrictEqual(distinctItems.map(group => group.title).sort(), [
        "@热话动漫 · 这一集的瑞克，终于不像个疯子，像个外公",
        "@木板解说 · 第7集：深度拆解瑞克和莫蒂 S6E4"
    ].sort());
}

{
    const reconstructedFallback = candidate({
        requestId: "reconstructed-track",
        webUrl: "https://example.com/",
        title: "重建后的完整视频 · 10 秒",
        groupKey: "explicit:18421119973183903",
        reconstructedRange: true,
        role: "video",
        duration: 10,
        ext: "mp4",
        url: "https://cdn.example/o1/complete.mp4?token=signed"
    });
    const pageResolver = candidate({
        requestId: "content-page-resolver",
        url: "https://example.com/p/18421119973183903",
        webUrl: "https://example.com/",
        title: "真实帖子视频",
        groupKey: "page:content:18421119973183903",
        resolver: "page",
        role: "video",
        duration: 10,
        estimatedSize: 0
    });
    const groups = logic.groupCandidates([reconstructedFallback, pageResolver]);
    const partitioned = logic.partitionGroups(groups);
    assert.deepStrictEqual(
        partitioned.visible.map(group => group.title),
        ["重建后的完整视频 · 10 秒"],
        "the redundant page resolver is hidden while the complete media candidate stays visible"
    );
    assert.strictEqual(partitioned.hiddenSegmentCount, 0, "a reconstructed complete media URL is not a transport fragment");
    assert.strictEqual(partitioned.hiddenResolverCount, 1, "the page resolver placeholder counts as hidden redundancy");
    assert.strictEqual(logic.partitionGroups(groups, { showSegments: true }).visible.length, 2);
}

{
    const pageResolvers = [
        ["2078821500099125405", "我单方面宣布，Joy-Con 才是 Voice Coding 的最佳神器，没有之一。", 47.647],
        ["2078673094940745759", "28 个真实可跑项目！AI Agent 实战圣经开源", 25.966],
        ["2078466405369102834", "看完汗毛直立，提问和回答的水平都是超一流的", 3485.936]
    ].map(([id, title, duration], index) => candidate({
        requestId: `page-resolver-${id}`,
        url: `https://x.com/creator/status/${id}`,
        webUrl: "https://x.com/home",
        title,
        groupKey: `page:player-${id}`,
        streamId: `page:player-${id}`,
        resolver: "page",
        role: "video",
        duration,
        thumbnailUrl: `https://images.example/${id}.jpg`,
        getTime: 1_000 + index
    }));
    const unboundPlayback = Array.from({ length: 12 }, (_, index) => candidate({
        requestId: `unbound-hls-${index}`,
        url: `https://video-cdn-${index % 3}.example/playback/${index}/master.m3u8?token=${index}`,
        webUrl: "https://x.com/home",
        title: "主页 / X",
        groupKey: "",
        role: undefined,
        duration: 0,
        ext: "m3u8",
        type: "application/vnd.apple.mpegurl",
        getTime: 2_000 + index
    }));
    const groups = logic.groupCandidates([...pageResolvers, ...unboundPlayback]);
    assert.strictEqual(groups.length, 15, "the raw capture still keeps auditable network resources before presentation partitioning");

    const defaultView = logic.partitionGroups(groups);
    assert.strictEqual(defaultView.visible.length, 12, "redundant page resolvers are hidden when complete manifests exist");
    assert.strictEqual(defaultView.hiddenResolverCount, 3, "the three page resolver placeholders must be hidden");
    assert.strictEqual(defaultView.hiddenSegmentCount, 0, "a complete manifest must not be hidden by an unrelated page resolver");

    const diagnosticView = logic.partitionGroups(groups, { showSegments: true });
    const technical = diagnosticView.visible.filter(group => group.technicalOnly);
    assert.strictEqual(technical.length, 0, "complete media must remain selectable instead of being downgraded to diagnostics");
    assert.strictEqual(
        logic.validateSelection(defaultView.visible[0], logic.createDefaultSelection(defaultView.visible[0]), { desktopAvailable: true }).route,
        "desktop",
        "a user-selected complete manifest must remain downloadable"
    );

    const manifestWithoutBoundContent = logic.groupCandidates([unboundPlayback[0]]);
    assert.strictEqual(
        logic.partitionGroups(manifestWithoutBoundContent).visible.length,
        1,
        "a site without a content-bound alternative must keep its only complete manifest usable"
    );

    // 信息流列表（capture.catalog）：页面解析候选本身就是一条内容，不能被当成
    // "同标签已抓到真实媒体 → 它只是兜底占位"折起来；没有 catalogItem 的占位仍折叠。
    const catalogCandidates = logic.groupCandidates([
        candidate({
            requestId: "catalog-card-1",
            webUrl: "https://www.douyin.com/video/7703164770387529010",
            pageUrl: "https://www.douyin.com/jingxuan?modal_id=7703164770387529010",
            title: "第一张卡",
            groupKey: "page:player-aaa",
            resolver: "page",
            catalogItem: true,
            role: "video",
            duration: 214.209,
            ext: "mp4",
            type: "video/mp4",
            url: "https://www.douyin.com/video/7703164770387529010",
            getTime: 4_000
        }),
        candidate({
            requestId: "catalog-card-2",
            webUrl: "https://www.douyin.com/video/7714630585033035051",
            pageUrl: "https://www.douyin.com/jingxuan?modal_id=7703164770387529010",
            title: "第二张卡",
            groupKey: "page:player-bbb",
            resolver: "page",
            catalogItem: true,
            role: "video",
            duration: 210.211,
            ext: "mp4",
            type: "video/mp4",
            url: "https://www.douyin.com/video/7714630585033035051",
            getTime: 4_100
        }),
        candidate({
            requestId: "plain-placeholder",
            webUrl: "https://www.douyin.com/jingxuan",
            title: "抖音精选电脑版",
            groupKey: "page:player-ccc",
            resolver: "page",
            role: "video",
            duration: 214.209,
            ext: "mp4",
            type: "video/mp4",
            url: "https://www.douyin.com/jingxuan",
            getTime: 4_200
        })
    ]);
    const catalogView = logic.partitionGroups(catalogCandidates);
    assert.strictEqual(catalogView.visible.length, 2, "两张 catalog 卡片都要可见");
    assert.deepStrictEqual(
        catalogView.visible.map(group => group.title).sort(),
        ["第一张卡", "第二张卡"].sort(),
        "catalog 卡片按标题保留，页面占位不占卡片"
    );
    assert.ok(
        catalogView.visible.every(group => group.title !== "抖音精选电脑版"),
        "没有 catalogItem 的页面占位不能被当成真实内容显示"
    );
}

{
    const sharedPath = "/video/tos/cn/tos-cn-ve-15/oc1ACobO9BZIaAie2AsEWtLQ0LAdgzfN9yaBiP/";
    const groups = logic.groupCandidates([
        candidate({
            requestId: "douyin-player",
            webUrl: "https://www.douyin.com/jingxuan",
            title: "抖音精选电脑版",
            groupKey: "frame-0:player-current",
            role: undefined,
            duration: 228.345,
            ext: "mp4",
            type: "video/mp4",
            url: `https://v95-web-sz.douyinvod.com${sharedPath}?signature=one`,
            _size: 54_525_952,
            thumbnailUrl: "https://p3-sign.douyinpic.com/current-frame.webp"
        }),
        candidate({
            requestId: "douyin-cdn-alias",
            webUrl: "https://www.douyin.com/jingxuan",
            title: "douyin.com/jingxuan",
            groupKey: "",
            role: undefined,
            duration: 0,
            ext: "mp4",
            type: "video/mp4",
            url: `https://v3-web.douyinvod.com${sharedPath}?signature=two`,
            _size: 54_525_952,
            thumbnailUrl: ""
        })
    ]);
    assert.strictEqual(groups.length, 1, "one media file exposed through CDN aliases must form one content group");
    assert.strictEqual(groups[0].items.length, 1, "CDN aliases must collapse to one useful download version");
    assert.strictEqual(groups[0].title, "抖音精选电脑版", "the richer player title must win over a URL fallback");
    assert.strictEqual(groups[0].thumbnailUrl, "https://p3-sign.douyinpic.com/current-frame.webp", "the real player preview must be shared by the merged candidate");
}

{
    const groups = logic.groupCandidates([
        candidate({ requestId: "same-size-a", groupKey: "", role: undefined, duration: 0, url: "https://cdn-a.example/video/first-content.mp4", _size: 54_525_952 }),
        candidate({ requestId: "same-size-b", groupKey: "", role: undefined, duration: 0, url: "https://cdn-b.example/video/second-content.mp4", _size: 54_525_952 })
    ]);
    assert.strictEqual(groups.length, 2, "file size alone must never merge different media");
}

{
    const groups = logic.groupCandidates([
        candidate({ requestId: "digest-player", groupKey: "frame-0:player-digest", role: undefined, duration: 228, url: "https://cdn-a.example/opaque/first", _size: 54_525_952, contentIdentity: "md5:6af621f29f1d8a9f" }),
        candidate({ requestId: "digest-alias", groupKey: "", role: undefined, duration: 0, url: "https://cdn-b.example/completely/different/path", _size: 54_525_952, contentIdentity: "md5:6af621f29f1d8a9f" })
    ]);
    assert.strictEqual(groups.length, 1, "matching strong response identities must merge even when CDN paths differ");
    assert.strictEqual(groups[0].items.length, 1, "strong response aliases must expose one download version");
}

{
    const firstUrl = "https://media.example/first-video.mp4?signature=one";
    const secondUrl = "https://media.example/second-video.mp4?signature=two";
    const group = logic.groupCandidates([
        candidate({ requestId: "preview-first", groupKey: "same-player", role: undefined, duration: 0, ext: "mp4", type: "video/mp4", url: firstUrl, thumbnailUrl: "" }),
        candidate({ requestId: "preview-second", groupKey: "same-player", role: undefined, duration: 0, ext: "mp4", type: "video/mp4", url: secondUrl, thumbnailUrl: "" })
    ])[0];
    const selection = logic.createDefaultSelection(group);
    selection.directId = group.items.find(item => item.url === secondUrl).id;
    assert.strictEqual(
        logic.previewMediaUrl(group, selection),
        secondUrl,
        "a missing thumbnail must preview the exact direct URL selected for download"
    );
    selection.directId = group.items.find(item => item.url === firstUrl).id;
    assert.strictEqual(logic.previewMediaUrl(group, selection), firstUrl, "changing the selected version must change the preview source");

    const audio = logic.groupCandidates([candidate({ requestId: "preview-audio", role: "audio", type: "audio/mp4", ext: "m4a", url: "https://media.example/audio.m4a", thumbnailUrl: "" })])[0];
    assert.strictEqual(logic.previewMediaUrl(audio, logic.createDefaultSelection(audio)), "", "audio must not be rendered as a video preview");
}

{
    const groups = logic.groupCandidates([
        candidate({ requestId: "behance-1", webUrl: "https://www.behance.net/gallery/239656477/Song-of-the-Stars-TXT", title: "Song of the Stars - TXT :: Behance", groupKey: "frame-8:vimeo-player", role: undefined, duration: 91, ext: "mp4", type: "video/mp4", url: "https://vod.example/720/video.mp4?token=one", _size: 4_400_000 }),
        candidate({ requestId: "behance-2", webUrl: "https://www.behance.net/gallery/239656477/Song-of-the-Stars-TXT", title: "Song of the Stars - TXT :: Behance", groupKey: "frame-8:vimeo-player", role: undefined, duration: 91, ext: "mp4", type: "video/mp4", url: "https://vod.example/720/video.mp4?token=two", _size: 4_500_000 }),
        candidate({ requestId: "behance-3", webUrl: "https://www.behance.net/gallery/239656477/Song-of-the-Stars-TXT", title: "Song of the Stars - TXT :: Behance", groupKey: "frame-8:vimeo-player", role: undefined, duration: 91, ext: "mp4", type: "video/mp4", url: "https://vod.example/1080/video.mp4?token=three", _size: 8_500_000 })
    ]);
    assert.strictEqual(groups.length, 1, "requests from one Behance/Vimeo player must stay in one content group");
    assert.strictEqual(groups[0].items.length, 2, "rotating signatures for the same stream must not keep adding versions");
}

{
    const fragments = Array.from({ length: 21 }, (_, index) => candidate({
        requestId: `vimeo-fragment-${index}`,
        webUrl: "https://www.behance.net/gallery/239656477/Song-of-the-Stars-TXT",
        title: "Song of the Stars - TXT :: Behance",
        groupKey: "frame-8:vimeo:1143783367",
        role: undefined,
        label: "",
        width: 0,
        height: 0,
        playerWidth: 1920,
        playerHeight: 1080,
        duration: 103,
        ext: "mp4",
        type: "video/mp4",
        url: `https://vod.example/segment/${index}.mp4`,
        _size: index % 2 ? 74_000 : 2_000_000 + index * 120_000
    }));
    const manifest = candidate({
        requestId: "vimeo-master",
        webUrl: "https://www.behance.net/gallery/239656477/Song-of-the-Stars-TXT",
        title: "Song of the Stars - TXT :: Behance",
        groupKey: "frame-8:vimeo:1143783367",
        role: undefined,
        label: "最高 1080p",
        width: 0,
        height: 0,
        playerWidth: 1920,
        playerHeight: 1080,
        duration: 103,
        ext: "m3u8",
        type: "application/vnd.apple.mpegurl",
        url: "https://vod.example/master/playlist.m3u8",
        availableQualities: ["360p", "1080p", "720p"]
    });
    const group = logic.groupCandidates([...fragments, manifest])[0];
    assert.strictEqual(group.items.length, 1, "a complete manifest must replace the player's captured MP4 fragments");
    assert.strictEqual(group.manifests.length, 1);
    assert.deepStrictEqual(group.manifests[0].availableQualities, ["1080p", "720p", "360p"]);
    assert.strictEqual(group.playbackQuality, "1080p", "player dimensions should be shown as current playback quality, not a stream guess");
    assert.strictEqual(logic.manifestLabel(group.manifests[0]), "HLS · 最高 1080p · 自动选择最佳");
    const selection = logic.createDefaultSelection(group);
    assert.strictEqual(selection.mode, "manifest");
    // 清单模式默认「自动（最高画质）」：真实档位要读主清单的变体才知道，候选标签
    // （网页播放器 UI 给的）不一定是清单里的最高档，不再拿它当默认值。
    assert.strictEqual(selection.quality, "", "manifest mode must default to automatic quality");
}

{
    const advertised = ["144p", "240p", "360p", "480p", "720p", "1080p", "1440p", "2160p"];
    const group = logic.groupCandidates([candidate({
        requestId: "eight-quality-master",
        groupKey: "player-eight-quality",
        role: undefined,
        ext: "m3u8",
        type: "application/vnd.apple.mpegurl",
        url: "https://vod.example/eight/master.m3u8",
        availableQualities: advertised
    })])[0];
    assert.deepStrictEqual(group.availableQualities, [...advertised].reverse(), "every quality advertised by this video must remain selectable");
    assert.deepStrictEqual(logic.qualityCatalogInfo(group.availableQualities), {
        count: 8,
        highest: "2160p",
        lowest: "144p"
    });
}

{
    const groups = logic.groupCandidates([
        candidate({ requestId: "manifest", groupKey: "player-one", role: undefined, duration: 91, ext: "mpd", type: "application/dash+xml", url: "https://vod.example/master.mpd" }),
        ...Array.from({ length: 12 }, (_, index) => candidate({ requestId: `segment-${index}`, groupKey: "player-one", role: undefined, duration: 91, ext: "m4s", type: "video/mp4", url: `https://vod.example/segment-${index}.m4s` }))
    ]);
    assert.strictEqual(groups.length, 1);
    assert.strictEqual(groups[0].items.length, 1, "transport fragments must not appear as twelve downloadable videos");
    assert.strictEqual(logic.createDefaultSelection(groups[0]).mode, "manifest");
}

{
    const group = logic.groupCandidates([
        ...Array.from({ length: 6 }, (_, index) => candidate({ requestId: `orphan-${index}`, groupKey: "player-two", role: undefined, duration: 91, ext: "m4s", type: "video/mp4", url: `https://vod.example/orphan-${index}.m4s` }))
    ])[0];
    const validation = logic.validateSelection(group, logic.createDefaultSelection(group), { desktopAvailable: true, importToEagle: true });
    assert.strictEqual(validation.code, "segment_only", "a partial fragment must never be presented as a complete download");
}

{
    const raw = [
        candidate({ requestId: "downloadable-old", groupKey: "player-old", role: undefined, duration: 30, ext: "mp4", type: "video/mp4", url: "https://vod.example/old.mp4", getTime: 1000 }),
        candidate({ requestId: "fragment-new", groupKey: "player-fragment", role: undefined, duration: 30, ext: "m4s", type: "video/mp4", url: "https://vod.example/new.m4s", getTime: 3000 }),
        candidate({ requestId: "downloadable-latest", groupKey: "player-latest", role: undefined, duration: 30, ext: "mp4", type: "video/mp4", url: "https://vod.example/latest.mp4", getTime: 5000 })
    ];
    const groups = logic.groupCandidates(raw);
    assert.strictEqual(groups[0].newest, 5000, "the newest captured content must be the first row");
    assert.deepStrictEqual(groups.map(group => group.newest), [5000, 3000, 1000], "groups are newest-first by default");
    assert.deepStrictEqual(
        logic.groupCandidates(raw, { order: "oldest" }).map(group => group.newest),
        [1000, 3000, 5000],
        "order: oldest must keep the legacy oldest-first ordering"
    );
    const defaultView = logic.partitionGroups(groups, { showSegments: false });
    assert.deepStrictEqual(defaultView.visible.map(group => group.newest), [5000, 1000]);
    assert.strictEqual(defaultView.hiddenSegmentCount, 1, "transport-only groups must be hidden by default");
    assert.strictEqual(logic.defaultActiveGroupId(defaultView.visible, ""), defaultView.visible[0].id, "opening the popup must select the newest visible row");
    // 默认选中与列表当前顺序无关：倒序、乱序都仍按 newest 选最新那条。
    assert.strictEqual(
        logic.defaultActiveGroupId([...defaultView.visible].reverse(), ""),
        defaultView.visible[0].id,
        "the default selection must not depend on the current list order"
    );
    assert.strictEqual(
        logic.defaultActiveGroupId(logic.partitionGroups(logic.groupCandidates(raw, { order: "oldest" }), { showSegments: false }).visible, ""),
        defaultView.visible[0].id,
        "the oldest-first ordering must select the same newest playable group"
    );
    const diagnosticView = logic.partitionGroups(groups, { showSegments: true });
    assert.strictEqual(diagnosticView.visible.length, 3, "the filter option must reveal transport-only rows for diagnostics");
}

{
    const groups = logic.groupCandidates([
        candidate({ requestId: "manifest", groupKey: "", role: undefined, duration: 0, ext: "m3u8", type: "application/vnd.apple.mpegurl", url: "https://media.example/master.m3u8" }),
        candidate({ requestId: "direct", groupKey: "", role: undefined, duration: 0, ext: "mp4", type: "video/mp4", url: "https://media.example/full.mp4" })
    ]);
    assert.strictEqual(groups.length, 2, "manifest and direct media must not share a fallback group");
    const manifest = groups.find(group => group.manifests.length);
    const selection = logic.createDefaultSelection(manifest);
    const validation = logic.validateSelection(manifest, selection, { desktopAvailable: true, importToEagle: true });
    assert.strictEqual(validation.route, "desktop");
}

{
    const group = logic.groupCandidates([candidate({ requestId: "drm", drm: true })])[0];
    const validation = logic.validateSelection(group, logic.createDefaultSelection(group), { desktopAvailable: true, importToEagle: true });
    assert.strictEqual(validation.code, "blocked_drm");
}

{
    // AD-1 / AD-2：没有配对码也没有令牌，只有"桌面端是否可达"。
    const group = logic.groupCandidates([candidate({ requestId: "desktop-offline" })])[0];
    const selection = logic.createDefaultSelection(group);
    assert.strictEqual(logic.validateSelection(group, selection, { desktopAvailable: false, importToEagle: true }).code, "desktop_unavailable");
    assert.strictEqual(logic.validateSelection(group, selection, { desktopAvailable: false, importToEagle: false }).code, "desktop_unavailable");
    assert.strictEqual(logic.validateSelection(group, selection, { desktopAvailable: true, importToEagle: true }).ok, true,
        "a reachable desktop must be enough to start a download — no pairing step exists");
}

async function testValidatedTaskStart() {
    let createCalls = 0;
    const rejected = await logic.startValidatedTask(
        { ok: false, message: "请先连接本机软件" },
        async () => {
            createCalls += 1;
            return { id: "must-not-exist" };
        }
    );
    assert.deepStrictEqual(rejected, {
        started: false,
        plan: null,
        error: "请先连接本机软件"
    });
    assert.strictEqual(createCalls, 0, "an unreachable-desktop action must never create a download plan");

    const accepted = await logic.startValidatedTask(
        { ok: true },
        async () => {
            createCalls += 1;
            return { id: "created-plan" };
        }
    );
    assert.strictEqual(accepted.started, true);
    assert.strictEqual(accepted.plan.id, "created-plan");
    assert.strictEqual(createCalls, 1);
}

{
    const qualities = ["1440p", "1080p", "720p", "480p", "360p", "240p", "144p"];
    const group = logic.groupCandidates([candidate({
        requestId: "page-resolver-catalog",
        url: "https://example.com/video/2078821500099125405",
        webUrl: "https://example.com/video/2078821500099125405",
        title: "Octane for Houdini - All About Instancing",
        groupKey: "page:resolver-123456789012345",
        streamId: "resolver-123456789012345",
        resolver: "page",
        ext: "mp4",
        type: "video/mp4",
        role: "video",
        label: "1440p",
        availableQualities: qualities,
        qualitySource: "player_catalog",
        width: 0,
        height: 1440,
        estimatedSize: 0
    })])[0];
    assert.strictEqual(group.resolvers.length, 1, "a player catalog must become one desktop-resolved choice");
    assert.deepStrictEqual(group.availableQualities, qualities);
    const selection = logic.createDefaultSelection(group);
    assert.strictEqual(selection.mode, "resolver");
    assert.strictEqual(selection.quality, "1440p", "highest advertised quality should be selected by default");
    const selected = logic.selectedCandidates(group, selection);
    assert.strictEqual(selected.length, 1);
    assert.strictEqual(selected[0].resolver, "page");
    assert.strictEqual(logic.outputContainer(group, selection), "mp4");
    const validation = logic.validateSelection(group, selection, { desktopAvailable: true, importToEagle: true });
    assert.strictEqual(validation.ok, true);
    assert.strictEqual(validation.resolver, "page");
    // 站点无关：解析候选的摘要只说"本机解析并合并"，不暴露站点名。
    assert.strictEqual(logic.groupSummary(group, selection), "1440p · 本机解析并合并");
}

{
    // 03 §3.1：`plans.status` 只有 5 个值；终态判定见该表。
    assert.strictEqual(logic.hasActiveTasks([{ status: "running" }]), true);
    assert.strictEqual(logic.hasActiveTasks([{ status: "queued" }]), true);
    assert.strictEqual(logic.hasActiveTasks([{ status: "completed" }, { status: "canceled" }]), false);
    assert.strictEqual(logic.hasActiveTasks([{ status: "failed" }]), false);

    const view = logic.taskView({
        id: "p1",
        outputName: "video.mp4",
        status: "running",
        phase: "downloading",
        progress: 50,
        phaseDetail: "本机软件正在下载",
        downloadedBytes: 1024,
        totalBytes: 4096,
        createdAt: 1_700_000_000_000
    });
    assert.strictEqual(view.progress, 50);
    assert.strictEqual(view.active, true);
    assert.strictEqual(view.detail, "本机软件正在下载");
    assert.strictEqual(view.statusLabel, "本机正在下载", "the phase must name the current stage while running");
    assert.strictEqual(view.processed, "1 KB");
    assert.strictEqual(view.total, "4 KB");

    // 04 §3.3.2：`totalBytes === null` = 长度未知，**不得**用 0 表示未知。
    const unknownTotal = logic.taskView({ id: "p-unknown", status: "running", phase: "downloading", totalBytes: null });
    assert.strictEqual(unknownTotal.total, "", "an unknown total length must render as empty, not as 0 B");

    const completed = logic.taskView({
        id: "p2",
        outputName: "finished.mp4",
        status: "completed",
        progress: 0,
        finalPath: "C:\\Users\\Tester\\Downloads\\留底下载器\\已完成\\finished.mp4",
        previewPath: "C:\\Users\\Tester\\Downloads\\留底下载器\\预览\\p2.png",
        completedAt: 1_700_000_100_000,
        createdAt: 1_700_000_000_000
    });
    assert.strictEqual(completed.progress, 100, "a completed desktop task must never remain at 0% in the popup");
    assert.strictEqual(completed.canOpenOutput, true);
    assert.strictEqual(completed.canImportExisting, true, "a completed download must be importable without downloading again");
    assert.strictEqual(completed.finalPath.endsWith("finished.mp4"), true);
    assert.strictEqual(completed.hasLocalPreview, true);
    assert.strictEqual(completed.statusLabel, "已完成");

    // B-210 / B-312：**只有 `completed` 允许 100**，其余状态必须 < 100。
    const validating = logic.taskView({ id: "p3", status: "running", phase: "validating", progress: 100 });
    assert.strictEqual(validating.progress, 99, "validation must not look complete before local delivery");
    assert.strictEqual(validating.statusLabel, "正在校验媒体");
    const queued = logic.taskView({ id: "p4", status: "queued", progress: 100 });
    assert.strictEqual(queued.progress, 99);
    assert.strictEqual(queued.statusLabel, "等待下载");

    // 重试不是独立状态：用 `attempt_count` + `next_attempt_at` 表达（03 §3.1）。
    const waitingRetry = logic.taskView({
        id: "p5",
        status: "queued",
        attemptCount: 2,
        retryMax: 5,
        nextAttemptAt: Date.now() + 60_000
    });
    assert.strictEqual(waitingRetry.statusLabel, "等待重试 · 第 2/5 次");
    const retryable = logic.taskView({ id: "p6", status: "failed", errorCode: "download_failed", errorMessage: "网络中断" });
    assert.strictEqual(retryable.canRetry, true);
    assert.strictEqual(retryable.error, "网络中断");
    assert.strictEqual(retryable.errorCode, "download_failed");

    const named = logic.normalizeOutputName("bad<>name.mp4");
    assert.strictEqual(named.ok, true);
    assert.strictEqual(named.value, "bad__name.mp4");
    assert.strictEqual(logic.normalizeOutputName("...").ok, false);
}

{
    // `replaceScrollableContent()` 已删除（07 §6.2 `P-102` 禁止对列表容器赋
    // `innerHTML`）。这里保留等价覆盖：滚动位置相关的纯计算工具仍然正确，
    // 且整个逻辑模块**不再导出**任何整体重建入口。
    assert.strictEqual(
        typeof logic.replaceScrollableContent,
        "undefined",
        "the whole-container rebuild helper must be gone — P-102 forbids it"
    );

    const rerenderedTasks = { scrollTop: 0, scrollHeight: 1600, clientHeight: 500 };
    logic.restoreScrollPosition(rerenderedTasks, 840);
    assert.strictEqual(rerenderedTasks.scrollTop, 840, "task polling must preserve the user's position in a long task list");
    logic.restoreScrollPosition(rerenderedTasks, 2000);
    assert.strictEqual(rerenderedTasks.scrollTop, 1100, "task scroll restoration must clamp to the refreshed list height");

    const shortList = { scrollTop: 900, scrollHeight: 600, clientHeight: 400 };
    logic.restoreScrollPosition(shortList, 900);
    assert.strictEqual(shortList.scrollTop, 200, "a shorter refreshed list must clamp the restored position to its new scroll range");

    assert.strictEqual(logic.isNearScrollEnd({ scrollTop: 600, scrollHeight: 1000, clientHeight: 400 }), true);
    assert.strictEqual(
        logic.isNearScrollEnd({ scrollTop: 400, scrollHeight: 1000, clientHeight: 400 }),
        false,
        "new candidates must not drag a user who manually scrolled upward back to the bottom"
    );
    assert.strictEqual(logic.isNearScrollEnd(null), false, "an unknown viewport must not count as scrolled to the end");
    assert.strictEqual(logic.isNearScrollEnd(undefined), false, "a missing viewport must not trigger an automatic scroll");
    assert.strictEqual(
        logic.isNearScrollEnd({ scrollTop: 0, scrollHeight: 0, clientHeight: 0 }),
        true,
        "a measured but empty viewport still counts as at the end"
    );

    // 「最新在前」的跟随判定用 `isNearScrollStart`：与 `isNearScrollEnd` 同构，
    // 元素为空一律回 false（不猜滚动位置）。
    assert.strictEqual(logic.isNearScrollStart({ scrollTop: 0, scrollHeight: 1000, clientHeight: 400 }), true);
    assert.strictEqual(
        logic.isNearScrollStart({ scrollTop: 24, scrollHeight: 1000, clientHeight: 400 }),
        true,
        "a small offset still counts as pinned to the top"
    );
    assert.strictEqual(
        logic.isNearScrollStart({ scrollTop: 300, scrollHeight: 1000, clientHeight: 400 }),
        false,
        "new candidates must not drag a user who scrolled away from the top back to the top"
    );
    assert.strictEqual(logic.isNearScrollStart({ scrollTop: 40, scrollHeight: 1000, clientHeight: 400 }), false);
    assert.strictEqual(
        logic.isNearScrollStart({ scrollTop: 32, scrollHeight: 1000, clientHeight: 400 }),
        true,
        "the default threshold is 32px"
    );
    assert.strictEqual(logic.isNearScrollStart({ scrollTop: 0, scrollHeight: 1000, clientHeight: 400 }, 0), true);
    assert.strictEqual(
        logic.isNearScrollStart({ scrollTop: 1, scrollHeight: 1000, clientHeight: 400 }, 0),
        false,
        "a zero threshold only accepts the exact top"
    );
    assert.strictEqual(logic.isNearScrollStart(null), false, "an unknown viewport must not count as pinned to the top");
    assert.strictEqual(logic.isNearScrollStart(undefined), false, "a missing viewport must not trigger an automatic scroll");
    assert.strictEqual(
        logic.isNearScrollStart({ scrollTop: 0, scrollHeight: 0, clientHeight: 0 }),
        true,
        "a measured but empty viewport still counts as at the top"
    );
}

{
    // AD-1 / AD-2 / AD-4：能力来自"可达性 + Eagle 能力"，没有配对概念。
    const offline = logic.deliveryCapabilities({ connection: "connected", desktopAvailable: true, eagleAvailable: false });
    assert.strictEqual(offline.canDownload, true, "Eagle-less users must still be able to download");
    assert.strictEqual(offline.canImport, false, "Eagle import must be disabled while Eagle is unavailable");
    assert.strictEqual(offline.preferLocal, true, "download-only must become the primary action without Eagle");

    const online = logic.deliveryCapabilities({ connection: "connected", desktopAvailable: true, eagleAvailable: true });
    assert.strictEqual(online.canDownload, true);
    assert.strictEqual(online.canImport, true);
    assert.strictEqual(online.preferLocal, false);

    const legacyDesktop = logic.deliveryCapabilities({ connection: "connected" });
    assert.strictEqual(legacyDesktop.canDownload, true);
    assert.strictEqual(legacyDesktop.canImport, true, "desktop versions that predate eagleAvailable must keep their original import behavior");

    const desktopOffline = logic.deliveryCapabilities({
        desktopAvailable: false,
        connection: "offline",
        eagleAvailable: true
    });
    assert.strictEqual(desktopOffline.canDownload, false, "an unreachable desktop must not enable downloads");
    assert.strictEqual(desktopOffline.canImport, false, "desktop disconnect must disable imports even if the last Eagle probe succeeded");
    assert.strictEqual(desktopOffline.preferLocal, false, "desktop disconnect is not the same condition as Eagle being unavailable");

    const checking = logic.deliveryCapabilities({ connection: "checking", eagleAvailable: false });
    assert.strictEqual(checking.canDownload, false, "no action may be offered before reachability is known");
    assert.strictEqual(checking.canImport, false);
    assert.strictEqual(checking.preferLocal, false);
}

{
    const gate = logic.createLatestRequestGate();
    const first = gate.begin();
    const second = gate.begin();
    assert.strictEqual(gate.isCurrent(first), false, "an older asynchronous response must not overwrite newer connection/task state");
    assert.strictEqual(gate.isCurrent(second), true);
    gate.invalidate();
    assert.strictEqual(gate.isCurrent(second), false, "popup teardown must invalidate in-flight work");
}

{
    const gate = logic.createKeyedActionGate();
    assert.strictEqual(gate.begin("plan-1"), true);
    assert.strictEqual(gate.begin("plan-1"), false, "rapid double clicks must not submit one task action twice");
    assert.strictEqual(gate.begin("plan-2"), true, "independent task rows may still operate concurrently");
    assert.strictEqual(gate.isBusy("plan-1"), true);
    gate.end("plan-1");
    assert.strictEqual(gate.begin("plan-1"), true, "the task action must become available after completion");
    gate.end("plan-1");
    gate.end("plan-2");
    assert.strictEqual(gate.any(), false);
}

async function testOutOfOrderLatestResponse() {
    const gate = logic.createLatestRequestGate();
    let resolveOld;
    let resolveNew;
    const oldResponse = new Promise(resolve => { resolveOld = resolve; });
    const newResponse = new Promise(resolve => { resolveNew = resolve; });
    let committed = "";
    const issue = promise => {
        const ticket = gate.begin();
        return promise.then(value => {
            if (gate.isCurrent(ticket)) committed = value;
        });
    };
    const oldWork = issue(oldResponse);
    const newWork = issue(newResponse);
    resolveNew("new page");
    await newWork;
    resolveOld("old page");
    await oldWork;
    assert.strictEqual(committed, "new page", "a delayed response from the previous page must not overwrite the latest page state");
}

async function testBoundedAsyncMapping() {
    let active = 0;
    let peak = 0;
    const completed = await logic.mapWithConcurrency(
        Array.from({ length: 17 }, (_, index) => index),
        4,
        async value => {
            active += 1;
            peak = Math.max(peak, active);
            await new Promise(resolve => setTimeout(resolve, 2));
            active -= 1;
            return value * 2;
        }
    );
    assert.ok(peak <= 4, `preview loading exceeded its concurrency budget: ${peak}`);
    assert.deepStrictEqual(completed, Array.from({ length: 17 }, (_, index) => index * 2));
}

{
    let urlReads = 0;
    const raw = Array.from({ length: 20 }, (_, index) => ({
        requestId: `normalization-${index}`,
        tabId: 9,
        get url() {
            urlReads += 1;
            return `https://media.example/${index}.mp4`;
        },
        webUrl: "https://example.com/watch",
        title: `Video ${index}`,
        ext: "mp4",
        type: "video/mp4",
        role: "video",
        groupKey: `normalization-${index}`
    }));
    const filtered = logic.filterCandidates(raw, { mediaType: "video" });
    const readsAfterFiltering = urlReads;
    logic.groupCandidates(filtered);
    assert.strictEqual(
        urlReads,
        readsAfterFiltering,
        "grouping filtered candidates must reuse their validated normalization instead of reparsing every URL"
    );
}

{
    const raw = Array.from({ length: 1000 }, (_, index) => ({
        requestId: `stress-${index}`,
        tabId: 10,
        url: `https://media.example/${index}.mp4`,
        webUrl: "https://example.com/watch",
        title: `Stress video ${index}`,
        ext: "mp4",
        type: "video/mp4",
        role: "video",
        height: 720,
        duration: 60,
        groupKey: `stress-${index}`
    }));
    const started = performance.now();
    const filtered = logic.filterCandidates(raw, { mediaType: "video", query: "stress" });
    const groups = logic.partitionGroups(logic.groupCandidates(filtered), { showSegments: false }).visible;
    const elapsed = performance.now() - started;
    assert.strictEqual(groups.length, 1000);
    assert.ok(elapsed < 500, `1000-candidate pipeline took ${elapsed.toFixed(1)} ms`);
}

{
    const items = [
        candidate({ requestId: "filter-video", ext: "mp4", type: "video/mp4", role: undefined, groupKey: "", duration: 0, _size: 20 * 1024 * 1024 }),
        candidate({ requestId: "filter-audio", ext: "m4a", type: "audio/mp4", role: undefined, groupKey: "", duration: 0, url: "https://media.example/audio.m4a", _size: 3 * 1024 * 1024 }),
        candidate({ requestId: "filter-duplicate", ext: "mp4", type: "video/mp4", role: undefined, groupKey: "", duration: 0, name: "same.mp4", url: "https://media.example/same-1.mp4" }),
        candidate({ requestId: "filter-duplicate-2", ext: "mp4", type: "video/mp4", role: undefined, groupKey: "", duration: 0, name: "same.mp4", url: "https://media.example/same-2.mp4" })
    ];
    assert.strictEqual(logic.filterCandidates(items, { mediaType: "video" }).length, 3);
    assert.strictEqual(logic.filterCandidates(items, { extension: "m4a" }).length, 1);
    assert.strictEqual(logic.filterCandidates(items, { minimumSize: 10 * 1024 * 1024 }).length, 1);
    assert.strictEqual(logic.filterCandidates(items, { regex: "audio\\.m4a$" }).length, 1);
    assert.strictEqual(logic.filterCandidates(items, { dedupe: true }).length, 3);
    assert.strictEqual(logic.isSafeFilterRegex("(a+)+$"), false, "nested quantifiers must be rejected");
    assert.strictEqual(logic.isSafeFilterRegex("video|audio"), true);
}

{
    // 新片场实测（2026-10-17 调试采集）：同一视频页同时上报两类候选——
    // (1) `resolver = "page"` 的页面解析占位，URL 是页面地址本身（`/a13825133`）；
    // (2) 播放器请求的真实 MP4 直链（响应头 application/octet-stream，落为普通文件）。
    // 页面解析占位不能抢走默认激活组：桌面端拿页面 URL 只会取回 HTML（实测 403）。
    const pagePlaceholder = candidate({
        requestId: "xpc-page-placeholder",
        url: "https://www.xinpianchang.com/a13825133",
        webUrl: "https://www.xinpianchang.com/a13825133",
        title: "新片场示例视频",
        groupKey: "frame-0:page:player-kx6978",
        resolver: "page",
        role: "video",
        label: "页面视频 · 最佳可用",
        getTime: 1_700_000_000_000
    });
    const directFile = candidate({
        requestId: "xpc-direct-file",
        url: "https://us-xpc5-l2.xpccdn.com/7d6970fb-cf5f-44bb-a72a-5948f5ca62f3/b2433e80.mp4?e=1792252691&j=signed",
        webUrl: "https://www.xinpianchang.com/a13825133",
        title: "新片场示例视频",
        groupKey: "frame-0:player-1jxhptb",
        role: undefined,
        ext: "mp4",
        type: "application/octet-stream",
        label: "",
        streamId: "",
        width: 0,
        height: 0,
        duration: 0,
        estimatedSize: 19_542_706,
        getTime: 1_700_000_000_100
    });
    const groups = logic.groupCandidates([pagePlaceholder, directFile]);
    assert.strictEqual(groups.length, 2, "a page resolver and a direct file stream must stay in separate groups");
    const placeholderGroup = groups.find(group => group.resolvers.length === 1);
    const directGroup = groups.find(group => group.attachments.length === 1);
    assert.ok(placeholderGroup && directGroup, "both candidates stay in the raw capture for diagnostics");
    const visible = logic.partitionGroups(groups).visible;
    assert.deepStrictEqual(
        visible.map(group => group.id),
        [directGroup.id],
        "the redundant page placeholder must be hidden once a real file stream exists"
    );
    assert.strictEqual(
        logic.partitionGroups(groups, { showSegments: true }).visible.length,
        2,
        "diagnostic view keeps the page placeholder for debugging"
    );
    assert.strictEqual(
        logic.defaultActiveGroupId(groups, ""),
        directGroup.id,
        "the default active group must be the direct file, not the page-resolver placeholder"
    );
    assert.strictEqual(logic.createDefaultSelection(directGroup).mode, "direct", "a single complete file downloads as one URL");
    assert.strictEqual(logic.createDefaultSelection(placeholderGroup).mode, "resolver", "a resolver-only group still falls back to desktop page resolution");

    // 同一播放器分组里两类候选并存时，默认选择也必须落在真实文件上。
    const mixed = logic.groupCandidates([
        candidate({ requestId: "xpc-mixed-placeholder", url: "https://www.xinpianchang.com/a999999", webUrl: "https://www.xinpianchang.com/a999999", groupKey: "player-mixed", resolver: "page", role: "video", label: "页面视频 · 最佳可用" }),
        candidate({ requestId: "xpc-mixed-file", url: "https://cdn.example/real.mp4", webUrl: "https://www.xinpianchang.com/a999999", groupKey: "player-mixed", role: undefined, ext: "mp4", type: "application/octet-stream", estimatedSize: 5_000_000 })
    ])[0];
    assert.strictEqual(mixed.resolvers.length, 1);
    assert.strictEqual(mixed.attachments.length, 1);
    assert.notStrictEqual(logic.createDefaultSelection(mixed).mode, "resolver", "a real file must win over the page placeholder inside one group");
}

{
    // 2026-12-01 抖音实测回归（T14）：DASH 音视频分轨默认必须合并，且同分辨率下
    // 优先 H.264（avc1）而不是 HEVC（hvc1）——只提交单条视频轨会得到无声文件；
    // 抖音的 hvc1 档码率更低，只按码率/大小排序会把它顶到第一位。
    const dashGroup = logic.groupCandidates([
        candidate({ requestId: "dash-hvc1", url: "https://v26-web.douyinvod.com/media-video-hvc1", codec: "hvc1.1.6.L120.90", label: "1080P", height: 1080, width: 1920, groupKey: "network:9:douyinvod.com", estimatedSize: 24_000_000 }),
        candidate({ requestId: "dash-avc1", url: "https://v26-web.douyinvod.com/media-video-avc1", codec: "avc1.640028", label: "1080P", height: 1080, width: 1920, groupKey: "network:9:douyinvod.com", estimatedSize: 28_800_000 }),
        candidate({ requestId: "dash-audio", url: "https://v26-web.douyinvod.com/media-audio-und-mp4a", role: "audio", type: "audio/mp4", codec: "mp4a.40.2", label: "128K", groupKey: "network:9:douyinvod.com", estimatedSize: 1_056_235 })
    ])[0];
    assert.strictEqual(dashGroup.videos.length, 2, "two video renditions must stay separate choices");
    const dashSelection = logic.createDefaultSelection(dashGroup);
    assert.strictEqual(dashSelection.mode, "tracks", "DASH 音视频分轨必须默认合并下载");
    assert.strictEqual(dashSelection.videoId, "9:dash-avc1", "同分辨率下默认 H.264 视频轨");
    assert.strictEqual(dashSelection.audioId, "9:dash-audio", "默认携带音频轨");
    const dashValidation = logic.validateSelection(dashGroup, dashSelection, { desktopAvailable: true });
    assert.strictEqual(dashValidation.ok, true);
    assert.strictEqual(dashValidation.merge, true, "视频+音频必须以合并任务提交");
    assert.strictEqual(dashValidation.outputContainer, "mp4");
}

{
    // 裸流（webRequest 捕获、无显式 role）同样适用：同组有音频就必须合并。
    const unboundGroup = logic.groupCandidates([
        candidate({ requestId: "u-video", url: "https://v26-web.douyinvod.com/media-video", role: undefined, ext: "mp4", type: "video/mp4", codec: "avc1.640028", height: 1080, width: 1920, groupKey: "network:9:douyinvod.com" }),
        candidate({ requestId: "u-audio", url: "https://v26-web.douyinvod.com/media-audio", role: undefined, ext: "mp4", type: "audio/mp4", codec: "mp4a.40.2", groupKey: "network:9:douyinvod.com" })
    ])[0];
    assert.strictEqual(unboundGroup.audios.length, 1, "未声明的音频裸流进组后必须可被识别");
    const unboundSelection = logic.createDefaultSelection(unboundGroup);
    assert.strictEqual(unboundSelection.mode, "tracks", "同组有音频时裸视频不能单独提交");
    assert.ok(unboundSelection.videoId && unboundSelection.audioId, "裸流分轨也要选满视频与音频");
}

{
    // 文本查询（`options.query`）：大小写不敏感的**子串**匹配，覆盖标题 / 地址 / 文件名 /
    // 标签 / 扩展名 / 清晰度标签；查询为空或缺省时与不传完全一致。子串查询绝不能被当成
    // 正则（`.*` 命中 0 条），正则筛选仍只走 `filters.regex` + `isSafeFilterRegex`。
    const items = [
        candidate({ requestId: "query-title", title: "Alpha Clip", url: "https://media.example/one.mp4" }),
        candidate({ requestId: "query-url", title: "Beta Clip", url: "https://media.example/needle-in-url.mp4" }),
        candidate({ requestId: "query-name", title: "Gamma Clip", name: "My-File.mp4", url: "https://media.example/two.mp4" }),
        candidate({ requestId: "query-label", title: "Delta Clip", label: "2160P HDR", url: "https://media.example/three.mp4" }),
        candidate({ requestId: "query-quality", title: "Epsilon Clip", label: "", availableQualities: ["720p", "480p"], url: "https://media.example/four.mp4" }),
        candidate({ requestId: "query-extension", title: "Zeta Clip", ext: "webm", type: "video/webm", url: "https://media.example/five.webm" })
    ];
    assert.strictEqual(logic.filterCandidates(items).length, 6, "no query must behave exactly as before");
    assert.strictEqual(logic.filterCandidates(items, {}, {}).length, 6);
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "" }).length, 6, "an empty query must not filter anything");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "  " }).length, 6, "a whitespace-only query must not filter anything");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "alpha" }).length, 1, "the title must be searchable");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "NEEDLE-IN-URL" }).length, 1, "the URL must be searchable, case-insensitively");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "my-file" }).length, 1, "the file name must be searchable");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "2160p" }).length, 1, "the label must be searchable");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "480P" }).length, 1, "advertised quality labels must be searchable");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "webm" }).length, 1, "the extension must be searchable");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: ".*" }).length, 0, "a text query must stay a plain substring — never a regular expression");
    assert.strictEqual(logic.filterCandidates(items, {}, { query: "(a+)+$" }).length, 0, "a text query must never be compiled into a regex");
    assert.strictEqual(
        logic.filterCandidates(items, { query: "clip" }, { query: "needle" }).length,
        1,
        "filters.query and options.query must intersect when both are given"
    );
    assert.strictEqual(logic.isSafeFilterRegex("(a+)+$"), false, "the regex filter keeps its own ReDoS guard");
}

{
    // 候选上限：实时推送与快照两条路径共用。数组末尾为最新，保留最后 N 条并保持原相对顺序。
    const items = [{ id: 1 }, { id: 2 }, { id: 3 }, { id: 4 }, { id: 5 }];
    assert.deepStrictEqual(
        logic.capCandidates(items, 2).map(item => item.id),
        [4, 5],
        "the newest entries live at the end of the array and must survive the cap"
    );
    assert.deepStrictEqual(logic.capCandidates(items, 10).map(item => item.id), [1, 2, 3, 4, 5], "a cap above the length keeps everything in order");
    assert.notStrictEqual(logic.capCandidates(items, 10), items, "a valid cap must return a copy instead of aliasing the caller's array");
    assert.deepStrictEqual(items.map(item => item.id), [1, 2, 3, 4, 5], "capping must never mutate the input");
    assert.strictEqual(logic.capCandidates(items, 0), items, "a zero limit is invalid and must return the original array");
    assert.strictEqual(logic.capCandidates(items, -1), items, "a negative limit is invalid");
    assert.strictEqual(logic.capCandidates(items, 2.5), items, "a fractional limit is invalid");
    assert.strictEqual(logic.capCandidates(items, "3"), items, "a non-number limit is invalid");
    assert.strictEqual(logic.capCandidates(items, NaN), items, "NaN is invalid");
    assert.strictEqual(logic.capCandidates(items), items, "a missing limit must return the original array");
    assert.strictEqual(logic.capCandidates(null, 2), null, "a non-array input must be returned untouched");
}

Promise.all([testValidatedTaskStart(), testOutOfOrderLatestResponse(), testBoundedAsyncMapping()]).then(
    () => console.log("Popup grouping and task logic OK"),
    error => {
        console.error(error);
        process.exitCode = 1;
    }
);
