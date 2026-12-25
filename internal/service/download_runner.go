package service

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/Ly233ly/download_video_new/internal/media"
	"github.com/Ly233ly/download_video_new/internal/store"
)

// 下载引擎的适配（[05 §4]）。
//
// [internal/media] 的下载器只负责"跑一次直链：取字节 → FFprobe 校验 → 原子交付"，
// 它不知道计划、状态机、重试与事件；那些都在本包。这一层因此**只做字段搬运**，
// 不含任何业务判断（[04 §1.2] 的 G5）。

// NewDownloadRunner 用 [internal/media] 的下载器构造一个 Runner。
//
// 装配层通常不需要显式调用它——[New] 在 Deps.Runner 为空时会用同一路径
// 自建默认引擎。它存在是为了让"想换引擎参数"的装配层有正式入口：
//
//	runner, err := service.NewDownloadRunner(tools, media.Options{DisableRangeResume: true})
//	svc, err := service.New(service.Deps{Store: db, Tools: tools, Runner: runner})
func NewDownloadRunner(tools *media.Toolset, opts media.Options) (Runner, error) {
	engine, err := media.New(tools, opts)
	if err != nil {
		return nil, err
	}
	return &downloadRunner{engine: engine}, nil
}

// downloadRunner 把 Service 的请求/进度/结果与引擎的类型互转。
type downloadRunner struct {
	engine *media.Downloader
}

// Run 执行一次下载并把引擎的进度与错误翻译成本包的形状。
func (r *downloadRunner) Run(
	ctx context.Context, req DownloadRequest, onProgress func(DownloadProgress),
) (DownloadResult, error) {
	engineReq := toEngineRequest(req)

	result, err := r.engine.Run(ctx, engineReq, func(progress media.Progress) {
		if onProgress == nil {
			return
		}
		onProgress(fromEngineProgress(progress))
	})
	if err != nil {
		return DownloadResult{}, translateEngineError(err)
	}

	// 交付完成后文件的实际大小就是它的总长度：这是**已知事实**，不是"长度未知"，
	// 所以这里给出非 nil 的 TotalBytes（[03 §2.1] 的三态里选"已知"那一支）。
	var total *int64
	if result.Bytes > 0 {
		bytes := result.Bytes
		total = &bytes
	}
	return DownloadResult{
		FinalPath:       result.FinalPath,
		DownloadedBytes: result.Bytes,
		TotalBytes:      total,
	}, nil
}

// EngineRequest 把本包的下载请求映射成引擎请求。
//
// tempDir 是本次执行的临时目录**父目录**（`...\临时`）：引擎自己在下面建
// `临时\<plan_id>\`（[05 §11]）。传空串表示沿用 `req.TempDir`。
//
// **为什么导出**：装配层的适配器（`internal/app` 的 `planRunner`）需要同一份映射
// ——它承载输出目录、系统代理与站点提示这些只属于装配层的依赖，却又必须把
// 轨道选择（P3）、媒体类型提示、凭据与长度交给引擎。两处各写一份的后果已经
// 发生过：生产路径上的 `planRunner` 当时只搬了 `URL`，B 站的双轨计划静默退化成
// 单轨直链，10,067,551 B 的产物里只有视频流（2026-10-17 实测）。
func EngineRequest(req DownloadRequest, tempDir string) media.Request {
	resolvedTemp := req.TempDir
	if strings.TrimSpace(tempDir) != "" {
		resolvedTemp = tempDir
	}
	return buildEngineRequest(req, resolvedTemp)
}

// toEngineRequest 是 EngineRequest 的包内短形式：临时目录沿用请求里的值。
func toEngineRequest(req DownloadRequest) media.Request {
	return EngineRequest(req, req.TempDir)
}

