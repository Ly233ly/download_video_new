package media

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// maxManifestBytes 是主清单文本的读取上限。
//
// 取 8 MiB：主清单只列变体与分段索引，常见在几十 KB；给足余量是因为
// 有些站点会把整份分段索引塞进主清单。**超限直接报错而不是截断解析**——
// 截断后"解析成功但少了一半分段"会让 FFmpeg 下出一个缺内容的文件，
// 而那种文件能通过结构校验（[05 §6] 只校验流与容器）。
const maxManifestBytes = 8 << 20

// manifestChoice 是 [05 §5.3] 的"选择结果"：先探测、再选择、最后把选择结果
// **显式**交给 FFmpeg。
type manifestChoice struct {
	// Input 是交给 FFmpeg 的输入地址。
	//
	// HLS 是**选中变体的绝对地址**（相对地址已按主清单地址解析）；
	// DASH 仍是主清单地址——它的选择靠 `-map` 落实（[05 §5.3]）。
	Input string
	// MapArgs 是显式的 `-map` 参数。
	//
	// **必须显式**（[05 §4.6.1]）：不写时 FFmpeg 默认只取"第一个"，
	// 而清单里变体的排列顺序不保证与画质有关。
	//
	// AudioInput 非空时本字段里**音频那条**不生效：那时音频是第二个输入，
	// 映射必须用 `1:a:0?`，由 [Downloader.runManifestFFmpeg] 按输入数给出。
	// **视频那条仍然生效**——DASH 的档位就落在 `0:v:N` 的 N 上（见 [videoMapArg]）。
	MapArgs []string
	// AudioInput 是**独立音频**清单的绝对地址（HLS 的 `#EXT-X-MEDIA:TYPE=AUDIO`）。
	//
	// 非空表示选中的变体子清单里**只有视频分片**：音频在另一份清单里，
	// 必须作为 FFmpeg 的**第二个输入**（见 [Downloader.runManifestFFmpeg]）。
	// 为空是常态：单流清单、DASH、以及音频本来就混在变体子清单里的 HLS
	// 都维持单输入行为。
	AudioInput string
	// AudioHeaders 是**第二个输入自己**的请求头（2026-12-26 增补）。
	//
	// 非空时第二输入用它，为空时沿用主输入那份（增补前的行为）。两条轨的凭据
	// 各归各的是 [05 §4.6.2] 的 B-304：解析器给视频清单与音频轨的 `http_headers`
	// 可能不同，共用一份会让其中一条带错凭据（表现为 401/403）。
	AudioHeaders http.Header
	// TotalTime 是清单总时长（秒）；0 = 未知。
	//
	// 它只用于 [05 §4.6.3] 的**时长口径**进度。拿不到时进度退回阶段语义，
	// **不得**伪造百分比——所以 0 是一个合法且常见的取值。
	TotalTime float64
	// Subtitles 是这份清单里发现的**文本轨**（[05 §4.3]）。
	//
	// 它们不参与"选流"：字幕按 [05 §5.3] 的规则**单独下载**，
	// 只有 `merge_mode = subtitles` 时才会被真正取下来。
	Subtitles []subtitleTrack
}

// executeManifest 是 [05 §4.6.1] 的 P2：FFmpeg 在**同一个子进程**里读清单、
// 取分片、必要时合并、封装成文件。
//
// 它是 [Downloader.executeManifestInputs] 的单输入形态（主输入就是调用方给的清单）。
func (d *Downloader) executeManifest(
	ctx context.Context, req Request, dirs workDirs, onProgress func(Progress),
) (Result, error) {
	return d.executeManifestInputs(ctx, req, manifestInput{
		URL:     req.URL,
		Headers: req.Headers,
		Kind:    req.kind(),
		Parse:   true,
	}, nil, dirs, onProgress)
}

// manifestInput 是 P2 双输入路径里的**主输入**。
type manifestInput struct {
	URL     string
	Headers http.Header
	Kind    Kind
	// Parse 为 false 时主输入**原样**交给 FFmpeg（它是一条直链，不做清单解析与选流）。
	//
	// 只有 P4 解析出的"视频直链 + 音频清单"才用得上：那时主输入是直链，
	// 不能按清单去解析它（[05 §4.6.2] 的 2026-12-26 增补）。
	Parse bool
}

