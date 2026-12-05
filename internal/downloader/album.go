package downloader

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"mgd/internal/client"
)

// AlbumDownloader 负责整张专辑的顺序下载。
//
// 用队列（串行 + 间隔）而不是并发，是为了避免触发酷狗的频率限制：
// 取链接、下载音频、下载封面、下载歌词都要访问服务端，并发打满时
// 会被限流甚至临时封禁。
type AlbumDownloader struct {
	dl *Downloader
	// Interval 是两首歌之间的等待时间。
	Interval time.Duration
	// OnProgress 每完成一首回调一次（序号、总数、路径或错误）。
	OnProgress func(index, total int, path string, err error)
}

// NewAlbumDownloader 创建专辑下载器。
func NewAlbumDownloader(dl *Downloader, interval time.Duration) *AlbumDownloader {
	if interval <= 0 {
		interval = 2 * time.Second
	}
	return &AlbumDownloader{dl: dl, Interval: interval}
}

// AlbumItem 描述专辑里待下载的一首歌曲。
type AlbumItem struct {
	client.Song
}

// DownloadAlbum 按队列顺序下载整张专辑。
//
// songs 必须已按音轨号排序。返回成功数与失败列表。
func (a *AlbumDownloader) DownloadAlbum(songs []client.Song, saveDir string) (int, []error, error) {
	if len(songs) == 0 {
		return 0, nil, fmt.Errorf("专辑没有歌曲")
	}
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		return 0, nil, err
	}

	total := len(songs)
	success := 0
	var failures []error

	for i, song := range songs {
		if i > 0 {
			// 队列节流：两首歌之间留间隔，避免触发服务端限流。
			time.Sleep(a.Interval)
		}

		path, err := a.dl.Download(song, saveDir)
		if err != nil {
			failures = append(failures, fmt.Errorf("%d) %s - %s: %w",
				i+1, song.Artist, song.Title, err))
			fmt.Printf("❌ [%d/%d] %s - %s: %v\n", i+1, total, song.Artist, song.Title, err)
		} else {
			success++
			fmt.Printf("✅ [%d/%d] %s\n", i+1, total, path)
		}

		if a.OnProgress != nil {
			a.OnProgress(i+1, total, path, err)
		}
	}

	return success, failures, nil
}

// DownloadAlbumConcurrent 保留并发下载能力（供确认不受限流影响时使用）。
//
// 默认不推荐 —— 酷狗对同一设备的并发取链接会限流。
func (a *AlbumDownloader) DownloadAlbumConcurrent(songs []client.Song, saveDir string, concurrency int) (int, []error, error) {
	if concurrency <= 1 {
		return a.DownloadAlbum(songs, saveDir)
	}
	if err := os.MkdirAll(saveDir, 0o755); err != nil {
		return 0, nil, err
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, concurrency)
	success := 0
	var failures []error
	total := len(songs)
	done := 0

	for _, song := range songs {
		wg.Add(1)
		go func(s client.Song) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			path, err := a.dl.Download(s, saveDir)
			mu.Lock()
			defer mu.Unlock()
			done++
			if err != nil {
				failures = append(failures, fmt.Errorf("%s - %s: %w", s.Artist, s.Title, err))
				fmt.Printf("❌ [%d/%d] %s - %s: %v\n", done, total, s.Artist, s.Title, err)
			} else {
				success++
				fmt.Printf("✅ [%d/%d] %s\n", done, total, path)
			}
			if a.OnProgress != nil {
				a.OnProgress(done, total, path, err)
			}
		}(song)
	}
	wg.Wait()
	return success, failures, nil
}

// AlbumDirName 生成专辑目录名（用于把整张专辑放进独立文件夹）。
func AlbumDirName(album, artist string) string {
	name := strings.TrimSpace(album)
	if name == "" {
		name = strings.TrimSpace(artist)
	}
	if name == "" {
		return ""
	}
	cleanReplacer := strings.NewReplacer(
		"/", "_", "\\", "_", ":", "_", "*", "_", "?", "_",
		"\"", "_", "<", "_", ">", "_", "|", "_",
	)
	return cleanReplacer.Replace(name)
}

// TrackFilePrefix 生成带音轨号前缀的文件名，例如 "01 - 歌名.mp3"。
func TrackFilePrefix(trackNo int) string {
	if trackNo <= 0 {
		return ""
	}
	return fmt.Sprintf("%02d - ", trackNo)
}

// EnsureDir 确保目录存在。
func EnsureDir(dir string) error {
	return os.MkdirAll(dir, 0o755)
}

// AbsPath 返回绝对路径（用于展示）。
func AbsPath(p string) string {
	abs, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return abs
}
