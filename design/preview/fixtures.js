/*
 * 弹窗 v2 预览 / 验收夹具（fixtures.js）
 *
 * 用途：`design/preview/popup-preview.html` 用**真实的** extension 资源
 * （css/eagle-bridge.css + js/virtual-list.js + js/eagle-bridge-ui-logic.js +
 * js/eagle-bridge-ui.js）渲染，但所有 `chrome.*` 应答由 `chrome-stub.js` 从
 * 这里取数据。这样验收脚本量到的是真实实现的 DOM，而不是另一份手工样张。
 *
 * 数据形状对齐 `extension/js/eagle-bridge-ui-logic.js`：
 *   - 候选字段供 `normalizeCandidate()`（含 kind/role/groupKey/mediaIndex 等）；
 *   - 任务字段供 `taskView()`（status/phase/progress/errorCode/errorMessage/…）；
 *   - 连接字段供 `refreshConnection()`（connection/version/apiProtocol/…）。
 *
 * 六套状态（与 `design/screens/v2-*.png` 对应）：
 *   video    普通视频（单视频详情，有预览块）
 *   single   轮播帖子（8 条 media entries，详情里渲染 .bridge-media-list）
 *   batch    批量模式（#bridgeBatchBar 可见）
 *   empty    空态（snapshot 为空）
 *   task     任务页（running 62% / completed / failed / queued）
 *   settings 设置浮层（#bridgeSettingsToggle 打开）
 *
 * 候选数据刻意对齐样张的结构量：
 *   - 6 个可下载帖子（1 个 2 条、1 个 8 条轮播、1 个 3 条、1 个 5 条、1 个 1 条、
 *     1 个 2 条）→ 列表头「已捕获 6 个帖子」、行计数 pill 宽度与 spec 一致；
 *   - 64 个独立传输分片候选 → 全部被 partitionGroups 折叠，
 *     hiddenSegmentCount = 64 → 副标题「64 个播放分片已折叠」。
 */