// executeManifestInputs 是 P2 的通用形态：主输入 + 可选的**外部第二输入**。
//
// 第二输入是 P4 解析出的独立音视频轨（2026-12-26 增补，[05 §4.6.2]）：
// 解析器给出的两条轨里只要有一条是清单，P3 的"每条轨按 P1 直链取字节"就会把
// 清单文本当字节下回来，所以那种形态改走这里——FFmpeg 用两个 `-i`，
// 主输入带视频、第二输入带音频（映射固定为 `0:v:0?` 与 `1:a:0?`）。
//
// 因此这里**没有** `merging` 这一步：清单内部的合并不产生新阶段（[05 §2.1]）。
// 末尾那次 `merging` 与 P1 同义——"把已校验的字节原子搬进「已完成」"。
//
// 阶段顺序沿用 P1 的 downloading → validating → merging（理由见 [Downloader.execute]）。
func (d *Downloader) executeManifestInputs(
	ctx context.Context, req Request, primary manifestInput, secondary *Track,
	dirs workDirs, onProgress func(Progress),
) (Result, error) {
	if strings.TrimSpace(d.ffmpegPath) == "" {
		return Result{}, d.fail(req, CodeManifestInvalid, errors.New("未找到 FFmpeg，无法下载清单"))
	}
	// [05 §4.2] 的请求头预算：超限立即拒绝，**一个字节都不写**。
	// 两个输入的请求头都会进命令行，所以**各自**都要过预算。
	if headerBudgetExceeded(primary.Headers) {
		return Result{}, d.fail(req, CodeHeadersTooLarge, errors.New("请求头超出 6 KB 预算"))
	}
	if secondary != nil && headerBudgetExceeded(secondary.Headers) {
		return Result{}, d.fail(req, CodeHeadersTooLarge, errors.New("第二输入的请求头超出 6 KB 预算"))
	}

	// 主输入是清单时走"取回 → 解析 → 选流"；是直链时原样交给 FFmpeg。
	sub := req
	sub.URL = primary.URL
	sub.Headers = primary.Headers
	sub.Kind = primary.Kind
	sub.Tracks = nil
	sub.sniffDisabled = true

	var choice manifestChoice
	if primary.Parse {
		resolved, mismatch, err := d.resolveManifest(ctx, sub)
		if err != nil {
			return Result{}, err
		}
		if mismatch != nil {
			// 改路信号：尚未写入任何字节（[05 §4.0] 第二步）。
			return Result{}, mismatch
		}
		choice = resolved
	} else {
		choice = manifestChoice{
			Input:     primary.URL,
			MapArgs:   []string{"-map", "0:v:0?", "-map", "0:a:0?"},
			TotalTime: d.probeManifestDuration(ctx, sub, primary.URL),
		}
	}
	if secondary != nil {
		choice.AudioInput = secondary.URL
		choice.AudioHeaders = secondary.Headers
	}

	target := dirs

	// 字幕在**主文件之前**取下来（[05 §4.3]）：此刻清单已经解析完、文本轨已知，
	// 而流水线还没开始写正式产物。放在交付之后取的话，"字幕取不到"就会变成
	// "主文件已交付但计划失败"，用户重试一次只会多一份重复的主文件。
	//
	// `dirs.subtitle` 可能已经被 [Downloader.executePage] 填好（P4 解析出的页面
	// 文本轨优先），那种情况下不重复取。
	if dirs.subtitle == nil {
		artifact, err := d.acquireSubtitles(ctx, req, dirs, choice.Subtitles)
		if err != nil {
			return Result{}, err
		}
		target.subtitle = artifact
	}

	target.staging = manifestStagingPath(dirs.planDir, req.Container)

	// 开场一帧零进度：不给它的话，上一轮尝试的旧值会一直挂在界面上
	// （与 P1 的 [Downloader.acquire] 同一条理由）。
	reportProgress(onProgress, Progress{Phase: PhaseDownloading})

	// 主输入的请求头跟着 [sub] 走：P4 双轨时 [req.Headers] 是**第一条轨**的凭据，
	// 而主输入未必是第一条轨（见 [splitManifestTracks]）。
	if err := d.runManifestFFmpeg(ctx, sub, choice, target, onProgress); err != nil {
		return Result{}, err
	}

	probe, err := d.validate(ctx, req, target, onProgress)
	if err != nil {
		return Result{}, err
	}

	// P2 的 total_bytes 通常是 NULL：FFmpeg 写出多少字节事先不知道，
	// 而 [05 §4.6.3] 明令**不得**用估算值填充。
	reportPhase(onProgress, PhaseMerging, probe.Size, 0)

	delivered, err := deliverFile(req.OutputDir, req.OutputName, target.staging, probe.Size)
	if err != nil {
		return Result{}, err
	}
	result := Result{FinalPath: delivered.Path, Bytes: delivered.Bytes, Probe: probe}
	d.attachSubtitles(req, target, &result)
	return result, nil
}

// manifestStagingPath 给 P2 的产物一个**带正确扩展名**的路径。
//
// 扩展名不是装饰：FFmpeg 靠它推断封装格式。刻意**不传 `-f`**——
// 那需要在本包维护一份"容器名 → FFmpeg 格式名"的对照表（`mkv` 要写
// `matroska`、`m4a` 要写 `ipod`……），而这张表 FFmpeg 自己就有，
// 且它的取值随版本变化。文件名只活在临时目录里，交付时会被换成用户的输出名。
func manifestStagingPath(planDir, container string) string {
	name := normalizeContainer(container)
	if name == "" {
		name = "bin"
	}
	return filepath.Join(planDir, "manifest."+name)
}

// resolveManifest 取主清单、解析它、按 [05 §5.3] 选流，并尽量取得总时长。
//
// 返回的 `*RouteMismatch` 表示"提示说这是清单，但拿回来的不是"——
// 那是 [05 §4.0] 第二步允许的一种改路（改走 P4），由调用方决定要不要降。
// 出现它时**尚未写入任何字节**。
func (d *Downloader) resolveManifest(
	ctx context.Context, req Request,
) (manifestChoice, *RouteMismatch, error) {
	text, contentType, baseURL, err := d.fetchManifest(ctx, req)
	if err != nil {
		return manifestChoice{}, nil, err
	}

	// Content-Type 明说是网页：不必再试解析（[05 §4.0] 第二步第三种情形）。
	if isHTMLContentType(contentType) {
		return manifestChoice{}, newRouteMismatch(KindPage, "内容是一份网页而不是清单"), nil
	}

	variants, subtitles, parseErr := parseManifestText(text, req.kind(), baseURL)
	if parseErr != nil {
		// 提示的格式解析不了时，看 Content-Type 与文本形态是否指向**另一种**清单。
		// 这是"输入形态"层面的判定，按 [05 §4.0] 第一步**不消耗**降级机会；
		// 与 direct 那条"不嗅探响应体"的纪律不冲突——那次嗅探的代价是把一条能下的
		// 直链推给页面解析，这次只是换一个解析器，选错也无副作用。
		if alt, ok := alternateManifestKind(req.kind(), contentType, text); ok {
			variants, subtitles, parseErr = parseManifestText(text, alt, baseURL)
		}
	}
	if parseErr != nil {
		// 真解析不了：这是 [05 §4.0] 第二步第三种情形（提示是清单、清单解析不了）。
		// 不报 manifest_invalid——那会让计划直接失败，而用户手里那条页面地址
		// 还有一条路可走（P4）。
		return manifestChoice{}, newRouteMismatch(KindPage, "清单无法解析"), nil
	}

	chosen, ok := selectManifestVariant(variants, req.QualityLabel)
	if !ok {
		// [05 §5.3]：无匹配就报错，**不得**退到相近档位、不得静默选默认流。
		return manifestChoice{}, nil, d.fail(req, CodeManifestNoMatchingStream,
			fmt.Errorf("清单里没有符合档位 %q 的流", req.QualityLabel))
	}

	choice := manifestChoice{
		Input:      chosen.Input,
		MapArgs:    chosen.MapArgs,
		AudioInput: chosen.AudioInput,
		Subtitles:  subtitles,
	}
	// 总时长只影响进度口径，取不到就退化为阶段语义（[05 §4.6.3] 明确允许）。
	choice.TotalTime = d.probeManifestDuration(ctx, req, chosen.Input)
	return choice, nil, nil
}

