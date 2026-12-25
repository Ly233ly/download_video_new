(function (root, factory) {
    const api = factory();
    if (typeof module === "object" && module.exports) module.exports = api;
    root.EagleBridgeUILogic = api;
})(typeof globalThis !== "undefined" ? globalThis : this, function () {
    "use strict";

    const MANIFEST_EXTENSIONS = new Set(["m3u8", "m3u", "mpd"]);
    const IMAGE_EXTENSIONS = new Set(["jpg", "jpeg", "png", "gif", "webp", "avif", "bmp", "svg", "ico"]);
    const SUBTITLE_EXTENSIONS = new Set(["vtt", "srt", "ass", "ssa", "ttml"]);
    const TRANSPORT_SEGMENT_EXTENSIONS = new Set(["m4s", "ts"]);
    // 「结构上完整」的容器扩展名：未归属到页面播放器的裸请求只有落在这里（或本身是
    // 清单、或带时长）才当候选，其余一律按传输分片处理（见 `isUnboundTransportFragment`）。
    // 刻意不含 `aac`/`m4s`/`ts`：HLS 音轨分片与 DASH 分片都常用这些后缀，
    // 没有轨道身份时无法证明它们是完整文件。
    const COMPLETE_MEDIA_EXTENSIONS = new Set([
        "mp4", "m4v", "mov", "webm", "mkv", "avi", "flv", "wmv", "ogv", "3gp", "mpeg", "mpg",
        "mp3", "m4a", "wav", "flac", "ogg", "oga", "opus", "weba"
    ]);
// 有明显媒体扩展名的地址一律按媒体判型，不受 `resolver: "page"` 影响：页面声明通道
// （pageData.streams / pageData.hooks）产出的候选带的是真实媒体地址，只是没带
// `qualitySource` 的老数据/回放数据也不能被误当成"待解析页面"过滤掉。
const MEDIA_URL_EXTENSIONS = new Set([
    "mp4", "m4v", "mov", "webm", "mkv", "avi", "flv", "wmv", "ogv", "3gp", "mpeg", "mpg",
    "m4s", "ts", "m4a", "mp3", "aac", "flac", "wav", "ogg", "oga", "opus", "weba"
]);
    const normalizedCandidateCache = new WeakMap();
    // 取值域严格取自 03 §3.1（`plans.status` 只有 5 个值）与终态判定表。
    const ACTIVE_TASK_STATUSES = new Set(["queued", "running"]);
    const TERMINAL_TASK_STATUSES = new Set(["completed", "failed", "canceled"]);
    // 候选权威快照的读取通道（07 §4「弹窗读取权威快照之前」必须冲洗）。
    // `js/background.js` 的传统消息监听器对 `getAllData` 应答的是**原始**
    // `cacheData`（`{ "<tabId>": [候选…] }`），**不是** `{ ok, data }` 外壳——
    // 后者是 `eagleBridge` 通道（`js/eagle-bridge.js`）的形状。两侧共用这一个
    // 名字：名字对不上或走错通道，弹窗就会一直显示「已捕获 0 个内容」而连接状态
    // 却完全正常（阶段 3 收尾实测的真缺陷，见 tests/js/test_candidate_snapshot_channel.js）。
    const CANDIDATE_SNAPSHOT_MESSAGE = "getAllData";

    // 只描述请求本身：不带 tabId，由 background.js 自行解析"当前标签"，
    // 与 [07 §4]「弹窗打开并发 6 个请求」的现有节奏一致。
    function candidateSnapshotRequest() {
        return { Message: CANDIDATE_SNAPSHOT_MESSAGE };
    }

    // 从**原始快照**里取指定标签的候选；`{ok,data}` 外壳、`{init:true}`、
    // 非数组一律回空数组（宁可显示"暂未发现媒体"，也不要把外壳当候选渲染）。
    function candidateItemsFromSnapshot(snapshot, tabId) {
        if (!snapshot || typeof snapshot !== "object" || Array.isArray(snapshot)) return [];
        const items = snapshot[String(tabId ?? "")];
        return Array.isArray(items) ? items : [];
    }

    // 详情面板的**按需预览帧**通道（07 §6.2 `P-107` 的单张例外）。
    // `js/background.js` 对 `getMediaPreviews` 应答的是**普通对象**
    // `{ "<groupKey>": "data:image/jpeg;base64,…" }`——**没有** `{ ok, data }` 外壳
    // （那是 `eagleBridge` 通道的形状），所以弹窗必须用 `send()` 读它，而不是 `ask()`。
    // 后台侧缓存上限 48 条、按 updatedAt 淘汰（`js/background.js:146-174`）。
    const MEDIA_PREVIEWS_MESSAGE = "getMediaPreviews";

    // 指定标签取帧；拿不到正整数就不带 `tabId`，由 background.js 回落到"当前标签"
    // （与 `candidateSnapshotRequest()` 同一种"只描述请求本身"的取舍）。
    function mediaPreviewsRequest(tabId) {
        const id = Number(tabId);
        return Number.isInteger(id) && id > 0
            ? { Message: MEDIA_PREVIEWS_MESSAGE, tabId: id }
            : { Message: MEDIA_PREVIEWS_MESSAGE };
    }

    // 与写帧侧的 `safeFrameDataUrl`
    // （`js/eagle-bridge-candidate-logic.js:9-25`）**同一条判据**：只有长度受限的
    // 图片 data URL 才允许进详情面板。弹窗不加载 candidate-logic（popup.html 只加载
    // virtual-list / ui-logic / ui），故在此镜像该规则，避免把任意二进制塞进 `<img>`。
    const FRAME_DATA_URL = /^data:image\/(?:jpeg|png|webp);base64,[a-z0-9+/=]+$/i;
    const MAX_FRAME_DATA_URL_LENGTH = 300000;

    // 从预览帧应答里取一张可用的帧；非图片、超长、空白一律回空串（回空串＝保持占位块）。
    function previewFrameUrl(value) {
        const frame = String(value ?? "");
        if (!frame || frame.length > MAX_FRAME_DATA_URL_LENGTH) return "";
        return FRAME_DATA_URL.test(frame) ? frame : "";
    }

    /**
     * **列表行**的缩略图 URL（07 §6.2 `P-107`）。
     *
     * 只接受 http(s) 图片 URL：`data:`（旧版常驻内存的 base64 帧）、`blob:`、空白
     * 一律回**空串**，由 `js/virtual-list.js:270-302` 回落到 `placeholderUrl` 占位图
     * ——既不发起空 URL 请求，也不把 base64 塞回列表。
     */
    function rowThumbUrl(group) {
        const url = String(group?.thumbnailUrl || "").trim();
        return /^https?:\/\//i.test(url) ? url : "";
    }

    /**
     * **详情面板**（单张、按需）的封面来源决策。
     *
     * 取值域：
     *   - `{ kind: "url", url }`      候选自带 http(s) 封面 → 直接 `<img src=url>`；
     *   - `{ kind: "preview", key }`  没有 http 封面但有 `groupKey` → 先画占位块，
     *     再按需取一次 `getMediaPreviews`，命中后换成那一张 `data:` 帧；
     *   - `{ kind: "placeholder" }`   两者都没有 → 保持占位块。
     *
     * 非 http 的封面（`data:` 旧帧、`blob:`）**不走** `url`：详情面板只认浏览器可缓存
     * 的图片 URL，帧一律从预览通道按 `groupKey` 取，这样"无封面"永远画不出坏图框。
     */
    function inspectorThumbPlan(group) {
        const url = safeUrl(group?.thumbnailUrl);
        if (/^https?:\/\//i.test(url)) return { kind: "url", url };
        const key = cleanText(group?.groupKey, 220);
        return key ? { kind: "preview", key } : { kind: "placeholder" };
    }

    function number(value) {
        const parsed = Number(value);
        return Number.isFinite(parsed) ? parsed : 0;
    }

    function cleanText(value, maximum = 500) {
        return String(value ?? "").replace(/\s+/g, " ").trim().slice(0, maximum);
    }

    function qualityHeight(value) {
        const match = cleanText(value, 80).match(/(?:^|\D)(\d{2,5})\s*p(?:\D|$)/i);
        return match ? number(match[1]) : 0;
    }

    function normalizeQualities(values) {
        const heights = new Set();
        for (const value of Array.isArray(values) ? values : []) {
            const height = qualityHeight(value);
            if (height >= 100 && height <= 10000) heights.add(height);
        }
        return [...heights].sort((left, right) => right - left).map(height => `${height}p`);
    }

    function qualityCatalogInfo(values) {
        const qualities = normalizeQualities(values);
        return {
            count: qualities.length,
            highest: qualities[0] || "",
            lowest: qualities[qualities.length - 1] || ""
        };
    }

    // ── 清单清晰度档位（HLS/DASH 主清单）────────────────────────────────────
    // 清单模式的真实档位只能从清单本身读：候选上的 `quality` 标签来自网页播放器
    // UI，HLS 的 `RESOLUTION`、DASH 的 `Representation@height` 不一定有对应标签。
    // 详情面板因此按清单地址只读一次主清单（弹窗生命周期内缓存），把真实变体
    // 归一成「高度 → 档位」。读取失败一律静默降级为空档位（界面与功能上线前一致），
    // 这是"扩展多读一份清单"不干扰原有下载流程的前提。
    const MANIFEST_VARIANT_READ_LIMIT_BYTES = 256 * 1024;
    const MANIFEST_VARIANT_TIMEOUT_MS = 3000;
    const HLS_STREAM_INF = /^#EXT-X-STREAM-INF:/i;

    function manifestVariantUrl(uri, manifestUrl) {
        const raw = cleanText(uri, 4000);
        if (!raw) return "";
        try {
            return new URL(raw, manifestUrl).href;
        } catch (_error) {
            // 解析不了的相对地址保留原样：档位值才是本功能的关键，URL 只用于标身份。
            return raw;
        }
    }

    function formatManifestBandwidth(bandwidth) {
        const value = number(bandwidth);
        if (!(value > 0)) return "";
        if (value >= 1000000) {
            const mbps = Math.round(value / 100000) / 10;
            return `${Number.isInteger(mbps) ? mbps : mbps.toFixed(1)} Mbps`;
        }
        return `${Math.round(value / 1000)} Kbps`;
    }

    // 下拉 label 固定「高度大写在左、带宽在后」：`1080P · 5.2 Mbps`；
    // 带宽未知只给 `1080P`，避免把 0/未知伪装成可比较的数值。
    function formatQualityLabel(height, bandwidth) {
        const rate = formatManifestBandwidth(bandwidth);
        return rate ? `${height}P · ${rate}` : `${height}P`;
    }

    /**
     * 解析 HLS **主清单**（`#EXT-X-STREAM-INF` 的变体列表）。
     *
     * 变体 URI 是 `#EXT-X-STREAM-INF` 之后第一条非空、非 `#` 的行；注释行可以夹在
     * 两者之间（规范允许），所以遇到普通注释继续往下找，遇到下一条 STREAM-INF
     * 才认为当前变体缺 URI 并放弃——宁可少一档，也不要拿错地址算出假档位。
     */
    function parseHlsVariants(text, manifestUrl) {
        const lines = String(text || "").replace(/\r\n?/g, "\n").split("\n");
        const variants = [];
        for (let index = 0; index < lines.length; index += 1) {
            const line = lines[index].trim();
            if (!HLS_STREAM_INF.test(line)) continue;
            const resolution = line.match(/RESOLUTION=(\d+)x(\d+)/i);
            // 优先 BANDWIDTH，没有才退回 AVERAGE-BANDWIDTH：`AVERAGE-BANDWIDTH` 的
            // 名字里含 `BANDWIDTH`，裸正则会先撞上后者，故用前置分隔符排除。
            const bandwidth = line.match(/(?:^|[,:\s])BANDWIDTH=(\d+)/i) || line.match(/AVERAGE-BANDWIDTH=(\d+)/i);
            const height = resolution ? number(resolution[2]) : 0;
            // 没有 RESOLUTION 的变体无法定义档位（多为纯音频或无法确定高度），
            // 必须跳过：后端按高度精确选流、匹配不到直接报错且不降级。
            if (height < 100 || height > 10000) continue;
            let uri = "";
            for (let cursor = index + 1; cursor < lines.length; cursor += 1) {
                const candidate = lines[cursor].trim();
                if (!candidate) continue;
                if (candidate.startsWith("#")) {
                    if (HLS_STREAM_INF.test(candidate)) break;
                    continue;
                }
                uri = candidate;
                break;
            }
            if (!uri) continue;
            const bits = bandwidth ? number(bandwidth[1]) : 0;
            variants.push({
                url: manifestVariantUrl(uri, manifestUrl),
                width: resolution ? number(resolution[1]) : 0,
                height,
                bandwidth: bits,
                label: formatQualityLabel(height, bits)
            });
        }
        return variants;
    }

    function xmlAttribute(node, name) {
        if (!node || typeof node !== "object") return "";
        try {
            const value = typeof node.getAttribute === "function" ? node.getAttribute(name) : node[name];
            return value == null ? "" : String(value).trim();
        } catch (_error) {
            return "";
        }
    }

    /**
     * 解析 DASH 清单的**视频** Representation。
     *
     * 只收视频：mimeType/contentType 以 `video` 开头，或 Representation 自带
     * width/height（不少站点不带 mimeType，但给高了宽高）。音频/字幕 AdaptationSet
     * 里的 Representation 混进下拉会选出一个"按高度选流"选不到的档位。
     * `options.DOMParser` 用于测试注入假文档，生产环境走浏览器自带实现。
     */
    function parseDashVariants(text, options = {}) {
        const source = String(text || "");
        if (!/<MPD(?:\s|>)/i.test(source)) return [];
        const Parser = options.DOMParser || (typeof globalThis.DOMParser === "function" ? globalThis.DOMParser : null);
        if (!Parser) return [];
        let document = null;
        try {
            document = new Parser().parseFromString(source, "application/xml");
        } catch (_error) {
            return [];
        }
        // XML 语法错误会产出 parsererror 节点（Chrome 行为），此时宁可不给档位。
        if (!document || document.querySelector?.("parsererror")) return [];
        const periods = Array.from(document.querySelectorAll?.("Period") || []);
        const adaptationSets = [];
        if (periods.length) {
            for (const period of periods) adaptationSets.push(...Array.from(period.querySelectorAll?.("AdaptationSet") || []));
        } else {
            // 容错：少数清单把 AdaptationSet 直接挂在 MPD 下，结构仍可读。
            adaptationSets.push(...Array.from(document.querySelectorAll?.("AdaptationSet") || []));
        }
        const variants = [];
        for (const set of adaptationSets) {
            const setMime = xmlAttribute(set, "mimeType");
            const setContentType = xmlAttribute(set, "contentType");
            const setWidth = number(xmlAttribute(set, "width"));
            const setHeight = number(xmlAttribute(set, "height"));
            for (const representation of Array.from(set.querySelectorAll?.("Representation") || [])) {
                const mime = xmlAttribute(representation, "mimeType") || setMime;
                const contentType = xmlAttribute(representation, "contentType") || setContentType;
                const width = number(xmlAttribute(representation, "width")) || setWidth;
                const height = number(xmlAttribute(representation, "height")) || setHeight;
                const video = /^video\//i.test(mime)
                    || /^video$/i.test(contentType)
                    || width > 0
                    || height > 0;
                if (!video || height < 100 || height > 10000) continue;
                const bandwidth = number(xmlAttribute(representation, "bandwidth"));
                variants.push({
                    url: "",
                    width,
                    height,
                    bandwidth,
                    label: formatQualityLabel(height, bandwidth)
                });
            }
        }
        return variants;
    }

    /**
     * 变体列表 → 下拉选项：按高度去重（同高度保留带宽最高的一条，与后端
     * `selectManifestVariant` 的同高度取最高带宽一致）、从高到低。
     * 返回 `[{ value: "1080p", label: "1080P · 5.2 Mbps" }]`。
     */
    function manifestQualityOptions(variants) {
        const best = new Map();
        for (const variant of Array.isArray(variants) ? variants : []) {
            const height = Math.round(number(variant?.height));
            if (height < 100 || height > 10000) continue;
            const bandwidth = Math.max(0, number(variant?.bandwidth));
            const previous = best.get(height);
            if (previous && previous.bandwidth >= bandwidth) continue;
            best.set(height, {
                value: `${height}p`,
                label: formatQualityLabel(height, bandwidth),
                bandwidth
            });
        }
        return [...best.values()]
            .sort((left, right) => Number.parseInt(right.value, 10) - Number.parseInt(left.value, 10))
            .map(({ value, label }) => ({ value, label }));
    }

    // 已选档位必须仍在当前清单的真实档位里，否则回「自动」：
    // 清单换了/变体变了以后旧档位可能选不到，而后端匹配失败不降级、整单报错。
    function allowedManifestQuality(value, qualityOptions) {
        const quality = normalizeQualities([value])[0] || "";
        if (!quality) return "";
        return (Array.isArray(qualityOptions) ? qualityOptions : []).some(option => option?.value === quality)
            ? quality
            : "";
    }

    // 提交给桌面端的顶层 qualityLabel：只有清单模式有档位语义；
    // tracks/resolver/direct 的 selection.quality 不是画质档位，一律空串。
    function planQualityLabel(mode, quality) {
        return mode === "manifest" ? (normalizeQualities([quality])[0] || "") : "";
    }

    // 只读前 maxBytes 字节：清单可能带几百 MB 的段列表或错误页，全量读取会把弹窗
    // 卡住；流式读到上限直接放弃（返回 null = 降级），而不是截断后解析出半个清单。
    async function readBoundedResponseText(response, maxBytes) {
        const decoder = new TextDecoder();
        const body = response?.body;
        if (!body || typeof body.getReader !== "function") {
            const text = await response.text();
            return typeof text === "string" && text.length <= maxBytes ? text : null;
        }
        const reader = body.getReader();
        const chunks = [];
        let bytes = 0;
        try {
            for (;;) {
                const { done, value } = await reader.read();
                if (done) break;
                if (!value) continue;
                const chunk = value instanceof Uint8Array ? value : new Uint8Array(value);
                bytes += chunk.byteLength;
                if (bytes > maxBytes) return null;
                chunks.push(chunk);
            }
        } finally {
            if (typeof reader.cancel === "function") {
                try {
                    await reader.cancel();
                } catch (_error) {
                    // 已读完/已取消都无所谓，不能因为清理动作把降级变成异常。
                }
            }
        }
        if (!chunks.length) return "";
        if (chunks.length === 1) return decoder.decode(chunks[0]);
        let length = 0;
        for (const chunk of chunks) length += chunk.byteLength;
        const merged = new Uint8Array(length);
        let offset = 0;
        for (const chunk of chunks) {
            merged.set(chunk, offset);
            offset += chunk.byteLength;
        }
        return decoder.decode(merged);
    }

    function manifestVariantKind(url, hint) {
        const kind = cleanText(hint, 20).toLowerCase();
        if (kind === "dash" || kind === "hls") return kind;
        return /\.mpd(?:[?#]|$)/i.test(String(url || "")) ? "dash" : "hls";
    }

    /**
     * 清单档位读取器：按清单地址缓存到弹窗生命周期，同一地址只 fetch 一次。
     *
     * 失败也缓存空数组（同一地址不重复打网络）；`peek` 让渲染侧区分
     * "还没读过"（null）与"读过但没档位"（[]），只有前者才发起读取。
     * 超时只是不等待：同时 abort 请求，避免面板反复渲染堆出挂起请求。
     * `fetch`/`AbortController`/`timeoutMs`/`maxBytes` 可注入，测试用假实现。
     */
    function createManifestVariantLoader(options = {}) {
        const fetchImpl = typeof options.fetch === "function"
            ? options.fetch
            : typeof globalThis.fetch === "function"
                ? globalThis.fetch.bind(globalThis)
                : null;
        const timeoutMs = Math.max(1, number(options.timeoutMs) || MANIFEST_VARIANT_TIMEOUT_MS);
        const maxBytes = Math.max(1, number(options.maxBytes) || MANIFEST_VARIANT_READ_LIMIT_BYTES);
        const AbortControllerImpl = options.AbortController
            || (typeof globalThis.AbortController === "function" ? globalThis.AbortController : null);
        const cache = new Map();
        const pending = new Map();

        async function readText(url) {
            const controller = typeof AbortControllerImpl === "function" ? new AbortControllerImpl() : null;
            let timer = null;
            const timeout = new Promise(resolve => {
                timer = setTimeout(() => {
                    try {
                        controller?.abort?.();
                    } catch (_error) {
                        // 中止失败不影响降级。
                    }
                    resolve(null);
                }, timeoutMs);
            });
            const request = (async () => {
                try {
                    if (typeof fetchImpl !== "function") return null;
                    const response = await fetchImpl(url, {
                        // popup 是特权扩展页面（manifest.json host_permissions=<all_urls>），
                        // 带 cookie 读同源清单不触发 CORS；主清单通常需要登录态才能拿到。
                        credentials: "include",
                        cache: "no-store",
                        ...(controller ? { signal: controller.signal } : {})
                    });
                    if (!response || response.ok === false) return null;
                    const declared = number(response.headers?.get?.("content-length"));
                    // 声明的长度已超限：连读都不读（错误页/段列表常见上 MB）。
                    if (declared > maxBytes) return null;
                    return await readBoundedResponseText(response, maxBytes);
                } catch (_error) {
                    // 网络错误、abort、跨域失败都按"拿不到真实档位"处理，静默降级。
                    return null;
                }
            })();
            try {
                return await Promise.race([request, timeout]);
            } finally {
                clearTimeout(timer);
            }
        }

        function load(url, kind) {
            const key = String(url || "");
            if (!/^https?:\/\//i.test(key)) return Promise.resolve([]);
            if (cache.has(key)) return Promise.resolve(cache.get(key));
            if (pending.has(key)) return pending.get(key);
            const task = (async () => {
                let qualityOptions = [];
                try {
                    const text = await readText(key);
                    if (typeof text === "string") {
                        const variants = manifestVariantKind(key, kind) === "dash"
                            ? parseDashVariants(text)
                            : parseHlsVariants(text, key);
                        qualityOptions = manifestQualityOptions(variants);
                    }
                } catch (_error) {
                    qualityOptions = [];
                }
                cache.set(key, qualityOptions);
                return qualityOptions;
            })().finally(() => pending.delete(key));
            pending.set(key, task);
            return task;
        }

        function peek(url) {
            const key = String(url || "");
            return cache.has(key) ? cache.get(key) : null;
        }

        return { load, peek };
    }

    function extensionOf(item) {
        const explicit = cleanText(item?.ext || item?.extension, 20).toLowerCase().replace(/[^a-z0-9]/g, "");
        if (explicit) return explicit;
        try {
            const name = new URL(String(item?.url || "")).pathname.split("/").pop() || "";
            return cleanText(name.split(".").pop(), 20).toLowerCase().replace(/[^a-z0-9]/g, "");
        } catch (_error) {
            return "";
        }
    }

    function declaredQualitySource(item) {
        // **只有"页面声明媒体"的通道**产出的地址才是媒体本体：`page_data`（内联数据）、
        // `page_api`（二次接口）、`page_hook`（页面钩子）都直接给出 CDN 地址。
        //
        // 这里改成精确通道白名单而不是 `startsWith("page_")`：现有 6 个取值
        // （manifest_catalog / structured_page_metadata / desktop_page_resolver /
        // page_data / page_api / page_hook）在新旧两种写法下行为完全一致——
        // `desktop_page_resolver` 与 `structured_page_metadata` 本来就不以 `page_`
        // 开头。所以这是一次**防御性收窄**，不是行为修复：它保证以后新增
        // `page_*` 命名的占位通道不会再被误当媒体。2026-12-09 抖音"占位当视频"
        // 的真因在 `partitionGroups` 的 `catalogItem !== true` 门槛与未拦截裸流，
        // 不在这个函数。
        const source = cleanText(item?.qualitySource, 40).toLowerCase();
        return source === "page_data" || source === "page_api" || source === "page_hook";
    }

    function kindCode(item) {
        const resolver = cleanText(item?.resolver, 40).toLowerCase();
        // 页面声明（`pageData.streams` / `pageData.hooks`）产出的候选同样带
        // `resolver: "page"`，但它的地址是**媒体本体**（m3u8 / mp4），不是待解析的
        // 页面地址。若按 resolver 抢先判成 "resolver"，`isSupportedPageResolverCandidate`
        // 会拿"路径里必须有数字内容 ID"把它整条丢掉——2026-12-05 实测 Behance 页内嵌
        // Vimeo 与 Adobe CCV 的清单候选因此全部消失，只剩被隐藏的分片。
        // 只认地址本身的后缀，不认上游填的 `ext`：页面占位候选的 `ext` 可能被
        // 上游按别的规则填成媒体值，那不代表它的地址就是媒体。
        const urlExt = extensionOf({ url: item?.url });
        const declaredMedia = declaredQualitySource(item)
            || MANIFEST_EXTENSIONS.has(urlExt)
            || MEDIA_URL_EXTENSIONS.has(urlExt);
        if (!declaredMedia && ["youtube", "page"].includes(resolver)) return "resolver";
        const ext = extensionOf(item);
        const type = cleanText(item?.type || item?.mimeType, 120).toLowerCase();
        const explicitRole = cleanText(item?.role, 20).toLowerCase();
        if (MANIFEST_EXTENSIONS.has(ext) || type.includes("mpegurl")) return ext === "mpd" ? "dash" : "hls";
        if (ext === "mpd" || type.includes("dash+xml")) return "dash";
        if (explicitRole === "subtitle" || SUBTITLE_EXTENSIONS.has(ext) || type.includes("text/vtt")) return "subtitle";
        if (explicitRole === "video" || type.startsWith("video/")) return "video";
        if (explicitRole === "audio" || type.startsWith("audio/")) return "audio";
        if (IMAGE_EXTENSIONS.has(ext) || type.startsWith("image/")) return "image";
        return "file";
    }

    function isManifest(item) {
        return ["hls", "dash"].includes(kindCode(item));
    }

    function safeUrl(value) {
        try {
            const url = new URL(String(value || ""));
            if (!["http:", "https:", "blob:"].includes(url.protocol)) return "";
            return url.href;
        } catch (_error) {
            return "";
        }
    }

    function domainOf(value) {
        try { return new URL(String(value || "")).hostname; } catch (_error) { return ""; }
    }

    function titleCore(value) {
        // 只做通用的展示归一化：压空白、去浏览器噪音后缀。
        // 旧版这里还会剥掉站点名后缀（"… - 哔哩哔哩"之类）——那是展示层的
        // 站点判断，已按 07 §2 移出扩展包（阶段 3 的适配器负责站点标题形态）。
        let title = cleanText(value || "媒体", 220);
        title = title.replace(/\s*[-_|｜]\s*(新标签页|New Tab)$/i, "");
        return title || "媒体";
    }

    function stableId(item, index = 0) {
        const requestId = cleanText(item?.requestId, 220);
        if (requestId) return `${number(item?.tabId) || 0}:${requestId}`;
        const url = safeUrl(item?.url);
        return `${number(item?.tabId) || 0}:fallback:${url || index}:${kindCode(item)}`;
    }

    function sizeOf(item) {
        const direct = Number(item?._size ?? item?.size ?? item?.estimatedSize);
        return Number.isFinite(direct) && direct > 0 ? direct : 0;
    }

    function normalizeCandidate(item, index = 0) {
        if (item && typeof item === "object" && normalizedCandidateCache.has(item)) {
            return normalizedCandidateCache.get(item);
        }
        const kind = kindCode(item);
        const title = titleCore(item?._title || item?.title || item?.pageTitle || item?.name);
        const url = safeUrl(item?.url);
        const pageUrl = safeUrl(item?.webUrl || item?.pageUrl || item?.initiator);
        const label = cleanText(item?.label, 120);
        const explicitRole = ["video", "audio", "subtitle"].includes(cleanText(item?.role, 20).toLowerCase());
        const normalized = {
            id: stableId(item, index),
            raw: item,
            tabId: Number.isInteger(Number(item?.tabId)) ? Number(item.tabId) : null,
            requestId: cleanText(item?.requestId, 220),
            url,
            pageUrl,
            title,
            name: cleanText(item?.downFileName || item?.name, 260),
            extension: extensionOf(item),
            type: cleanText(item?.type || item?.mimeType, 120),
            kind,
            role: explicitRole ? cleanText(item.role, 20).toLowerCase() : kind,
            explicitRole,
            streamId: cleanText(item?.streamId ?? item?.itag, 100),
            label,
            codec: cleanText(item?.codec, 100),
            language: cleanText(item?.language, 80),
            width: number(item?.videoWidth ?? item?.width),
            height: number(item?.videoHeight ?? item?.height),
            playerWidth: number(item?.playerWidth),
            playerHeight: number(item?.playerHeight),
            frameRate: cleanText(item?.frameRate, 40),
            bitrate: number(item?.bitrate),
            duration: number(item?.duration),
            size: sizeOf(item),
            availableQualities: normalizeQualities(item?.availableQualities),
            qualitySource: cleanText(item?.qualitySource, 40),
            resolver: cleanText(item?.resolver, 40).toLowerCase(),
            // 信息流列表里的"页面已加载"候选：界面按真实内容处理，不折成占位。
            catalogItem: item?.catalogItem === true,
            reconstructedRange: Boolean(item?.reconstructedRange),
            unboundPageMedia: Boolean(item?.unboundPageMedia),
            // A site favicon identifies the website, not the video. Keep it
            // separate so presentation code can fall back to a page frame
            // instead of showing the same logo for every captured item.
            thumbnailUrl: safeUrl(item?.thumbnailUrl),
            favIconUrl: safeUrl(item?.favIconUrl),
            groupKey: cleanText(item?.groupKey, 220),
            // 轮播帖子（Instagram carousel 等）：同一父帖里多个视频时，引擎给每个候选
            // 带 mediaIndex（1-based 视频序号）/ mediaCount（视频总数）；非轮播与旧数据
            // 一律退化成 1 / 1。UI 只按这两个字段拆分"帖子内视频"，不改变分组本身。
            mediaIndex: Math.max(1, Math.round(number(item?.mediaIndex)) || 1),
            mediaCount: Math.max(1, Math.round(number(item?.mediaCount)) || 1),
            contentIdentity: cleanText(item?.contentIdentity || item?.contentFingerprint, 320),
            capturedAt: number(item?.getTime || item?.capturedAt),
            drm: Boolean(item?.drm || item?.pssh || item?.keySystem),
            sourceDomain: domainOf(pageUrl || item?.initiator || url),
            scope: cleanText(item?.__scope, 20) || "current"
        };
        if (item && typeof item === "object") normalizedCandidateCache.set(item, normalized);
        normalizedCandidateCache.set(normalized, normalized);
        return normalized;
    }

    // 内容 ID 的形态：纯数字（6~30 位）或字母数字混合的不透明 ID（6~64 位）。
    // 纯字母的路径段（`/feed`、`/explore`、`/jingxuan`、`/user/profile`）不是内容 ID，
    // 首页 / 信息流 / 列表页因此仍然放行不了。
    function looksLikeContentId(value, minimumLength = 6) {
        const text = String(value || "");
        if (text.length < minimumLength || text.length > 64) return false;
        if (!/^[A-Za-z0-9_-]+$/.test(text)) return false;
        if (/^\d{6,30}$/.test(text)) return true;
        return /[A-Za-z]/.test(text) && /\d/.test(text);
    }

    // 桌面端 `page` 解析器（yt-dlp）需要一个**内容页**：末段路径是不透明内容 ID
    // （`/video/7523401234567890123`、`/shorts/QCZrgDgM6Ic`、`/p/Da9rBuVjAGK`），
    // 或者地址带一个明确的 ID 查询参数（`/watch?v=QCZrgDgM6Ic`）。
    const CONTENT_ID_QUERY_KEYS = new Set([
        "v", "id", "vid", "video_id", "videoid", "item_id", "itemid",
        "bvid", "aid", "mid", "p", "modal_id", "story_id", "post_id"
    ]);

    function isContentPageUrl(url) {
        const segments = url.pathname.split("/").filter(Boolean);
        if (looksLikeContentId(segments[segments.length - 1] || "")) return true;
        for (const [key, value] of url.searchParams) {
            if (!CONTENT_ID_QUERY_KEYS.has(String(key).toLowerCase())) continue;
            // 查询参数里的 ID 要求更长（≥ 8）：搜索词、用户名之类的短串不该被当成内容 ID。
            if (looksLikeContentId(value, 8)) return true;
        }
        return false;
    }

    function isSupportedPageResolverCandidate(candidate) {
        if (candidate?.resolver !== "page") return true;
        // 只有真正的"页面地址占位"才需要内容页形态；声明通道产出的候选地址是媒体，
        // 按扩展名/MIME 判型即可（见 kindCode）。
        if (candidate?.kind !== "resolver" || declaredQualitySource(candidate)) return true;
        // 站点无关的形态校验（判据见 `isContentPageUrl`）：桌面端 `page` 解析器需要一个
        // **内容页**——末段路径是不透明内容 ID（`/video/7523401234567890123`、
        // `/shorts/QCZrgDgM6Ic`、`/p/Da9rBuVjAGK`），或地址带明确的 ID 查询参数
        // （`/watch?v=QCZrgDgM6Ic`）；首页、信息流、列表页一律不放行。
        // 2026-12-19 放宽：此前只认「末段 6~30 位纯数字」，YouTube / Instagram 这类
        // 字母数字 ID 的站点永远出不了占位候选（未适配站点 0 候选的主因之一）。
        // 旧版在这里判断站点域名并只放行该站点的一种路径形态——那是站点判断，
        // 已按 07 §2 移出扩展包。
        let url;
        try { url = new URL(candidate.url); } catch (_error) { return false; }
        if (!["http:", "https:"].includes(url.protocol)) return false;
        return isContentPageUrl(url);
    }

    function manifestIdentity(candidate) {
        try {
            const url = new URL(candidate.url);
            return `${url.hostname}${url.pathname}`.slice(0, 420);
        } catch (_error) {
            return candidate.id;
        }
    }

    function streamIdentity(candidate) {
        if (candidate.groupKey && candidate.streamId) {
            return `${candidate.role || candidate.kind}:stream:${candidate.groupKey}:${candidate.streamId}`.slice(0, 900);
        }
        // 组内裸流跨 CDN 换源：同一组里 pathname 相同即同一文件的不同 CDN 地址
        // （裸流没有页面流 ID 可用；B 站 PCDN 与主 CDN 的同一轨 pathname 相同、
        // host 不同）。不合并的话候选组里会出现两条 audio/video，tracks 校验
        // 过不去，用户看到的是一堆重复候选。
        if (candidate.groupKey) {
            const groupPath = stableMediaPath(candidate);
            if (groupPath) return `${candidate.role || candidate.kind}:path:${groupPath}`.slice(0, 900);
        }
        const alias = mediaAliasIdentity(candidate);
        if (alias) return alias.replace(/:size:\d+:/, ":path:");
        try {
            const url = new URL(candidate.url);
            return `${candidate.role || candidate.kind}:${url.origin}${url.pathname}`.slice(0, 900);
        } catch (_error) {
            return candidate.id;
        }
    }

    function candidateRichness(candidate) {
        return Number(Boolean(candidate.thumbnailUrl)) * 1e22
            + Number(Boolean(candidate.groupKey)) * 1e21
            + Number(Boolean(candidate.duration)) * 1e20
            + Number(Boolean(candidate.label)) * 1e18
            + Number(Boolean(candidate.codec)) * 1e17
            + Number(Boolean(candidate.width || candidate.height)) * 1e16
            + candidate.availableQualities.length * 1e15
            + candidate.size * 1e3
            + candidate.capturedAt;
    }

    function collapseRotatingStreams(candidates) {
        const streams = new Map();
        for (const candidate of candidates) {
            const key = streamIdentity(candidate);
            const existing = streams.get(key);
            if (!existing || candidateRichness(candidate) >= candidateRichness(existing)) streams.set(key, candidate);
        }
        return [...streams.values()];
    }

    function fixedByteRange(candidate) {
        let url;
        try { url = new URL(candidate.url); } catch (_error) { return false; }
        const matchesSize = (start, end) => {
            const first = Number(start);
            const last = Number(end);
            if (!Number.isSafeInteger(first) || !Number.isSafeInteger(last) || first < 0 || last < first) return false;
            const span = last - first + 1;
            return span > 0 && (!candidate.size || candidate.size === span);
        };
        const parseNamedRange = value => {
            const match = cleanText(value, 300).match(/^(?:range|bytes)=(\d+)-(\d+)$/i);
            return Boolean(match && matchesSize(match[1], match[2]));
        };
        const explicitBareRange = value => {
            const match = cleanText(value, 100).match(/^(\d+)-(\d+)$/);
            if (!match) return false;
            const first = Number(match[1]);
            const last = Number(match[2]);
            return Number.isSafeInteger(first) && Number.isSafeInteger(last) && first >= 0 && last >= first;
        };
        for (const [name, value] of url.searchParams) {
            if (["range", "bytes"].includes(name.toLowerCase()) && explicitBareRange(value)) return true;
        }
        const start = url.searchParams.get("start");
        const end = url.searchParams.get("end");
        if (start !== null && end !== null && explicitBareRange(`${start}-${end}`)) return true;
        const byteStart = url.searchParams.get("bytestart");
        const byteEnd = url.searchParams.get("byteend");
        if (byteStart !== null && byteEnd !== null && explicitBareRange(`${byteStart}-${byteEnd}`)) return true;
        for (const rawSegment of url.pathname.split("/").filter(Boolean)) {
            let segment;
            try { segment = decodeURIComponent(rawSegment); } catch (_error) { segment = rawSegment; }
            if (parseNamedRange(segment)) return true;
            if (!/^[a-z0-9_-]{12,300}$/i.test(segment)) continue;
            try {
                const padded = segment.replace(/-/g, "+").replace(/_/g, "/")
                    + "=".repeat((4 - segment.length % 4) % 4);
                if (parseNamedRange(atob(padded))) return true;
            } catch (_error) {
                // Not a base64url-encoded range token.
            }
        }
        return false;
    }

    /**
     * 未归属到页面播放器的裸请求（B-205）是否是**传输分片**。
     *
     * 2026-12-19 起不再把「无归属」本身当分片：MSE / blob 播放器的媒体请求永远
     * 不会与 `<video src>` 一一对应，把它们整类隐藏等于未适配站点永远 0 候选。
     * 现在按结构判：清单与完整容器是候选；固定字节区间、`.m4s`/`.ts`、无时长的
     * 小文件、以及无法证明完整的无扩展名地址才是分片。
     */
    function isUnboundTransportFragment(candidate) {
        if (isManifest(candidate)) return false;
        if (fixedByteRange(candidate)) return true;
        if (TRANSPORT_SEGMENT_EXTENSIONS.has(candidate.extension)) return true;
        // 探测 / 预加载用的小文件：没有时长就无法证明它是完整媒体。
        if (candidate.size > 0 && candidate.size < 128 * 1024 && candidate.duration <= 0) return true;
        if (candidate.duration > 0) return false;
        return !COMPLETE_MEDIA_EXTENSIONS.has(candidate.extension);
    }

    function isTransportSegment(candidate) {
        if (candidate.unboundPageMedia) return isUnboundTransportFragment(candidate);
        return !candidate.explicitRole
            && (TRANSPORT_SEGMENT_EXTENSIONS.has(candidate.extension)
                || fixedByteRange(candidate)
                || (!candidate.groupKey
                    && ["video", "audio"].includes(candidate.kind)
                    && candidate.size > 0
                    && candidate.size < 128 * 1024
                    && candidate.duration <= 0));
    }

    function stableMediaPath(candidate) {
        try {
            const path = new URL(candidate.url).pathname.replace(/\/{2,}/g, "/");
            // Short generic paths such as /video.mp4 are not enough to prove
            // that two unrelated CDN hosts serve the same bytes.
            return path.length >= 24 && path.split("/").filter(Boolean).length >= 3 ? path : "";
        } catch (_error) {
            return "";
        }
    }

    function mediaAliasIdentity(candidate) {
        const role = candidate.role || candidate.kind;
        if (candidate.contentIdentity.length >= 8) {
            return `${role}:header:${candidate.contentIdentity}`.slice(0, 900);
        }
        const path = stableMediaPath(candidate);
        if (!path || candidate.size < 256 * 1024) return "";
        return `${role}:size:${candidate.size}:${path}`.slice(0, 900);
    }

    function scopedAliasIdentity(candidate) {
        const alias = mediaAliasIdentity(candidate);
        if (!alias) return "";
        const pageDomain = domainOf(candidate.pageUrl) || candidate.sourceDomain || "page";
        return `${candidate.tabId ?? 0}:${pageDomain}:${alias}`;
    }

    function candidateGroupId(candidate) {
        const pageDomain = domainOf(candidate.pageUrl) || candidate.sourceDomain || "page";
        if (candidate.groupKey) return `explicit:${candidate.tabId ?? 0}:${pageDomain}:${candidate.groupKey}`;
        if (candidate.explicitRole && candidate.duration > 0) {
            const durationBucket = Math.round(candidate.duration / 2) * 2;
            return `timed:${candidate.tabId ?? 0}:${pageDomain}:${titleCore(candidate.title)}:${durationBucket}`;
        }
        if (isManifest(candidate)) return `manifest:${candidate.tabId ?? 0}:${manifestIdentity(candidate)}`;
        return `single:${candidate.id}`;
    }

    // 同分辨率下优先通用兼容的编码（2026-12-01 抖音实测）：DASH 分轨同时提供
    // `avc1`（H.264）与 `hvc1`（HEVC）时，默认应给用户 H.264——HEVC 在旧播放器/
    // 剪辑软件里常打不开，且部分站点（抖音）把 `hvc1` 放在码率更低的流里，
    // 单看码率/大小会让它排到最前。未知编码按中间档处理，不改变原有排序。
    function codecTier(candidate) {
        const codec = String(candidate.codec || "").toLowerCase();
        if (/(avc|h264|h\.264)/.test(codec)) return 3;
        if (/(av01)/.test(codec)) return 2;
        if (/(hevc|hvc1|h265|h\.265)/.test(codec)) return 1;
        return 2;
    }

    function qualityScore(candidate) {
        const labelMatch = candidate.label.match(/(\d{3,4})\s*[pP]/);
        const labelHeight = labelMatch ? number(labelMatch[1]) : 0;
        const height = candidate.height || labelHeight;
        const frameRate = number(candidate.frameRate.split("/")[0]);
        return height * 1e12 + candidate.width * 1e9 + codecTier(candidate) * 1e8
            + candidate.bitrate * 1e2 + frameRate * 1e4 + candidate.size;
    }

    function audioScore(candidate) {
        const labelBitrate = number(candidate.label.match(/(\d{2,4})\s*[kK]/)?.[1]) * 1000;
        return Math.max(candidate.bitrate, labelBitrate) * 1e3 + candidate.size;
    }

    function sortVideo(candidates) {
        return [...candidates].sort((a, b) => qualityScore(b) - qualityScore(a) || a.id.localeCompare(b.id));
    }

    function sortAudio(candidates) {
        return [...candidates].sort((a, b) => audioScore(b) - audioScore(a) || a.id.localeCompare(b.id));
    }

    function createGroup(id, candidates) {
        const collapsed = collapseRotatingStreams(candidates);
        const hasManifest = collapsed.some(isManifest);
        const hiddenByManifest = new Set(hasManifest
            ? collapsed.filter(item => !item.explicitRole && !isManifest(item) && ["video", "audio"].includes(item.kind)).map(item => item.id)
            : []);
        const transportSegments = collapsed.filter(item => isTransportSegment(item) || hiddenByManifest.has(item.id));
        let items = collapsed.filter(item => !isTransportSegment(item) && !hiddenByManifest.has(item.id));
        const segmentOnly = !items.length && transportSegments.length > 0;
        if (segmentOnly) {
            items = [transportSegments.sort((left, right) => right.capturedAt - left.capturedAt || right.size - left.size)[0]];
        }
        const videos = sortVideo(items.filter(item => item.kind === "video"));
        const audios = sortAudio(items.filter(item => item.kind === "audio"));
        const subtitles = items.filter(item => item.kind === "subtitle");
        const manifests = items.filter(isManifest);
        const resolvers = items.filter(item => item.kind === "resolver");
        const attachments = items.filter(item => ["image", "file"].includes(item.kind));
        const first = items[0] || collapsed[0];
        const thumbnail = collapsed.find(item => item.thumbnailUrl)?.thumbnailUrl || "";
        const newest = Math.max(0, ...collapsed.map(item => item.capturedAt));
        const playerHeight = Math.max(0, ...collapsed.map(item => item.playerHeight));
        const playerWidth = Math.max(0, ...collapsed.filter(item => item.playerHeight === playerHeight).map(item => item.playerWidth));
        const availableQualities = normalizeQualities(collapsed.flatMap(item => item.availableQualities));
        return {
            id,
            tabId: first?.tabId ?? null,
            title: first?.title || "媒体",
            pageUrl: first?.pageUrl || "",
            sourceDomain: first?.sourceDomain || "",
            thumbnailUrl: thumbnail,
            favIconUrl: collapsed.find(item => item.favIconUrl)?.favIconUrl || "",
            duration: Math.max(0, ...collapsed.map(item => item.duration)),
            playerWidth,
            playerHeight,
            playbackQuality: playerHeight ? `${playerHeight}p` : "",
            availableQualities,
            newest,
            scope: first?.scope || "current",
            confidence: id.startsWith("explicit:") ? "high" : id.startsWith("timed:") ? "medium" : "isolated",
            drm: collapsed.some(item => item.drm),
            items,
            videos,
            audios,
            subtitles,
            manifests,
            resolvers,
            attachments,
            segmentOnly,
            // 整组都没有播放器归属（未适配站点的裸请求）：界面据此标注「未归属播放器」，
            // 提示用户它可能不是页面正在播放的那个视频。
            unboundOnly: items.length > 0 && items.every(item => item.unboundPageMedia),
            fallbackOnly: items.length > 0 && items.every(item => item.reconstructedRange),
            transportSegmentCount: transportSegments.length,
            hiddenFragmentCount: hiddenByManifest.size
        };
    }

    function isSafeFilterRegex(pattern) {
        const value = cleanText(pattern, 260);
        if (!value) return true;
        if (value.length > 200) return false;
        if (/\\[1-9]/.test(value)) return false;
        if (/\([^)]*[+*][^)]*\)[+*{]/.test(value)) return false;
        if (/(\.\*){2,}|(\.\+){2,}/.test(value)) return false;
        try {
            new RegExp(value, "i");
            return true;
        } catch (_error) {
            return false;
        }
    }

    // 文本查询：大小写不敏感的**子串**匹配（不是正则——查询串直接进正则有 ReDoS
    // 风险，正则筛选仍走 `filters.regex` + `isSafeFilterRegex`）。命中字段：标题、
    // 地址、文件名、标签、扩展名与清晰度标签。`filters.query` 与新增的
    // `options.query` 都走这里，两者同时给出时取交集；查询为空时不做任何过滤。
    function matchesTextQuery(candidate, textQuery) {
        return [
            candidate.title, candidate.url, candidate.name, candidate.label,
            candidate.extension, candidate.type, candidate.codec, candidate.language,
            candidate.sourceDomain, ...(candidate.availableQualities || [])
        ].some(value => cleanText(value).toLowerCase().includes(textQuery));
    }

    // 组级文本查询：组自身的标题 / 来源域名 / 清晰度标签命中，或组内任一条目命中。
    // 只读、不改动原始候选（与 `filterCandidates` 不同：后者会丢掉无地址/不支持的候选）。
    // 查询为空时一律返回 true（不过滤）。
    function groupMatchesTextQuery(group, textQuery) {
        const query = cleanText(textQuery, 200).toLowerCase();
        if (!query) return true;
        if (matchesTextQuery({
            title: group?.title,
            label: group?.playbackQuality,
            sourceDomain: group?.sourceDomain,
            availableQualities: group?.availableQualities
        }, query)) return true;
        const items = Array.isArray(group?.items) ? group.items : [];
        return items.some(item => matchesTextQuery(item, query));
    }

    function filterCandidates(rawCandidates, filters = {}, options = {}) {
        const query = cleanText(filters.query, 200).toLowerCase();
        const textQuery = cleanText(options?.query, 200).toLowerCase();
        const mediaType = cleanText(filters.mediaType, 20).toLowerCase() || "all";
        const extensions = new Set(cleanText(filters.extension, 160).toLowerCase().split(/[\s,;|]+/).filter(Boolean));
        const minimumSize = Math.max(0, number(filters.minimumSize));
        const regexText = cleanText(filters.regex, 260);
        const regex = regexText && isSafeFilterRegex(regexText) ? new RegExp(regexText, "i") : null;
        const seenNames = new Set();
        const output = [];
        (Array.isArray(rawCandidates) ? rawCandidates : []).forEach((raw, index) => {
            const candidate = normalizeCandidate(raw, index);
            if (!candidate.url || !isSupportedPageResolverCandidate(candidate)) return;
            if (query && !matchesTextQuery(candidate, query)) return;
            if (textQuery && !matchesTextQuery(candidate, textQuery)) return;
            if (mediaType !== "all") {
                const matchesType = mediaType === "manifest" ? isManifest(candidate)
                    : mediaType === "other" ? ["file", "image", "subtitle"].includes(candidate.kind)
                        : candidate.kind === mediaType;
                if (!matchesType) return;
            }
            if (extensions.size && !extensions.has(candidate.extension)) return;
            if (minimumSize && candidate.size < minimumSize) return;
            if (regex && !regex.test(candidate.url)) return;
            if (filters.dedupe) {
                const nameKey = cleanText(candidate.name || `${candidate.title}.${candidate.extension}`, 320).toLowerCase();
                if (seenNames.has(nameKey)) return;
                seenNames.add(nameKey);
            }
            output.push(candidate);
        });
        return output;
    }

    // 候选上限：实时推送与快照两条路径共用同一个纯函数。数组**末尾为最新**，
    // 所以保留最后 `limit` 条并保持原有相对顺序；`limit` 不是正整数时原样返回
    // （不猜默认值，由调用方决定）。
    function capCandidates(items, limit) {
        if (!Array.isArray(items)) return items;
        if (!Number.isInteger(limit) || limit <= 0) return items;
        return items.length > limit ? items.slice(items.length - limit) : items.slice();
    }

    function groupCandidates(rawCandidates, options = {}) {
        const seen = new Map();
        (Array.isArray(rawCandidates) ? rawCandidates : []).forEach((raw, index) => {
            const candidate = normalizeCandidate(raw, index);
            if (!candidate.url || !isSupportedPageResolverCandidate(candidate) || seen.has(candidate.id)) return;
            seen.set(candidate.id, candidate);
        });
        const candidates = [...seen.values()];
        // A visible player normally supplies a stable groupKey, while the
        // same bytes may also be reported through a backup CDN request that
        // has no DOM/player metadata. Attach only strong aliases (response
        // identity, or same long path + exact byte size) to one unambiguous
        // explicit group. File size by itself is intentionally insufficient.
        const explicitAliasOwners = new Map();
        for (const candidate of candidates) {
            if (!candidate.groupKey) continue;
            const alias = scopedAliasIdentity(candidate);
            if (!alias) continue;
            const explicitId = candidateGroupId(candidate);
            const existing = explicitAliasOwners.get(alias);
            explicitAliasOwners.set(alias, existing && existing !== explicitId ? "" : explicitId);
        }
        const buckets = new Map();
        for (const candidate of candidates) {
            const alias = scopedAliasIdentity(candidate);
            let id = candidateGroupId(candidate);
            if (!candidate.groupKey && alias) {
                id = explicitAliasOwners.get(alias) || `alias:${alias}`;
            }
            if (!buckets.has(id)) buckets.set(id, []);
            buckets.get(id).push(candidate);
        }
        // 默认「最新在前」：刚捕获的内容排在列表顶部，用户不必滚动到底才看到新候选。
        // `options.order === "oldest"` 保留旧的「最旧在前」行为；同时间戳的次级排序
        // （置信度、标题）两种顺序下保持一致。
        const oldestFirst = cleanText(options?.order, 20).toLowerCase() === "oldest";
        return [...buckets.entries()]
            .map(([id, candidates]) => createGroup(id, candidates))
            .sort((a, b) => (oldestFirst ? a.newest - b.newest : b.newest - a.newest)
                || Number(b.confidence === "high") - Number(a.confidence === "high")
                || a.title.localeCompare(b.title));
    }

    function partitionGroups(groups, options = {}) {
        const all = Array.isArray(groups) ? groups : [];
        const showSegments = Boolean(options.showSegments);
        // One page resolver only proves that one content item is available.
        // It does not prove that every other complete media request in the
        // same tab/domain is a duplicate: feeds, boards and galleries can
        // legitimately contain several independent videos. Hide only groups
        // that are structurally known to contain transport fragments.
        const technicalReason = group => group?.segmentOnly ? "segment" : "";
        // 页面解析候选只是"交给桌面端重试"的兜底：它的 URL 是页面地址本身，
        // 不是媒体流。同一个标签页已经捕获到真实媒体（视频/清单/普通文件）时，
        // 它不该再占一张候选卡片——新片场实测点它会拿到 HTML（403），
        // 用户看到的多余候选里就有它。诊断视图（showSegments）仍保留它。
        // 只有音频不算"真实媒体"：背景音乐不能替代视频，页面解析仍可能是
        // 拿到视频的唯一途径。
        const realMedia = group => group.videos.length > 0
            || group.manifests.length > 0
            || group.attachments.some(item => item.kind === "file")
            // 信息流列表（`capture.catalog`）：页面解析候选本身就是一条独立内容，
            // 不能被当成"重复的占位"折起来（抖音精选每张卡都走这条路）。
            || group.items.some(item => item.catalogItem === true);
        const hasRealMedia = all.some(realMedia);
        const resolverOnly = group => group.items.length > 0
            && group.items.every(item => item.kind === "resolver");
        // 内容身份：页面占位候选的地址是 `/video/<id>`，真实媒体候选的 `groupKey`
        // 通常也带同一个内容 ID（`frame-0:<id>`），两者数字 ID 有交集即同一内容。
        // 只用 8~30 位纯数字，避免误吃 BV 号、短 slug 之类的字母 ID。
        // 地址只取 pathname：签名 query（msToken、时间戳、签名片段）里也有 8~30 位数字，
        // 扫整条 URL 会把它们当成内容 ID，导致独立卡片被误折。
        const urlPathname = raw => {
            try { return new URL(String(raw || "")).pathname; } catch { return String(raw || ""); }
        };
        const identityIds = group => {
            const ids = new Set();
            const collect = text => {
                (String(text || "").match(/\d{8,30}/g) || []).forEach(id => ids.add(id));
            };
            group.items.forEach(item => {
                collect(item?.streamId);
                collect(item?.groupKey);
                collect(urlPathname(item?.url));
            });
            return ids;
        };
        const realMediaIdentities = new Set();
        all.filter(group => !resolverOnly(group))
            .forEach(group => identityIds(group).forEach(id => realMediaIdentities.add(id)));
        // 普通页面占位：同页已有真实媒体就折起来。信息流卡片（`catalogItem`）本身是
        // 独立内容，只有和某条真实媒体指向同一内容（数字 ID 有交集）时才是重复占位。
        const redundantResolver = group => resolverOnly(group) && hasRealMedia && (
            group.items.every(item => item.catalogItem !== true)
            || [...identityIds(group)].some(id => realMediaIdentities.has(id))
        );
        const hidden = group => Boolean(technicalReason(group))
            || (!showSegments && redundantResolver(group));
        // `hiddenSegmentCount` 只数传输碎片（原有语义）；被收敛的页面解析
        // 占位单独计数，界面提示时两者含义不同。
        const hiddenSegmentCount = showSegments ? 0 : all.filter(group => Boolean(technicalReason(group))).length;
        return {
            visible: showSegments
                ? all.map(group => {
                    const reason = technicalReason(group);
                    return reason && reason !== "segment"
                        ? { ...group, technicalOnly: true, technicalReason: reason }
                        : group;
                })
                : all.filter(group => !hidden(group)),
            hiddenSegmentCount,
            hiddenResolverCount: showSegments ? 0 : all.filter(redundantResolver).length
        };
    }

    function defaultActiveGroupId(groups, previousId = "") {
        const all = Array.isArray(groups) ? groups : [];
        const previous = cleanText(previousId, 500);
        if (previous && all.some(group => group?.id === previous)) return previous;
        // A group that only carries page-resolution placeholders is not a
        // download target by itself: the desktop would receive the page URL
        // where a media URL is expected (the new-site experiment got an HTML
        // page back, HTTP 403). Prefer the newest group that actually carries
        // a direct stream, a manifest, or a plain downloadable file (MP4
        // served as application/octet-stream lands in attachments); a
        // resolver-only page stays selectable from the list, it just must not
        // win the default selection.
        const playable = all.filter(group => group.videos.length
            || group.audios.length
            || group.manifests.length
            || group.attachments.some(item => item.kind === "file"));
        // 与列表当前顺序无关：渲染可能按「最新在前」也可能按「最旧在前」，默认选中一律
        // 按 `newest` 取最新的一条（同时间戳沿用分组排序的次级规则，最后用 id 兜底成
        // 完全确定的结果）。没有可播组时退回全部候选里最新的那条。
        const newestFirst = [...(playable.length ? playable : all)].sort((left, right) => number(right?.newest) - number(left?.newest)
            || Number(right?.confidence === "high") - Number(left?.confidence === "high")
            || String(left?.title || "").localeCompare(String(right?.title || ""))
            || String(left?.id || "").localeCompare(String(right?.id || "")));
        return cleanText(newestFirst[0]?.id, 500);
    }

    function createDefaultSelection(group, previous = null) {
        const availableIds = new Set(group.items.map(item => item.id));
        if (previous) {
            const kept = {
                mode: previous.mode,
                videoId: availableIds.has(previous.videoId) ? previous.videoId : "",
                audioId: availableIds.has(previous.audioId) ? previous.audioId : "",
                directId: availableIds.has(previous.directId) ? previous.directId : "",
                manifestId: availableIds.has(previous.manifestId) ? previous.manifestId : "",
                quality: previous.mode === "manifest"
                    // 清单模式的档位是真实清单里的高度，候选标签不一定覆盖（DASH 常见
                    // 只有 height、没有 `NNNp` 标签），所以这里只规范化、不按标签过滤；
                    // 选中的档位是否仍存在，由详情面板拿到真实变体后 `allowedManifestQuality`
                    // 回退。其余模式沿用"档位必须来自候选标签"的旧规则。
                    ? (normalizeQualities([previous.quality])[0] || "")
                    : (group.availableQualities.includes(previous.quality) ? previous.quality : group.availableQualities[0] || ""),
                subtitleIds: (previous.subtitleIds || []).filter(id => availableIds.has(id))
            };
            if (kept.videoId || kept.audioId || kept.directId || kept.manifestId) return kept;
        }
        if (group.resolvers.length) {
            // Page resolution is a "retry on desktop" placeholder whose URL is
            // the page address itself, not a media stream. When the same group
            // already carries real media (a stream, a manifest, or a plain
            // downloadable file), downloading that is the safer default;
            // otherwise the plan would hand the page URL to the desktop where
            // a media URL is expected.
            const hasRealMedia = group.videos.length
                || group.audios.length
                || group.manifests.length
                || group.attachments.some(item => item.kind === "file");
            if (!hasRealMedia) {
                return { mode: "resolver", directId: group.resolvers[0].id, videoId: "", audioId: "", manifestId: "", quality: group.availableQualities[0] || "", subtitleIds: [] };
            }
        }
        if (group.videos.length || group.audios.length) {
            const standaloneVideo = group.videos.find(item => !item.explicitRole);
            // 同组已经捕获到音频轨时，单独一条"视频"不再是完整媒体：抖音等站点把
            // 音视频作为 DASH 分轨分别下发，只提交视频轨会得到无声文件
            // （2026-12-01 抖音实测：单条 HEVC 视频轨、产物无音轨）。只有组内确实
            // 没有音频时，才把裸视频当完整文件直接下载。音频比视频更具决定性：
            // 有音频就合并，避免把页面音乐误当完整视频的单轨候选兜底掉。
            if (!group.audios.length && standaloneVideo && !group.videos.some(item => item.explicitRole)) {
                return { mode: "direct", directId: standaloneVideo.id, videoId: "", audioId: "", manifestId: "", quality: "", subtitleIds: [] };
            }
            return {
                mode: "tracks",
                videoId: group.videos[0]?.id || "",
                audioId: group.audios[0]?.id || "",
                directId: "",
                manifestId: "",
                quality: "",
                subtitleIds: []
            };
        }
        if (group.manifests.length) {
            // 默认「自动（最高画质）」：空档位表示不声明高度，由桌面端自己取最高画质；
            // 候选标签里的 availableQualities[0] 不一定是真实清单的最高档（标签来自网页 UI）。
            return { mode: "manifest", manifestId: group.manifests[0].id, videoId: "", audioId: "", directId: "", quality: "", subtitleIds: [] };
        }
        const direct = group.attachments[0] || group.items[0];
        return { mode: "direct", directId: direct?.id || "", videoId: "", audioId: "", manifestId: "", quality: "", subtitleIds: [] };
    }

    function itemById(group, id) {
        return group.items.find(item => item.id === id);
    }

    function selectedCandidates(group, selection) {
        if (!group || !selection) return [];
        const primary = selection.mode === "manifest"
            ? [itemById(group, selection.manifestId)]
            : ["direct", "resolver"].includes(selection.mode)
                ? [itemById(group, selection.directId)]
                : [itemById(group, selection.videoId), itemById(group, selection.audioId)];
        const subtitles = selection.mode === "manifest" ? []
            : (selection.subtitleIds || []).map(id => itemById(group, id)).filter(item => item?.kind === "subtitle");
        const seen = new Set();
        return [...primary, ...subtitles].filter(item => item && !seen.has(item.id) && seen.add(item.id));
    }

    function previewMediaUrl(group, selection) {
        const selectedVideo = selectedCandidates(group, selection)
            .find(item => item?.kind === "video");
        const candidate = selectedVideo || group?.videos?.[0];
        if (!candidate?.url) return "";
        try {
            const url = new URL(candidate.url);
            return ["http:", "https:"].includes(url.protocol) ? url.href : "";
        } catch (_error) {
            return "";
        }
    }

    function resolveRawItems(candidates, resolver) {
        if (!Array.isArray(candidates) || typeof resolver !== "function") return [];
        return candidates.map(candidate => resolver(candidate)).filter(Boolean);
    }

    function outputContainer(group, selection) {
        const items = selectedCandidates(group, selection);
        if (selection?.mode === "resolver") return "mp4";
        if (selection?.mode === "manifest") return "mkv";
        if (selection?.mode === "direct") return items[0]?.extension || "mp4";
        const video = items.find(item => item.kind === "video");
        const audio = items.find(item => item.kind === "audio");
        const videoCodec = cleanText(video?.codec).toLowerCase();
        const audioCodec = cleanText(audio?.codec).toLowerCase();
        const mp4Video = !videoCodec || /(avc|h264|h\.264|hevc|h265|h\.265|av01)/.test(videoCodec);
        const mp4Audio = !audioCodec || /(mp4a|aac|alac)/.test(audioCodec);
        return mp4Video && mp4Audio ? "mp4" : "mkv";
    }

    function defaultOutputName(group, selection) {
        const container = outputContainer(group, selection);
        const base = titleCore(group?.title || "media")
            .replace(/[<>:"/\\|?*\u0000-\u001f]/g, "_")
            .replace(/[. ]+$/g, "")
            .slice(0, 120) || "media";
        return `${base}.${container}`;
    }

    function normalizeOutputName(value) {
        const name = cleanText(value, 180)
            .replace(/[<>:"/\\|?*\u0000-\u001f]/g, "_")
            .replace(/[. ]+$/g, "")
            .slice(0, 160);
        const stem = name.replace(/\.[a-z0-9]{1,10}$/i, "");
        if (!name || !stem || /^[. ]+$/.test(stem)) {
            return {
                ok: false,
                value: "",
                message: "请输入有效的 Windows 文件名"
            };
        }
        return { ok: true, value: name, message: "" };
    }

    /**
     * 轮播帖子（一个帖子内多个视频）的「帖子内视频」拆分。
     *
     * 引擎给网页数据通道的候选带 `mediaIndex` / `mediaCount`（该视频在父帖视频里的
     * 1-based 序号与总数）；同一媒体的视频轨 / 音频轨 / 清单共享同一个序号，按序号
     * 聚合即可把"一条帖子 = N 个可下载媒体"还原出来。旧候选没有这两个字段，一律
     * 退化成 1 / 1 —— 与旧版"一个候选组只有一条媒体"的界面行为完全一致。
     *
     * 返回每条都带 `items`（该媒体的候选）与 `mode`（按该媒体自己的候选推导出的
     * 下载模式）：UI 的逐条下载只读这个结构，不碰组级 selection——组级选择会把
     * 不同视频的视频轨/音频轨混在一个 tracks 任务里。
     */
    function mediaPositionNumber(value, fallback) {
        const parsed = Math.round(number(value));
        return parsed >= 1 ? parsed : fallback;
    }

    /** 把一个条目自己的候选包装成最小可用的"组"，直接复用 createDefaultSelection。 */
    function mediaScopedGroup(group, entry) {
        const items = Array.isArray(entry?.items) ? entry.items : [];
        return {
            id: `${group?.id || "group"}::media:${entry?.index || 1}`,
            items,
            videos: sortVideo(items.filter(item => item.kind === "video")),
            audios: sortAudio(items.filter(item => item.kind === "audio")),
            subtitles: items.filter(item => item.kind === "subtitle"),
            manifests: items.filter(isManifest),
            resolvers: items.filter(item => item.kind === "resolver"),
            attachments: items.filter(item => ["image", "file"].includes(item.kind)),
            availableQualities: normalizeQualities(items.flatMap(item => item.availableQualities)),
            drm: items.some(item => item.drm),
            segmentOnly: false,
            technicalOnly: false
        };
    }

    function buildMediaEntry(group, index, total, items) {
        if (!items.length) return null;
        const scoped = mediaScopedGroup(group, { index, items });
        const selection = createDefaultSelection(scoped, null);
        const selected = selectedCandidates(scoped, selection);
        const mediaItems = selected.length ? selected : items;
        const declaredDuration = Math.max(0, ...items.map(item => item.duration));
        // 单条媒体沿用组级时长（旧数据只有父帖时长）；轮播里父帖时长是"最长那条"，
        // 不能拿来冒充每个条目，取不到就留 0，由 UI 隐藏。
        const duration = declaredDuration || (total === 1 ? group?.duration || 0 : 0);
        const size = mediaItems.reduce((sum, item) => sum + Math.max(0, item.size), 0);
        const thumbnailUrl = items.find(item => item.thumbnailUrl)?.thumbnailUrl
            || (total === 1 ? cleanText(group?.thumbnailUrl, 900) : "");
        return {
            index,
            total,
            streamId: (mediaItems.find(item => item.streamId) || items.find(item => item.streamId))?.streamId || "",
            manifestId: selection.mode === "manifest" ? selection.manifestId : "",
            title: items.find(item => item.title)?.title || group?.title || "",
            duration,
            size,
            thumbnailUrl,
            items,
            mode: selection.mode
        };
    }

    function groupMediaEntries(group) {
        const items = Array.isArray(group?.items) ? group.items : [];
        if (!items.length) return [];
        const buckets = new Map();
        let total = 1;
        for (const item of items) {
            const declaredIndex = mediaPositionNumber(item?.mediaIndex, 1);
            const declaredTotal = mediaPositionNumber(item?.mediaCount, 1);
            total = Math.max(total, declaredTotal);
            // 序号必须落在 [1, total] 内：引擎给过坏数据时退化为第 1 条，不丢候选。
            const index = Math.min(declaredIndex, declaredTotal);
            if (!buckets.has(index)) buckets.set(index, []);
            buckets.get(index).push(item);
        }
        return [...buckets.keys()]
            .sort((left, right) => left - right)
            .map(index => buildMediaEntry(group, index, Math.max(total, index), buckets.get(index)))
            .filter(Boolean);
    }

    /** 「下载这个」/「全部下载」为每条媒体单独建计划时的默认 selection。 */
    function defaultSelectionForMedia(group, entry) {
        return createDefaultSelection(mediaScopedGroup(group, entry), null);
    }

    /**
     * 逐条下载的文件名：单条媒体与 `defaultOutputName` 完全一致；轮播（total > 1）
     * 在扩展名前追加 `_<index>` 防止同名覆盖（`作者_文案_2.mp4`）。
     */
    function outputNameForMedia(group, selection, entry) {
        const base = defaultOutputName(group, selection);
        const total = Math.max(1, Math.round(number(entry?.total)) || 1);
        if (total <= 1) return base;
        const index = Math.max(1, Math.round(number(entry?.index)) || 1);
        const dot = base.lastIndexOf(".");
        if (dot <= 0) return `${base}_${index}`;
        return `${base.slice(0, dot)}_${index}${base.slice(dot)}`;
    }

    function validateSelection(group, selection, options = {}) {
        if (!group) return { ok: false, code: "no_group", message: "请选择一个媒体内容" };
        if (group.drm) return { ok: false, code: "blocked_drm", message: "检测到 DRM 保护，无法下载或合并" };
        if (group.segmentOnly) return { ok: false, code: "segment_only", message: "当前只捕获到播放分片，请继续播放片刻或使用增强捕获查找完整媒体清单" };
        if (group.technicalOnly) return { ok: false, code: "unbound_playback", message: "该播放资源无法可靠关联到页面中的某个视频；请使用同页带标题和预览的内容候选" };
        const items = selectedCandidates(group, selection);
        if (!items.length) return { ok: false, code: "empty", message: "请选择要下载的版本" };
        if (items.some(item => !item.url)) return { ok: false, code: "invalid_url", message: "所选媒体地址无效" };
        if (selection.mode === "tracks") {
            const videos = items.filter(item => item.kind === "video");
            const audios = items.filter(item => item.kind === "audio");
            if (videos.length > 1 || audios.length > 1) return { ok: false, code: "too_many_tracks", message: "每个任务只能选择一路视频和一路音频" };
            if (!videos.length && !audios.length) return { ok: false, code: "missing_tracks", message: "请选择视频或音频轨道" };
            if (items.some(isManifest)) return { ok: false, code: "mixed_manifest", message: "清单不能与直链轨道混合" };
        }
        if (selection.mode === "manifest" && !items.every(isManifest)) {
            return { ok: false, code: "invalid_manifest", message: "请选择 HLS 或 DASH 清单" };
        }
        if (selection.mode === "resolver" && (items.length !== 1
            || items[0].resolver !== "page"
            || !isSupportedPageResolverCandidate(items[0]))) {
            return { ok: false, code: "invalid_resolver", message: "请选择一个可解析的内容页面" };
        }
        // `AD-1` / `AD-2`：没有配对码、没有令牌，只有"桌面端是否可达"。
        // 不可达时给启动引导，而不是让用户去配对。
        if (!options.desktopAvailable) {
            return { ok: false, code: "desktop_unavailable", message: "请先启动留底桌面端，再开始下载" };
        }
        return {
            ok: true,
            code: "ready",
            message: "",
            items,
            route: "desktop",
            outputContainer: outputContainer(group, selection),
            resolver: selection.mode === "resolver" ? items[0].resolver : "",
            merge: selection.mode === "tracks" && items.length > 1
        };
    }

    function formatBytes(value) {
        let size = number(value);
        if (size <= 0) return "大小未知";
        const units = ["B", "KB", "MB", "GB", "TB"];
        let unit = 0;
        while (size >= 1024 && unit < units.length - 1) {
            size /= 1024;
            unit += 1;
        }
        return `${size.toFixed(unit >= 2 ? 1 : 0)} ${units[unit]}`;
    }

    function formatDuration(value) {
        const total = Math.max(0, Math.round(number(value)));
        if (!total) return "";
        const hours = Math.floor(total / 3600);
        const minutes = Math.floor((total % 3600) / 60);
        const seconds = total % 60;
        return hours ? `${hours}:${String(minutes).padStart(2, "0")}:${String(seconds).padStart(2, "0")}` : `${minutes}:${String(seconds).padStart(2, "0")}`;
    }

    function videoLabel(candidate, recommended = false) {
        if (!candidate) return "视频";
        const quality = candidate.label || (candidate.height ? `${candidate.height}P` : "视频");
        return [recommended ? "推荐" : "", quality, candidate.codec, formatBytes(candidate.size)].filter(Boolean).join(" · ");
    }

    function manifestLabel(candidate) {
        if (!candidate) return "媒体清单 · 自动选择最佳";
        const format = candidate.kind === "dash" ? "DASH" : "HLS";
        const quality = candidate.availableQualities?.[0]
            || normalizeQualities([candidate.label, candidate.height ? `${candidate.height}p` : ""])[0]
            || "";
        return [format, quality ? `最高 ${quality}` : "自动质量", "自动选择最佳"].join(" · ");
    }

    function directLabel(candidate, recommended = false) {
        if (!candidate) return "不可用";
        if (candidate.kind === "resolver") {
            return [recommended ? "推荐" : "", candidate.availableQualities?.[0] || candidate.label || "自动画质", "桌面解析"]
                .filter(Boolean).join(" · ");
        }
        if (isManifest(candidate)) return manifestLabel(candidate);
        const quality = normalizeQualities([
            candidate.label,
            ...(candidate.availableQualities || []),
            candidate.height ? `${candidate.height}p` : ""
        ])[0];
        const kind = candidate.kind === "video" ? (quality || "清晰度未知")
            : candidate.kind === "audio" ? (candidate.language || candidate.label || "音频")
                : candidate.label || candidate.extension.toUpperCase() || candidate.kind;
        return [recommended ? "推荐" : "", kind, candidate.extension.toUpperCase(), candidate.codec, formatBytes(candidate.size)]
            .filter(Boolean).join(" · ");
    }

    function audioLabel(candidate) {
        if (!candidate) return "不选择音频";
        const bitrate = candidate.bitrate ? `${Math.round(candidate.bitrate / 1000)}K` : "";
        return [candidate.language || candidate.label || "音频", candidate.codec, bitrate || formatBytes(candidate.size)].filter(Boolean).join(" · ");
    }

    function groupSummary(group, selection) {
        const items = selectedCandidates(group, selection);
        if (!items.length) return "尚未选择版本";
        if (selection.mode === "resolver") {
            // 站点无关：内容页解析一律由桌面端完成，不在扩展侧暴露站点名。
            return `${items[0]?.label || "最佳可用"} · 本机解析并合并`;
        }
        if (selection.mode === "manifest") {
            const format = items[0].kind === "dash" ? "DASH" : "HLS";
            return selection.quality ? `${format} · ${selection.quality} · 本机自动合并` : manifestLabel(items[0]);
        }
        if (selection.mode === "direct") {
            const item = items[0];
            if (item.kind === "video") return `${item.label || (item.height ? `${item.height}P` : "视频")} · ${formatBytes(item.size)}`;
            if (item.kind === "audio") return `${item.label || "音频"} · ${formatBytes(item.size)}`;
            return `${item.extension?.toUpperCase() || "文件"} · ${formatBytes(item.size)}`;
        }
        const video = items.find(item => item.kind === "video");
        const audio = items.find(item => item.kind === "audio");
        return [video ? (video.label || (video.height ? `${video.height}P 视频` : "视频")) : "", audio ? (audio.language || audio.label || "音频") : ""].filter(Boolean).join(" + ");
    }

    /**
     * 候选行的“类型”标签（B-202：标题、类型都要能直接看到）。
     * 站点无关：只看归组后的结构，不判断站点名。
     */
    function groupKindLabel(group) {
        if (!group) return "内容";
        if (group.segmentOnly || group.technicalOnly) return "技术";
        const manifest = group.manifests?.[0];
        const hasVideo = Boolean(group.videos?.length);
        const hasAudio = Boolean(group.audios?.length);
        const hasAttachment = Boolean(group.attachments?.length);
        const hasResolver = Boolean(group.resolvers?.length);
        if (manifest) return manifest.kind === "dash" ? "DASH" : "HLS";
        if (hasVideo && hasAudio) return "视频+音频";
        if (hasVideo) return "视频";
        if (hasAudio) return "音频";
        if (hasAttachment) {
            const attachment = group.attachments[0];
            if (attachment.kind === "image") return "图片";
            return String(attachment.extension || "文件").toUpperCase();
        }
        if (hasResolver) return "页面";
        return "内容";
    }

    /**
     * 候选行第二行：类型之外的清晰度/音轨摘要 + 时长 + 预计大小。
     * 与 `groupSummary` 拆开是因为候选行要“两行、可区分”，而检查器只需要摘要本身；
     * 摘要里已经带大小时不重复追加。
     */
    function groupRowMeta(group, selection) {
        if (!group) return "";
        const summary = groupSummary(group, selection);
        const parts = [summary];
        const duration = formatDuration(group.duration);
        if (duration) parts.push(duration);
        let totalSize = 0;
        for (const item of selectedCandidates(group, selection)) {
            const size = number(item?.size);
            if (size > 0) totalSize += size;
        }
        if (totalSize > 0) {
            const size = formatBytes(totalSize);
            if (!summary.includes(size)) parts.push(size);
        }
        return parts.filter(Boolean).join(" · ");
    }

    /**
     * 计划 → 任务行视图。
     *
     * 字段与取值域严格按 **04 §3.3.2 的 `PlanView`** 与 **03 §3.1 的 `plans.status`**
     * （只有 `queued` / `running` / `completed` / `failed` / `canceled` 五个值）。
     * 导入语义不在 `plans` 里——它在 `jobs`（03 §3.2），所以这里没有
     * `ready_to_import` / `imported` / `completed_local` 这类混入状态。
     *
     * 旧版的 snake_case 字段别名保留为**过渡兜底**（同一事实两处命名是暂时的
     * 迁移成本，接口已按 04 §2.3.2 定型）。
     */
    const PHASE_LABELS = {
        "": "",
        downloading: "本机正在下载",
        merging: "本机正在合并",
        validating: "正在校验媒体"
    };
    const STATUS_LABELS = {
        queued: "等待下载",
        running: "正在处理",
        completed: "已完成",
        failed: "下载失败",
        canceled: "已停止"
    };

    function taskView(plan) {
        const status = cleanText(plan?.status, 60) || "queued";
        const phase = cleanText(plan?.phase, 60);
        const jobStatus = cleanText(plan?.jobStatus || plan?.job_status, 60);
        const attemptCount = number(plan?.attemptCount ?? plan?.attempt_count);
        const retryMax = number(plan?.retryMax ?? plan?.retry_max);
        const nextAttemptAt = number(plan?.nextAttemptAt ?? plan?.next_attempt_at);
        const waitingRetry = status === "queued" && nextAttemptAt > Date.now();
        const statusLabel = waitingRetry && retryMax
            ? `等待重试 · 第 ${attemptCount}/${retryMax} 次`
            : status === "running" && PHASE_LABELS[phase]
                ? PHASE_LABELS[phase]
                : STATUS_LABELS[status] || status;

        // B-210 / B-312：**只有 `completed` 允许 100**；其余状态必须 < 100。
        let progress = Math.max(0, Math.min(100, number(plan?.progress)));
        progress = status === "completed" ? 100 : Math.min(progress, 99);

        const finalPath = String(plan?.finalPath || plan?.final_path || "").replaceAll("\x00", "").slice(0, 1200);
        const previewPath = String(plan?.previewPath || plan?.preview_path || "").replaceAll("\x00", "").slice(0, 1200);
        // `sourceUrl` 只在展开后展示（B-203），不得进入日志与诊断导出（B-303、B-722）。
        const pageUrl = safeUrl(plan?.sourceUrl || plan?.source_url || plan?.pageUrl || plan?.page_url);
        const totalBytes = plan?.totalBytes ?? plan?.total_bytes;
        const downloadedBytes = plan?.downloadedBytes ?? plan?.downloaded_bytes;
        return {
            id: cleanText(plan?.id, 100),
            title: cleanText(plan?.outputName || plan?.output_name || plan?.sourceTitle || plan?.source_title || plan?.title, 220) || "未命名任务",
            status,
            phase,
            statusLabel,
            progress,
            active: ACTIVE_TASK_STATUSES.has(status),
            terminal: TERMINAL_TASK_STATUSES.has(status),
            errorCode: cleanText(plan?.errorCode || plan?.error_code, 80),
            error: cleanText(plan?.errorMessage || plan?.error_message, 500),
            detail: cleanText(plan?.phaseDetail || plan?.phase_detail, 220),
            // 已下载 0 不是「未知」——0 显示 0 B，避免「已处理 大小未知 / 42.8 MB」这种读不懂的文案。
            processed: number(downloadedBytes) > 0 ? formatBytes(downloadedBytes) : "0 B",
            // `totalBytes === null` = 长度未知，**不得**用 0 表示未知（03 §2.1）。
            total: totalBytes === null || totalBytes === undefined ? "" : formatBytes(totalBytes),
            attemptCount,
            retryMax,
            thumbnailUrl: safeUrl(plan?.thumbnailUrl || plan?.thumbnail_url),
            finalPath,
            pageUrl,
            canOpenOutput: status === "completed" && Boolean(finalPath),
            canOpenSource: Boolean(pageUrl),
            // 「补导 Eagle」只在下载已交付（`completed` + `finalPath`）时可用。
            // 注意 `/api/plan/import` 的 schema 在 04 §2.3 表里标注为**阶段 4 回填**，
            // 当前桌面端会返回 `501 not_implemented`——按钮照常显示，失败即如实提示。
            canImportExisting: status === "completed" && Boolean(finalPath),
            canRetry: status === "failed",
            hasLocalPreview: Boolean(previewPath),
            createdAt: number(plan?.createdAt || plan?.created_at),
            updatedAt: number(plan?.updatedAt || plan?.updated_at),
            jobStatus,
            raw: plan
        };
    }

    function hasActiveTasks(plans) {
        return (Array.isArray(plans) ? plans : []).some(plan => ACTIVE_TASK_STATUSES.has(cleanText(plan?.status, 60)));
    }

    /**
     * 交付能力（07 §7 `AD-1` / `AD-2` / `AD-4`）。
     *
     * 输入是弹窗侧的连接快照：`{ connection, desktopAvailable, eagleAvailable }`。
     * 没有"配对"概念——桌面端可达即可下载；`Eagle` 能力未知时沿用旧版的宽松
     * 处理（未知即当作可用），只有桌面端**明确**报告不可用才降级到"下载到电脑"
     * （B-211：Eagle 不可用时主按钮变「下载到电脑」）。
     */
    function deliveryCapabilities(value = {}) {
        const connection = String(value.connection || "");
        const desktopAvailable = value.desktopAvailable === true
            || connection === "connected"
            || (value.desktopAvailable !== false && value.paired === true);
        const eagleKnown = typeof value.eagleAvailable === "boolean";
        const eagleAvailable = !eagleKnown || value.eagleAvailable;
        return {
            canDownload: desktopAvailable,
            canImport: desktopAvailable && eagleAvailable,
            preferLocal: desktopAvailable && eagleKnown && !value.eagleAvailable,
            desktopAvailable,
            eagleKnown,
            eagleAvailable
        };
    }

    async function mapWithConcurrency(items, concurrency, worker) {
        const values = Array.isArray(items) ? items : [];
        if (!values.length) return [];
        const limit = Math.min(values.length, Math.max(1, Math.floor(number(concurrency)) || 1));
        const results = new Array(values.length);
        let cursor = 0;
        const consume = async () => {
            while (cursor < values.length) {
                const index = cursor;
                cursor += 1;
                results[index] = await worker(values[index], index);
            }
        };
        await Promise.all(Array.from({ length: limit }, () => consume()));
        return results;
    }

    function createKeyedActionGate() {
        const active = new Set();
        return {
            begin(key) {
                const normalized = cleanText(key, 500);
                if (!normalized || active.has(normalized)) return false;
                active.add(normalized);
                return true;
            },
            end(key) {
                active.delete(cleanText(key, 500));
            },
            isBusy(key) {
                return active.has(cleanText(key, 500));
            },
            any() {
                return active.size > 0;
            }
        };
    }

    function createLatestRequestGate() {
        let generation = 0;
        return {
            begin() {
                generation += 1;
                return generation;
            },
            isCurrent(ticket) {
                return ticket === generation;
            },
            invalidate() {
                generation += 1;
            }
        };
    }

    async function startValidatedTask(validation, createPlan) {
        if (!validation?.ok) {
            return {
                started: false,
                plan: null,
                error: cleanText(validation?.message, 500) || "当前选择无法开始下载"
            };
        }
        const plan = await createPlan();
        if (!plan) {
            return {
                started: false,
                plan: null,
                error: "本机软件没有返回下载任务"
            };
        }
        return { started: true, plan, error: "" };
    }

    /**
     * `replaceScrollableContent()` **已删除**（07 §6.2 `P-102`）。
     *
     * 它做的事正是卡顿根因：把整个滚动容器用 `innerHTML` 赋成一段字符串。
     * 契约明确禁止对列表容器或其祖先赋 `innerHTML`——出现一次整体重建即视为
     * 违反。列表渲染改由 `js/virtual-list.js` 的节点复用实现（`P-101`/`P-103`），
     * 本模块只保留与滚动位置相关的纯计算工具（B-206）。
     */

    function restoreScrollPosition(element, requestedScrollTop) {
        if (!element) return;
        const maximumScrollTop = Math.max(
            0,
            number(element.scrollHeight) - number(element.clientHeight)
        );
        element.scrollTop = Math.min(Math.max(0, number(requestedScrollTop)), maximumScrollTop);
    }

    function isNearScrollEnd(element, threshold = 32) {
        // 拿不到视口就不算「贴底」：没有可测量的滚动位置时自动滚动只会把列表拽到
        // 一个未知位置，宁可不滚（调用方自己决定是否兜底）。
        if (!element) return false;
        const remaining = Math.max(
            0,
            number(element.scrollHeight) - number(element.clientHeight) - number(element.scrollTop)
        );
        return remaining <= Math.max(0, number(threshold));
    }

    // 「最新在前」的列表里「跟随最新」= 视口贴在**顶部**。与 `isNearScrollEnd` 同构：
    // 元素为空一律回 false（拿不到视口就不猜滚动位置），阈值同样是像素。
    function isNearScrollStart(element, threshold = 32) {
        if (!element) return false;
        return Math.max(0, number(element.scrollTop)) <= Math.max(0, number(threshold));
    }

    return {
        MANIFEST_EXTENSIONS,
        ACTIVE_TASK_STATUSES,
        TERMINAL_TASK_STATUSES,
        CANDIDATE_SNAPSHOT_MESSAGE,
        candidateSnapshotRequest,
        candidateItemsFromSnapshot,
        MEDIA_PREVIEWS_MESSAGE,
        mediaPreviewsRequest,
        previewFrameUrl,
        rowThumbUrl,
        inspectorThumbPlan,
        kindCode,
        isManifest,
        normalizeCandidate,
        isSupportedPageResolverCandidate,
        isSafeFilterRegex,
        filterCandidates,
        groupCandidates,
        capCandidates,
        partitionGroups,
        defaultActiveGroupId,
        createDefaultSelection,
        selectedCandidates,
        previewMediaUrl,
        resolveRawItems,
        validateSelection,
        outputContainer,
        defaultOutputName,
        normalizeOutputName,
        groupMediaEntries,
        defaultSelectionForMedia,
        outputNameForMedia,
        formatBytes,
        formatDuration,
        qualityCatalogInfo,
        MANIFEST_VARIANT_READ_LIMIT_BYTES,
        MANIFEST_VARIANT_TIMEOUT_MS,
        parseHlsVariants,
        parseDashVariants,
        formatManifestBandwidth,
        formatQualityLabel,
        manifestQualityOptions,
        allowedManifestQuality,
        planQualityLabel,
        readBoundedResponseText,
        createManifestVariantLoader,
        videoLabel,
        manifestLabel,
        directLabel,
        audioLabel,
        groupSummary,
        groupKindLabel,
        groupRowMeta,
        taskView,
        hasActiveTasks,
        deliveryCapabilities,
        mapWithConcurrency,
        createKeyedActionGate,
        createLatestRequestGate,
        startValidatedTask,
        restoreScrollPosition,
        isNearScrollEnd,
        isNearScrollStart,
        matchesTextQuery,
        groupMatchesTextQuery
    };
});