func buildEngineRequest(req DownloadRequest, tempDir string) media.Request {
	engineReq := media.Request{
		PlanID:  req.PlanID,
		URL:     req.MediaURL,
		Headers: toHTTPHeader(req.Headers),
		// 交付目录里的文件必须能被系统按后缀识别（[05 §11]）：扩展/标题给出的
		// 名字可能只有标题（实测 `原创动态-「ONE PLUS - ACE 6」_哔哩哔哩_bilibili`
		// 与脚本的 `p6-e2e-BV…` 都落成了无后缀文件）。只有**完全没有后缀**时才补，
		// 用户显式写出的后缀一律尊重。
		OutputName: ensureOutputExtension(req.OutputName, req.OutputContainer),
		Container:  req.OutputContainer,
		TempDir:    tempDir,
		OutputDir:  req.OutputDir,
		// 0 在引擎侧表示"长度未知"，与本包的三态语义一致（[03 §2.1]）。
		TotalBytes: req.KnownTotalBytes,
		// 提示（[05 §4.0] 第一步）：引擎据此选路径，也可能在真去连了之后
		// 发现它不成立，回报改路信号由本包决定要不要降。
		Kind:         media.Kind(req.MediaKind),
		QualityLabel: req.QualityLabel,
		// [05 §4.3]：`merge_mode = subtitles` 是"下载字幕"的触发条件。
		// 字幕地址不来自创建入参（那时还不知道），只能来自解析结果——
		// 清单里的文本轨（P2）或 yt-dlp 的输出（P4），引擎两处都看得到。
		Subtitles: req.MergeMode == store.PlanMergeSubtitles,
		// P6（[05 §4.4]）：引擎不取字节，只合并/校验/交付盘上的轨道。
		BrowserMode: req.BrowserMode,
		// 视频号（[06 §8]）：解密键、档位声明与其他签名地址**只在内存**，
		// 映射见 [toEngineWechat]。
		Wechat: toEngineWechat(req.Wechat),
	}
	engineReq.Tracks = toEngineTracks(req, tempDir)
	return engineReq
}

// ensureOutputExtension 在输出名**完全没有后缀**时补上容器后缀（[05 §11]）。
//
// 为什么要在这一层做：交付目录里的文件靠后缀被系统与播放器识别成可播放文件，
// 而输出名来自扩展与标题——实测 B 站标题名（`原创动态-「ONE PLUS - ACE 6」_哔哩哔哩_bilibili`）
// 与端到端脚本名（`p6-e2e-BV1ccJS6xE5r`）都没有后缀，交付出来是一个"打不开"的文件。
// 只补"没有后缀"这一种情况：用户/扩展显式写了 `.mkv`、`.mp4` 等一律尊重，
// 不在这里猜内容格式（容器与产物一致由校验环节保证）。
func ensureOutputExtension(name, container string) string {
	trimmed := strings.TrimSpace(name)
	ext := strings.TrimSpace(strings.TrimPrefix(container, "."))
	if trimmed == "" || ext == "" || filepath.Ext(trimmed) != "" {
		return trimmed
	}
	return trimmed + "." + ext
}

