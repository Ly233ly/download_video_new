package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// [05 §4.2] P4 页面解析：用固定版本的 yt-dlp（+ Deno 解站点脚本挑战）把页面
// 解析成**输入形态**——一条直链、一份清单，或两条各自独立的轨道——
// 之后复用 P1 / P2 / P3 的取字节实现。
//
// 本文件刻意**不做**的两件事：
//
//  1. **不解析媒体地址**。那是 yt-dlp 的职责（[14 §1.1]：能只靠一个 URL 完成的
//     判断就交给它）。本文件只做"在它的输出里挑一条"和"把凭据用对地方"。
//  2. **不把页面的凭据交给媒体 CDN**（B-304）。跨主机时只带 yt-dlp 自己给出的
//     请求头（Referer / Origin / User-Agent 之类），页面 Cookie 一律留在解析阶段。

// pageResolveOutputLimit 是 yt-dlp `-J` 输出的上限。
//
// 刻意**远大于** [DefaultOutputLimit]：`-J` 吐的是整份 info JSON
// （formats + thumbnails + 章节，实测数百 KB），用 256 KB 的默认上限会把它截断，
// 而截断的 JSON 解析必然失败——那会把"解析成功但输出太大"误报成解析失败。
const pageResolveOutputLimit = 8 << 20

// resolveConfigName 是传给 yt-dlp 的受限配置文件名（[05 §4.2] 的"经受限临时文件传递"）。
//
// 为什么走配置文件而不是命令行：同一行规定"**禁止**放命令行"，
// 而 yt-dlp 读请求头的唯一入口是 `--add-headers`。配置文件既满足"不放命令行"，
// 又比 stdin 多一层好处——它是**文件**，可以在用完时删掉（stdin 的内容进了进程就没了踪迹）。
const resolveConfigName = "yt-dlp.conf"

// deniedHeaderChars 是请求头里**必须拒绝**的字符：换行会让一个头变成两个头
// （HTTP 头注入），而这份内容会被写进交给 yt-dlp 的文件。
const deniedHeaderChars = "\r\n"

// pageChoice 是解析出来的**一条**可下载来源。
type pageChoice struct {
	kind    Kind
	url     string
	headers http.Header
	total   int64
	// track 是这条来源在 [Request.Tracks] 里的角色（`video` / `audio`）。
	track string
}

// pageResolution 是 P4 的解析结论，形状与 [Request] 的三个输入形态一一对应。
type pageResolution struct {
	kind    Kind
	url     string
	headers http.Header
	tracks  []Track
	// trackKinds 与 tracks 一一对应：每条轨是直链还是清单（2026-12-26 增补）。
	//
	// [Request.Tracks] 本身不带协议信息，而 [Downloader.executePage] 要靠它判断
	// 双轨里有没有清单轨（那种形态不能走 P3，见 [splitManifestTracks]）。
	trackKinds []Kind
	total      int64
	// subtitles 是页面里声明的文本轨（[05 §4.3]：字幕**独立下载、不并入主媒体**）。
	// yt-dlp 给的每条 `subtitles.<语言>[].url` 就是一份完整字幕文件。
	subtitles []subtitleTrack
}

// executePage 是 [05 §4.2] 的 P4：解析页面 → 按解析出的形态复用 P1/P2/P3。
func (d *Downloader) executePage(
	ctx context.Context, req Request, dirs workDirs, onProgress func(Progress),
) (Result, error) {
	if strings.TrimSpace(d.ytdlpPath) == "" {
		return Result{}, ErrorOf(CodePageResolveFailed, errors.New("未找到 yt-dlp，无法解析页面"))
	}

	resolution, err := d.resolvePage(ctx, req, dirs)
	if err != nil {
		return Result{}, err
	}

	// 字幕在**取主媒体之前**下载：主文件交付后整次下载即成功，
	// 此时再把失败算成失败就是在撤销一次已经成功的交付（[05 §4.3] 也把
	// 字幕失败列为可重试的独立错误，而不是"整次下载失败"）。
	// 与 P2 的区别只在于文本轨的来源：那里来自清单，这里来自 yt-dlp 的输出。
	if dirs.subtitle == nil {
		artifact, err := d.acquireSubtitles(ctx, req, dirs, resolution.subtitles)
		if err != nil {
			return Result{}, err
		}
		dirs.subtitle = artifact
	}

	next := req
	next.URL = resolution.url
	next.Headers = resolution.headers
	next.Tracks = resolution.tracks
	next.Kind = resolution.kind
	next.TotalBytes = resolution.total
	// 解析出来的地址**不再改路**：它已经是 yt-dlp 的结论，再"降级"只会在
	// page → page 之间打转（[05 §4.0] 禁止链式降级）。
	next.sniffDisabled = true

	switch {
	case len(next.Tracks) >= 2:
		// 双轨里只要有一条是清单，就改走 P2 双输入（2026-12-26，[05 §4.6.2]）：
		// P3 的每条轨都按 P1 直链取字节，清单轨会把清单文本当字节下回来。
		if primary, secondary, ok := splitManifestTracks(resolution.trackKinds, next.Tracks); ok {
			return d.executeManifestInputs(ctx, next, primary, &secondary, dirs, onProgress)
		}
		return d.executeTracks(ctx, next, dirs, onProgress)
	case next.kind() == KindHLS || next.kind() == KindDASH:
		return d.executeManifest(ctx, next, dirs, onProgress)
	default:
		return d.execute(ctx, next, dirs, onProgress)
	}
}

