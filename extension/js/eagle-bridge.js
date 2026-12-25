/*
 * 留底浏览器扩展 · 与桌面端的通信。
 *
 * 本文件是原项目代码在 docs/07-EXTENSION.md §7 的 `AD-1` ~ `AD-9` 范围内的
 * 适配版本：
 *   AD-1 删除配对码与令牌逻辑 → 只按 Origin 直连（桌面端按编译常量白名单放行）
 *   AD-2 找不到桌面端 → 暴露"未找到"结论供弹窗显示启动引导
 *   AD-3 端点路径 → 按 docs/04-INTERFACES.md §2.3 的清单
 *   AD-4 能力字段 → 健康接口的 `eagleAvailable` 等
 *   AD-5 端口发现 → 默认端口 47652 + 备用端口探测（见下）
 *   AD-6 清单版本号 → 健康接口 `version` 与 `chrome.runtime.getManifest()`
 *   AD-7 任务列表 → 仅任务状态、不低于 2 秒、弹窗关闭即停的轻量轮询（UI 侧）
 *   AD-8 浏览器下载模式 → `/api/mode` 与 `/api/upload`（中转上传）
 *
 * **不得**把 Cookie、Authorization 或签名 URL 写入任何 storage 区域（07 §3）。
 * 请求头与媒体地址只驻留内存：`eagleBridgeMediaUrls` 是内存态，Worker 被回收
 * 即丢失——这正是 04 §2.5 承认的边界（桌面端以会话空闲超时收尾）。
 */

const EAGLE_BRIDGE_DEFAULT_PORT = 47652;
const EAGLE_BRIDGE_STATE_KEY = "downloadTransferStation";
const EAGLE_BRIDGE_VERSION_ALARM = "eagleBridgeVersionCheck";
const EAGLE_BRIDGE_SITE_CACHE_TTL = 30 * 1000;
const EAGLE_BRIDGE_API_TIMEOUT_MS = 8000;
const EAGLE_BRIDGE_HEALTH_TIMEOUT_MS = 2500;
// `GET /api/plans` 的 `limit` 默认 50，且**不静默截断**（04 §2.3.2）。
// 弹窗是连续滚动列表（B-310），这里显式取一页的较大上限。
const EAGLE_BRIDGE_PLANS_LIMIT = 200;

const METHODS_WITH_JSON_BODY = new Set(["POST", "PUT", "PATCH", "DELETE"]);

// 每个请求都带的自定义头：它的唯一作用是让请求不再是"简单请求"，从而迫使
// 浏览器对扩展 service worker 发起的调用也附带 `Origin`（04 §2.2 的白名单
// 凭据就是这个头）。取值本身没有语义，桌面端也不需要读它。
const EAGLE_BRIDGE_CLIENT_HEADER = "X-Liudi-Client";

// docs/03-DATA.md §4.6：这组常量只有一处权威定义，扩展端预检引用其取值。
const EAGLE_BRIDGE_UPLOAD_CHUNK_BYTES = 1024 * 1024;
const EAGLE_BRIDGE_UPLOAD_TRACK_LIMIT_BYTES = 2 * 1024 * 1024 * 1024;
const EAGLE_BRIDGE_UPLOAD_STREAM_FALLBACK_BYTES = 64 * 1024 * 1024;
// 中转上传的轨道键**基名**取值域（04 §2.5）。键 = 基名 + **可选的数字后缀**
// （`subtitle`、`subtitle2`、`video2`……，见 `eagleBridgeTrackKeys`），因此白名单
// 判定走 `eagleBridgeUploadTrackAllowed` 的正则，而不是这里的 `includes`。
const EAGLE_BRIDGE_UPLOAD_TRACKS = ["main", "video", "audio", "subtitle"];

// 版本检查的重载护栏（AD-6 / B-104）：同一清单版本 24 小时内只允许
// `chrome.runtime.reload()` 一次，避免"桌面端比扩展新"时反复重载。
const EAGLE_BRIDGE_RELOAD_GUARD_KEY = "eagleBridgeReloadGuard";
const EAGLE_BRIDGE_RELOAD_GUARD_TTL_MS = 24 * 60 * 60 * 1000;

let eagleBridgeStateWriter = null;
const eagleBridgeSiteCache = new Map();
// 内存态：`planId:track` → 媒体地址。绝不写入任何 storage 区域（B-223）。
const eagleBridgeMediaUrls = new Map();
const eagleBridgeUploadLoops = new Map();

function eagleBridgeDefaultState() {
    return {
        port: EAGLE_BRIDGE_DEFAULT_PORT,
        connection: "checking",
        service: "",
        version: "",
        apiProtocol: null,
        eagleAvailable: null,
        mediaToolsReady: null,
        uploads: {},
        lastPlanId: "",
        lastPlanStatus: ""
    };
}

async function eagleBridgeGetState() {
    const stored = await chrome.storage.session.get(EAGLE_BRIDGE_STATE_KEY).catch(() => ({}));
    const current = { ...eagleBridgeDefaultState(), ...(stored?.[EAGLE_BRIDGE_STATE_KEY] || {}) };
    // AD-1 之后旧版遗留字段已无意义，读到即丢弃。
    delete current.token;
    delete current.downloads;
    return current;
}

async function eagleBridgeUpdateState(changes) {
    if (!eagleBridgeStateWriter) {
        eagleBridgeStateWriter = EagleBridgeAuthLogic.createStateUpdateQueue(
            eagleBridgeGetState,
            next => chrome.storage.session.set({ [EAGLE_BRIDGE_STATE_KEY]: next })
        );
    }
    return eagleBridgeStateWriter(changes);
}

/**
 * `AD-5` · 端口发现（B-214）。
 *
 * 权威定义在 docs/01-ARCHITECTURE.md §2.1.1 的 `S4`：主端口 `47652`；被占用时
 * 回退临时端口，并把实际端口写进 `%LOCALAPPDATA%\LiudiDownloader\api-port.json`
 * （内容 `{"port":47652,"pid":1234}`），扩展按 `pid` 校验进程仍在再使用端口。
 *
 * **实现边界（必须如实记录）**：MV3 扩展**没有读取任意本地文件的能力**——
 * `chrome.runtime.getURL()` 只能取包内资源，`file://` 需要用户在扩展详情页
 * 单独开启"允许访问文件网址"，且宿主尚未给该路径放行。因此本阶段实现为：
 *   1. 声明式候选端口清单：`47652` 优先，其后是紧随其后的备用端口；
 *   2. 逐个 `GET /health` 探测，取第一个 `service === "liudi-desktop"` 的端口
 *      （判据的唯一实现在 `eagle-bridge-auth-logic.js` 的 `isDesktopHealth`，
 *      与 docs/04-INTERFACES.md §2.3.2 的扩展侧判据一致）；
 *   3. 全部失败 → `connection = "offline"`，弹窗显示启动引导（AD-2）。
 *
 * `api-port.json` 的读取被收敛到 `eagleBridgeApiPortHint()` 一个函数：一旦
 * 桌面端改用一个免认证的发现端点（或用户为扩展放行该路径），只改这一处。
 * 这是 B-214 的**部分实现**，已在交付说明中标注。
 */
