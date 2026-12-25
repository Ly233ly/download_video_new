package media

// 本文件实现 [05 §4.3] 的**旁挂字幕**。
//
// 触发条件是 `merge_mode = subtitles`（[03 §3.3]）：创建入参里**没有**字幕地址，
// 文本轨只有两个来源——清单内的文本轨（HLS 的 `EXT-X-MEDIA`、DASH 的
// `AdaptationSet`）与 P4 的解析结果（yt-dlp 的 `subtitles`）。选哪一条按
// [05 §5.3] 的规则（`default` 标记 + 界面语言）。
//
// **刻意只做旁挂、不做内嵌**：03 §3.3 对 `subtitles` 的定义就是"在主媒体之外
// 还要下载字幕"，而内嵌需要在创建入参里新增一个字段（并升结构版本），
// 那是 [05 §12] 的 `N5` 尚未定的事。落地内嵌之前不动这条边界。
//
// 交付顺序也是刻意的：字幕在**主文件交付之前**就下到临时目录，附件名在主文件
// 交付之后才确定（主文件名可能因同名冲突被改成 `xxx (2).mp4`，字幕得跟着它）。
// 这样"字幕没下到"发生在任何字节落进「已完成」之前，重试一次就够了。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

const (
	// maxSubtitleBytes 是单条字幕的大小上限：**50 MB**（[05 §4.3]）。
	//
	// 它是**硬上限**而不是提示：超限直接报 `subtitle_too_large` 并且不交付，
	// 不会"先下着看"——字幕不是媒体本体，没有理由为一个超大文件破例。
	maxSubtitleBytes = 50 << 20

	// defaultSubtitleLanguage 是界面语言（[05 §5.3]："按 `default` 标记与界面语言匹配"）。
	//
	// 本程序界面是简体中文，所以判据是语言标签的语言子标签是否等于 `zh`
	// （`zh` / `zh-Hans` / `zh-CN` 都算命中，见 [languageMatches]）。
	defaultSubtitleLanguage = "zh"

	// subtitleLangFallback 是没有可用语言标签时的占位：ISO 639-2 的 `und`
	// （undetermined）。**不用空串**——文件名里要有个东西，日志里也要能看出来
	// "这条字幕没有声明语言"，而 [05 §5.3] 要求"如实记录所选语言"。
	subtitleLangFallback = "und"

	// subtitleStagingPrefix 是字幕临时产物的名字前缀（`subtitle.<语言>.<扩展名>`）。
	subtitleStagingPrefix = "subtitle."
)

// subtitleExtensions 是 [03 §3.3] 允许的旁挂字幕扩展名。
//
// 其余一律**回落 `vtt`**：清单里的文本轨常常不带扩展名（HLS 的 `URI` 指向一个
// 没有后缀的地址），而 WebVTT 是 HLS 与 DASH 文本轨的默认形态。
var subtitleExtensions = map[string]bool{
	"vtt":  true,
	"srt":  true,
	"ass":  true,
	"ssa":  true,
	"ttml": true,
}

// subtitleExtAliases 是"同一格式的别名 → [subtitleExtensions] 里的那个值"。
//
// 只登记**内容与白名单项一致**的写法：`webvtt` 就是 WebVTT（`.vtt` 的标准后缀，
// HLS 的文本轨常这么写）；`text/vtt`、`application/ttml+xml`、`application/x-srt`
// 是 DASH 清单里声明文本 Representation 格式的常见 MIME。别的写法一概不猜——
// 猜错的代价是交付一份**扩展名与内容不符**的字幕，那比不交付更糟。
var subtitleExtAliases = map[string]string{
	"webvtt":               "vtt",
	"text/vtt":             "vtt",
	"application/ttml+xml": "ttml",
	"application/x-srt":    "srt",
}

// subtitleTrack 是一条**发现到的**文本轨（清单或页面解析的产物）。
//
// 它只在内存里存在：地址常常带着签名参数（[12 §3.3] 的 E2），所以既不落库
// （[Request] 的 URL 同理）也不进日志。
type subtitleTrack struct {
	Language string // 原始语言标签（`zh-Hans`、`en`……），可能为空
	Name     string // 清单里的人类可读名称（HLS 的 `NAME`），可能为空
	Default  bool   // HLS 的 `DEFAULT=YES`
	URL      string
	Ext      string // 已归一化的扩展名；为空时由 [subtitleExt] 推断
}

// Subtitle 是一条**已交付**的旁挂字幕（[Result.Subtitles]）。
type Subtitle struct {
	Language string // 所选语言标签（清洗后；无标签时为 `und`）
	Path     string // 「已完成」目录里的绝对路径
	Bytes    int64
}

