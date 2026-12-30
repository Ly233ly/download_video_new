# 桌面媒体工具

仓库当前**没有** FFmpeg 获取脚本（`packaging/` 与 `build/` 下都没有）：`ffmpeg.exe` / `ffprobe.exe` 需按 `FFMPEG-VERSION.json` 记录的来源地址自行下载，解压前校验压缩包 SHA-256、落地后再校验两个 exe 的 SHA-256。

`ffmpeg.exe` 与 `ffprobe.exe` 是生成的本地/发行资产，受根目录 `.gitignore` 的 `*.exe` 规则排除；版本、来源和哈希写入 `FFMPEG-VERSION.json`。构建发行包前必须存在这两个文件，安装器会把整个 `media-tools` 目录复制到安装根目录。

FFmpeg 官方下载页把 gyan.dev 列为 Windows 构建来源；本项目固定使用 8.1.2 essentials build，并在解压前验证发布方提供的 SHA-256。

yt-dlp 与 Deno 只在桌面端把用户选择的画质解析为瞬时音视频地址，实际下载与合并仍由 FFmpeg 完成。当前固定版本为 yt-dlp `2026.12.12` 与 Deno `2.8.1`，版本、来源与 SHA-256 记录在 `YOUTUBE-RESOLVER-VERSION.json`；仓库当前没有获取脚本（`packaging/` 与 `build/` 下都没有 `Fetch-YouTube-Resolver.ps1`）。