function eagleBridgePortCandidates() {
    const candidates = [EAGLE_BRIDGE_DEFAULT_PORT];
    for (let offset = 1; offset <= 8; offset += 1) candidates.push(EAGLE_BRIDGE_DEFAULT_PORT + offset);
    return candidates;
}

/**
 * `api-port.json` 的读取钩子。当前恒返回 0（无可用读法），保留唯一入口以便
 * 后续替换，不让"端口发现"散落在多处。
 */
async function eagleBridgeApiPortHint() {
    return 0;
}

async function eagleBridgeProbePort(port) {
    const base = EagleBridgeAuthLogic.apiBase(port);
    if (!base) return { reachable: false, identified: false, reason: "invalid_port" };
    try {
        const payload = await EagleBridgeAuthLogic.fetchJsonWithTimeout(
            fetch,
            `${base}/health`,
            { cache: "no-store" },
            EAGLE_BRIDGE_HEALTH_TIMEOUT_MS
        );
        const response = payload.response;
        // 04 §2.3.1：成功外壳是 `{ ok: true, data: <T> }`，`Health` 在 `data` 里。
        const health = payload.result?.data || payload.result || {};
        return {
            reachable: Boolean(response?.ok),
            identified: response?.ok && EagleBridgeAuthLogic.isDesktopHealth(health),
            reason: response?.ok ? "" : `http_${Number(response?.status) || 0}`,
            capabilities: EagleBridgeAuthLogic.capabilitySnapshot(health)
        };
    } catch (error) {
        return { reachable: false, identified: false, reason: String(error?.name || "unreachable") };
    }
}

async function eagleBridgeDiscoverDesktop(options = {}) {
    const ports = Array.isArray(options.ports) && options.ports.length
        ? [...options.ports]
        : eagleBridgePortCandidates();
    const hint = await eagleBridgeApiPortHint();
    if (hint && !ports.includes(hint)) ports.unshift(hint);
    for (const port of ports) {
        const probe = await eagleBridgeProbePort(port);
        if (probe.identified) {
            return {
                port,
                connection: EagleBridgeAuthLogic.CONNECTION_STATES.CONNECTED,
                capabilities: probe.capabilities,
                reason: ""
            };
        }
    }
    const current = await eagleBridgeGetState();
    return {
        port: current.port || EAGLE_BRIDGE_DEFAULT_PORT,
        connection: EagleBridgeAuthLogic.CONNECTION_STATES.OFFLINE,
        capabilities: null,
        reason: "not_found"
    };
}

const eagleBridgeConnectionGate = EagleBridgeAuthLogic.createLatestRequestGate();

/**
 * 探测桌面端并落盘结论。并发探测由 `createLatestRequestGate` 保证只有最新一次
 * 生效——这是"连接可达性竞态"的防护点（取代旧版的令牌竞态）。
 */
async function eagleBridgeRefreshConnection(options = {}) {
    const ticket = eagleBridgeConnectionGate.begin();
    const discovery = await eagleBridgeDiscoverDesktop(options);
    if (!eagleBridgeConnectionGate.isCurrent(ticket)) {
        // 已有更新的探测在途：丢弃本次结论，避免旧结果覆盖新状态。
        const latest = await eagleBridgeGetState();
        return { connection: latest.connection, port: latest.port, stale: true };
    }
    const capabilities = discovery.capabilities || {};
    await eagleBridgeUpdateState({
        port: discovery.port,
        connection: discovery.connection,
        service: capabilities.service || "",
        version: capabilities.version || "",
        apiProtocol: capabilities.apiProtocol ?? null,
        eagleAvailable: capabilities.eagleAvailable ?? null,
        mediaToolsReady: capabilities.mediaToolsReady ?? null
    });
    return {
        connection: discovery.connection,
        port: discovery.port,
        version: capabilities.version || "",
        apiProtocol: capabilities.apiProtocol ?? null,
        eagleAvailable: capabilities.eagleAvailable ?? null,
        mediaToolsReady: capabilities.mediaToolsReady ?? null,
        stale: false
    };
}

async function eagleBridgeDesktopAvailable() {
    const state = await eagleBridgeGetState();
    if (state.connection === EagleBridgeAuthLogic.CONNECTION_STATES.CONNECTED) return true;
    const refreshed = await eagleBridgeRefreshConnection().catch(() => null);
    return refreshed?.connection === EagleBridgeAuthLogic.CONNECTION_STATES.CONNECTED;
}

function eagleBridgeBaseUrl(state) {
    return EagleBridgeAuthLogic.apiBase(state?.port) || EagleBridgeAuthLogic.apiBase(EAGLE_BRIDGE_DEFAULT_PORT);
}

/**
 * 统一请求入口。
 *
 * 04 §2.2：除 `GET /health` 外全部端点都需要 Origin 校验；扩展**不发送任何
 * 令牌**——浏览器自动带上的 `Origin: chrome-extension://<id>` 就是凭据。
 */
async function eagleBridgeApi(path, options = {}) {
    const state = await eagleBridgeGetState();
    const base = eagleBridgeBaseUrl(state);
    const method = String(options.method || "GET").toUpperCase();
    const headers = { ...(options.headers || {}) };
    // Chrome 对带 `host_permissions` 的扩展 service worker 发出的跨源请求按
    // **CORS-exempt** 处理：既不附加 `Origin`，也不发预检、不看响应头。于是
    // `GET /api/plans` 这类请求会被桌面端的 Origin 白名单判成 `forbidden_origin`
    // ——实测日志每 7 秒一条 `origin_present=false`，任务列表因此永远读不出来。
    // 对策是加一个固定取值的自定义头当身份标记：桌面端"无 Origin 且本头值正确"
    // 才放行（Go 侧见 `internal/api/constants.go` 的两个常量与 `originGate` 的对应
    // 分支）。**这个头不会让请求开始带 `Origin`**——放行后的日志仍是
    // `origin_present=false` + `status=200`。白名单语义不变，也没有开后门：
    // 网页 JS 想设这个头会先触发预检，而预检必然带 `Origin` 并被白名单拦下。
    const hasClientHeader = Object.keys(headers).some(key => key.toLowerCase() === EAGLE_BRIDGE_CLIENT_HEADER);
    if (!hasClientHeader) {
        headers[EAGLE_BRIDGE_CLIENT_HEADER] = "1";
    }
    if (METHODS_WITH_JSON_BODY.has(method) && options.body !== undefined && !headers["Content-Type"]) {
        headers["Content-Type"] = "application/json";
    }
    const payload = await EagleBridgeAuthLogic.fetchJsonWithTimeout(
        fetch,
        `${base}${path}`,
        { ...options, headers },
        EAGLE_BRIDGE_API_TIMEOUT_MS
    );
    const response = payload.response;
    const result = payload.result;
    if (!response?.ok || result?.ok === false) {
        const error = EagleBridgeAuthLogic.normalizeError(result, response);
        const failure = new Error(error.message);
        failure.code = error.code;
        failure.status = Number(response?.status) || 0;
        failure.result = result;
        throw failure;
    }
    if (payload.jsonError || !result || typeof result !== "object") {
        throw new Error("留底桌面端返回格式错误");
    }
    return result.data;
}