// subtitleArtifact 是已下到临时目录、等待随主文件一起交付的旁挂字幕。
type subtitleArtifact struct {
	language string
	ext      string
	staging  string
	bytes    int64
}

// selectSubtitle 按 [05 §5.3] 选一条字幕轨。
//
// 规则**固定四级**，先命中先赢，同级取清单里的先后顺序：
//
//  1. 标了 `default` 且语言命中界面语言；
//  2. 标了 `default`；
//  3. 语言命中界面语言；
//  4. 第一条。
//
// 与选视频流不同，这里**不报"没有匹配"**：字幕是附加物，用户要的是视频本身。
// 一条都没找到时返回 `ok == false`，调用方记一条 `subtitle_unavailable` 继续交付
// 主文件（[05 §4.3] 的失败码只覆盖"字幕没下到"，不覆盖"这个源根本没有字幕"）。
func selectSubtitle(tracks []subtitleTrack, uiLanguage string) (subtitleTrack, bool) {
	if len(tracks) == 0 {
		return subtitleTrack{}, false
	}

	best := tracks[0]
	bestScore := subtitleScore(best, uiLanguage)
	for _, track := range tracks[1:] {
		if strings.TrimSpace(track.URL) == "" {
			continue
		}
		if score := subtitleScore(track, uiLanguage); score < bestScore {
			best, bestScore = track, score
		}
	}
	if strings.TrimSpace(best.URL) == "" {
		return subtitleTrack{}, false
	}
	return best, true
}

// subtitleScore 越小越优先（[selectSubtitle] 的四级规则）。
func subtitleScore(track subtitleTrack, uiLanguage string) int {
	matches := languageMatches(track.Language, uiLanguage)
	switch {
	case track.Default && matches:
		return 1
	case track.Default:
		return 2
	case matches:
		return 3
	default:
		return 4
	}
}

// languageMatches 比较语言标签，只比**语言子标签**（`zh-Hans` 与 `zh-CN` 都命中 `zh`）。
//
// 比较在大小写与分隔符上都不敏感：清单里的写法五花八门
// （`zh-Hans`、`zh_CN`、`ZH`），而 [05 §5.3] 要的是"与界面语言匹配"这个语义。
func languageMatches(tag, uiLanguage string) bool {
	base := languageBase(tag)
	if base == "" {
		return false
	}
	return base == languageBase(uiLanguage)
}

// languageBase 取语言标签的语言子标签（小写）。
func languageBase(tag string) string {
	trimmed := strings.TrimSpace(tag)
	if trimmed == "" {
		return ""
	}
	if index := strings.IndexAny(trimmed, "-_"); index >= 0 {
		trimmed = trimmed[:index]
	}
	return strings.ToLower(strings.TrimSpace(trimmed))
}

// subtitleLabel 把语言标签变成可安全放进文件名的标签（[subtitleLangFallback] 兜底）。
//
// 只保留字母、数字与连字符：清单里的标签是**外部输入**，直接拼进文件名就等于
// 把路径穿越（`../`）与非法字符一起放进来（[03 §4.4] 的同一条理由）。
func subtitleLabel(raw string) string {
	var builder strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			builder.WriteRune(r)
		}
		if builder.Len() >= 24 {
			break
		}
	}
	label := builder.String()
	if label == "" {
		return subtitleLangFallback
	}
	return label
}

// subtitleExt 归一化扩展名：只接受 [03 §3.3] 的取值，其余回落 `vtt`。
//
// 兜底成 `vtt` 而不是拒绝：到了这一步（用户要字幕、也选出了一条文本轨）
// 放弃整件事比给出一个可能不精确的后缀更糟。**发现阶段必须先把关**——
// 扩展名挑不出来（[subtitleExtOf] 返回空串）说明格式不在白名单内，那时候
// 要的是跳过这条轨，见 [parseHLSSubtitles]、[parseDASHSubtitles]、[pageSubtitles]。
func subtitleExt(track subtitleTrack) string {
	if ext := subtitleExtOf(track.URL, track.Ext); ext != "" {
		return ext
	}
	return "vtt"
}

// subtitleExtOf 从"声明的扩展名或 MIME + 地址路径"里挑一个白名单内的扩展名，
// 挑不出返回空串（调用方据此**跳过**这条轨）。
func subtitleExtOf(rawURL, declared string) string {
	candidates := []string{strings.TrimPrefix(strings.ToLower(strings.TrimSpace(declared)), ".")}
	if parsed := strings.ToLower(filepath.Ext(uriPathOf(rawURL))); parsed != "" {
		candidates = append(candidates, strings.TrimPrefix(parsed, "."))
	}
	for _, candidate := range candidates {
		if subtitleExtensions[candidate] {
			return candidate
		}
		if alias, ok := subtitleExtAliases[candidate]; ok {
			return alias
		}
	}
	return ""
}