// fetchManifest 取回主清单文本与它的最终地址。
//
// 取不回来算**可重试**的下载失败：清单地址抖动与分片抖动是同一类问题
// （[05 §4.6.1]："清单地址失效仍按 §8 计数并最终 failed"）。
func (d *Downloader) fetchManifest(
	ctx context.Context, req Request,
) (text, contentType, finalURL string, err error) {
	httpReq, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, req.URL, nil)
	if reqErr != nil {
		// 刻意不带上原始错误：它的文本含完整 URL（[12 §3.3] 的 E3）。
		return "", "", "", d.fail(req, CodeDownloadFailed, errors.New("构造清单请求失败"))
	}
	for key, values := range req.Headers {
		for _, value := range values {
			httpReq.Header.Add(key, value)
		}
	}

	resp, doErr := d.client.Do(httpReq)
	if doErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return "", "", "", d.fail(req, CodeDownloadFailed, ctxErr)
		}
		return "", "", "", d.fail(req, fetchErrorCode(doErr, CodeDownloadFailed),
			fmt.Errorf("取清单失败: %w", scrubURLError(doErr)))
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", "", "", d.fail(req, CodeDownloadFailed, statusCause(resp.StatusCode))
	}

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxManifestBytes+1))
	if readErr != nil {
		return "", resp.Header.Get("Content-Type"), "", d.fail(req, CodeDownloadFailed,
			fmt.Errorf("读取清单失败: %w", readErr))
	}
	if len(body) > maxManifestBytes {
		return "", "", "", d.fail(req, CodeManifestInvalid, errors.New("清单文本超出上限"))
	}

	final := req.URL
	if resp.Request != nil && resp.Request.URL != nil {
		// 相对地址要按**最终**地址解析：同源重定向（[05 §4.1] 只允许同源）
		// 可能把清单换到另一个目录下。
		final = resp.Request.URL.String()
	}
	return string(body), resp.Header.Get("Content-Type"), final, nil
}

// alternateManifestKind 判断"这份文本其实是另一种清单"。
func alternateManifestKind(hint Kind, contentType, text string) (Kind, bool) {
	if kind, ok := manifestContentTypes[normalizeContentType(contentType)]; ok && kind != hint {
		return kind, true
	}
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "#EXTM3U") && hint != KindHLS {
		return KindHLS, true
	}
	if strings.Contains(trimmed, "<MPD") && hint != KindDASH {
		return KindDASH, true
	}
	return "", false
}

// manifestVariant 是清单里的一条可选流（HLS 的一个变体，或 DASH 的一个 Representation）。
type manifestVariant struct {
	Width     int
	Height    int
	Bandwidth int
	// Input 与 MapArgs 是"选中它时交给 FFmpeg 的东西"，在解析阶段就算好，
	// 免得选择逻辑里再掺一次格式判断。
	Input   string
	MapArgs []string
	// AudioInput 是这条变体对应的**独立音频**清单绝对地址。
	//
	// 只有主清单的 `#EXT-X-STREAM-INF` 带 `AUDIO="<group>"`、且该 group 里有
	// 带 `URI` 的 `#EXT-X-MEDIA:TYPE=AUDIO` 条目时才非空。非空时子清单里没有
	// 音频分片，选中它就必须把 AudioInput 作为 FFmpeg 的第二个输入，
	// 否则产物无声（[Downloader.runManifestFFmpeg]）。
	AudioInput string
}

// hlsStreamInf 匹配 `#EXT-X-STREAM-INF:` 行。
var hlsStreamInf = regexp.MustCompile(`(?i)^#EXT-X-STREAM-INF:`)

// hlsResolution 匹配 `RESOLUTION=1920x1080`。
var hlsResolution = regexp.MustCompile(`(?i)RESOLUTION=(\d+)x(\d+)`)

// hlsBandwidth 匹配 `BANDWIDTH=5000000`（也接受 `AVERAGE-BANDWIDTH`）。
var hlsBandwidth = regexp.MustCompile(`(?i)(?:AVERAGE-)?BANDWIDTH=(\d+)`)

// qualityHeight 从档位标签里取高度（`1080p` / `1080P` / `1080` → 1080）。
var qualityHeight = regexp.MustCompile(`(\d{3,4})`)

// parseManifestText 按指定的清单格式解析出可选流与**文本轨**。
//
// HLS 的单流清单（没有 `#EXT-X-STREAM-INF`）与 DASH 的单 Representation
// 清单都返回**一条**变体——那正是 [05 §5.3] 的"不必选择的情形"：
// 不做选择，直接把它唯一的轨道用 `-map` 显式交给 FFmpeg。
//
// 文本轨（字幕）与变体一起返回：[05 §4.3] 说字幕地址来自"清单内的文本轨"，
// 而清单只在这里读一次——分两趟解析等于把同一份文本读两遍。
func parseManifestText(text string, kind Kind, baseURL string) ([]manifestVariant, []subtitleTrack, error) {
	switch kind {
	case KindDASH:
		return parseDASHManifest(text, baseURL)
	default:
		return parseHLSManifest(text, baseURL)
	}
}

