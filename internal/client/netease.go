package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// Netease 基于网易云音乐公开接口的客户端（方案A：无需部署中间层）。
// 已验证可用端点：
//
//	GET /api/search/get?s=关键词&type=1&limit=30&offset=0     搜索（返回 result.songs[]）
//	GET /song/media/outer/url?id=歌曲ID.mp3                   直接下载MP3（返回二进制音频，200）
//
// 默认 User-Agent 需设置为浏览器，否则可能被拒绝。
type Netease struct {
	baseURL string
	http    *http.Client
	cookie  string
}

func NewNetease(opt Option) *Netease {
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &Netease{
		baseURL: strings.TrimRight(opt.BaseURL, "/"),
		http:    &http.Client{Timeout: timeout},
		cookie:  opt.Cookie,
	}
}

func (n *Netease) Name() string { return "网易云音乐" }

// SetProxy 为本客户端挂上代理（空串清除）。网易云对云 IP 有 8821 风控，
// 走代理是常见的规避手段。
func (n *Netease) SetProxy(proxyURL string) {
	if proxyURL == "" {
		n.http.Transport = nil
		return
	}
	if u, err := ParseProxyURL(proxyURL); err == nil && u != nil {
		n.http.Transport = &http.Transport{Proxy: http.ProxyURL(u)}
	}
}

// neteaseSearchResp 对应 /api/search/get 的响应。
type neteaseSearchResp struct {
	Code   int `json:"code"`
	Result struct {
		Songs []struct {
			ID      int    `json:"id"`
			Name    string `json:"name"`
			Artists []struct {
				Name string `json:"name"`
			} `json:"artists"`
			Album struct {
				Name  string `json:"name"`
				PicId int64  `json:"picId"`
			} `json:"album"`
			Duration int `json:"duration"` // 毫秒
			Fee      int `json:"fee"`
		} `json:"songs"`
	} `json:"result"`
}

// neteaseSongResp 对应歌曲详情（兼容字段）。
type neteaseSongResp struct {
	Code int `json:"code"`
	Data []struct {
		ID   string `json:"id"`
		URL  string `json:"url"`
		Br   int    `json:"br"`
		Size int    `json:"size"`
	} `json:"data"`
}

func (n *Netease) Search(keyword string) ([]Song, error) {
	u := buildURL(n.baseURL+"/api/search/get", map[string]string{
		"s":      keyword,
		"type":   "1",
		"limit":  "30",
		"offset": "0",
	})
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", "http://music.163.com/")
	if n.cookie != "" {
		req.Header.Set("Cookie", n.cookie)
	}
	resp, err := n.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("search request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read search body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("search status %d: %s", resp.StatusCode, string(body))
	}
	var parsed neteaseSearchResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parse search json: %w", err)
	}
	if parsed.Code != 200 {
		return nil, fmt.Errorf("search code %d", parsed.Code)
	}
	songs := make([]Song, 0, len(parsed.Result.Songs))
	for _, s := range parsed.Result.Songs {
		artist := ""
		if len(s.Artists) > 0 {
			artist = s.Artists[0].Name
		}
		coverURL := ""
		if s.Album.PicId > 0 {
			coverURL = fmt.Sprintf("http://p1.music.126.net/%d.jpg", s.Album.PicId)
		}
		songs = append(songs, Song{
			ID:        fmt.Sprintf("%d", s.ID),
			Title:     s.Name,
			Artist:    artist,
			Album:     s.Album.Name,
			Platform:  n.Name(),
			Duration:  s.Duration / 1000, // 毫秒转秒
			CoverURL:  coverURL,
			FetchedAt: nowUTC(),
		})
	}
	return songs, nil
}

// GetSongURL 对网易云返回直接可播放的外链媒体URL（已验证返回MP3二进制）。
func (n *Netease) GetSongURL(songID string) (string, error) {
	// 网易云外链媒体URL：直接返回 MP3 音频流，无需额外签名。
	return fmt.Sprintf("%s/song/media/outer/url?id=%s.mp3", n.baseURL, songID), nil
}

func (n *Netease) GetSongInfo(songID string) (*Song, error) {
	url := n.getSongURLForID(songID)
	return &Song{
		ID:        songID,
		Platform:  n.Name(),
		URL:       url,
		FetchedAt: nowUTC(),
	}, nil
}

// getSongURLForID 是 GetSongURL 的别名，用于 GetSongInfo 复用。
func (n *Netease) getSongURLForID(songID string) string {
	return fmt.Sprintf("%s/song/media/outer/url?id=%s.mp3", n.baseURL, songID)
}

var _ Service = (*Netease)(nil)

var _ = fmt.Sprintf

var _ = time.Second

var _ = io.Copy