// splitManifestTracks 判断双轨里有没有清单轨，并把它们排成"主输入带视频、
// 第二输入带音频"的形态（2026-12-26，[05 §4.6.2]）。
//
// 两条都是直链时返回 ok=false：那种形态维持 P3（每条轨按 P1 取字节再合并）。
// 只要有一条是清单就必须改走 P2——[Downloader.downloadTrack] 是直链取字节，
// 清单轨会被当成二进制流下回来，合并那一步必然失败。
//
// 主输入**固定是视频轨**：FFmpeg 的映射写死为 `0:v:0?` 与 `1:a:0?`
// （[Downloader.runManifestFFmpeg]），所以主输入必须带视频、第二输入必须带音频。
// 视频轨是直链时主输入不解析（[manifestInput.Parse] 为 false）。
//
// ⚠️ 第二输入自己也是清单时，音频只取它的第一条流（`1:a:0?`）：那份清单里有多条
// 音频表示时不会按码率挑。这条边界记在 [17 §3.8]。视频那侧没有这个缺口——
// [videoMapArg] 会保住解析阶段选中的视频序号。
func splitManifestTracks(kinds []Kind, tracks []Track) (manifestInput, Track, bool) {
	if len(tracks) != 2 || len(kinds) != len(tracks) {
		return manifestInput{}, Track{}, false
	}
	videoIndex, audioIndex := -1, -1
	for i, track := range tracks {
		switch track.Kind {
		case trackKindVideo:
			videoIndex = i
		case trackKindAudio:
			audioIndex = i
		}
	}
	if videoIndex < 0 || audioIndex < 0 {
		return manifestInput{}, Track{}, false
	}
	videoIsManifest := isManifestKind(kinds[videoIndex])
	if !videoIsManifest && !isManifestKind(kinds[audioIndex]) {
		return manifestInput{}, Track{}, false
	}
	primary := manifestInput{
		URL:     tracks[videoIndex].URL,
		Headers: tracks[videoIndex].Headers,
		Kind:    kinds[videoIndex],
		Parse:   videoIsManifest,
	}
	return primary, tracks[audioIndex], true
}

// isManifestKind 判断这个协议形态是不是清单（HLS / DASH）。
func isManifestKind(kind Kind) bool {
	return kind == KindHLS || kind == KindDASH
}

// resolvePage 跑一次 yt-dlp 并把它的输出变成 [pageResolution]。
func (d *Downloader) resolvePage(
	ctx context.Context, req Request, dirs workDirs,
) (pageResolution, error) {
	// **先规范化地址，再启动解析工具**（[14 §10] 的 M12）：站点把同一个视频表达成
	// 多种链接形态（抖音的 `?modal_id=` 弹层地址就是一例），而解析器只认其中一种。
	// 规范化之后的地址才是交给 yt-dlp 的地址。
	pageURL := d.canonicalPageURL(strings.TrimSpace(req.URL))
	if pageURL == "" {
		return pageResolution{}, ErrorOf(CodePageResolveFailed, errors.New("缺少页面地址"))
	}

	info, err := d.fetchPageInfo(ctx, req, dirs, pageURL)
	if err != nil {
		return pageResolution{}, err
	}

	choices, err := selectPageChoices(info, req.Container, req.QualityLabel)
	if err != nil {
		return pageResolution{}, err
	}

	for i := range choices {
		choices[i].headers = scopedMediaHeaders(choices[i].headers, pageURL, choices[i].url, req.Headers)
	}

	first := choices[0]
	resolution := pageResolution{
		kind:      first.kind,
		url:       first.url,
		headers:   first.headers,
		subtitles: pageSubtitles(info),
	}
	if len(choices) == 1 {
		resolution.total = first.total
		return resolution, nil
	}

	// 两条独立轨：地址各归各的，凭据也各归各的（[05 §4.6.2] 的 B-304）。
	resolution.tracks = make([]Track, 0, len(choices))
	resolution.trackKinds = make([]Kind, 0, len(choices))
	for _, choice := range choices {
		resolution.tracks = append(resolution.tracks, Track{
			Kind:       choice.track,
			URL:        choice.url,
			Headers:    choice.headers,
			TotalBytes: choice.total,
		})
		resolution.trackKinds = append(resolution.trackKinds, choice.kind)
	}
	return resolution, nil
}