function eagleBridgeRead(path, payload = {}) {
    return eagleBridgeApi(path, {
        method: "POST",
        body: JSON.stringify(payload)
    });
}

/** GET + 查询参数（04 §2.3.2：`GET /api/plan` 的入参是查询参数 `id`）。 */
function eagleBridgeGet(path, query = {}) {
    const search = new URLSearchParams();
    for (const [key, value] of Object.entries(query)) {
        if (value === undefined || value === null || value === "") continue;
        search.set(key, String(value));
    }
    const suffix = search.toString();
    return eagleBridgeApi(suffix ? `${path}?${suffix}` : path, { method: "GET" });
}

async function eagleBridgeCurrentTab() {
    const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
    if (!tab?.url?.startsWith("http")) throw new Error("当前页面不是普通网页");
    return tab;
}

async function eagleBridgeEnsureDiscovery(tabId) {
    const normalizedTabId = Number(tabId);
    if (!Number.isInteger(normalizedTabId) || normalizedTabId < 0) {
        return { ready: false, injected: false, reason: "invalid_tab" };
    }
    const tab = await chrome.tabs.get(normalizedTabId);
    return EagleBridgeCandidateLogic.ensureContentDiscovery(chrome, tab);
}


function eagleBridgeIsNewerVersion(candidate, current) {
    const left = String(candidate || "").split(".").map(value => Number.parseInt(value, 10) || 0);
    const right = String(current || "").split(".").map(value => Number.parseInt(value, 10) || 0);
    for (let index = 0; index < Math.max(left.length, right.length); index += 1) {
        if ((left[index] || 0) !== (right[index] || 0)) return (left[index] || 0) > (right[index] || 0);
    }
    return false;
}

/**
 * `AD-6` · 清单版本号随产品版本同步（B-104）。
 * 桌面端版本高于扩展清单版本时说明扩展已被新版取代，重载以取回与桌面端同一
 * 版本的扩展代码。
 */
async function eagleBridgeCheckDesktopVersion() {
    try {
        const state = await eagleBridgeGetState();
        const health = await EagleBridgeAuthLogic.fetchJsonWithTimeout(
            fetch,
            `${eagleBridgeBaseUrl(state)}/health`,
            { cache: "no-store" },
            EAGLE_BRIDGE_HEALTH_TIMEOUT_MS
        );
        // 04 §2.3.1：成功外壳是 `{ ok: true, data: <T> }`，`version` 在 `data` 里；
        // 兼容旧壳（字段平铺在 `result` 上）。
        const version = health.result?.data?.version ?? health.result?.version;
        const manifestVersion = chrome.runtime.getManifest().version;
        if (!health.response?.ok || !eagleBridgeIsNewerVersion(version, manifestVersion)) return;
        if (await eagleBridgeAllowReload(manifestVersion)) chrome.runtime.reload();
    } catch (_error) {
        // 桌面端离线时保持当前扩展，下一次唤醒再检查。
    }
}

/**
 * 重载护栏：同一清单版本 24 小时内只放行一次 `chrome.runtime.reload()`。
 * 状态放 `chrome.storage.local`：`storage.session` 是内存区，**不跨 `chrome.runtime.reload()`
 * 存活**——重载后护栏记录就没了，"桌面端比扩展新"时会立刻再判一次、再重载一次，形成
 * 循环重载。`chrome.storage.local` 不可用或读写抛错时**不重载**——宁可不重载，也不要循环重载。
 */
async function eagleBridgeAllowReload(manifestVersion) {
    const local = globalThis.chrome?.storage?.local;
    if (!local || typeof local.get !== "function" || typeof local.set !== "function") return false;
    try {
        const stored = await local.get(EAGLE_BRIDGE_RELOAD_GUARD_KEY);
        const guard = stored?.[EAGLE_BRIDGE_RELOAD_GUARD_KEY] || {};
        const at = Number(guard.at) || 0;
        if (String(guard.manifestVersion || "") === String(manifestVersion || "")
            && at > 0 && Date.now() - at < EAGLE_BRIDGE_RELOAD_GUARD_TTL_MS) {
            return false;
        }
        // 先落盘再重载：即使重载后再次判定"桌面端更新"，24 小时内也不会再放行。
        await local.set({ [EAGLE_BRIDGE_RELOAD_GUARD_KEY]: { manifestVersion: String(manifestVersion || ""), at: Date.now() } });
        return true;
    } catch (_error) {
        return false;
    }
}

function eagleBridgeScheduleVersionCheck() {
    chrome.alarms.create(EAGLE_BRIDGE_VERSION_ALARM, { periodInMinutes: 30 });
}

async function eagleBridgeSiteStatus(domain) {
    const normalized = String(domain || "").toLowerCase();
    const cached = eagleBridgeSiteCache.get(normalized);
    if (cached && Date.now() - cached.time < EAGLE_BRIDGE_SITE_CACHE_TTL) return cached.value;
    const value = await eagleBridgeRead("/api/sites", { domain: normalized });
    eagleBridgeSiteCache.set(normalized, { time: Date.now(), value });
    return value;
}

async function eagleBridgeCandidate(info) {
    if (!info?.webUrl || !String(info.webUrl).startsWith("http")) return;
}

function eagleBridgeSafeExtension(value, fallback = "bin") {
    const cleaned = String(value || "").toLowerCase().replace(/[^a-z0-9]/g, "");
    return cleaned.slice(0, 10) || fallback;
}

function eagleBridgePublicStream(data, index) {
    const type = String(data.type || "").toLowerCase();
    const role = ["video", "audio", "subtitle"].includes(data.role)
        ? data.role
        : type.startsWith("audio/") ? "audio" : type.startsWith("video/") ? "video" : `media${index + 1}`;
    const fallbackExtension = role === "audio" ? "m4a" : role === "subtitle" ? "vtt" : "mp4";
    return {
        clientIndex: index,
        url: String(data.url || ""),
        role,
        name: String(data.downFileName || data.name || `${role}.${eagleBridgeSafeExtension(data.ext)}`),
        extension: eagleBridgeSafeExtension(data.ext, fallbackExtension),
        mimeType: type,
        size: Number.isFinite(Number(data._size ?? data.size)) ? Number(data._size ?? data.size) : null,
        width: Number.isFinite(Number(data.videoWidth)) ? Number(data.videoWidth) : null,
        height: Number.isFinite(Number(data.videoHeight)) ? Number(data.videoHeight) : null,
        duration: Number.isFinite(Number(data.duration)) ? Number(data.duration) : null,
        codec: String(data.codec || ""),
        language: String(data.language || ""),
        label: String(data.label || ""),
        resolver: ["youtube", "page"].includes(data.resolver) ? data.resolver : "",
        preferredQuality: /^\d{2,5}p$/i.test(String(data.preferredQuality || "")) ? String(data.preferredQuality).toLowerCase() : "",
        drm: Boolean(data.drm || data.pssh || data.keySystem)
    };
}

