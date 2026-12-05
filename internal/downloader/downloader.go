package downloader

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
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

	// --- 1) 打开临时文件，开始流式下载 ---
	tmp, err := os.Create(tmpPath)
	if err != nil {
		return "", err
	}
	closed := false
	defer func() {
		if !closed {
			tmp.Close()
		}
		if err != nil {
			// 失败时清理半成品
			os.Remove(tmpPath)
		}
	}()

	req, err := http.NewRequest(http.MethodGet, song.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", client.DefaultUA)
	req.Header.Set("Referer", refererFor(song))

	resp, err := d.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("download %s: %w", song.Title, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return "", fmt.Errorf("%s status %d: %s", song.URL, resp.StatusCode, string(body))
	}

	// --- 2) 流式写入音频数据 ---
	written, err := io.Copy(tmp, resp.Body)
	if err != nil {
		return "", fmt.Errorf("写入音频数据: %w", err)
	}
	if written == 0 {
		return "", fmt.Errorf("下载内容为空")
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	closed = true

	// --- 3) 封面 ---
	coverData, coverMime := song.CoverData, song.CoverMime
	if coverData == nil && song.CoverURL != "" {
		coverData, coverMime, err = d.fetchCover(song.CoverURL)
		if err != nil {
			// 封面下载失败不阻塞下载，只打印警告
			fmt.Printf("⚠️  获取封面失败: %v\n", err)
		}
	}

	// --- 4) 写入标签 ---
	tag := buildTag(song, coverData, coverMime)
	if err := applyTagToFile(tmpPath, ext, tag); err != nil {
		return "", fmt.Errorf("写入标签: %w", err)
	}

	// --- 5) 原子改名，避免半成品留在目标目录 ---
	if err := os.Rename(tmpPath, savePath); err != nil {
		return "", err
	}

	// --- 6) .lrc 边车文件（逐字歌词），用最终文件名 ---
	// 只有 Song.SaveLRCFile 为真时才写；默认 false = 歌词只进标签。
	if song.KRC != "" && song.SaveLRCFile {
		lrcPath := strings.TrimSuffix(savePath, ext) + ".lrc"
		if werr := os.WriteFile(lrcPath, []byte(song.KRC), 0o644); werr != nil {
			fmt.Printf("⚠️  写入 .lrc 失败: %v\n", werr)
		}
	}

	return savePath, nil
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

	// 从 Content-Type 或 URL 推断 MIME 类型
	mime := resp.Header.Get("Content-Type")
	if mime == "" || mime == "application/octet-stream" {
		if strings.HasSuffix(strings.ToLower(coverURL), ".png") {
			mime = "image/png"
		} else {
			mime = "image/jpeg"
		}
	}
	// 只保留 MIME 类型，去掉参数
	if idx := strings.Index(mime, ";"); idx >= 0 {
		mime = strings.TrimSpace(mime[:idx])
	}

	return data, mime, nil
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