// parseHLSManifest 解析 HLS 主清单（[05 §5.3] 指定的探测方式：
// 读 `#EXT-X-STREAM-INF` 的 `BANDWIDTH` 与 `RESOLUTION`）。
//
// 同时读 `#EXT-X-MEDIA:TYPE=AUDIO` 的**独立音轨**：变体行带 `AUDIO="<group>"`
// 时，把该 group 的音频清单地址挂到变体上（[manifestVariant.AudioInput]）。
// 没有这种声明、或声明里没有 `URI` 的清单保持原行为——音频在变体自己的子清单里。
func parseHLSManifest(text, baseURL string) ([]manifestVariant, []subtitleTrack, error) {
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || !strings.HasPrefix(strings.TrimSpace(lines[0]), "#EXTM3U") {
		return nil, nil, errors.New("不是 HLS 清单")
	}

	// 先扫一遍音频轨目再解析变体：变体行里只有一个 `AUDIO="<group>"` 组名，
	// 地址要靠这张"组 → 候选"表对上。先扫也避免依赖"EXT-X-MEDIA 必须写在
	// STREAM-INF 之前"——HLS 不保证这个顺序。
	audioGroups := parseHLSAudioRenditions(lines, baseURL)

	variants := make([]manifestVariant, 0, 8)
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if !hlsStreamInf.MatchString(line) {
			continue
		}
		// URI 是这一行的**下一条非空且非注释**行（HLS 规范允许夹注释行）。
		uri := ""
		for j := i + 1; j < len(lines); j++ {
			candidate := strings.TrimSpace(lines[j])
			if candidate == "" || strings.HasPrefix(candidate, "#") {
				continue
			}
			uri = candidate
			break
		}
		if uri == "" {
			return nil, nil, errors.New("HLS 变体缺少地址")
		}

		// 组里没有带 `URI` 的音频条目时留空：那表示音频就在变体自己的子清单里，
		// 维持 `-map 0:a`（[parseHLSAudioRenditions] 只收带 URI 的条目）。
		audioInput := ""
		if groupID := hlsAttributes(line)["AUDIO"]; groupID != "" {
			if rendition, ok := pickHLSAudioRendition(audioGroups[groupID]); ok {
				audioInput = rendition.URL
			}
		}

		variant := manifestVariant{
			Input:      resolveManifestURL(baseURL, uri),
			MapArgs:    []string{"-map", "0:v:0?", "-map", "0:a:0?"},
			AudioInput: audioInput,
		}
		if match := hlsResolution.FindStringSubmatch(line); match != nil {
			variant.Width, _ = strconv.Atoi(match[1])
			variant.Height, _ = strconv.Atoi(match[2])
		}
		if match := hlsBandwidth.FindStringSubmatch(line); match != nil {
			variant.Bandwidth, _ = strconv.Atoi(match[1])
		}
		variants = append(variants, variant)
	}

	subtitles := parseHLSSubtitles(lines, baseURL)

	if len(variants) == 0 {
		// 单流清单：没有变体可选，它就是唯一的那条流。地址是清单自己。
		return []manifestVariant{{
			Input:   baseURL,
			MapArgs: []string{"-map", "0:v:0?", "-map", "0:a:0?"},
		}}, subtitles, nil
	}
	return variants, subtitles, nil
}

// hlsMedia 匹配 `#EXT-X-MEDIA:` 行，hlsAttribute 抓行内的 `KEY=VALUE` 属性。
var (
	hlsMedia     = regexp.MustCompile(`(?i)^#EXT-X-MEDIA:`)
	hlsAttribute = regexp.MustCompile(`([A-Za-z0-9-]+)=("[^"]*"|[^,]*)`)
)

// parseHLSSubtitles 抽取 `#EXT-X-MEDIA:TYPE=SUBTITLES` 的文本轨（[05 §4.3]）。
//
// 只认 `TYPE=SUBTITLES`：`CLOSED-CAPTIONS` 是**内嵌**在视频流里的字幕，
// 没有独立地址可下（[05 §4.3] 的旁挂交付对它无能为力）；`AUDIO` 与
// `VIDEO` 不是文本轨。没有 `URI` 的条目跳过——那表示字幕在别的变体里，
// 本程序不替用户做跨变体拼接。
//
// 扩展名挑不出白名单值（[03 §3.3]）的条目也跳过：例如 `URI="subs/zh.json3"`
// 或指向分片清单的 `.m3u8`——直接取回来会得到一份内容与扩展名不符的文件，
// 那比"这次没有字幕"更糟（与 [pageSubtitles] 同一条判据）。
func parseHLSSubtitles(lines []string, baseURL string) []subtitleTrack {
	tracks := make([]subtitleTrack, 0, 4)
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if !hlsMedia.MatchString(line) {
			continue
		}
		attributes := hlsAttributes(line)
		if !strings.EqualFold(attributes["TYPE"], "SUBTITLES") {
			continue
		}
		uri := strings.TrimSpace(attributes["URI"])
		if uri == "" {
			continue
		}
		resolved := resolveManifestURL(baseURL, uri)
		ext := subtitleExtOf(resolved, "")
		if ext == "" {
			continue
		}
		tracks = append(tracks, subtitleTrack{
			Language: attributes["LANGUAGE"],
			Name:     attributes["NAME"],
			Default:  strings.EqualFold(attributes["DEFAULT"], "YES"),
			URL:      resolved,
			Ext:      ext,
		})
	}
	return tracks
}

// hlsAttributes 把一行属性列表拆成大写键的字典。
func hlsAttributes(line string) map[string]string {
	attributes := make(map[string]string, 8)
	for _, match := range hlsAttribute.FindAllStringSubmatch(line, -1) {
		value := strings.TrimSpace(strings.Trim(match[2], `"`))
		attributes[strings.ToUpper(match[1])] = value
	}
	return attributes
}

// hlsAudioRendition 是 `#EXT-X-MEDIA:TYPE=AUDIO` 声明的一条**独立音频轨**。
//
// 这种形态下变体的子清单只含视频分片，音频在另一份清单上。Vimeo 的主清单就是
// 如此：每个变体都带 `AUDIO="audio-high"`，音频地址单独写在 `EXT-X-MEDIA` 里。
// `LANGUAGE` / `NAME` 目前不参与选择，留着让"按语言选音轨"将来有据可依。
type hlsAudioRendition struct {
	GroupID  string
	URL      string
	Default  bool
	Language string
	Name     string
}