// 请求头放行名单（07 §3：只放行会话凭据类头，且绝不写入任何 storage 区域）。
// 5 个固定头 + 全部 `x-` 前缀 + 常见签名/令牌头；头名统一小写。
//
// 常量放在**使用它的函数之前**而不是文件顶部：既有测试按片段切片加载本文件
// （起点在 `eagleBridgeSafeExtension` / `eagleBridgePublicStream`），放在顶部会落在
// 切片之外，函数一被调用就报 ReferenceError。
const EAGLE_BRIDGE_PRIVATE_HEADER_NAMES = ["referer", "origin", "authorization", "cookie", "user-agent"];
const EAGLE_BRIDGE_PRIVATE_HEADER_EXTRA_NAMES = new Set([
    "token", "api-key", "apikey", "access-token", "refresh-token", "auth", "sign", "signature",
    "client-id", "client-version", "device-id", "platform", "version", "session", "sessionid",
    "csrf-token", "accept", "accept-language"
]);
// 保留头总量预算：按 `name + ": " + value + CRLF` 的 UTF-8 字节数合计 ≤ 6 KiB，
// 超预算时按优先级从低到高丢弃（保留优先级：referer > origin > authorization >
// cookie > user-agent > x-* > 其余）。
const EAGLE_BRIDGE_HEADER_BUDGET_BYTES = 6144;

/** UTF-8 字节数（预算按字节算，不按字符数）。 */
function eagleBridgeUtf8Bytes(text) {
    const value = String(text || "");
    let bytes = 0;
    for (let index = 0; index < value.length; index += 1) {
        const code = value.charCodeAt(index);
        if (code < 0x80) bytes += 1;
        else if (code < 0x800) bytes += 2;
        else if (code >= 0xd800 && code <= 0xdbff && index + 1 < value.length) {
            bytes += 4;
            index += 1;
        } else bytes += 3;
    }
    return bytes;
}

/** 保留优先级（数值越小越先保留）：referer > origin > authorization > cookie > user-agent > x-* > 其余。 */
function eagleBridgeHeaderPriority(name) {
    const fixed = EAGLE_BRIDGE_PRIVATE_HEADER_NAMES.indexOf(name);
    if (fixed >= 0) return fixed;
    return name.startsWith("x-") ? EAGLE_BRIDGE_PRIVATE_HEADER_NAMES.length : EAGLE_BRIDGE_PRIVATE_HEADER_NAMES.length + 1;
}

function eagleBridgePrivateHeaders(data) {
    const source = { ...(data.requestHeaders || {}) };
    if (data.cookie) source.cookie = data.cookie;
    const candidates = [];
    for (const [key, value] of Object.entries(source)) {
        const lower = String(key || "").toLowerCase();
        if (typeof value !== "string") continue;
        const isAllowed = EAGLE_BRIDGE_PRIVATE_HEADER_NAMES.includes(lower)
            || lower.startsWith("x-")
            || EAGLE_BRIDGE_PRIVATE_HEADER_EXTRA_NAMES.has(lower);
        if (!isAllowed) continue;
        candidates.push({
            name: lower,
            value,
            bytes: eagleBridgeUtf8Bytes(`${lower}: ${value}\r\n`),
            priority: eagleBridgeHeaderPriority(lower)
        });
    }
    // 预算：按优先级从高到低保留，一旦放不下就丢弃该头及其后所有更低优先级的头。
    candidates.sort((left, right) => left.priority - right.priority
        || (left.name < right.name ? -1 : left.name > right.name ? 1 : 0));
    const allowed = {};
    let used = 0;
    for (const candidate of candidates) {
        if (used + candidate.bytes > EAGLE_BRIDGE_HEADER_BUDGET_BYTES) break;
        used += candidate.bytes;
        allowed[candidate.name] = candidate.value;
    }
    return allowed;
}

function eagleBridgePlanHeaders(item) {
    // 只为本次提交取出运行时请求头（Cookie / Authorization 只走请求，不落盘）。
    //
    // 旧版在这里按站点命中"最新第一方会话请求"覆盖头信息（用于应对登录后
    // Cookie 轮换）。该分支需要按站点识别会话请求形态，属站点专用逻辑，
    // 已按 07 §2 移出扩展包（阶段 3 落到 `adapters/<site>/extension.js`）。
    return eagleBridgePrivateHeaders(item);
}

async function eagleBridgeSessionCookie(pageUrl) {
    // 页面解析候选交给桌面端 yt-dlp 时，必须带上**当前浏览器**的站点 Cookie：
    // 抖音这类站点的页面/接口请求靠 Cookie 里的会话字段放行，没有它 yt-dlp 只会
    // 拿到 `douyin_session_expired`，而刷新页面对此无效。
    // Cookie 只在本函数的返回值里拼一次，随后进入 `runtimeHeaders` 随请求发出，
    // 不写 storage、不写日志（与 `eagleBridgePrivateHeaders` 的既有边界一致）。
    try {
        if (!globalThis.chrome?.cookies?.getAll) return "";
        const cookies = await chrome.cookies.getAll({ url: pageUrl });
        return (Array.isArray(cookies) ? cookies : [])
            .filter(cookie => cookie && cookie.name && typeof cookie.value === "string")
            .map(cookie => `${cookie.name}=${cookie.value}`)
            .join("; ");
    } catch (_error) {
        return "";
    }
}

