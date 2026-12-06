package downloader

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"mgd/internal/client"
)

// Downloader 负责将歌曲从平台直链下载到本地。
type Downloader struct {
	httpClient  *http.Client
	concurrency int
	fileName    string // 文件名模板，支持 {artist} - {title} 等占位符
	// trackPrefix 为 true 时，文件名自动加上音轨号前缀（"01 - "）。
	trackPrefix bool
}

// SetTrackPrefix 设置是否在文件名上加音轨号前缀。
//
// 音轨号取自每首歌自己的 Song.TrackNo（而不是共享的可变状态），
// 这样批量下载时每首歌的前缀才不会串。
func (d *Downloader) SetTrackPrefix(enabled bool) {
	d.trackPrefix = enabled
}

// New 创建 Downloader。
func New(timeout time.Duration, concurrency int, fileName string) *Downloader {
	if timeout <= 0 {
		timeout = client.DefaultTimeout
	}
	if concurrency <= 0 {
		concurrency = 3
	}
	return &Downloader{
		httpClient:  &http.Client{Timeout: timeout, CheckRedirect: preserveReferer},
		concurrency: concurrency,
		fileName:    fileName,
	}
}

// preserveReferer 在跟随重定向时保留原始 Referer。
//
// Go 默认会把重定向请求的 Referer 改成「上一跳的 URL」，
// 但汽水音乐的音频走抖音 CDN，重定向后的域名不是 www.qishui.com，
// CDN 会因此返回 403。所以这里显式保留原 Referer。
func preserveReferer(req *http.Request, via []*http.Request) error {
	if len(via) > 0 {
		if ref := via[0].Header.Get("Referer"); ref != "" {
			req.Header.Set("Referer", ref)
		}
	}
	return nil
}

// Download 下载单首歌曲到 saveDir，返回保存路径。
//
// 会将歌曲元数据写入标签（标题、艺术家、专辑、封面、歌词、音轨号等）。
// 音频数据边下边写（流式），不把整个文件读进内存。
//
// 网络闪断时最多重试 3 次，且重试走 HTTP Range 续传（保留 .part 只补剩余字节）。
func (d *Downloader) Download(song client.Song, saveDir string) (string, error) {
	if song.URL == "" {
		return "", fmt.Errorf("%s: 歌曲 %s 没有下载链接，请先调用 GetSongURL", song.Platform, song.Title)
	}
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		return "", err
	}

	ext := extensionFor(song.URL)
	filename := d.buildFilename(song) + ext
	savePath := filepath.Join(saveDir, filename)
	tmpPath := savePath + ".part"

	// --- 1) 下载音频数据（带重试 + Range 续传） ---
	written, err := d.downloadAudioWithRetry(song.URL, tmpPath, refererFor(song))
	if err != nil {
		return "", err
	}
	if written == 0 {
		return "", fmt.Errorf("下载内容为空")
	}

	// --- 2) 封面 ---
	coverData, coverMime := song.CoverData, song.CoverMime
	if coverData == nil && song.CoverURL != "" {
		coverData, coverMime, err = d.fetchCover(song.CoverURL)
		if err != nil {
			// 封面下载失败不阻塞下载，只打印警告
			fmt.Printf("⚠️  获取封面失败: %v\n", err)
		}
	}

	// --- 3) 写入标签 ---
	tag := buildTag(song, coverData, coverMime)
	if err := applyTagToFile(tmpPath, ext, tag); err != nil {
		os.Remove(tmpPath)
		cleanResumeNote(tmpPath)
		return "", fmt.Errorf("写入标签: %w", err)
	}

	// --- 4) 原子改名，避免半成品留在目标目录 ---
	if err := os.Rename(tmpPath, savePath); err != nil {
		os.Remove(tmpPath)
		cleanResumeNote(tmpPath)
		return "", err
	}
	cleanResumeNote(tmpPath)

	// --- 5) .lrc 边车文件（逐字歌词），用最终文件名 ---
	// 只有 Song.SaveLRCFile 为真时才写；默认 false = 歌词只进标签。
	if song.KRC != "" && song.SaveLRCFile {
		lrcPath := strings.TrimSuffix(savePath, ext) + ".lrc"
		if werr := os.WriteFile(lrcPath, []byte(song.KRC), 0o644); werr != nil {
			fmt.Printf("⚠️  写入 .lrc 失败: %v\n", werr)
		}
	}

	return savePath, nil
}

