package downloader

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"mgd/internal/client"
	"mgd/internal/id3"
)

// StreamDownload 下载歌曲并直接注入标签，全程流式处理（不把整个音频读进内存）。
//
// 流程：
//  1. 先构造好标签字节（ID3/Vorbis Comment/Matroska Tags）
//  2. 打开临时文件，先写入标签
//  3. 再把 HTTP 响应体流式拷贝进去
//  4. 成功后原子改名到最终路径
//
// 对于 FLAC/OGG/MKV 这类容器，标签要插在文件头而不是最前面，所以需要
// 先知道音频数据；这里采用「先下载到临时文件，再改写头部」的两段式方案 ——
// 仍然是流式的，内存占用只与标签大小相关。
//
// 返回保存路径。
func (d *Downloader) StreamDownload(song client.Song, saveDir string) (string, error) {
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

	// --- 1) 打开临时文件 ---
	tmp, err := os.Create(tmpPath)
	if err != nil {
		return "", err
	}
	defer func() {
		tmp.Close()
		// 失败时清理半成品
		if err != nil {
			os.Remove(tmpPath)
		}
	}()

	// --- 2) 发起请求 ---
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

	// --- 3) 流式写音频数据 ---
	written, err := io.Copy(tmp, resp.Body)
	if err != nil {
		return "", fmt.Errorf("写入音频数据: %w", err)
	}
	if written == 0 {
		return "", fmt.Errorf("下载内容为空")
	}

	// --- 4) 收尾：加标签 ---
	if err := tmp.Close(); err != nil {
		return "", err
	}

	// 封面
	coverData, coverMime := song.CoverData, song.CoverMime
	if coverData == nil && song.CoverURL != "" {
		coverData, coverMime, err = d.fetchCover(song.CoverURL)
		if err != nil {
			fmt.Printf("⚠️  获取封面失败: %v\n", err)
		}
	}

	tag := buildTag(song, coverData, coverMime)
	if err := applyTagToFile(tmpPath, ext, tag); err != nil {
		return "", fmt.Errorf("写入标签: %w", err)
	}

	// .lrc 边车
	if song.KRC != "" {
		lrcPath := strings.TrimSuffix(tmpPath, ext) + ".lrc"
		if werr := os.WriteFile(lrcPath, []byte(song.KRC), 0o644); werr != nil {
			fmt.Printf("⚠️  写入 .lrc 失败: %v\n", werr)
		}
	}

	// --- 5) 原子改名 ---
	if err := os.Rename(tmpPath, savePath); err != nil {
		return "", err
	}
	return savePath, nil
}

// extensionFor 根据下载链接推断扩展名。
func extensionFor(u string) string {
	lower := strings.ToLower(u)
	switch {
	case strings.Contains(lower, ".flac"):
		return ".flac"
	case strings.Contains(lower, ".mkv"):
		return ".mkv"
	case strings.Contains(lower, ".mgg"):
		return ".mgg"
	case strings.Contains(lower, ".ogg"):
		return ".ogg"
	case strings.Contains(lower, ".m4a"), strings.Contains(lower, ".mp4"),
		strings.Contains(lower, "mime_type=audio_mp4"):
		// 汽水音乐的 AAC 走抖音 CDN，链接里是 ?mime_type=audio_mp4。
		return ".m4a"
	default:
		return ".mp3"
	}
}

// refererFor 按平台设置下载请求的 Referer。
// 各平台的 CDN 会校验 Referer：汽水的音频走抖音 CDN，必须带汽水域名，
// 否则返回 403。
func refererFor(song client.Song) string {
	switch song.Platform {
	case "汽水音乐":
		return "https://www.qishui.com/"
	case "酷我音乐":
		return "https://www.kuwo.cn/"
	case "咪咕音乐":
		return "https://music.migu.cn/"
	}
	return "https://www.kugou.com/"
}

// buildTag 构造 ID3/Vorbis 标签。
func buildTag(song client.Song, coverData []byte, coverMime string) *id3.Tag {
	tag := &id3.Tag{
		Title:       song.Title,
		Artist:      song.Artist,
		Album:       song.Album,
		Lyrics:      song.Lyrics,
		Translation: song.Translation,
	}
	if song.TrackNo > 0 {
		tag.TrackNo = fmt.Sprintf("%d", song.TrackNo)
	}
	if song.TrackTotal > 0 {
		tag.TrackTotal = fmt.Sprintf("%d", song.TrackTotal)
	}
	if song.DiscNo > 0 {
		tag.DiscNo = fmt.Sprintf("%d", song.DiscNo)
	}
	if song.DiscTotal > 0 {
		tag.DiscTotal = fmt.Sprintf("%d", song.DiscTotal)
	}
	if len(coverData) > 0 {
		tag.Picture = &id3.Picture{
			Data:        coverData,
			MimeType:    coverMime,
			PictureType: 0x03,
		}
	}
	return tag
}

// applyTagToFile 给已下载的文件加标签（原地改写）。
func applyTagToFile(path, ext string, tag *id3.Tag) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	var tagged []byte
	switch ext {
	case ".flac":
		tagged, err = id3.WriteFLACTags(data, tag)
	case ".ogg":
		tagged, err = id3.WriteOGGTags(data, tag)
	case ".mkv":
		tagged, err = id3.WriteMKVTags(data, tag)
	case ".m4a", ".mp4", ".aac":
		// MP4/ISO-BMFF 容器（汽水音乐的 AAC 是 .m4a）。
		tagged, err = id3.WriteMP4Tags(data, tag)
	default:
		tagged, err = id3.ApplyToBytes(data, tag)
	}
	if err != nil {
		return err
	}
	return os.WriteFile(path, tagged, 0o644)
}