async function eagleBridgeCreatePlan(items, options = {}) {
    if (!Array.isArray(items) || !items.length) throw new Error("请先选择要下载的媒体");
    if (items.some(item => item.drm || item.pssh || item.keySystem)) {
        throw new Error("检测到 DRM 保护，本程序不会下载或尝试绕过");
    }
    const first = items[0];
    // 清单模式选定的清晰度档位（`1080p`）：桌面端 `selectManifestVariant` 按高度
    // 精确选 HLS/DASH 变体，匹配不到报 `manifest_no_matching_stream` 且不降级。
    // 其它模式没有档位语义，这里归一为空串，避免把 tracks 模式的 quality 标签
    // （可能是任意显示文本）误当清单高度发过去。
    const qualityLabel = /^\d{2,5}p$/i.test(String(options.qualityLabel || ""))
        ? String(options.qualityLabel).toLowerCase()
        : "";
    // 页面占位才需要会话 Cookie；直链候选（CDN 地址）带站点 Cookie 没有意义，
    // 反而会把登录凭据发给第三方 CDN，因此只在页面模式下取。
    //
    // 判定看 `qualitySource` 而不是 `resolver`：`page_data` / `page_hook` 等声明通道
    // 的候选 `resolver` 同样是 `"page"`，但地址是媒体本体，不能当页面去解析。
    const pagePlaceholder = item => ["desktop_page_resolver", "structured_page_metadata"]
        .includes(String(item?.qualitySource || "").toLowerCase());
    const pageMode = items.every(pagePlaceholder);
    const sessionCookie = pageMode ? await eagleBridgeSessionCookie(String(first.url || "")) : "";
    const payload = {
        pageUrl: String(first.resolver === "page" ? first.url : (first.webUrl || first.initiator || "")),
        pageTitle: String(first._title || first.title || ""),
        thumbnailUrl: String(first.thumbnailUrl || ""),
        outputName: String(options.outputName || first.downFileName || first.name || first.title || "media"),
        outputContainer: String(options.outputContainer || (items.length > 1 ? "mkv" : eagleBridgeSafeExtension(first.ext, "mp4"))),
        mergeMode: items.length > 1 ? "local_streamcopy" : "direct",
        // 整组都是页面占位（地址是 `/video/<id>` 页面本身）时直接声明 `page`：
        // 否则桌面端只能按 MIME 猜成 `direct`，先 GET 一次页面再改道，
        // 白白多一个 400 ms 的请求（抖音实测 19:10:51→19:10:52）。
        mediaKind: pageMode ? "page" : undefined,
        route: "desktop",
        importToEagle: options.importToEagle !== false,
        deleteAfterImport: options.deleteAfterImport === true,
        tabId: Number.isInteger(first.tabId) ? first.tabId : null,
        browserDownloadMode: options.browserDownloadMode === true,
        qualityLabel,
        streams: items.map(eagleBridgePublicStream),
        runtimeHeaders: items.map(item => {
            const headers = eagleBridgePlanHeaders(item);
            const entry = {
                referer: headers.referer,
                origin: headers.origin,
                "user-agent": headers["user-agent"],
                authorization: headers.authorization,
                cookie: (headers.cookie || sessionCookie) || undefined
            };
            // 5 个固定头之外的白名单头放进 `extra`（键名小写）。为空对象时**不发**
            // 这个字段，保持既有请求体形状（既有契约测试按现有形状断言）。
            const extra = {};
            for (const [name, value] of Object.entries(headers)) {
                if (EAGLE_BRIDGE_PRIVATE_HEADER_NAMES.includes(name)) continue;
                extra[name] = value;
            }
            if (Object.keys(extra).length) entry.extra = extra;
            return entry;
        })
    };
    const plan = await eagleBridgeApi("/api/plan", {
        method: "POST",
        body: JSON.stringify(payload)
    });
    await eagleBridgeUpdateState({ lastPlanId: plan.id, lastPlanStatus: plan.status });
    if (options.browserDownloadMode === true) {
        // 浏览器下载模式的地址只驻留内存（B-223）：Worker 被回收即丢失，
        // 已声明的中转会话由桌面端按会话空闲超时收尾（04 §2.5）。
        const trackKeys = eagleBridgeTrackKeys(items);
        items.forEach((item, index) => {
            eagleBridgeMediaUrls.set(eagleBridgeUploadKey(plan.id, trackKeys[index]), String(item.url || ""));
        });
    }
    return plan;
}

/**
 * 轨道键（整组计算，返回值与 `items` 等长、按下标一一对应）。
 *
 * 桌面端是同一份规则的镜像实现：`internal/service/upload.go` 的 `uploadTrackKeys`
 * （两侧注释互相指认）。规则：
 *   1. **基名**：`role === "subtitle"` → `subtitle`；其余轨道在**只有一条**时恒为
 *      `main`（与桌面端 `trackRole(kind, multi=false)` 一致：单条 audio 也是
 *      `main`、单条字幕仍是 `subtitle`）；多条时 `role === "audio"` → `audio`，
 *      **其余一律 `video`**（含未知 role，与桌面端 api 侧 `streamKind` 同口径）。
 *   2. **编号**：基名按在 `items` 数组中的**出现顺序**编号——第 1 次出现就是基名
 *      本身，第 n 次是 `基名 + n`（十进制、无分隔符：`subtitle2`、`video2`、
 *      `audio2`……）。
 *   3. **唯一**：返回值在一次调用内**两两不同**——已经发过的键不再复用。
 *
 * 键撞车是**静默交付错文件**（docs/17-VERIFICATION.md 的 K45 同类）：字幕必须与
 * 真实音频分开，也必须**各占一个键**——撞键时后一条会被 `eagleBridgeUploadLoops`
 * 短路成 `{ ok: true, reused: true }`、一个字节都不传，`eagleBridgeMediaUrls` 也会
 * 被覆盖；桌面端则两条轨共用同一个会话与同一个落盘文件。
 *
 * **不得**按单条推断（序号依赖整组顺序），也**不得**再假定轨道键只有
 * main / video / audio / subtitle 四个取值。
 */
function eagleBridgeTrackKeys(items) {
    const list = Array.isArray(items) ? items : [];
    const total = list.length;
    // seen 记每个基名已出现几次（决定编号），used 记已经发出去的键（保证唯一）。
    const seen = new Map();
    const used = new Set();
    return list.map(item => {
        const role = String(item?.role || "").trim().toLowerCase();
        const base = role === "subtitle"
            ? "subtitle"
            : (total === 1 ? "main" : (role === "audio" ? "audio" : "video"));
        let order = (seen.get(base) || 0) + 1;
        let key = order === 1 ? base : `${base}${order}`;
        while (used.has(key)) {
            order += 1;
            key = `${base}${order}`;
        }
        seen.set(base, order);
        used.add(key);
        return key;
    });
}

/**
 * `AD-8` · 浏览器下载模式与中转上传（07 §6.3 / 04 §2.5）。
 *
 * 上传循环绑定**该次下载**而非弹窗（B-222）：循环跑在 Service Worker 里，
 * 弹窗关闭不影响；Worker 被回收后按 `storage.session` 里的进度与偏移恢复
 * （B-223：只存进度与偏移，不存媒体地址与字节）。
 */
function eagleBridgeUploadKey(planId, track) {
    return `${String(planId)}:${String(track)}`;
}

// 轨道键是四个基名（`main` / `video` / `audio` / `subtitle`）各自加**可选的数字后缀**
// （`subtitle`、`subtitle2`、`video2`、`audio2`……，见 `eagleBridgeTrackKeys`）。
// 常量与函数放在**使用它的函数之前**而不是文件顶部：既有测试按片段切片加载本文件
// （起点在 `eagleBridgeSafeExtension` / `eagleBridgePublicStream`），放在顶部会落在
// 切片之外，函数一被调用就报 ReferenceError。**必须自包含**：这里的正则不得引用
// 切片之外的 `EAGLE_BRIDGE_UPLOAD_TRACKS`，否则切片测试一加载就 ReferenceError。
const EAGLE_BRIDGE_UPLOAD_TRACK_PATTERN = /^(?:main|video|audio|subtitle)[0-9]*$/;

/** 轨道键是否合法：四个基名 + 可选数字后缀（`video2`、`subtitle3`……）。 */
function eagleBridgeUploadTrackAllowed(track) {
    return EAGLE_BRIDGE_UPLOAD_TRACK_PATTERN.test(String(track || ""));
}

