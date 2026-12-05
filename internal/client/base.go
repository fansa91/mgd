package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

// Service 定义音乐平台客户端的统一接口。
// 三个平台（QQ音乐、网易云音乐、酷狗音乐）均需实现此接口。
// 每个平台对应一个独立部署的 Web API 服务，Go 程序作为 HTTP 客户端调用。
type Service interface {
	Name() string
	Search(keyword string) ([]Song, error)
	GetSongURL(songID string) (string, error)
	GetSongInfo(songID string) (*Song, error)
}

// Song 表示一首歌曲的元数据。
type Song struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Artist    string    `json:"artist"`
	Album     string    `json:"album"`
	Platform  string    `json:"platform"`
	Duration  int       `json:"duration"`      // 秒
	URL       string    `json:"url,omitempty"` // 下载链接，GetSongURL 后填充
	CoverURL  string    `json:"cover_url,omitempty"`
	LyricURL  string    `json:"lyric_url,omitempty"`
	FetchedAt time.Time `json:"fetched_at,omitempty"`
	// Cover 是歌曲封面图片数据（可选，用于写入 ID3 标签）
	CoverData []byte `json:"-"`
	CoverMime string `json:"-"` // 例如 "image/jpeg" 或 "image/png"

	// Lyrics 是同步歌词文本（写入 USLT / LYRICS）。
	Lyrics string `json:"lyrics,omitempty"`
	// Translation 是翻译歌词文本（单独一条 USLT / TRANSLATION）。
	Translation string `json:"translation,omitempty"`
	// KRC 是逐字歌词原文（可选保存为 .lrc 边车文件）。
	KRC string `json:"krc,omitempty"`
	// SaveLRCFile 控制是否额外写出 .lrc 边车文件。
	// 为 true 时下载器会写同名 .lrc（逐字格式）；false 时歌词只进标签。
	SaveLRCFile bool `json:"save_lrc_file,omitempty"`
	// TrackNo 是音轨序号（1 起）。
	TrackNo int `json:"track_no,omitempty"`
	// TrackTotal 是专辑总音轨数。
	TrackTotal int `json:"track_total,omitempty"`
	// DiscNo 是碟片号（1 起）。
	DiscNo int `json:"disc_no,omitempty"`
	// DiscTotal 是总碟片数。
	DiscTotal int `json:"disc_total,omitempty"`
	// AlbumAudioID 是曲目在专辑中的 id（取高音质时需要）。
	AlbumAudioID string `json:"album_audio_id,omitempty"`
}

// SearchResult 表示多平台搜索的汇总结果。
type SearchResult struct {
	Platform string `json:"platform"`
	Songs    []Song `json:"songs"`
	Err      error  `json:"-"`
}

// DownloadTask 表示一个下载任务。
type DownloadTask struct {
	Song     Song          `json:"song"`
	SavePath string        `json:"save_path"`
	Timeout  time.Duration `json:"-"`
}

// Option 用于配置客户端行为。
type Option struct {
	BaseURL   string        `json:"base_url"`
	Timeout   time.Duration `json:"timeout"`
	ProxyURL  string        `json:"proxy_url,omitempty"`
	Cookie    string        `json:"cookie,omitempty"` // 某些平台需登录 Cookie
	UserAgent string        `json:"user_agent,omitempty"`
	IsLite    bool          `json:"is_lite,omitempty"` // 酷狗概念版
}

var (
	DefaultTimeout = 15 * time.Second
	DefaultUA      = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36"
)

func nowUTC() time.Time { return time.Now().UTC() }

// doJSON 发送 GET 请求并将 JSON 响应解码进 v。
func doJSON(hc *http.Client, method, u string, v interface{}, headers map[string]string) error {
	req, err := http.NewRequest(method, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", DefaultUA)
	for k, val := range headers {
		req.Header.Set(k, val)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("%s status %d: %s", u, resp.StatusCode, string(body))
	}
	return decodeJSON(resp.Body, v)
}

// decodeJSON 解码 JSON，允许子包复用。
func decodeJSON(r io.Reader, v interface{}) error {
	return json.NewDecoder(r).Decode(v)
}

// buildURL 在 baseURL 后拼接查询参数。
func buildURL(base string, params map[string]string) string {
	u := base
	first := true
	for k, v := range params {
		if first {
			u += "?"
			first = false
		} else {
			u += "&"
		}
		u += k + "=" + url.QueryEscape(v)
	}
	return u
}
