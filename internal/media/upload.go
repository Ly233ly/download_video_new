package media

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

// 浏览器中转（P6）的字节上限（[03 §4.6]）。
//
// 三个数字**只在这里定义一次**：Service 的会话管理拿它们做准入，
// API 层的请求体限制也引用这里（[04 §2.5] 的"单次分片"是唯一不受
// 256 KB 常规上限约束的端点，见 [UploadChunkLimit]）。
const (
	// UploadChunkLimit 是单次分片请求体的上限（[03 §4.6] 的 1 MB）。
	//
	// 它也是**唯一**合法的"一次写入"粒度：桌面端不得把分片以上的数据
	// 整体驻留内存（[04 §2.5] 的 S6）。
	UploadChunkLimit int64 = 1 << 20

	// UploadTrackLimit 是单条轨道的合计上限（[03 §4.6] 的 2.0 GiB）。
	UploadTrackLimit int64 = 2 << 30

	// UploadPlanLimit 是单个计划的合计上限（[03 §4.6] 的 8.0 GiB）。
	UploadPlanLimit int64 = 8 << 30
)

// uploadSingleTrackStaging 是单轨中转的临时文件名（[05 §11] 明确指定的 `main.bin`）。
const uploadSingleTrackStaging = "main.bin"

// UploadTrackPath 返回一条轨道在 P6 会话里的落盘位置。
//
// 命名规则**只有这一处**：Service 的会话管理按它写、本包的
// [Downloader.executeUploaded] 按它读。单轨用 `main.bin`（[05 §11]），
// 多条轨按轨道名 `<video|audio|subtitle>.bin` 区分——轨道名是 [05 §2] 的稳定标识，
// 不是用户输入，因此可以直接拼进文件名。
func UploadTrackPath(tempDir, planID, track string) string {
	name := strings.TrimSpace(track)
	// 单轨（含调用方没给轨道名的情况）用 [05 §11] 指定的 main.bin；
	// 多轨按轨道名区分。
	if name == "" || name == "main" {
		return filepath.Join(tempDir, planID, uploadSingleTrackStaging)
	}
	return filepath.Join(tempDir, planID, name+".bin")
}

// executeUploaded 是 [05 §4.4] 的 P6：扩展把字节分片中转进来之后，
// 本包只做**合并（与 P3 共用）、FFprobe 校验与原子交付**——一步都不出站。
//
// 为什么与 P3 这么像却不复用 [Downloader.executeTracks]：P3 的第一步是
// "每条轨去下载"，而 P6 的字节已经在盘上；硬塞进 P3 只会让那条路径多一个
// "跳过下载"的分支。两者真正共享的是合并与校验，那两段本来就已经是独立函数。
func (d *Downloader) executeUploaded(
	ctx context.Context, req Request, dirs workDirs, onProgress func(Progress),
) (Result, error) {
	if len(req.Tracks) == 0 {
		return Result{}, d.fail(req, CodeDownloadFailed, errors.New("浏览器中转没有声明任何轨道"))
	}

	// 先把所有轨道的落盘文件检查完再动手：缺文件或长度不符都是"上传没到齐"，
	// 那时既不合并、也不碰交付目录（[05 §4.4] 的"轨道到齐才 merging"）。
	paths := make([]string, len(req.Tracks))
	var uploaded int64
	for index, track := range req.Tracks {
		path := strings.TrimSpace(track.LocalPath)
		if path == "" {
			return Result{}, d.fail(req, CodeDownloadFailed, errors.New("浏览器中转缺少落盘路径"))
		}
		size, err := fileSizeOf(path)
		if err != nil {
			return Result{}, d.fail(req, CodeDownloadFailed, errors.New("浏览器中转的轨道文件不可用"))
		}
		// 声明了字节数就**必须**一致：上传的完整性由 Service 在 finish 时校验过，
		// 这里再验一次是因为磁盘上的文件才是本包要交付的那个事实。
		if track.TotalBytes > 0 && size != track.TotalBytes {
			return Result{}, d.fail(req, CodeDownloadFailed,
				fmt.Errorf("轨道长度与声明不符：%d ≠ %d", size, track.TotalBytes))
		}
		paths[index] = path
		uploaded += size
	}

	// 字幕轨旁挂交付、**不并入合并**（[05 §4.3]）——与 P3 走同一条路
	// （见 [splitSubtitleTracks]）。全是字幕轨的计划保持既有行为：那种计划没有
	// 可交付的主媒体，改判只会让旧数据换一种失败方式。
	mediaTracks, mediaPaths, subtitleTracks, subtitlePaths := splitSubtitleTracks(req.Tracks, paths)
	if len(mediaTracks) == 0 {
		mediaTracks, mediaPaths = req.Tracks, paths
		subtitleTracks, subtitlePaths = nil, nil
	}

	// 单轨没有合并步骤。它可能是"用户只选了一条完整媒体"，但计划容器仍按
	// [05 §6] 的同一套判据校验——P6 不因为字节来源不同就放宽交付门槛。
	if len(mediaPaths) == 1 {
		dirs.staging = mediaPaths[0]
		reportPhase(onProgress, PhaseMerging, uploaded, req.TotalBytes)
		probe, err := d.validate(ctx, req, dirs, onProgress)
		if err != nil {
			return Result{}, err
		}
		delivered, err := deliverFile(req.OutputDir, req.OutputName, dirs.staging, probe.Size)
		if err != nil {
			// 与 P1 一致：交付失败保留临时文件，字节已校验通过。
			return Result{}, err
		}
		result := Result{FinalPath: delivered.Path, Bytes: delivered.Bytes, Probe: probe}
		d.attachSubtitles(req, dirs, &result)
		d.attachTrackSubtitles(req, subtitleTracks, subtitlePaths, &result)
		return result, nil
	}

	// 多轨：合并 → 校验 → 交付，与 P3 完全同一条路径（[05 §4.4]）。
	merged := dirs
	merged.staging = mergedStagingPath(dirs.planDir, req.Container)

	// 合并本身就是 [05 §2.1] 的 merging 阶段。
	reportPhase(onProgress, PhaseMerging, uploaded, req.TotalBytes)

	// `-map` 的序号必须与 `-i` 的输入一一对应，所以连请求一起过滤。
	mergeReq := req
	mergeReq.Tracks = mediaTracks
	if err := d.mergeTracks(ctx, mergeReq, mediaPaths, merged.staging); err != nil {
		return Result{}, err
	}

	probe, err := d.validate(ctx, req, merged, onProgress)
	if err != nil {
		return Result{}, err
	}

	delivered, err := deliverFile(req.OutputDir, req.OutputName, merged.staging, probe.Size)
	if err != nil {
		return Result{}, err
	}

	result := Result{FinalPath: delivered.Path, Bytes: delivered.Bytes, Probe: probe}
	d.attachSubtitles(req, dirs, &result)
	d.attachTrackSubtitles(req, subtitleTracks, subtitlePaths, &result)
	return result, nil
}