// fetchPageInfo 调用 yt-dlp 取回 info JSON。
//
// 会话凭据经**受限临时文件**传入（[05 §4.2]），文件权限 0600 且用完即删——
// 它含 Cookie，比 info JSON 本身更敏感（B-722）。
//
// **带会话头时最多跑两次**（[17 §3.8] 的 K53）：扩展带过来的浏览器会话头
// （含 HttpOnly 与登录态 Cookie）会让 yt-dlp 被站点拒绝，而同一个地址**不带任何
// 运行时请求头**就能解析成功——K53 的对照实验正是这么证明的。因此第一次按现状
// 带凭据跑；只有失败属于"去掉头才可能好"的两类时，才去掉**全部**运行时请求头
// 再跑一次：第二次不写配置、不传 `--config-locations`，其余参数与第一次完全相同。
func (d *Downloader) fetchPageInfo(
	ctx context.Context, req Request, dirs workDirs, pageURL string,
) (ytdlpInfo, error) {
	// 两次尝试共用的参数：attempt 2 与 attempt 1 只差 `--config-locations <路径>` 这一对。
	args := []string{"-J", "--no-playlist", "--no-warnings"}

	// Deno 是解站点脚本挑战用的 JS 运行时。**显式给出路径**：
	// 它随程序分发在 media-tools/ 下，不在 PATH 里，靠 yt-dlp 自己找是找不到的。
	if path := strings.TrimSpace(d.denoPath); path != "" {
		args = append(args, "--js-runtimes", "deno:"+path)
	}
	args = append(args, pageURL)

	// 没有会话头就没有"去掉头"这件事：这条路径的行为与今天完全一致，只跑一次。
	if len(req.Headers) == 0 {
		out, runErr := d.runPageResolve(ctx, args)
		info, _, err := d.judgePageResolve(ctx, pageURL, out, runErr)
		logPageResolveAttempt(req, 1, false, out, runErr, err)
		return info, err
	}

	configPath := filepath.Join(dirs.planDir, resolveConfigName)
	if err := writeResolveConfig(configPath, req.Headers); err != nil {
		return ytdlpInfo{}, ErrorOf(CodePageResolveFailed, err)
	}
	defer removeOwnedFile(configPath)
	// 放在靠前的位置：yt-dlp 按出现顺序解析，靠前可以确保它先于任何
	// 会被配置文件影响的选项生效。
	withConfig := append([]string{"--config-locations", configPath}, args...)

	out, runErr := d.runPageResolve(ctx, withConfig)
	info, retryable, err := d.judgePageResolve(ctx, pageURL, out, runErr)
	logPageResolveAttempt(req, 1, true, out, runErr, err)
	if err == nil {
		return info, nil
	}
	if !retryable {
		return ytdlpInfo{}, err
	}
	// 调用方已取消：不再发起第二次尝试，取消必须原样上抛（[05 §10] 的 canceled
	// 不能被压成 failed）。
	if ctx.Err() != nil {
		return ytdlpInfo{}, ctx.Err()
	}

	// attempt 2：去掉**全部**运行时请求头（K53 的对照实验：不带会话头时该地址可解析）。
	// 不写配置、不传 `--config-locations`；其余参数与 attempt 1 完全相同。
	out2, runErr2 := d.runPageResolve(ctx, args)
	info2, _, err2 := d.judgePageResolve(ctx, pageURL, out2, runErr2)
	logPageResolveAttempt(req, 2, false, out2, runErr2, err2)
	if err2 == nil {
		return info2, nil
	}
	if ctx.Err() != nil {
		return ytdlpInfo{}, ctx.Err()
	}

	// 两次都失败：仍返回 attempt 1 的错误（码、适配器结论与退出码都留在错误链上），
	// 只在 cause 里补一条可诊断事实——两次的退出码。
	// **只放退出码与 attempt 序号**：stderr 原文、媒体地址、签名参数与任何请求头的
	// 值都不得进错误文本、cause 或日志（B-722 / B-303 / [12 §3.3] 的 E2/E3）。
	return ytdlpInfo{}, ErrorOf(CodePageResolveFailed, fmt.Errorf(
		"去掉运行时请求头重试一次后仍未解析成功（attempt 1 退出码 %s，attempt 2 退出码 %s）: %w",
		pageExitCodeText(out, runErr), pageExitCodeText(out2, runErr2), err))
}