// StreamDownloadToPath 把 URL 流式下载到 destPath（临时文件 + 原子改名 + 重试）。
//
// 与音频 Download 不同：
//   - 不加 ID3/标签（MV 是视频，不需要标签）
//   - 支持指数退避重试（最多 3 次，处理网络闪断）
//   - 校验 Content-Length（如果服务端声明了，且实际写入不匹配则报错）
//   - 全程流式写入，不把整个文件读进内存
//
// 返回实际写入的字节数。
func (d *Downloader) StreamDownloadToPath(url, destPath string) (int64, error) {
	if url == "" {
		return 0, fmt.Errorf("URL 为空")
	}
	if destPath == "" {
		return 0, fmt.Errorf("目标路径为空")
	}

	tmpPath := destPath + ".part"
	const maxRetries = 3
	var lastErr error
	var havePart bool

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<uint(attempt-1)) * 2 * time.Second // 2s, 4s, 8s
			// 续传成功过的话提示已下载的体量，让用户知道不是从零开始
			if havePart {
				fmt.Printf("  重试 %d/%d（等待 %s，从 %d 字节续传）...\n", attempt, maxRetries, backoff, existingPartSize(tmpPath))
			} else {
				fmt.Printf("  重试 %d/%d（等待 %s）...\n", attempt, maxRetries, backoff)
			}
			time.Sleep(backoff)
		}

		var written int64
		var attemptErr error
		if attempt == 0 {
			written, attemptErr = d.streamOnce(url, tmpPath)
		} else {
			// 重试走续传：.part 保留上次的字节，只补剩余部分
			written, attemptErr = d.streamOnceResume(url, tmpPath)
			havePart = havePart || existingPartSize(tmpPath) > 0
		}
		if attemptErr == nil {
			// 成功：原子改名
			if err := os.Rename(tmpPath, destPath); err != nil {
				os.Remove(tmpPath)
				return 0, fmt.Errorf("重命名文件: %w", err)
			}
			cleanResumeNote(tmpPath)
			return written, nil
		}
		lastErr = attemptErr
		if isNetworkErr(attemptErr) && attempt < maxRetries {
			// 保留 .part 供下次续传（这正是续传存在的意义）
			continue
		}
		os.Remove(tmpPath)
		cleanResumeNote(tmpPath)
		return 0, attemptErr
	}
	os.Remove(tmpPath)
	cleanResumeNote(tmpPath)
	return 0, fmt.Errorf("重试 %d 次后仍失败: %w", maxRetries, lastErr)
}

// streamOnce 单次流式下载。成功时调用方负责 Rename；失败时 tmpPath 会被清理。
// streamOnce 下载一次（不带 Range）。供 StreamDownloadToPath 首次尝试用。
//
// 与 streamOnceResume 的区别：这里始终覆盖写 .part，不读旧文件大小。
// 续传逻辑放在 streamOnceResume，由调用方在重试时选择。
func (d *Downloader) streamOnce(url, tmpPath string) (int64, error) {
	tmp, err := os.Create(tmpPath)
	if err != nil {
		return 0, fmt.Errorf("创建临时文件: %w", err)
	}

	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		tmp.Close()
		return 0, err
	}
	req.Header.Set("User-Agent", client.DefaultUA)

	resp, err := d.httpClient.Do(req)
	if err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return 0, fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		tmp.Close()
		os.Remove(tmpPath)
		return 0, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(body))
	}

	// 校验 Content-Length
	var contentLength int64
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		if v, err := strconv.ParseInt(cl, 10, 64); err == nil {
			contentLength = v
		}
	}

	written, err := io.Copy(tmp, resp.Body)
	if err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return 0, fmt.Errorf("写入数据: %w", err)
	}
	if written == 0 {
		tmp.Close()
		os.Remove(tmpPath)
		return 0, fmt.Errorf("下载内容为空")
	}
	if contentLength > 0 && written != contentLength {
		// 内容不完整：清理并报错
		tmp.Close()
		os.Remove(tmpPath)
		return 0, fmt.Errorf("内容不完整（期望 %d 字节，实际 %d 字节）", contentLength, written)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return 0, fmt.Errorf("关闭文件: %w", err)
	}
	return written, nil
}

