/*
 * 留底浏览器扩展 · 弹窗界面（重写版）。
 *
 * 结构与呈现按 docs/09-UI.md §4.8：
 *   标题栏（图标 + 名称 + 连接状态）· **标签页** · 内容区（滚动）· 底部操作栏
 *   标签页 = 候选 / 任务 / 设置，数字角标表示该类的活动条目数。
 *   设置页按标准设置项写（名称 + 一行说明 + 右侧控件，分组 下载 / 连接 / 诊断）。
 *
 * 渲染纪律按 docs/07-EXTENSION.md §6.2 的 `P-101` ~ `P-110`：
 *   - 列表容器与其祖先**绝不**赋 `innerHTML`（P-102）；
 *   - 行节点以稳定 ID 复用，只有集合真变才增删（P-101/P-103）；
 *   - 事件只委托到列表容器（P-104）；
 *   - 超过 50 行走虚拟滚动，固定行高 56px / 可见 12 行 / 上 3 下 5 缓冲（P-105）；
 *   - 同帧多次更新合并（P-106）；
 *   - 缩略图用图片 URL、只对可视行赋 `src`、并发上限 4（P-107）；
 *   - 任务列表轮询不低于 2 秒、弹窗关闭立即停止（P-108/P-109）。
 */

(function () {
    "use strict";

    const root = document.getElementById("eagleBridgeRoot");
    const logic = globalThis.EagleBridgeUILogic;
    const virtualList = globalThis.EagleBridgeVirtualList;
    if (!root || !logic || !virtualList) return;

    const POPUP_REQUEST_TIMEOUT_MS = 12000;
    const TASK_POLL_MIN_MS = 2000;          // P-108 的下限
    const TASK_POLL_ACTIVE_MS = 2500;       // 有进行中任务
    const TASK_POLL_IDLE_MS = 6000;         // 全部终态
    const CANDIDATE_COALESCE_MS = 120;      // 候选突发的数据侧合并
    const TABS = ["candidates", "tasks", "settings"];
    const FALLBACK_ICON = "icons/icon-128.png";
    // 04 §2.3.2：`Health.apiProtocol` 当前为 1。不匹配时提示并禁用依赖新协议的动作。
    const EXPECTED_API_PROTOCOL = 1;
    // 开发者调试模式开关的存储键：与 extension/js/debug-capture-logic.js 的
    // STORAGE_KEY 保持一致（popup 不加载那个文件，避免为一个开关多一次脚本
    // 请求）。值形如 { enabled: boolean, updatedAt: number }；缺失 = 关闭。
    const DEBUG_CAPTURE_STORAGE_KEY = "liudiDebugCapture";
    // 候选排序的持久化键（chrome.storage.local）：读回时只接受 "newest" / "oldest"，
    // 其它值一律按 "newest"。搜索查询串**不**持久化。
    const SORT_ORDER_STORAGE_KEY = "liudiCandidateSortOrder";
    // 搜索框输入去抖：与候选突发的合并窗口同量级，避免每敲一个字符就重排一次。
    const SEARCH_DEBOUNCE_MS = 120;
    // 「其它标签页的媒体」最多列 10 个（按候选条数降序）。
    const OTHER_TABS_LIMIT = 10;
    // 任务行固定行高：任务行比候选行多出状态/进度/保存位置与逐条操作按钮，
    // P-105 的行高只适用于候选行；这里仍是固定值（虚拟滚动按固定行高换算）。
    // v2 版把「保存位置」收进悬停标题、错误行单独占一行，行高收到 104。
    const TASK_ROW_HEIGHT = 104;
    // v2 候选行固定行高（09 §4.8 v2 基线：缩略图 96×54 + 两行标题 + 摘要）。
    const CANDIDATE_ROW_HEIGHT = 80;

    const zhHans = {
        product: "留底下载器", candidates: "候选", tasks: "任务", settings: "设置",
        checking: "正在连接", connected: "已连接", offline: "软件未启动",
        desktopNotFoundBody: "未检测到留底桌面端。请先启动软件，然后点下面的按钮重新连接。",
        connect: "连接留底桌面端", connecting: "正在连接…", connectionDone: "已连接留底桌面端",
        connectFailed: "仍未能连接。请确认已安装并启动最新版留底桌面端。",
        noMedia: "暂未发现媒体",
        noMediaBody: "播放视频后再打开此窗口。",
        loadingMedia: "正在读取页面内容…",
        loadingMediaBody: "首次打开需要几秒；播放视频后再打开会更快。",
        itemCount: "{count} 个资源",
        captured: "已捕获 {count} 个内容",
        hiddenSegments: "已隐藏 {count} 个技术资源",
        refresh: "刷新", clearMedia: "清空当前页媒体", clearMediaChip: "清空本页",
        clearMediaDone: "已清空当前页媒体",
        batch: "批量", exitBatch: "退出批量", selectAll: "全选", invert: "反选",
        batchSelected: "已选择 {count} 个内容",
        notGrouped: "未归组资源", technicalResource: "技术",
        segmentOnlyTitle: "无法确认归属的播放资源",
        selectVersion: "视频质量", uploadVersion: "上传版本", recommendedQuality: "推荐",
        quality: "清晰度", autoQuality: "自动（最高画质）",
        currentQuality: "当前播放 {quality}",
        audio: "音频", noAudio: "不选择音频", subtitles: "字幕（将单独下载）",
        filename: "文件名", technicalInfo: "技术信息", copyLink: "复制链接", copied: "链接已复制",
        batchImport: "批量导入 Eagle", batchDownload: "批量仅下载",
        downloadToEagle: "下载到 Eagle", downloadToComputer: "下载到电脑",
        desktopUnavailable: "桌面端未连接", desktopUnavailableHint: "请先启动留底桌面端；连接恢复后即可继续下载。",
        protocolMismatch: "桌面端 API 协议为 v{actual}，本扩展期望 v{expected}；请更新到同一版本后再下载。",
        eagleUnavailable: "Eagle 未连接",
        eagleOptionalHint: "Eagle 未连接不影响下载；文件保存在于本机。",
        localDownloadInfo: "所选内容将在本机下载、合并并保留，不需要 Eagle。",
        mergeInfo: "视频与音频将在本机无损合并；本机下载文件会保留。",
        manifestInfo: "HLS/DASH 清单将在本机下载、合并、校验；本机下载文件会保留。",
        directInfo: "所选文件将在本机下载；本机下载文件会保留。",
        resolverInfo: "本机软件将从当前内容页面识别最佳可用媒体并完成下载、合并。",
        taskStarted: "下载已开始", taskStopped: "任务已停止", taskRemoved: "任务记录已清理",
        tasksCleared: "已清除 {count} 条任务记录", batchPartial: "已启动 {count} 个任务，另有任务失败。",
        noTasks: "还没有下载任务。",
        openFolder: "打开所在文件夹", folderOpened: "已打开下载文件夹", openSource: "打开来源网页",
        importExisting: "导入 Eagle", importQueued: "已加入 Eagle 导入队列；本机文件会保留",
        stop: "停止", retry: "重试", removeTask: "清理记录",
        removeTaskConfirm: "将停止并清理这条任务记录；已下载的本机文件和 Eagle 内容会保留。是否继续？",
        clearTasks: "清除完成", clearTasksConfirm: "只清除已完成、失败和已停止的任务记录；进行中的任务与下载文件都会保留。是否继续？",
        refreshTasks: "刷新",
        processed: "已处理 {current} / {total}",
        outputLocation: "保存位置：{path}",
        activeTaskCount: "{active} 个进行中，共 {count} 个任务",
        taskCount: "共 {count} 个任务",
        syncInterrupted: "任务状态同步中断；本机下载仍可能继续，正在自动重连。",
        groupDownload: "下载任务", taskSubtitle: "浏览器与视频号任务统一显示在这里。",
        settingsDownload: "下载", settingsConnection: "连接", settingsDiagnostics: "诊断",
        browserDownloadMode: "浏览器下载模式",
        browserDownloadModeHint: "用浏览器自身的会话取字节再转给桌面端",
        browserDownloadModeInfo: "开启后，下载由浏览器凭自身会话取字节并中转给桌面端；关闭时由桌面端出站获取。部分站点对直链握手校验严格，只有浏览器会话能取到。该模式不适用于视频号。模式在创建任务时决定，运行中改开关不影响已创建的任务。",
        desktopAddress: "桌面端", desktopVersion: "版本", desktopVersionValue: "扩展 {ext} · 桌面端 {desktop}",
        diagnostics: "诊断信息", exportDiagnostics: "复制", diagnosticsExported: "诊断信息已复制",
        legal: "请只下载你有权保存的内容。",
        requestTimeout: "本机操作等待超时，请确认留底桌面端正在运行后重试。",
        connectionError: "无法连接本机留底桌面端",
        invalidOutputName: "请输入有效的 Windows 文件名",
        enhancedDiscovery: "增强发现",
        enhancedDiscoveryHint: "站点专用注入脚本不在本版本内提供，后续阶段随站点适配器启用。",
        enhancedDiscoveryInfo: "增强发现依赖站点专用注入脚本；本版本尚未随扩展提供，因此当前不可用。启用后会在支持的站点自动补充发现候选，与页面数据解析是两条独立通道。",
        debugCapture: "开发者调试",
        debugCaptureHint: "把当前页的采集信息写入本机调试文件，默认关闭",
        debugCaptureInfo: "开启后，扩展会在网页加载完成时自动采集一次，也可点下方按钮立即采集；记录写入桌面端数据目录的 debug 子目录（JSONL，按天切分）。这是完整采集：页面 URL（含签名参数）、请求/响应头（含 Cookie、Authorization、Referer 等原值）、document.cookie、localStorage/sessionStorage、页面 HTML、video 状态、适配器匹配、pageData 结构与网络请求全量。记录文件只用于本地排错、不参与下载也不上传，但含敏感信息——不要分享或提交；排障后可清空 debug 目录。",
        captureDebugNow: "采集当前页",
        captureDebugNowHint: "写入桌面端 debug/capture-日期.jsonl；需先连接桌面端",
        captureDebugNowInfo: "把当前标签页的完整采集写入桌面端数据目录的 debug/capture-日期.jsonl。需先连接桌面端，并开启上方“开发者调试”。记录含页面 URL、请求头、Cookie、存储等敏感原值，只用于本地排错、不参与下载也不上传；排障后可清空 debug 目录。",
        captureDebugNowBusy: "采集中…",
        captureDebugNowDone: "调试记录已写入本机",
        captureDebugNowFailed: "采集失败：{reason}",
        batchTitle: "批量操作", batchBody: "每个内容会创建独立任务，不会把不同视频的音轨混在一起。",
        selectAllImport: "批量导入 Eagle", selectAllLocal: "批量仅下载", copySelected: "复制链接",
        // 轮播帖子（一个帖子多个视频）的「帖子内视频」列表。
        mediaListTitle: "{n} 个视频",
        mediaListHint: "一个帖子里的多个视频会分别下载，文件名自动带序号；也可以点「全部下载」。",
        mediaItem: "视频 {index}/{total}",
        mediaThumb: "视频",
        downloadThis: "下载这个",
        downloadAll: "全部下载（{n}）",
        // v2 弹窗：设置改成右侧浮层，列表头/底、批量与分片入口都在这里取文案。
        closeSettings: "关闭设置",
        settingsInstant: "立即生效",
        settingsFoot: "留底下载器 · 扩展 2.0.0",
        settingsGroupConnection: "连接",
        settingsGroupDownload: "下载与命名",
        settingsGroupDiagnostics: "诊断",
        desktopStatus: "正常",
        desktopStatusOffline: "未连接",
        desktopStatusChecking: "检测中",
        desktopRowHint: "下载、合并由桌面端执行；未连接时按钮会禁用并说明原因。",
        desktopAddressHint: "已连接 · 留底下载器 {version} · 127.0.0.1:{port}",
        eagleStatusOn: "已连接",
        eagleStatusOff: "未连接",
        eagleRowHint: "未连接不影响下载，文件会保留在本机；连接后可一键导入。",
        eagleCheck: "检测",
        showSegments: "显示被折叠的播放分片",
        showSegmentsHint: "默认只看可下载内容；开启后列表会显示播放分片等技术资源，仅用于排查。",
        fileNameRule: "作者 · 文案_序号.mp4",
        fileNameRuleHint: "过长文案截断到 60 字；轮播帖加 _1、_2。",
        segmentsShow: "显示被折叠的 {count} 个分片",
        segmentsHide: "收起播放分片",
        segmentsDone: "已全部显示",
        // 未归属到页面播放器的裸请求（未适配站点）：提示它可能不是页面正在播放的那个视频。
        unboundHint: "未归属播放器",
        batchTitleText: "批量下载",
        batchHint: "每个帖子创建独立任务，互不混音轨",
        batchVideos: "{count} 个视频",
        batchEmpty: "先勾选左侧的候选内容",
        batchDownload: "下载选中的 {count} 个帖子",
        listSubSegments: "{count} 个播放分片已折叠",
        listSubIdle: "播放视频后再打开此窗口",
        capturedGroups: "已捕获 {count} 个帖子",
        mediaCountTitle: "{count} 个资源",
        batchPicked: "已选",
        // 搜索框 / 排序开关 / 清空按钮 / 其它标签页 / 捕获与侧边栏。
        searchPlaceholder: "搜索标题、域名或清晰度",
        searchNoMatch: "没有匹配的候选",
        searchNoMatchBody: "换个关键词，或清空搜索框查看全部。",
        searchClear: "清空搜索",
        sortNewest: "最新在前",
        sortOldest: "最早在前",
        otherTabsTitle: "其它标签页的媒体",
        otherTabsCount: "{count} 个候选",
        jumpTabFailed: "无法跳转到该标签页",
        settingsGroupCapture: "捕获与窗口",
        captureEnabled: "捕获媒体",
        captureEnabledHint: "暂停后新打开的页面不再记录媒体",
        captureEnabledInfo: "关闭后扩展不再记录新捕获的媒体地址；已捕获的候选与已创建的任务不受影响，在设置里重新打开即可恢复。",
        capturePaused: "捕获已暂停，新媒体不会被记录",
        sidePanel: "侧边栏",
        sidePanelHint: "点扩展图标时在侧边栏打开，而不是弹出窗口",
        sidePanelInfo: "开启后点击工具栏的扩展图标会在浏览器右侧打开侧边栏，而不是弹出窗口；关闭即恢复弹窗。开关立即生效。",
        sidePanelWindow: "侧边栏窗口",
        openSidePanelHint: "在浏览器右侧打开侧边栏，当前页面保持不动",
        openSidePanel: "在侧边栏打开",
        openSidePanelFailed: "无法打开侧边栏",
        settingFailed: "设置未生效，请重试"
    };

    const strings = { ...zhHans };
    const t = (key, values = {}) => {
        let text = strings[key] || key;
        for (const [name, value] of Object.entries(values)) text = text.replaceAll(`{${name}}`, String(value));
        return text;
    };

    const state = {
        view: "candidates",
        // 设置是盖在右列上的抽屉（不切换视图）：左侧候选列表保持可见可用。
        settingsOpen: false,
        tab: null,
        // `AD-1`/`AD-2`：没有配对与令牌，只有"桌面端是否可达"。
        connection: "checking",
        desktopAvailable: false,
        desktopVersion: "",
        port: 0,
        eagleAvailable: null,
        apiProtocol: null,
        browserDownloadMode: false,
        modeBusy: false,
        // 开发者调试模式：默认关闭；启动时从 chrome.storage.local 读一次。
        debugCapture: false,
        debugCaptureBusy: false,
        candidates: [],
        groups: [],
        activeGroupId: "",
        selections: new Map(),
        drafts: new Map(),
        // 轮播帖子逐条下载的 selection：key = `组 id::media:序号`（改清晰度/上传版本时用）。
        mediaSelections: new Map(),
        hiddenSegmentCount: 0,
        // v2：默认只显示可下载内容；「显示被折叠的播放分片」由列表底部入口切换。
        showSegments: false,
        // 候选排序：默认「最新在前」（刚捕获的内容排在列表顶部）；`"oldest"` 才是旧顺序。
        sortOrder: "newest",
        // 搜索查询串（不持久化）：只在组级过滤，不预先筛原始候选。
        searchQuery: "",
        // 其它标签页的媒体（标题 / 域名 / 候选条数），来自全量快照；不混进当前列表。
        otherTabs: [],
        // 捕获总开关与侧边栏开关：启动时由 background 的 getButtonState 给出。
        captureEnabled: true,
        sidePanel: false,
        plans: [],
        taskSyncError: "",
        taskActionBusyKey: "",
        batchMode: false,
        selectedGroupIds: new Set(),
        busy: false,
        disposed: false
    };

    const candidateList = { controller: null };
    const taskList = { controller: null };

    // 清单清晰度档位读取器（只读主清单、按地址缓存到弹窗生命周期）。
    // 放在模块级是因为档位与"当前渲染了哪一屏"无关：切分组回来不需要重读。
    const manifestVariantLoader = logic.createManifestVariantLoader();

    let toastTimer = null;
    let taskPollTimer = null;
    let candidateCoalesceTimer = null;
    let snapshotCoalesceTimer = null;

    const frames = { tabTicket: 0, connectionTicket: 0, candidateTicket: 0, plansTicket: 0 };

    // ---------------------------------------------------------------- 基础工具

    function el(tag, options = {}) {
        const node = document.createElement(tag);
        if (options.className) node.className = options.className;
        if (options.text !== undefined && options.text !== null) node.textContent = String(options.text);
        if (options.attrs) for (const [k, v] of Object.entries(options.attrs)) node.setAttribute(k, String(v));
        if (options.dataset) for (const [k, v] of Object.entries(options.dataset)) node.dataset[k] = String(v);
        if (options.children) for (const child of options.children) if (child) node.appendChild(child);
        return node;
    }

    function asset(path) {
        return chrome.runtime.getURL(path);
    }

    const SVG_NAMESPACE = "http://www.w3.org/2000/svg";

    /**
     * 09 §4.7：图标一律用内联 SVG（`currentColor` 描边），禁止字体字符拼图。
     * 旧实现用 "ⓘ" 文本字符画圆形提示图标，依赖字体基线，换字体或缩放会错位。
     */
    function infoIcon() {
        const svg = document.createElementNS(SVG_NAMESPACE, "svg");
        svg.setAttribute("viewBox", "0 0 16 16");
        svg.setAttribute("width", "15");
        svg.setAttribute("height", "15");
        svg.setAttribute("aria-hidden", "true");
        svg.setAttribute("focusable", "false");
        const ring = document.createElementNS(SVG_NAMESPACE, "circle");
        ring.setAttribute("cx", "8");
        ring.setAttribute("cy", "8");
        ring.setAttribute("r", "6.6");
        ring.setAttribute("fill", "none");
        ring.setAttribute("stroke", "currentColor");
        ring.setAttribute("stroke-width", "1.2");
        const dot = document.createElementNS(SVG_NAMESPACE, "circle");
        dot.setAttribute("cx", "8");
        dot.setAttribute("cy", "4.9");
        dot.setAttribute("r", "0.95");
        dot.setAttribute("fill", "currentColor");
        const stem = document.createElementNS(SVG_NAMESPACE, "path");
        stem.setAttribute("d", "M8 7.1v4.2");
        stem.setAttribute("fill", "none");
        stem.setAttribute("stroke", "currentColor");
        stem.setAttribute("stroke-width", "1.3");
        stem.setAttribute("stroke-linecap", "round");
        contact(svg, ring, dot, stem);
        return svg;
    }

    function contact(top, ...rest) {
        for (const child of rest) if (child) top.appendChild(child);
        return top;
    }

    function clearChildren(node) {
        while (node.firstChild) node.removeChild(node.firstChild);
        return node;
    }

    function showToast(message, kind = "info", timeout = 2400) {
        if (state.disposed) return;
        const node = root.querySelector("#bridgeToast");
        if (!node) return;
        clearTimeout(toastTimer);
        node.textContent = String(message || "");
        node.dataset.kind = kind;
        node.hidden = false;
        toastTimer = setTimeout(() => { node.hidden = true; }, timeout);
    }




    function send(payload) {
        return new Promise((resolve, reject) => {
            let settled = false;
            const finish = (callback, value) => {
                if (settled) return;
                settled = true;
                clearTimeout(timer);
                callback(value);
            };
            const timer = setTimeout(() => finish(reject, new Error(t("requestTimeout"))), POPUP_REQUEST_TIMEOUT_MS);
            try {
                chrome.runtime.sendMessage(payload, response => {
                    const runtimeError = chrome.runtime.lastError;
                    if (settled) return;
                    if (runtimeError) {
                        finish(reject, new Error(runtimeError.message));
                        return;
                    }
                    finish(resolve, response);
                });
            } catch (error) {
                finish(reject, error);
            }
        });
    }

    async function ask(payload) {
        const response = await send(payload);
        if (!response?.ok) throw new Error(response?.error || t("connectionError"));
        return response.data;
    }

    function currentDomain() {
        try { return new URL(state.tab?.url || "").hostname; } catch (_error) { return ""; }
    }

    function activeGroup() {
        return state.groups.find(group => group.id === state.activeGroupId) || null;
    }

    // 任务视图按「一次渲染」缓存：虚拟列表每行取缩略图都会调 `taskViews()`，
    // 每次都把全部计划重算一遍。`state.plans` 换引用（刷新/新建/清理）或 `renderTasks()`
    // 运行时作废；返回的数组只读，调用方不得就地修改。
    const taskViewCache = { plans: null, views: null };

    function invalidateTaskViews() {
        taskViewCache.plans = null;
        taskViewCache.views = null;
    }

    function taskViews() {
        if (taskViewCache.views && taskViewCache.plans === state.plans) return taskViewCache.views;
        const views = state.plans.map(plan => logic.taskView(plan));
        taskViewCache.plans = state.plans;
        taskViewCache.views = views;
        return views;
    }

    // ---------------------------------------------------------------- 详情封面

    /**
     * 详情面板的**按需预览帧**（07 §6.2 `P-107` 的唯一例外：单张、只保留当前选中项）。
     *
     * 每个标签**最多请求一次**：`loaded` 一旦置位就不再复用网络，失败也不重试
     * （P-109：关闭后不得残留轮询或定时任务——这里只有一次性的 `send()`）。弹窗关闭
     * 时整个页面销毁，缓存随之消失；换标签时由 `resetCoverCaches()` 作废。
     */
    const mediaPreviews = { tabId: "", loaded: false, frames: {}, pending: null, ticket: 0 };

    /** 已经加载失败过的 http 封面 URL（签名过期/防盗链）：不再重试，直接走兜底。 */
    const brokenCovers = new Set();

    /** 换标签后封面相关的缓存全部作废（帧缓存 + 坏封面记录）。 */
    function resetCoverCaches() {
        mediaPreviews.tabId = "";
        mediaPreviews.loaded = false;
        mediaPreviews.frames = {};
        mediaPreviews.pending = null;
        mediaPreviews.ticket += 1;
        brokenCovers.clear();
    }

    function ensureMediaPreviews() {
        const tabId = String(state.tab?.id ?? "");
        if (!tabId || state.disposed) return Promise.resolve(mediaPreviews.frames);
        if (mediaPreviews.tabId !== tabId) {
            mediaPreviews.tabId = tabId;
            mediaPreviews.loaded = false;
            mediaPreviews.frames = {};
            mediaPreviews.pending = null;
            mediaPreviews.ticket += 1;
        }
        if (mediaPreviews.loaded) return Promise.resolve(mediaPreviews.frames);
        if (mediaPreviews.pending) return mediaPreviews.pending;
        const ticket = mediaPreviews.ticket;
        mediaPreviews.pending = send(logic.mediaPreviewsRequest(tabId))
            .then(response => {
                if (state.disposed || ticket !== mediaPreviews.ticket) return mediaPreviews.frames;
                mediaPreviews.loaded = true;
                mediaPreviews.frames = response && typeof response === "object" && !Array.isArray(response)
                    ? response
                    : {};
                return mediaPreviews.frames;
            })
            .catch(() => {
                // 没有预览帧不是错误：保持占位块，并且**不重试**（P-109）。
                if (ticket === mediaPreviews.ticket) mediaPreviews.loaded = true;
                return mediaPreviews.frames;
            })
            .then(frames => {
                if (ticket === mediaPreviews.ticket) mediaPreviews.pending = null;
                return frames;
            });
        return mediaPreviews.pending;
    }

    /** 按 `groupKey` 在缓存里命中一张可用帧；没有就回空串（回空串＝保持占位块）。 */
    function cachedPreviewFrame(key) {
        return key ? logic.previewFrameUrl(mediaPreviews.frames[key]) : "";
    }

    /**
     * 帧到手后只重绘检查器。检查器不是列表容器、也不在候选列表的祖先链上，允许整体
     * 重绘（列表纪律见 P-102）；候选已切换或本来就没帧时不重绘，避免无谓抖动。
     */
    function requestPreviewFrame(group) {
        ensureMediaPreviews()
            .then(frames => {
                if (state.disposed || state.activeGroupId !== group.id) return;
                if (logic.previewFrameUrl(frames?.[group.groupKey])) renderInspector();
            })
            .catch(() => undefined);
    }

    /**
     * 占位块：与列表一致的兜底视觉（同一张 `icons/icon-128.png`），但**不是**
     * `<img alt=…>`——旧版正是用一个加载失败的 `<img alt=group.title>` 画出了
     * "白框 + 候选标题"（抖音精选页实测截图）。`role="img"` + `aria-label` 保留原来
     * `alt` 提供的无障碍名称，而文字不会画到画面上。
     */
    function inspectorPlaceholder(group) {
        const block = el("div", {
            className: "bridge-inspector-media bridge-inspector-placeholder",
            attrs: { role: "img", "aria-label": String(group?.title || "") }
        });
        // CSS 只给 `.bridge-inspector-preview img, video` 定尺寸（`.bridge-inspector-media`
        // 本身没有规则），换成 div 就得自己占满，否则面板高度会跳动。
        block.style.width = "100%";
        block.style.height = "100%";
        block.style.backgroundImage = `url("${asset(FALLBACK_ICON)}")`;
        block.style.backgroundRepeat = "no-repeat";
        block.style.backgroundPosition = "center";
        block.style.backgroundSize = "56px";
        return block;
    }

    /**
     * 详情面板的封面元素：① http 封面 → `<img>`；② 缓存里有预览帧 → 那一张 `data:`
     * 图；③ 其余 → 占位块（并按需补一次预览帧）。**任何分支都不会渲染带 `alt` 文字的
     * 坏图**，也不会给 `<img>` 赋空 `src`（空 src 会让浏览器去请求页面自身）。
     */
    function inspectorMedia(group) {
        let plan = logic.inspectorThumbPlan(group);
        // 已经证明加载不了的 http 封面（签名过期/防盗链）不再重试：当作"没有 http 封面"
        // 处理，改走按需预览帧 → 占位块那条路，否则"渲染坏图 → error → 重绘"会绕成死循环。
        if (plan.kind === "url" && brokenCovers.has(plan.url)) {
            plan = logic.inspectorThumbPlan({ ...group, thumbnailUrl: "" });
        }
        if (plan.kind === "url") {
            const image = el("img", { className: "bridge-inspector-media", attrs: { src: plan.url, alt: "" } });
            // 签名过期/防盗链的封面会加载失败：那时退回占位块并补一次预览帧，而不是留
            // 一个白框（用户报告的另一半症状："别的网站也会…不显示封面"）。
            const coverUrl = plan.url;
            image.addEventListener("error", () => {
                brokenCovers.add(coverUrl);
                if (state.disposed || !image.isConnected) return;
                image.replaceWith(inspectorPlaceholder(group));
                requestPreviewFrame(group);
            });
            return image;
        }
        if (plan.kind === "preview") {
            const frame = cachedPreviewFrame(plan.key);
            if (frame) return el("img", { className: "bridge-inspector-media", attrs: { src: frame, alt: "" } });
            requestPreviewFrame(group);
        }
        return inspectorPlaceholder(group);
    }

    // ---------------------------------------------------------------- 骨架构建

    function buildHeader() {
        const lockup = el("div", {
            className: "bridge-brand-lockup",
            children: [
                el("img", { className: "bridge-brand-icon", attrs: { src: asset("icons/icon-32.png"), alt: "" } }),
                el("h1", { className: "bridge-brand", text: t("product") })
            ]
        });
        const context = el("div", {
            className: "bridge-page-context",
            children: [
                el("strong", { className: "bridge-page-title", attrs: { id: "bridgePageTitle" } }),
                el("span", { className: "bridge-domain", attrs: { id: "bridgeDomain" } })
            ]
        });
        const connection = el("button", {
            className: "bridge-connection",
            attrs: { id: "bridgeConnection", type: "button", "data-state": "checking" },
            dataset: { action: "connect" },
            children: [
                el("span", { className: "bridge-connection-dot", attrs: { "aria-hidden": "true" } }),
                el("span", { attrs: { id: "bridgeConnectionLabel" }, text: t("checking") })
            ]
        });
        return el("header", { className: "bridge-header", children: [lockup, context, connection] });
    }

    /**
     * 标题栏右侧的设置入口（v2：设置从标签页改成齿轮浮层）。
     * 09 §4.7 要求图标用内联 SVG + `currentColor` 描边，不拼字体字符。
     */
    function gearIcon() {
        const svg = document.createElementNS(SVG_NAMESPACE, "svg");
        svg.setAttribute("viewBox", "0 0 20 20");
        svg.setAttribute("width", "15");
        svg.setAttribute("height", "15");
        svg.setAttribute("aria-hidden", "true");
        svg.setAttribute("focusable", "false");
        const ring = document.createElementNS(SVG_NAMESPACE, "circle");
        ring.setAttribute("cx", "10");
        ring.setAttribute("cy", "10");
        ring.setAttribute("r", "5.1");
        ring.setAttribute("fill", "none");
        ring.setAttribute("stroke", "currentColor");
        ring.setAttribute("stroke-width", "1.35");
        svg.appendChild(ring);
        for (let index = 0; index < 8; index += 1) {
            const angle = (Math.PI / 4) * index;
            const spoke = document.createElementNS(SVG_NAMESPACE, "line");
            spoke.setAttribute("x1", String(10 + Math.cos(angle) * 5.1));
            spoke.setAttribute("y1", String(10 + Math.sin(angle) * 5.1));
            spoke.setAttribute("x2", String(10 + Math.cos(angle) * 7.4));
            spoke.setAttribute("y2", String(10 + Math.sin(angle) * 7.4));
            spoke.setAttribute("stroke", "currentColor");
            spoke.setAttribute("stroke-width", "1.35");
            spoke.setAttribute("stroke-linecap", "round");
            svg.appendChild(spoke);
        }
        return svg;
    }

    function buildTabs() {
        const nav = el("nav", {
            className: "bridge-nav",
            attrs: { role: "tablist", "aria-label": t("product") }
        });
        for (const name of TABS) {
            const settings = name === "settings";
            const button = el("button", {
                className: settings ? "bridge-nav-button bridge-nav-gear" : "bridge-nav-button",
                attrs: {
                    type: "button",
                    role: "tab",
                    "data-view": name,
                    "aria-selected": String(name === state.view),
                    "aria-controls": `bridgePanel-${name}`,
                    ...(settings
                        ? { id: "bridgeSettingsToggle", "aria-label": t("settings"), title: t("settings") }
                        : {})
                }
            });
            if (settings) {
                button.appendChild(gearIcon());
            } else {
                button.appendChild(el("span", {
                    className: "bridge-tab-label",
                    text: name === "candidates" ? t("candidates") : t("tasks")
                }));
                const badge = el("span", {
                    className: "bridge-tab-badge",
                    attrs: { id: `bridgeBadge-${name}` },
                    dataset: { badge: name }
                });
                badge.hidden = true;
                button.appendChild(badge);
            }
            nav.appendChild(button);
        }
        return nav;
    }

    function buildPanel(name) {
        return el("section", {
            className: "bridge-panel",
            attrs: { id: `bridgePanel-${name}`, role: "tabpanel" },
            dataset: { panel: name }
        });
    }

    function buildCandidatePanel() {
        const panel = buildPanel("candidates");
        // 列表头：标题 + 副标题（分片折叠数）+ 右侧 chips（批量）。
        const head = el("div", {
            className: "bridge-list-head",
            children: [
                el("div", {
                    className: "bridge-list-titles",
                    children: [
                        el("div", { className: "bridge-list-title", attrs: { id: "bridgeSidebarTitle" } }),
                        el("div", { className: "bridge-list-sub", attrs: { id: "bridgeListSub" } })
                    ]
                }),
                el("div", {
                    className: "bridge-list-chips",
                    children: [
                        el("button", {
                            className: "bridge-chip",
                            attrs: { id: "bridgeBatchButton", type: "button", "aria-pressed": "false" },
                            dataset: { action: "batch" },
                            text: t("batch")
                        }),
                        // 排序开关：文案随当前顺序切换，aria-pressed 表示「最早在前」。
                        el("button", {
                            className: "bridge-chip",
                            attrs: { id: "bridgeSortButton", type: "button", "aria-pressed": "false" },
                            dataset: { action: "sort-toggle" },
                            text: t("sortNewest")
                        }),
                        // 清空当前页候选：不弹确认框，点一次即清空。
                        el("button", {
                            className: "bridge-chip",
                            attrs: { id: "bridgeClearMediaButton", type: "button" },
                            dataset: { action: "clear-media" },
                            text: t("clearMediaChip")
                        })
                    ]
                })
            ]
        });

        // 滚动视口与列表容器分离：视口负责滚动，容器只承载行节点。
        // 两者的祖先都不会被赋 `innerHTML`（P-102）。
        const list = el("div", {
            className: "bridge-group-list",
            attrs: { id: "bridgeGroupList", role: "listbox", "aria-label": t("candidates") }
        });
        const empty = el("div", {
            className: "bridge-empty-state",
            attrs: { id: "bridgeCandidateEmpty", role: "status" }
        });
        empty.hidden = true;

        const batchBar = el("div", {
            className: "bridge-batch-bar",
            attrs: { id: "bridgeBatchBar" },
            dataset: { batchBar: "1" }
        });
        batchBar.hidden = true;

        // 列表底：技术资源（播放分片）的折叠入口，v2 从标题后缀挪到这里。
        const listFoot = el("div", { className: "bridge-list-foot", attrs: { id: "bridgeListFoot" } });

        // 列表列顶部：捕获已暂停的提示（仅在关闭捕获时显示）+ 搜索框。
        const captureNotice = el("p", {
            className: "bridge-capture-notice",
            attrs: { id: "bridgeCaptureNotice", role: "status" },
            text: t("capturePaused")
        });
        captureNotice.hidden = true;
        const searchInput = el("input", {
            className: "bridge-candidate-search",
            attrs: {
                id: "bridgeCandidateSearch",
                type: "search",
                placeholder: t("searchPlaceholder"),
                "aria-label": t("searchPlaceholder")
            },
            dataset: { role: "candidate-search" }
        });
        const searchRow = el("div", { className: "bridge-search-row", children: [searchInput] });

        const listCol = el("aside", {
            className: "bridge-list-col",
            children: [
                captureNotice,
                head,
                searchRow,
                el("div", { className: "bridge-list-viewport", children: [list, empty] }),
                batchBar,
                listFoot
            ]
        });

        const inspector = el("section", {
            className: "bridge-inspector",
            attrs: { id: "bridgeInspector", "aria-label": t("selectVersion") }
        });
        const footer = el("footer", {
            className: "bridge-footer",
            attrs: { id: "bridgeCandidateFooter" },
            dataset: { footer: "candidates" }
        });
        const detailCol = el("section", { className: "bridge-detail-col", children: [inspector, footer] });
        contact(panel, el("div", { className: "bridge-split", children: [listCol, detailCol] }));
        return panel;
    }

    function buildTaskPanel() {
        const panel = buildPanel("tasks");
        const header = el("div", {
            className: "bridge-section-header",
            children: [
                el("div", {
                    children: [
                        el("h2", { text: t("groupDownload") }),
                        el("p", { text: t("taskSubtitle") })
                    ]
                }),
                el("div", { className: "bridge-section-actions", attrs: { id: "bridgeTaskActions" } })
            ]
        });
        const warning = el("div", {
            className: "bridge-sync-warning",
            attrs: { id: "bridgeSyncWarning", role: "status" }
        });
        warning.hidden = true;
        const list = el("div", {
            className: "bridge-task-list",
            attrs: { id: "bridgeTaskList", role: "list", "aria-label": t("tasks") }
        });
        const body = el("div", {
            className: "bridge-section-view",
            children: [header, warning, el("div", { className: "bridge-list-viewport", children: [list] })]
        });
        // v2：任务页不再有独立底栏——动作在头部（刷新/清除完成）与行内。
        contact(panel, body);
        return panel;
    }

    function buildSettingsPanel() {
        // v2：设置从标签页改成右侧浮层（齿轮入口），关闭按钮与遮罩都能退出。
        const panel = buildPanel("settings");
        panel.classList.add("bridge-settings-overlay");
        panel.id = "bridgeSettingsOverlay";
        const close = el("button", {
            className: "bridge-settings-close",
            attrs: { type: "button", id: "bridgeSettingsClose", "aria-label": t("closeSettings") },
            dataset: { action: "settings-close" }
        });
        close.appendChild(el("span", { attrs: { "aria-hidden": "true" }, text: "×" }));
        const panelBody = el("section", {
            className: "bridge-settings-panel",
            children: [
                el("header", {
                    className: "bridge-settings-head",
                    children: [
                        el("div", {
                            className: "bridge-settings-heading",
                            children: [
                                el("h2", { text: t("settings") }),
                                el("span", { className: "bridge-settings-note", text: t("settingsInstant") })
                            ]
                        }),
                        close
                    ]
                }),
                el("div", { className: "bridge-settings-body", attrs: { id: "bridgeSettingsBody" } }),
                el("footer", {
                    className: "bridge-settings-foot",
                    children: [el("span", { text: t("settingsFoot") })]
                })
            ]
        });
        contact(panel, panelBody);
        return panel;
    }

    // ---------------------------------------------------------------- 画布尺寸

    // 设计稿画布是固定 396×574（09 §4.8 保留弹窗原生约束），但扩展同时被用作
    // 侧边栏页面（manifest 的 side_panel）且弹窗高度会被屏幕可用高度夹小。
    // 视口确实更小时让画布跟随视口，否则固定尺寸会被 `overflow:hidden` 裁掉
    // 底部（用户截图里 Eagle 提示恰好被裁在窗口边缘）。
    // 不用 100vw/100vh：弹窗视口由内容决定，百分比会形成循环依赖。
    const CANVAS_WIDTH = 600;
    const CANVAS_HEIGHT = 574;
    let canvasFitFrame = 0;
    // 自定义 tooltip 的气泡（挂在 document.body 上，见 showTooltip）；必须显式收掉，
    // 因为它不在 root 的子树里，root.querySelector 永远找不到它。
    let tooltipBubble = null;

    function fitCanvas() {
        const width = Math.round(window.innerWidth);
        const height = Math.round(window.innerHeight);
        // 下限 240px 是防呆：视口尚未完成布局（0/极小）时保持设计稿尺寸，
        // 让浏览器按内容把弹窗撑到 396×574，再由 resize 回调修正。
        const narrow = width >= 240 && width < CANVAS_WIDTH;
        const short = height >= 240 && height < CANVAS_HEIGHT;
        for (const target of [document.documentElement, document.body]) {
            if (!target) continue;
            target.style.width = narrow ? `${width}px` : "";
            target.style.minWidth = narrow ? "0" : "";
            target.style.height = short ? `${height}px` : "";
            target.style.minHeight = short ? "0" : "";
            target.style.maxHeight = short ? "none" : "";
        }
    }

    function scheduleFitCanvas() {
        if (state.disposed || canvasFitFrame) return;
        canvasFitFrame = requestAnimationFrame(() => {
            canvasFitFrame = 0;
            fitCanvas();
        });
    }

    function initShell() {
        const content = el("div", {
            className: "bridge-content",
            children: [buildCandidatePanel(), buildTaskPanel(), buildSettingsPanel()]
        });
        const toast = el("div", {
            className: "bridge-toast",
            attrs: { id: "bridgeToast", role: "status", "aria-live": "polite" }
        });
        toast.hidden = true;
        content.appendChild(toast);

        const shell = el("div", {
            className: "bridge-app",
            children: [buildHeader(), buildTabs(), content]
        });
        contact(clearChildren(root), shell);

        root.setAttribute("aria-busy", "false");
        buildLists();
        bindDelegatedEvents();
        switchView("candidates", { silent: true });
    }

    // ---------------------------------------------------------------- 虚拟列表

    function buildLists() {
        candidateList.controller = virtualList.create({
            listId: "candidates",
            container: root.querySelector("#bridgeGroupList"),
            viewport: root.querySelector(".bridge-list-col .bridge-list-viewport"),
            placeholderUrl: asset(FALLBACK_ICON),
            rowHeight: CANDIDATE_ROW_HEIGHT,
            getItemId: item => String(item?.id || ""),
            getImageUrl: index => logic.rowThumbUrl(state.groups[index]),
            createRowContent: row => buildCandidateRow(row),
            patchRow: patchCandidateRow
        });

        taskList.controller = virtualList.create({
            listId: "tasks",
            container: root.querySelector("#bridgeTaskList"),
            viewport: root.querySelector("#bridgeTaskList").parentElement,
            placeholderUrl: asset(FALLBACK_ICON),
            rowHeight: TASK_ROW_HEIGHT,
            getItemId: item => String(item?.id || ""),
            // 与候选列表同一条规则：**只**收 http(s) 封面 URL，其余回空串走占位图（P-107）。
            getImageUrl: index => logic.rowThumbUrl(taskViews()[index]),
            createRowContent: row => buildTaskRow(row),
            patchRow: patchTaskRow
        });
    }

    function buildCandidateRow(row) {
        // 行内节点数受 `PF-A7`（200 条候选下 DOM 节点总数 ≤ **60**）硬约束。
        // 80px 行高下窗口约 12 行，每行最多摊到 3 个节点：
        //   `<div class="bridge-row">`  →  `background-image` 缩略图（P-107）
        //     ├── `<span class="bridge-row-text">` → `::before` 两行标题 / `::after` 摘要
        //     └── `<span class="bridge-row-count">` → 资源条数 pill（1 条时隐藏）
        const text = el("span", { className: "bridge-row-text" });
        const count = el("span", { className: "bridge-row-count" });
        count.hidden = true;
        // 缩略图载体就是行本身：`patchImage` 找 `[data-row-image]`。
        row.dataset.rowImage = "1";
        contact(row, text, count);
        row.dataset.groupId = "";
    }

    /** P-101：集合未变时只走这里——只改该行的文本与属性，不碰结构。 */
    function patchCandidateRow(row, group) {
        if (!group) return;
        const selection = state.selections.get(group.id);
        const selected = state.batchMode
            ? state.selectedGroupIds.has(group.id)
            : group.id === state.activeGroupId;
        const technical = Boolean(group.segmentOnly || group.technicalOnly);

        // B-202：标题、类型、清晰度、音轨、时长、预计大小都要能直接看到。
        // 56px 行高放不下“标题 + 全部信息”的单行——单行时标题一长就把类型/清晰度
        // 挤到屏幕外（用户截图里两条候选看起来完全一样）。这里拆成两行：
        //   第一行：标题（长标题省略，行本身用 title 提供全文）
        //   第二行：类型 · 清晰度/音轨摘要 · 时长 · 大小 · 来源 · 资源数
        // 文本经 CSS 伪元素从 data-* 读取，行内仍只有 2 个节点（PF-A7 ≤ 60）。
        const title = group.title || t("notGrouped");
        const kindLabel = logic.groupKindLabel(group);
        const meta = logic.groupRowMeta(group, selection);
        const count = group.items?.length || 0;
        // 资源条数挪到右上角 pill（v2 参考图），摘要行只留类型 · 画质/音轨 · 时长 · 大小 · 来源。
        const metaLine = [
            kindLabel,
            meta,
            // 未归属到页面播放器的裸请求（未适配站点）标注出来：它结构完整、可以下载，
            // 但不保证就是页面正在播放的那个视频。
            group.unboundOnly ? t("unboundHint") : "",
            group.sourceDomain || ""
        ].filter(Boolean).join(" · ");
        const text = row.querySelector(".bridge-row-text");
        if (text) {
            text.dataset.title = title;
            text.dataset.meta = metaLine;
            text.textContent = "";
        }
        const countNode = row.querySelector(".bridge-row-count");
        if (countNode) {
            // 批量模式：右上角 pill 改成选择状态（不新增节点，PF-A7 ≤ 3 节点/行）。
            if (state.batchMode) {
                countNode.textContent = selected ? t("batchPicked") : "";
                countNode.hidden = !selected;
                countNode.title = "";
                countNode.classList.toggle("is-picked", selected);
            } else {
                countNode.textContent = count > 1 ? `${count} 条` : "";
                countNode.hidden = count <= 1;
                countNode.title = count > 1 ? t("mediaCountTitle", { count }) : "";
                countNode.classList.remove("is-picked");
            }
        }
        row.title = title;
        row.dataset.kindLabel = kindLabel;
        row.dataset.hasThumb = logic.rowThumbUrl(group) ? "1" : "0";

        row.setAttribute("aria-selected", String(selected));
        row.setAttribute("aria-current", String(group.id === state.activeGroupId));
        row.setAttribute("aria-label", `${title} · ${kindLabel} · ${meta}`);
        row.classList.toggle("bridge-row-selected", selected);
        row.classList.toggle("bridge-segment-only", technical);
        row.classList.toggle("bridge-row-technical", technical);
        row.dataset.groupId = group.id;
        row.tabIndex = 0;
    }

    function buildTaskRow(row) {
        const thumb = el("span", { className: "bridge-task-thumb", dataset: { rowImage: "1" } });
        const copy = el("div", {
            className: "bridge-task-copy",
            children: [
                el("div", { className: "bridge-task-name" }),
                el("div", {
                    className: "bridge-task-state",
                    children: [
                        el("span"),
                        el("span", { className: "bridge-progress-track", children: [el("span", { className: "bridge-progress-value" })] }),
                        el("span")
                    ]
                }),
                el("div", { className: "bridge-task-meta" }),
                el("div", { className: "bridge-task-detail" }),
                el("div", { className: "bridge-task-path" }),
                el("div", { className: "bridge-task-error" })
            ]
        });
        const actions = el("div", { className: "bridge-task-actions" });
        contact(row, thumb, copy, actions);
    }

    function patchTaskRow(row, task) {
        if (!task) return;
        const busy = state.taskActionBusyKey === task.id || state.taskActionBusyKey === "__all__";
        const desktopAvailable = state.desktopAvailable;
        row.dataset.taskId = task.id;
        row.setAttribute("aria-busy", String(busy));

        const name = row.querySelector(".bridge-task-name");
        if (name) {
            name.textContent = task.title;
            name.title = task.title;
        }
        const stateSpans = row.querySelectorAll(".bridge-task-state > span");
        if (stateSpans[0]) stateSpans[0].textContent = task.statusLabel;
        const progressValue = row.querySelector(".bridge-progress-value");
        if (progressValue) progressValue.style.width = `${task.progress}%`;
        if (stateSpans[2]) stateSpans[2].textContent = `${Math.round(task.progress)}%`;
        if (stateSpans[1]) stateSpans[1].setAttribute("aria-label", `${Math.round(task.progress)}%`);
        const meta = row.querySelector(".bridge-task-meta");
        const metaText = t("processed", { current: task.processed, total: task.total });
        if (meta) meta.textContent = metaText;
        const detail = row.querySelector(".bridge-task-detail");
        if (detail) {
            const detailText = task.detail || "";
            // phaseDetail 与 meta 表达同一件事时只留一行，避免「已处理」重复两行。
            const duplicated = detailText === metaText || /^已处理/.test(detailText);
            detail.textContent = duplicated ? "" : detailText;
            detail.title = duplicated ? "" : detailText;
            detail.hidden = duplicated;
        }
        const path = row.querySelector(".bridge-task-path");
        if (path) {
            path.textContent = task.finalPath ? t("outputLocation", { path: task.finalPath }) : "";
            path.title = task.finalPath || "";
            path.hidden = !task.finalPath;
        }
        const error = row.querySelector(".bridge-task-error");
        if (error) {
            error.textContent = task.error || "";
            error.title = task.error || "";
            error.hidden = !task.error;
        }

        const actions = row.querySelector(".bridge-task-actions");
        if (!actions) return;
        // 行高是固定值（虚拟滚动的前提）：任务行最多 3 个操作按钮，保证
        // 按钮不换行挤掉文案；"打开来源"改由桌面端任务页提供。
        const signature = [
            task.id, task.status, busy ? "1" : "0", desktopAvailable ? "1" : "0",
            task.canOpenOutput ? "1" : "0",
            task.canImportExisting ? "1" : "0", task.canRetry ? "1" : "0",
            state.eagleAvailable === false ? "0" : "1"
        ].join("|");
        if (actions.dataset.signature === signature) return;
        actions.dataset.signature = signature;
        clearChildren(actions);

        if (task.canImportExisting) {
            if (state.eagleAvailable === false) {
                actions.appendChild(el("button", {
                    className: "bridge-small-button",
                    attrs: { type: "button", disabled: "disabled", title: t("eagleOptionalHint") },
                    text: t("eagleUnavailable")
                }));
            } else {
                actions.appendChild(taskActionButton(task.id, "import-task", t("importExisting"), busy));
            }
        }
        if (task.canOpenOutput) actions.appendChild(taskActionButton(task.id, "open-task-folder", t("openFolder"), busy || !desktopAvailable));
        if (task.active) actions.appendChild(taskActionButton(task.id, "stop-task", t("stop"), busy || !desktopAvailable));
        else if (task.canRetry) actions.appendChild(taskActionButton(task.id, "retry-task", t("retry"), busy || !desktopAvailable));
        actions.appendChild(taskActionButton(task.id, "remove-task", t("removeTask"), busy || !desktopAvailable, "bridge-danger-button"));
    }

    function taskActionButton(planId, action, label, disabled, extraClass = "") {
        const attrs = { type: "button", "data-action": action, "data-plan-id": planId };
        if (disabled) attrs.disabled = "disabled";
        return el("button", { className: `bridge-small-button ${extraClass}`.trim(), attrs, text: label });
    }

    // ---------------------------------------------------------------- 候选渲染

    function rebuildGroups() {
        const previousId = state.activeGroupId;
        // 上一轮的「最新一条」按 `newest` 取，不依赖数组位置：默认排序是最新在前，
        // `.at(-1)` 拿到的是最旧的一条。
        const previousLatest = state.groups.reduce((latest, group) => {
            const newest = Number(group?.newest) || 0;
            return !latest || newest > latest.newest ? { id: String(group?.id || ""), newest } : latest;
        }, null);
        const previousLatestId = previousLatest?.id || "";
        const listViewport = root.querySelector(".bridge-list-col .bridge-list-viewport");
        // 首次渲染永远从顶部开始：previousId 为空就不算跟随最新（拿不到视口时
        // `isNearScrollStart` / `isNearScrollEnd` 也一律回 false），不会把初始视口拽走。
        // 跟随判定必须与当前顺序一致：默认「最新在前」时「跟随最新」= 视口贴在顶部；
        // `order === "oldest"` 才是贴底。
        const oldestFirst = state.sortOrder === "oldest";
        const followLatest = Boolean(previousId)
            && previousId === previousLatestId
            && (oldestFirst
                ? logic.isNearScrollEnd(listViewport)
                : logic.isNearScrollStart(listViewport));
        const partition = logic.partitionGroups(
            logic.groupCandidates(state.candidates, { order: state.sortOrder || "newest" }),
            { showSegments: state.showSegments }
        );
        // 搜索是**组级**过滤：选择、草稿与批量勾选仍按未过滤的集合维护，清空搜索后
        // 勾选与当前项都还在；不预先筛原始候选（`filterCandidates` 会丢掉无地址条目）。
        const visibleGroups = partition.visible;
        state.hiddenSegmentCount = partition.hiddenSegmentCount;
        for (const group of visibleGroups) {
            state.selections.set(group.id, logic.createDefaultSelection(group, state.selections.get(group.id)));
            if (!state.drafts.has(group.id)) {
                state.drafts.set(group.id, { outputName: logic.defaultOutputName(group, state.selections.get(group.id)) });
            }
        }
        // 轮播帖子的逐条媒体选择：丢弃本次重建后已不存在的条目（索引/清单变了的情况）。
        const liveMediaKeys = new Set();
        for (const group of visibleGroups) {
            const entries = logic.groupMediaEntries(group);
            if (entries.length <= 1) continue;
            for (const entry of entries) liveMediaKeys.add(mediaSelectionKey(group, entry));
        }
        for (const key of state.mediaSelections.keys()) {
            if (!liveMediaKeys.has(key)) state.mediaSelections.delete(key);
        }
        state.selectedGroupIds = new Set([...state.selectedGroupIds].filter(id => visibleGroups.some(group => (
            group.id === id && !group.segmentOnly && !group.technicalOnly
        ))));
        const query = String(state.searchQuery || "").trim();
        state.groups = query
            ? visibleGroups.filter(group => logic.groupMatchesTextQuery(group, query))
            : visibleGroups;
        state.activeGroupId = followLatest
            ? logic.defaultActiveGroupId(state.groups, "")
            : logic.defaultActiveGroupId(state.groups, previousId);

        // P-101/P-103：由控制器判定"集合是否真的变了"；不变就只原位重绘。
        candidateList.controller?.setItems(state.groups);
        // 候选为空时列表里没有任何行，必须单独给空态（详情列显示占位说明）。
        renderCandidateEmpty();
        // B-206：滚动位置保持——只有跟随最新时才滚到最新那一条所在的一端
        // （最新在前 → 顶部；最旧在前 → 底部）。
        if (followLatest && state.groups.length) {
            requestAnimationFrame(() => {
                if (state.disposed || !listViewport) return;
                listViewport.scrollTop = oldestFirst ? listViewport.scrollHeight : 0;
            });
        }
        patchSidebarTitle();
        renderBatchBar();
        renderListFoot();
        renderInspector();
        renderCandidateFooter();
        patchBadges();
    }

    function patchSidebarTitle() {
        const title = root.querySelector("#bridgeSidebarTitle");
        if (title) {
            title.textContent = t("capturedGroups", { count: state.groups.length });
            title.title = title.textContent;
        }
        const sub = root.querySelector("#bridgeListSub");
        if (sub) {
            sub.textContent = state.hiddenSegmentCount
                ? t("listSubSegments", { count: state.hiddenSegmentCount })
                : (state.groups.length ? "" : t("listSubIdle"));
            sub.hidden = !sub.textContent;
        }
        const batchButton = root.querySelector("#bridgeBatchButton");
        if (batchButton) {
            batchButton.textContent = state.batchMode ? t("exitBatch") : t("batch");
            batchButton.setAttribute("aria-pressed", String(state.batchMode));
            batchButton.classList.toggle("is-on", state.batchMode);
        }
        // 排序 chip：文案随当前顺序切换，`aria-pressed` 反映是否为「最早在前」。
        const sortButton = root.querySelector("#bridgeSortButton");
        if (sortButton) {
            const oldestFirst = state.sortOrder === "oldest";
            sortButton.textContent = oldestFirst ? t("sortOldest") : t("sortNewest");
            sortButton.setAttribute("aria-pressed", String(oldestFirst));
        }
        // 清空 chip：候选为空时禁用。
        const clearButton = root.querySelector("#bridgeClearMediaButton");
        if (clearButton) clearButton.disabled = state.candidates.length === 0;
        patchCaptureNotice();
    }

    /**
     * 列表底部：分片折叠入口（v2：从标题后缀挪到这里，可点开/收起）
     * 与「其它标签页的媒体」（标签页列表 + 一键跳转，不把别的标签页候选混进当前列表）。
     * 两者都没有时整行隐藏，不留空白。
     */
    function renderListFoot() {
        const foot = root.querySelector("#bridgeListFoot");
        if (!foot) return;
        clearChildren(foot);
        const showSegmentsRow = state.showSegments || state.hiddenSegmentCount > 0;
        const otherTabs = Array.isArray(state.otherTabs) ? state.otherTabs : [];
        foot.classList.toggle("has-other-tabs", otherTabs.length > 0);
        foot.hidden = !showSegmentsRow && !otherTabs.length;
        if (foot.hidden) return;
        if (showSegmentsRow) {
            foot.appendChild(el("button", {
                className: "bridge-link",
                attrs: { type: "button" },
                dataset: { action: "toggle-segments" },
                text: state.showSegments
                    ? t("segmentsHide")
                    : t("segmentsShow", { count: state.hiddenSegmentCount })
            }));
        }
        if (otherTabs.length) foot.appendChild(buildOtherTabs(otherTabs));
    }

    /** 「其它标签页的媒体」：每行一个标签页（标题 / 域名 / 候选条数），点击即跳转。 */
    function buildOtherTabs(tabs) {
        const box = el("div", { className: "bridge-other-tabs" });
        box.appendChild(el("div", { className: "bridge-other-tabs-title", text: t("otherTabsTitle") }));
        for (const tab of tabs) {
            box.appendChild(el("button", {
                className: "bridge-other-tab",
                attrs: { type: "button", title: tab.title || tab.domain || "" },
                dataset: {
                    action: "jump-tab",
                    tabId: String(tab.tabId),
                    ...(tab.windowId ? { windowId: String(tab.windowId) } : {})
                },
                children: [
                    el("span", {
                        className: "bridge-other-tab-title",
                        text: tab.title || tab.domain || t("notGrouped")
                    }),
                    el("span", {
                        className: "bridge-other-tab-meta",
                        text: [tab.domain, t("otherTabsCount", { count: tab.count })].filter(Boolean).join(" · ")
                    })
                ]
            }));
        }
        return box;
    }

    /** 捕获已暂停的提示：只在捕获总开关关闭时显示在列表列顶部。 */
    function patchCaptureNotice() {
        const notice = root.querySelector("#bridgeCaptureNotice");
        if (notice) notice.hidden = state.captureEnabled !== false;
    }

    /**
     * 候选列表空态。
     * 连接还在探测时显示“正在读取页面内容…”，否则首屏会先闪一下“暂未发现媒体”，
     * 让人以为没捕获到内容（连接完成后 patchHeader 会再调一次刷新文案）。
     */
    function renderCandidateEmpty() {
        const empty = root.querySelector("#bridgeCandidateEmpty");
        if (!empty) return;
        const isEmpty = state.groups.length === 0;
        empty.hidden = !isEmpty;
        // v2：空态占满整栏——隐藏右列并把双栏收成单栏（参考图「空态」）。
        const split = root.querySelector(".bridge-split");
        if (split) split.classList.toggle("is-empty", isEmpty);
        if (!isEmpty) return;
        // 「搜索无匹配」（候选本身非空）与「暂未发现媒体」是两种状态，文案必须分开。
        const noMatch = Boolean(String(state.searchQuery || "").trim()) && state.candidates.length > 0;
        const loading = !noMatch && state.connection === "checking";
        clearChildren(empty);
        contact(empty,
            el("div", { className: "bridge-empty-icon", attrs: { "aria-hidden": "true" } }),
            el("h2", { text: noMatch ? t("searchNoMatch") : loading ? t("loadingMedia") : t("noMedia") }),
            el("p", { text: noMatch ? t("searchNoMatchBody") : loading ? t("loadingMediaBody") : t("noMediaBody") }),
            noMatch
                ? el("button", {
                    className: "bridge-small-button",
                    attrs: { type: "button", "data-action": "clear-search" },
                    text: t("searchClear")
                })
                : el("button", {
                    className: "bridge-small-button",
                    attrs: { type: "button", "data-action": "refresh" },
                    text: t("refresh")
                }));
    }

    function renderBatchBar() {
        const bar = root.querySelector("#bridgeBatchBar");
        if (!bar) return;
        bar.hidden = !state.batchMode;
        if (!state.batchMode) {
            clearChildren(bar);
            bar.dataset.signature = "";
            return;
        }
        const count = state.selectedGroupIds.size;
        const signature = `${count}|${state.busy ? 1 : 0}`;
        if (bar.dataset.signature === signature) return;
        bar.dataset.signature = signature;
        clearChildren(bar);
        bar.appendChild(el("span", { className: "bridge-batch-count", dataset: { batchCount: "1" }, text: t("batchSelected", { count }) }));
        for (const [action, label] of [
            ["select-all", t("selectAll")],
            ["invert", t("invert")],
            ["copy", t("copySelected")]
        ]) {
            bar.appendChild(el("button", {
                className: "bridge-chip-button",
                attrs: { type: "button", "data-batch-action": action, ...(action === "copy" && !count ? { disabled: "disabled" } : {}) },
                text: label
            }));
        }
    }

    function renderCandidateFooter() {
        const footer = root.querySelector("#bridgeCandidateFooter");
        if (!footer) return;
        const delivery = logic.deliveryCapabilities(state);
        // 同详情面板：探测期间不显示「请先启动留底桌面端」，按钮仍按不可下载禁用。
        const desktopUnavailable = !delivery.canDownload && state.connection !== "checking";
        const group = activeGroup();
        const selection = state.selections.get(group?.id);
        // 轮播帖子：底部主按钮变成「全部下载（N）」，单个视频的按钮在详情面板里。
        const mediaEntries = group ? logic.groupMediaEntries(group) : [];
        const multiMedia = mediaEntries.length > 1;
        // 04 §2.3.2：协议不匹配时禁用依赖新协议的动作，并明示原因，不得静默。
        const blocked = !delivery.canDownload || protocolMismatch();
        const picked = state.selectedGroupIds.size;
        const validation = multiMedia || state.batchMode
            ? { ok: true }
            : blocked
                ? { ok: false }
                : logic.validateSelection(group, selection, { desktopAvailable: true });
        const disabled = !validation.ok || state.busy;
        const signature = [
            state.batchMode ? `batch:${picked}` : "",
            group?.id || "", disabled ? "1" : "0", state.busy ? "1" : "0",
            delivery.preferLocal ? "local" : delivery.canImport ? "eagle" : "none",
            protocolMismatch() ? "proto" : "ok",
            multiMedia ? `multi:${mediaEntries.length}` : "single"
        ].join("|");
        if (footer.dataset.signature === signature) return;
        footer.dataset.signature = signature;
        clearChildren(footer);

        // 批量：右栏底部只有一个主按钮（列表底栏只留全选/反选/复制）。
        if (state.batchMode) {
            footer.hidden = false;
            footer.appendChild(el("button", {
                className: "bridge-primary-button",
                attrs: {
                    type: "button",
                    "data-batch-action": "select-all-local",
                    ...(picked && !state.busy ? {} : { disabled: "disabled" })
                },
                text: picked ? t("batchDownload", { count: picked }) : t("batchEmpty")
            }));
            footer.appendChild(el("p", { className: "bridge-legal-note", text: t("batchHint") }));
            return;
        }
        if (!group) {
            footer.hidden = true;
            return;
        }
        footer.hidden = false;
        if (multiMedia) {
            footer.appendChild(el("button", {
                className: "bridge-primary-button",
                attrs: {
                    type: "button",
                    "data-action": "media-download-all",
                    ...(blocked || state.busy ? { disabled: "disabled" } : {})
                },
                text: t("downloadAll", { n: mediaEntries.length })
            }));
            const mediaNote = protocolMismatch() ? t("protocolMismatch", { expected: EXPECTED_API_PROTOCOL, actual: state.apiProtocol })
                : desktopUnavailable ? t("desktopUnavailableHint")
                    : delivery.preferLocal ? t("eagleOptionalHint") : "";
            if (mediaNote) footer.appendChild(el("p", { className: "bridge-legal-note", text: mediaNote }));
            return;
        }

        const primary = el("button", {
            className: "bridge-primary-button",
            attrs: {
                type: "button",
                "data-action": delivery.preferLocal ? "download-local" : "download-eagle",
                ...(disabled ? { disabled: "disabled" } : {})
            },
            text: delivery.preferLocal ? t("downloadToComputer") : t("downloadToEagle")
        });
        const secondary = el("button", {
            className: "bridge-secondary-button",
            attrs: { type: "button", "data-action": "download-local", ...(disabled || delivery.preferLocal ? { disabled: "disabled" } : {}) },
            text: t("downloadToComputer")
        });
        if (delivery.preferLocal) secondary.hidden = true;
        contact(footer, primary, secondary);

        const note = protocolMismatch() ? t("protocolMismatch", { expected: EXPECTED_API_PROTOCOL, actual: state.apiProtocol })
            : desktopUnavailable ? t("desktopUnavailableHint")
                : delivery.preferLocal ? t("eagleOptionalHint") : "";
        if (note) footer.appendChild(el("p", { className: "bridge-legal-note", text: note }));
    }

    function renderBatchInspector(inspector) {
        // 批量面板整块重建：必须先清掉详情面板的签名——否则「看单条详情 A → 进批量 →
        // 退出批量且 A 仍是当前项」时 renderInspector 命中旧签名直接 return，批量列表残留。
        inspector.dataset.signature = "";
        // 每次勾选都会整块重建：重建前记下滚动位置、重建后恢复，否则右侧列表每次都弹回顶部。
        const previousScrollTop = inspector.scrollTop;
        const previousListScrollTop = inspector.querySelector(".bridge-batch-list")?.scrollTop || 0;
        const restoreScroll = () => {
            inspector.scrollTop = previousScrollTop;
            const batchList = inspector.querySelector(".bridge-batch-list");
            if (batchList) batchList.scrollTop = previousListScrollTop;
        };
        clearChildren(inspector);
        const picked = state.groups.filter(group => state.selectedGroupIds.has(group.id));
        inspector.appendChild(el("h2", { className: "bridge-detail-title", text: t("batchTitleText") }));
        inspector.appendChild(el("p", {
            className: "bridge-detail-meta",
            text: picked.length ? t("batchSelected", { count: picked.length }) : t("batchEmpty")
        }));
        if (!picked.length) {
            inspector.appendChild(el("p", { className: "bridge-legal-note", text: t("batchHint") }));
            restoreScroll();
            return;
        }
        const list = el("div", { className: "bridge-batch-list" });
        for (const group of picked) {
            const entries = logic.groupMediaEntries(group);
            const selection = state.selections.get(group.id);
            const thumb = el("img", {
                className: "bridge-batch-thumb",
                attrs: { src: logic.rowThumbUrl(group) || asset(FALLBACK_ICON), alt: "" }
            });
            // 封面可能是远端地址；失败时退回本地占位图，避免出现浏览器的破图图标。
            thumb.addEventListener("error", () => {
                if (thumb.dataset.fallback === "1") return;
                thumb.dataset.fallback = "1";
                thumb.src = asset(FALLBACK_ICON);
            });
            list.appendChild(el("div", {
                className: "bridge-batch-row",
                children: [
                    thumb,
                    el("div", {
                        className: "bridge-batch-copy",
                        children: [
                            el("div", { className: "bridge-batch-name", text: group.title || t("notGrouped") }),
                            el("div", {
                                className: "bridge-batch-meta",
                                text: entries.length > 1
                                    ? t("batchVideos", { count: entries.length })
                                    : logic.groupSummary(group, selection)
                            })
                        ]
                    })
                ]
            }));
        }
        contact(inspector, list);
        restoreScroll();
    }

    function renderInspector() {
        const inspector = root.querySelector("#bridgeInspector");
        if (!inspector) return;
        if (state.batchMode) {
            renderBatchInspector(inspector);
            return;
        }
        const group = activeGroup();
        // 详情抽屉的标题行同时是开关：显示当前候选项，收起时也能点开。
        const summaryText = root.querySelector("#bridgeInspectorSummaryText");
        if (summaryText) {
            const summaryLabel = group ? `${t("selectVersion")} · ${group.title}` : t("noMedia");
            summaryText.textContent = summaryLabel;
            // 抽屉标题行只显示两行，长标题的全文仍可通过悬停查看（09 §5 长文本）。
            summaryText.title = summaryLabel;
        }
        if (!group) {
            inspector.dataset.signature = "";
            clearChildren(inspector);
            inspector.appendChild(el("div", {
                className: "bridge-empty-state",
                children: [
                    el("h2", { text: t("noMedia") }),
                    el("p", { text: t("noMediaBody") })
                ]
            }));
            return;
        }
        const selection = state.selections.get(group.id);
        // 轮播帖子（一个帖子多个视频）：详情面板换成「帖子内视频」列表，每个视频
        // 各自一份 selection / 文件名；组级选择会把不同视频的音轨混进同一个计划。
        const mediaEntries = logic.groupMediaEntries(group);
        const multiMedia = mediaEntries.length > 1;
        // 清单档位先于其它字段就绪：reconcile 可能把越界档位回退成「自动」，
        // 这样默认文件名、meta 摘要和下拉选中项读到的都是同一个值。
        const qualityOptions = !multiMedia && selection?.mode === "manifest" ? manifestQualityOptionsFor(group, selection) : [];
        const draft = state.drafts.get(group.id) || { outputName: logic.defaultOutputName(group, selection) };
        const delivery = logic.deliveryCapabilities(state);
        // 探测未完成时不能断言「桌面端未连接」：候选快照先到就会先画一次错误框，
        // 探针回来后 refreshConnection() 会重绘——探测期间不显示这句，避免每次开弹窗闪一次。
        const desktopUnavailable = !delivery.canDownload && state.connection !== "checking";
        const validation = desktopUnavailable
            ? { ok: false, message: t("desktopUnavailableHint") }
            : multiMedia ? { ok: true } : logic.validateSelection(group, selection, { desktopAvailable: true });
        const outputValidation = multiMedia ? { ok: true } : logic.normalizeOutputName(draft.outputName);
        const effective = validation.ok && !outputValidation.ok
            ? { ok: false, message: outputValidation.message || t("invalidOutputName") }
            : validation;

        // 无限流（IG 首页）里候选每秒都在增长，rebuildGroups 会频繁调用 renderInspector。
        // 内容没变就整块跳过：否则轮播帖的「视频 1/N」列表每帧被重建，滚动位置回到顶部
        // （用户实测：往下滑一直弹回最上面）。
        const mediaSelections = multiMedia
            ? mediaEntries.map(entry => JSON.stringify(mediaSelectionFor(group, entry)))
            : [];
        const signature = JSON.stringify([
            group.id, group.title, group.duration, group.playbackQuality, group.sourceDomain,
            selection, draft.outputName, multiMedia, mediaSelections,
            qualityOptions.map(option => option.value),
            delivery.preferLocal, delivery.canDownload, delivery.canImport,
            effective.ok, effective.message || "",
            protocolMismatch() ? "proto" : "ok", state.connection,
            // 封面来源本身也是渲染结果的一部分：`requestPreviewFrame()` 拿到帧后只调
            // `renderInspector()`，帧地址与封面地址不进签名的话签名相同、直接 return，
            // 没有 http 封面的候选详情里就永远是占位图。
            cachedPreviewFrame(group.groupKey),
            logic.rowThumbUrl(group), String(group.thumbnailUrl || "")
        ]);
        if (inspector.dataset.signature === signature && inspector.childElementCount) return;
        inspector.dataset.signature = signature;
        const previousScrollTop = inspector.scrollTop;
        const previousMediaScrollTop = inspector.querySelector(".bridge-media-list")?.scrollTop || 0;
        const restoreScroll = () => {
            inspector.scrollTop = previousScrollTop;
            const mediaList = inspector.querySelector(".bridge-media-list");
            if (mediaList) mediaList.scrollTop = previousMediaScrollTop;
        };

        // 检查器不是列表容器，也不在候选列表的祖先链上——它可以整体重绘。
        // 列表区域的唯一渲染纪律见 P-102。
        clearChildren(inspector);
        if (group.segmentOnly || group.technicalOnly) {
            inspector.appendChild(el("div", {
                className: "bridge-segment-inspector",
                attrs: { role: "status" },
                children: [
                    el("div", { className: "bridge-segment-glyph", text: t("technicalResource") }),
                    el("div", {
                        children: [
                            el("h2", { text: t("segmentOnlyTitle") }),
                            el("p", { text: effective.message || "" })
                        ]
                    })
                ]
            }));
            restoreScroll();
            return;
        }

        const selected = logic.selectedCandidates(group, selection);
        const duration = logic.formatDuration(group.duration);
        const source = [
            group.sourceDomain,
            duration,
            group.playbackQuality ? t("currentQuality", { quality: group.playbackQuality }) : ""
        ].filter(Boolean).join(" · ");

        // 双轨（视频+音频）分组要多一个音轨下拉，预览块压矮一点让字段放得下（v2 布局）。
        const compactPreview = !multiMedia && selected.length > 1;
        inspector.appendChild(el("figure", {
            className: compactPreview
                ? "bridge-inspector-preview is-compact"
                : "bridge-inspector-preview",
            children: [
                // 详见 `inspectorMedia()`：http 封面 / 按需预览帧 / 占位块三选一。
                // 旧版在这里无条件渲染 `<img src=候选封面 alt=标题>`，加载失败就被浏览器
                // 画成"白框 + 标题文字"（用户截图里的详情面板）；现在任何分支都不带 `alt` 文字。
                inspectorMedia(group),
                el("span", {
                    className: "bridge-preview-badge",
                    text: multiMedia ? t("mediaListTitle", { n: mediaEntries.length }) : logic.groupKindLabel(group)
                }),
                ...(duration ? [el("figcaption", { className: "bridge-preview-duration", text: duration })] : [])
            ]
        }));
        inspector.appendChild(el("h2", { className: "bridge-inspector-title", text: group.title, attrs: { title: group.title } }));
        inspector.appendChild(el("div", {
            className: "bridge-inspector-meta",
            children: [
                el("span", { text: source || t("candidates") }),
                el("span", { text: "·" }),
                el("span", { text: multiMedia ? t("mediaListTitle", { n: mediaEntries.length }) : logic.groupSummary(group, selection) })
            ]
        }));
        // 轮播帖子：列表 + 逐条/全部下载；单条媒体的界面路径完全不变。
        if (multiMedia) {
            inspector.appendChild(buildMediaList(group, mediaEntries));
            inspector.appendChild(el("p", { className: "bridge-legal-note", text: t("legal") }));
            restoreScroll();
            return;
        }
        for (const field of buildSelectionFields(group, selection, { qualityOptions })) inspector.appendChild(field);

        // v2：不再在详情里重复一段"将在本机下载…"的说明（底栏已有同样的话）；
        // 只有桌面端不可用时才需要在这里说明原因。
        if (desktopUnavailable) {
            inspector.appendChild(el("p", { className: "bridge-legal-note", text: t("desktopUnavailableHint") }));
        }
        if (!effective.ok) {
            inspector.appendChild(el("div", {
                className: "bridge-field-error",
                attrs: { role: "alert" },
                text: effective.message || ""
            }));
        }

        inspector.appendChild(el("label", {
            className: "bridge-field",
            children: [
                el("span", {
                    className: "bridge-field-label",
                    children: [
                        el("span", { text: t("filename") }),
                        // 复制真实地址：以前藏在「技术信息」里，抽屉里那一段会把画质/文件名挤出可视区。
                        el("button", {
                            className: "bridge-link bridge-field-action",
                            attrs: { type: "button", "data-candidate-action": "copy" },
                            text: t("copyLink")
                        })
                    ]
                }),
                el("input", {
                    className: "bridge-field-input",
                    attrs: { maxlength: "160", value: draft.outputName },
                    dataset: { draft: "outputName" }
                })
            ]
        }));
        // 技术要求块只在有字幕轨时出现：没有字幕轨它只剩地址清单，
        // 既占详情高度又不影响下载决策（用户实测里它把字段挤出可视区）。
        const technical = buildTechnicalDetails(group, selected);
        if (technical) inspector.appendChild(technical);
        inspector.appendChild(el("p", { className: "bridge-legal-note", text: t("legal") }));
        restoreScroll();
    }

    function selectedManifest(group, selection) {
        if (!group || selection?.mode !== "manifest") return null;
        return (group.manifests || []).find(item => item.id === selection.manifestId)
            || (group.manifests || [])[0]
            || null;
    }

    /**
     * 按一组候选里的清单读真实档位，并把选中档位回退到合法值（组级与轮播逐条共用）。
     *
     * 首次调用发起一次只读 fetch（loader 内按清单地址缓存/去重），返回 [] 表示"还没读到/
     * 读不到"——界面此时与「没有清晰度选择」的旧版完全一致，不占位、不报错、不阻塞下载。
     * 读完后由调用方传入的 `onLoaded` 重绘各自范围（组级重绘详情面板+底栏，逐条只重绘面板）。
     */
    function manifestQualityOptionsFrom(manifests, selection, onLoaded) {
        if (selection?.mode !== "manifest") return [];
        const list = (Array.isArray(manifests) ? manifests : []).filter(Boolean);
        const manifest = list.find(item => item.id === selection.manifestId) || list[0] || null;
        const url = String(manifest?.url || "");
        if (!/^https?:\/\//i.test(url)) return [];
        const loaded = manifestVariantLoader.peek(url);
        if (loaded === null) {
            manifestVariantLoader.load(url, manifest.kind).then(qualityOptions => {
                // 读不到档位（失败/超时/超限/零变体）就静默降级：没有下拉，也不提示。
                if (state.disposed || state.view !== "candidates" || !qualityOptions.length) return;
                onLoaded();
            });
            return [];
        }
        // 已选档位必须落在真实清单里，否则回「自动」：后端按高度精确选流、匹配不到
        // 不降级，旧档位会让整单报 manifest_no_matching_stream；空列表（读不到档位）
        // 同理——切过清单后旧档位一定不属于新清单。
        const allowed = logic.allowedManifestQuality(selection.quality, loaded);
        if (allowed !== selection.quality) selection.quality = allowed;
        return loaded;
    }

    /** 组级清单档位：加载完成后只重绘详情面板与底栏（不能整体重绘列表）。 */
    function manifestQualityOptionsFor(group, selection) {
        const manifest = selectedManifest(group, selection);
        return manifestQualityOptionsFrom(manifest ? [manifest] : [], selection, () => {
            const current = activeGroup();
            if (!current || current.id !== group.id) return;
            const currentSelection = state.selections.get(current.id);
            if (currentSelection?.mode !== "manifest") return;
            if (String(selectedManifest(current, currentSelection)?.url || "") !== String(manifest?.url || "")) return;
            state.selections.set(group.id, currentSelection);
            renderInspector();
            renderCandidateFooter();
        });
    }

    // 提交给桌面端的顶层 qualityLabel：只有清单模式带档位；且必须落在已读到的真实
    // 变体里（读取完成前不可能有值，这里防的是清单刷新后档位失效）。
    function manifestQualityLabelFor(group, selection) {
        if (selection?.mode !== "manifest") return "";
        const quality = logic.planQualityLabel(selection.mode, selection.quality);
        if (!quality) return "";
        const manifest = selectedManifest(group, selection);
        const loaded = manifest ? manifestVariantLoader.peek(String(manifest.url || "")) : null;
        return loaded ? logic.allowedManifestQuality(quality, loaded) : "";
    }

    /**
     * 轮播帖子逐条媒体的清单清晰度档位。
     * 与 `manifestQualityOptionsFor` 同一套 loader / 回退规则，只是清单来自该条目
     * 自己的 items（一个帖子里的多个视频各有各的清单），读完后只重绘详情面板。
     */
    function manifestQualityOptionsForMediaEntry(entry, selection) {
        const items = Array.isArray(entry?.items) ? entry.items : [];
        const manifests = items.filter(item => logic.isManifest(item));
        return manifestQualityOptionsFrom(manifests, selection, renderInspector);
    }

    function mediaSelectionKey(group, entry) {
        return `${group?.id || ""}::media:${entry?.index || 1}`;
    }

    /**
     * 某个条目自己的 selection（用户改过的清晰度/版本要跨重绘保留）。
     * 候选刷新后旧 id 可能已不存在——引用失效就退回该条目的默认选择，避免建计划时才报错。
     */
    function mediaSelectionFor(group, entry) {
        const stored = state.mediaSelections.get(mediaSelectionKey(group, entry));
        const availableIds = new Set((entry?.items || []).map(item => item.id));
        const referenced = stored
            ? [stored.videoId, stored.audioId, stored.directId, stored.manifestId].filter(Boolean)
            : [];
        if (stored && referenced.every(id => availableIds.has(id))) return stored;
        const selection = logic.defaultSelectionForMedia(group, entry);
        state.mediaSelections.set(mediaSelectionKey(group, entry), selection);
        return selection;
    }

    function buildMediaRow(group, entry) {
        const selection = mediaSelectionFor(group, entry);
        const qualityOptions = selection.mode === "manifest"
            ? manifestQualityOptionsForMediaEntry(entry, selection)
            : [];
        const thumb = el("div", {
            className: "bridge-media-thumb",
            attrs: { "aria-hidden": "true" },
            text: entry.thumbnailUrl ? "" : t("mediaThumb")
        });
        if (entry.thumbnailUrl) {
            const image = el("img", { attrs: { src: entry.thumbnailUrl, alt: "" } });
            image.addEventListener("error", () => {
                image.remove();
                if (!thumb.textContent) thumb.textContent = t("mediaThumb");
            });
            thumb.appendChild(image);
        }

        const metaParts = [];
        const duration = logic.formatDuration(entry.duration);
        if (duration) metaParts.push(duration);
        if (entry.size > 0) metaParts.push(logic.formatBytes(entry.size));

        const actions = el("div", { className: "bridge-media-actions" });
        if (qualityOptions.length) {
            const select = el("select", {
                className: "bridge-field-select bridge-media-quality",
                dataset: { mediaSelection: "quality", mediaIndex: String(entry.index) }
            });
            select.appendChild(optionEl("", !selection.quality, t("autoQuality")));
            for (const option of qualityOptions) {
                select.appendChild(optionEl(option.value, selection.quality === option.value, option.label));
            }
            actions.appendChild(select);
        }
        actions.appendChild(el("button", {
            className: "bridge-small-button",
            attrs: {
                type: "button",
                "data-media-action": "download-one",
                "data-media-index": String(entry.index),
                ...(state.busy ? { disabled: "disabled" } : {})
            },
            text: t("downloadThis")
        }));

        return el("div", {
            className: "bridge-media-row",
            dataset: { mediaIndex: String(entry.index) },
            children: [
                thumb,
                el("div", {
                    className: "bridge-media-copy",
                    children: [
                        el("span", {
                            className: "bridge-media-name",
                            text: t("mediaItem", { index: entry.index, total: entry.total }),
                            attrs: { title: entry.title || "" }
                        }),
                        metaParts.length
                            ? el("span", { className: "bridge-media-meta", text: metaParts.join(" · ") })
                            : null
                    ]
                }),
                actions
            ]
        });
    }

    /** 详情面板里的「帖子内视频」列表：只在轮播（>1 条）时出现，不进候选虚拟列表。
     * 「全部下载」固定在底栏，这里只列逐条视频与各自的画质/下载，避免同一屏两个主按钮。 */
    function buildMediaList(group, entries) {
        const rows = el("div", { className: "bridge-media-list" });
        for (const entry of entries) rows.appendChild(buildMediaRow(group, entry));
        return el("div", {
            className: "bridge-media-block",
            children: [
                el("div", {
                    className: "bridge-media-list-head",
                    children: [
                        el("span", { className: "bridge-field-label", text: t("mediaListTitle", { n: entries.length }) }),
                        el("span", { className: "bridge-media-list-hint", text: t("mediaListHint") })
                    ]
                }),
                rows
            ]
        });
    }

    function optionEl(value, selected, label) {
        const attrs = { value };
        if (selected) attrs.selected = "selected";
        return el("option", { attrs, text: label });
    }

    function buildSelectionFields(group, selection, options = {}) {
        const fields = [];
        if (selection.mode === "tracks") {
            if (group.videos.length) {
                const select = el("select", { className: "bridge-field-select", dataset: { selection: "videoId" } });
                group.videos.forEach((item, index) => select.appendChild(optionEl(item.id, selection.videoId === item.id, logic.videoLabel(item, index === 0))));
                fields.push(el("label", {
                    className: "bridge-field",
                    children: [el("span", { className: "bridge-field-label", text: t("selectVersion") }), select]
                }));
            }
            if (group.audios.length) {
                const select = el("select", { className: "bridge-field-select", dataset: { selection: "audioId" } });
                select.appendChild(optionEl("", !selection.audioId, t("noAudio")));
                for (const item of group.audios) select.appendChild(optionEl(item.id, selection.audioId === item.id, logic.audioLabel(item)));
                fields.push(el("label", {
                    className: "bridge-field",
                    children: [el("span", { className: "bridge-field-label", text: t("audio") }), select]
                }));
            }
            return fields;
        }
        if (selection.mode === "manifest") {
            if (group.manifests.length > 1) {
                const select = el("select", { className: "bridge-field-select", dataset: { selection: "manifestId" } });
                for (const item of group.manifests) select.appendChild(optionEl(item.id, selection.manifestId === item.id, logic.manifestLabel(item)));
                fields.push(el("label", {
                    className: "bridge-field",
                    children: [el("span", { className: "bridge-field-label", text: t("uploadVersion") }), select]
                }));
            }
            // 清晰度下拉只列**真实清单里存在**的档位（读取失败就没有这个下拉），
            // 首项「自动」= 空值 = 不声明高度，交给桌面端取最高画质。
            const qualityOptions = Array.isArray(options.qualityOptions) ? options.qualityOptions : [];
            if (qualityOptions.length) {
                const select = el("select", { className: "bridge-field-select", dataset: { selection: "quality" } });
                select.appendChild(optionEl("", !selection.quality, t("autoQuality")));
                for (const option of qualityOptions) select.appendChild(optionEl(option.value, selection.quality === option.value, option.label));
                fields.push(el("label", {
                    className: "bridge-field",
                    children: [el("span", { className: "bridge-field-label", text: t("quality") }), select]
                }));
            }
            return fields;
        }
        if (selection.mode === "resolver") {
            fields.push(el("div", {
                className: "bridge-field",
                children: [
                    el("span", { className: "bridge-field-label", text: t("selectVersion") }),
                    el("div", { className: "bridge-selection-summary", text: logic.directLabel(group.resolvers[0], true) })
                ]
            }));
            return fields;
        }
        const directItems = group.items.filter(item => !item.drm);
        if (!directItems.length) return fields;
        if (directItems.length === 1) {
            fields.push(el("div", {
                className: "bridge-field",
                children: [
                    el("span", { className: "bridge-field-label", text: t("selectVersion") }),
                    el("div", { className: "bridge-selection-summary", text: logic.directLabel(directItems[0], true) })
                ]
            }));
            return fields;
        }
        const select = el("select", { className: "bridge-field-select", dataset: { selection: "directId" } });
        directItems.forEach((item, index) => select.appendChild(optionEl(item.id, selection.directId === item.id, logic.directLabel(item, index === 0))));
        fields.push(el("label", {
            className: "bridge-field",
            children: [el("span", { className: "bridge-field-label", text: t("selectVersion") }), select]
        }));
        return fields;
    }

    function buildTechnicalDetails(group, selected) {
        // 没有字幕轨就不渲染：地址清单对下载决策没帮助，反而把画质/文件名挤出可视区。
        if (!group.subtitles.length) return null;
        const details = el("details", { className: "bridge-advanced" });
        details.appendChild(el("summary", { text: t("technicalInfo") }));
        const body = el("div", { className: "bridge-advanced-body" });
        const selection = state.selections.get(group.id);

        const list = el("div", {
            className: "bridge-subtitle-list",
            children: [el("span", { className: "bridge-field-label", text: t("subtitles") })]
        });
        for (const item of group.subtitles) {
            const checkbox = el("input", {
                attrs: { type: "checkbox", ...((selection.subtitleIds || []).includes(item.id) ? { checked: "checked" } : {}) },
                dataset: { subtitleId: item.id }
            });
            list.appendChild(el("label", {
                className: "bridge-check-row",
                children: [checkbox, el("span", { text: item.language || item.label || item.name || item.extension.toUpperCase() })]
            }));
        }
        body.appendChild(list);
        details.appendChild(body);
        return details;
    }

    // ---------------------------------------------------------------- 任务渲染

    function renderTaskHeader() {
        const actions = root.querySelector("#bridgeTaskActions");
        if (!actions) return;
        const delivery = logic.deliveryCapabilities(state);
        const busy = Boolean(state.taskActionBusyKey);
        const signature = `${delivery.canDownload ? 1 : 0}|${busy ? 1 : 0}`;
        if (actions.dataset.signature === signature) return;
        actions.dataset.signature = signature;
        clearChildren(actions);
        const disabled = !delivery.canDownload || busy;
        actions.appendChild(el("button", {
            className: "bridge-small-button",
            attrs: { type: "button", "data-action": "refresh-tasks", ...(disabled ? { disabled: "disabled" } : {}) },
            text: t("refreshTasks")
        }));
        actions.appendChild(el("button", {
            className: "bridge-small-button bridge-danger-button",
            attrs: { type: "button", "data-action": "clear-tasks", ...(disabled ? { disabled: "disabled" } : {}) },
            text: t("clearTasks")
        }));
    }

    function renderTasks() {
        invalidateTaskViews();
        const tasks = taskViews();
        taskList.controller?.setItems(tasks);
        const warning = root.querySelector("#bridgeSyncWarning");
        if (warning) {
            warning.textContent = state.taskSyncError || "";
            warning.hidden = !state.taskSyncError;
        }
        const list = root.querySelector("#bridgeTaskList");
        if (list) list.dataset.empty = tasks.length ? "false" : "true";
        if (list && !tasks.length) {
            // 空态不进入虚拟列表：只在容器里放一个提示节点，任务出现时移除。
            if (!list.querySelector(".bridge-task-empty")) {
                list.appendChild(el("div", { className: "bridge-task-empty bridge-empty-state", children: [el("h2", { text: t("noTasks") })] }));
            }
        } else {
            list?.querySelector(".bridge-task-empty")?.remove();
        }
        renderTaskHeader();
    }

    // ---------------------------------------------------------------- 设置渲染

    function settingsRow(name, hint, control, infoText = "") {
        const nameLine = el("span", { className: "bridge-setting-name", text: name });
        if (infoText) {
            const icon = el("span", {
                className: "bridge-info",
                attrs: { tabindex: "0", role: "button", "aria-label": infoText },
                dataset: { tooltip: infoText }
            });
            icon.appendChild(infoIcon());
            nameLine.appendChild(icon);
        }
        return el("div", {
            className: "bridge-setting-row",
            children: [
                el("span", {
                    className: "bridge-setting-copy",
                    children: [nameLine, el("span", { className: "bridge-setting-hint", text: hint })]
                }),
                control
            ]
        });
    }

    /**
     * 开关被后台拒绝或出错时强制重绘：签名没变时 `renderSettings` 会整块跳过，
     * 控件会停在用户刚点过的位置上，与真实状态不符。
     */
    function repaintSettings() {
        const body = root.querySelector("#bridgeSettingsBody");
        if (body) body.dataset.signature = "";
        renderSettings();
    }

    function renderSettings() {
        const body = root.querySelector("#bridgeSettingsBody");
        if (!body) return;
        // 内容签名覆盖所有会改变渲染结果的字段：`refreshConnection` 每次探测都调这里，
        // 但结果没变时整块重绘只会打断用户正在点的开关/正在看的 ⓘ。签名未变且已有内容
        // 就直接跳过，签名变了才重绘（渲染结果本身不变）。
        const signature = JSON.stringify([
            state.connection, state.desktopAvailable, state.desktopVersion, state.port,
            state.apiProtocol, state.eagleAvailable, state.browserDownloadMode, state.modeBusy,
            state.showSegments, state.debugCapture, state.debugCaptureBusy,
            state.captureEnabled, state.sidePanel
        ]);
        if (body.dataset.signature === signature && body.childElementCount) return;
        body.dataset.signature = signature;
        // 重绘会替换掉 ⓘ 锚点，锚点消失时 mouseout 不会触发——先把气泡收掉，
        // 否则设置每刷新一次就多留一个气泡（用户实测：一直挂着不消失）。
        hideTooltip();
        clearChildren(body);
        const connectionLabel = state.connection === "connected" ? t("desktopStatus")
            : state.connection === "checking" ? t("desktopStatusChecking") : t("desktopStatusOffline");

        // 分组 1：连接
        body.appendChild(el("h2", { className: "bridge-sect", text: t("settingsGroupConnection") }));
        body.appendChild(settingsRow(
            t("desktopAddress"),
            state.desktopAvailable && state.desktopVersion
                ? t("desktopAddressHint", { version: state.desktopVersion, port: state.port || "—" })
                : t("desktopRowHint"),
            el("span", {
                className: "bridge-pill",
                dataset: { state: state.connection },
                text: connectionLabel
            })
        ));
        // 04 §2.3.2：协议不匹配必须明示，不得静默。
        if (protocolMismatch()) {
            body.appendChild(el("p", {
                className: "bridge-sync-warning",
                attrs: { role: "alert" },
                text: t("protocolMismatch", { expected: EXPECTED_API_PROTOCOL, actual: state.apiProtocol })
            }));
        }
        if (!state.desktopAvailable) {
            body.appendChild(el("div", {
                className: "bridge-connect-box",
                children: [
                    el("p", { text: t("desktopNotFoundBody") }),
                    el("button", {
                        className: "bridge-primary-button",
                        attrs: { type: "button", "data-action": "connect" },
                        text: t("connect")
                    })
                ]
            }));
        }
        body.appendChild(settingsRow(
            "Eagle",
            t("eagleRowHint"),
            el("span", {
                className: "bridge-setting-inline",
                children: [
                    el("span", {
                        className: "bridge-pill",
                        dataset: { state: state.eagleAvailable === true ? "connected" : "offline" },
                        text: state.eagleAvailable === true ? t("eagleStatusOn") : t("eagleStatusOff")
                    }),
                    el("button", {
                        className: "bridge-small-button",
                        attrs: { type: "button", "data-action": "eagle-check" },
                        text: t("eagleCheck")
                    })
                ]
            })
        ));

        // 分组 2：下载与命名
        body.appendChild(el("h2", { className: "bridge-sect", text: t("settingsGroupDownload") }));
        body.appendChild(settingsRow(
            t("browserDownloadMode"),
            t("browserDownloadModeHint"),
            el("span", {
                className: "bridge-switch",
                children: [el("input", {
                    attrs: {
                        type: "checkbox",
                        role: "switch",
                        "data-setting": "browserDownloadMode",
                        ...(state.browserDownloadMode ? { checked: "checked" } : {}),
                        ...(state.desktopAvailable && !state.modeBusy ? {} : { disabled: "disabled" })
                    }
                })]
            }),
            t("browserDownloadModeInfo")
        ));
        body.appendChild(settingsRow(
            t("showSegments"),
            t("showSegmentsHint"),
            el("span", {
                className: "bridge-switch",
                children: [el("input", {
                    attrs: {
                        type: "checkbox",
                        role: "switch",
                        "data-setting": "showSegments",
                        ...(state.showSegments ? { checked: "checked" } : {})
                    }
                })]
            })
        ));
        body.appendChild(settingsRow(
            t("filename"),
            t("fileNameRuleHint"),
            el("span", { className: "bridge-setting-value", text: t("fileNameRule") })
        ));

        // 分组 3：捕获与窗口
        body.appendChild(el("h2", { className: "bridge-sect", text: t("settingsGroupCapture") }));
        body.appendChild(settingsRow(
            t("captureEnabled"),
            t("captureEnabledHint"),
            el("span", {
                className: "bridge-switch",
                children: [el("input", {
                    attrs: {
                        type: "checkbox",
                        role: "switch",
                        "data-setting": "captureEnabled",
                        ...(state.captureEnabled ? { checked: "checked" } : {})
                    }
                })]
            }),
            t("captureEnabledInfo")
        ));
        body.appendChild(settingsRow(
            t("sidePanel"),
            t("sidePanelHint"),
            el("span", {
                className: "bridge-switch",
                children: [el("input", {
                    attrs: {
                        type: "checkbox",
                        role: "switch",
                        "data-setting": "sidePanel",
                        ...(state.sidePanel ? { checked: "checked" } : {})
                    }
                })]
            }),
            t("sidePanelInfo")
        ));
        body.appendChild(settingsRow(
            t("sidePanelWindow"),
            t("openSidePanelHint"),
            el("button", {
                className: "bridge-small-button",
                attrs: { type: "button", "data-action": "open-sidepanel" },
                text: t("openSidePanel")
            })
        ));

        // 分组 4：诊断
        body.appendChild(el("h2", { className: "bridge-sect", text: t("settingsGroupDiagnostics") }));
        // 开发者调试：显式 opt-in，默认关闭；开关状态是扩展侧唯一权威
        // （chrome.storage.local），桌面端只在收到 POST 时落盘。
        body.appendChild(settingsRow(
            t("debugCapture"),
            t("debugCaptureHint"),
            el("span", {
                className: "bridge-switch",
                children: [el("input", {
                    attrs: {
                        type: "checkbox",
                        role: "switch",
                        "data-setting": "debugCapture",
                        ...(state.debugCapture ? { checked: "checked" } : {})
                    }
                })]
            }),
            t("debugCaptureInfo")
        ));
        body.appendChild(settingsRow(
            t("captureDebugNow"),
            t("captureDebugNowHint"),
            el("button", {
                className: "bridge-small-button",
                attrs: {
                    type: "button",
                    "data-action": "capture-debug-now",
                    ...(state.debugCapture && state.desktopAvailable && !state.debugCaptureBusy
                        ? {}
                        : { disabled: "disabled" })
                },
                text: state.debugCaptureBusy ? t("captureDebugNowBusy") : t("captureDebugNow")
            }),
            // 说明只允许一行（09 §4.8），被省略的完整含义收进 ⓘ。
            t("captureDebugNowInfo")
        ));
        body.appendChild(settingsRow(
            t("diagnostics"),
            state.port ? `127.0.0.1:${state.port}` : t("desktopAddress"),
            el("button", {
                className: "bridge-small-button",
                attrs: { type: "button", "data-action": "copy-diagnostics" },
                text: t("exportDiagnostics")
            })
        ));
        body.appendChild(el("p", { className: "bridge-settings-legal", text: t("legal") }));
    }

    // ---------------------------------------------------------------- 请求

    async function refreshTab() {
        const ticket = ++frames.tabTicket;
        try {
            const [tab] = await chrome.tabs.query({ active: true, currentWindow: true });
            if (state.disposed || ticket !== frames.tabTicket) return false;
            const previousTabId = String(state.tab?.id ?? "");
            state.tab = tab || null;
            // 换标签后详情面板的预览帧缓存（和坏封面记录）都属于上一个标签，就地作废。
            if (previousTabId !== String(state.tab?.id ?? "")) resetCoverCaches();
            return true;
        } catch (_error) {
            return false;
        }
    }

    function patchHeader() {
        const pageTitle = root.querySelector("#bridgePageTitle");
        const domain = root.querySelector("#bridgeDomain");
        if (pageTitle) {
            pageTitle.textContent = state.tab?.title || "";
            pageTitle.title = state.tab?.title || "";
        }
        if (domain) {
            domain.textContent = currentDomain() || "";
            domain.title = state.tab?.url || "";
        }
        const connection = root.querySelector("#bridgeConnection");
        if (connection) connection.dataset.state = state.connection;
        const label = root.querySelector("#bridgeConnectionLabel");
        if (label) {
            label.textContent = state.connection === "connected" ? t("connected")
                : state.connection === "checking" ? t("checking") : t("offline");
        }
        patchBadges();
        // 空态文案依赖连接状态：连接探测结束后要把“正在读取”换成“暂未发现媒体”。
        if (!state.groups.length) renderCandidateEmpty();
    }

    function patchBadges() {
        const candidateBadge = root.querySelector("[data-badge='candidates']");
        if (candidateBadge) {
            const count = state.groups.length;
            candidateBadge.hidden = !count;
            candidateBadge.textContent = String(Math.min(count, 99));
        }
        const taskBadge = root.querySelector("[data-badge='tasks']");
        if (taskBadge) {
            const tasks = taskViews();
            const active = tasks.filter(task => task.active).length;
            taskBadge.hidden = !tasks.length;
            taskBadge.textContent = String(Math.min(active || tasks.length, 99));
            taskBadge.title = active
                ? t("activeTaskCount", { active, count: tasks.length })
                : t("taskCount", { count: tasks.length });
        }
    }

    /**
     * `AD-1` / `AD-2`：连接可达性探测。
     * 没有配对、没有令牌；找不到桌面端就显示启动引导。
     */
    async function refreshConnection() {
        const ticket = ++frames.connectionTicket;
        if (state.connection === "checking") patchHeader();
        let next;
        try {
            const data = await ask({ eagleBridge: "connect" });
            next = {
                connection: data?.connection === "connected" ? "connected" : "offline",
                desktopAvailable: data?.connection === "connected",
                version: String(data?.version || ""),
                port: Number(data?.port || 0),
                apiProtocol: Number.isFinite(Number(data?.apiProtocol)) ? Number(data.apiProtocol) : null,
                eagleAvailable: typeof data?.eagleAvailable === "boolean" ? data.eagleAvailable : null,
                browserDownloadMode: typeof data?.browserDownloadMode === "boolean" ? data.browserDownloadMode : null
            };
        } catch (_error) {
            next = { connection: "offline", desktopAvailable: false };
        }
        if (state.disposed || ticket !== frames.connectionTicket) return false;
        state.connection = next.connection;
        state.desktopAvailable = next.desktopAvailable;
        state.desktopVersion = next.version || "";
        state.port = next.port || 0;
        if (next.apiProtocol !== undefined) state.apiProtocol = next.apiProtocol;
        if (next.eagleAvailable !== undefined && next.eagleAvailable !== null) state.eagleAvailable = next.eagleAvailable;
        if (next.browserDownloadMode !== undefined && next.browserDownloadMode !== null) state.browserDownloadMode = next.browserDownloadMode;
        patchHeader();
        renderSettings();
        // 连接状态是详情面板的渲染输入（`canDownload` / `connection` 都在它的签名里），
        // 但候选快照通常先到：面板先按「桌面端未连接」画一次，探针回来后必须重绘，
        // 否则「已连接」与「请先启动留底桌面端」会长期同屏（真机实测：全新打开也复现）。
        renderInspector();
        renderCandidateFooter();
        renderTaskHeader();
        return state.desktopAvailable;
    }

    /**
     * 04 §2.3.2：`apiProtocol` 与本扩展期望值不等时必须**提示**并禁用依赖新协议
     * 的动作，**不得静默**。
     */
    function protocolMismatch() {
        if (!state.desktopAvailable) return false;
        if (state.apiProtocol === null) return false;
        return state.apiProtocol !== EXPECTED_API_PROTOCOL;
    }

    async function refreshCandidates() {
        const ticket = ++frames.candidateTicket;
        const requestedTabId = String(state.tab?.id || "");
        // 候选快照走 background.js 的**传统通道**（`getAllData`）：它回的是原始
        // `cacheData`（`{ "<tabId>": [候选…] }`），**没有** `{ok,data}` 外壳，
        // 所以必须用 `send` 而不是 `ask`——用 `ask` 会在这里抛错并被吞掉，
        // 结果就是「已连接」却永远「已捕获 0 个内容」(B-201/T-EXT-01)。
        const snapshot = await send(logic.candidateSnapshotRequest()).catch(() => null);
        if (state.disposed || ticket !== frames.candidateTicket) return false;
        if (requestedTabId !== String(state.tab?.id || "")) return false;
        const items = logic.capCandidates(logic.candidateItemsFromSnapshot(snapshot, requestedTabId), 400);
        state.candidates = items.map(item => ({ ...item, __scope: "current" }));
        // 其它标签页的候选只做「标签页列表 + 一键跳转」，不混进当前列表。
        state.otherTabs = await collectOtherTabs(snapshot, requestedTabId);
        if (state.disposed || ticket !== frames.candidateTicket) return false;
        if (requestedTabId !== String(state.tab?.id || "")) return false;
        rebuildGroups();
        return true;
    }

    async function refreshPlans() {
        const ticket = ++frames.plansTicket;
        if (!state.desktopAvailable) {
            renderTasks();
            return false;
        }
        try {
            // `GET /api/plans` 返回 `Paged<PlanView>`（04 §3.3.1）。
            const page = await ask({ eagleBridge: "plans" });
            if (state.disposed || ticket !== frames.plansTicket) return false;
            state.plans = Array.isArray(page?.items) ? page.items : [];
            state.taskSyncError = "";
            renderTasks();
            patchBadges();
            return true;
        } catch (error) {
            if (state.disposed || ticket !== frames.plansTicket) return false;
            state.taskSyncError = t("syncInterrupted");
            renderTasks();
            throw error;
        }
    }

    /**
     * `AD-7` / `P-108`：任务列表只在弹窗打开期间轮询，间隔不低于 2 秒。
     * `P-109`：弹窗关闭立即停止——`dispose()` 会清掉这个定时器。
     */
    function scheduleTaskPoll() {
        if (state.disposed) return;
        clearTimeout(taskPollTimer);
        const active = logic.hasActiveTasks(state.plans);
        const connectionStale = state.connection !== "connected";
        const delay = connectionStale || !active
            ? Math.max(TASK_POLL_MIN_MS, TASK_POLL_IDLE_MS)
            : TASK_POLL_ACTIVE_MS;
        taskPollTimer = setTimeout(async () => {
            if (state.disposed) return;
            if (connectionStale) await refreshConnection().catch(() => undefined);
            if (state.disposed) return;
            if (state.desktopAvailable) await refreshPlans().catch(() => undefined);
            if (state.disposed) return;
            scheduleTaskPoll();
        }, delay);
    }

    async function refreshAll() {
        root.setAttribute("aria-busy", "true");
        try {
            await refreshTab();
            patchHeader();
            await Promise.allSettled([
                refreshCandidates(),
                refreshConnection(),
                ask({ eagleBridge: "ensureDiscovery", tabId: state.tab?.id }).catch(() => undefined)
            ]);
            if (state.disposed) return;
            scheduleTaskPoll();
        } finally {
            if (!state.disposed) root.setAttribute("aria-busy", "false");
        }
    }

    // ---------------------------------------------------------------- 交互

    function setSettingsOpen(open) {
        hideTooltip();
        state.settingsOpen = Boolean(open);
        const content = root.querySelector(".bridge-content");
        const panel = root.querySelector("#bridgeSettingsOverlay");
        const toggle = root.querySelector("#bridgeSettingsToggle");
        if (content) content.classList.toggle("is-settings-open", state.settingsOpen);
        if (panel) panel.hidden = !state.settingsOpen;
        toggle?.setAttribute("aria-selected", String(state.settingsOpen));
        if (state.settingsOpen) renderSettings();
    }

    function switchView(view, options = {}) {
        if (!TABS.includes(view)) return;
        hideTooltip();
        // 齿轮是右列抽屉的开关：不切换主视图，左列候选始终留在原处。
        if (view === "settings") {
            setSettingsOpen(!state.settingsOpen);
            return;
        }
        setSettingsOpen(false);
        state.view = view;
        for (const button of root.querySelectorAll("[data-view][role='tab']")) {
            button.setAttribute("aria-selected", String(button.dataset.view === view));
        }
        for (const panel of root.querySelectorAll("[data-panel]")) {
            if (panel.id === "bridgeSettingsOverlay") continue;
            panel.hidden = panel.dataset.panel !== view;
        }
        if (view === "candidates" && !options.silent) {
            // B-206：切回候选页只原位重绘，不重置列表滚动位置。
            candidateList.controller?.update();
            renderInspector();
            renderCandidateFooter();
        }
        if (view === "tasks") renderTasks();
    }

    function rawItem(candidate, group, selection) {
        if (!candidate) return null;
        const raw = { ...(candidate.raw || {}) };
        delete raw.frameDataUrl;
        raw.downFileName ||= candidate.name || logic.defaultOutputName(group, selection);
        raw.parsing ||= candidate.kind === "hls" ? "m3u8" : candidate.kind === "dash" ? "mpd" : false;
        raw._size ||= candidate.size;
        if (candidate.kind === "hls" || candidate.kind === "dash") raw.preferredQuality = selection?.quality || "";
        if (candidate.kind === "resolver") {
            raw.resolver = candidate.resolver;
            raw.preferredQuality = selection?.quality || "";
        }
        return raw;
    }

    function selectedRawItemsForSelection(group, selection) {
        return logic.selectedCandidates(group, selection)
            .map(candidate => rawItem(candidate, group, selection))
            .filter(Boolean);
    }

    function selectedRawItemsForGroup(group) {
        return selectedRawItemsForSelection(group, state.selections.get(group?.id));
    }

    /**
     * 建一个计划：组级下载与轮播帖子的逐条下载共用。
     * `outputNameValue` 由调用方决定——组级用文件名输入框，轮播逐条用
     * `logic.outputNameForMedia` 生成带序号的名字（`作者_文案_2.mp4`）。
     */
    async function createPlanForSelection(group, selection, outputNameValue, importToEagle) {
        const delivery = logic.deliveryCapabilities(state);
        if (!delivery.canDownload) throw new Error(t("desktopUnavailableHint"));
        if (importToEagle && !delivery.canImport) throw new Error(t("eagleOptionalHint"));
        const validation = logic.validateSelection(group, selection, { desktopAvailable: true });
        if (!validation.ok) throw new Error(validation.message);
        const outputName = logic.normalizeOutputName(outputNameValue);
        if (!outputName.ok) throw new Error(outputName.message || t("invalidOutputName"));
        const plan = await ask({
            eagleBridge: "createPlan",
            items: selectedRawItemsForSelection(group, selection),
            options: {
                outputName: outputName.value,
                outputContainer: validation.outputContainer,
                importToEagle,
                // 弹窗承诺本机下载文件会保留；删除文件是桌面端单独的显式动作。
                deleteAfterImport: false,
                // 模式在**创建计划时**决定（04 §2.5）。
                browserDownloadMode: state.browserDownloadMode === true,
                // 清单模式把所选高度作为顶层 qualityLabel 交给桌面端精确选流（03 §2.1）；
                // tracks/resolver/direct 的 quality 不是画质档位，一律空串（桌面端忽略）。
                qualityLabel: manifestQualityLabelFor(group, selection)
            }
        });
        if (state.browserDownloadMode === true && plan?.id) {
            enqueueBrowserDownload(plan, logic.selectedCandidates(group, selection));
        }
        return { plan, outputName: outputName.value };
    }

    async function createPlanForGroup(group, importToEagle) {
        const selection = state.selections.get(group?.id);
        const draftName = state.drafts.get(group.id)?.outputName || logic.defaultOutputName(group, selection);
        const created = await createPlanForSelection(group, selection, draftName, importToEagle);
        state.drafts.set(group.id, { ...(state.drafts.get(group.id) || {}), outputName: created.outputName });
        return created.plan;
    }

    /**
     * `AD-8`：浏览器下载模式的中转上传。
     * 上传循环交给 Service Worker（与弹窗解耦，B-222）；这里只发起。
     */
    function enqueueBrowserDownload(plan, items) {
        const selected = Array.isArray(items) ? items : [];
        if (!selected.length) return;
        // 轨道键由 Service Worker 统一算（`eagleBridgeTrackKeys`：单条非字幕恒为 `main`，
        // 多条按 `role` 命中 `video`/`audio`，字幕按出现顺序编号为 `subtitle`/`subtitle2`……）。
        // 弹窗不再自己判轨——两侧各算一套时字幕会撞上 `audio`，多条字幕会撞成同一个键。
        // 这里只发一条消息，Worker 发起全部上传后立即应答。
        send({
            eagleBridge: "runUpload",
            task: {
                planId: plan.id,
                items: selected.map(item => ({
                    url: item.url,
                    role: item.role,
                    size: item.size,
                    type: item.type,
                    requestHeaders: item.requestHeaders
                }))
            }
        }).catch(() => undefined);
    }

    async function downloadForActiveGroup(importToEagle) {
        const group = activeGroup();
        if (!group || state.busy) return;
        if (!logic.deliveryCapabilities(state).canDownload) {
            showToast(t("desktopUnavailableHint"), "error", 4200);
            return;
        }
        const validation = logic.validateSelection(group, state.selections.get(group.id), { desktopAvailable: true });
        if (!validation.ok) {
            showToast(validation.message, "error");
            return;
        }
        state.busy = true;
        renderCandidateFooter();
        try {
            const plan = await createPlanForGroup(group, importToEagle);
            state.plans = [plan, ...state.plans.filter(item => item.id !== plan.id)];
            showToast(t("taskStarted"));
            switchView("tasks");
            scheduleTaskPoll();
        } catch (error) {
            showToast(error.message || error, "error", 4200);
        } finally {
            state.busy = false;
            if (!state.disposed) renderCandidateFooter();
        }
    }

    /**
     * 轮播帖子：下载其中一个视频（每个条目各自的 selection / 带序号文件名）。
     */
    async function downloadMediaEntry(group, entry, importToEagle) {
        if (!group || !entry || state.busy) return;
        if (!logic.deliveryCapabilities(state).canDownload) {
            showToast(t("desktopUnavailableHint"), "error", 4200);
            return;
        }
        const selection = mediaSelectionFor(group, entry);
        const validation = logic.validateSelection(group, selection, { desktopAvailable: true });
        if (!validation.ok) {
            showToast(validation.message, "error");
            return;
        }
        state.busy = true;
        renderInspector();
        renderCandidateFooter();
        try {
            const outputName = logic.outputNameForMedia(group, selection, entry);
            const created = await createPlanForSelection(group, selection, outputName, importToEagle);
            state.plans = [created.plan, ...state.plans.filter(item => item.id !== created.plan.id)];
            showToast(t("taskStarted"));
            switchView("tasks");
            scheduleTaskPoll();
        } catch (error) {
            showToast(error.message || error, "error", 4200);
        } finally {
            state.busy = false;
            if (!state.disposed) {
                renderInspector();
                renderCandidateFooter();
            }
        }
    }

    /**
     * 轮播帖子：按帖子内顺序为每个视频各建一个计划（同一个页面 / tabId，各自文件名）。
     * 与批量下载同策略：单个失败不阻塞其余条目，最后统一提示成功数。
     */
    async function downloadAllMediaEntries(group, entries) {
        const mediaEntries = Array.isArray(entries) ? entries : [];
        if (!group || !mediaEntries.length || state.busy) return;
        const delivery = logic.deliveryCapabilities(state);
        if (!delivery.canDownload) {
            showToast(t("desktopUnavailableHint"), "error", 4200);
            return;
        }
        // 与底部主按钮一致：能进 Eagle 就进 Eagle，否则下载到电脑。
        const importToEagle = !delivery.preferLocal;
        state.busy = true;
        renderInspector();
        renderCandidateFooter();
        const plans = [];
        let failures = 0;
        try {
            for (const entry of mediaEntries) {
                const selection = mediaSelectionFor(group, entry);
                try {
                    const created = await createPlanForSelection(
                        group,
                        selection,
                        logic.outputNameForMedia(group, selection, entry),
                        importToEagle
                    );
                    plans.push(created.plan);
                } catch (_error) {
                    failures += 1;
                }
            }
            if (plans.length) {
                const ids = new Set(plans.map(plan => plan.id));
                state.plans = [...plans, ...state.plans.filter(plan => !ids.has(plan.id))];
                switchView("tasks");
                scheduleTaskPoll();
            }
        } finally {
            state.busy = false;
            if (!state.disposed && !plans.length) {
                renderInspector();
                renderCandidateFooter();
            }
        }
        showToast(
            failures ? t("batchPartial", { count: plans.length }) : t("taskStarted"),
            failures ? "error" : "info",
            4200
        );
    }

    async function runTaskAction(planId, operation) {
        if (state.taskActionBusyKey) return false;
        state.taskActionBusyKey = String(planId || "");
        renderTasks();
        try {
            await operation();
            return true;
        } finally {
            state.taskActionBusyKey = "";
            if (!state.disposed) renderTasks();
        }
    }

    async function stopTask(planId) {
        if (!state.desktopAvailable) { showToast(t("desktopUnavailableHint"), "error", 4200); return; }
        return runTaskAction(planId, async () => {
            try {
                await ask({ eagleBridge: "stopPlan", planId });
                showToast(t("taskStopped"));
                await refreshPlans();
            } catch (error) {
                showToast(error.message || error, "error");
            }
        });
    }

    async function retryTask(planId) {
        if (!state.desktopAvailable) { showToast(t("desktopUnavailableHint"), "error", 4200); return; }
        return runTaskAction(planId, async () => {
            try {
                await ask({ eagleBridge: "retryPlan", planId });
                showToast(t("taskStarted"));
                await refreshPlans();
                scheduleTaskPoll();
            } catch (error) {
                showToast(error.message || error, "error", 4200);
            }
        });
    }

    async function removeTask(planId) {
        if (!state.desktopAvailable) { showToast(t("desktopUnavailableHint"), "error", 4200); return; }
        if (!planId || !window.confirm(t("removeTaskConfirm"))) return;
        return runTaskAction(planId, async () => {
            try {
                await ask({ eagleBridge: "removePlan", planId });
                await refreshPlans();
                showToast(t("taskRemoved"));
            } catch (error) {
                showToast(error.message || error, "error", 4200);
            }
        });
    }

    async function openTaskFolder(planId) {
        if (!state.desktopAvailable) { showToast(t("desktopUnavailableHint"), "error", 4200); return; }
        return runTaskAction(planId, async () => {
            try {
                await ask({ eagleBridge: "openPlanOutput", planId });
                showToast(t("folderOpened"));
            } catch (error) {
                showToast(error.message || error, "error", 4200);
            }
        });
    }

    async function openTaskSource(planId) {
        const task = taskViews().find(item => item.id === String(planId || ""));
        if (!task?.pageUrl) return;
        try {
            await chrome.tabs.create({ url: task.pageUrl });
        } catch (error) {
            showToast(error.message || error, "error", 4200);
        }
    }

    async function importExistingTask(planId) {
        if (!state.desktopAvailable) { showToast(t("desktopUnavailableHint"), "error", 4200); return; }
        if (state.eagleAvailable === false) { showToast(t("eagleOptionalHint"), "error", 4200); return; }
        return runTaskAction(planId, async () => {
            try {
                await ask({ eagleBridge: "importPlan", planId });
                showToast(t("importQueued"));
                await refreshPlans();
                scheduleTaskPoll();
            } catch (error) {
                showToast(error.message || error, "error", 4200);
            }
        });
    }

    async function clearTasks() {
        if (!state.desktopAvailable) { showToast(t("desktopUnavailableHint"), "error", 4200); return; }
        if (!window.confirm(t("clearTasksConfirm"))) return;
        return runTaskAction("__all__", async () => {
            try {
                const terminal = state.plans.filter(plan => logic.taskView(plan).terminal);
                await Promise.allSettled(terminal.map(plan => ask({ eagleBridge: "removePlan", planId: plan.id })));
                await refreshPlans();
                showToast(t("tasksCleared", { count: terminal.length }));
            } catch (error) {
                showToast(error.message || error, "error", 4200);
            }
        });
    }

    async function openDownloadFolder() {
        if (!state.desktopAvailable) { showToast(t("desktopUnavailableHint"), "error", 4200); return; }
        const task = taskViews().find(item => item.canOpenOutput);
        if (!task) { showToast(t("noTasks")); return; }
        return openTaskFolder(task.id);
    }

    async function changeBrowserDownloadMode(enabled) {
        if (!state.desktopAvailable || state.modeBusy) {
            renderSettings();
            return;
        }
        state.modeBusy = true;
        renderSettings();
        try {
            state.browserDownloadMode = Boolean(await ask({ eagleBridge: "writeMode", enabled }));
        } catch (error) {
            showToast(error.message || error, "error", 4200);
        } finally {
            state.modeBusy = false;
            if (!state.disposed) renderSettings();
        }
    }

    // ------------------------------------------------------------ 开发者调试模式

    function debugCaptureEnabledValue(value) {
        if (value === true) return true;
        return Boolean(value && typeof value === "object" && value.enabled === true);
    }

    /** 启动时读一次开关（异步，不阻塞 refreshAll）。 */
    function loadDebugCaptureState() {
        try {
            chrome.storage.local.get([DEBUG_CAPTURE_STORAGE_KEY], items => {
                if (state.disposed) return;
                state.debugCapture = debugCaptureEnabledValue(items ? items[DEBUG_CAPTURE_STORAGE_KEY] : undefined);
                if (state.settingsOpen) renderSettings();
            });
        } catch (_error) {
            state.debugCapture = false;
        }
    }

    async function changeDebugCapture(enabled) {
        const next = Boolean(enabled);
        try {
            await chrome.storage.local.set({
                [DEBUG_CAPTURE_STORAGE_KEY]: { enabled: next, updatedAt: Date.now() }
            });
        } catch (error) {
            showToast(String(error?.message || error), "error", 4200);
            renderSettings();
            return;
        }
        state.debugCapture = next;
        renderSettings();
        // 打开开关立刻采集一次：用户期望"打开网页后马上能看到产物"，
        // 而不是等下一次页面加载完成。关闭时不做任何清理（记录留在桌面端）。
        if (next && state.desktopAvailable) captureDebugNow();
    }

    async function captureDebugNow() {
        if (state.debugCaptureBusy) return;
        if (!state.debugCapture) {
            showToast(t("captureDebugNowFailed", { reason: t("debugCapture") }), "error", 4200);
            return;
        }
        if (!state.desktopAvailable) {
            showToast(t("desktopUnavailableHint"), "error", 4200);
            return;
        }
        const tabId = Number(state.tab?.id);
        if (!Number.isInteger(tabId)) {
            showToast(t("captureDebugNowFailed", { reason: t("debugCapture") }), "error", 4200);
            return;
        }
        state.debugCaptureBusy = true;
        renderSettings();
        try {
            await ask({ eagleBridge: "debugCapture", tabId });
            showToast(t("captureDebugNowDone"));
        } catch (error) {
            showToast(t("captureDebugNowFailed", { reason: String(error?.message || error) }), "error", 4200);
        } finally {
            state.debugCaptureBusy = false;
            if (!state.disposed) renderSettings();
        }
    }

    async function connectDesktop() {
        const label = root.querySelector("#bridgeConnectionLabel");
        if (label) label.textContent = t("connecting");
        try {
            const connected = await refreshConnection();
            showToast(connected ? t("connectionDone") : t("connectFailed"), connected ? "info" : "error", 4200);
            if (connected) {
                await refreshPlans().catch(() => undefined);
                await refreshPlans().catch(() => undefined);
                scheduleTaskPoll();
            }
        } finally {
            if (!state.disposed) renderSettings();
        }
    }

    function setBatchSelection(mode) {
        const selectable = state.groups.filter(group => !group.segmentOnly && !group.technicalOnly);
        if (mode === "select-all") state.selectedGroupIds = new Set(selectable.map(group => group.id));
        else state.selectedGroupIds = new Set(selectable.filter(group => !state.selectedGroupIds.has(group.id)).map(group => group.id));
        candidateList.controller?.update();
        renderBatchBar();
        renderInspector();
    }

    async function bulkCreatePlans(importToEagle) {
        const groups = state.groups.filter(group => state.selectedGroupIds.has(group.id));
        if (!groups.length || state.busy) return;
        if (!state.desktopAvailable) { showToast(t("desktopUnavailableHint"), "error", 4200); return; }
        state.busy = true;
        renderBatchBar();
        renderCandidateFooter();
        const plans = [];
        let failures = 0;
        for (const group of groups) {
            try {
                plans.push(await createPlanForGroup(group, importToEagle));
            } catch (_error) {
                failures += 1;
            }
        }
        state.busy = false;
        if (plans.length) {
            const ids = new Set(plans.map(plan => plan.id));
            state.plans = [...plans, ...state.plans.filter(plan => !ids.has(plan.id))];
            switchView("tasks");
            scheduleTaskPoll();
        } else {
            renderBatchBar();
            renderCandidateFooter();
        }
        showToast(failures ? t("batchPartial", { count: plans.length }) : t("taskStarted"), failures ? "error" : "info", 4200);
    }

    function copySelectedLinks() {
        const groups = state.groups.filter(group => state.selectedGroupIds.has(group.id));
        const urls = groups.flatMap(group => selectedRawItemsForGroup(group).map(item => item.url)).filter(Boolean);
        if (!urls.length) return;
        navigator.clipboard.writeText([...new Set(urls)].join("\n"))
            .then(() => showToast(t("copied")))
            .catch(error => showToast(error.message, "error"));
    }

    function copyDiagnostics() {
        const lines = [
            `extension=${chrome.runtime.getManifest().version}`,
            `connection=${state.connection}`,
            `port=${state.port || "-"}`,
            `desktop=${state.desktopVersion || "-"}`,
            `eagleAvailable=${state.eagleAvailable === null ? "unknown" : state.eagleAvailable}`,
            `candidates=${state.groups.length}`,
            `hiddenSegments=${state.hiddenSegmentCount}`,
            `plans=${state.plans.length}`,
            `browserDownloadMode=${state.browserDownloadMode}`,
            `debugCapture=${state.debugCapture}`,
            `candidateRows=${candidateList.controller?.nodeCount || 0}`
        ];
        navigator.clipboard.writeText(lines.join("\n"))
            .then(() => showToast(t("diagnosticsExported")))
            .catch(error => showToast(error.message, "error"));
    }

    async function clearCurrentMedia() {
        // v2「清空本页」chip：点一次即清空，不弹确认框；清空后重新拉一次全量快照，
        // 既确认后台真的清掉了，也让「其它标签页的媒体」跟着刷新。
        frames.candidateTicket += 1;
        await send({ Message: "clearData", tabId: state.tab?.id, type: true }).catch(() => undefined);
        await send({ Message: "ClearIcon", type: true, tabId: state.tab?.id }).catch(() => undefined);
        state.candidates = [];
        state.selections.clear();
        state.drafts.clear();
        state.selectedGroupIds.clear();
        state.activeGroupId = "";
        const refreshed = await refreshCandidates().catch(() => false);
        if (!refreshed) rebuildGroups();
        showToast(t("clearMediaDone"));
    }

    // ---------------------------------------------------------------- 搜索 / 排序 / 其它标签页 / 捕获与侧边栏

    let searchDebounceTimer = null;

    /** 写入查询串并重排（去抖窗口结束或清空搜索时调用）。 */
    function applySearchQuery(value) {
        state.searchQuery = String(value ?? "");
        rebuildGroups();
    }

    /** 清空搜索：输入框、state 与待触发的去抖定时器一起清。 */
    function clearCandidateSearch() {
        clearTimeout(searchDebounceTimer);
        searchDebounceTimer = null;
        const input = root.querySelector("#bridgeCandidateSearch");
        if (input) input.value = "";
        if (!state.searchQuery) return;
        applySearchQuery("");
    }

    function toggleSortOrder() {
        state.sortOrder = state.sortOrder === "oldest" ? "newest" : "oldest";
        saveSortOrder(state.sortOrder);
        rebuildGroups();
    }

    /** 启动时读一次排序；只接受 "newest" / "oldest"，其它值按 "newest"。 */
    function loadSortOrder() {
        try {
            chrome.storage.local.get([SORT_ORDER_STORAGE_KEY], items => {
                if (state.disposed) return;
                const value = items ? items[SORT_ORDER_STORAGE_KEY] : "";
                const next = value === "oldest" ? "oldest" : "newest";
                if (next === state.sortOrder) return;
                state.sortOrder = next;
                rebuildGroups();
            });
        } catch (_error) {
            // 读不到就按默认「最新在前」。
        }
    }

    function saveSortOrder(order) {
        try {
            const pending = chrome.storage.local.set({ [SORT_ORDER_STORAGE_KEY]: order });
            if (pending && typeof pending.catch === "function") pending.catch(() => undefined);
        } catch (_error) {
            // 持久化失败不影响本次切换。
        }
    }

    function domainOfUrl(url) {
        try { return new URL(String(url || "")).hostname; } catch (_error) { return ""; }
    }

    /**
     * 其它标签页的媒体：来自全量快照 + `chrome.tabs.query({})`，只列**其它**有候选的
     * 标签页（标题 / 域名 / 条数），按条数降序取前 10 个。不改动当前标签页的取数路径。
     */
    async function collectOtherTabs(snapshot, currentTabId) {
        if (!snapshot || typeof snapshot !== "object" || Array.isArray(snapshot)) return [];
        const counts = new Map();
        for (const [key, value] of Object.entries(snapshot)) {
            const tabId = Number(key);
            if (!Number.isInteger(tabId) || tabId <= 0) continue;
            if (String(tabId) === String(currentTabId ?? "")) continue;
            const count = Array.isArray(value) ? value.length : 0;
            if (count > 0) counts.set(tabId, count);
        }
        if (!counts.size) return [];
        let tabs = [];
        try {
            tabs = await chrome.tabs.query({});
        } catch (_error) {
            return [];
        }
        const rows = [];
        for (const tab of tabs) {
            const count = counts.get(Number(tab?.id));
            if (!count) continue;
            rows.push({
                tabId: Number(tab.id),
                windowId: Number(tab.windowId) || 0,
                title: String(tab.title || "").trim(),
                domain: domainOfUrl(tab.url),
                count
            });
        }
        rows.sort((left, right) => right.count - left.count || left.title.localeCompare(right.title));
        return rows.slice(0, OTHER_TABS_LIMIT);
    }

    async function jumpToTab(tabId, windowId) {
        const id = Number(tabId);
        if (!Number.isInteger(id) || id <= 0) {
            showToast(t("jumpTabFailed"), "error", 4200);
            return;
        }
        try {
            await chrome.tabs.update(id, { active: true });
        } catch (_error) {
            showToast(t("jumpTabFailed"), "error", 4200);
            return;
        }
        const target = Number(windowId);
        try {
            if (Number.isInteger(target) && target > 0) await chrome.windows.update(target, { focused: true });
        } catch (_error) {
            // 标签页已激活；窗口聚焦失败不影响跳转本身。
        }
    }

    /** 启动时读一次后台的捕获总开关与侧边栏开关。 */
    async function loadButtonState() {
        let response = null;
        try {
            response = await send({ Message: "getButtonState" });
        } catch (_error) {
            return;
        }
        if (state.disposed || !response) return;
        state.captureEnabled = Boolean(response.enable);
        state.sidePanel = Boolean(response.sidePanel);
        patchCaptureNotice();
        if (state.settingsOpen) renderSettings();
    }

    async function changeCaptureEnabled(enabled) {
        const next = Boolean(enabled);
        let response = null;
        try {
            response = await send({ Message: "setCaptureEnabled", enabled: next });
        } catch (error) {
            showToast(String(error?.message || error), "error", 4200);
            repaintSettings();
            return;
        }
        if (!response?.ok) {
            showToast(t("settingFailed"), "error", 4200);
            repaintSettings();
            return;
        }
        state.captureEnabled = Boolean(response.enable);
        patchCaptureNotice();
        renderSettings();
    }

    async function changeSidePanel(enabled) {
        const next = Boolean(enabled);
        let response = null;
        try {
            response = await send({ Message: "setSidePanel", enabled: next });
        } catch (error) {
            showToast(String(error?.message || error), "error", 4200);
            repaintSettings();
            return;
        }
        if (!response?.ok) {
            showToast(t("settingFailed"), "error", 4200);
            repaintSettings();
            return;
        }
        state.sidePanel = Boolean(response.sidePanel);
        renderSettings();
    }

    /** 在侧边栏打开：必须在用户手势里调用（`chrome.sidePanel.open` 的手势要求）。 */
    async function openSidePanel() {
        if (!chrome.sidePanel?.open) {
            showToast(t("openSidePanelFailed"), "error", 4200);
            return;
        }
        try {
            const current = await chrome.windows.getCurrent();
            await chrome.sidePanel.open({ windowId: current?.id });
        } catch (_error) {
            showToast(t("openSidePanelFailed"), "error", 4200);
        }
    }

    // ---------------------------------------------------------------- 事件委托

    function groupIdFrom(target) {
        return target.closest("[data-group-id]")?.dataset.groupId || "";
    }

    function onCandidateClick(event) {
        const groupId = groupIdFrom(event.target);
        if (!groupId) return;
        const group = state.groups.find(item => item.id === groupId);
        if (!group) return;
        if (state.batchMode) {
            if (group.segmentOnly || group.technicalOnly) return;
            if (state.selectedGroupIds.has(groupId)) state.selectedGroupIds.delete(groupId);
            else state.selectedGroupIds.add(groupId);
            renderBatchBar();
        } else {
            state.activeGroupId = groupId;
        }
        // P-101：只原位更新受影响的行，不重建列表。
        candidateList.controller?.update();
        renderInspector();
        renderCandidateFooter();
    }

    function onCandidateKeydown(event) {
        if (!["Enter", " "].includes(event.key)) return;
        if (!groupIdFrom(event.target)) return;
        event.preventDefault();
        onCandidateClick(event);
    }

    function bindDelegatedEvents() {
        // P-104：候选列表的全部监听挂在**容器**上，行内不挂任何监听。
        const groupList = root.querySelector("#bridgeGroupList");
        groupList.addEventListener("click", onCandidateClick);
        groupList.addEventListener("keydown", onCandidateKeydown);

        // P-104：任务列表同理，动作按钮由容器委托处理。
        root.querySelector("#bridgeTaskList").addEventListener("click", event => {
            const button = event.target.closest("[data-action]");
            if (!button || button.disabled) return;
            const planId = button.dataset.planId || "";
            const action = button.dataset.action;
            if (action === "stop-task") stopTask(planId);
            else if (action === "retry-task") retryTask(planId);
            else if (action === "remove-task") removeTask(planId);
            else if (action === "import-task") importExistingTask(planId);
            else if (action === "open-task-folder") openTaskFolder(planId);
            else if (action === "open-task-source") openTaskSource(planId);
        });

        root.addEventListener("click", event => {
            if (event.target.closest("#bridgeGroupList") || event.target.closest("#bridgeTaskList")) return;
            const batchAction = event.target.closest("[data-batch-action]")?.dataset.batchAction;
            if (batchAction) {
                if (batchAction === "select-all" || batchAction === "invert") setBatchSelection(batchAction);
                else if (batchAction === "copy") copySelectedLinks();
                else if (batchAction === "select-all-download") bulkCreatePlans(true);
                else if (batchAction === "select-all-local") bulkCreatePlans(false);
                return;
            }
            // 设置抽屉：关闭按钮与面板外点击都退出（面板外点击另见 pointerdown 监听）。
            if (event.target.closest("[data-action='settings-close']")) {
                setSettingsOpen(false);
                return;
            }
            const candidateAction = event.target.closest("[data-candidate-action]")?.dataset.candidateAction;
            if (candidateAction === "copy") {
                const group = activeGroup();
                const first = logic.selectedCandidates(group, state.selections.get(group?.id))[0];
                if (first?.url) {
                    navigator.clipboard.writeText(first.url)
                        .then(() => showToast(t("copied")))
                        .catch(error => showToast(error.message, "error"));
                }
                return;
            }
            // 轮播帖子的「下载这个」/「全部下载」：按条目各自的 selection 建计划。
            const mediaButton = event.target.closest("[data-media-action]");
            if (mediaButton) {
                const group = activeGroup();
                if (!group || state.busy) return;
                const entries = logic.groupMediaEntries(group);
                if (mediaButton.dataset.mediaAction === "download-one") {
                    const entry = entries.find(item => item.index === Number(mediaButton.dataset.mediaIndex));
                    if (entry) downloadMediaEntry(group, entry, !logic.deliveryCapabilities(state).preferLocal);
                } else if (mediaButton.dataset.mediaAction === "download-all") {
                    downloadAllMediaEntries(group, entries);
                }
                return;
            }
            const view = event.target.closest("[data-view]")?.dataset.view;
            if (view && !event.target.closest("[data-action]") && !event.target.closest("[data-batch-action]")) {
                // 齿轮在 switchView 内部当开关处理；候选/任务标签照常切视图。
                switchView(view);
                return;
            }
            const action = event.target.closest("[data-action]")?.dataset.action;
            if (!action) return;
            if (action === "connect") connectDesktop();
            else if (action === "refresh") refreshAll();
            else if (action === "toggle-segments") {
                state.showSegments = !state.showSegments;
                rebuildGroups();
                renderSettings();
            } else if (action === "eagle-check") {
                refreshConnection()
                    .then(() => showToast(state.eagleAvailable === true ? t("eagleStatusOn") : t("eagleStatusOff")))
                    .catch(error => showToast(error.message, "error"));
            } else if (action === "batch") {
                state.batchMode = !state.batchMode;
                if (!state.batchMode) state.selectedGroupIds.clear();
                candidateList.controller?.update();
                patchSidebarTitle();
                renderBatchBar();
                renderInspector();
                renderCandidateFooter();
            } else if (action === "download-eagle") downloadForActiveGroup(true);
            else if (action === "download-local") downloadForActiveGroup(false);
            else if (action === "media-download-all") {
                const group = activeGroup();
                if (group) downloadAllMediaEntries(group, logic.groupMediaEntries(group));
            }
            else if (action === "refresh-tasks") { if (state.desktopAvailable) refreshPlans().catch(error => showToast(error.message, "error")); }
            else if (action === "clear-tasks") clearTasks();
            else if (action === "open-download-folder") openDownloadFolder();
            else if (action === "clear-media") clearCurrentMedia();
            else if (action === "sort-toggle") toggleSortOrder();
            else if (action === "clear-search") clearCandidateSearch();
            else if (action === "open-sidepanel") openSidePanel();
            else if (action === "jump-tab") {
                const jumpButton = event.target.closest("[data-action='jump-tab']");
                jumpToTab(jumpButton?.dataset.tabId, jumpButton?.dataset.windowId);
            }
            else if (action === "copy-diagnostics") copyDiagnostics();
            else if (action === "capture-debug-now") captureDebugNow();
        });

        root.addEventListener("input", event => {
            // 搜索框：容器委托 + 120ms 去抖，写入 state.searchQuery 后重排。
            if (event.target.matches("[data-role='candidate-search']")) {
                const value = event.target.value;
                clearTimeout(searchDebounceTimer);
                searchDebounceTimer = setTimeout(() => {
                    searchDebounceTimer = null;
                    if (state.disposed) return;
                    applySearchQuery(value);
                }, SEARCH_DEBOUNCE_MS);
                return;
            }
            if (!event.target.matches("[data-draft]")) return;
            const group = activeGroup();
            if (!group) return;
            const draft = state.drafts.get(group.id) || {};
            draft[event.target.dataset.draft] = event.target.value;
            draft.outputNameTouched = true;
            state.drafts.set(group.id, draft);
        });

        root.addEventListener("change", event => {
            if (event.target.matches("[data-setting='browserDownloadMode']")) {
                changeBrowserDownloadMode(event.target.checked);
                return;
            }
            if (event.target.matches("[data-setting='showSegments']")) {
                state.showSegments = event.target.checked;
                rebuildGroups();
                renderSettings();
                return;
            }
            if (event.target.matches("[data-setting='captureEnabled']")) {
                changeCaptureEnabled(event.target.checked);
                return;
            }
            if (event.target.matches("[data-setting='sidePanel']")) {
                changeSidePanel(event.target.checked);
                return;
            }
            if (event.target.matches("[data-setting='debugCapture']")) {
                changeDebugCapture(event.target.checked);
                return;
            }
            // 轮播帖子逐条媒体的清晰度：只更新该条目自己的 selection。
            const mediaSelect = event.target.closest("[data-media-selection]");
            if (mediaSelect) {
                const group = activeGroup();
                if (!group) return;
                const entry = logic.groupMediaEntries(group)
                    .find(item => item.index === Number(mediaSelect.dataset.mediaIndex));
                if (!entry) return;
                const selection = mediaSelectionFor(group, entry);
                selection[mediaSelect.dataset.mediaSelection] = mediaSelect.value;
                state.mediaSelections.set(mediaSelectionKey(group, entry), selection);
                renderInspector();
                return;
            }
            const select = event.target.closest("[data-selection]");
            if (select) {
                const group = activeGroup();
                if (!group) return;
                const selection = state.selections.get(group.id);
                selection[select.dataset.selection] = select.value;
                // 切换「上传版本」＝换了清单：旧档位一定不属于新清单，先回「自动」，
                // 等新清单的真实档位读回来后用户再选（读不到也没有旧值可误提交）。
                if (select.dataset.selection === "manifestId") selection.quality = "";
                state.selections.set(group.id, selection);
                const draft = state.drafts.get(group.id);
                if (draft && !draft.outputNameTouched) draft.outputName = logic.defaultOutputName(group, selection);
                // B-206：改质量不得回滚滚动位置——只原位更新行文本与检查器。
                candidateList.controller?.update();
                renderInspector();
                renderCandidateFooter();
                return;
            }
            const checkbox = event.target.closest("[data-subtitle-id]");
            if (checkbox) {
                const group = activeGroup();
                if (!group) return;
                const selection = state.selections.get(group.id);
                const ids = new Set(selection.subtitleIds || []);
                if (checkbox.checked) ids.add(checkbox.dataset.subtitleId);
                else ids.delete(checkbox.dataset.subtitleId);
                selection.subtitleIds = [...ids];
            }
        });

        // 滚动只触发窗口重算，不重建节点（P-105 + P-107 的"滚动停止后再补相邻行"）。
        candidateList.controller?.on(root.querySelector(".bridge-list-col .bridge-list-viewport"), "scroll",
            () => candidateList.controller.update(), { passive: true });
        taskList.controller?.on(root.querySelector("#bridgeTaskList").parentElement, "scroll",
            () => taskList.controller.update(), { passive: true });

        document.addEventListener("keydown", event => {
            if (event.key !== "Escape") return;
            // 搜索框内按 Esc 只清空查询，不关设置抽屉。
            if (event.target?.matches?.("[data-role='candidate-search']")) {
                clearCandidateSearch();
                return;
            }
            if (tooltipBubble) {
                hideTooltip();
                return;
            }
            if (state.settingsOpen) setSettingsOpen(false);
        });

        // 设置抽屉：点左侧候选列表（或页面任何面板外的地方）即关闭，
        // 与「设置只是盖在右列上的浮层」这一交互一致。
        document.addEventListener("pointerdown", event => {
            hideTooltip();
            if (!state.settingsOpen) return;
            if (event.target.closest?.("#bridgeSettingsOverlay")) return;
            // 齿轮自己负责开合，不能被这里先关掉再被 click 重新打开。
            if (event.target.closest?.("#bridgeSettingsToggle")) return;
            setSettingsOpen(false);
        }, true);

        // tooltip 是 fixed 坐标：任一滚动容器一动它就会飘在错误位置，滚动/缩放即关闭。
        window.addEventListener("scroll", () => {
            hideTooltip();
        }, { capture: true, passive: true });
        window.addEventListener("resize", () => {
            hideTooltip();
        });
        window.addEventListener("blur", () => {
            hideTooltip();
        });

        // 工具提示（09 §4.7：详细说明用自定义 tooltip，不用原生 title）。
        // 气泡挂在 document.body 上，所以统一在 document 上监听：指针移到任何不是
        // ⓘ 的位置就收起。旧实现把气泡挂在 body、却用 root.querySelector 去删，
        // 一次也没删到，hover 几次就叠几个（用户实测：设置里那两个框一直悬着）。
        document.addEventListener("pointerover", event => {
            const info = event.target.closest?.("[data-tooltip]");
            if (info) showTooltip(info);
            else hideTooltip();
        }, true);
    }

    function hideTooltip() {
        if (!tooltipBubble) return;
        tooltipBubble.remove();
        tooltipBubble = null;
    }

    function showTooltip(anchor) {
        hideTooltip();
        const bubble = el("div", { className: "bridge-tooltip", text: anchor.dataset.tooltip || "" });
        document.body.appendChild(bubble);
        tooltipBubble = bubble;
        const rect = anchor.getBoundingClientRect();
        bubble.style.position = "fixed";
        bubble.style.left = `${Math.max(4, Math.min(rect.left, window.innerWidth - 268))}px`;
        bubble.style.top = `${rect.bottom + 6}px`;
    }

    // ---------------------------------------------------------------- 消息与生命周期

    chrome.runtime.onMessage.addListener(message => {
        if (state.disposed) return;
        if (message?.Message === "tabLocationChanged") {
            if (Number(message.tabId) !== Number(state.tab?.id)) return;
            resetTabScopedUi();
            refreshAll().catch(() => undefined);
            return;
        }
        if (message?.Message !== "popupAddData") return;
        const data = message.data;
        if (!state.tab || Number(data?.tabId) !== Number(state.tab.id)) return;
        frames.candidateTicket += 1;
        const index = state.candidates.findIndex(item => String(item.requestId) === String(data.requestId));
        const item = { ...data, __scope: "current" };
        delete item.frameDataUrl;
        if (index >= 0) state.candidates[index] = item;
        else state.candidates.push(item);
        // 实时推送与快照两条路径共用同一个上限（保留末尾 400 条，末尾为最新）。
        state.candidates = logic.capCandidates(state.candidates, 400);
        // 数据侧合并突发捕获；渲染仍在下一帧统一发生（P-106）。
        clearTimeout(candidateCoalesceTimer);
        candidateCoalesceTimer = setTimeout(() => {
            if (state.disposed) return;
            rebuildGroups();
        }, CANDIDATE_COALESCE_MS);
    });

    chrome.storage.onChanged.addListener(changes => {
        if (state.disposed || !changes.MediaData) return;
        clearTimeout(snapshotCoalesceTimer);
        snapshotCoalesceTimer = setTimeout(() => {
            if (state.disposed) return;
            refreshCandidates().catch(() => undefined);
        }, CANDIDATE_COALESCE_MS);
    });

    function resetTabScopedUi() {
        frames.candidateTicket += 1;
        frames.plansTicket += 1;
        state.candidates = [];
        state.selections.clear();
        state.drafts.clear();
        state.mediaSelections.clear();
        state.selectedGroupIds.clear();
        state.activeGroupId = "";
        state.batchMode = false;
    }

    /** P-109：关闭即停——不得有任何渲染或定时任务残留。 */
    function dispose() {
        state.disposed = true;
        clearTimeout(toastTimer);
        clearTimeout(taskPollTimer);
        clearTimeout(candidateCoalesceTimer);
        clearTimeout(snapshotCoalesceTimer);
        clearTimeout(searchDebounceTimer);
        searchDebounceTimer = null;
        taskPollTimer = null;
        frames.tabTicket += 1;
        frames.connectionTicket += 1;
        frames.candidateTicket += 1;
        frames.plansTicket += 1;
        candidateList.controller?.dispose();
        taskList.controller?.dispose();
        window.__eagleBridgeDisposed = true;
    }

    window.addEventListener("pagehide", dispose);
    window.addEventListener("beforeunload", dispose);
    window.addEventListener("resize", scheduleFitCanvas);

    // 暴露最小只读测试面：性能门禁（T-EXT-15 / PF-A7）需要在真实 DOM 上断言
    // "状态更新后列表容器未被整体重建"、固定行高与窗口大小。不改变任何行为。
    window.__eagleBridgePopup = {
        createVirtualList: virtualList.create,
        constants: {
            rowHeight: virtualList.ROW_HEIGHT_PX,
            visibleRows: virtualList.VISIBLE_ROWS,
            overscanAbove: virtualList.OVERSCAN_ABOVE_ROWS,
            overscanBelow: virtualList.OVERSCAN_BELOW_ROWS,
            taskPollMinMs: TASK_POLL_MIN_MS
        },
        state: () => state,
        listContainer: () => root.querySelector("#bridgeGroupList"),
        render: () => {
            candidateList.controller?.update();
            renderInspector();
            renderCandidateFooter();
        },
        setGroups: groups => {
            state.groups = groups;
            candidateList.controller?.setItems(groups);
        },
        dispose
    };

    (async () => {
        fitCanvas();
        initShell();
        // 首帧后再量一次：弹窗此时才按内容定完尺寸（侧边栏则本来就是最终尺寸）。
        scheduleFitCanvas();
        loadDebugCaptureState();
        loadSortOrder();
        loadButtonState().catch(() => undefined);
        await refreshAll();
    })().catch(error => {
        if (state.disposed) return;
        const inspector = root.querySelector("#bridgeInspector");
        if (!inspector) return;
        clearChildren(inspector);
        inspector.appendChild(el("div", {
            className: "bridge-empty-state",
            children: [
                el("h2", { text: t("connectionError") }),
                el("p", { text: String(error?.message || error) })
            ]
        }));
    });
})();