async function eagleBridgeBeginUpload(payload = {}) {
    const planId = String(payload.planId || "");
    const track = String(payload.track || "main");
    if (!planId || !eagleBridgeUploadTrackAllowed(track)) {
        throw new Error("中转上传参数无效");
    }
    const declaredBytes = Math.max(0, Math.floor(Number(payload.declaredBytes) || 0));
    // B-224：超限必须在发出任何字节之前拒绝。
    if (declaredBytes > EAGLE_BRIDGE_UPLOAD_TRACK_LIMIT_BYTES) {
        const error = new Error("文件超过浏览器中转上限（单轨 2.0 GiB），请改用软件下载");
        error.code = "browser_mode_size_exceeded";
        throw error;
    }
    const started = await eagleBridgeApi("/api/upload", {
        method: "PUT",
        body: JSON.stringify({
            planId,
            track,
            declaredBytes,
            contentType: String(payload.contentType || "application/octet-stream"),
            sourceUrl: String(payload.sourceUrl || "")
        })
    });
    const key = eagleBridgeUploadKey(planId, track);
    if (payload.sourceUrl) eagleBridgeMediaUrls.set(key, String(payload.sourceUrl));
    return {
        planId,
        track,
        file: String(started?.file || ""),
        // B-225：必须使用 PUT 返回的 received 作为首个分片偏移。
        received: Math.max(0, Math.floor(Number(started?.received) || 0))
    };
}

async function eagleBridgePushChunk(planId, track, offset, bytes) {
    const query = new URLSearchParams({ planId, track, offset: String(offset) });
    const state = await eagleBridgeGetState();
    const response = await EagleBridgeAuthLogic.fetchWithTimeout(
        fetch,
        `${eagleBridgeBaseUrl(state)}/api/upload?${query.toString()}`,
        {
            method: "POST",
            headers: {
                "Content-Type": "application/octet-stream",
                // 桌面端 `/api/upload` 的 POST 同样过 `originGate`：扩展 Service Worker
                // 的请求是 CORS-exempt、**不带 Origin**，必须带上与 `eagleBridgeApi`
                // 相同的身份头才会被放行（否则每个分片都是 403）。
                [EAGLE_BRIDGE_CLIENT_HEADER]: "1"
            },
            body: bytes
        },
        EAGLE_BRIDGE_API_TIMEOUT_MS * 6
    );
    let result = null;
    try { result = await response.json(); } catch (_error) { result = null; }
    if (!response.ok || result?.ok === false) {
        const error = EagleBridgeAuthLogic.normalizeError(result, response, "中转上传失败");
        const failure = new Error(error.message);
        failure.code = error.code;
        failure.received = Number(result?.error?.received ?? result?.received);
        throw failure;
    }
    return Math.max(0, Math.floor(Number(result?.data?.received ?? result?.received) || 0));
}

/**
 * 收敛一条失败原因（[05 §4.4.3]）：它只随 `DELETE /api/upload` 交给桌面端**写日志**，
 * 不落库、不展示。地址一律换成 `<url>`、换行压成空格、限长 200——扩展绝不能把
 * 签名地址或签名参数送出去（B-223、B-303）。
 */
function eagleBridgeUploadReason(value) {
    const text = String(value ?? "")
        .replace(/https?:\/\/\S+/gi, "<url>")
        .replace(/\s+/g, " ")
        .trim();
    return text.slice(0, 200);
}

async function eagleBridgeFinishUpload(planId, track, uploadState, reason = "") {
    const body = { planId, track, state: uploadState };
    const note = eagleBridgeUploadReason(reason);
    if (note) body.reason = note;
    return eagleBridgeApi("/api/upload", {
        method: "DELETE",
        body: JSON.stringify(body)
    });
}

/** 只写进度与偏移，绝不写入媒体地址或字节（B-223）。 */
async function eagleBridgeNoteUploadProgress(planId, track, received, declaredBytes, done = false, error = "") {
    await eagleBridgeUpdateState(current => {
        const uploads = { ...(current.uploads || {}) };
        uploads[eagleBridgeUploadKey(planId, track)] = {
            planId: String(planId),
            track: String(track),
            received: Math.max(0, Math.floor(Number(received) || 0)),
            declaredBytes: Math.max(0, Math.floor(Number(declaredBytes) || 0)),
            done: Boolean(done),
            error: String(error || "").slice(0, 200),
            updatedAt: Date.now()
        };
        return { uploads };
    }).catch(() => undefined);
}

/** 续传前提不成立（源站内容比桌面端已收字节还短）时的统一错误。 */
function eagleBridgeResumeOutOfRangeError() {
    const error = new Error("源站内容比已上传的进度短，无法续传，请重新发起下载");
    error.code = "upload_resume_out_of_range";
    return error;
}

/**
 * 拉源站。续传（`offset > 0`）时必须带 `Range: bytes=<offset>-`：源站永远从字节 0
 * 开始，而分片按 `offset` 追加，不带 Range 会把文件写坏。
 *
 * 凭据：`credentials: "include"` 带上 Cookie；`Referer` 走 `referrer` 选项 +
 * `referrerPolicy: "no-referrer-when-downgrade"`。**fetch 禁止直接设置 `Referer` /
 * `Cookie` / `User-Agent` / `Origin` 请求头**——Cookie 靠 `credentials` 带，
 * User-Agent 无法设置（浏览器用默认值），这里如实跳过，而不是假装能设。
 *
 * 返回 `null` 表示"已到齐，无需再拉"（源站回 416 且声明字节数已收满）。
 */
async function eagleBridgeFetchSource(sourceUrl, task, offset, declared) {
    const allowed = eagleBridgePrivateHeaders(task);
    const headers = {};
    for (const [name, value] of Object.entries(allowed)) {
        if (["referer", "origin", "cookie", "user-agent"].includes(name)) continue;
        headers[name] = value;
    }
    if (offset > 0) headers.Range = `bytes=${offset}-`;
    const options = { credentials: "include" };
    if (Object.keys(headers).length) options.headers = headers;
    // 只有带主机名的绝对 http(s) 地址才能当 `referrer`：相对地址 / `about:blank` / 空串会让
    // `fetch` 直接抛 TypeError，整次中转上传因此失败——宁可不带 Referer，也不让整单失败。
    if (/^https?:\/\/[^/\s]+/i.test(String(allowed.referer || ""))) {
        options.referrer = allowed.referer;
        options.referrerPolicy = "no-referrer-when-downgrade";
    }
    const response = await fetch(sourceUrl, options);
    const status = Number(response.status) || 0;
    if (status === 416) {
        if (declared > 0 && offset >= declared) return null;
        throw new Error(`媒体地址返回 ${status}`);
    }
    if (!response.ok) throw new Error(`媒体地址返回 ${response.status}`);
    return response;
}

/**
 * 一次中转上传的完整循环。与列表渲染完全解耦（P-110）：进度只按节流写入
 * `storage.session`，不进入渲染帧预算。
 */