// parseHLSAudioRenditions 抽取带独立 `URI` 的 `TYPE=AUDIO` 轨目，按 `GROUP-ID` 分组。
//
// 只收带 `URI` 的条目：没有 URI 表示音频**就在变体自己的子清单里**，
// 那种形态不需要第二个输入，`-map 0:a` 就能取到。
//
// 地址与变体地址走同一条规则解析成绝对地址（相对地址按主清单地址算，[05 §5.3]），
// 否则 FFmpeg 会按自己的当前目录解释相对路径而取不到音频。
func parseHLSAudioRenditions(lines []string, baseURL string) map[string][]hlsAudioRendition {
	groups := make(map[string][]hlsAudioRendition, 4)
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if !hlsMedia.MatchString(line) {
			continue
		}
		attributes := hlsAttributes(line)
		if !strings.EqualFold(attributes["TYPE"], "AUDIO") {
			continue
		}
		// 没有 GROUP-ID 的轨目和变体的 `AUDIO="<group>"` 对不上，选了也没用。
		groupID := attributes["GROUP-ID"]
		uri := strings.TrimSpace(attributes["URI"])
		if groupID == "" || uri == "" {
			continue
		}
		groups[groupID] = append(groups[groupID], hlsAudioRendition{
			GroupID:  groupID,
			URL:      resolveManifestURL(baseURL, uri),
			Default:  strings.EqualFold(attributes["DEFAULT"], "YES"),
			Language: attributes["LANGUAGE"],
			Name:     attributes["NAME"],
		})
	}
	return groups
}

// pickHLSAudioRendition 从同一个 `GROUP-ID` 的候选里挑一条。
//
// 规则是确定的：`DEFAULT=YES` 优先；同组都没标默认时取清单里的第一条
// （同组多条通常只是不同语言，排序本身没有质量含义）。
func pickHLSAudioRendition(renditions []hlsAudioRendition) (hlsAudioRendition, bool) {
	if len(renditions) == 0 {
		return hlsAudioRendition{}, false
	}
	for _, rendition := range renditions {
		if rendition.Default {
			return rendition, true
		}
	}
	return renditions[0], true
}

// mpdDocument 是 DASH 清单里我们真正要用的那几层。
//
// 只声明需要的字段：`encoding/xml` 会忽略未声明的元素，
// 于是这份结构对 MPD 规范的演进不敏感（多出来的属性/元素不构成失败）。
type mpdDocument struct {
	Periods []mpdPeriod `xml:"Period"`
}

type mpdPeriod struct {
	AdaptationSets []mpdAdaptationSet `xml:"AdaptationSet"`
}

type mpdAdaptationSet struct {
	ContentType     string              `xml:"contentType,attr"`
	MimeType        string              `xml:"mimeType,attr"`
	Lang            string              `xml:"lang,attr"`
	Width           int                 `xml:"width,attr"`
	Height          int                 `xml:"height,attr"`
	BaseURL         string              `xml:"BaseURL"`
	Representations []mpdRepresentation `xml:"Representation"`
}

type mpdRepresentation struct {
	Bandwidth int    `xml:"bandwidth,attr"`
	Width     int    `xml:"width,attr"`
	Height    int    `xml:"height,attr"`
	MimeType  string `xml:"mimeType,attr"`
	BaseURL   string `xml:"BaseURL"`
}

// parseDASHManifest 解析 DASH 清单（[05 §5.3]：读 `AdaptationSet` 与
// `Representation` 的 `bandwidth` / `width` / `height`）。
//
// **流序号按"该 Representation 在同类型 Representation 里的出现次序"编**：
// FFmpeg 的 dash 解复用器为每个 Representation 建一条流，而 `-map 0:v:N`
// 里的 N 就是这个次序。这条假设在阶段 3 用真实 DASH 样本校核
// （[05 §12] 的待确认项）；选错时 FFmpeg 会以"映射不到流"退出，
// 我们把它报成 `manifest_no_matching_stream`，不会交付一个错的档位。
func parseDASHManifest(text, baseURL string) ([]manifestVariant, []subtitleTrack, error) {
	var doc mpdDocument
	if err := xml.Unmarshal([]byte(text), &doc); err != nil {
		return nil, nil, fmt.Errorf("解析 DASH 清单失败: %w", err)
	}

	variants := make([]manifestVariant, 0, 8)
	videoIndex, audioIndex := 0, 0
	for _, period := range doc.Periods {
		for _, set := range period.AdaptationSets {
			for _, rep := range set.Representations {
				switch adaptationKind(set, rep) {
				case "video":
					variant := manifestVariant{
						Width:     firstPositive(rep.Width, set.Width),
						Height:    firstPositive(rep.Height, set.Height),
						Bandwidth: rep.Bandwidth,
						Input:     baseURL,
						// 视频用选中的序号，音频取第一条：画质才是"档位"
						// （[05 §5.3] 的选择依据只有 `kind` 与 `quality`）。
						MapArgs: []string{
							"-map", "0:v:" + strconv.Itoa(videoIndex),
							"-map", "0:a:0?",
						},
					}
					videoIndex++
					variants = append(variants, variant)
				case "audio":
					audioIndex++
				}
			}
		}
	}

	if videoIndex == 0 {
		return nil, nil, errors.New("DASH 清单里没有视频轨")
	}
	return variants, parseDASHSubtitles(doc, baseURL), nil
}