// toEngineTracks 把**带地址**的轨道选择转成引擎的轨道（[05 §4.6.2] 的 P3）。
//
// 只有凑齐**两条**带地址的轨才交出它们：P3 的定义就是"两条各自独立的轨道地址"
// （[05 §4.6] 的判定表），一条轨不构成 P3——那条轨的地址就是整条计划的地址。
//
// 判据是地址而不是数量：`StreamPlan` 里没有 URL 的元素是落库投影
// （[03 §2.1.1] 明令地址不落库），它们描述"选了哪些轨"，但不足以让引擎去取字节。
//
// P6（[05 §4.4]）是唯一的例外：那时的"地址"就是盘上的文件，
// 由 [media.UploadTrackPath] 按计划与轨道名唯一给出，不需要 URL，也不能
// 要求两条——浏览器中转的单轨计划只有一条 `main`。
func toEngineTracks(req DownloadRequest, tempDir string) []media.Track {
	if req.BrowserMode {
		// 会话键与落盘名由 [uploadTrackKeys] 唯一给出：它与 [uploadRegistry.state]
		// 用的是同一份规则，扩展侧的镜像实现是 `extension/js/eagle-bridge.js` 的
		// `eagleBridgeTrackKeys`。这里**不得**再自己从 `track.Track` 取名字——旧计划
		// 把字幕记成 `track = audio` + `kind = subtitle`，按名字取会把字幕轨指到
		// `audio.bin`，音频字节随后被当字幕旁挂（docs/17-VERIFICATION.md 的 K45）。
		keys := uploadTrackKeys(req.StreamPlan)
		tracks := make([]media.Track, 0, len(req.StreamPlan))
		for index, track := range req.StreamPlan {
			tracks = append(tracks, media.Track{
				Kind:       track.Kind,
				Container:  track.Container,
				LocalPath:  media.UploadTrackPath(tempDir, req.PlanID, keys[index]),
				TotalBytes: track.Bytes,
			})
		}
		return tracks
	}
	if len(req.StreamPlan) < 2 {
		return nil
	}
	tracks := make([]media.Track, 0, len(req.StreamPlan))
	for _, track := range req.StreamPlan {
		address := strings.TrimSpace(track.URL)
		if address == "" {
			continue
		}
		tracks = append(tracks, media.Track{
			Kind:      track.Kind,
			Container: track.Container,
			URL:       address,
			// 两条轨是两次独立请求，各自带自己的凭据（B-304）：
			// 这里传的是本次计划的会话上下文，引擎不会把它转给别的地址
			// （重定向只允许同源，见 media.sameHostRedirectOnly）。
			Headers: toHTTPHeader(req.Headers),
			// 声明字节数**只在内存**（[03 §2.1.1]）：P3 用它判断
			// "已完整取回的轨不重下"（[05 §4.6.2]）。
			TotalBytes: track.Bytes,
		})
	}
	if len(tracks) < 2 {
		return nil
	}
	return tracks
}

// toEngineWechat 把视频号上下文映射成引擎的形状（[06 §8]、[04 §1.2] 的 G5）。
//
// 两侧类型各定义一份：service 侧还带 SessionID 这类计划域字段（捕获会话归属），
// 引擎只认识“解密键 + 档位声明 + 声明大小 + 其他签名地址”，多给它一个 SessionID
// 只会让媒体层开始关心它不该知道的计划语义。这里只搬引擎确实要用的字段，
// 且**不做任何转换**——任何“顺手修正”都会变成解密失败或验真误判。
//
// 切片必须复制：引擎在本次执行里持有它，而调用方之后可能复用同一个捕获快照。
func toEngineWechat(ctx *WechatContext) *media.WechatContext {
	if ctx == nil {
		return nil
	}
	return &media.WechatContext{
		DecodeKey:       ctx.DecodeKey,
		Spec:            ctx.Spec,
		DeclaredSize:    ctx.DeclaredSize,
		DeclaredWidth:   ctx.DeclaredWidth,
		DeclaredHeight:  ctx.DeclaredHeight,
		AlternativeURLs: append([]string(nil), ctx.AlternativeURLs...),
	}
}

// toHTTPHeader 把会话上下文交给引擎。它只在本次请求内使用，
// 引擎不持久化、不记录（B-303 / B-722）。
func toHTTPHeader(headers map[string]string) http.Header {
	if len(headers) == 0 {
		return nil
	}
	out := make(http.Header, len(headers))
	for key, value := range headers {
		out.Set(key, value)
	}
	return out
}