async function eagleBridgeRunUpload(task = {}) {
    const planId = String(task.planId || "");
    const track = String(task.track || "main");
    const key = eagleBridgeUploadKey(planId, track);
    if (eagleBridgeUploadLoops.has(key)) return { ok: true, reused: true };
    const sourceUrl = String(task.sourceUrl || eagleBridgeMediaUrls.get(key) || "");
    if (!sourceUrl) {
        // Worker 被回收后地址已丢失（B-223 的必然结果）：如实报告，并**立刻**告诉
        // 桌面端这条轨已经不可能完成——不报告的话它只能空等到会话超时
        // （[05 §4.4.3] 要求扩展报告 aborted 即让计划转 failed）。
        const message = "中转地址已随 Service Worker 回收丢失，请重新发起下载";
        await eagleBridgeFinishUpload(planId, track, "aborted", message).catch(() => undefined);
        return { ok: false, code: "upload_source_lost", message };
    }
    // 大文件中转期间主动保活（07 §6.3「Worker 回收风险」）；`alarms` 的最小
    // 周期不足以覆盖，这里用廉价的心跳调用维持 Worker 存活。
    const declared = Math.max(0, Math.floor(Number(task.declaredBytes) || 0));
    // `offset` 必须声明在外层：失败路径要按**真实**进度落盘。声明在 IIFE 内时外层
    // `.catch` 读它会抛 `ReferenceError`，把真实错误换成一句无意义的报错。
    let offset = 0;
    const keepAlive = setInterval(() => { chrome.runtime.getPlatformInfo(() => undefined); }, 20000);
    const loop = (async () => {
        const started = await eagleBridgeBeginUpload({ ...task, planId, track, sourceUrl });
        offset = started.received;
        // 续传时源站必须从 `offset` 开始：带 `Range` 拉源站；源站忽略 Range（回 200）
        // 时丢弃流里前 `offset` 字节；已到齐（416 且声明字节数已收满）时直接收尾。
        const response = await eagleBridgeFetchSource(sourceUrl, task, offset, declared);
        if (!response) {
            await eagleBridgeFinishUpload(planId, track, "complete");
            await eagleBridgeNoteUploadProgress(planId, track, offset, declared, true);
            return { ok: true, received: offset };
        }
        // 206 = 源站按 Range 从 `offset` 开始；其它（200）= 源站仍从字节 0 开始，必须
        // 丢弃前 `offset` 字节——绝不能把源站第 0 字节写到 offset > 0 的位置。
        const skipBytes = Number(response.status) === 206 ? 0 : offset;
        const reader = response.body?.getReader ? response.body.getReader() : null;
        if (!reader) {
            // 04 §2.5 降级：`ReadableStream` 请求体不可用时上限降到 64 MB。
            const buffer = await response.arrayBuffer();
            if (buffer.byteLength > EAGLE_BRIDGE_UPLOAD_STREAM_FALLBACK_BYTES) {
                const error = new Error("浏览器不支持流式中转，文件超过 64 MB，请改用软件下载");
                error.code = "upload_stream_unavailable";
                throw error;
            }
            if (skipBytes > buffer.byteLength) throw eagleBridgeResumeOutOfRangeError();
            const payload = skipBytes > 0 ? buffer.slice(skipBytes) : buffer;
            if (payload.byteLength) offset = await eagleBridgePushChunk(planId, track, offset, payload);
        } else {
            let pending = new Uint8Array(0);
            let skip = skipBytes;
            for (;;) {
                const chunk = await reader.read();
                if (chunk.done) break;
                let merged = new Uint8Array(pending.length + chunk.value.length);
                merged.set(pending, 0);
                merged.set(chunk.value, pending.length);
                if (skip > 0) {
                    const drop = Math.min(skip, merged.length);
                    skip -= drop;
                    merged = merged.subarray(drop);
                }
                let cursor = 0;
                while (merged.length - cursor >= EAGLE_BRIDGE_UPLOAD_CHUNK_BYTES) {
                    const slice = merged.subarray(cursor, cursor + EAGLE_BRIDGE_UPLOAD_CHUNK_BYTES);
                    offset = await eagleBridgePushChunk(planId, track, offset, slice);
                    cursor += EAGLE_BRIDGE_UPLOAD_CHUNK_BYTES;
                    await eagleBridgeNoteUploadProgress(planId, track, offset, declared);
                }
                pending = merged.subarray(cursor);
            }
            // 源站内容比桌面端已收字节还短：续传前提不成立，宁可报错也不写坏文件。
            if (skip > 0) throw eagleBridgeResumeOutOfRangeError();
            if (pending.length) offset = await eagleBridgePushChunk(planId, track, offset, pending);
        }
        await eagleBridgeFinishUpload(planId, track, "complete");
        await eagleBridgeNoteUploadProgress(planId, track, offset, declared, true);
        return { ok: true, received: offset };
    })().catch(async error => {
        // `upload_offset_mismatch` 时桌面端会带回 `received`：以它为准落盘，下次 PUT
        // 就能从正确偏移续传。
        const serverReceived = Number(error?.received);
        const noted = Number.isFinite(serverReceived) && serverReceived >= 0 ? Math.floor(serverReceived) : offset;
        await eagleBridgeNoteUploadProgress(planId, track, noted, declared, false, String(error?.message || error));
        // 失败**必须**让桌面端立刻知道（[05 §4.4.3]）：这条轨已经不可能完成，
        // 不报告的话桌面端只能空等到会话超时，用户只看到一句"上传会话已超时"，
        // 真实原因（例如源站 403）永远查不到。原因只进日志，且已脱敏。
        await eagleBridgeFinishUpload(planId, track, "aborted", error?.message || error).catch(() => undefined);
        throw error;
    }).finally(() => {
        clearInterval(keepAlive);
        eagleBridgeUploadLoops.delete(key);
        eagleBridgeMediaUrls.delete(key);
    });
    eagleBridgeUploadLoops.set(key, loop);
    return loop;
}

/**
 * Worker 冷启动后恢复未完成的中转上传（B-222）。
 * 只恢复"地址仍在内存"的任务——其余任务无法凭空重建地址（B-223 的边界），
 * 由桌面端按会话空闲超时收尾。
 */
async function eagleBridgeResumeUploads() {
    const state = await eagleBridgeGetState();
    for (const entry of Object.values(state.uploads || {})) {
        if (entry?.done) continue;
        const key = eagleBridgeUploadKey(entry.planId, entry.track);
        if (!eagleBridgeMediaUrls.has(key)) continue;
        eagleBridgeRunUpload({
            planId: entry.planId,
            track: entry.track,
            declaredBytes: entry.declaredBytes,
            sourceUrl: eagleBridgeMediaUrls.get(key)
        }).catch(() => undefined);
    }
}

async function eagleBridgeReadMode() {
    const data = await eagleBridgeApi("/api/mode", { method: "GET" });
    return Boolean(data?.browserDownloadMode);
}

async function eagleBridgeWriteMode(enabled) {
    const data = await eagleBridgeApi("/api/mode", {
        method: "POST",
        body: JSON.stringify({ browserDownloadMode: Boolean(enabled) })
    });
    return Boolean(data?.browserDownloadMode);
}

chrome.alarms.onAlarm.addListener(alarm => {
    if (alarm.name === EAGLE_BRIDGE_VERSION_ALARM) eagleBridgeCheckDesktopVersion();
});

chrome.runtime.onStartup.addListener(() => {
    eagleBridgeRefreshConnection().catch(() => undefined);
    eagleBridgeScheduleVersionCheck();
    eagleBridgeCheckDesktopVersion();
});