// parseDASHSubtitles 抽取文本 `AdaptationSet` 里的旁挂字幕（[05 §4.3]）。
//
// DASH 的字幕**不是**一条 `-map 0:s:N` 能解决的：文本 Representation 自带
// `BaseURL`，指向一份完整的 WebVTT / TTML 文件，直接取它就是（[05 §4.3]
// "单独下载，不并入主媒体"）。这也避开了"文本 Representation 在 FFmpeg 里
// 的流序号怎么数"这个没验证过的假设。
//
// 只认有 `BaseURL` 的条目：用 `SegmentTemplate` 切片的字幕要按模板拼分片再合并，
// 本阶段不做（跳过并留待 `manifest_no_matching_stream` 之外的独立判断——
// 宁可不交付字幕，也不用半份文件冒充）。
func parseDASHSubtitles(doc mpdDocument, baseURL string) []subtitleTrack {
	tracks := make([]subtitleTrack, 0, 4)
	for _, period := range doc.Periods {
		for _, set := range period.AdaptationSets {
			setBase := baseURL
			if trimmed := strings.TrimSpace(set.BaseURL); trimmed != "" {
				setBase = resolveManifestURL(baseURL, trimmed)
			}
			for _, rep := range set.Representations {
				if adaptationKind(set, rep) != "text" {
					continue
				}
				reference := firstNonEmpty(rep.BaseURL, set.BaseURL)
				if reference == "" {
					continue
				}
				url := setBase
				if trimmed := strings.TrimSpace(rep.BaseURL); trimmed != "" {
					url = resolveManifestURL(setBase, trimmed)
				}
				// 扩展名来自"声明 + 地址"两处证据：`mimeType=text/vtt` 这种
				// 声明是清单自己给的（[subtitleExtAliases] 认它），地址后缀是
				// 第二处。两处都挑不出白名单值就**跳过**——见 [parseHLSSubtitles]。
				ext := subtitleExtOf(url, firstNonEmpty(rep.MimeType, set.MimeType))
				if ext == "" {
					continue
				}
				tracks = append(tracks, subtitleTrack{
					Language: set.Lang,
					URL:      url,
					Ext:      ext,
				})
			}
		}
	}
	return tracks
}

// firstNonEmpty 返回第一个非空（去空白后）的字符串。
func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// adaptationKind 判断一个 Representation 属于视频、音频还是文本（字幕）。
func adaptationKind(set mpdAdaptationSet, rep mpdRepresentation) string {
	for _, value := range []string{set.ContentType, set.MimeType, rep.MimeType} {
		lower := strings.ToLower(value)
		switch {
		case strings.HasPrefix(lower, "video"):
			return "video"
		case strings.HasPrefix(lower, "audio"):
			return "audio"
		case strings.HasPrefix(lower, "text"),
			strings.Contains(lower, "ttml"),
			strings.Contains(lower, "vtt"):
			return "text"
		}
	}
	if firstPositive(rep.Width, set.Width) > 0 {
		return "video"
	}
	return ""
}

// firstPositive 返回第一个大于 0 的值。
func firstPositive(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return value
		}
	}
	return 0
}

// resolveManifestURL 把清单里的相对地址按清单地址解析成绝对地址。
//
// `reference` 不带查询串而 base 有时，解析结果要**继承 base 的查询串**：
// RFC 3986 的相对地址解析会把 base 的查询串丢掉，而签名清单的凭证就在
// base 的查询串里（如 Adobe CCV 的 `?hdnts=st%3D...~hmac%3D...`）。
// 继承时原样搬运 `RawQuery`，不 decode/encode——签名参数含 `%3D`/`%2F`。
// 地址自带查询串则用自己的（不合并）；base 没有查询串时行为不变。
func resolveManifestURL(baseURL, reference string) string {
	if baseURL == "" {
		return reference
	}
	base, err := url.Parse(baseURL)
	if err != nil {
		return reference
	}
	ref, err := url.Parse(reference)
	if err != nil {
		return reference
	}
	resolved := base.ResolveReference(ref)
	if ref.RawQuery == "" && base.RawQuery != "" {
		resolved.RawQuery = base.RawQuery
	}
	return resolved.String()
}

// selectManifestVariant 按 [05 §5.3] 选一条流。
//
// 规则是**确定的**，不是"静默选默认"：
//   - 声明了档位：按高度匹配（`1080p` → 1080），多个匹配取带宽最高；
//   - 没声明档位：取分辨率最高，并列取带宽最高；
//   - 没有任何分辨率信息（单流清单）：不做选择，就用那一条；
//   - 声明的档位匹配不到：**报错**，不退到相近档位。
func selectManifestVariant(variants []manifestVariant, qualityLabel string) (manifestVariant, bool) {
	if len(variants) == 0 {
		return manifestVariant{}, false
	}

	if target, ok := parseQualityHeight(qualityLabel); ok {
		best := manifestVariant{}
		found := false
		for _, variant := range variants {
			if variant.Height != target {
				continue
			}
			if !found || variant.Bandwidth > best.Bandwidth {
				best, found = variant, true
			}
		}
		return best, found
	}

	// 没声明档位：分辨率最高，并列取带宽最高。没有任何分辨率信息时
	// （HLS 单流清单、DASH 未写 width/height）保持原顺序取第一条——
	// 那时"最高"没有意义，清单里也通常只有一条。
	best := variants[0]
	for _, variant := range variants[1:] {
		switch {
		case variant.Height > best.Height:
			best = variant
		case variant.Height == best.Height && variant.Bandwidth > best.Bandwidth:
			best = variant
		}
	}
	return best, true
}

// parseQualityHeight 从档位标签里取高度；标签里没有数字时返回 false。
func parseQualityHeight(label string) (int, bool) {
	match := qualityHeight.FindStringSubmatch(label)
	if match == nil {
		return 0, false
	}
	height, err := strconv.Atoi(match[1])
	if err != nil || height <= 0 {
		return 0, false
	}
	return height, true
}