(function () {
    "use strict";

    const TAB_ID = 1234;
    const NOW = Date.now();
    const DOMAIN = "www.instagram.com";
    const pageUrl = slug => `https://${DOMAIN}/p/${slug}/`;
    const mediaUrl = file => `https://scontent.cdninstagram.com/v/t50.2886-16/${file}`;
    const thumbUrl = slug => `https://scontent.cdninstagram.com/v/t51.2885-15/${slug}.jpg`;

    const tab = {
        id: TAB_ID,
        title: "(1) Instagram",
        url: pageUrl("CarouselPost")
    };

    let sequence = 0;

    /** 一条候选（形状给 normalizeCandidate 读）。 */
    function media(options) {
        const slug = options.slug || `item-${++sequence}`;
        return {
            tabId: TAB_ID,
            requestId: options.requestId || `req-${slug}-${++sequence}`,
            url: options.url || mediaUrl(`${slug}.mp4`),
            type: options.type || "video/mp4",
            // 空 role 让 normalizeCandidate 不设 explicitRole：传输分片必须靠这条
            // 判据（isTransportSegment）才会被 createGroup 标成 segmentOnly。
            role: options.role === undefined ? "" : options.role,
            streamId: options.streamId || "",
            title: options.title || "",
            downFileName: options.downFileName || "",
            groupKey: options.groupKey === undefined ? "" : options.groupKey,
            duration: options.duration ?? 0,
            _size: options.size ?? 0,
            label: options.label || "",
            availableQualities: options.qualities || [],
            thumbnailUrl: options.thumbnailUrl || "",
            webUrl: options.webUrl || tab.url,
            videoWidth: options.width ?? 0,
            videoHeight: options.height ?? 0,
            mediaIndex: options.mediaIndex ?? 1,
            mediaCount: options.mediaCount ?? 1,
            contentIdentity: options.contentIdentity || "",
            getTime: NOW + (options.at ?? 0)
        };
    }

    /** 帖子 1/6：单视频（视频轨 + 音频轨，2 条）→ 列表 pill「2 条」。 */
    function singleVideoPost(slug, title, at, options = {}) {
        const groupKey = `ig-post-${slug}`;
        const duration = options.duration ?? 31;
        const size = options.size ?? 44879000;
        return [
            media({
                slug,
                requestId: `${slug}-video`,
                url: mediaUrl(`${slug}-1080.mp4`),
                type: "video/mp4",
                role: "video",
                streamId: `${slug}-video-1080`,
                title,
                downFileName: `${title}.mp4`,
                groupKey,
                duration,
                size,
                label: "1080p",
                width: 1920,
                height: 1080,
                qualities: ["1080p", "720p", "540p", "360p"],
                thumbnailUrl: thumbUrl(slug),
                at,
                contentIdentity: `${groupKey}:video:1080`
            }),
            media({
                slug,
                requestId: `${slug}-audio`,
                url: mediaUrl(`${slug}-audio.m4a`),
                type: "audio/mp4",
                role: "audio",
                streamId: `${slug}-audio-128`,
                title,
                downFileName: `${title}.m4a`,
                groupKey,
                duration,
                size: Math.round(size * 0.06),
                label: "128k",
                at: at + 1,
                contentIdentity: `${groupKey}:audio:128`
            })
        ];
    }

    /** 帖子 2/3/4：轮播（N 条 media entries，mediaIndex/mediaCount 齐全）。 */
    function carouselPost(slug, title, at, options = {}) {
        const groupKey = `ig-post-${slug}`;
        const count = options.count ?? 8;
        const items = [];
        for (let index = 1; index <= count; index += 1) {
            items.push(media({
                slug: `${slug}-${index}`,
                requestId: `${slug}-${index}`,
                url: mediaUrl(`${slug}-${index}.mp4`),
                type: "video/mp4",
                role: "video",
                streamId: `${slug}-stream-${index}`,
                title,
                downFileName: `${title}_${index}.mp4`,
                groupKey,
                duration: options.duration ?? 15,
                size: (options.size ?? 12400000) - (index - 1) * 180000,
                label: "1080p",
                width: 1080,
                height: 1080,
                qualities: ["1080p", "720p", "540p"],
                thumbnailUrl: thumbUrl(slug),
                mediaIndex: index,
                mediaCount: count,
                at: at + index,
                contentIdentity: `${groupKey}:${index}`
            }));
        }
        return items;
    }

    /** 帖子 5：单条视频（无音频轨）→ pill「1 条」。 */
    function videoOnlyPost(slug, title, at, options = {}) {
        return [media({
            slug,
            requestId: `${slug}-video`,
            url: mediaUrl(`${slug}-1080.mp4`),
            type: "video/mp4",
            role: "video",
            streamId: `${slug}-video-1080`,
            title,
            downFileName: `${title}.mp4`,
            groupKey: `ig-post-${slug}`,
            duration: options.duration ?? 22,
            size: options.size ?? 9600000,
            label: "1080p",
            width: 1920,
            height: 1080,
            qualities: ["1080p", "720p"],
            thumbnailUrl: thumbUrl(slug),
            at,
            contentIdentity: `ig-post-${slug}:video:1080`
        })];
    }

    /**
     * 64 个独立传输分片（.m4s）：每个自成一组且 `segmentOnly=true`，
     * `partitionGroups()` 会把它们全部折叠，`hiddenSegmentCount` 正好 64。
     */
    function fragmentGroups(count, at) {
        const items = [];
        for (let index = 0; index < count; index += 1) {
            const serial = String(index).padStart(4, "0");
            items.push(media({
                slug: `fragment-${serial}`,
                requestId: `fragment-${serial}`,
                url: `https://video.xx.fbcdn.net/v/t39.25447-2/segment-${serial}.m4s`,
                type: "video/mp4",
                streamId: "",
                title: "传输分片",
                duration: 0,
                size: 64000 + index,
                groupKey: "",
                at: at - 20000 + index
            }));
        }
        return items;
    }

    /**
     * 6 个可下载帖子 + 64 个被折叠的分片。
     *
     * 列表顺序由 `groupCandidates()` 的 newest **升序**决定，默认选中项是
     * `defaultActiveGroupId()` 取的最后一行，所以 `at` 要按「样张列表顺序」排：
     *   srf（第 1 行，2 条，对应 spec.row1/row1Count）→ trumpf（轮播 8 条）→
     *   beyond → skinarma → onesal → george-alt（最后一行的单视频详情）。
     * `single` 态把轮播挪到最后一行，让默认选中项落在轮播帖上（详情渲染
     * `.bridge-media-list`，对应 spec["single"]）。
     */
    function buildCandidates(kind) {
        if (kind === "empty") return [];
        const carouselAt = kind === "single" ? 1000 : -5000;
        return [
            ...singleVideoPost("srf-idents", "@buildersclub_studios · SRF Idents — a series of channel idents", -6000, {
                duration: 31,
                size: 44879000
            }),
            ...carouselPost("trumpf", "@here.creative · TRUMPF Semicon by @studiofloat.de", carouselAt, {
                count: 8,
                duration: 15,
                size: 12400000
            }),
            ...carouselPost("beyond", "@georgestoyanov · Beyond creating visuals, I've been experimenting with light", -4000, {
                count: 3,
                duration: 72,
                size: 18400000
            }),
            ...carouselPost("skinarma", "@skinarma · No soft spots with KYPER. Raw and ready for the stream", -3000, {
                count: 5,
                duration: 8,
                size: 3100000
            }),
            ...videoOnlyPost("onesal", "@onesal_studio · Some experiments around the corner", -2000, {
                duration: 22,
                size: 9600000
            }),
            ...singleVideoPost("george-alt", "@georgestoyanov · Beyond creating visuals (alternate cut)", -1000, {
                duration: 72,
                size: 18400000
            }),
            ...fragmentGroups(64, -500000)
        ];
    }

    /** `GET /api/plans` 的 `Paged<PlanView>` items：四种状态各一条。 */
    const plans = [
        {
            id: "plan-running-62",
            status: "running",
            phase: "downloading",
            progress: 62,
            outputName: "@here.creative · TRUMPF Semicon_1.mp4",
            downloadedBytes: 7600000,
            totalBytes: 12400000,
            thumbnailUrl: thumbUrl("trumpf"),
            sourceUrl: pageUrl("trumpf"),
            phaseDetail: "已处理 7.6 MB / 12.4 MB",
            createdAt: NOW - 600000,
            updatedAt: NOW - 1000
        },
        {
            id: "plan-completed",
            status: "completed",
            phase: "",
            progress: 100,
            outputName: "@georgestoyanov · Beyond creating visuals.mp4",
            downloadedBytes: 18400000,
            totalBytes: 18400000,
            finalPath: "E:\\下载\\留底下载器\\已完成\\@georgestoyanov · Beyond creating visuals.mp4",
            previewPath: "",
            sourceUrl: pageUrl("beyond"),
            createdAt: NOW - 1200000,
            updatedAt: NOW - 60000
        },
        {
            id: "plan-failed-403",
            status: "failed",
            phase: "",
            progress: 0,
            outputName: "@buildersclub_studios · SRF Idents.mp4",
            downloadedBytes: 0,
            totalBytes: 44879000,
            errorCode: "http_403_expired",
            errorMessage: "链接已过期（403）：来源站点的地址带时效签名，请回到页面重新捕获。",
            attemptCount: 1,
            retryMax: 3,
            sourceUrl: pageUrl("srf-idents"),
            createdAt: NOW - 1800000,
            updatedAt: NOW - 300000
        },
        {
            id: "plan-queued",
            status: "queued",
            phase: "",
            progress: 0,
            outputName: "@skinarma · No soft spots with KYPER.mp4",
            downloadedBytes: 0,
            totalBytes: 3100000,
            sourceUrl: pageUrl("skinarma"),
            createdAt: NOW - 5000,
            updatedAt: NOW - 5000
        }
    ];

    /** `eagleBridge: "connect"` 的 data：桌面端可用、Eagle 不可用。 */
    const health = {
        connection: "connected",
        desktopAvailable: true,
        eagleAvailable: false,
        version: "2.0.0",
        apiProtocol: 1,
        port: 47652,
        browserDownloadMode: false
    };

    function build(kind) {
        return {
            state: kind,
            tab,
            snapshot: { [String(TAB_ID)]: buildCandidates(kind) },
            plans,
            health,
            previews: {}
        };
    }

    const builders = {
        video: () => build("video"),
        single: () => build("single"),
        batch: () => build("batch"),
        empty: () => build("empty"),
        task: () => build("task"),
        settings: () => build("settings")
    };

    globalThis.__PREVIEW_FIXTURES = {
        states: Object.keys(builders),
        /** 未知状态回退到 video，保证预览页永远能渲染（验收脚本仍按请求名报告）。 */
        get(name) {
            return (builders[name] || builders.video)();
        }
    };
})();