chrome.runtime.onInstalled.addListener(() => {
    eagleBridgeRefreshConnection().catch(() => undefined);
    eagleBridgeScheduleVersionCheck();
    eagleBridgeCheckDesktopVersion();
});

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
    if (!message?.eagleBridge) return undefined;
    (async () => {
        switch (message.eagleBridge) {
            case "connectionState": {
                const state = await eagleBridgeGetState();
                return {
                    connection: state.connection,
                    port: state.port,
                    version: state.version,
                    apiProtocol: state.apiProtocol ?? null,
                    eagleAvailable: state.eagleAvailable,
                    mediaToolsReady: state.mediaToolsReady ?? null,
                    lastPlanId: state.lastPlanId
                };
            }
            case "connect": {
                const refreshed = await eagleBridgeRefreshConnection();
                const state = await eagleBridgeGetState();
                let browserDownloadMode = null;
                if (refreshed.connection === EagleBridgeAuthLogic.CONNECTION_STATES.CONNECTED) {
                    // `/api/mode` 的权威在桌面端；弹窗打开时读一次即可（04 §2.5）。
                    browserDownloadMode = await eagleBridgeReadMode().catch(() => null);
                }
                return { ...refreshed, browserDownloadMode };
            }
            case "health": {
                const state = await eagleBridgeGetState();
                const health = await EagleBridgeAuthLogic.fetchJsonWithTimeout(
                    fetch,
                    `${eagleBridgeBaseUrl(state)}/health`,
                    { cache: "no-store" },
                    EAGLE_BRIDGE_HEALTH_TIMEOUT_MS
                );
                // 04 §2.3.1：成功外壳是 `{ ok: true, data: <T> }`。
                const payload = health.result?.data || health.result || {};
                if (!health.response?.ok || !EagleBridgeAuthLogic.isDesktopHealth(payload)) {
                    const error = new Error("留底桌面端未响应健康检查");
                    error.code = "desktop_unreachable";
                    throw error;
                }
                return EagleBridgeAuthLogic.capabilitySnapshot(payload);
            }
            case "siteStatus":
                return eagleBridgeSiteStatus(String(message.domain || ""));
            case "setSite": {
                const data = await eagleBridgeApi("/api/sites", {
                    method: "POST",
                    body: JSON.stringify({ domain: message.domain, enabled: Boolean(message.enabled), includeSubdomains: true })
                });
                eagleBridgeSiteCache.delete(String(message.domain || "").toLowerCase());
                return data;
            }
            case "currentTab":
                return eagleBridgeCurrentTab();
            case "ensureDiscovery":
                return eagleBridgeEnsureDiscovery(message.tabId);
            case "createPlan":
                return eagleBridgeCreatePlan(message.items || [], message.options || {});
            case "plan":
                return eagleBridgeGet("/api/plan", { id: String(message.planId || "") });
            case "plans":
                // `GET /api/plans` 返回 `Paged<PlanView>`；`limit` 默认 50 且
                // **不静默截断**（04 §2.3.2）。弹窗是连续滚动列表（B-310），
                // 这里按上限取一页并按 `items.length === limit` 判"还有更多"。
                return eagleBridgeGet("/api/plans", { offset: 0, limit: EAGLE_BRIDGE_PLANS_LIMIT });
            case "openPlanOutput":
                return eagleBridgeApi("/api/plan/open", {
                    method: "POST",
                    // `target` 两项都必填、不设默认值（04 §2.3.2）；扩展的
                    // "打开所在文件夹"语义固定为 `folder`。
                    body: JSON.stringify({ id: String(message.planId || ""), target: "folder" })
                });
            case "importPlan":
                return eagleBridgeApi("/api/plan/import", {
                    method: "POST",
                    body: JSON.stringify({ id: String(message.planId || "") })
                });
            case "stopPlan":
                return eagleBridgeApi("/api/plan/stop", {
                    method: "POST",
                    body: JSON.stringify({ id: String(message.planId || "") })
                });
            case "retryPlan":
                return eagleBridgeApi("/api/plan/retry", {
                    method: "POST",
                    body: JSON.stringify({ id: String(message.planId || "") })
                });
            case "removePlan":
                return eagleBridgeApi("/api/plan/remove", {
                    method: "POST",
                    body: JSON.stringify({ id: String(message.planId || "") })
                });
            case "readMode":
                return eagleBridgeReadMode();
            case "writeMode":
                return eagleBridgeWriteMode(message.enabled);
            case "beginUpload":
                return eagleBridgeBeginUpload(message.payload || {});
            case "runUpload": {
                const task = message.task || {};
                const items = Array.isArray(task.items) ? task.items : [];
                // 兼容旧形状（只有 `task.track`）：`eagleBridgeResumeUploads` 依赖它。
                if (!items.length) return eagleBridgeRunUpload(task);
                // 弹窗只传 items，轨道键在这里算（与 `eagleBridgeCreatePlan` 用同一个
                // `eagleBridgeTrackKeys`，避免两侧各算一套）。**必须整组传入**：字幕的
                // 序号依赖出现顺序。**不等上传循环跑完**：全部
                // 发起后立即应答；单个失败由 `eagleBridgeRunUpload` 落盘进度并向桌面端报告 aborted。
                const trackKeys = eagleBridgeTrackKeys(items);
                let started = 0;
                items.forEach((item, index) => {
                    eagleBridgeRunUpload({
                        planId: String(task.planId || ""),
                        track: trackKeys[index],
                        declaredBytes: item?.size,
                        contentType: item?.type,
                        sourceUrl: item?.url,
                        requestHeaders: item?.requestHeaders
                    }).catch(() => undefined);
                    started += 1;
                });
                return { ok: true, started };
            }
            case "debugCapture": {
                // 开发者调试模式：只有用户在设置页打开开关后才会走到这里。
                // 采集逻辑在 js/debug-capture.js（开关关闭时它会直接拒绝），
                // 这里只负责把 popup 传来的 tabId 转交给运行时。
                const runtime = globalThis.LiudiDebugCaptureRuntime;
                if (!runtime) throw new Error("开发者调试模式不可用");
                const tabId = Number.isInteger(Number(message.tabId))
                    ? Number(message.tabId)
                    : Number(sender?.tab?.id);
                if (!Number.isInteger(tabId)) throw new Error("缺少要采集的标签页");
                const result = await runtime.capture(tabId, { trigger: String(message.trigger || "manual") });
                // capture() 把可预期失败（开关关闭/非 http 页面/桌面端未启动）作为
                // {ok:false} 返回，而不是抛错；这里转成异常，popup 才能显示失败原因，
                // 而不是误报"已写入"。
                if (result && result.ok === false) {
                    throw new Error(String(result.message || result.reason || "采集失败"));
                }
                return result;
            }
            default:
                throw new Error("未知的留底浏览器扩展操作");
        }
    })().then(
        data => sendResponse({ ok: true, data }),
        error => {
            const failure = {
                ok: false,
                error: String(error?.message || error),
                code: String(error?.code || "")
            };
            if (Number.isFinite(Number(error?.received))) failure.received = Number(error.received);
            sendResponse(failure);
        }
    );
    return true;
});

eagleBridgeRefreshConnection().catch(() => undefined);
eagleBridgeScheduleVersionCheck();
eagleBridgeCheckDesktopVersion();
eagleBridgeResumeUploads().catch(() => undefined);