// runPageResolve 发起一次 yt-dlp 解析调用。
//
// 超时与输出上限原样沿用今天的取值：重试只去掉运行时请求头，不改任何工具参数
// （[17 §3.8] 的 K53 只要求"去掉会话头"，不改超时、不改输出上限）。
func (d *Downloader) runPageResolve(ctx context.Context, args []string) (ToolOutput, error) {
	if ctx.Err() != nil {
		// 调用方已取消：连工具都不启动，取消原样上抛（[05 §10]）。
		return ToolOutput{}, ctx.Err()
	}
	return d.runner.Run(ctx, ToolCall{
		Path:        d.ytdlpPath,
		Args:        args,
		Timeout:     d.toolWait,
		OutputLimit: pageResolveOutputLimit,
	})
}

// judgePageResolve 把一次解析调用的原始结果变成结论。
//
// 第二个返回值只回答一个问题：**去掉运行时请求头再跑一次有没有可能改变结果**
// （[17 §3.8] 的 K53）。它只有两种成立的情形：
//
//  1. 工具跑完并报了非零退出，而适配器**没有**翻译出站点错误码；
//  2. 拿到了输出，却解析不出 info JSON。
//
// 取消、超时与启动失败、输出被截断、适配器已给出站点结论这四种一律不成立：
// 它们要么与会话头无关，要么再跑一次只会把用户的等待翻倍。
func (d *Downloader) judgePageResolve(
	ctx context.Context, pageURL string, out ToolOutput, runErr error,
) (ytdlpInfo, bool, error) {
	if runErr != nil {
		if ctx.Err() != nil {
			return ytdlpInfo{}, false, ctx.Err()
		}
		// 超时与启动失败都归为"解析没成功"：对用户而言两者都是"这次没解析出来，
		// 稍后重试"，而 `page_resolve_failed` 在 [05 §7.1] 里是可重试的。
		return ytdlpInfo{}, false, ErrorOf(CodePageResolveFailed, runErr)
	}
	if out.ExitFailure {
		// 站点适配器可以为这条原始输出声明一条更准确的失败码（[05 §4.2] 的
		// 追加条款、[14 §5] 的 `errors`）。stderr 原文**只在内存里过一遍**。
		if siteErr := d.translateResolveError(pageURL, out); siteErr != nil {
			return ytdlpInfo{}, false, siteErr
		}
		// **刻意不把 yt-dlp 的 stderr 放进 cause**：它经常整条带上媒体地址与
		// 查询串（含签名参数），那是 [12 §3.3] 的 E2/E3 与 B-722 禁止进日志的内容。
		// 输出被截断时不重试：截断是"输出太大"，与会话头无关。
		return ytdlpInfo{}, !out.Truncated, ErrorOf(CodePageResolveFailed,
			fmt.Errorf("页面解析工具退出码 %d", out.ExitCode))
	}
	if out.Truncated {
		return ytdlpInfo{}, false, ErrorOf(CodePageResolveFailed, errors.New("页面解析输出超出上限"))
	}

	info, err := parsePageInfo(out.Stdout)
	if err != nil {
		return ytdlpInfo{}, true, ErrorOf(CodePageResolveFailed, err)
	}
	return info, false, nil
}

// pageExitCodeText 把一次尝试的退出码变成可以安全进 cause 的文本。
//
// 没取得退出码（工具没启动、超时或被取消）时如实写"未取得"，不猜数字：
// 退出码是这条失败里唯一允许进日志的事实（B-722 / [12 §3.3] 的 E2/E3）。
func pageExitCodeText(out ToolOutput, runErr error) string {
	if runErr != nil {
		return "未取得"
	}
	return strconv.Itoa(out.ExitCode)
}

// logPageResolveAttempt 记下一次页面解析尝试的可诊断事实（[17 §3.8] 的 K53）。
//
// 为什么必须有它：服务层按 [12 §3.3] 的 E2/E3 **刻意不回显引擎错误文案**，因此
// 「带会话头失败、去头后成功」这件事在计划、界面与既有失败日志里都看不到——
// 没有这条日志，排查只能反复猜「是网络、是工具、还是头」。
//
// 字段只放安全事实：attempt 序号、是否带运行时请求头、**请求头名**、退出码、耗时与结论。
// 请求头的**值**、yt-dlp 的 stderr、页面地址、媒体地址与签名参数一律不进日志
// （B-722 / B-303）。
func logPageResolveAttempt(
	req Request, attempt int, withHeaders bool, out ToolOutput, runErr, err error,
) {
	attrs := []any{
		"component", "download",
		"event", "page_resolve_attempt",
		"plan_id", req.PlanID,
		"attempt", attempt,
		"with_runtime_headers", withHeaders,
		"exit_code", out.ExitCode,
		"duration_ms", out.Duration.Milliseconds(),
		"outcome", pageResolveOutcome(out, runErr, err),
	}
	if withHeaders {
		attrs = append(attrs, "header_names", headerNames(req.Headers))
	}
	if err == nil {
		slog.Info("页面解析尝试完成", attrs...)
		return
	}
	slog.Warn("页面解析尝试未成功", attrs...)
}

