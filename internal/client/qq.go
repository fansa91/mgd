package client

import (
	"crypto/sha1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// QQMusic 基于 QQ音乐公开接口的客户端（方案A：无需部署中间层）。
// 搜索端点（已验证）：
//
//	GET https://c.y.qq.com/splcloud/fcgi-bin/smartbox_new.fcg?key=关键词
//
// 获取下载链接端点（需 zzc_sign 签名）：
//
//	POST https://u.y.qq.com/cgi-bin/musics.fcg?_=时间戳&sign=签名
//	body: {"comm":{...},"req_0":{"module":"vkey.GetVkeyServer","method":"CgiGetVkey","param":{...}}}
//	返回 midurlinfo[].purl，完整URL = https://isure.stream.qqmusic.qq.com/ + purl
//
// ⚠️ 即使签名正确，QQ 音乐服务器端可能对匿名请求返回 result 104003（无权限）。
type QQMusic struct {
	baseURL string
	http    *http.Client
	cookie  string
}

func NewQQMusic(opt Option) *QQMusic {
	timeout := opt.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	return &QQMusic{
		baseURL: strings.TrimRight(opt.BaseURL, "/"),
		http:    &http.Client{Timeout: timeout},
		cookie:  opt.Cookie,
	}
}

func (q *QQMusic) Name() string { return "QQ音乐" }

// SetProxy 为本客户端挂上代理（空串清除）。QQ 音乐的新登录域名会被防火墙拦截，
// 走代理是常见规避手段。
func (q *QQMusic) SetProxy(proxyURL string) {
	if proxyURL == "" {
		q.http.Transport = nil
		return
	}
	if u, err := ParseProxyURL(proxyURL); err == nil && u != nil {
		q.http.Transport = &http.Transport{Proxy: http.ProxyURL(u)}
	}
}

// zzc_sign 算法常量（来自 QQMusicApi qqmusic_api/algorithms/sign.py）
var (
	part1Indexes   = []int{23, 14, 6, 36, 16, 7, 19}
	part2Indexes   = []int{16, 1, 32, 12, 19, 27, 8, 5}
	scrambleValues = []byte{89, 39, 179, 150, 218, 82, 58, 252, 177, 52, 186, 123, 120, 64, 242, 133, 143, 161, 121, 179}
)

// zzcSign 计算 QQ 音乐客户端请求的 zzc 签名。
func zzcSign(payload string) string {
	hash := sha1.Sum([]byte(payload))
	hashHex := strings.ToUpper(hex.EncodeToString(hash[:]))

	var part1 strings.Builder
	for _, idx := range part1Indexes {
		part1.WriteByte(hashHex[idx])
	}

	var part2 strings.Builder
	for _, idx := range part2Indexes {
		part2.WriteByte(hashHex[idx])
	}

	part3 := make([]byte, 20)
	for i := 0; i < 20; i++ {
		hexVal, _ := strconv.ParseUint(hashHex[i*2:i*2+2], 16, 8)
		part3[i] = scrambleValues[i] ^ byte(hexVal)
	}

	b64 := base64.StdEncoding.EncodeToString(part3)
	b64 = strings.Map(func(r rune) rune {
		if r == '/' || r == '+' || r == '=' {
			return -1
		}
		return r
	}, b64)

	sign := "zzc" + part1.String() + b64 + part2.String()
	return strings.ToLower(sign)
}

// guid 生成随机 GUID（32位无横线，对应 Python uuid.uuid4().hex）。
func guid() string {
	b := make([]byte, 16)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// qqSearchResp 对应 smartbox_new.fcg 的响应。
type qqSearchResp struct {
	Code int `json:"code"`
	Data struct {
		Song struct {
			ItemList []struct {
				ID     string `json:"id"`
				Mid    string `json:"mid"`
				Name   string `json:"name"`
				Singer string `json:"singer"`
			} `json:"itemlist"`
		} `json:"song"`
	} `json:"data"`
}

// qqVkeyResp 对应 musics.fcg 的响应。
type qqVkeyResp struct {
	Code int `json:"code"`
	Req0 struct {
		Code int `json:"code"`
		Data struct {
			Midurlinfo []struct {
				SongMid string `json:"songmid"`
				Purl    string `json:"purl"`
				Result  int    `json:"result"`
			} `json:"midurlinfo"`
		} `json:"data"`
	} `json:"req_0"`
}

func (q *QQMusic) Search(keyword string) ([]Song, error) {
	u := buildURL(q.baseURL+"/splcloud/fcgi-bin/smartbox_new.fcg", map[string]string{
		"key": keyword,
	})
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", "https://y.qq.com/")
	if q.cookie != "" {
		req.Header.Set("Cookie", q.cookie)
	}
	resp, err := q.http.Do(req)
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
	var parsed qqSearchResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("parse search json: %w", err)
	}
	if parsed.Code != 0 {
		return nil, fmt.Errorf("search code %d", parsed.Code)
	}
	songs := make([]Song, 0, len(parsed.Data.Song.ItemList))
	for _, s := range parsed.Data.Song.ItemList {
		songID := s.Mid
		if songID == "" {
			songID = s.ID
		}
		songs = append(songs, Song{
			ID:        songID,
			Title:     s.Name,
			Artist:    s.Singer,
			Album:     "",
			Platform:  q.Name(),
			Duration:  0,
			FetchedAt: nowUTC(),
		})
	}
	return songs, nil
}

// GetSongURL 获取 QQ 音乐歌曲播放URL（使用 musics.fcg + zzc_sign 签名）。
func (q *QQMusic) GetSongURL(songID string) (string, error) {
	g := guid()
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)

	// 手动构造 JSON，确保键顺序与 Python 一致
	comm := `{"ct":24,"cv":4747474,"platform":"yqq.json","chid":"0","uin":"","g_tk":5381,"g_tk_new_20200303":5381,"format":"json","inCharset":"utf-8","outCharset":"utf-8","notice":0,"need_new_code":1}`
	param := `{"guid":"` + g + `","songmid":["` + songID + `"],"songtype":[0],"uin":"","loginflag":1,"platform":"20"}`
	req0 := `{"module":"vkey.GetVkeyServer","method":"CgiGetVkey","param":` + param + `}`
	payload := `{"comm":` + comm + `,"req_0":` + req0 + `}`

	sign := zzcSign(payload)
	vkeyURL := "https://u.y.qq.com/cgi-bin/musics.fcg?_=" + ts + "&sign=" + sign

	req, err := http.NewRequest(http.MethodPost, vkeyURL, strings.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "QQMusic 20090008(android 15)")
	req.Header.Set("Referer", "https://y.qq.com/")
	req.Header.Set("Content-Type", "application/json")
	if q.cookie != "" {
		req.Header.Set("Cookie", q.cookie)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("vkey request: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("read vkey body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("vkey status %d: %s", resp.StatusCode, string(body))
	}
	var parsed qqVkeyResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("parse vkey json: %w", err)
	}
	if parsed.Code != 0 {
		return "", fmt.Errorf("vkey code %d", parsed.Code)
	}
	if parsed.Req0.Code != 0 {
		return "", fmt.Errorf("vkey req_0 code %d", parsed.Req0.Code)
	}
	for _, item := range parsed.Req0.Data.Midurlinfo {
		if item.SongMid == songID && item.Purl != "" && item.Result == 0 {
			return "https://isure.stream.qqmusic.qq.com/" + item.Purl, nil
		}
	}
	return "", fmt.Errorf("no playable url for song %s (result may be 104003 - need login/VIP)", songID)
}

func (q *QQMusic) GetSongInfo(songID string) (*Song, error) {
	url, err := q.GetSongURL(songID)
	if err != nil {
		return nil, err
	}
	return &Song{
		ID:        songID,
		Platform:  q.Name(),
		URL:       url,
		FetchedAt: nowUTC(),
	}, nil
}

var _ Service = (*QQMusic)(nil)

var _ = fmt.Sprintf

var _ = io.Copy

var _ = json.Unmarshal