// EngineProgress 把引擎进度映射成本包的进度。
//
// 引擎用 `Total == 0` 表示"长度未知"，本包用 `TotalBytes == nil`——
// 两者是同一件事的两种写法，这里做唯一一次转换（[03 §2.1]：**不得用 0 表示未知**）。
//
// 导出给装配层的适配器复用（`internal/app` 的 `planRunner`）：进度里的
// `phase_detail` 与 `time_ratio` 的**唯一**来源就是这里，另写一份必然漂移
// ——缺失时界面只剩"正在下载"，看不出 P2 到底动没动。
func EngineProgress(progress media.Progress) DownloadProgress {
	out := DownloadProgress{
		DownloadedBytes: progress.Downloaded,
		Phase:           progress.Phase,
		PhaseDetail:     phaseDetailFor(progress.Phase),
		TimeRatio:       progress.TimeRatio,
	}
	if progress.Total > 0 {
		total := progress.Total
		out.TotalBytes = &total
		return out
	}
	// 总长度未知、但引擎给了时长口径的进度（[05 §4.6.3] 的 P2）：把它拼进那句
	// 可直接展示的文案。否则界面上只剩一句"正在下载"，用户看不出它到底动没动。
	if progress.TimeRatio > 0 {
		out.PhaseDetail = fmt.Sprintf("%s %d%%", out.PhaseDetail, percentOf(progress.TimeRatio))
	}
	return out
}

// fromEngineProgress 是包内短形式，保留给既有测试与调用点。
func fromEngineProgress(progress media.Progress) DownloadProgress {
	return EngineProgress(progress)
}

// percentOf 把 0..1 的比例变成 1..100 的整数百分比。
//
// 下限刻意是 1 而不是 0：已经报出比例了却显示 0%，看起来像"卡住没动"；
// 上限是 100，避免引擎偶尔报出略大于 1 的比例时界面显示出三位数。
func percentOf(ratio float64) int {
	percent := int(ratio*100 + 0.5)
	if percent < 1 {
		return 1
	}
	if percent > 100 {
		return 100
	}
	return percent
}

// phaseDetailFor 给阶段配一句**可直接展示**的短文案（[03 §2.1]）。
//
// 这是 phase_detail 的唯一来源：文案在这里写死，引擎与本包的其他部分都不生成它，
// 因此不可能夹带路径、URL 或秘密（store 层还会再机械校验一次）。
func phaseDetailFor(phase string) string {
	switch phase {
	case media.PhaseMerging:
		return "正在合并音视频"
	case media.PhaseValidating:
		return "正在校验"
	default:
		return "正在下载"
	}
}

// TranslateEngineError 把引擎的带码错误翻译成本包的 *DownloadError。
//
// 引擎的错误码就是 [05 §7] 的码，两者**不做映射表**——多一张表就多一处漂移源。
// 消息取引擎码表的中文文案（[05 §7.4]：可安全展示，不含路径与 URL）。
//
// 导出给装配层的适配器复用（`internal/app` 的 `planRunner`）：站点声明的
// `errors` 必须原样透传成不可重试的码，另写一份映射很容易把它降级成
// `download_failed`（那会变成"值得自动重试"，正合 [05 §4.2] 追加条款的反面）。
func TranslateEngineError(err error) error {
	var coded *media.Error
	if errors.As(err, &coded) {
		return &DownloadError{
			Code:    string(coded.Code),
			Message: coded.Code.Message(),
			Cause:   err,
		}
	}
	// 站点适配器声明翻译出来的错误（[14 §5] 的 `errors`）：码与文案都是声明里
	// 的原文，本层只透传。它不在本包的 retryableCodes 表里 → 判为不可重试，
	// 正合 [05 §4.2] 的追加条款（声明的存在就是为了告诉用户需要人工处理）。
	var site *media.SiteError
	if errors.As(err, &site) {
		return &DownloadError{
			Code:    string(site.Code),
			Message: site.Message,
			Cause:   err,
		}
	}
	// 不带码的错误（目录参数非法、装配问题）原样上抛：本包的分类逻辑会把它
	// 归为可重试的 download_failed，绝不复用它的文案展示给用户（[12 §3.3] 的 E2）。
	return err
}

// translateEngineError 是包内短形式，保留给既有测试与调用点。
func translateEngineError(err error) error {
	return TranslateEngineError(err)
}