// pageResolveOutcome 把一次尝试归成一个稳定枚举（排查时按它分流，不看文案）。
func pageResolveOutcome(out ToolOutput, runErr, err error) string {
	switch {
	case err == nil:
		return "ok"
	case runErr != nil:
		// 超时、启动失败与调用方取消都落在这一类：工具没给出可用的退出码。
		return "tool_error"
	case out.ExitFailure:
		var siteErr *SiteError
		if errors.As(err, &siteErr) {
			return "site_error"
		}
		return "exit_failure"
	case out.Truncated:
		return "truncated"
	default:
		return "unparsable"
	}
}

// headerNames 把请求头的**名**按字典序拼成一行——值一律不取（B-722）。
func headerNames(headers http.Header) string {
	if len(headers) == 0 {
		return ""
	}
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// canonicalPageURL 在启动解析工具**之前**把页面地址规范化（[14 §10] 的 M12）。
//
// 三种情况原样返回，它们是同一件事——"没有可用的规范化声明"：
// 未接线（PageHints 为 nil）、适配器没声明 `resolve.canonicalizePageUrl`、
// 或声明给不出结果。**让一个坏声明把好地址吞掉，比不做规范化更糟**，
// 所以这里只接受非空的结果。
func (d *Downloader) canonicalPageURL(pageURL string) string {
	if d.pageHints == nil || pageURL == "" {
		return pageURL
	}
	if canonical := strings.TrimSpace(d.pageHints.CanonicalPageURL(pageURL)); canonical != "" {
		return canonical
	}
	return pageURL
}

// translateResolveError 让站点适配器把解析工具的原始输出（stderr）翻译成它自己
// 声明的失败码（[05 §4.2] 的追加条款、[14 §5] 的 `errors`）。
//
// 四条约束：
//   - **原文只在内存里过一遍**：不进日志、不进任何 `Error()`、不进 cause（B-722）；
//   - 只在**工具确实跑完并报了非零退出**时才翻译。超时与启动失败是可重试的
//     临时故障（[05 §7.1]），把它们翻译成声明码会把"重试一下就好"变成
//     "需要人工处理"，那是错的；
//   - 未接线、未命中、或声明给不出码/文案时返回 nil，调用方仍报
//     `page_resolve_failed`。缺文案的声明**不能**顶替这个码：`DownloadError`
//     的消息为空时会回落到通用文案（[05 §7.4]），那等于把声明的信息丢掉；
//   - cause 里只放不含原文的事实（退出码），它是唯一能进日志的部分。
func (d *Downloader) translateResolveError(pageURL string, out ToolOutput) error {
	if d.pageHints == nil {
		return nil
	}
	if out.TimedOut {
		// 超时是临时故障，不是站点状态：即使工具同时报非零退出与超时，
		// 也要留在可重试的 `page_resolve_failed` 上。
		return nil
	}
	code, message, ok := d.pageHints.TranslateResolveError(pageURL, string(out.Stderr))
	if !ok || strings.TrimSpace(code) == "" || strings.TrimSpace(message) == "" {
		return nil
	}
	return &SiteError{
		Code:    Code(code),
		Message: message,
		cause:   fmt.Errorf("页面解析工具退出码 %d", out.ExitCode),
	}
}

// writeResolveConfig 把会话凭据写成 yt-dlp 能读的配置文件。
//
// 里面**只有** `--add-headers`：这份文件是"凭据的唯一出口"，
// 加任何别的选项都会让它悄悄改变解析行为（那属于代码的职责，不属于数据的）。
func writeResolveConfig(path string, headers http.Header) error {
	keys := make([]string, 0, len(headers))
	for key := range headers {
		keys = append(keys, key)
	}
	// 排序只为让同一份输入永远产出同一份文件（测试可复现），与 HTTP 语义无关。
	sort.Strings(keys)

	var buf strings.Builder
	for _, key := range keys {
		value := headers.Get(key)
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key+value, deniedHeaderChars) {
			return errors.New("请求头含无法安全传递的字符")
		}
		// strconv.Quote 产出的是双引号包裹、反斜杠转义的字符串；
		// yt-dlp 的配置文件按 shell 规则切分，两者对这两个字符的处理一致。
		buf.WriteString("--add-headers ")
		buf.WriteString(strconv.Quote(key + ": " + value))
		buf.WriteByte('\n')
	}

	if err := os.WriteFile(path, []byte(buf.String()), 0o600); err != nil {
		return errors.New("无法写入页面解析所需的临时文件")
	}
	return nil
}

// parsePageInfo 解析 yt-dlp 的 `-J` 输出。
func parsePageInfo(raw []byte) (ytdlpInfo, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ytdlpInfo{}, errors.New("页面解析没有给出结果")
	}
	var info ytdlpInfo
	if err := json.Unmarshal([]byte(trimmed), &info); err != nil {
		return ytdlpInfo{}, errors.New("页面解析的输出无法理解")
	}
	return info, nil
}

