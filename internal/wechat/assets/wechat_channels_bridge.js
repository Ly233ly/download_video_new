(function () {
  "use strict";

  const SESSION = "__DOWNLOAD_STATION_SESSION__";
  const ENDPOINT = `/__download_station_wechat__/candidate?token=${SESSION}`;
  const MAX_SEEN = 500;
  const seen = new Map();
  const issuedOriginalStates = new Map();
  const currentDetailPayloads = new Map();
  let latestDetailPayloadTemplate = null;
  const downloadsInFlight = new Set();
  const ACTIVE_DETAIL_METHODS = new Set([
    "finderGetCommentDetail",
  ]);
  const videoBindings = new WeakMap();
  let capturedOriginalIssuer = null;
  let capturedFeedDetail = null;
  let activeObjectId = "";
  let activeVersion = 0;
  let publishedActiveObjectId = "";
  let uiRefreshTimer = 0;
  let activeRefreshTimer = 0;
  let menuCloseTimer = 0;
  const originalFetch = window.fetch;

  function text(value, maxLength) {
    return typeof value === "string" ? value.trim().slice(0, maxLength) : "";
  }

  function number(value) {
    const parsed = Number(value);
    return Number.isFinite(parsed) && parsed >= 0 ? parsed : 0;
  }

  function firstText(values, maxLength) {
    for (const value of values) {
      const result = text(value, maxLength);
      if (result) return result;
    }
    return "";
  }

  function decodeKey(value) {
    if (typeof value === "bigint") return value > 0n ? value.toString() : "";
    if (typeof value === "number") {
      return Number.isSafeInteger(value) && value > 0 ? String(value) : "";
    }
    const result = text(value, 32);
    return /^(?:0[xX][0-9a-fA-F]+|[0-9]+)$/.test(result) && !/^0+$/.test(result)
      ? result
      : "";
  }

  function feedId(value) {
    const result = text(value, 128);
    return /^[A-Za-z0-9_-]{4,128}$/.test(result) ? result : "";
  }

  function mediaItem(value) {
    if (!value || typeof value !== "object") return null;
    const url = text(value.url || value.mediaUrl || value.playUrl, 8192);
    if (!/^https:\/\//i.test(url)) return null;
    const specs = Array.isArray(value.spec) ? value.spec.slice(0, 32).map((spec) => ({
      width: number(spec && spec.width),
      height: number(spec && spec.height),
      durationMs: number(spec && spec.durationMs),
      fileFormat: text(spec && spec.fileFormat, 64),
      bitrate: number(spec && (spec.videoBitrate || spec.bitRate)),
    })).filter((spec) => spec.fileFormat) : [];
    return {
      url,
      urlToken: text(value.urlToken, 8192),
      issuedOriginalUrls: Array.isArray(value.issuedOriginalUrls)
        ? value.issuedOriginalUrls.slice(0, 8).map(function (item) {
          return text(item, 8192);
        }).filter(Boolean)
        : [],
      decodeKey: decodeKey(value.decodeKey),
      mediaType: number(value.mediaType),
      width: number(value.width),
      height: number(value.height),
      durationMs: number(value.durationMs) || number(value.videoPlayLen) * 1000,
      fileSize: number(value.fileSize),
      coverUrl: text(value.coverUrl || value.coverURL, 8192),
      specs,
    };
  }

  function normalizeFeed(value) {
    if (!value || typeof value !== "object") return null;
    const objectDescription = value.objectDesc || value.object_desc;
    const firstAttachment = value.attachmentList
      && Array.isArray(value.attachmentList.attachments)
      ? value.attachmentList.attachments[0]
      : null;
    const attachedDescription = firstAttachment
      && firstAttachment.video
      && firstAttachment.video.video
      && firstAttachment.video.video.desc
      && typeof firstAttachment.video.video.desc === "object"
      ? firstAttachment.video.video.desc
      : null;
    // WeChat 4.1.12 refreshes the live playback credential inside
    // attachmentList while objectDesc may retain the earlier token. This is
    // the same precedence used by the current native Feed.media getter.
    const description = objectDescription || attachedDescription;
    const rawMedia = attachedDescription && Array.isArray(attachedDescription.media)
      && attachedDescription.media.length
      ? attachedDescription.media
      : description && Array.isArray(description.media)
        ? description.media
        : value.media;
    if (!description || !Array.isArray(rawMedia)) return null;
    const objectId = feedId(value.id || value.objectId || value.objectid);
    if (!objectId) return null;
    const media = rawMedia.map(mediaItem).filter(Boolean);
    if (!media.length) return null;
    const contact = value.contact && typeof value.contact === "object" ? value.contact : {};
    const reportedSource = text(value.source_url || value.sourceUrl, 8192);
    const pageSource = location.href.includes(objectId) ? location.href : "";
    return {
      action: "candidate",
      objectId,
      nonceId: text(value.objectNonceId || value.nonceId, 256),
      title: firstText([
        objectDescription && objectDescription.description,
        objectDescription && objectDescription.flowCardDesc && objectDescription.flowCardDesc.description,
        objectDescription && objectDescription.finderNewlifeDesc && objectDescription.finderNewlifeDesc.richTextTitle,
        description.description,
        value.description,
      ], 500),
      author: text(contact.nickname || value.nickname, 160),
      authorId: text(contact.username || value.username, 160),
      authorAvatar: text(contact.headUrl || contact.avatarUrl, 8192),
      sourceUrl: reportedSource || pageSource,
      createdAt: number(value.createtime || value.createTime),
      media,
    };
  }

  function request(payload) {
    var body = JSON.stringify(payload);
    if (body.length > 500000) return Promise.reject(new Error("请求内容过大"));
    return fetch(ENDPOINT, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: body,
      credentials: "same-origin",
      cache: "no-store",
    }).then(function (response) {
      if (!response || response.ok === false) {
        throw new Error("HTTP " + (response && response.status || 500));
      }
      if (typeof response.json !== "function") return {};
      return response.json().catch(function () { return {}; });
    });
  }

  function postDiagnostic(payload) {
    request(payload).catch(function () {});
  }

  function objectIdFromLocation() {
    const href = String(location && location.href || "");
    const matches = knownObjectIdsInValue(href);
    return matches.size === 1 ? matches.values().next().value : "";
  }

  function knownObjectIdsInValue(value) {
    let haystack = text(value, 8192);
    if (!haystack) return new Set();
    try { haystack = decodeURIComponent(haystack); } catch (_error) {}
    const matches = new Set();
    for (const objectId of seen.keys()) {
      const escaped = objectId.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
      const pattern = new RegExp("(?:^|[^A-Za-z0-9_-])" + escaped + "(?:$|[^A-Za-z0-9_-])");
      if (pattern.test(haystack)) matches.add(objectId);
    }
    return matches;
  }

  function markActive(objectId) {
    let changed = false;
    if (objectId && seen.has(objectId)) {
      if (activeObjectId !== objectId) {
        activeObjectId = objectId;
        activeVersion = Math.max(activeVersion + 1, Date.now() * 1000);
        changed = true;
      }
      syncCandidate(seen.get(objectId));
      scheduleIssuedOriginalResolution(objectId);
    }
    if (changed) scheduleUiRefresh();
  }

  function publishActive(entry) {
    if (!entry || activeObjectId !== entry.feed.objectId) return;
    if (publishedActiveObjectId === entry.feed.objectId || entry.activating) return;
    const version = activeVersion;
    entry.activating = true;
    request({
      action: "active",
      objectId: entry.feed.objectId,
      version,
    }).then(function (result) {
      if (
        activeObjectId === entry.feed.objectId
        && version === activeVersion
        && result
        && result.action === "active"
        && result.accepted !== false
      ) {
        publishedActiveObjectId = entry.feed.objectId;
        scheduleUiRefresh();
      }
    }).catch(function () {
      // 当前视频可能仍在提交媒体信息；下一次播放/识别事件会自动重试。
    }).finally(function () {
      entry.activating = false;
    });
  }

  function syncCandidate(entry) {
    if (!entry) return;
    if (entry.candidate && !entry.dirty) {
      publishActive(entry);
      return;
    }
    if (entry.pending) return;
    entry.pending = true;
    request(Object.assign({}, entry.feed, { current: false })).then(function (result) {
      const current = seen.get(entry.feed.objectId);
      if (current && result && result.candidate) {
        current.candidate = result.candidate;
        current.dirty = false;
        publishActive(current);
        scheduleUiRefresh();
      }
    }).catch(function (err) {
      console.warn("[留底桌面端] 提交候选失败:", String(err).slice(0, 200));
    }).finally(function () {
      const current = seen.get(entry.feed.objectId);
      if (current) current.pending = false;
    });
  }

  function accept(feed) {
    if (!feed) return;
    const signature = JSON.stringify({
      title: feed.title,
      author: feed.author,
      media: feed.media.map((item) => [
        item.url,
        item.urlToken,
        item.width,
        item.height,
        item.fileSize,
        item.specs,
        item.issuedOriginalUrls,
      ]),
    });
    const previous = seen.get(feed.objectId);
    if (previous && previous.signature === signature) {
      if (objectIdFromLocation() === feed.objectId) markActive(feed.objectId);
      else syncCandidate(previous);
      return;
    }
    seen.delete(feed.objectId);
    const entry = {
      signature,
      feed,
      candidate: previous && previous.candidate || null,
      pending: false,
      activating: false,
      dirty: true,
    };
    seen.set(feed.objectId, entry);
    while (seen.size > MAX_SEEN) {
      const oldest = seen.keys().next().value;
      if (oldest === activeObjectId) {
        const active = seen.get(oldest);
        seen.delete(oldest);
        seen.set(oldest, active);
        continue;
      }
      seen.delete(oldest);
    }
    if (objectIdFromLocation() === feed.objectId) markActive(feed.objectId);
    else syncCandidate(entry);
    scheduleUiRefresh();
  }

  function issuedOriginalUrl(value) {
    const raw = text(value, 8192);
    if (!raw) return "";
    try {
      const parsed = new URL(raw);
      const hostname = parsed.hostname.toLowerCase();
      if (parsed.protocol !== "https:") return "";
      if (hostname !== "finder.video.qq.com" && !hostname.endsWith(".finder.video.qq.com")) {
        return "";
      }
      if (!/\/stodownload$/i.test(parsed.pathname)) return "";
      if (!parsed.searchParams.get("encfilekey") || !parsed.searchParams.get("token")) return "";
      parsed.hash = "";
      return parsed.href;
    } catch (_error) {
      return "";
    }
  }

  function originalSelectorUrl(value) {
    const raw = issuedOriginalUrl(value);
    if (!raw) return "";
    try {
      const parsed = new URL(raw);
      parsed.searchParams.set("X-snsvideoflag", "original");
      return issuedOriginalUrl(parsed.href);
    } catch (_error) {
      return "";
    }
  }

  function withoutQualitySelector(value) {
    const raw = issuedOriginalUrl(value);
    if (!raw) return "";
    try {
      const parsed = new URL(raw);
      for (const name of Array.from(parsed.searchParams.keys())) {
        if (String(name).toLowerCase() === "x-snsvideoflag") {
          parsed.searchParams.delete(name);
        }
      }
      return issuedOriginalUrl(parsed.href);
    } catch (_error) {
      return "";
    }
  }

  function expandOriginalUrls(values) {
    const result = [];
    for (const value of values || []) {
      // The August 2026 rollout is split: some CDN cohorts require the
      // explicit original selector, while older cohorts infer the source file
      // when the rendition selector is absent. Keep the exact signed URL too.
      for (const candidate of [
        originalSelectorUrl(value),
        withoutQualitySelector(value),
        issuedOriginalUrl(value),
      ]) {
        if (candidate && !result.includes(candidate)) result.push(candidate);
        if (result.length >= 8) return result;
      }
    }
    return result;
  }

  function shareShortUri(value) {
    const raw = text(value, 8192);
    if (!raw) return "";
    try {
      const parsed = new URL(raw, location.href);
      const match = parsed.pathname.match(/\/sph\/([A-Za-z0-9_-]{4,128})/);
      return match ? match[1] : text(parsed.searchParams.get("id"), 128);
    } catch (_error) {
      return "";
    }
  }

  function sharedFeedInfo(value) {
    if (!value || typeof value !== "object") return null;
    const layers = [value];
    if (value.data && typeof value.data === "object") layers.push(value.data);
    if (value.data && value.data.data && typeof value.data.data === "object") {
      layers.push(value.data.data);
    }
    for (const data of layers) {
      if (data.feedInfo && typeof data.feedInfo === "object") return data.feedInfo;
      if (data.feedinfo && typeof data.feedinfo === "object") return data.feedinfo;
    }
    return null;
  }

  function sharedFeedH5Url(value) {
    if (!value || typeof value !== "object") return "";
    const data = value.data && typeof value.data === "object" ? value.data : value;
    const object = data.object && typeof data.object === "object" ? data.object : null;
    const firstObject = Array.isArray(object) ? object[0] : object;
    const firstUrl = Array.isArray(data.urlList) ? data.urlList[0] : null;
    return firstText([
      data.feedH5Url,
      data.feedH5URL,
      firstObject && firstObject.feedH5Url,
      firstObject && firstObject.feedH5URL,
      firstUrl && firstUrl.feedH5Url,
      firstUrl && firstUrl.feedH5URL,
    ], 8192);
  }

  function sharedFeedRequestProfile(value) {
    const raw = text(value, 8192);
    if (!raw) return null;
    try {
      const parsed = new URL(raw, location.href);
      const generalToken = text(parsed.searchParams.get("token"), 4096);
      const exportId = text(parsed.searchParams.get("eid"), 1024);
      const shortUri = shareShortUri(parsed.href);
      // Current finder-preview flow signs the response against both dynamic
      // values. Never invent or persist them; use the page-issued values.
      if (generalToken && exportId) {
        return {
          mode: "export",
          body: { baseReq: { generalToken: generalToken }, exportId: exportId },
        };
      }
      // Compatibility for older share URLs that still expose only /sph/id.
      if (shortUri) {
        return {
          mode: "short",
          body: { baseReq: { generalToken: "" }, shortUri: shortUri },
        };
      }
    } catch (_error) {}
    return null;
  }

  function captureOriginalIssuer(apiContext) {
    if (!apiContext || (typeof apiContext !== "object" && typeof apiContext !== "function")) {
      return false;
    }
    try {
      let captured = false;
      const issuerMethod = apiContext.finderGetFeedH5Url;
      if (typeof issuerMethod === "function") {
        capturedOriginalIssuer = function (payload) {
          return issuerMethod.call(apiContext, payload);
        };
        captured = true;
      }
      const detailMethod = apiContext.finderGetCommentDetail;
      if (typeof detailMethod === "function") {
        capturedFeedDetail = function (payload) {
          return detailMethod.call(apiContext, payload);
        };
        captured = true;
      }
      return captured;
    } catch (_error) {
      return false;
    }
  }

  function originalIssuer() {
    if (typeof capturedOriginalIssuer === "function") return capturedOriginalIssuer;
    try {
      const wxu = globalThis.WXU;
      if (wxu && wxu.API && typeof wxu.API.finderGetFeedH5Url === "function") {
        return function (payload) {
          return wxu.API.finderGetFeedH5Url(payload);
        };
      }
    } catch (_error) {}
    return null;
  }

  function feedDetailIssuer() {
    if (typeof capturedFeedDetail === "function") return capturedFeedDetail;
    try {
      const wxu = globalThis.WXU;
      if (wxu && wxu.API && typeof wxu.API.finderGetCommentDetail === "function") {
        return function (payload) {
          return wxu.API.finderGetCommentDetail(payload);
        };
      }
    } catch (_error) {}
    return null;
  }

  function captureCurrentDetailPayload(value, sourceMethod, apiArguments) {
    if (sourceMethod !== "finderGetCommentDetail") return;
    const payload = Array.isArray(apiArguments) && apiArguments[0]
      && typeof apiArguments[0] === "object"
      ? apiArguments[0]
      : null;
    if (!payload || payload.encrypted_objectid) return;
    const objectId = feedId(payload.objectid || payload.objectId);
    if (!objectId) return;
    const resultIds = authoritativeDetailIds(value, sourceMethod);
    if (resultIds.length && !resultIds.includes(objectId)) return;
    const dynamic = {};
    // Preserve the real request shape in page memory. WeChat adds rollout-
    // specific account/request fields over time; copying only a hard-coded
    // allow-list caused the replay to lose required fields. Nothing from this
    // object is posted to the desktop service or persisted.
    for (const name of Object.keys(payload).slice(0, 64)) {
      const item = payload[name];
      if (typeof item === "function" || typeof item === "symbol") continue;
      dynamic[name] = item;
    }
    dynamic.objectid = objectId;
    dynamic.needObject = 1;
    currentDetailPayloads.set(objectId, dynamic);
    // Preserve the current viewer/account rollout fields as an in-memory
    // template. Preloaded feeds may arrive before their own detail request;
    // adapting the real page payload avoids a hard-coded account field list.
    latestDetailPayloadTemplate = Object.assign({}, dynamic);
  }

  function requestCurrentDetailRefresh(objectId) {
    const entry = seen.get(objectId);
    const nonceId = text(entry && entry.feed && entry.feed.nonceId, 256);
    let payload = currentDetailPayloads.get(objectId);
    if (!payload && latestDetailPayloadTemplate && nonceId) {
      payload = Object.assign({}, latestDetailPayloadTemplate, {
        objectid: objectId,
        objectNonceId: nonceId,
      });
    }
    if (!payload && nonceId) {
      // Current WeChat 4.1.12 media-refresh request. finderGetCommentDetail
      // itself dynamically supplies finderBasereq, requestId and account auth.
      payload = {
        objectid: objectId,
        objectNonceId: nonceId,
        needObject: 1,
        lastBuffer: "",
        scene: 146,
        direction: 2,
        identityScene: 2,
        pullScene: 8,
        encrypted_objectid: "",
      };
    }
    const issueDetail = feedDetailIssuer();
    if (!payload || !issueDetail) return Promise.resolve(null);
    const canonicalObjectId = objectId.includes("_") ? objectId.split("_")[0] : objectId;
    const attempts = [];
    function addAttempt(candidate) {
      const signature = JSON.stringify(candidate);
      if (!attempts.some(function (item) { return item.signature === signature; })) {
        attempts.push({ signature, payload: candidate });
      }
    }
    // First replay the exact payload that the current signed-in player used.
    addAttempt(Object.assign({}, payload, {
      objectid: canonicalObjectId,
      needObject: 1,
    }));
    // WeChat 4.1.12.55 refreshes attachmentList media through pullScene 8.
    // Keep every captured viewer/session field and change only the feed target.
    addAttempt(Object.assign({}, payload, {
      objectid: canonicalObjectId,
      objectNonceId: nonceId || payload.objectNonceId,
      needObject: 1,
      lastBuffer: Object.prototype.hasOwnProperty.call(payload, "lastBuffer")
        ? payload.lastBuffer
        : "",
      scene: Object.prototype.hasOwnProperty.call(payload, "scene") ? payload.scene : 146,
      direction: Object.prototype.hasOwnProperty.call(payload, "direction") ? payload.direction : 2,
      identityScene: Object.prototype.hasOwnProperty.call(payload, "identityScene")
        ? payload.identityScene
        : 2,
      pullScene: 8,
      encrypted_objectid: "",
    }));

    function tryNext(index, previousError) {
      if (index >= attempts.length) {
        return Promise.reject(previousError || new Error("当前播放器刷新未返回媒体凭证"));
      }
      return Promise.resolve(issueDetail(attempts[index].payload)).then(function (detail) {
        const result = detailOriginalProfile(detail, objectId);
        if (!result || !result.urls.length) {
          throw new Error("当前播放器刷新未返回媒体凭证");
        }
        return result;
      }).catch(function (error) {
        return tryNext(index + 1, error);
      });
    }
    return tryNext(0, null).then(function (result) {
      postDiagnostic({
        action: "diagnostic",
        reason: "original_refresh_ready",
        count: 1,
      });
      return result;
    }).catch(function (error) {
      postDiagnostic({
        action: "diagnostic",
        reason: "original_refresh_failed",
        count: 1,
      });
      throw error;
    });
  }

  function sharedDynamicExportId(value) {
    if (!value || typeof value !== "object") return "";
    const layers = [value];
    if (value.data && typeof value.data === "object") layers.push(value.data);
    if (value.data && value.data.data && typeof value.data.data === "object") {
      layers.push(value.data.data);
    }
    for (const data of layers) {
      const scene = data.sceneInfo && typeof data.sceneInfo === "object" ? data.sceneInfo : null;
      const exportId = text(scene && scene.dynamicExportId, 512);
      if (exportId) return exportId;
    }
    return "";
  }

  function joinedMediaUrl(item) {
    if (!item || typeof item !== "object") return "";
    const base = text(item.url || item.mediaUrl || item.playUrl, 8192);
    const token = text(item.urlToken, 8192);
    if (!base) return "";
    if (!token) return issuedOriginalUrl(base);
    const separator = token.startsWith("?") || token.startsWith("&")
      ? ""
      : base.includes("?") ? "&" : "?";
    return issuedOriginalUrl(base + separator + token);
  }

  function detailOriginalProfile(value, expectedObjectId) {
    if (!value || typeof value !== "object") return null;
    const data = value.data && typeof value.data === "object" ? value.data : value;
    const direct = data.object;
    const objects = Array.isArray(direct) ? direct : direct && typeof direct === "object" ? [direct] : [];
    for (const item of objects) {
      const feed = normalizeFeed(item);
      if (!feed || feed.objectId !== expectedObjectId) continue;
      const urls = [];
      let selectedDecodeKey = "";
      for (const media of feed.media) {
        const url = joinedMediaUrl(media);
        if (url && !urls.includes(url)) urls.push(url);
        if (!selectedDecodeKey) selectedDecodeKey = decodeKey(media.decodeKey);
      }
      if (urls.length) return { urls: urls.slice(0, 8), decodeKey: selectedDecodeKey };
    }
    return null;
  }

  function requestSharedDetail(profile, objectId) {
    const directFeedInfo = sharedFeedInfo(profile);
    const directUrls = sharedOriginalUrls(directFeedInfo);
    const directResult = directUrls.length ? {
      urls: directUrls,
      decodeKey: decodeKey(directFeedInfo && directFeedInfo.decodeKey),
    } : null;
    const encryptedObjectId = sharedDynamicExportId(profile);
    const issueDetail = feedDetailIssuer();
    if (!encryptedObjectId) {
      return directResult
        ? Promise.resolve(directResult)
        : Promise.reject(new Error("分享详情未返回 dynamicExportId"));
    }
    if (!issueDetail) {
      return directResult
        ? Promise.resolve(directResult)
        : Promise.reject(new Error("视频号详情签发接口尚未就绪"));
    }
    const attempts = [];
    function addAttempt(pullScene) {
      // Start with the exact payload shape observed from this signed-in
      // viewer. finderGetCommentDetail itself adds the live finderBasereq,
      // requestId, h5AuthToken and client-report context; retaining the page
      // fields here also carries rollout-only account parameters that a fixed
      // allow-list would lose.
      const payload = Object.assign({}, latestDetailPayloadTemplate || {});
      delete payload.objectid;
      delete payload.objectId;
      delete payload.objectNonceId;
      payload.needObject = 1;
      payload.lastBuffer = "";
      payload.scene = 141;
      payload.direction = 2;
      payload.identityScene = 2;
      payload.pullScene = pullScene;
      payload.encrypted_objectid = encryptedObjectId;
      const signature = JSON.stringify(payload);
      if (!attempts.some(function (item) { return item.signature === signature; })) {
        attempts.push({ signature: signature, payload: payload });
      }
    }
    // Current 4.1.12.55 media refresh uses scene 8. Keep the earlier share
    // scene as a bounded compatibility attempt for accounts not yet migrated.
    addAttempt(8);
    addAttempt(6);

    function tryNext(index, previousError) {
      if (index >= attempts.length) {
        if (directResult) return Promise.resolve(directResult);
        return Promise.reject(previousError || new Error("视频号分享详情未签发原始视频地址"));
      }
      return Promise.resolve(issueDetail(attempts[index].payload)).then(function (detail) {
        const result = detailOriginalProfile(detail, objectId);
        if (!result || !result.urls.length) {
          throw new Error("视频号分享详情未签发原始视频地址");
        }
        const urls = [];
        for (const value of [...result.urls, ...(directResult ? directResult.urls : [])]) {
          if (value && !urls.includes(value)) urls.push(value);
        }
        return {
          urls: urls.slice(0, 8),
          decodeKey: result.decodeKey || (directResult && directResult.decodeKey) || "",
        };
      }).catch(function (error) {
        return tryNext(index + 1, error);
      });
    }
    return tryNext(0, null);
  }

  function sharedOriginalUrls(feedInfo) {
    if (!feedInfo) return [];
    const candidates = [
      feedInfo.originVideoUrl,
      feedInfo.videoUrl,
      feedInfo.h264VideoInfo && feedInfo.h264VideoInfo.videoUrl,
      feedInfo.h265VideoInfo && feedInfo.h265VideoInfo.videoUrl,
    ];
    const result = [];
    for (const value of candidates) {
      const url = issuedOriginalUrl(value);
      if (url && !result.includes(url)) result.push(url);
    }
    return result.slice(0, 8);
  }

  function requestSharedFeed(profile) {
    if (!profile || !profile.body) {
      return Promise.reject(new Error("视频号未返回完整分享详情参数"));
    }
    const rid = Math.floor(Date.now() / 1000).toString(16)
      + "-"
      + Math.random().toString(16).slice(2, 10).padEnd(8, "0");
    const api = "/finder-preview/api/feed/get_feed_info?_rid="
      + encodeURIComponent(rid)
      + "&_pageUrl=https%3A%2F%2Fchannels.weixin.qq.com%2Ffinder-preview%2Fpages%2Ffeed";
    return originalFetch.call(window, api, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify(profile.body),
      credentials: "include",
      cache: "no-store",
    }).then(function (response) {
      if (!response || response.ok === false) {
        throw new Error("原画签发接口 HTTP " + (response && response.status || 500));
      }
      return response.json();
    });
  }

  function bestOriginalMediaIndex(media) {
    let selected = -1;
    let score = -1;
    for (let index = 0; index < media.length; index += 1) {
      const item = media[index] || {};
      if (!number(item.fileSize) || !number(item.width) || !number(item.height)) continue;
      const candidateScore = number(item.fileSize) + number(item.width) * number(item.height);
      if (candidateScore > score) {
        selected = index;
        score = candidateScore;
      }
    }
    return selected;
  }

  function waitForCandidateSync(objectId) {
    const deadline = Date.now() + 5000;
    return new Promise(function (resolve, reject) {
      function poll() {
        const current = seen.get(objectId);
        if (current && current.candidate && !current.dirty && !current.pending) {
          resolve(true);
          return;
        }
        if (Date.now() >= deadline) {
          reject(new Error("原画地址提交桌面端超时"));
          return;
        }
        setTimeout(poll, 50);
      }
      poll();
    });
  }

  function resolveIssuedOriginal(objectId) {
    const existingState = issuedOriginalStates.get(objectId);
    if (existingState && existingState.promise) return existingState.promise;
    if (existingState && existingState.done) return Promise.resolve(existingState.ok);
    const entry = seen.get(objectId);
    const issueOriginal = originalIssuer();
    if (!entry || !issueOriginal) {
      return Promise.reject(new Error("视频号原画签发接口尚未就绪"));
    }
    const state = existingState || { attempts: 0, done: false, ok: false, promise: null };
    state.attempts += 1;
    const refreshPromise = requestCurrentDetailRefresh(objectId).catch(function () {
      return null;
    });
    const sharedPromise = Promise.resolve(issueOriginal({ objectId: objectId }))
      .then(function (result) {
        const profile = sharedFeedRequestProfile(sharedFeedH5Url(result));
        if (!profile) throw new Error("视频号未返回 token/eid 或分享短链");
        return requestSharedFeed(profile);
      })
      .then(function (profile) {
        return requestSharedDetail(profile, objectId);
      }).then(function (issued) {
        return { issued: issued, error: null };
      }).catch(function (error) {
        return { issued: null, error: error };
      });
    const promise = Promise.all([sharedPromise, refreshPromise])
      .then(function (results) {
        const shared = results[0];
        const refreshed = results[1];
        const urls = [];
        let selectedDecodeKey = "";
        for (const profile of [shared.issued, refreshed]) {
          if (!profile) continue;
          for (const url of profile.urls || []) {
            if (url && !urls.includes(url)) urls.push(url);
          }
          if (!selectedDecodeKey) selectedDecodeKey = decodeKey(profile.decodeKey);
        }
        if (!urls.length) throw shared.error || new Error("视频号未签发可用媒体地址");
        return { urls: expandOriginalUrls(urls), decodeKey: selectedDecodeKey };
      })
      .then(function (issued) {
        const urls = issued.urls;
        const current = seen.get(objectId);
        if (!current) throw new Error("视频号候选已过期");
        const media = current.feed.media.map(function (item) {
          return Object.assign({}, item, {
            specs: Array.isArray(item.specs) ? item.specs.map(function (spec) {
              return Object.assign({}, spec);
            }) : [],
          });
        });
        const index = bestOriginalMediaIndex(media);
        if (index < 0) throw new Error("feed 缺少可验证的原画大小或分辨率");
        media[index].issuedOriginalUrls = urls;
        const sharedDecodeKey = decodeKey(issued.decodeKey);
        if (sharedDecodeKey) media[index].decodeKey = sharedDecodeKey;
        state.done = true;
        state.ok = true;
        // finder.video.qq.com is deliberately left on WeChat's native TLS
        // transport. Do not consume a possibly one-use source URL merely to
        // warm/capture its request; the desktop downloads the page-issued URL
        // directly and performs byte/resolution verification.
        state.warmed = true;
        state.promise = null;
        issuedOriginalStates.set(objectId, state);
        accept(Object.assign({}, current.feed, { media: media }));
        return waitForCandidateSync(objectId).then(function () {
          postDiagnostic({
            action: "diagnostic",
            reason: "original_issuer_ready",
            count: 1,
          });
          return true;
        });
      }).catch(function (error) {
        state.promise = null;
        state.done = false;
        state.ok = false;
        if (state.attempts >= 3) state.done = true;
        issuedOriginalStates.set(objectId, state);
        if (state.done) {
          postDiagnostic({
            action: "diagnostic",
            reason: "original_issuer_failed",
            count: 1,
          });
        }
        throw error;
      });
    state.promise = promise;
    issuedOriginalStates.set(objectId, state);
    return promise;
  }

  function warmIssuedOriginal(objectId) {
    const state = issuedOriginalStates.get(objectId);
    if (!state || !state.done || !state.ok) {
      return Promise.reject(new Error("视频号原画地址尚未签发"));
    }
    if (state.warmed) return Promise.resolve(true);
    if (state.warmPromise) return state.warmPromise;
    const entry = seen.get(objectId);
    const media = entry && entry.feed && Array.isArray(entry.feed.media)
      ? entry.feed.media
      : [];
    const index = bestOriginalMediaIndex(media);
    const urls = index >= 0 && Array.isArray(media[index].issuedOriginalUrls)
      ? media[index].issuedOriginalUrls.map(issuedOriginalUrl).filter(Boolean)
      : [];
    if (!urls.length) return Promise.reject(new Error("视频号原画地址已经过期"));

    // 2026-08 后 finder.video.qq.com 会校验发起请求的微信页面会话。
    // 微信当前内置 Chromium 会拒绝 no-cors + Range 的组合，因此这里
    // 使用与视频号前端一致的原生 fetch，并在收到响应头后取消响应体。
    // 本地代理此时已经捕获这条新签名地址的精确浏览器请求上下文。
    function warmOne(url) {
      const controller = typeof AbortController === "function" ? new AbortController() : null;
      let timer = 0;
      const options = {
        method: "GET",
        credentials: "include",
        cache: "no-store",
      };
      if (controller) options.signal = controller.signal;
      const request = Promise.resolve(originalFetch.call(window, url, options)).then(function (response) {
        if (response && response.body && typeof response.body.cancel === "function") {
          Promise.resolve(response.body.cancel()).catch(function () {});
        }
        if (response && response.type !== "opaque" && response.ok === false) {
          throw new Error("微信页面原画请求 HTTP " + (response.status || 500));
        }
        return true;
      });
      const timeout = new Promise(function (_resolve, reject) {
        timer = setTimeout(function () {
          if (controller) controller.abort();
          reject(new Error("微信页面验证原画地址超时"));
        }, 8000);
      });
      return Promise.race([request, timeout]).finally(function () {
        if (timer) clearTimeout(timer);
      });
    }
    // A 200 response can still be the currently playing 720p rendition. Issue
    // every bounded candidate so the proxy can select the one whose response
    // length exactly matches the feed-declared source file.
    const warmPromise = Promise.all(urls.map(function (url) {
      return warmOne(url).then(function () { return true; }).catch(function () { return false; });
    })).then(function (results) {
      if (!results.some(Boolean)) throw new Error("微信页面未接受任何原画地址");
      state.warmed = true;
      state.warmPromise = null;
      issuedOriginalStates.set(objectId, state);
      postDiagnostic({
        action: "diagnostic",
        reason: "original_page_session_ready",
        count: 1,
      });
      // 请求头在代理线程中先于响应处理到达；短暂让出事件循环，保证
      // 随后的 download 任务读取到刚刚绑定的请求上下文。
      return new Promise(function (resolve) { setTimeout(function () { resolve(true); }, 250); });
    }).catch(function (error) {
      state.warmed = true;
      state.warmPromise = null;
      issuedOriginalStates.set(objectId, state);
      postDiagnostic({
        action: "diagnostic",
        reason: "original_page_session_failed",
        count: 1,
      });
      throw error;
    });
    state.warmPromise = warmPromise;
    issuedOriginalStates.set(objectId, state);
    return warmPromise;
  }

  function scheduleIssuedOriginalResolution(objectId) {
    const state = issuedOriginalStates.get(objectId);
    if (state && (state.done || state.promise)) return;
    const delay = state && state.attempts ? 600 : 80;
    setTimeout(function () {
      resolveIssuedOriginal(objectId).catch(function () {
        const current = issuedOriginalStates.get(objectId);
        if (current && !current.done) scheduleIssuedOriginalResolution(objectId);
      });
    }, delay);
  }

  function authoritativeDetailIds(value, sourceMethod) {
    if (!ACTIVE_DETAIL_METHODS.has(text(sourceMethod, 64))) return [];
    const data = value && typeof value === "object" ? value.data : null;
    const direct = data && typeof data === "object" ? data.object : null;
    const objects = Array.isArray(direct) ? direct : direct && typeof direct === "object" ? [direct] : [];
    const ids = [];
    for (const item of objects) {
      const normalized = normalizeFeed(item);
      if (normalized && !ids.includes(normalized.objectId)) ids.push(normalized.objectId);
    }
    return ids;
  }

  function scan(value, sourceMethod) {
    const authoritative = authoritativeDetailIds(value, sourceMethod);
    const queue = [value];
    const visited = new Set();
    const matched = [];
    let count = 0;
    let unmatched = 0;
    let cursor = 0;
    while (cursor < queue.length && count < 2000) {
      const item = queue[cursor];
      cursor += 1;
      if (!item || typeof item !== "object" || visited.has(item)) continue;
      visited.add(item);
      count += 1;
      const normalized = normalizeFeed(item);
      accept(normalized);
      if (normalized) matched.push(normalized.objectId);
      if (!normalized && !feedId(item.id || item.objectId || item.objectid)) {
        const description = item.objectDesc || item.object_desc;
        const media = description && Array.isArray(description.media) ? description.media : item.media;
        if (Array.isArray(media) && media.some(mediaItem)) unmatched += 1;
      }
      if (Array.isArray(item)) {
        for (const child of item.slice(0, 200)) queue.push(child);
      } else {
        for (const [key, child] of Object.entries(item)) {
          if (/cookie|authorization|token|trace|buffer/i.test(key)) continue;
          if (child && typeof child === "object") queue.push(child);
        }
      }
    }
    const unique = Array.from(new Set(matched));
    if (authoritative.length === 1) {
      bindCurrentPlayingVideo(authoritative[0], "detail");
      markActive(authoritative[0]);
    } else {
      const located = objectIdFromLocation();
      if (located) markActive(located);
    }
    markActivePlayingVideo();
    if (unmatched) {
      postDiagnostic({
        action: "diagnostic",
        reason: "missing_object_id",
        count: Math.min(unmatched, 1000),
      });
    }
    return unique;
  }

  let internalApiObservations = 0;
  function observeInternalApi(value, sourceMethod, apiContext, apiArguments) {
    internalApiObservations += 1;
    const issuerCaptured = captureOriginalIssuer(apiContext);
    captureCurrentDetailPayload(value, sourceMethod, apiArguments);
    if (internalApiObservations === 1 || internalApiObservations % 25 === 0) {
      postDiagnostic({
        action: "diagnostic",
        reason: "internal_api_observed",
        count: internalApiObservations === 1 ? 1 : 25,
      });
    }
    scan(value, sourceMethod);
    if (issuerCaptured && activeObjectId) scheduleIssuedOriginalResolution(activeObjectId);
  }

  Object.defineProperty(globalThis, "__DOWNLOAD_STATION_WECHAT_OBSERVE__", {
    value: observeInternalApi,
    configurable: true,
  });

  function parseJson(value) {
    if (typeof value !== "string" || value.length > 16 * 1024 * 1024) return;
    try { scan(JSON.parse(value)); } catch (_error) {}
  }

  if (globalThis.__DOWNLOAD_STATION_TEST__) {
    globalThis.__DOWNLOAD_STATION_WECHAT_TEST__ = {
      mediaItem,
      normalizeFeed,
      issuedOriginalUrl,
      originalSelectorUrl,
      withoutQualitySelector,
      expandOriginalUrls,
      sharedFeedH5Url,
      sharedFeedRequestProfile,
      sharedDynamicExportId,
      sharedOriginalUrls,
      detailOriginalProfile,
      captureOriginalIssuer,
      captureCurrentDetailPayload,
      requestCurrentDetailRefresh,
      requestSharedDetail,
      sourceUpgradeRequired,
      originalIssuerAvailable: function () { return typeof originalIssuer() === "function"; },
      scan,
      accept,
      entryFromTrigger,
      requestDownload,
      selectDefaultVariant,
      downloadStartedMessage,
      activeObjectId: function () { return activeObjectId; },
      seenCount: function () { return seen.size; },
      setCandidate: function (objectId, candidate) {
        const entry = seen.get(objectId);
        if (!entry) return false;
        entry.candidate = candidate;
        entry.dirty = false;
        return true;
      },
    };
  }

  window.fetch = function (...args) {
    const request = originalFetch.apply(this, args);
    request.then((response) => {
      const type = response.headers && response.headers.get("content-type") || "";
      if (/json|javascript|text/i.test(type)) {
        response.clone().text().then(parseJson).catch(() => {});
      }
    }).catch(() => {});
    return request;
  };

  const originalOpen = XMLHttpRequest.prototype.open;
  XMLHttpRequest.prototype.open = function (...args) {
    this.addEventListener("load", function () {
      if (this.responseType === "" || this.responseType === "text") parseJson(this.responseText);
      else if (this.responseType === "json") scan(this.response);
    }, { once: true });
    return originalOpen.apply(this, args);
  };

  (function () {
    if (typeof Response === "undefined" || !Response.prototype) return;
    var originalJson = Response.prototype.json;
    if (typeof originalJson !== "function") return;
    try {
      Response.prototype.json = function () {
        var result = originalJson.apply(this, arguments);
        if (result && typeof result.then === "function") {
          result.then(scan).catch(function () {});
        }
        return result;
      };
    } catch (_patchError) {
      // 原型可能被冻结或在不同隔离世界中，fetch/XHR 拦截器仍作为后备
    }
  })();

  function comparableMediaPath(value) {
    try {
      const parsed = new URL(value, location.href);
      if (!/^https?:$/i.test(parsed.protocol)) return "";
      return parsed.hostname.toLowerCase() + parsed.pathname;
    } catch (_error) {
      return "";
    }
  }

  function mediaIdentity(value) {
    try {
      const parsed = new URL(value, location.href);
      if (!/^https?:$/i.test(parsed.protocol)) return null;
      let encfilekey = "";
      for (const [name, argument] of parsed.searchParams.entries()) {
        if (name.toLowerCase() === "encfilekey") {
          encfilekey = text(argument, 2048);
          break;
        }
      }
      return {
        path: parsed.hostname.toLowerCase() + parsed.pathname,
        encfilekey,
        sharedPath: /\/stodownload$/i.test(parsed.pathname),
      };
    } catch (_error) {
      return null;
    }
  }

  function feedMediaIdentity(media) {
    return mediaIdentity(text(media && media.url, 8192) + text(media && media.urlToken, 8192));
  }

  function isVisiblePlayingVideo(video) {
    if (!video || video.paused === true || video.ended === true) return false;
    if (video.hidden === true) return false;
    if (typeof window.getComputedStyle === "function") {
      const style = window.getComputedStyle(video);
      if (style && (style.display === "none" || style.visibility === "hidden" || style.opacity === "0")) {
        return false;
      }
    }
    if (typeof video.getClientRects === "function") {
      const rects = Array.from(video.getClientRects());
      if (!rects.length) return false;
      const viewportWidth = number(window.innerWidth)
        || number(document && document.documentElement && document.documentElement.clientWidth);
      const viewportHeight = number(window.innerHeight)
        || number(document && document.documentElement && document.documentElement.clientHeight);
      if (viewportWidth && viewportHeight && !rects.some(function (rect) {
        return number(rect.width) > 0
          && number(rect.height) > 0
          && Number(rect.right) > 0
          && Number(rect.bottom) > 0
          && Number(rect.left) < viewportWidth
          && Number(rect.top) < viewportHeight;
      })) return false;
    }
    return true;
  }

  function playingVideos(scope) {
    if (!scope || typeof scope.querySelectorAll !== "function") return [];
    return Array.from(scope.querySelectorAll("video")).filter(isVisiblePlayingVideo);
  }

  function videoSource(video) {
    return firstText([video && video.currentSrc, video && video.src], 8192);
  }

  function bindVideo(video, objectId, reason) {
    if (!isVisiblePlayingVideo(video) || !objectId || !seen.has(objectId)) return false;
    videoBindings.set(video, {
      objectId,
      reason: text(reason, 32),
      source: videoSource(video),
      duration: Number(video.duration),
    });
    return true;
  }

  function bindCurrentPlayingVideo(objectId, reason) {
    if (!document || typeof document.querySelectorAll !== "function") return false;
    const videos = playingVideos(document);
    return videos.length === 1 ? bindVideo(videos[0], objectId, reason) : false;
  }

  function boundEntryForVideo(video) {
    if (!isVisiblePlayingVideo(video)) return null;
    const binding = videoBindings.get(video);
    if (!binding || !seen.has(binding.objectId)) return null;
    const source = videoSource(video);
    if (binding.source && source && binding.source !== source) {
      videoBindings.delete(video);
      return null;
    }
    const duration = Number(video.duration);
    if (
      Number.isFinite(binding.duration)
      && binding.duration > 0
      && Number.isFinite(duration)
      && duration > 0
      && Math.abs(binding.duration - duration) > 0.5
    ) {
      videoBindings.delete(video);
      return null;
    }
    return seen.get(binding.objectId) || null;
  }

  function videoSources(scope) {
    if (!scope || typeof scope.querySelectorAll !== "function") return [];
    const result = [];
    const allVideos = Array.from(scope.querySelectorAll("video"));
    const currentVideos = allVideos.filter(isVisiblePlayingVideo);
    const videos = currentVideos.length === 1 ? currentVideos : allVideos;
    for (const video of videos) {
      const values = [video.currentSrc, video.src];
      if (typeof video.querySelectorAll === "function") {
        for (const source of video.querySelectorAll("source")) values.push(source.src);
      }
      for (const value of values) {
        const source = text(value, 8192);
        if (source && !result.includes(source)) result.push(source);
      }
    }
    return result;
  }

  function entryMatchingSources(sources) {
    const identities = sources.map(mediaIdentity).filter(Boolean);
    if (!identities.length) return null;
    const matches = Array.from(seen.values()).filter(function (entry) {
      return entry.feed.media.some(function (media) {
        const candidate = feedMediaIdentity(media);
        if (!candidate) return false;
        return identities.some(function (source) {
          if (source.path !== candidate.path) return false;
          // 微信大量视频共享 stodownload 路径。只要播放地址带有稳定的
          // encfilekey，就必须同时匹配它；其余 token/sign 可正常轮换。
          if (source.encfilekey) return source.encfilekey === candidate.encfilekey;
          if (source.sharedPath || candidate.sharedPath) return false;
          return true;
        });
      });
    });
    return matches.length === 1 ? matches[0] : null;
  }

  function markActiveFromVideo(video) {
    if (!video) return;
    const sources = [video.currentSrc, video.src];
    if (typeof video.querySelectorAll === "function") {
      for (const source of video.querySelectorAll("source")) sources.push(source.src);
    }
    const entry = entryMatchingSources(
      sources.map(function (value) { return text(value, 8192); }).filter(Boolean),
    );
    if (entry) {
      bindVideo(video, entry.feed.objectId, "media");
      markActive(entry.feed.objectId);
    }
  }

  function markActivePlayingVideo() {
    if (!document || typeof document.querySelectorAll !== "function") return;
    for (const video of document.querySelectorAll("video")) {
      if (!video.paused && !video.ended) {
        markActiveFromVideo(video);
        return;
      }
    }
  }

  function objectIdFromScope(scope) {
    if (!scope || scope === document) return "";
    const nodes = [scope];
    const found = new Set();
    if (typeof scope.querySelectorAll === "function") {
      const selector = [
        "a[href]", "[data-id]", "[data-object-id]", "[data-objectid]", "[data-feed-id]", "[data-feedid]",
      ].join(",");
      for (const node of scope.querySelectorAll(selector)) nodes.push(node);
    }
    for (const node of nodes) {
      const values = [node && node.href];
      if (node && typeof node.getAttribute === "function") {
        for (const name of [
          "href", "data-id", "data-object-id", "data-objectid", "data-feed-id", "data-feedid",
        ]) values.push(node.getAttribute(name));
      }
      for (const value of values) {
        const haystack = text(value, 8192);
        if (!haystack) continue;
        for (const objectId of knownObjectIdsInValue(haystack)) found.add(objectId);
      }
    }
    return found.size === 1 ? found.values().next().value : "";
  }

  function coverSources(scope) {
    if (!scope || typeof scope.querySelectorAll !== "function") return [];
    const result = [];
    const currentVideos = playingVideos(scope);
    if (currentVideos.length !== 1) return result;
    const poster = text(currentVideos[0] && currentVideos[0].poster, 8192);
    if (poster) result.push(poster);
    return result;
  }

  function entryMatchingCover(sources) {
    const paths = new Set(sources.map(comparableMediaPath).filter(Boolean));
    if (!paths.size) return null;
    const matches = Array.from(seen.values()).filter(function (entry) {
      return entry.feed.media.some(function (media) {
        return paths.has(comparableMediaPath(media.coverUrl));
      });
    });
    return matches.length === 1 ? matches[0] : null;
  }

  function normalizedVisibleText(value) {
    return text(value, 20000).replace(/[\s\u200b-\u200d\ufeff]+/g, "").toLowerCase();
  }

  function triggerScope(trigger) {
    const slide = trigger && typeof trigger.closest === "function"
      ? trigger.closest(".slides-item")
      : null;
    if (slide) return slide;
    let current = trigger && trigger.parentElement;
    for (let depth = 0; current && depth < 10; depth += 1) {
      if (playingVideos(current).length === 1) return current;
      current = current.parentElement;
    }
    return document;
  }

  function entryFromTrigger(trigger) {
    const located = objectIdFromLocation();
    const slide = trigger && typeof trigger.closest === "function"
      ? trigger.closest(".slides-item")
      : null;
    const scope = triggerScope(trigger);
    const scopedObjectId = objectIdFromScope(scope);
    const evidence = new Set();
    const corroboratingEvidence = new Set();
    if (located && seen.has(located)) evidence.add(located);
    if (scopedObjectId && seen.has(scopedObjectId)) {
      evidence.add(scopedObjectId);
      corroboratingEvidence.add(scopedObjectId);
    }

    const currentVideos = playingVideos(scope);
    if (currentVideos.length === 1) {
      const bound = boundEntryForVideo(currentVideos[0]);
      if (bound) {
        evidence.add(bound.feed.objectId);
        corroboratingEvidence.add(bound.feed.objectId);
      }
    }
    const sources = videoSources(scope);
    const sourceMatch = entryMatchingSources(sources);
    if (sourceMatch) {
      evidence.add(sourceMatch.feed.objectId);
      corroboratingEvidence.add(sourceMatch.feed.objectId);
    }

    const coverMatch = entryMatchingCover(coverSources(scope));
    if (coverMatch) {
      evidence.add(coverMatch.feed.objectId);
      corroboratingEvidence.add(coverMatch.feed.objectId);
    }

    const scopeText = normalizedVisibleText(scope && scope.textContent);
    if (scopeText) {
      const matches = Array.from(seen.values()).filter(function (entry) {
        const title = normalizedVisibleText(entry.feed.title);
        return title.length >= 4 && scopeText.includes(title);
      });
      if (matches.length === 1) {
        evidence.add(matches[0].feed.objectId);
        corroboratingEvidence.add(matches[0].feed.objectId);
      }
    }

    if (evidence.size === 1) {
      const objectId = evidence.values().next().value;
      // WeChat SPA may leave the previous objectId in the address bar while a
      // new blob video is already playing.  Location alone cannot authorize a
      // click whenever a current player exists.
      if (located === objectId && currentVideos.length && !corroboratingEvidence.has(objectId)) {
        return null;
      }
      return seen.get(objectId) || null;
    }
    if (evidence.size > 1) return null;

    // An inline control belongs to one concrete slide.  If that slide cannot
    // be tied to a candidate by URL, object id, or title, falling back to the
    // globally active/newest feed can submit a late preloaded neighbour.
    // Refuse the click instead: a visible retry is safer than downloading a
    // different person's video under the selected title.
    if (slide) return null;
    return null;
  }

  function selectDefaultVariant(candidate, currentSource) {
    const variants = candidate && Array.isArray(candidate.variants)
      ? candidate.variants
      : [];
    if (!variants.length) return null;
    // If WeChat declares a larger source asset than every transcode, the
    // user's "highest quality" request requires attempting that signed source
    // first. The desktop service still verifies byte length and resolution,
    // so a rejected source cannot silently fall back to 720p.
    void currentSource;
    const source = variants.find(function (variant) {
      return variant && variant.isOriginal === true;
    });
    const explicitQuality = variants.find(function (variant) {
      return Boolean(variant.deliverySpec);
    });
    const area = function (variant) {
      return number(variant && variant.width) * number(variant && variant.height);
    };
    if (source && area(source) > area(explicitQuality)) return source;
    if (explicitQuality) return explicitQuality;
    return variants.find(function (variant) {
      return !variant.deliverySpec && variant.isOriginal !== true;
    }) || variants.find(function (variant) {
      return variant && variant.isOriginal === true;
    }) || variants[0];
  }

  function sourceUpgradeRequired(entry) {
    const feedMedia = entry && entry.feed && Array.isArray(entry.feed.media)
      ? entry.feed.media
      : [];
    const variants = entry && entry.candidate && Array.isArray(entry.candidate.variants)
      ? entry.candidate.variants
      : [];
    const area = function (value) {
      return number(value && value.width) * number(value && value.height);
    };
    const declaredSourceArea = feedMedia.reduce(function (best, media) {
      if (!number(media && media.fileSize)) return best;
      return Math.max(best, area(media));
    }, 0);
    const explicitArea = variants.reduce(function (best, variant) {
      return variant && variant.deliverySpec ? Math.max(best, area(variant)) : best;
    }, 0);
    const signedSourceArea = variants.reduce(function (best, variant) {
      return variant && variant.isOriginal ? Math.max(best, area(variant)) : best;
    }, 0);
    return declaredSourceArea > explicitArea && signedSourceArea < declaredSourceArea;
  }

  function currentSourceForTrigger(trigger) {
    const scope = triggerScope(trigger);
    return videoSources(scope)[0] || "";
  }

  function toast(message, isError) {
    if (!document || typeof document.createElement !== "function") return;
    let node = document.getElementById("download-station-wechat-toast");
    if (!node) {
      node = document.createElement("div");
      node.id = "download-station-wechat-toast";
      node.style.cssText = "position:fixed;left:50%;top:24px;z-index:2147483647;max-width:min(520px,calc(100vw - 32px));transform:translateX(-50%);padding:10px 14px;border-radius:8px;background:rgba(22,22,22,.94);box-shadow:0 8px 28px rgba(0,0,0,.28);color:#fff;font:14px/1.45 system-ui;text-align:center;pointer-events:none";
      document.documentElement.appendChild(node);
    }
    node.textContent = text(message, 300);
    node.style.background = isError ? "rgba(214,48,49,.96)" : "rgba(22,22,22,.94)";
    node.style.display = "block";
    clearTimeout(node.__downloadStationTimer);
    node.__downloadStationTimer = setTimeout(function () {
      node.style.display = "none";
    }, 2600);
  }

  function setButtonState(trigger, label, busy) {
    if (!trigger) return;
    const textNode = trigger.querySelector('[data-role="download-label"]');
    if (textNode) textNode.textContent = label;
    trigger.setAttribute("aria-busy", busy ? "true" : "false");
    trigger.style.pointerEvents = busy ? "none" : "";
    trigger.style.opacity = busy ? "0.65" : "";
  }

  function downloadStartedMessage(plan, title) {
    const name = text(title, 512) || "当前视频";
    const delivery = text(plan && plan.delivery, 16);
    if (delivery === "local") {
      return "Eagle 未连接，已改为下载到电脑并保留文件：" + name;
    }
    if (delivery === "eagle") {
      return "已开始下载并导入 Eagle：" + name;
    }
    return "已开始下载：" + name;
  }

  function requestDownload(trigger, requestedVariantId) {
    const entry = entryFromTrigger(trigger);
    if (!entry) {
      postDiagnostic({
        action: "diagnostic",
        reason: "current_video_ambiguous",
        count: 1,
      });
      toast("未能确认当前视频，请先播放当前视频后重试", true);
      return;
    }
    if (!entry.candidate) {
      toast("正在识别当前视频质量，请稍后再点一次", true);
      return;
    }
    if (!text(requestedVariantId, 128) && sourceUpgradeRequired(entry)) {
      const pendingState = issuedOriginalStates.get(entry.feed.objectId);
      if (typeof originalIssuer() === "function" && (!pendingState || !pendingState.done)) {
        setButtonState(trigger, "申请高清源文件…", true);
        resolveIssuedOriginal(entry.feed.objectId).then(function () {
          setButtonState(trigger, "下载", false);
          requestDownload(trigger, "");
        }).catch(function (error) {
          setButtonState(trigger, "下载", false);
          toast((error && error.message) || "当前视频高清源文件申请失败，请重新播放后再试", true);
        });
        return;
      }
      toast("当前视频声明了更高清的源文件，但微信尚未完成签发；请重新播放当前视频后再试", true);
      return;
    }
    const defaultVariant = selectDefaultVariant(
      entry.candidate,
      currentSourceForTrigger(trigger),
    );
    const variantId = text(requestedVariantId, 128)
      || text(defaultVariant && defaultVariant.id, 128);
    if (!variantId) {
      toast("当前视频没有可用的下载质量", true);
      return;
    }
    const selectedVariant = Array.isArray(entry.candidate.variants)
      ? entry.candidate.variants.find(function (item) {
        return text(item && item.id, 128) === variantId;
      })
      : null;
    const currentIssuerState = issuedOriginalStates.get(entry.feed.objectId);
    if (
      selectedVariant && selectedVariant.isOriginal
      && (!currentIssuerState || !currentIssuerState.done)
      && typeof originalIssuer() === "function"
    ) {
      setButtonState(trigger, "获取源文件…", true);
      resolveIssuedOriginal(entry.feed.objectId).catch(function () {
        // The source-file path remains experimental. A failed issuer must not
        // change the default highest-rendition download path.
      }).finally(function () {
        setButtonState(trigger, "下载", false);
        requestDownload(trigger, requestedVariantId);
      });
      return;
    }
    if (
      selectedVariant && selectedVariant.isOriginal
      && currentIssuerState && currentIssuerState.ok && !currentIssuerState.warmed
    ) {
      setButtonState(trigger, "验证源文件…", true);
      warmIssuedOriginal(entry.feed.objectId).catch(function () {
        // 即使页面预热被 CORS 层报告为失败，代理仍可能已经捕获请求；
        // 后端会继续执行严格大小/分辨率校验，不会把低清当成原画。
      }).finally(function () {
        setButtonState(trigger, "下载", false);
        requestDownload(trigger, requestedVariantId);
      });
      return;
    }
    if (downloadsInFlight.has(entry.feed.objectId)) return;
    downloadsInFlight.add(entry.feed.objectId);
    setButtonState(trigger, "创建中…", true);
    closeQualityMenu();
    request({
      action: "download",
      objectId: entry.feed.objectId,
      variantId: variantId,
    }).then(function (result) {
      if (!result || result.action !== "download" || !result.plan || !result.plan.id) {
        throw new Error("任务响应无效");
      }
      toast(downloadStartedMessage(result.plan, entry.feed.title), false);
    }).catch(function (error) {
      console.warn("[留底桌面端] 创建视频号任务失败:", String(error).slice(0, 200));
      toast("无法连接当前捕获会话；请确认留底桌面端显示“捕获中”，然后重新进入视频号", true);
    }).finally(function () {
      downloadsInFlight.delete(entry.feed.objectId);
      setButtonState(trigger, "下载", false);
    });
  }

  function closeQualityMenu() {
    clearTimeout(menuCloseTimer);
    const menu = document && document.getElementById
      ? document.getElementById("download-station-wechat-quality-menu")
      : null;
    if (menu) menu.remove();
  }

  function scheduleMenuClose() {
    clearTimeout(menuCloseTimer);
    menuCloseTimer = setTimeout(closeQualityMenu, 160);
  }

  function showQualityMenu(trigger) {
    clearTimeout(menuCloseTimer);
    closeQualityMenu();
    const entry = entryFromTrigger(trigger);
    if (!entry || !entry.candidate || !Array.isArray(entry.candidate.variants)) return;
    const variants = entry.candidate.variants;
    if (!variants.length) return;
    const menu = document.createElement("div");
    menu.id = "download-station-wechat-quality-menu";
    menu.setAttribute("role", "menu");
    menu.style.cssText = "position:fixed;z-index:2147483647;min-width:190px;max-width:280px;padding:6px;border:1px solid rgba(255,255,255,.12);border-radius:8px;background:rgba(31,31,31,.98);box-shadow:0 10px 32px rgba(0,0,0,.36);color:#fff;font:13px/1.4 system-ui";
    const current = selectDefaultVariant(
      entry.candidate,
      currentSourceForTrigger(trigger),
    );
    for (const variant of variants) {
      const item = document.createElement("button");
      item.type = "button";
      item.setAttribute("role", "menuitem");
      item.style.cssText = "display:block;width:100%;padding:9px 10px;border:0;border-radius:5px;background:transparent;color:inherit;font:inherit;text-align:left;white-space:nowrap;cursor:pointer";
      item.textContent = (variant.id === (current && current.id) ? "最高画质 · " : "")
        + (variant.quality || "自动质量");
      item.addEventListener("mouseenter", function () {
        item.style.background = "rgba(255,255,255,.1)";
      });
      item.addEventListener("mouseleave", function () {
        item.style.background = "transparent";
      });
      item.addEventListener("click", function (event) {
        event.preventDefault();
        event.stopPropagation();
        requestDownload(trigger, variant.id);
      });
      menu.appendChild(item);
    }
    menu.addEventListener("mouseenter", function () { clearTimeout(menuCloseTimer); });
    menu.addEventListener("mouseleave", scheduleMenuClose);
    document.documentElement.appendChild(menu);
    const rect = trigger.getBoundingClientRect();
    const width = menu.getBoundingClientRect().width || 220;
    const height = menu.getBoundingClientRect().height || 44 * variants.length;
    menu.style.left = Math.max(8, Math.min(window.innerWidth - width - 8, rect.right - width)) + "px";
    menu.style.top = Math.max(8, rect.top - height - 8) + "px";
  }

  const DOWNLOAD_ICON = '<svg viewBox="0 0 24 24" width="28" height="28" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M12 3v12"></path><path d="m7.5 10.5 4.5 4.5 4.5-4.5"></path><path d="M5 20h14"></path></svg>';

  function createDownloadControl(floating) {
    const wrapper = document.createElement("div");
    wrapper.dataset.downloadStationWechatDownload = "true";
    const trigger = document.createElement("div");
    trigger.className = "click-box op-item";
    trigger.setAttribute("role", "button");
    trigger.setAttribute("tabindex", "0");
    trigger.setAttribute(
      "aria-label",
      "下载视频；Eagle 可用时导入，否则保留在电脑中"
    );
    trigger.setAttribute(
      "title",
      "Eagle 为可选功能；未连接时仍可正常下载并保留文件"
    );
    trigger.style.cssText = floating
      ? "display:flex;flex-direction:column;align-items:center;justify-content:center;gap:3px;width:58px;height:58px;border-radius:10px;background:rgba(31,31,31,.96);box-shadow:0 8px 28px rgba(0,0,0,.32);color:#fff;cursor:pointer;user-select:none"
      : "padding:4px;cursor:pointer;user-select:none";
    const icon = document.createElement("div");
    icon.className = "op-icon download-station-download-icon";
    icon.style.cssText = "height:28px;display:flex;align-items:center;justify-content:center";
    icon.innerHTML = DOWNLOAD_ICON;
    const label = document.createElement("div");
    label.className = "op-text";
    label.dataset.role = "download-label";
    label.textContent = "下载";
    trigger.append(icon, label);
    wrapper.appendChild(trigger);
    trigger.addEventListener("click", function (event) {
      event.preventDefault();
      event.stopPropagation();
      requestDownload(trigger, "");
    });
    trigger.addEventListener("keydown", function (event) {
      if (event.key === "Enter" || event.key === " ") {
        event.preventDefault();
        requestDownload(trigger, "");
      }
    });
    trigger.addEventListener("mouseenter", function () { showQualityMenu(trigger); });
    trigger.addEventListener("mouseleave", scheduleMenuClose);
    return wrapper;
  }

  function operationParents() {
    const result = [];
    const items = document.querySelectorAll(
      ".slides-item .click-box.op-item, .full-opr-wrp.layout-col .click-box.op-item",
    );
    for (const item of items) {
      if (item.closest("[data-download-station-wechat-download]")) continue;
      const parent = item.parentElement;
      if (parent && !result.includes(parent)) result.push(parent);
    }
    return result;
  }

  function renderControls() {
    if (!document || typeof document.querySelectorAll !== "function") return;
    const parents = operationParents();
    for (const parent of parents) {
      const exists = Array.from(parent.children || []).some(function (child) {
        return child.dataset && child.dataset.downloadStationWechatDownload === "true";
      });
      if (!exists) parent.appendChild(createDownloadControl(false));
    }
    let fallback = document.getElementById("download-station-wechat-control");
    if (parents.length) {
      if (fallback) fallback.remove();
      return;
    }
    if (!fallback) {
      fallback = createDownloadControl(true);
      fallback.id = "download-station-wechat-control";
      fallback.style.cssText = "position:fixed;right:18px;bottom:18px;z-index:2147483646";
      document.documentElement.appendChild(fallback);
    }
  }

  function scheduleUiRefresh() {
    if (uiRefreshTimer) return;
    uiRefreshTimer = setTimeout(function () {
      uiRefreshTimer = 0;
      renderControls();
    }, 80);
  }

  function scheduleActiveRefresh() {
    if (activeRefreshTimer) return;
    activeRefreshTimer = setTimeout(function () {
      activeRefreshTimer = 0;
      markActivePlayingVideo();
    }, 120);
  }

  function startPageControls() {
    renderControls();
    markActivePlayingVideo();
    if (typeof document.addEventListener === "function") {
      document.addEventListener("play", function (event) {
        if (event && event.target && String(event.target.tagName).toLowerCase() === "video") {
          markActiveFromVideo(event.target);
        }
      }, true);
      document.addEventListener("playing", function (event) {
        if (event && event.target && String(event.target.tagName).toLowerCase() === "video") {
          markActiveFromVideo(event.target);
        }
      }, true);
      const clearVideoBinding = function (event) {
        if (event && event.target && String(event.target.tagName).toLowerCase() === "video") {
          videoBindings.delete(event.target);
        }
      };
      document.addEventListener("loadstart", clearVideoBinding, true);
      document.addEventListener("emptied", clearVideoBinding, true);
      document.addEventListener("durationchange", function (event) {
        const video = event && event.target;
        const binding = video && videoBindings.get(video);
        const duration = Number(video && video.duration);
        if (
          binding
          && Number.isFinite(binding.duration)
          && binding.duration > 0
          && Number.isFinite(duration)
          && duration > 0
          && Math.abs(binding.duration - duration) > 0.5
        ) videoBindings.delete(video);
      }, true);
    }
    if (typeof MutationObserver !== "undefined" && document.documentElement) {
      const observer = new MutationObserver(function () {
        scheduleUiRefresh();
        scheduleActiveRefresh();
      });
      observer.observe(document.documentElement, { childList: true, subtree: true });
    }
  }

  if (document && document.readyState === "loading") {
    window.addEventListener("DOMContentLoaded", startPageControls, { once: true });
  } else {
    startPageControls();
  }

})();