// streamOnceResume 下载一次，优先尝试从 tmpPath 已存在的字节后续传。
//
// 先按本地 .part 大小发 Range 请求；服务端不支持时回退到 streamOnce 的
// 整段下载。返回的字节数是「本次完整落盘的字节数」（续传时含已存在的部分）。
func (d *Downloader) streamOnceResume(url, tmpPath string) (int64, error) {
	offset := existingPartSize(tmpPath)
	if offset <= 0 {
		// 没有可续传的字节（或上次 URL 变了），走普通路径
		return d.streamOnce(url, tmpPath)
	}

	ok, total, rerr := d.tryResume(url, tmpPath, offset, "", client.DefaultUA)
	if rerr == errUnsupportedRange {
		// 服务端不吃 Range：放弃续传，整段重下
		return d.streamOnce(url, tmpPath)
	}
	if !ok {
		return total, rerr
	}

	// 续传成功：补一次完整性校验（Content-Range 给了总大小才校验）。
	if total <= 0 {
		os.Remove(tmpPath)
		return 0, fmt.Errorf("下载内容为空")
	}
	return total, nil
}

// isNetworkErr 判断是否为可重试的网络错误。
func isNetworkErr(err error) bool {
	if err == nil {
		return false
	}
	// 常见网络错误关键词
	errStr := strings.ToLower(err.Error())
	for _, kw := range []string{"connection reset", "timeout", "eof", "dns", "connection refused", "temporary", "unexpected eof", "broken pipe", "connection closed"} {
		if strings.Contains(errStr, kw) {
			return true
		}
	}
	return false
}

// fetchCover 下载封面图片。
func (d *Downloader) fetchCover(coverURL string) ([]byte, string, error) {
	req, err := http.NewRequest(http.MethodGet, coverURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", client.DefaultUA)

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("status %d", resp.StatusCode)
	}

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", err
	}

	// 从 Content-Type 推断 MIME 类型；未声明或为 octet-stream 时用字节嗅探回退
	mime := resp.Header.Get("Content-Type")
	if idx := strings.Index(mime, ";"); idx >= 0 {
		mime = strings.TrimSpace(mime[:idx])
	}
	if mime == "" || mime == "application/octet-stream" {
		if sniffed := http.DetectContentType(data); sniffed != "application/octet-stream" {
			mime = sniffed
		} else if strings.HasSuffix(strings.ToLower(coverURL), ".png") || isPNG(data) {
			mime = "image/png"
		} else {
			mime = "image/jpeg"
		}
	}
	return data, mime, nil
}

// isPNG 检查 PNG 魔数。
func isPNG(data []byte) bool {
	return len(data) > 8 && data[0] == 0x89 && data[1] == 'P' && data[2] == 'N' && data[3] == 'G'
}

// BatchDownload 并发下载多首歌曲，返回每首的保存路径或错误。
func (d *Downloader) BatchDownload(songs []client.Song, saveDir string) map[string]string {
	results := make(map[string]string)
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, d.concurrency)

	for _, song := range songs {
		wg.Add(1)
		go func(s client.Song) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			path, err := d.Download(s, saveDir)
			mu.Lock()
			if err != nil {
				results[s.ID] = "ERROR: " + err.Error()
			} else {
				results[s.ID] = path
			}
			mu.Unlock()
		}(song)
	}
	wg.Wait()
	return results
}

// buildFilename 根据模板构建文件名。
// 支持占位符：{artist}、{title}、{album}、{platform}
func (d *Downloader) buildFilename(song client.Song) string {
	name := d.fileName
	if name == "" {
		name = "{artist} - {title}"
	}
	if d.trackPrefix && song.TrackNo > 0 {
		name = fmt.Sprintf("%02d - ", song.TrackNo) + name
	}
	replacer := strings.NewReplacer(
		"{artist}", song.Artist,
		"{title}", song.Title,
		"{album}", song.Album,
		"{platform}", song.Platform,
	)
	name = replacer.Replace(name)
	// 清理非法字符
	cleanReplacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_",
		"\"", "_", "<", "_", ">", "_", "|", "_",
	)
	return cleanReplacer.Replace(name)
}