// selectPageChoices 按 [05 §5.3] 的同一套规则挑出要下载的来源。
//
// 顺序是固定的：先看要不要视频（由输出容器决定），再按档位/分辨率选视频，
// 最后按"视频是否自带音频"决定是一条轨还是两条。
func selectPageChoices(info ytdlpInfo, container, qualityLabel string) ([]pageChoice, error) {
	formats := pageFormats(info)
	if len(formats) == 0 {
		return nil, ErrorOf(CodePageMediaUnavailable, errors.New("页面里没有可下载的媒体"))
	}

	if wantsAudio(container) && !wantsVideo(container) {
		audio := pickAudioFormat(formats)
		if audio == nil {
			return nil, ErrorOf(CodePageMediaUnavailable, errors.New("页面里没有音频流"))
		}
		return []pageChoice{choiceOf(*audio, trackKindAudio)}, nil
	}

	video, err := pickVideoFormat(formats, qualityLabel)
	if err != nil {
		return nil, err
	}
	if video == nil {
		return nil, ErrorOf(CodePageMediaUnavailable, errors.New("页面里没有视频流"))
	}

	if hasAudioStream(*video) {
		// 自带音频：一条轨就够了，合并那一步不需要发生（[05 §4.6.2] 的前提是"分离"）。
		return []pageChoice{choiceOf(*video, trackKindVideo)}, nil
	}

	audio := pickAudioFormat(formats)
	if audio == nil {
		return nil, ErrorOf(CodePageMediaUnavailable, errors.New("页面里没有音频流"))
	}
	return []pageChoice{
		choiceOf(*video, trackKindVideo),
		choiceOf(*audio, trackKindAudio),
	}, nil
}

// pageFormats 取出可用的格式列表。
//
// 三种形状都要容忍：`-J` 通常给 `formats`；单格式的提取器只给顶层字段；
// 而 `--no-playlist` 被提取器忽略时会给出 `entries`（取第一条，
// 总比拿一个没有格式的播放列表去报"没有媒体"更接近用户的意图）。
func pageFormats(info ytdlpInfo) []ytdlpFormat {
	if len(info.Formats) > 0 {
		return info.Formats
	}
	if len(info.Entries) > 0 {
		return pageFormats(info.Entries[0])
	}
	if strings.TrimSpace(info.URL) != "" {
		return []ytdlpFormat{info.asFormat()}
	}
	return nil
}

// pickVideoFormat 选视频轨。
//
// 规则见 [05 §4.2] 的「选轨」行（与 §5.3 的清单选流同源，多一条"同分辨率直链优先"）：
// 声明了档位就按档位匹配（多个取直链优先、再取码率最高），**匹配不到不退档**；
// 没有声明就取分辨率最高、并列取直链优先、再取码率最高。
func pickVideoFormat(formats []ytdlpFormat, qualityLabel string) (*ytdlpFormat, error) {
	candidates := make([]ytdlpFormat, 0, len(formats))
	for _, format := range formats {
		if hasVideoStream(format) {
			candidates = append(candidates, format)
		}
	}
	if len(candidates) == 0 {
		return nil, nil
	}

	if height, ok := parseQualityHeight(qualityLabel); ok {
		matched := make([]ytdlpFormat, 0, len(candidates))
		for _, format := range candidates {
			if format.Height == height {
				matched = append(matched, format)
			}
		}
		if len(matched) == 0 {
			// 不退到相近档位、不静默选默认流（[05 §5.3]）。
			return nil, ErrorOf(CodeManifestNoMatchingStream,
				fmt.Errorf("页面里没有 %dp 的内容", height))
		}
		return &matched[bestVideoIndex(matched)], nil
	}

	return &candidates[bestVideoIndex(candidates)], nil
}

// bestVideoIndex 返回"分辨率最高、并列时直链优先、再并列时码率最高"的那条。
//
// 判据是确定的，不是"取第一个"：清单与格式列表的顺序由站点决定，
// 把顺序当默认就是把画质交给运气（[05 §5.3] 的同一理由）。
//
// **直链优先**（2026-12-26 增补，[05 §5.3]）：同分辨率下先取直链、再比码率。
// 理由是两条路径的可靠性不同——直链走 P1（可续传、字节口径进度、失败按 §8 重试），
// 清单走 P2（FFmpeg 一次性拉取、无续传、进度只有时长口径）。分辨率相同时码率差异
// 来自编码而非档位，而 [05 §6] 的"不静默降级画质"以分辨率为准，所以这条排序
// **不构成**降级。清单轨仍然可用：只有清单可选时照旧选清单。
func bestVideoIndex(formats []ytdlpFormat) int {
	best := 0
	for i := 1; i < len(formats); i++ {
		if betterVideoFormat(formats[i], formats[best]) {
			best = i
		}
	}
	return best
}