// uriPathOf 取地址的路径部分；解析不了就返回原串（调用方只用来瞄扩展名）。
func uriPathOf(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return rawURL
	}
	return parsed.Path
}

// subtitleStagingPath 给临时产物一个 `subtitle.<语言>.<扩展名>` 的名字。
func subtitleStagingPath(planDir string, track subtitleTrack) string {
	return filepath.Join(planDir, subtitleStagingPrefix+subtitleLabel(track.Language)+"."+subtitleExt(track))
}

// subtitleTargetName 由**主文件的最终文件名**派生旁挂字幕的文件名。
//
// 不能用创建时的输出名：同名冲突时主文件会被交付成 `xxx (2).mp4`
// （[deliverFile]），字幕必须跟着最终那个名字，否则一份下载会分裂成两个基名。
func subtitleTargetName(mainPath string, artifact *subtitleArtifact) string {
	stem := strings.TrimSuffix(filepath.Base(mainPath), filepath.Ext(mainPath))
	// `filepath.Base("")` 是 `.`，`Base("..")` 是 `..`——两者都不是能用的基名，
	// 落到 `subtitle` 上（[05 §4.3] 的旁挂名字只是给人看的，不得带路径段）。
	if trimmed := strings.TrimSpace(stem); trimmed == "" || trimmed == "." || trimmed == ".." {
		stem = "subtitle"
	}
	return stem + "." + artifact.language + "." + artifact.ext
}

// acquireSubtitles 把选中的字幕下到临时目录；**在主文件交付之前**完成。
//
// 返回 `nil, nil` 表示"这次没有字幕可下"（没开字幕模式、来源里没有文本轨、
// 或所有文本轨都没有地址）——那不是失败，主文件照常交付。
func (d *Downloader) acquireSubtitles(
	ctx context.Context, req Request, dirs workDirs, tracks []subtitleTrack,
) (*subtitleArtifact, error) {
	if !req.Subtitles {
		return nil, nil
	}

	chosen, ok := selectSubtitle(tracks, defaultSubtitleLanguage)
	if !ok {
		slog.Info("这次没有可用的字幕",
			"component", "download", "event", "subtitle_unavailable", "plan_id", req.PlanID)
		return nil, nil
	}

	artifact := &subtitleArtifact{
		language: subtitleLabel(chosen.Language),
		ext:      subtitleExt(chosen),
		staging:  subtitleStagingPath(dirs.planDir, chosen),
	}

	bytes, err := d.fetchSubtitle(ctx, req, chosen, artifact.staging)
	if err != nil {
		return nil, err
	}
	artifact.bytes = bytes

	// [05 §5.3]："如实记录所选语言"——记在日志与交付文件名里，
	// 不新增计划字段（[03 §2.1] 的表结构不为字幕改）。
	slog.Info("字幕已下载",
		"component", "download", "event", "subtitle_downloaded",
		"plan_id", req.PlanID, "language", artifact.language, "bytes", bytes)
	return artifact, nil
}

// fetchSubtitle 取一条字幕的字节。
//
// 走**普通 HTTP**而不是 FFmpeg：清单里的文本轨本身就是一份完整文件
// （WebVTT / SRT / TTML），交给 FFmpeg 只是多一层进程与参数风险；
// 而字节上限、内容类型、空文件这些判定在本包里做得更准（[05 §4.3]）。
func (d *Downloader) fetchSubtitle(
	ctx context.Context, req Request, track subtitleTrack, path string,
) (int64, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, track.URL, nil)
	if err != nil {
		return 0, ErrorOf(CodeSubtitleDownloadFailed, errors.New("字幕地址无效"))
	}
	// 凭据只在**同主机**时才带（B-304 / [05 §4.6.2]）：文本轨常常在另一个 CDN 上，
	// 把页面 Cookie 送给它是凭据泄露，不是配置问题。
	request.Header = scopedMediaHeaders(nil, req.URL, track.URL, req.Headers)

	response, err := d.client.Do(request)
	if err != nil {
		return 0, ErrorOf(fetchErrorCode(err, CodeSubtitleDownloadFailed), scrubURLError(err))
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		return 0, ErrorOf(CodeSubtitleDownloadFailed, statusCause(response.StatusCode))
	}
	// 先看声明长度：能提前拒绝就不白下一遍（50 MB 不是个小数目）。
	if response.ContentLength > maxSubtitleBytes {
		return 0, ErrorOf(CodeSubtitleTooLarge, nil)
	}
	// 有的站点会拿一个 HTML 错误页当 200 回。它不是字幕，落盘只会让用户
	// 打开一个网页文件；宁可按失败处理（[05 §1]：不交付看不懂的东西）。
	if isHTMLContentType(response.Header.Get("Content-Type")) {
		return 0, ErrorOf(CodeSubtitleDownloadFailed, errors.New("字幕地址返回的是网页"))
	}

	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, ErrorOf(CodeDownloadFailed, fmt.Errorf("创建字幕临时文件失败: %w", err))
	}

	written, copyErr := io.Copy(file, io.LimitReader(response.Body, maxSubtitleBytes+1))
	closeErr := file.Close()

	if copyErr != nil {
		removeOwnedFile(path)
		if ctxErr := ctx.Err(); ctxErr != nil {
			return 0, ErrorOf(CodeDownloadFailed, ctxErr)
		}
		return 0, ErrorOf(fetchErrorCode(copyErr, CodeSubtitleDownloadFailed), scrubURLError(copyErr))
	}
	if closeErr != nil {
		removeOwnedFile(path)
		return 0, ErrorOf(CodeDownloadFailed, fmt.Errorf("写入字幕临时文件失败: %w", closeErr))
	}
	// 多读一个字节就是为了区分"正好 50 MB"与"超过 50 MB"。
	if written > maxSubtitleBytes {
		removeOwnedFile(path)
		return 0, ErrorOf(CodeSubtitleTooLarge, nil)
	}
	if written == 0 {
		removeOwnedFile(path)
		return 0, ErrorOf(CodeSubtitleDownloadFailed, errors.New("字幕内容是空的"))
	}
	return written, nil
}

