(function () {
    var _framePreviewCache = new Map();

    // ——— 声明式站点适配器的运行时（纯函数，不碰 document / chrome）———
    //
    // 声明数据只有背景侧读得到：内容脚本读不到扩展包内的文件（`manifest.json` 里没有、
    // 也不该为这个数据文件加 `web_accessible_resources`，[14 §5.3]）。这里只做一件事：
    // 把拿到的声明折算成"报哪些候选、报成什么样"。**本文件不含任何站点名**——站点差异
    // 全部来自声明的 `match` / `identity` / `capture` / `title` 四组字段（契约 A-102）。
    //
    // 降级：声明没拿到（通道失败 / 文件缺失 / 解析失败）时 `matchAdapter` 返回 null，
    // 下面每个函数对 null 声明都退回通用行为——这是 [14 §5.3] 要求的"没有适配器"退化，
    // 不是错误分支。

    const ADAPTER_SIGNAL_ELEMENTS_PER_SELECTOR = 4;
    const ADAPTER_SIGNAL_VALUE_LIMIT = 32;
    const ADAPTER_DECLARATION_TIMEOUT_MS = 400;
    const ADAPTER_REQUIRED_LOGIC = [
        "adapterPrimarySelection",
        "selectPrimaryVideoIndex",
        "adapterAllowsCapture",
        "videoIdFromAdapterSignals",
        "adapterRequiresId",
        "canonicalPageUrlFromAdapter",
        "adapterCandidateTitle"
    ];

    function adapterStringList(values) {
        return (Array.isArray(values) ? values : [])
            .map(value => String(value === undefined || value === null ? "" : value).trim())
            .filter(Boolean);
    }

    /** `capture.containers`：候选容器选择器，按声明顺序逐个尝试。 */
    function adapterCaptureSelectors(adapter) {
        return adapterStringList(adapter?.capture?.containers);
    }

    /** `identity.domSignals`：身份信号选择器（命中元素的属性值当信号）。 */
    function adapterSignalSelectors(adapter) {
        return adapterStringList(adapter?.identity?.domSignals);
    }

    /**
     * 按声明顺序取第一个命中的容器；声明为空或都没命中时返回 null，由调用方退回
     * 通用容器策略（[14 §5]）。
     *
     * `groups` 是纯数据 `[{ selector, container }]`：与 DOM 无关，因此可离线判定。
     */
    function pickAdapterContainer(adapter, groups) {
        const declared = adapterCaptureSelectors(adapter);
        if (!declared.length) return null;
        const resolved = new Map();
        for (const group of Array.isArray(groups) ? groups : []) {
            if (!group || typeof group !== "object") continue;
            resolved.set(String(group.selector || ""), group.container || null);
        }
        for (const selector of declared) {
            const container = resolved.get(selector);
            if (container) return { selector, container };
        }
        return null;
    }

    /** 取某个播放器的身份信号值；没有就返回空数组。 */
    function adapterSignalValues(signals, index) {
        for (const entry of Array.isArray(signals) ? signals : []) {
            if (!entry || Number(entry.index) !== Number(index)) continue;
            return Array.isArray(entry.values) ? entry.values : [];
        }
        return [];
    }

    /**
     * 播放器快照 → 候选计划（纯函数）。
     *
     * `input.videos[i]` 须带 `index`（文档内下标）、`sources`、`readyState`、`duration`、
     * `currentTime`、`paused`、`ended`、`rect`、`viewport`，可带 `pageUrl`（就近推导出的
     * 内容页地址，缺省用 `input.pageUrl`）。`input.signals` 是 `[{ index, values }]`
     * （容器内在前、整篇文档在后，[14 §5.4]）；`input.fallbackTitles` 是
     * `{ [index]: 通用启发式标题 }`；`input.metadata` 是 `{ [index]: { nickname, description } }`
     * （`metadata` 声明的取值，[14 §5.5]）——标题模板里的 `{nickname}` 靠它才能填上。
     */
    function planAdapterDiscovery(logic, adapter, input) {
        if (!logic || ADAPTER_REQUIRED_LOGIC.some(name => typeof logic[name] !== "function")) return [];
        const settings = input && typeof input === "object" ? input : {};
        const videos = Array.isArray(settings.videos) ? settings.videos : [];
        const fallbackTitles = settings.fallbackTitles && typeof settings.fallbackTitles === "object"
            ? settings.fallbackTitles : {};
        const declaredMetadata = settings.metadata && typeof settings.metadata === "object" ? settings.metadata : {};
        const selection = logic.adapterPrimarySelection(adapter);
        // 信息流列表（`capture.catalog`）每张卡都是独立内容，不按"当前播放器"过滤。
        // 上层发现"容器里一个播放器都没有"（详情页）时会显式传 `catalog: false` 让这里
        // 回退到主播放器语义，否则正在看的视频会被整条丢掉（2026-12-05 实测 K25）。
        const catalog = typeof settings.catalog === "boolean"
            ? settings.catalog
            : (typeof logic.adapterCatalog === "function" && logic.adapterCatalog(adapter));
        const primaryIndex = logic.selectPrimaryVideoIndex(adapter, videos);
        const plans = [];
        for (let position = 0; position < videos.length; position += 1) {
            const video = videos[position] || {};
            const index = Number.isInteger(video.index) ? video.index : position;
            // `all`（含"没有适配器"的降级）时全部上报为独立候选；其余取值只认声明选出的
            // 主播放器，选不出来（-1）就没有候选。
            if (!catalog && selection !== "all" && index !== primaryIndex) continue;
            const sources = Array.isArray(video.sources) ? video.sources.map(value => String(value || "")) : [];
            const hasBlobSource = sources.some(source => source.startsWith("blob:"));
            const hasDirectSource = sources.some(source => /^https?:/i.test(source));
            if (!logic.adapterAllowsCapture(adapter, { hasBlobSource, hasDirectSource })) continue;
            const pageUrl = String(video.pageUrl || settings.pageUrl || "");
            if (!pageUrl) continue;
            const videoId = logic.videoIdFromAdapterSignals(adapter, {
                pageUrl,
                signals: adapterSignalValues(settings.signals, index)
            });
            // `identity.requireId`：取不到 ID 就丢弃，避免产生无法归属的条目（[14 §5]）
            if (!videoId && logic.adapterRequiresId(adapter)) continue;
            const resolvedPageUrl = logic.canonicalPageUrlFromAdapter(adapter, videoId, pageUrl);
            if (!resolvedPageUrl) continue;
            const declared = declaredMetadata[index] && typeof declaredMetadata[index] === "object"
                ? declaredMetadata[index] : {};
            const fallbackTitle = String(declared.description || fallbackTitles[index] || "");
            const declaredTitle = logic.adapterCandidateTitle(adapter, {
                nickname: String(declared.nickname || ""),
                description: fallbackTitle,
                videoId
            });
            plans.push({
                index,
                videoId,
                pageUrl: resolvedPageUrl,
                title: declaredTitle || fallbackTitle,
                hasBlobSource,
                hasDirectSource,
                primary: index === primaryIndex
            });
        }
        return plans;
    }

    if (typeof module === "object" && module.exports) {
        // 离线测试入口（`tests/js/test_adapter_runtime.js`）：只导出上面这层纯函数，
        // 不执行下面的 DOM / chrome 代码。
        module.exports = {
            adapterCaptureSelectors,
            adapterSignalSelectors,
            pickAdapterContainer,
            adapterSignalValues,
            planAdapterDiscovery
        };
        return;
    }

    // 背景侧下发的适配器声明：null = 尚未拿到（先按"没有适配器"跑），数组 = 已确定
    // （空数组表示背景侧也不可用）。[14 §5.3]
    var _siteAdapters = null;
    var _siteAdaptersPending = false;
    var _siteAdaptersWarned = false;
    var _siteAdaptersWaiters = [];

    /** 声明通道失败时只提醒一次（[14 §5.3]），不刷屏。 */
    function warnAdapterFallback(reason) {
        if (_siteAdaptersWarned) return;
        _siteAdaptersWarned = true;
        console.warn("[留底] 站点适配器声明不可用，本页按通用发现行为工作：", reason);
    }

    /**
     * 向背景侧要一次声明。拿到之前按"没有适配器"跑；明确失败时记空并提醒一次，
     * **不阻塞**候选发现。
     */
    function requestSiteAdapters(done) {
        if (_siteAdapters !== null) {
            if (done) done();
            return;
        }
        if (done) _siteAdaptersWaiters.push(done);
        if (_siteAdaptersPending) return;
        _siteAdaptersPending = true;
        const settle = (adapters) => {
            _siteAdaptersPending = false;
            _siteAdapters = adapters;
            const waiters = _siteAdaptersWaiters.splice(0, _siteAdaptersWaiters.length);
            for (const waiter of waiters) waiter();
        };
        try {
            chrome.runtime.sendMessage({ Message: "getSiteAdapters" }, function (response) {
                if (chrome.runtime.lastError) {
                    warnAdapterFallback(chrome.runtime.lastError.message || "send_failed");
                    settle([]);
                    return;
                }
                if (Array.isArray(response?.adapters)) {
                    settle(response.adapters);
                    return;
                }
                warnAdapterFallback(String((response && response.reason) || "no_adapters"));
                settle([]);
            });
        } catch (error) {
            warnAdapterFallback(String((error && error.message) || "send_failed"));
            settle([]);
        }
    }

    /** 当前页面命中的适配器声明；没有（含"声明没拿到"的降级）返回 null。 */
    function adapterForCurrentPage(logic) {
        if (typeof logic.matchAdapter !== "function" || !_siteAdapters) return null;
        return logic.matchAdapter(_siteAdapters, location.hostname) || null;
    }

    function closestContainer(element, selector) {
        try { return element.closest(selector); } catch (_error) { return null; }
    }

    /** 通用容器策略：没有声明、或声明的容器一个都没命中时用它（保持既有行为）。 */
    function defaultCandidateContainer(video) {
        return video.closest("article, [role='article'], [role='dialog'], figure") || video.parentElement || video;
    }

    /** 候选容器：先按 `capture.containers` 的声明顺序取，取不到再退回通用策略。 */
    function adapterCandidateContainer(video, adapter) {
        const declared = adapterCaptureSelectors(adapter);
        if (!declared.length) return defaultCandidateContainer(video);
        const picked = pickAdapterContainer(adapter, declared.map(selector => ({
            selector,
            container: closestContainer(video, selector)
        })));
        return picked ? picked.container : defaultCandidateContainer(video);
    }

    function elementSignalValues(element) {
        const values = [];
        const className = String(element.getAttribute?.("class") || "").trim();
        if (className) values.push(className);
        for (const attribute of Array.from(element.attributes || [])) {
            const value = String(attribute.value || "").trim();
            if (value) values.push(value);
        }
        return values;
    }

    /**
     * 身份信号值：`identity.domSignals` 的每个选择器命中的元素，取其属性值（含类名）。
     * 收集顺序是"候选容器内 → 整篇文档"，与 [14 §5.4] 的"先逐个 DOM 信号、再页面地址"
     * 一致；同一个值只留一次，总量有界（[07 §6.1]）。
     */
    function collectAdapterSignals(container, adapter) {
        const selectors = adapterSignalSelectors(adapter);
        const values = [];
        if (!selectors.length) return values;
        const seen = new Set();
        const scopes = [];
        if (container && container !== document.documentElement) scopes.push(container);
        scopes.push(document.documentElement || document);
        for (const scope of scopes) {
            for (const selector of selectors) {
                let elements;
                try {
                    elements = Array.from(scope.querySelectorAll(selector));
                } catch (_error) {
                    continue; // 声明里的选择器非法：跳过它，不影响其它选择器
                }
                if (typeof scope.matches === "function") {
                    try {
                        if (scope.matches(selector)) elements.unshift(scope);
                    } catch (_error) { /* 同上：非法选择器跳过 */ }
                }
                for (const element of elements.slice(0, ADAPTER_SIGNAL_ELEMENTS_PER_SELECTOR)) {
                    for (const value of elementSignalValues(element)) {
                        if (seen.has(value)) continue;
                        seen.add(value);
                        values.push(value);
                        if (values.length >= ADAPTER_SIGNAL_VALUE_LIMIT) return values;
                    }
                }
            }
        }
        return values;
    }

    function absoluteImageUrl(value) {
        const raw = String(value || "").trim();
        // 空值必须先挡掉：`new URL("", location.href)` 会返回**页面地址本身**，
        // 于是"没有声明封面"会变成一个合法但打不开的 URL（2026-12-05 抖音精选实测：
        // 弹窗缩略图 src 变成 `https://www.douyin.com/jingxuan`，图片加载失败 → 占位图）。
        if (!raw || raw === "#") return "";
        try {
            const url = new URL(raw, location.href);
            if (!["http:", "https:"].includes(url.protocol)) return "";
            // 页面自身的地址不是图片：显式排除，避免"空 → 页面地址"这类退化值穿透。
            if (url.href === location.href) return "";
            return url.href;
        } catch (_error) {
            return "";
        }
    }

    function elementScore(element) {
        const rect = element.getBoundingClientRect();
        const width = Math.max(0, Math.min(rect.right, innerWidth) - Math.max(rect.left, 0));
        const height = Math.max(0, Math.min(rect.bottom, innerHeight) - Math.max(rect.top, 0));
        const visibleArea = width * height;
        const style = getComputedStyle(element);
        if (style.display === "none" || style.visibility === "hidden" || Number(style.opacity) === 0) return 0;
        return visibleArea || Math.max(0, rect.width * rect.height * 0.05);
    }

    function videoSources(video) {
        return [video.currentSrc, video.src, ...Array.from(video.querySelectorAll("source"), source => source.src)]
            .map(value => {
                try { return new URL(value, location.href).href; } catch (_error) { return ""; }
            })
            .filter(Boolean);
    }

    function videoArtwork(video) {
        return absoluteImageUrl(video.poster || video.getAttribute("poster"));
    }

    function backgroundArtwork(element) {
        for (let current = element; current && current !== document.documentElement; current = current.parentElement) {
            const value = getComputedStyle(current).backgroundImage || "";
            const match = value.match(/url\((?:["']?)(https?:[^"')]+)(?:["']?)\)/i);
            if (match) return absoluteImageUrl(match[1]);
        }
        return "";
    }

    function metadataArtwork() {
        const values = Array.from(document.querySelectorAll(
            'meta[property="og:image"], meta[property="og:image:secure_url"], meta[name="twitter:image"], meta[itemprop="thumbnailUrl"], link[rel="image_src"]'
        ), element => element.content || element.href || "");
        for (const script of document.querySelectorAll('script[type="application/ld+json"]')) {
            try {
                const parsed = JSON.parse(script.textContent || "null");
                const records = Array.isArray(parsed) ? parsed : [parsed];
                for (const record of records) {
                    const thumbnail = record?.thumbnailUrl || record?.thumbnail?.contentUrl;
                    if (Array.isArray(thumbnail)) values.push(...thumbnail);
                    else if (thumbnail) values.push(thumbnail);
                }
            } catch (_error) { /* Ignore unrelated or malformed JSON-LD. */ }
        }
        return values.map(absoluteImageUrl).filter(Boolean);
    }

    function metadataContent(selector) {
        const element = document.querySelector(selector);
        return String(element?.getAttribute?.("content") || element?.getAttribute?.("href") || "").trim();
    }

    /** 页面级元数据标题（`og:title` / `twitter:title`）。 */
    function metadataTitle() {
        return metadataContent('meta[property="og:title"], meta[name="twitter:title"]');
    }

    /**
     * 声明元数据（`metadata.nickname|description|cover`，[14 §5.5]）：先候选容器、再整篇
     * 文档，按声明属性取值，再交给 `pickDeclaredValue` 取第一个有效值。没有声明、写法不
     * 合法或取不到时返回空串，调用方按"没有这段声明"降级（A-122）。
     */
    function declaredMetadataValue(logic, adapter, key, container) {
        const field = logic?.adapterMetadataField?.(adapter, key);
        if (!field || !field.selectors?.length) return "";
        const scopes = [];
        if (container && container !== document.documentElement) scopes.push(container);
        scopes.push(document.documentElement || document);
        const values = [];
        for (const scope of scopes) {
            for (const selector of field.selectors) {
                let elements;
                try { elements = scope.querySelectorAll(selector); } catch (_error) { continue; }
                for (const element of Array.from(elements).slice(0, 8)) {
                    const raw = field.attribute === "text"
                        ? (element.textContent || "")
                        : (element.getAttribute?.(field.attribute) || "");
                    const value = String(raw || "").trim();
                    if (value) values.push(value);
                }
            }
        }
        if (!values.length) return "";
        return logic.pickDeclaredValue?.(values) || values[0];
    }

    /** 声明的封面地址（绝对化后可直接交给 `<img>`）。 */
    function declaredArtwork(logic, adapter, container) {
        return absoluteImageUrl(declaredMetadataValue(logic, adapter, "cover", container));
    }

    /**
     * 从 `<video>` 向上找**最近一层带封面图**的祖先（参考项目
     * `videoArtwork(video) || backgroundArtwork(video)` 的等价实现）。
     *
     * 2026-12-05 实测（`capture-20261205-07.jsonl`）：候选里的 `thumbnailUrl` 全是空串，
     * 而同一个播放器往上第 3 层 `div.modalPlayer` 里就有 640×360 的 `p3-pc-sign` 封面。
     * 原因是我们按适配器容器取图，容器层数比真实封面所在层浅。这里改成"逐层向上、
     * 最近的带图祖先就用它"，与用户肉眼看到的"这张卡有没有封面"一致。
     */
    function nearestArtworkImages(video, limit = 3) {
        const usable = image => {
            const source = absoluteImageUrl(image.currentSrc || image.src
                || image.getAttribute?.("data-src") || "");
            if (!source || /^data:/i.test(source)) return "";
            const width = Math.max(Number(image.naturalWidth) || 0,
                Math.round(image.getBoundingClientRect?.().width || 0));
            const height = Math.max(Number(image.naturalHeight) || 0,
                Math.round(image.getBoundingClientRect?.().height || 0));
            if (width && height) {
                const short = Math.min(width, height);
                const long = Math.max(width, height);
                // 头像（接近正方形且长边 <200）不是封面。
                if (long < 200 && short / long > 0.9) return "";
                if (width < 96 || height < 54) return "";
            }
            return source;
        };
        let node = video?.parentElement;
        for (let depth = 0; node && node !== document.documentElement && depth < 8; depth += 1) {
            const sources = Array.from(node.querySelectorAll?.("img") || [])
                .map(usable)
                .filter(Boolean);
            if (sources.length) return sources.slice(0, limit);
            node = node.parentElement;
        }
        return [];
    }

    /** 容器内的"大图"（≥160×90，按可视权重排序）——通用封面链的附近图片来源。 */
    function containerArtwork(container) {        if (!container?.querySelectorAll) return [];
        const fromSrcset = image => {
            const raw = image.getAttribute?.("srcset") || image.getAttribute?.("data-srcset") || "";
            const first = raw.split(",")[0]?.trim().split(/\s+/)[0] || "";
            return first || image.getAttribute?.("data-src") || "";
        };
        const images = Array.from(container.querySelectorAll("img"))
            // 信息流卡片里封面常是**懒加载**：`src` 为空、真实地址在 `data-src`/`srcset`，
            // 而且未进入视口时 `naturalWidth`/`width` 都是 0。旧版只按这两项过滤，会把
            // 除首屏外所有卡片的封面都丢掉（2026-12-05 抖音精选实测：第 1 张有图，其余全是占位）。
            // 现在用"已解码尺寸 / layout 尺寸 / 懒加载属性"三者择一判定，再按显示面积排序，
            // 头像这种小图仍会被 96×54 的下限挡掉。
            .map(image => {
                const box = typeof image.getBoundingClientRect === "function"
                    ? image.getBoundingClientRect() : { width: 0, height: 0 };
                const width = Math.max(image.naturalWidth || 0, image.width || 0, box.width || 0);
                const height = Math.max(image.naturalHeight || 0, image.height || 0, box.height || 0);
                const lazySource = fromSrcset(image) || image.getAttribute("data-src") || "";
                return {
                    image,
                    source: absoluteImageUrl(image.currentSrc || image.src || lazySource),
                    width,
                    height,
                    lazy: Boolean(lazySource)
                };
            })
            .filter(item => item.source && !/^data:/i.test(item.source))
            // 头像/图标排除：宽高都已知且接近正方形（1:1）的小图不是封面。信息流的
            // 作者头像正好是 100×100，旧逻辑会把它当"大图"选走（2026-12-05 实测）。
            .filter(item => {
                if (!item.width || !item.height) return true;
                const short = Math.min(item.width, item.height);
                const long = Math.max(item.width, item.height);
                if (long < 200 && short / long > 0.9) return false;
                return item.width >= 96 && item.height >= 54;
            })
            // 先按显示面积（已加载的封面面积最大），再按既有元素评分。
            .sort((left, right) => ((right.width * right.height) - (left.width * left.height))
                || (elementScore(right.image) - elementScore(left.image)))
            .slice(0, 4)
            .map(item => item.source)
            .filter(Boolean);
        if (images.length) return images;
        // 容器里没有可用大图时，向上找一层：详情页的播放器容器常常只包 `<video>`，
        // 封面/背景图在它的兄弟节点里（2026-12-05 实测：详情页只拿到占位图）。
        const parent = container.parentElement;
        if (parent && parent !== document.documentElement) {
            const fromParent = Array.from(parent.querySelectorAll("img"))
                .map(image => {
                    const box = typeof image.getBoundingClientRect === "function"
                        ? image.getBoundingClientRect() : { width: 0, height: 0 };
                    const width = Math.max(image.naturalWidth || 0, image.width || 0, box.width || 0);
                    const height = Math.max(image.naturalHeight || 0, image.height || 0, box.height || 0);
                    return { source: absoluteImageUrl(image.currentSrc || image.src || fromSrcset(image)), width, height };
                })
                .filter(item => item.source && item.width >= 160 && item.height >= 90)
                .sort((left, right) => (right.width * right.height) - (left.width * left.height))
                .slice(0, 2)
                .map(item => item.source);
            if (fromParent.length) return fromParent;
        }
        const background = backgroundArtwork(container);
        return background ? [background] : [];
    }

    /**
     * 上游数据自带的 DRM 信号：`drm` / `pssh` / `keySystem` 任一为真值即置真。
     * 真值判据与候选逻辑的 `pagePathFlag` / `intrinsicDrmSignal` 同一套：`true` / 非空（trim 后）
     * 字符串 / 非零数字 / 非空数组才算命中；**对象值（含空对象）不算命中**，复杂结构一律交给
     * 声明的 `drmPaths` 表达。
     * 没有这些字段就保持 false —— 绝不无中生有（与声明通道的静默降级同口径）。
     */
    function upstreamDrmSignal(...sources) {
        for (const source of sources) {
            if (!source || typeof source !== "object") continue;
            let keys;
            try {
                keys = Object.keys(source);
            } catch (_error) {
                continue;
            }
            for (const key of keys) {
                const name = String(key).toLowerCase();
                if (name !== "drm" && name !== "pssh" && name !== "keysystem") continue;
                const value = source[key];
                if (value === true) return true;
                if (typeof value === "string" && value.trim()) return true;
                if (typeof value === "number" && value !== 0) return true;
                if (Array.isArray(value) && value.length) return true;
            }
        }
        return false;
    }

    function discoverStructuredPageResolver(logic) {
        const videoUrlMeta = metadataContent('meta[property="og:video"], meta[property="og:video:url"], meta[property="og:video:secure_url"]');
        // 结构化信号对象：既是地址推导的入参，也是这条通道的"上游数据"（DRM 信号只从它透传）。
        const structuredSignals = {
            ogType: metadataContent('meta[property="og:type"]'),
            twitterCard: metadataContent('meta[name="twitter:card"]'),
            canonicalUrl: metadataContent('meta[property="og:url"], link[rel="canonical"]'),
            playerUrl: metadataContent('meta[name="twitter:player"]'),
            videoUrl: videoUrlMeta
        };
        const pageUrl = logic?.chooseStructuredVideoPageUrl?.(location.href, structuredSignals) || "";
        if (!pageUrl) return false;
        const duration = Number(metadataContent('meta[property="video:duration"], meta[property="og:video:duration"]')) || 0;
        // 证据门槛（2026-12-05）：抖音精选这类页面会命中 `chooseStructuredVideoPageUrl`
        // 但 meta 里**没有任何媒体信息**——候选地址就是页面本身、时长为 0、封面为空，
        // 入列后表现为"标题=页面标题、点下载下到的是网页"。没有 og:video 也没有时长时，
        // 这条通道不成立，交给通用播放器发现与声明通道。
        if (!videoUrlMeta && !(duration > 0)) return false;
        const width = Number(metadataContent('meta[property="og:video:width"]')) || 0;
        const height = Number(metadataContent('meta[property="og:video:height"]')) || 0;
        const groupKey = `page:${logic.stableVisualKey(pageUrl, 0, duration)}`;
        // 去重键必须带上"这条内容"的身份（groupKey），不能只用页面地址：抖音精选、
        // Instagram 这类同一 URL 原地换视频的页面，按 pageUrl 去重会让刷新后的新视频
        // 永远进不来（2026-12-05 修）。
        if (_pageResolverSent.has(groupKey)) return false;
        const title = metadataContent('meta[property="og:title"], meta[name="twitter:title"]')
            || String(document.title || "网页视频").slice(0, 220);
        const thumbnailUrl = absoluteImageUrl(metadataContent(
            'meta[property="og:image"], meta[property="og:image:secure_url"], meta[name="twitter:image"]'
        ));
        _pageResolverSent.set(groupKey, { thumbnailUrl });
        chrome.runtime.sendMessage({
            Message: "addMedia",
            url: pageUrl,
            href: location.href,
            extraExt: "mp4",
            mime: "video/mp4",
            requestId: `page-resolver-metadata-${groupKey}`,
            requestHeaders: {
                referer: location.href,
                origin: location.origin,
                "user-agent": navigator.userAgent
            },
            mediaMeta: {
                resolver: "page",
                role: "video",
                streamId: groupKey,
                title: title.slice(0, 220),
                label: "页面视频 · 最佳可用",
                width,
                height,
                duration,
                thumbnailUrl,
                groupKey,
                qualitySource: "structured_page_metadata",
                separateAv: true,
                drm: upstreamDrmSignal(structuredSignals)
            }
        }, () => { void chrome.runtime.lastError; });
        return true;
    }

    function captureVideoFrame(video) {
        const logic = globalThis.EagleBridgeCandidateLogic;
        if (!logic || !video || video.readyState < 2 || !video.videoWidth || !video.videoHeight) return "";
        try {
            const scale = Math.min(1, 360 / video.videoWidth, 202 / video.videoHeight);
            const canvas = document.createElement("canvas");
            canvas.width = Math.max(1, Math.round(video.videoWidth * scale));
            canvas.height = Math.max(1, Math.round(video.videoHeight * scale));
            const context = canvas.getContext("2d", { alpha: false });
            if (!context) return "";
            context.drawImage(video, 0, 0, canvas.width, canvas.height);
            return logic.safeFrameDataUrl(canvas.toDataURL("image/jpeg", 0.72));
        } catch (_error) {
            // Cross-origin players can taint a canvas. Poster/metadata remains
            // available, but a generic website icon must never pretend to be
            // a frame from the video.
            return "";
        }
    }

    function cachedVideoFrame(video, groupKey) {
        if (!video || !groupKey) return "";
        const cached = _framePreviewCache.get(groupKey);
        if (cached && Date.now() - cached.capturedAt < 1500) return cached.dataUrl;
        const dataUrl = captureVideoFrame(video);
        if (dataUrl) {
            _framePreviewCache.set(groupKey, { dataUrl, capturedAt: Date.now() });
            if (_framePreviewCache.size > 8) {
                const oldest = [..._framePreviewCache.entries()].sort((left, right) => left[1].capturedAt - right[1].capturedAt)[0];
                if (oldest) _framePreviewCache.delete(oldest[0]);
            }
        }
        return dataUrl;
    }

    function collectMediaVisualContext(mediaUrl) {
        const logic = globalThis.EagleBridgeCandidateLogic;
        if (!logic) return { thumbnailUrl: "" };
        let target = "";
        try { target = new URL(String(mediaUrl || ""), location.href).href; } catch (_error) { /* keep empty */ }
        const videos = Array.from(document.querySelectorAll("video"))
            .map((video, ordinal) => ({
                video,
                ordinal,
                sources: videoSources(video),
                artwork: videoArtwork(video),
                score: elementScore(video),
                playing: !video.paused && !video.ended && video.readyState >= 2
            }))
            .sort((left, right) => (Number(right.playing) - Number(left.playing)) || right.score - left.score);
        const visualMatch = logic.resolveVisualMatch(videos, target);
        const exactVideos = visualMatch.matches;
        const selected = visualMatch.selected;
        const exact = exactVideos.map(item => item.artwork).filter(Boolean);
        const nearby = [];
        for (const item of exactVideos.slice(0, 3)) {
            const container = item.video.closest("figure, article, [role='dialog'], [class*='player'], [class*='video']") || item.video.parentElement;
            nearby.push(...containerArtwork(container));
        }
        const duration = Number(selected?.video?.duration);
        const selectedSource = selected?.sources?.[0] || selected?.video?.currentSrc || location.href;
        // 分组键只由"媒体来源 + 播放器序号 + 时长"决定（站点无关）。
        // 旧版还会用站点 DOM 特征（`data-e2e` 等）取站点自身的视频 ID；
        // 那属站点专用逻辑，已按 07 §2 移出扩展包（阶段 3 的适配器）。
        const groupKey = selected
            ? logic.stableVisualKey(selectedSource, selected.ordinal, duration)
            : "";
        const rect = selected?.video?.getBoundingClientRect?.();
        const selectedContainer = selected?.video?.closest?.("article, [role='article'], [role='dialog'], figure")
            || selected?.video?.parentElement;
        const captureRect = rect && rect.width >= 48 && rect.height >= 27
            && rect.bottom > 0 && rect.right > 0 && rect.top < innerHeight && rect.left < innerWidth
            ? {
                x: Math.max(0, rect.left),
                y: Math.max(0, rect.top),
                width: Math.min(innerWidth, rect.right) - Math.max(0, rect.left),
                height: Math.min(innerHeight, rect.bottom) - Math.max(0, rect.top),
                viewportWidth: innerWidth,
                viewportHeight: innerHeight
            }
            : null;
        const pageAdapter = adapterForCurrentPage(logic);
        const declaredCover = selected ? declaredArtwork(logic, pageAdapter, selectedContainer) : "";
        const metadataCover = metadataArtwork();
        return {
            thumbnailUrl: selected
                ? logic.selectThumbnail({
                    declared: declaredCover ? [declaredCover] : [],
                    exact,
                    nearby,
                    metadata: metadataCover
                })
                : "",
            // 页面级封面/标题：与"这次请求是否与播放器一一对上"无关，背景侧用它兜底（14 §5.5）。
            pageArtwork: declaredCover || (metadataCover[0] || ""),
            pageTitle: metadataTitle(),
            frameDataUrl: cachedVideoFrame(selected?.video, groupKey),
            groupKey,
            duration: Number.isFinite(duration) && duration > 0 ? duration : 0,
            width: Number(selected?.video?.videoWidth) || 0,
            height: Number(selected?.video?.videoHeight) || 0,
            title: selected ? pageResolverTitle(selected.video, selectedContainer) : "",
            captureRect,
            visualMatch: visualMatch.kind
        };
    }

    function embeddingFrameRect(frameUrl) {
        let target = "";
        try { target = new URL(String(frameUrl || ""), location.href).href; } catch (_error) { return null; }
        const frames = Array.from(document.querySelectorAll("iframe"));
        const exact = frames.find(frame => {
            try { return new URL(frame.src, location.href).href === target; } catch (_error) { return false; }
        });
        const sameDocument = exact || frames.find(frame => {
            try {
                const left = new URL(frame.src, location.href);
                const right = new URL(target);
                return left.origin === right.origin && left.pathname === right.pathname;
            } catch (_error) { return false; }
        });
        const rect = sameDocument?.getBoundingClientRect?.();
        if (!rect || rect.width < 48 || rect.height < 27) return null;
        return {
            x: Math.max(0, rect.left),
            y: Math.max(0, rect.top),
            width: Math.min(innerWidth, rect.right) - Math.max(0, rect.left),
            height: Math.min(innerHeight, rect.bottom) - Math.max(0, rect.top),
            viewportWidth: innerWidth,
            viewportHeight: innerHeight
        };
    }

    // 去重表：`groupKey -> { thumbnailUrl }`。用 Map 而不是 Set，是为了区分"发过但当时
    // 没有封面"，这种候选后续补到封面时要允许补发一次（K26 根因：卡片 DOM 比播放器晚就绪）。
    var _pageResolverSent = new Map();
    var _pageResolverSchedule = null;
    var _pageResolverStarted = false;
    var _pageResolverObserving = false;
    var _pageLocationTimer = null;
    var _pageLocationTracker = null;

    function pageResolverTitle(video, container) {
        const textValues = selector => Array.from(container?.querySelectorAll?.(selector) || [], element =>
            element.getAttribute?.("content") || element.getAttribute?.("aria-label") || element.textContent || ""
        ).slice(0, 24);
        const captions = textValues([
            "figcaption", "[itemprop='caption']", "[itemprop='description']",
            "[itemprop='headline']", "[aria-description]"
        ].join(","));
        const headings = textValues("h1, h2, h3, [role='heading'], [itemprop='name']");
        const lines = String(container?.innerText || container?.textContent || "")
            .split(/[\r\n]+/).map(value => value.trim()).filter(Boolean).slice(0, 60);
        const imageAlts = Array.from(container?.querySelectorAll?.("img[alt]") || [], image => image.getAttribute("alt") || "").slice(0, 12);
        const declaredPageTitle = metadataTitle();
        return globalThis.EagleBridgeCandidateLogic.selectContentTitle?.({
            metadataTitle: declaredPageTitle ? [declaredPageTitle] : [],
            captions,
            headings,
            lines,
            imageAlts,
            fallback: document.title || "网页视频"
        }) || String(document.title || "网页视频").slice(0, 220);
    }

    function nearbyVideoContent(video, logic) {
        const currentPageUrl = logic.chooseContentPageUrl(location.href, []);
        let element = video;
        for (let depth = 0; element && depth < 16; depth += 1, element = element.parentElement) {
            const links = [];
            if (element.matches?.("a[href]") && element.href) links.push(element.href);
            links.push(...Array.from(element.querySelectorAll?.("a[href]") || [], link => link.href).slice(0, 64));
            const linkedPageUrl = logic.chooseNearbyContentPageUrl?.(location.href, [links]) || "";
            if (linkedPageUrl && linkedPageUrl !== currentPageUrl) {
                return {
                    container: element.matches?.("a[href]") ? element.parentElement || element : element,
                    pageUrl: linkedPageUrl
                };
            }
        }
        const container = video.closest("article, [role='article'], [role='dialog'], figure") || video.parentElement;
        return { container, pageUrl: currentPageUrl };
    }

    /**
     * 页面解析器发现（站点无关 + 声明驱动）。
     *
     * 按 07 §2，扩展源码里**禁止**出现站点名判断：站点差异全部来自声明数据
     * （包内的 `site-adapters.json`，[14 §5]）——先用 `matchAdapter` 选中当前页面的
     * 适配器，再按它的 `capture` / `identity` / `title` 决定报哪些候选、报成什么样。
     * 没有声明（含"声明没拿到"的降级）时 `matchAdapter` 返回 null，下面每一步都退回
     * 通用行为（[14 §5.3]）。
     *
     * 通用规则仍然只处理"页面自己供给媒体"的播放器：能否直连由声明的
     * `allowDirectStream` / `requireBlobSource` 决定，未声明时等价于"只认 blob 源"。
     */
    function discoverPageResolvers() {
        if (window.top !== window) return;
        const logic = globalThis.EagleBridgeCandidateLogic;
        if (!logic?.chooseContentPageUrl) return;
        discoverStructuredPageResolver(logic);

        const adapter = adapterForCurrentPage(logic);
        const candidates = [];
        // 信息流列表（`capture.catalog`）：只收卡片容器里的播放器，每张卡都是独立内容。
        const catalog = typeof logic.adapterCatalog === "function" && logic.adapterCatalog(adapter);
        const catalogContainer = catalog && typeof logic.adapterCatalogContainer === "function"
            ? logic.adapterCatalogContainer(adapter) : "";
        // 选择器由适配器声明带入，写错不该让整轮扫描抛错（浏览器会抛 SyntaxError）。
        const inCatalogCard = video => {
            if (!catalogContainer) return true;
            try {
                return Boolean(video.closest(catalogContainer));
            } catch (error) {
                return true;
            }
        };
        let scopedVideos = Array.from(document.querySelectorAll("video"));
        let catalogEffective = catalog;
        if (catalog && catalogContainer) {
            const insideCards = scopedVideos.filter(inCatalogCard);
            if (insideCards.length) {
                scopedVideos = insideCards;
            } else {
                // 详情页（`/video/<id>`）的播放器不在列表卡片里：退回普通模式，
                // 否则"正在看的这个视频"会被容器约束整条丢掉（2026-12-05 实测）。
                catalogEffective = false;
            }
        }
        for (const video of scopedVideos.slice(0, 32)) {
            if (video.readyState < 2) continue;
            const rect = video.getBoundingClientRect();
            const content = nearbyVideoContent(video, logic);
            candidates.push({
                video,
                container: adapterCandidateContainer(video, adapter),
                pageUrl: content.pageUrl,
                snapshot: {
                    index: candidates.length,
                    sources: videoSources(video),
                    readyState: video.readyState,
                    duration: Number(video.duration) || 0,
                    currentTime: Number(video.currentTime) || 0,
                    paused: video.paused,
                    ended: video.ended,
                    rect: {
                        left: Number(rect.left) || 0,
                        top: Number(rect.top) || 0,
                        width: Number(rect.width) || 0,
                        height: Number(rect.height) || 0
                    },
                    viewport: { width: innerWidth, height: innerHeight }
                }
            });
        }
        const fallbackTitles = {};
        const declaredMetadata = {};
        candidates.forEach((candidate, index) => {
            const containerTitle = pageResolverTitle(candidate.video, candidate.container);
            fallbackTitles[index] = containerTitle;
            // `metadata` 声明（[14 §5.5]）：昵称/描述用于标题模板，封面用于封面链最高优先级。
            // 2026-12-05：声明选择器全落空时（抖音精选弹层没有 data-e2e），退一步用
            // 容器文本里的「@作者」与容器标题——否则标题只能落到 document.title。
            const declaredNickname = declaredMetadataValue(logic, adapter, "nickname", candidate.container);
            const declaredDescription = declaredMetadataValue(logic, adapter, "description", candidate.container);
            const pageTitle = String(document.title || "");
            declaredMetadata[index] = {
                nickname: declaredNickname
                    || logic.selectAuthorHandle?.(candidate.container?.innerText || "") || "",
                description: declaredDescription
                    || (containerTitle && containerTitle !== pageTitle ? containerTitle : ""),
                cover: declaredArtwork(logic, adapter, candidate.container)
            };
        });
        const plans = planAdapterDiscovery(logic, adapter, {
            pageUrl: location.href,
            videos: candidates.map(candidate => candidate.snapshot),
            catalog: catalogEffective,
            signals: candidates.map((candidate, index) => ({
                index,
                values: collectAdapterSignals(candidate.container, adapter)
            })),
            fallbackTitles,
            metadata: declaredMetadata
        });
        for (const plan of plans) {
            const candidate = candidates[plan.index];
            if (!candidate) continue;
            const video = candidate.video;
            const duration = Number(video.duration);
            const groupKey = `page:${logic.stableVisualKey(plan.pageUrl, 0, duration)}`;
            // 同页面原地换视频（抖音精选、IG 无限流）也要生成新候选：去重看内容身份，
            // 不看页面地址（2026-12-05 修；此前刷新后新视频永远进不来）。
            const sentBefore = _pageResolverSent.get(groupKey);
            const frameDataUrl = captureVideoFrame(video);
            // 封面链（[14 §5.5]，2026-12-05 照参考项目收口）：声明封面 → `<video poster>`
            // → **播放器自身向上找的 `background-image`** → 容器里最大的那张图 → `og:image`。
            // 顺序固定、不再交给"附近图片里挑最大的"：信息流卡片的头像 100×100 面积不小，
            // 排序一抖就会把头像当封面（参考项目也是固定顺序，见
            // `download_video/chrome-extension/js/content-script.js:417`）。
            const videoBackground = backgroundArtwork(video);
            const containerCovers = nearestArtworkImages(video);
            const thumbnailUrl = declaredMetadata[plan.index]?.cover
                || videoArtwork(video)
                || videoBackground
                || containerCovers[0]
                || metadataArtwork()[0]
                || "";
            // 发送时机（K26 根因）：候选在播放器 `readyState>=2` 时立刻发出，但那一刻卡片
            // 的文字与封面图往往还没渲染完（实测：标题退化成 `document.title`、按钮文字
            // "进入全屏H"，`thumbnailUrl` 为空）。发出去之后又被 `_pageResolverSent` 与后台
            // 按 URL 去重挡住，永远补不上。这里改成：半成品先不发；发过之后如果补到了封面，
            // 允许补发一次 `update`。
            const documentTitle = String(document.title || "").trim();
            const hasThumbnail = Boolean(thumbnailUrl);
            const hasCardTitle = Boolean(plan.title && plan.title !== documentTitle);
            if (sentBefore) {
                // 已经发过：只有"当时没封面、现在有封面"才补发一次更新，其余跳过。
                if (!hasThumbnail || sentBefore.thumbnailUrl) continue;
                _pageResolverSent.set(groupKey, { ...sentBefore, thumbnailUrl });
                chrome.runtime.sendMessage({
                    Message: "addMedia",
                    update: true,
                    url: plan.pageUrl,
                    href: location.href,
                    extraExt: "mp4",
                    mime: "video/mp4",
                    requestId: `page-resolver-${groupKey}`,
                    requestHeaders: {
                        referer: location.href,
                        origin: location.origin,
                        "user-agent": navigator.userAgent
                    },
                    mediaMeta: {
                        resolver: "page",
                        role: "video",
                        streamId: groupKey,
                        title: plan.title,
                        label: "页面已加载 · 最佳可用",
                        catalogItem: catalog === true,
                        width: Number(video.videoWidth) || 0,
                        height: Number(video.videoHeight) || 0,
                        duration: Number.isFinite(duration) && duration > 0 ? duration : 0,
                        thumbnailUrl,
                        frameDataUrl,
                        groupKey,
                        qualitySource: "desktop_page_resolver",
                        separateAv: true,
                        drm: upstreamDrmSignal(video, plan, declaredMetadata[plan.index])
                    }
                }, () => { void chrome.runtime.lastError; });
                continue;
            }
            // 首次发送：卡片还没文字、也没封面时先不发（不记去重），等下一次 DOM 变动再来，
            // 否则会把半成品候选锁死成"页面标题 + 占位图"。
            if (!hasThumbnail && !hasCardTitle) continue;
            _pageResolverSent.set(groupKey, { thumbnailUrl });
            chrome.runtime.sendMessage({
                Message: "addMedia",
                url: plan.pageUrl,
                href: location.href,
                extraExt: "mp4",
                mime: "video/mp4",
                requestId: `page-resolver-${groupKey}`,
                requestHeaders: {
                    referer: location.href,
                    origin: location.origin,
                    "user-agent": navigator.userAgent
                },
                mediaMeta: {
                    resolver: "page",
                    role: "video",
                    streamId: groupKey,
                    title: plan.title,
                    label: "页面已加载 · 最佳可用",
                    // 信息流列表：这张卡本身就是一条独立内容，界面按"真实候选"处理。
                    catalogItem: catalog === true,
                    width: Number(video.videoWidth) || 0,
                    height: Number(video.videoHeight) || 0,
                    duration: Number.isFinite(duration) && duration > 0 ? duration : 0,
                    thumbnailUrl,
                    frameDataUrl,
                    groupKey,
                    qualitySource: "desktop_page_resolver",
                    separateAv: true,
                    drm: upstreamDrmSignal(video, plan, declaredMetadata[plan.index])
                }
            }, () => { void chrome.runtime.lastError; });
        }

        reportDeclaredPageData(logic, adapter, declaredMetadata);
    }

    // `pageData` 已经上报过的地址（[14 §5.5]）：同一地址只报一次，避免播放器每次
    // DOM 变动都重复入列。
    const _pageDataSent = new Set();
    // `pageData.request`（页面 API 二次请求）的两级去重：
    // - `_pageApiSent` 记**画质标识**（`dedupeKey`）而不是签名地址 —— 签名每次刷新
    //   都不一样，按地址去重会让同一档位反复入列；
    // - `_pageApiAttempts` 限制同一请求最多发 2 次（CDN/接口偶发失败可重试一次），
    //   成功后把地址记进 `_pageApiDone`，同一个调度周期里不再重复请求。
    const _pageApiSent = new Set();
    const _pageApiAttempts = new Map();
    const _pageApiDone = new Set();
    const _pageApiAttemptCap = 2;

    // ——— 页面取数请求的发送闸门（同一时刻只允许一个在飞 + 自适应退避）———
    //
    // 背景侧每收到一次取数请求就要 executeScript 进页面主世界读全量数据；DOM 抖动
    // （250ms 去抖）会让它被反复触发。这里收口成三层：
    // - 在飞：未收到应答前不再发；排队中的请求共用同一次发送的应答；
    // - 间隔：两次发送至少间隔 `intervalMs`。初始 1000ms；应答失败（含 in_flight /
    //   throttled / circuit_open）或这次没有新增候选时 ×2（上限 30000ms）；有新增候选、
    //   页面地址变化、声明（globals / scriptMarkers / jsonScripts）变化时打回 1000ms；
    // - 兜底：应答迟迟不来时按失败收尾，避免闸门永久卡死。
    // 间隔下限恒为 1000ms —— 无论 DOM 怎么抖，绝不超过每秒一次。
    const PAGE_DATA_COLLECT_MIN_INTERVAL_MS = 1000;
    const PAGE_DATA_COLLECT_MAX_INTERVAL_MS = 30000;
    const PAGE_DATA_COLLECT_TIMEOUT_MS = 60000;
    var _pageDataCollectInFlight = false;
    var _pageDataCollectIntervalMs = PAGE_DATA_COLLECT_MIN_INTERVAL_MS;
    var _pageDataCollectLastAt = 0;
    var _pageDataCollectDeclarationKey = "";
    var _pageDataCollectPageUrl = "";
    var _pageDataCollectDeclaration = null;
    var _pageDataCollectTimer = null;
    var _pageDataCollectWaiters = [];

    /** 声明的取数入口指纹：globals / scriptMarkers / jsonScripts 变了就算"声明变了"。 */
    function pageDataDeclarationKey(declaration) {
        if (!declaration) return "";
        try {
            return JSON.stringify([
                declaration.globals || [],
                declaration.scriptMarkers || [],
                declaration.jsonScripts || []
            ]);
        } catch (_error) {
            return "";
        }
    }

    /**
     * 请求一次页面取数。允许发就立刻发；已有在飞或未到间隔就排队，到点（或在飞那次
     * 应答回来后）再评估。`onResponse(response, failed)` 在这次发送的应答回来时调用，
     * 返回 true 表示"这次有新增候选"（闸门据此决定退避还是复位）。
     */
    function requestPageDataCollect(declaration, onResponse) {
        _pageDataCollectDeclaration = declaration;
        const key = pageDataDeclarationKey(declaration);
        const url = String(location.href || "");
        if (key !== _pageDataCollectDeclarationKey || url !== _pageDataCollectPageUrl) {
            _pageDataCollectDeclarationKey = key;
            _pageDataCollectPageUrl = url;
            _pageDataCollectIntervalMs = PAGE_DATA_COLLECT_MIN_INTERVAL_MS;
        }
        if (typeof onResponse === "function") _pageDataCollectWaiters.push(onResponse);
        if (_pageDataCollectInFlight || _pageDataCollectTimer) return;
        const waitMs = _pageDataCollectIntervalMs - (Date.now() - _pageDataCollectLastAt);
        if (waitMs > 0) {
            _pageDataCollectTimer = setTimeout(() => {
                _pageDataCollectTimer = null;
                flushPageDataCollect();
            }, waitMs);
            return;
        }
        flushPageDataCollect();
    }

    /** 发一次取数请求，并把这批等待者交给同一个应答。 */
    function flushPageDataCollect() {
        const declaration = _pageDataCollectDeclaration;
        if (!declaration) return;
        const waiters = _pageDataCollectWaiters.splice(0, _pageDataCollectWaiters.length);
        _pageDataCollectInFlight = true;
        _pageDataCollectLastAt = Date.now();
        let settled = false;
        const finish = (response, failed) => {
            if (settled) return;
            settled = true;
            try { clearTimeout(timeout); } catch (_error) { /* 已触发 */ }
            _pageDataCollectInFlight = false;
            let progressed = false;
            for (const waiter of waiters) {
                try {
                    if (waiter(response, failed) === true) progressed = true;
                } catch (_error) { /* 单个等待者出错不影响其它等待者与闸门状态 */ }
            }
            _pageDataCollectIntervalMs = progressed
                ? PAGE_DATA_COLLECT_MIN_INTERVAL_MS
                : Math.min(PAGE_DATA_COLLECT_MAX_INTERVAL_MS, _pageDataCollectIntervalMs * 2);
            if (_pageDataCollectWaiters.length) requestPageDataCollect(_pageDataCollectDeclaration, null);
        };
        const timeout = setTimeout(() => finish(null, true), PAGE_DATA_COLLECT_TIMEOUT_MS);
        try {
            chrome.runtime.sendMessage({
                Message: "collectPageData",
                globals: declaration.globals,
                scriptMarkers: declaration.scriptMarkers,
                jsonScripts: declaration.jsonScripts
            }, function (response) {
                const failed = Boolean(chrome.runtime.lastError) || !response || response.ok !== true;
                finish(response, failed);
            });
        } catch (_error) {
            finish(null, true);
        }
    }

    /**
     * 候选的 `mime`：按声明的 role 推导。字幕候选**不得**带 `video/*`（否则会被当成视频轨
     * 参与分轨合并），按扩展名给字幕 MIME；音频与视频的既有推导保持不变。
     */
    function declaredCandidateMime(candidate) {
        const role = String((candidate && candidate.role) || "").trim().toLowerCase();
        if (role === "audio") return "audio/mp4";
        if (role !== "subtitle") return "video/mp4";
        // 字幕按扩展名给 MIME：声明的 `extraExt` 优先，其次地址后缀；都判断不了给 text/plain。
        let extension = String((candidate && candidate.extraExt) || "").trim().toLowerCase().replace(/^\./, "");
        if (!extension) {
            try {
                const match = new URL(String((candidate && candidate.url) || "")).pathname.match(/\.([A-Za-z0-9]{1,8})$/);
                extension = match ? match[1].toLowerCase() : "";
            } catch (_error) { extension = ""; }
        }
        if (extension === "vtt") return "text/vtt";
        if (extension === "srt") return "application/x-subrip";
        if (extension === "ass" || extension === "ssa") return "text/x-ssa";
        return "text/plain";
    }

    /**
     * 页面内联数据通道（`pageData`，[14 §5.5] / A-121）。
     *
     * 内容脚本只把"读哪些全局量 / 哪种内联脚本标记 / 哪个带 id 的 JSON 脚本"交给背景侧，
     * 由它在页面主世界只读地取一次；拿到 JSON 后按声明的 `streams` 产出候选。**没有声明、
     * 取不到、解析失败、为空、超限**都静默降级（A-122），既不影响上面那条通用发现路径，
     * 也不产出任何候选。
     */
    function reportDeclaredPageData(logic, adapter, declaredMetadata, onResult) {
        const declaration = logic?.pageDataDeclaration?.(adapter);
        if (!declaration || !declaration.usable) {
            if (onResult) onResult(false);
            return;
        }
        const pageCover = metadataArtwork()[0] || "";
        const pageTitle = metadataTitle() || String(document.title || "");
        // 内联数据取不到时，二次请求通道可能仍然成立：`request` 只依赖内建页面变量
        // （URL 模板里只有 `{videoId}` / `{pageUrl}` 之类，params 为空）时，这次请求本身
        // 不读页面数据。观看页正是这种情形——没有内联播放器配置，只能改成"由背景侧取
        // 播放器页 HTML，再按脚本标记抽 JSON"；这条通道不该等内联数据。
        // 需要页面参数的站点保持原重试行为（页面数据晚到时还要再试），不在这里放弃。
        const requestWithoutPageData = () => {
            const request = declaration.request;
            if (!request || !request.usable) return false;
            if (Object.keys(request.params || {}).length > 0) return false;
            postDeclaredPageApi(logic, adapter, declaration, null, pageTitle, pageCover);
            if (onResult) onResult(true);
            return true;
        };
        const settle = (pageData) => {
            if (!pageData) {
                if (!requestWithoutPageData() && onResult) onResult(false);
                return false;
            }
            let candidates = [];
            try {
                candidates = logic.pageDataStreamCandidates?.(adapter, pageData, { pageUrl: location.href }) || [];
            } catch (_error) {
                candidates = [];
            }
            const hasAudio = candidates.some(candidate => candidate.role === "audio");
            // 闸门按"这次有没有新增候选"决定退避还是复位，所以要数真正入列的条数。
            let added = 0;
            for (const candidate of candidates) {
                if (!candidate.url || _pageDataSent.has(candidate.url)) continue;
                _pageDataSent.add(candidate.url);
                added += 1;
                const declaredCover = candidate.role === "video" && declaredMetadata
                    ? (Object.values(declaredMetadata).find(entry => entry && entry.cover)?.cover || "")
                    : "";
                chrome.runtime.sendMessage({
                    Message: "addMedia",
                    url: candidate.url,
                    href: location.href,
                    extraExt: candidate.extraExt || "",
                    mime: declaredCandidateMime(candidate),
                    requestId: `page-data-${candidate.streamId || _pageDataSent.size}`,
                    requestHeaders: {
                        referer: location.href,
                        origin: location.origin,
                        "user-agent": navigator.userAgent
                    },
                    mediaMeta: {
                        resolver: "page",
                        role: candidate.role,
                        streamId: candidate.streamId,
                        title: candidate.title || pageTitle,
                        label: candidate.label,
                        thumbnailUrl: candidate.thumbnailUrl || declaredCover || pageCover,
                        groupKey: candidate.groupKey || candidate.streamId,
                        qualitySource: "page_data",
                        separateAv: hasAudio,
                        drm: Boolean(candidate.drm)
                    }
                }, () => { void chrome.runtime.lastError; });
            }
            // 页面数据里只有参数、真身在接口里的站点：接着走二次请求（声明写了才走）。
            postDeclaredPageApi(logic, adapter, declaration, pageData, pageTitle, pageCover);
            // 帧内入口（`startFramePageDataReporting`）靠这个回调判断"这次是否真的
            // 上报了"：读到数据但零候选、也没有二次请求通道，说明内联数据可能还没
            // 写全，交给下一次重试。顶层调用不传回调，行为不变。
            if (onResult) {
                onResult(candidates.length > 0 || Boolean(declaration.request && declaration.request.usable));
            }
            return added > 0;
        };
        // 取数请求走闸门：同一时刻只允许一个在飞 + 自适应退避（见上面的闸门说明）。
        // 应答 `{ ok:false, reason }`（含 in_flight / throttled / circuit_open）按失败静默
        // 处理：不抛错、不刷日志，交给排队中的下一次请求。
        requestPageDataCollect(declaration, (response, failed) => {
            if (failed) {
                if (!requestWithoutPageData() && onResult) onResult(false);
                return false;
            }
            return settle(response.data) === true;
        });
    }

    /**
     * 页面 API 二次请求通道（`pageData.request`）。
     *
     * 声明决定"请求哪个接口、参数从页面数据哪条路径来、响应哪个数组是档位"；内容脚本
     * 只负责渲染出一次只读 GET 交给背景侧发送（扩展上下文不受页面 CORS 限制），再把
     * 响应按声明变成候选。**没有声明、参数缺失、请求失败/超时、响应不是 JSON、没有
     * 可用档位**一律静默放弃（A-122）。
     */
    function postDeclaredPageApi(logic, adapter, declaration, pageData, pageTitle, pageCover) {
        if (!declaration.request || !declaration.request.usable) return;
        let request = null;
        try {
            // `videoId` 是内建模板变量：由适配器身份规则从当前页面地址解析（观看页
            // `/<id>` 就是 id 来源），请求地址不必先有内联数据才能渲染。
            const videoId = logic.videoIdFromAdapterSignals?.(adapter, { pageUrl: location.href }) || "";
            request = logic.pageDataApiRequest?.(declaration, pageData, { pageUrl: location.href, videoId });
        } catch (_error) {
            request = null;
        }
        if (!request || !request.url) return;
        if (_pageApiDone.has(request.url)) return;
        if ((_pageApiAttempts.get(request.url) || 0) >= _pageApiAttemptCap) return;
        _pageApiAttempts.set(request.url, (_pageApiAttempts.get(request.url) || 0) + 1);
        try {
            chrome.runtime.sendMessage({
                Message: "collectPageApiData",
                request: {
                    url: request.url,
                    headers: request.headers,
                    // HTML 模式（整页 HTML 响应）与凭据口径都来自声明，缺省值保持旧行为。
                    html: request.html === true,
                    credentials: request.credentials === "include" ? "include" : "omit"
                }
            }, function (response) {
                if (chrome.runtime.lastError) { return; }
                if (!response || response.ok !== true) return;
                _pageApiDone.add(request.url);
                let apiData = response.data;
                if (typeof response.html === "string") {
                    // HTML 模式：响应是整页 HTML，内联 JSON 要按声明里的脚本标记抽取；
                    // 抽不到（反爬页 / 非播放器页 / 页面改版）就静默放弃（A-122）。
                    try {
                        apiData = logic.pageDataHtmlMarkerJson?.(response.html, declaration.request.scriptMarkers);
                    } catch (_error) {
                        apiData = null;
                    }
                    if (!apiData) return;
                }
                let candidates = [];
                try {
                    candidates = logic.pageDataApiCandidates?.(declaration, apiData, {
                        pageUrl: location.href,
                        title: pageTitle,
                        cover: pageCover
                    }) || [];
                } catch (_error) {
                    candidates = [];
                }
                for (const candidate of candidates) {
                    if (!candidate || !candidate.url) continue;
                    // 去重键是稳定画质标识，不是签名地址（[14 §5.5]）。
                    const dedupeKey = candidate.dedupeKey || `page_api:${candidate.streamId || candidate.url}`;
                    if (_pageApiSent.has(dedupeKey)) continue;
                    _pageApiSent.add(dedupeKey);
                    // 媒体下载头：页面上下文打底，声明里的 `mediaHeaders`（如跨域 CDN 的
                    // 主页 Referer）覆盖同名项；只传背景侧/下载器认得的白名单头。
                    const requestHeaders = {
                        referer: location.href,
                        origin: location.origin,
                        "user-agent": navigator.userAgent
                    };
                    const declaredHeaders = candidate.requestHeaders && typeof candidate.requestHeaders === "object"
                        ? candidate.requestHeaders
                        : {};
                    for (const name of ["referer", "origin", "authorization", "cookie", "user-agent"]) {
                        const value = declaredHeaders[name];
                        if (typeof value === "string" && value) requestHeaders[name] = value;
                    }
                    // 只带后端认识的 mediaMeta 字段：**不设 `resolver`**（`page` 是页面解析
                    // 占位，UI 只接受 pathname 以数字 id 结尾的地址）；声明给了 role 才带，
                    // 否则让 UI 按 MIME 当作独立视频、默认整段直下。
                    const mediaMeta = {
                        streamId: candidate.streamId || "",
                        title: candidate.title || pageTitle,
                        label: candidate.label || "",
                        thumbnailUrl: candidate.thumbnailUrl || pageCover,
                        groupKey: candidate.groupKey || candidate.streamId || "",
                        qualitySource: "page_api",
                        drm: Boolean(candidate.drm)
                    };
                    if (candidate.role) mediaMeta.role = candidate.role;
                    if (Number.isFinite(candidate.duration) && candidate.duration > 0) mediaMeta.duration = candidate.duration;
                    if (Number.isFinite(candidate.size) && candidate.size > 0) mediaMeta.estimatedSize = candidate.size;
                    chrome.runtime.sendMessage({
                        Message: "addMedia",
                        url: candidate.url,
                        href: location.href,
                        extraExt: candidate.extraExt || "",
                        mime: declaredCandidateMime(candidate),
                        requestId: `page-api-${candidate.streamId || _pageApiSent.size}`,
                        requestHeaders,
                        mediaMeta
                    }, () => { void chrome.runtime.lastError; });
                }
            });
        } catch (_error) { /* 通道不可用即当没有这段声明（A-122）。 */ }
    }

    // ——— 页面 hook 通道（`pageData.hooks`，[14 §5.5] 的扩展）———
    //
    // 页面自己发出的签名接口响应只有页面能拿到（扩展无法复现签名，纯 HTTP 请求会被
    // 拒绝）。MAIN world 的 `js/page-hook.js` 拦截页面 XHR/fetch 的 JSON 响应后
    // postMessage 回来，这里按声明把它变成候选。拦截哪些地址、怎么从响应里取值全部
    // 来自 adapter.json；本文件不含站点名（07 §2 / A-105）。
    const PAGE_HOOK_CONFIG_MESSAGE = "liudi-page-hook-config";
    const PAGE_HOOK_DATA_MESSAGE = "liudi-page-hook-data";
    const PAGE_HOOK_READY_MESSAGE = "liudi-page-hook-ready";
    // 已上报过的画质标识（`dedupeKey`）：同一页面会重复请求详情接口，签名直链每次
    // 都不同，按地址去重会让同一档位反复入列。
    const _pageHookSent = new Set();
    // 已下发的配置（`patterns` 拼接）。页面 hook 就绪（READY）时清空以强制重发。
    var _pageHookConfigKey = "";

    /**
     * 把 `pageData.hooks` 的 URL 匹配串下发给 MAIN world 的页面 hook；配置没变化
     * 时不重复 postMessage。没有声明 hooks 的页面什么都不做（普通页面零开销）。
     */
    function configurePageHook(logic) {
        if (!logic?.pageDataHookConfig) return;
        requestSiteAdapters(function () {
            let config = null;
            try {
                config = logic.pageDataHookConfig(adapterForCurrentPage(logic));
            } catch (_error) {
                config = null;
            }
            const patterns = Array.isArray(config?.patterns)
                ? config.patterns.filter(pattern => typeof pattern === "string" && pattern)
                : [];
            if (!patterns.length) return;
            const key = patterns.join("\n");
            if (key === _pageHookConfigKey) return;
            _pageHookConfigKey = key;
            try {
                window.postMessage({ type: PAGE_HOOK_CONFIG_MESSAGE, patterns }, "*");
            } catch (_error) { /* 页面 hook 不可用即当没有这段声明（A-122）。 */ }
        });
    }

    /**
     * 页面 hook 收到的响应 → 候选 → `addMedia`。
     *
     * 形状与 `postDeclaredPageApi` 一致：**不设 `resolver`**（声明直链是独立媒体，
     * 交给桌面端按 MIME/扩展名处理），`requestHeaders` 以页面上下文打底、声明里的头
     * 覆盖同名项（签名直链常按 Referer 防盗链）。
     */
    function reportPageHookCandidates(logic, message) {
        let candidates = [];
        try {
            candidates = logic.pageDataHookCandidates?.(adapterForCurrentPage(logic), message.payload, {
                url: message.url,
                pageUrl: location.href
            }) || [];
        } catch (_error) {
            candidates = [];
        }
        if (!candidates.length) {
            // 诊断：hook 明确命中了声明里的 URL 却解析不出候选，说明响应结构与
            // `itemsPath` 不匹配（或响应体被上限截断）。打到页面控制台，F12 可见，
            // 不污染下载列表；普通未命中（例如别的接口响应）保持零输出。
            try {
                const hooks = adapterForCurrentPage(logic)?.pageData?.hooks || [];
                const hit = hooks.some(hook => hook && hook.urlPattern
                    && String(message.url || "").indexOf(String(hook.urlPattern)) >= 0);
                if (hit && message.payload && typeof message.payload === "object") {
                    console.warn("[liudi] page-hook 命中但解析为空", message.url,
                        Object.keys(message.payload).slice(0, 24).join(","));
                }
            } catch (_error) { /* 诊断失败不影响业务 */ }
            return;
        }
        const pageTitle = metadataTitle() || String(document.title || "");
        for (const candidate of candidates) {
            if (!candidate || !candidate.url) continue;
            const dedupeKey = candidate.dedupeKey || `page_hook:${candidate.streamId || candidate.url}`;
            if (_pageHookSent.has(dedupeKey)) continue;
            _pageHookSent.add(dedupeKey);
            const requestHeaders = {
                referer: location.href,
                origin: location.origin,
                "user-agent": navigator.userAgent
            };
            const declaredHeaders = candidate.requestHeaders && typeof candidate.requestHeaders === "object"
                ? candidate.requestHeaders
                : {};
            for (const name of ["referer", "origin", "authorization", "cookie", "user-agent"]) {
                const value = declaredHeaders[name];
                if (typeof value === "string" && value) requestHeaders[name] = value;
            }
            const mediaMeta = {
                streamId: candidate.streamId || "",
                title: candidate.title || pageTitle,
                label: candidate.label || "",
                thumbnailUrl: candidate.thumbnailUrl || "",
                groupKey: candidate.groupKey || candidate.streamId || "",
                qualitySource: "page_hook",
                drm: Boolean(candidate.drm)
            };
            if (candidate.role) mediaMeta.role = candidate.role;
            if (Number.isFinite(candidate.duration) && candidate.duration > 0) mediaMeta.duration = candidate.duration;
            if (Number.isFinite(candidate.size) && candidate.size > 0) mediaMeta.estimatedSize = candidate.size;
            // 轮播帖（同一父帖里的多个视频）：候选带 1-based 视频序号与帖内视频总数，
            // 必须原样交给弹窗按「视频 N/M」拆分；缺失时不写这两个字段（旧候选由展示层
            // 退化成 1/1，保持旧行为）。
            if (Number.isFinite(candidate.mediaIndex) && candidate.mediaIndex > 0) {
                mediaMeta.mediaIndex = candidate.mediaIndex;
            }
            if (Number.isFinite(candidate.mediaCount) && candidate.mediaCount > 0) {
                mediaMeta.mediaCount = candidate.mediaCount;
            }
            chrome.runtime.sendMessage({
                Message: "addMedia",
                url: candidate.url,
                href: location.href,
                extraExt: candidate.extraExt || "",
                mime: declaredCandidateMime(candidate),
                requestId: `page-hook-${candidate.streamId || _pageHookSent.size}`,
                requestHeaders,
                mediaMeta
            }, () => { void chrome.runtime.lastError; });
        }
    }

    /** 页面 hook 消息：READY 时重发配置，DATA 时上报候选；其余消息不处理。 */
    function handlePageHookMessage(event) {
        if (event.source !== window || !event.data || typeof event.data !== "object") return;
        const type = event.data.type;
        if (type === PAGE_HOOK_READY_MESSAGE) {
            _pageHookConfigKey = "";
            configurePageHook(globalThis.EagleBridgeCandidateLogic);
            return;
        }
        if (type !== PAGE_HOOK_DATA_MESSAGE) return;
        reportPageHookCandidates(globalThis.EagleBridgeCandidateLogic, event.data);
    }

    function schedulePageResolverDiscovery() {
        const logic = globalThis.EagleBridgeCandidateLogic;
        if (!_pageResolverSchedule) {
            _pageResolverSchedule = logic?.createBoundedScheduler
                ? logic.createBoundedScheduler(discoverPageResolvers, 250)
                : (() => {
                    let pending = false;
                    return () => {
                        if (pending) return;
                        pending = true;
                        setTimeout(() => {
                            pending = false;
                            discoverPageResolvers();
                        }, 250);
                    };
                })();
        }
        _pageResolverSchedule();
    }

    function beginPageResolverDiscovery() {
        if (_pageResolverObserving) return;
        _pageResolverObserving = true;
        discoverPageResolvers();
        document.addEventListener("play", schedulePageResolverDiscovery, true);
        document.addEventListener("loadedmetadata", schedulePageResolverDiscovery, true);
        const observer = new MutationObserver(schedulePageResolverDiscovery);
        observer.observe(document.documentElement || document, { childList: true, subtree: true });
    }

    // ——— 帧内 pageData 入口（所有帧，不受顶层门禁限制）———
    //
    // 页面内联数据可能只写在子帧里（播放器帧自己挂 `playerConfig` 这类全局量），而且
    // 晚于 document_start 才写入；顶层帧的 DOM 扫描看不到子帧内容。所以 `pageData`
    // 上报通道**不放进顶层门禁**：每个帧各自向背景侧要一次本帧命中的声明（背景侧按
    // `sender.frameId` 只采当前帧的主世界），读到数据（产出候选，或声明了二次请求通道）
    // 就算上报成功并停止重试。DOM video 扫描 / 结构化页面解析 / 位置跟踪仍只在顶层
    // （见 `discoverPageResolvers` / `startPageResolverDiscovery`）。
    var _framePageDataStarted = false;
    var _framePageDataDone = false;
    var _framePageDataInFlight = false;
    var _framePageDataTimers = [];

    function stopFramePageDataRetries() {
        _framePageDataDone = true;
        for (const timer of _framePageDataTimers.splice(0, _framePageDataTimers.length)) {
            try { clearTimeout(timer); } catch (_error) { /* 已触发 */ }
        }
    }

    /**
     * 在当前帧尝试上报一次 `pageData`。没有命中适配器、声明不可用、通道失败都静默
     * 等下一次重试（A-122）；成功一次后不再重试。
     */
    function reportFrameDeclaredPageData() {
        if (_framePageDataDone || _framePageDataInFlight) return false;
        const logic = globalThis.EagleBridgeCandidateLogic;
        if (typeof logic?.pageDataDeclaration !== "function" || typeof logic?.matchAdapter !== "function") return false;
        if (!_siteAdapters) {
            // 每个帧各自要一次声明（顶层帧拿到的不会共享到子帧）。
            requestSiteAdapters(() => reportFrameDeclaredPageData());
            return false;
        }
        const adapter = adapterForCurrentPage(logic);
        if (!adapter) return false;
        const declaration = logic.pageDataDeclaration(adapter);
        if (!declaration || !declaration.usable) return false;
        _framePageDataInFlight = true;
        reportDeclaredPageData(logic, adapter, null, (reported) => {
            _framePageDataInFlight = false;
            if (reported) stopFramePageDataRetries();
        });
        return true;
    }

    /**
     * 所有帧启动帧内 `pageData` 上报：脚本启动立即一次、`DOMContentLoaded` 一次（两者
     * 按"已成功上报"去重），再按 250 / 900 / 1800ms 各重试一次——子帧里的内联数据可能
     * 晚于 document_start 才就绪，一次读不到不能直接放弃。
     */
    function startFramePageDataReporting() {
        if (_framePageDataStarted) return;
        _framePageDataStarted = true;
        reportFrameDeclaredPageData();
        if (document.readyState === "loading") {
            document.addEventListener("DOMContentLoaded", () => reportFrameDeclaredPageData(), { once: true });
        }
        [250, 900, 1800].forEach(delay => {
            _framePageDataTimers.push(setTimeout(() => reportFrameDeclaredPageData(), delay));
        });
    }

    /**
     * 启动发现。**先要一次声明再开始**：声明驱动与通用路径给出的候选地址不同，
     * 先按通用路径报一批、再按声明报一批会产生重复候选。声明通道不可用时由这里的
     * 超时兜底开跑——[14 §5.3] 要求下发失败**不得**让候选发现整体失效。
     */
    function startPageResolverDiscovery() {
        if (window.top !== window || _pageResolverStarted) return;
        _pageResolverStarted = true;
        requestSiteAdapters(beginPageResolverDiscovery);
        setTimeout(beginPageResolverDiscovery, ADAPTER_DECLARATION_TIMEOUT_MS);
    }

    function resetPageDiscovery(nextUrl, _previousUrl, context = {}) {
        _framePreviewCache.clear();
        _pageResolverSent.clear();

        if (window.top !== window) return;
        discoverPageResolvers();
        [250, 900, 1800].forEach(delay => {
            setTimeout(schedulePageResolverDiscovery, delay);
        });
        if (context.notifyBackground) {
            chrome.runtime.sendMessage({
                Message: "notifyPageLocationChanged",
                url: nextUrl
            }, () => { void chrome.runtime.lastError; });
        }
    }

    function initializePageLocationTracking() {
        if (window.top !== window || _pageLocationTracker) return;
        const logic = globalThis.EagleBridgeCandidateLogic;
        _pageLocationTracker = logic?.createLocationChangeTracker
            ? logic.createLocationChangeTracker(location.href, resetPageDiscovery)
            : (() => {
                let currentUrl = String(location.href || "");
                return (nextUrl, context) => {
                    const normalizedUrl = String(nextUrl || "");
                    if (!normalizedUrl || normalizedUrl === currentUrl) return false;
                    const previousUrl = currentUrl;
                    currentUrl = normalizedUrl;
                    resetPageDiscovery(normalizedUrl, previousUrl, context);
                    return true;
                };
            })();
        _pageLocationTimer = setInterval(() => {
            _pageLocationTracker(location.href, { notifyBackground: true });
        }, 750);
    }

    // 帧内 pageData 入口在所有帧启动（顶层门禁只约束 DOM 扫描 / 位置跟踪）。
    startFramePageDataReporting();

    if (document.readyState === "loading") {
        document.addEventListener("DOMContentLoaded", () => {
            startPageResolverDiscovery();
            initializePageLocationTracking();
        }, { once: true });
    } else {
        startPageResolverDiscovery();
        initializePageLocationTracking();
    }

    chrome.runtime.onMessage.addListener(function (Message, sender, sendResponse) {
        if (chrome.runtime.lastError) { return; }
        if (Message.Message == "getMediaVisualContext") {
            sendResponse({ ...collectMediaVisualContext(Message.url), frameUrl: location.href });
            return true;
        }
        if (Message.Message == "getEmbeddingFrameRect") {
            sendResponse(embeddingFrameRect(Message.frameUrl));
            return true;
        }
        if (Message.Message == "discoverPageResolvers") {
            discoverPageResolvers();
            sendResponse({ ok: true });
            return true;
        }
        if (Message.Message == "pageLocationChanged") {
            if (_pageLocationTracker) {
                _pageLocationTracker(Message.url || location.href, { notifyBackground: false });
            } else {
                resetPageDiscovery(Message.url || location.href, "", { notifyBackground: false });
            }
            sendResponse({ ok: true });
            return true;
        }
    });

    // Heart Beat
    var Port;
    function connect() {
        Port = chrome.runtime.connect(chrome.runtime.id, { name: "HeartBeat" });
        Port.postMessage("HeartBeat");
        Port.onMessage.addListener(function (message, Port) { return true; });
        Port.onDisconnect.addListener(connect);
    }
    connect();

    const sendAddMedia = (data) => {
        chrome.runtime.sendMessage({
            Message: "addMedia",
            url: data.url,
            href: data.href ?? location.href,
            extraExt: data.ext,
            mime: data.mime,
            requestHeaders: { referer: data.referer },
            requestId: data.requestId
        });
    };
    window.addEventListener("message", (event) => {
        const action = ["downloadTransferAddMedia"];
        if (!event.data || !event.data.action || event.origin !== window.location.origin || !action.includes(event.data.action)) { return; }
        event.stopPropagation();
        event.stopImmediatePropagation();

        if (event.data.action == "downloadTransferAddMedia") {
            if (!event.data.url) { return; }

            sendAddMedia(event.data);
        }

    }, { capture: true });

    // 页面 hook：配置在**所有帧**下发（iframe 里的页面也可能自己发接口）；页面主世界
    // 转来响应后按声明上报候选。该帧没有命中声明时 page-hook.js 不拦截任何响应。
    window.addEventListener("message", handlePageHookMessage);
    configurePageHook(globalThis.EagleBridgeCandidateLogic);
})();