// betterVideoFormat 判断候选 a 是否**严格优于** b：分辨率 → 直链 → 码率。
func betterVideoFormat(a, b ytdlpFormat) bool {
	if a.Height != b.Height {
		return a.Height > b.Height
	}
	if aDirect, bDirect := isDirectFormat(a), isDirectFormat(b); aDirect != bDirect {
		return aDirect
	}
	return a.TBR > b.TBR
}

// isDirectFormat 判断这条格式是不是直链（protocol 不是清单）。
func isDirectFormat(format ytdlpFormat) bool {
	return formatKind(format.Protocol) == KindDirect
}

// pickAudioFormat 选音频轨：先看码率，再看文件大小。
func pickAudioFormat(formats []ytdlpFormat) *ytdlpFormat {
	best := -1
	for i, format := range formats {
		if !hasAudioStream(format) {
			continue
		}
		if best < 0 || format.ABR > formats[best].ABR ||
			(format.ABR == formats[best].ABR && format.TBR > formats[best].TBR) {
			best = i
		}
	}
	if best < 0 {
		return nil
	}
	return &formats[best]
}

// choiceOf 把一条格式变成本次要下载的来源。
func choiceOf(format ytdlpFormat, track string) pageChoice {
	return pageChoice{
		kind:    formatKind(format.Protocol),
		url:     format.URL,
		headers: formatHeaders(format),
		total:   formatBytes(format),
		track:   track,
	}
}

// formatKind 按协议判断这条来源是直链还是清单。
//
// 用协议而不是扩展名：同一个 `https` 地址既可能是 mp4 也可能是分片清单，
// 而 yt-dlp 的 `protocol` 字段正是它自己下载时会走的那条路（[05 §4.0] 第一步）。
func formatKind(protocol string) Kind {
	lowered := strings.ToLower(strings.TrimSpace(protocol))
	switch {
	case strings.HasPrefix(lowered, "m3u8"):
		return KindHLS
	case strings.HasPrefix(lowered, "dash"), lowered == "http_dash_segments":
		return KindDASH
	default:
		return KindDirect
	}
}

// formatHeaders 取 yt-dlp 为这条媒体请求准备的请求头。
func formatHeaders(format ytdlpFormat) http.Header {
	if len(format.HTTPHeaders) == 0 {
		return nil
	}
	headers := make(http.Header, len(format.HTTPHeaders))
	for key, value := range format.HTTPHeaders {
		headers.Set(key, value)
	}
	return headers
}

// formatBytes 取声明字节数；两个字段都没有时返回 0（= 未知，不猜）。
func formatBytes(format ytdlpFormat) int64 {
	if format.Filesize > 0 {
		return format.Filesize
	}
	if format.FilesizeApprox > 0 {
		return format.FilesizeApprox
	}
	return 0
}

func hasVideoStream(format ytdlpFormat) bool {
	codec := strings.TrimSpace(format.VCodec)
	return codec != "" && !strings.EqualFold(codec, "none")
}

func hasAudioStream(format ytdlpFormat) bool {
	codec := strings.TrimSpace(format.ACodec)
	return codec != "" && !strings.EqualFold(codec, "none")
}

// scopedMediaHeaders 决定这条媒体请求能带哪些凭据（B-304、[05 §4.2]）。
//
// 规则只有一条：**媒体地址与页面地址不同主机时，一个页面凭据都不带**。
// 页面凭据（Cookie / Authorization / 任何自定义会话头）是给页面用的，
// 媒体 CDN 需要的是它自己的签名与 Referer——那些已经由 yt-dlp 放在
// `http_headers` 里了（`base`）。同主机时不剥离：那本来就是同一个站点，
// 剥离只会让"解析得到、下载 403"这种最难查的失败出现。
func scopedMediaHeaders(base http.Header, pageURL, mediaURL string, session http.Header) http.Header {
	if len(session) == 0 || !sameHost(pageURL, mediaURL) {
		return base
	}
	if base == nil {
		base = make(http.Header, len(session))
	}
	for key := range session {
		value := session.Get(key)
		if strings.TrimSpace(key) == "" || strings.ContainsAny(key+value, deniedHeaderChars) {
			continue
		}
		base.Set(key, value)
	}
	return base
}

// sameHost 比较两个地址的主机名（不含端口）。
//
// 判据是**主机名**而不是 [sameHostRedirectOnly] 的"源"（scheme + host + port）：
// [05 §4.2] 的措辞是"不同主机"，而重定向那条要防的是"凭据被带到别的端口上的服务"。
// 两处要防的东西不同，所以刻意不共用同一个函数。
func sameHost(left, right string) bool {
	leftHost := hostOf(left)
	if leftHost == "" {
		return false
	}
	return leftHost == hostOf(right)
}

func hostOf(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(parsed.Hostname())
}