// attachSubtitles 在主文件交付之后把旁挂字幕改名到「已完成」。
//
// **失败不改判整次下载**：此刻主文件已经过了校验并原子落盘（[05 §6]），
// 为了一个附加物把整次尝试判成失败，只会让用户重下一遍已经拿到的媒体。
// 失败只留一条 WARN（临时产物仍留原处，由缓存清理按保留期回收）。
func (d *Downloader) attachSubtitles(req Request, dirs workDirs, result *Result) {
	d.deliverSubtitle(req, dirs.subtitle, result)
}

// attachTrackSubtitles 把**轨道形态**的字幕轨（[Request.Tracks] 里 `Kind = subtitle`
// 的那些，见 [isSubtitleTrack]）旁挂交付到主文件旁边（[05 §4.3]）。
//
// 与 [attachSubtitles] 是同一条路：基名跟随主文件的最终名字、失败只记 WARN。
// 区别只在字节来源——这些字幕是 P3 各自取回的轨或 P6 中转的轨，**已经在盘上**，
// 不需要再出站取一次；轨道上没有语言标签，按 [subtitleLangFallback] 记 `und`。
func (d *Downloader) attachTrackSubtitles(req Request, tracks []Track, paths []string, result *Result) {
	for index, track := range tracks {
		if index >= len(paths) || strings.TrimSpace(paths[index]) == "" {
			continue
		}
		size, err := fileSizeOf(paths[index])
		if err != nil {
			slog.Warn("字幕轨不可读，跳过旁挂交付",
				"component", "download", "event", "subtitle_track_unreadable",
				"plan_id", req.PlanID)
			continue
		}
		d.deliverSubtitle(req, &subtitleArtifact{
			language: subtitleLabel(""),
			ext:      trackSubtitleExt(track),
			staging:  paths[index],
			bytes:    size,
		}, result)
	}
}

// trackSubtitleExt 取字幕轨旁挂名的扩展名：声明的容器 / 地址后缀优先，
// 都挑不出白名单值时回落 `vtt`（与 [subtitleExt] 同一条判据）。
func trackSubtitleExt(track Track) string {
	if ext := subtitleExtOf(track.URL, track.Container); ext != "" {
		return ext
	}
	return "vtt"
}

// deliverSubtitle 交付一条已落盘的旁挂字幕；失败只记 WARN、不改判整次下载
// （理由见 [attachSubtitles]）。
func (d *Downloader) deliverSubtitle(req Request, artifact *subtitleArtifact, result *Result) {
	if artifact == nil || result == nil || strings.TrimSpace(result.FinalPath) == "" {
		return
	}

	name := subtitleTargetName(result.FinalPath, artifact)
	delivered, err := deliverFile(req.OutputDir, name, artifact.staging, artifact.bytes)
	if err != nil {
		code, _ := CodeOf(err)
		slog.Warn("旁挂字幕交付失败",
			"component", "download", "event", "subtitle_deliver_failed",
			"plan_id", req.PlanID, "code", string(code))
		return
	}

	result.Subtitles = append(result.Subtitles, Subtitle{
		Language: artifact.language,
		Path:     delivered.Path,
		Bytes:    delivered.Bytes,
	})
	slog.Info("字幕已交付",
		"component", "download", "event", "subtitle_delivered",
		"plan_id", req.PlanID, "language", artifact.language, "bytes", delivered.Bytes)
}