// probeManifestDuration 用 FFprobe 探测清单总时长（[05 §4.6.3] 的时长口径需要它）。
//
// 刻意**不把探测失败当错误**：总时长只影响"能不能显示百分比"，
// 而 [05 §4.6.3] 明确"拿不到总时长时 P2 退回阶段语义、不伪造百分比"。
// 所以这里所有失败路径都安静地返回 0。
//
// ⚠️ 探测的是**清单地址**而不是选中变体的地址：FFprobe 不支持对 HLS 变体
// 单独取时长（它会自己去读主清单）。同一条清单下各变体时长相同，
// 所以这个近似不影响百分比。
func (d *Downloader) probeManifestDuration(ctx context.Context, req Request, target string) float64 {
	if strings.TrimSpace(d.probePath) == "" {
		return 0
	}
	call := ToolCall{
		Path: d.probePath,
		Args: []string{
			"-hide_banner", "-v", "error",
			"-print_format", "json", "-show_format",
		},
		Timeout:     d.toolWait,
		OutputLimit: d.outLimit,
	}
	if headers := ffmpegHeaders(req.Headers); headers != "" {
		// FFprobe 与 FFmpeg 共用 http 协议选项，因此这条参数名相同。
		// 万一某个版本的 FFprobe 不认它，探测会失败——那只是"没有百分比"，
		// 不影响下载本身（见上面的说明）。
		call.Args = append(call.Args, "-headers", headers)
	}
	// 系统代理同理：只对网络输入追加，且必须在输入地址之前
	// （见 [Downloader.appendProxyForInput]）。探测失败仍只是"没有百分比"。
	call.Args = d.appendProxyForInput(call.Args, target)
	call.Args = append(call.Args, target)

	out, err := d.runner.Run(ctx, call)
	if err != nil || out.ExitFailure {
		return 0
	}
	info, parseErr := parseProbeOutput(out.Stdout)
	if parseErr != nil || info.Duration <= 0 {
		return 0
	}
	return info.Duration
}

// maxHeaderBudget 是 [05 §4.2] 的请求头预算：**6 KB**（沿用旧项目实测值）。
//
// 预算按 `-headers` 的实际形态（每行 `Key: Value\r\n`）计量，而不是按
// "原始 map 有多长"：进命令行的就是那个形态，超的是它。
const maxHeaderBudget = 6 << 10

// headerBudgetExceeded 判断请求头是否超出预算。
//
// 必须**在启动 FFmpeg 之前**判定：`-headers` 是命令行的一部分，而 Windows 的
// 命令行有约 32 KB 的硬上限——超了会以"启动工具失败"这种看不懂的方式失败，
// 既不可诊断，也不符合 [05 §7.2] 对 `headers_too_large` 的规定。
func headerBudgetExceeded(headers http.Header) bool {
	return len(headers) > 0 && len(ffmpegHeaders(headers)) > maxHeaderBudget
}

// ffmpegHeaders 把请求头拼成 FFmpeg `-headers` 需要的格式。
//
// 这是 [05 §4.2]"请求头不得放命令行"的**唯一例外**，理由写在 [05 §4.6.1]：
// FFmpeg 没有从文件或 stdin 读请求头的选项。附带的硬要求是
// **命令行不得进日志**（[12 §4.1]）——本包从不记录 `ToolCall.Args`。
func ffmpegHeaders(headers http.Header) string {
	if len(headers) == 0 {
		return ""
	}
	var builder strings.Builder
	for key, values := range headers {
		for _, value := range values {
			builder.WriteString(key)
			builder.WriteString(": ")
			builder.WriteString(value)
			// FFmpeg 要求每个头以 CRLF 结尾。
			builder.WriteString("\r\n")
		}
	}
	return builder.String()
}

// videoMapArg 从 [manifestChoice.MapArgs] 里取出**视频**那条映射。
//
// 有第二输入时音频必须来自 1 号输入（见 [Downloader.runManifestFFmpeg]），
// 但视频那条**不能**丢：DASH 的档位就落在 `0:v:N` 的 N 上（[parseDASHManifest]），
// 写死 `0:v:0?` 等于静默取第一个表示——那正是 [05 §6] 禁止的"静默降级画质"。
// HLS 与直链的 MapArgs 本来就是 `0:v:0?`，所以这条修正不改变它们的命令行。
func videoMapArg(mapArgs []string) string {
	for _, arg := range mapArgs {
		if strings.HasPrefix(arg, "0:v:") {
			return arg
		}
	}
	return "0:v:0?"
}