// ytdlpFormat 是 `-J` 输出里 formats[] 的**用到的字段**。
//
// 只声明用得到的：整份 JSON 有上百个字段，全列出来既没人维护也无法验证。
type ytdlpFormat struct {
	FormatID       string            `json:"format_id"`
	URL            string            `json:"url"`
	Ext            string            `json:"ext"`
	VCodec         string            `json:"vcodec"`
	ACodec         string            `json:"acodec"`
	Width          int               `json:"width"`
	Height         int               `json:"height"`
	TBR            float64           `json:"tbr"`
	ABR            float64           `json:"abr"`
	Protocol       string            `json:"protocol"`
	Filesize       int64             `json:"filesize"`
	FilesizeApprox int64             `json:"filesize_approx"`
	HTTPHeaders    map[string]string `json:"http_headers"`
}

// ytdlpInfo 是 `-J` 输出的顶层结构。
type ytdlpInfo struct {
	ID        string                     `json:"id"`
	Title     string                     `json:"title"`
	URL       string                     `json:"url"`
	Ext       string                     `json:"ext"`
	VCodec    string                     `json:"vcodec"`
	ACodec    string                     `json:"acodec"`
	Protocol  string                     `json:"protocol"`
	Formats   []ytdlpFormat              `json:"formats"`
	Entries   []ytdlpInfo                `json:"entries"`
	Duration  float64                    `json:"duration"`
	Headers   map[string]string          `json:"http_headers"`
	Subtitles map[string][]ytdlpSubtitle `json:"subtitles"`
}

// ytdlpSubtitle 是 `subtitles.<语言>[]` 的一项。
//
// `ext` 与 `url` 都要：同一个语言常同时给出 `vtt` 与 `json3`，
// 而**只有 `url` 指向一份可直接落盘的字幕文件**——`json3` 是播放器的
// 时间轴数据，不是 [03 §3.3] 允许的交付格式。
type ytdlpSubtitle struct {
	URL  string `json:"url"`
	Ext  string `json:"ext"`
	Name string `json:"name"`
}

// subtitleExtRank 是同一语言有多种格式时的取舍顺序（越小越优先）。
//
// WebVTT 排第一：它是网页与播放器的通用格式，用户拿到就能用。
// TTML 排最后：它更常是广播侧的中间格式，桌面播放器支持面最窄。
var subtitleExtRank = []string{"vtt", "srt", "ass", "ssa", "ttml"}

// pageSubtitles 把 yt-dlp 的 `subtitles` 折叠成"每种语言一条"的文本轨。
//
// 用**语言排序**而不是遍历 map：map 的遍历顺序是随机的，而"选第一条"
// （[05 §5.3] 的最后一级兜底）必须稳定——同一份输入两次运行选到不同语言，
// 是那种只在用户那里偶发一次的 bug。
func pageSubtitles(info ytdlpInfo) []subtitleTrack {
	if len(info.Subtitles) == 0 && len(info.Entries) > 0 {
		// 与 [pageFormats] 同一策略：`--no-playlist` 被忽略时会给出 entries。
		return pageSubtitles(info.Entries[0])
	}

	languages := make([]string, 0, len(info.Subtitles))
	for language := range info.Subtitles {
		languages = append(languages, language)
	}
	sort.Strings(languages)

	tracks := make([]subtitleTrack, 0, len(languages))
	for _, language := range languages {
		best, bestRank := -1, len(subtitleExtRank)
		for i, item := range info.Subtitles[language] {
			if strings.TrimSpace(item.URL) == "" {
				continue
			}
			ext := subtitleExtOf(item.URL, item.Ext)
			if ext == "" {
				continue
			}
			if rank := subtitleExtRankOf(ext); rank < bestRank {
				best, bestRank = i, rank
			}
		}
		if best < 0 {
			// 这个语言只有 `json3` 之类的格式：不是能交付的字幕，跳过它。
			continue
		}
		item := info.Subtitles[language][best]
		tracks = append(tracks, subtitleTrack{
			Language: language,
			Name:     item.Name,
			URL:      strings.TrimSpace(item.URL),
			Ext:      subtitleExtOf(item.URL, item.Ext),
		})
	}
	return tracks
}

// subtitleExtRankOf 返回扩展名的优先级；不在表内的排最后。
func subtitleExtRankOf(ext string) int {
	for i, candidate := range subtitleExtRank {
		if candidate == ext {
			return i
		}
	}
	return len(subtitleExtRank)
}

// asFormat 把"只有顶层字段"的单格式输出补成一条格式记录。
func (i ytdlpInfo) asFormat() ytdlpFormat {
	return ytdlpFormat{
		URL:         i.URL,
		Ext:         i.Ext,
		VCodec:      i.VCodec,
		ACodec:      i.ACodec,
		Protocol:    i.Protocol,
		HTTPHeaders: i.Headers,
	}
}