// runManifestFFmpeg 调 FFmpeg 完成 P2 的取字节与封装。
func (d *Downloader) runManifestFFmpeg(
	ctx context.Context, req Request, choice manifestChoice, dirs workDirs, onProgress func(Progress),
) error {
	args := []string{"-hide_banner", "-y"}
	// `-headers` 只在请求头非空时添加（[05 §4.6.1]）。
	//
	// 它是**按输入**生效的选项：给音频单独加第二个 `-i` 时必须在那个 `-i`
	// 前面再写一次，否则音频清单那次请求带不上凭据（带签名的站点会 401/403）。
	//
	// 系统代理（[Options.ProxyURL]）同样按输入生效：每一份网络输入的 `-i`
	// 之前都要写一次 `-http_proxy`，否则那份输入仍直连
	// （见 [Downloader.appendProxyForInput]）。
	headers := ffmpegHeaders(req.Headers)
	if headers != "" {
		args = append(args, "-headers", headers)
	}
	args = d.appendProxyForInput(args, choice.Input)
	args = append(args, "-i", choice.Input)
	if choice.AudioInput != "" {
		// 音频是独立 rendition（HLS 的 `#EXT-X-MEDIA:TYPE=AUDIO`）或 P4 解析出的
		// **独立音频轨**（2026-12-26 增补，见 [Downloader.executeManifestInputs]）：
		// 选中变体的子清单里只有视频分片，音频在**另一份来源**上，必须作为第二个 `-i` 输入。
		//
		// 为什么不能只 map `1:a` 而省掉这个输入：没有输入就没有流；
		// 为什么不能保留 `0:a:0?`：0 号输入根本没有音频轨（就算有，也会和
		// 1 号输入的同一段音频重复，成品里出现两条音轨）。
		//
		// 第二输入优先用 [manifestChoice.AudioHeaders]（两条轨凭据各归各的，B-304）；
		// 它为空时沿用主输入那份，行为与增补前完全一致。
		audioHeaders := ffmpegHeaders(choice.AudioHeaders)
		if audioHeaders == "" {
			audioHeaders = headers
		}
		if audioHeaders != "" {
			args = append(args, "-headers", audioHeaders)
		}
		args = d.appendProxyForInput(args, choice.AudioInput)
		args = append(args, "-i", choice.AudioInput)
		// 映射必须跟着输入序号走：视频来自 0 号输入，音频来自 1 号输入。
		//
		// 视频那条从 [manifestChoice.MapArgs] 里取（[videoMapArg]）：DASH 的档位
		// 落在 `0:v:N` 的 N 上，写死 `0:v:0?` 会静默取第一个表示。
		args = append(args, "-map", videoMapArg(choice.MapArgs), "-map", "1:a:0?")
	} else {
		args = append(args, choice.MapArgs...)
	}
	// streamcopy：不重编码（B-302）。
	args = append(args, "-c", "copy")
	// `-progress pipe:1` 让 FFmpeg 把结构化进度写到 stdout（[05 §4.6.3]）。
	// `-nostats` 关掉它默认那行会不断刷新的统计——那行是给人看的，
	// 而我们要的是可解析的键值行。
	args = append(args, "-progress", "pipe:1", "-nostats")
	args = append(args, dirs.staging)

	call := ToolCall{
		Path:        d.ffmpegPath,
		Args:        args,
		Timeout:     d.toolWait,
		OutputLimit: d.outLimit,
	}

	progress := newFFmpegProgress(choice.TotalTime, d.progress, onProgress)
	reporter := progress.feed

	var out ToolOutput
	var err error
	if streamer := streamingRunner(d.runner); streamer != nil {
		out, err = streamer.RunStreaming(ctx, call, reporter)
	} else {
		// 执行器不支持流式（只可能是测试假件）：退回一次性返回，
		// 进度只剩阶段语义——[05 §4.6.3] 允许"拿不到就不伪造百分比"。
		out, err = d.runner.Run(ctx, call)
	}

	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return d.fail(req, CodeDownloadFailed, ctxErr)
		}
		if out.TimedOut {
			return d.fail(req, CodeDownloadFailed, errors.New("清单下载超出单次调用上限"))
		}
		return d.fail(req, CodeDownloadFailed, fmt.Errorf("清单下载未能执行: %w", err))
	}
	if out.ExitFailure {
		// FFmpeg 非零退出：清单读不下来、分片取不回、封装不了都落在这里。
		// 归为**可重试**的 download_failed——[05 §4.6.1] 明确"清单地址失效
		// 仍按 §8 计数并最终 failed"，而不是立刻定案。
		return d.fail(req, CodeDownloadFailed,
			fmt.Errorf("清单下载失败（FFmpeg 退出码 %d）", out.ExitCode))
	}
	return nil
}

// ffmpegProgress 解析 FFmpeg 的 `-progress` 键值行，并把它折算成 [Progress]。
//
// 它按**行**缓冲：`onChunk` 给的增量不保证落在行边界上（[StreamingRunner]）。
type ffmpegProgress struct {
	pending   []byte
	totalTime float64
	interval  time.Duration
	last      time.Time
	emit      func(Progress)

	bytes    int64
	position float64
}

func newFFmpegProgress(totalTime float64, interval time.Duration, emit func(Progress)) *ffmpegProgress {
	return &ffmpegProgress{totalTime: totalTime, interval: interval, emit: emit}
}

// feed 接收一段 stdout 增量。
func (p *ffmpegProgress) feed(chunk []byte) {
	p.pending = append(p.pending, chunk...)
	for {
		idx := bytes.IndexByte(p.pending, '\n')
		if idx < 0 {
			return
		}
		line := strings.TrimSpace(string(p.pending[:idx]))
		p.pending = p.pending[idx+1:]
		p.handleLine(line)
	}
}

// handleLine 处理一行 `key=value`。
//
// 只认两个键：
//   - `total_size` → 已写出字节（[05 §4.6.3] 的 `downloaded_bytes`）；
//   - `out_time` → 已处理到的时间点。**刻意不用 `out_time_ms`**：它的单位
//     在 FFmpeg 历史上有过不一致（名为毫秒、实为微秒），而 `out_time` 的
//     `HH:MM:SS.ffffff` 没有歧义。
//
// 在 `progress=` 行上报（FFmpeg 每完成一块进度就写一行 `progress=continue`），
// 这样一次刷新只回调一次，而不是每个键都回调。
func (p *ffmpegProgress) handleLine(line string) {
	switch {
	case strings.HasPrefix(line, "total_size="):
		if value, err := strconv.ParseInt(strings.TrimPrefix(line, "total_size="), 10, 64); err == nil && value >= 0 {
			p.bytes = value
		}
	case strings.HasPrefix(line, "out_time="):
		if seconds, ok := parseFFmpegTime(strings.TrimPrefix(line, "out_time=")); ok {
			p.position = seconds
		}
	case strings.HasPrefix(line, "progress="):
		p.report()
	}
}

// report 按节流间隔回调一帧。
func (p *ffmpegProgress) report() {
	if p.emit == nil {
		return
	}
	if p.interval > 0 && !p.last.IsZero() && time.Since(p.last) < p.interval {
		return
	}
	p.last = time.Now()

	snapshot := Progress{Downloaded: p.bytes, Phase: PhaseDownloading}
	// 时长口径只在真的有总时长时给：拿不到就不给百分比（[05 §4.6.3]）。
	if p.totalTime > 0 && p.position > 0 {
		ratio := p.position / p.totalTime
		if ratio > 1 {
			ratio = 1
		}
		snapshot.TimeRatio = ratio
	}
	p.emit(snapshot)
}

// parseFFmpegTime 解析 `HH:MM:SS.ffffff`（也接受 `N/A` 这种占位值）。
func parseFFmpegTime(value string) (float64, bool) {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "N/A") {
		return 0, false
	}
	parts := strings.Split(value, ":")
	if len(parts) != 3 {
		return 0, false
	}
	hours, err1 := strconv.ParseFloat(parts[0], 64)
	minutes, err2 := strconv.ParseFloat(parts[1], 64)
	seconds, err3 := strconv.ParseFloat(parts[2], 64)
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, false
	}
	total := hours*3600 + minutes*60 + seconds
	if total < 0 {
		return 0, false
	}
	return total, true
}
