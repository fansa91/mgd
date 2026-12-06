package client

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/guohuiyuan/music-lib/kugou"
	"github.com/guohuiyuan/music-lib/kuwo"
	"github.com/guohuiyuan/music-lib/migu"
	"github.com/guohuiyuan/music-lib/model"
	"github.com/guohuiyuan/music-lib/netease"
	"github.com/guohuiyuan/music-lib/qq"
	"github.com/guohuiyuan/music-lib/soda"
)

// MusicLib 是基于 github.com/guohuiyuan/music-lib 的统一客户端。
//
// 为什么用这个库：
//   - 酷我（KuWo）：mobi.kuwo.cn + type=convert_url_with_sign + X-Forwarded-For 伪装国内 IP，
//     云服务器 IP 也能拿到 320k / FLAC 直链（实测 320k 10.8MB、FLAC 55MB 24bit）。
//   - 网易云：接口域名是 interface.music.163.com（不是 music.163.com）+ IP 伪装，
//     绕开云 IP 的 8821 风控。
//   - QQ 音乐：走 xui.ptlogin2.qq.com（新域名）+ 预热登录页拿 pt_login_sig，
//     比旧的 ssl.ptlogin2.qq.com 稳定。
//   - 酷狗：概念版 appid 3116 的二维码登录 + 设备身份持久化。
//
// 该库同时提供二维码登录（CreateQRLogin / CheckQRLogin），本文件统一包成本项目的
// QRCodeInfo / QRCodeStatus 形态，便于 main.go 统一调度。
type MusicLib struct {
	platform string
	cookie   string
	quality  string
	baseURL  string
	mu       sync.Mutex
	// songCache 记录最近一次搜索结果，供 GetSongURL 按 ID 取链接。
	songCache map[string]model.Song
}

// 内置回退客户端的默认接口地址。
const (
	neteaseDefaultBaseURL = "http://music.163.com"
	qqDefaultBaseURL      = "https://c.y.qq.com"
)

// processProxy 是本进程级代理 URL（nil 表示直连）。
//
// 包级函数（kuwoDirectURL / sodaDirectURL / qqVkeyURL / searchSodaFallback）
// 拿不到 *MusicLib 实例，读这个包级变量。SetProcessProxy 会同时写它和
// 环境变量，所以 music-lib 内部的请求也走同一代理。
var processProxy *url.URL

// mlHTTPClient 创建一个给本文件内自建请求用的 http.Client，挂上已配置的代理。
// 用于 kuwoDirectURL / sodaDirectURL / qqVkeyURL 等绕过 music-lib 的手写请求。
func mlHTTPClientFor(_ *MusicLib) *http.Client {
	hc := &http.Client{Timeout: 30 * time.Second}
	if processProxy == nil {
		return hc
	}
	hc.Transport = &http.Transport{Proxy: http.ProxyURL(processProxy)}
	return hc
}

// NewMusicLib 创建一个 music-lib 客户端。
// platform: kugou | kuwo | netease | qq
func NewMusicLib(platform, cookie, quality string) *MusicLib {
	return &MusicLib{
		platform:  platform,
		cookie:    cookie,
		quality:   quality,
		songCache: make(map[string]model.Song),
	}
}

// SetBaseURL 设置内置回退客户端使用的接口地址。
func (m *MusicLib) SetBaseURL(u string) {
	m.mu.Lock()
	m.baseURL = u
	m.mu.Unlock()
}

// Name 返回平台显示名。
func (m *MusicLib) Name() string {
	switch m.platform {
	case "kugou":
		return "酷狗音乐"
	case "kuwo":
		return "酷我音乐"
	case "migu":
		return "咪咕音乐"
	case "soda":
		return "汽水音乐"
	case "netease":
		return "网易云音乐"
	case "qq":
		return "QQ音乐"
	}
	return m.platform
}

// SetQuality 设置音质（用于 GetSongURL）。
func (m *MusicLib) SetQuality(q string) {
	m.mu.Lock()
	m.quality = q
	m.mu.Unlock()
}

// Search 搜索歌曲。
func (m *MusicLib) Search(keyword string) ([]Song, error) {
	var songs []model.Song
	var err error
	switch m.platform {
	case "kugou":
		songs, err = kugou.Search(keyword)
	case "kuwo":
		songs, err = kuwo.Search(keyword)
	case "migu":
		// 咪咕：music-lib 直接可用，免登录即可拿 128k/320k/FLAC。
		songs, err = migu.Search(keyword)
	case "soda":
		// 汽水：music-lib 的 /luna/search/track 在本环境返回空 body，
		// 改用 /luna/search/all（响应结构相同）。
		songs, err = searchSodaFallback(keyword, m.cookie)
	case "netease":
		// music-lib 的 eapi 搜索（/api/local/forward）在部分网络下返回 502，
		// 退回内置客户端的 /api/search/get（已验证稳定）。
		songs, err = searchNeteaseFallback(keyword, m.cookie)
	case "qq":
		// 同理：退回内置客户端的 smartbox 搜索。
		songs, err = searchQQFallback(keyword, m.cookie)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Song, 0, len(songs))
	m.mu.Lock()
	for _, s := range songs {
		m.songCache[s.ID] = s
		out = append(out, mlSongToSong(s, m.platform))
	}
	m.mu.Unlock()
	return out, nil
}

// GetSongURL 获取下载链接。
func (m *MusicLib) GetSongURL(songID string) (string, error) {
	m.mu.Lock()
	cached, hasCached := m.songCache[songID]
	q := m.quality
	m.mu.Unlock()

	var s *model.Song
	if hasCached {
		song := cached
		s = &song
	} else {
		// 缓存未命中（直接按 ID 调用）：构造一个最小 Song 交给底层。
		s = &model.Song{ID: songID, Source: m.platform}
	}
	if q == "" {
		q = "standard"
	}
	switch m.platform {
	case "kugou":
		return kugou.New(m.cookie).GetDownloadURLWithQuality(s, mlKugouQuality(q))
	case "kuwo":
		// 酷我无损：music-lib 的 GetDownloadURLWithQuality 会校验返回码率，
		// 拿不到无损时会降级成 320k。这里直接调 mobi.kuwo.cn 拿 br=2000kflac。
		if q == "flac" || q == "lossless" || q == "high" || q == "hires" {
			if url, err := kuwoDirectURL(songID, "2000kflac"); err == nil && url != "" {
				return url, nil
			}
		}
		return kuwo.New(m.cookie).GetDownloadURLWithQuality(s, mlKuwoQuality(q))
	case "migu":
		return migu.New(m.cookie).GetDownloadURLWithQuality(s, mlMiguQuality(q))
	case "soda":
		// 汽水：music-lib 的 /luna/pc/track_v2 返回空 body，
		// 改用 SEO 端点 beta-luna.douyin.com/luna/h5/seo_track。
		if url, err := sodaDirectURL(songID, m.cookie); err == nil && url != "" {
			return url, nil
		}
		return soda.New(m.cookie).GetDownloadURLWithQuality(s, mlSodaQuality(q))
	case "netease":
		return netease.New(m.cookie).GetDownloadURLWithQuality(s, mlNeteaseQuality(q))
	case "qq":
		// 先按目标音质试；VIP 曲拿不到时回退到基础档（music-lib 的 GetDownloadURL
		// 会选账号实际能拿到的最高档，含 640k ogg）。
		if u, err := qqVkeyURL(songID, q, m.cookie); err == nil && u != "" {
			return u, nil
		}
		// 优先用 music-lib 的 GetDownloadURL：它用 O801 前缀 + __v2150 vkey 格式，
		// 实测在云 IP 上能拿到 640k ogg 直链（我们手写的 M500/M800 请求被 CDN 404）。
		if u, err := qq.New(m.cookie).GetDownloadURL(s); err == nil && u != "" {
			return u, nil
		}
		return qq.New(m.cookie).GetDownloadURLWithQuality(s, mlQQQuality(q))
	}
	return "", fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
}

// kuwoDirectURL 直接调用 mobi.kuwo.cn 取音频直链。
// 该接口不需要 DES 加密或 secret，只需伪装国内 IP（X-Forwarded-For），
// 因此在云服务器上也能拿到 320k / FLAC。
func kuwoDirectURL(rid, br string) (string, error) {
	if rid == "" {
		return "", fmt.Errorf("酷我: rid 为空")
	}
	user := fmt.Sprintf("C_APK_guanwang_%d%d", time.Now().UnixNano(), randIntn(1000000))
	q := url.Values{}
	q.Set("f", "web")
	q.Set("source", "kwplayercar_ar_6.0.0.9_B_jiakong_vh.apk")
	q.Set("from", "PC")
	q.Set("type", "convert_url_with_sign")
	q.Set("br", br)
	q.Set("rid", rid)
	q.Set("user", user)

	req, err := http.NewRequest(http.MethodGet, "https://mobi.kuwo.cn/mobi.s?"+q.Encode(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", "https://www.kuwo.cn/")
	// 伪装国内 IP —— 云服务器 IP 会被酷我限流。
	ip := randomChinaIP()
	req.Header.Set("X-Forwarded-For", ip)
	req.Header.Set("X-Real-IP", ip)

	hc := mlHTTPClientFor(nil)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			URL     string `json:"url"`
			Bitrate int    `json:"bitrate"`
			Format  string `json:"format"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("解析酷我响应: %w", err)
	}
	if parsed.Code != 200 || strings.TrimSpace(parsed.Data.URL) == "" {
		return "", fmt.Errorf("酷我: 取链接失败 (code=%d, msg=%s)", parsed.Code, parsed.Msg)
	}
	return parsed.Data.URL, nil
}

// randIntn 用 crypto/rand 取 [0, n) 范围内的随机整数（n 必须 > 0）。
func randIntn(n int) int {
	if n <= 0 {
		return 0
	}
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		// crypto/rand 读取失败极罕见，退化为固定值 0
		return 0
	}
	return int(binary.BigEndian.Uint64(b) % uint64(n))
}

// randInt63n 用 crypto/rand 取 [0, n) 范围内的随机 int64。
func randInt63n(n int) int {
	return randIntn(n)
}

// randomChinaIP 生成随机的中国大陆 IP（用于 X-Forwarded-For 伪装）。
func randomChinaIP() string {
	prefixes := [][2]int{
		{116, 255}, {116, 228}, {218, 192}, {124, 0}, {14, 132},
		{183, 14}, {58, 14}, {113, 116}, {120, 230},
	}
	p := prefixes[randIntn(len(prefixes))]
	return fmt.Sprintf("%d.%d.%d.%d", p[0], p[1], randIntn(254)+1, randIntn(254)+1)
}

// qqVkeyURL 直接请求 QQ 音乐的 vkey 接口取指定音质直链。
//
// 与 music-lib 的区别：comm.uin / param.uin 用 cookie 里真实的 musicid/uin，
// 而不是固定的 0 —— 否则登录后服务端仍判定无权限（purl 为空）。
// 音质通过 filename 前缀指定：M500=128k、M800=320k、F000=FLAC、O801=640k ogg。
func qqVkeyURL(songMID, quality, cookie string) (string, error) {
	if songMID == "" {
		return "", fmt.Errorf("QQ: songmid 为空")
	}
	prefix, ext := qqQualityPrefix(quality)
	filename := prefix + songMID + "." + ext

	uin := qqCookieValue(cookie, "musicid")
	if uin == "" {
		uin = qqCookieValue(cookie, "uin")
	}
	if uin == "" {
		uin = "0"
	}
	guid := fmt.Sprintf("%d", randInt63n(9000000000)+1000000000)

	comm := `{"cv":4747474,"ct":24,"format":"json","inCharset":"utf-8","outCharset":"utf-8",` +
		`"notice":0,"platform":"yqq.json","needNewCode":1,"uin":` + uin + `}`
	param := `{"guid":"` + guid + `","songmid":["` + songMID + `"],"songtype":[0],` +
		`"uin":"` + uin + `","loginflag":1,"platform":"20","filename":["` + filename + `"]}`
	req1 := `{"module":"music.vkey.GetVkey","method":"UrlGetVkey","param":` + param + `}`
	payload := `{"comm":` + comm + `,"req_1":` + req1 + `}`

	sign := zzcSign(payload)
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	u := "https://u.y.qq.com/cgi-bin/musicu.fcg?_=" + ts + "&sign=" + sign

	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "QQMusic 20090008(android 15)")
	req.Header.Set("Referer", "https://y.qq.com/")
	req.Header.Set("Content-Type", "application/json")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	ip := randomChinaIP()
	req.Header.Set("X-Forwarded-For", ip)
	req.Header.Set("X-Real-IP", ip)

	hc := mlHTTPClientFor(nil)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var parsed struct {
		Req1 struct {
			Code int `json:"code"`
			Data struct {
				MidUrlInfo []struct {
					Filename string `json:"filename"`
					Purl     string `json:"purl"`
				} `json:"midurlinfo"`
			} `json:"data"`
		} `json:"req_1"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("解析 QQ vkey 响应: %w", err)
	}
	if parsed.Req1.Code != 0 {
		return "", fmt.Errorf("QQ: vkey 接口返回 code=%d", parsed.Req1.Code)
	}
	for _, item := range parsed.Req1.Data.MidUrlInfo {
		if item.Purl != "" {
			return "https://ws.stream.qqmusic.qq.com/" + item.Purl, nil
		}
	}
	return "", fmt.Errorf("QQ: 未返回可用链接（需登录或 VIP）")
}

// qqQualityPrefix 把音质名映射成 vkey 的 filename 前缀与扩展名。
func qqQualityPrefix(quality string) (string, string) {
	switch quality {
	case "320", "320k", "high":
		return "M800", "mp3"
	case "flac", "lossless":
		return "F000", "flac"
	case "hires", "ultra":
		return "O801", "ogg"
	case "master":
		return "AI00", "flac"
	}
	return "M500", "mp3"
}

// qqCookieValue 从 cookie 串里取指定键的值。
func qqCookieValue(cookie, key string) string {
	for _, part := range strings.Split(cookie, ";") {
		part = strings.TrimSpace(part)
		if strings.HasPrefix(part, key+"=") {
			return strings.Trim(strings.TrimPrefix(part, key+"="), `"`)
		}
	}
	return ""
}

// sodaDirectURL 用汽水的 SEO 端点取音频直链。
//
// music-lib 默认用 api.qishui.com/luna/pc/track_v2，在本环境返回 HTTP 200
// 但 body 为空；SEO 端点 beta-luna.douyin.com/luna/h5/seo_track 正常返回，
// 且带 video_list（多档音质）。响应的 track_player / video_model /
// video_list 都是嵌套的 JSON 字符串，需要逐层反序列化。
func sodaDirectURL(trackID, cookie string) (string, error) {
	if trackID == "" {
		return "", fmt.Errorf("汽水: track id 为空")
	}
	u := "https://beta-luna.douyin.com/luna/h5/seo_track?track_id=" + url.QueryEscape(trackID) + "&device_platform=web"
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", "https://www.qishui.com/")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}

	hc := mlHTTPClientFor(nil)
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var parsed struct {
		TrackPlayer json.RawMessage `json:"track_player"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("解析汽水响应: %w", err)
	}
	if len(parsed.TrackPlayer) == 0 {
		return "", fmt.Errorf("汽水: 响应缺少 track_player")
	}
	playerRaw := parsed.TrackPlayer
	if playerRaw[0] == '"' {
		var s string
		if err := json.Unmarshal(playerRaw, &s); err != nil {
			return "", fmt.Errorf("解析汽水 track_player: %w", err)
		}
		playerRaw = json.RawMessage(s)
	}
	var player struct {
		VideoModel json.RawMessage `json:"video_model"`
	}
	if err := json.Unmarshal(playerRaw, &player); err != nil {
		return "", fmt.Errorf("解析汽水 video_model: %w", err)
	}
	if len(player.VideoModel) == 0 {
		return "", fmt.Errorf("汽水: 响应缺少 video_model")
	}
	modelRaw := player.VideoModel
	if modelRaw[0] == '"' {
		var s string
		if err := json.Unmarshal(modelRaw, &s); err != nil {
			return "", fmt.Errorf("解析汽水 video_model: %w", err)
		}
		modelRaw = json.RawMessage(s)
	}
	var vm struct {
		VideoList json.RawMessage `json:"video_list"`
	}
	if err := json.Unmarshal(modelRaw, &vm); err != nil {
		return "", fmt.Errorf("解析汽水 video_list: %w", err)
	}
	if len(vm.VideoList) == 0 {
		return "", fmt.Errorf("汽水: 响应缺少 video_list")
	}
	listRaw := vm.VideoList
	if listRaw[0] == '"' {
		var s string
		if err := json.Unmarshal(listRaw, &s); err != nil {
			return "", fmt.Errorf("解析汽水 video_list: %w", err)
		}
		listRaw = json.RawMessage(s)
	}
	var list []struct {
		MainURL string `json:"main_url"`
		Meta    struct {
			Quality string `json:"quality"`
			Bitrate int    `json:"real_bitrate"`
			Size    int64  `json:"size"`
		} `json:"video_meta"`
	}
	if err := json.Unmarshal(listRaw, &list); err != nil {
		return "", fmt.Errorf("解析汽水 video_list 项: %w", err)
	}
	if len(list) == 0 {
		return "", fmt.Errorf("汽水: 没有可用音频流")
	}
	// 取最高音质（video_list 按 quality 升序：medium < higher < highest）。
	best := list[0]
	for _, it := range list {
		if it.Meta.Bitrate > best.Meta.Bitrate {
			best = it
		}
	}
	if best.MainURL == "" {
		return "", fmt.Errorf("汽水: 音频流缺少 URL")
	}
	return best.MainURL, nil
}

// searchSodaFallback 用 /luna/search/all 搜索汽水音乐。
// 响应结构与 music-lib 的 /search/track 相同：
// result_groups[].data[].entity.track。
func searchSodaFallback(keyword, cookie string) ([]model.Song, error) {
	params := url.Values{}
	for k, v := range map[string]string{
		"device_platform": "web", "channel": "pc_web", "aid": "386088",
		"app_name": "luna", "language": "zh", "ac": "wifi",
	} {
		params.Set(k, v)
	}
	params.Set("q", keyword)
	params.Set("cursor", "0")
	params.Set("count", "30")

	u := "https://api.qishui.com/luna/search/all?" + params.Encode()
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("content-type", "application/json; charset=UTF-8")
	req.Header.Set("Referer", "https://www.qishui.com/")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}

	hc := mlHTTPClientFor(nil)
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("汽水搜索请求: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		ResultGroups []struct {
			Data []struct {
				Entity struct {
					Track struct {
						ID      string `json:"id"`
						Name    string `json:"name"`
						Artists []struct {
							Name string `json:"name"`
						} `json:"artists"`
						Album struct {
							Name string `json:"name"`
						} `json:"album"`
						Duration int64 `json:"duration"` // 毫秒
					} `json:"track"`
				} `json:"entity"`
			} `json:"data"`
		} `json:"result_groups"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析汽水搜索响应: %w", err)
	}
	var out []model.Song
	seen := map[string]bool{}
	for _, g := range parsed.ResultGroups {
		for _, item := range g.Data {
			t := item.Entity.Track
			if t.ID == "" || seen[t.ID] {
				continue
			}
			seen[t.ID] = true
			artist := ""
			if len(t.Artists) > 0 {
				artist = t.Artists[0].Name
			}
			duration := int(t.Duration / 1000)
			out = append(out, model.Song{
				ID:       t.ID,
				Name:     t.Name,
				Artist:   artist,
				Album:    t.Album.Name,
				Duration: duration,
				Source:   "soda",
			})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("汽水: 搜索无结果")
	}
	return out, nil
}

// searchNeteaseFallback 用内置客户端的 /api/search/get 搜索网易云，
// 再转成 model.Song 供 music-lib 的取链接逻辑使用。
func searchNeteaseFallback(keyword, cookie string) ([]model.Song, error) {
	ne := NewNetease(Option{Cookie: cookie, BaseURL: neteaseDefaultBaseURL})
	songs, err := ne.Search(keyword)
	if err != nil {
		return nil, err
	}
	out := make([]model.Song, 0, len(songs))
	for _, s := range songs {
		out = append(out, model.Song{
			ID:       s.ID,
			Name:     s.Title,
			Artist:   s.Artist,
			Album:    s.Album,
			Duration: s.Duration,
			Cover:    s.CoverURL,
			Source:   "netease",
		})
	}
	return out, nil
}

// searchQQFallback 用内置客户端的 smartbox 搜索 QQ 音乐，
// 再转成 model.Song 供 music-lib 的取链接逻辑使用。
func searchQQFallback(keyword, cookie string) ([]model.Song, error) {
	q := NewQQMusic(Option{Cookie: cookie, BaseURL: qqDefaultBaseURL})
	songs, err := q.Search(keyword)
	if err != nil {
		return nil, err
	}
	out := make([]model.Song, 0, len(songs))
	for _, s := range songs {
		out = append(out, model.Song{
			ID:       s.ID,
			Name:     s.Title,
			Artist:   s.Artist,
			Duration: s.Duration,
			Source:   "qq",
		})
	}
	return out, nil
}

// GetSongInfo 获取歌曲信息（含链接）。
func (m *MusicLib) GetSongInfo(songID string) (*Song, error) {
	m.mu.Lock()
	cached, hasCached := m.songCache[songID]
	m.mu.Unlock()

	out := &Song{ID: songID, Platform: m.Name(), FetchedAt: nowUTC()}
	if hasCached {
		converted := mlSongToSong(cached, m.platform)
		out = &converted
	}
	url, err := m.GetSongURL(songID)
	if err != nil {
		return nil, err
	}
	out.URL = url
	return out, nil
}

// GetLyrics 获取歌词（纯 LRC）。
func (m *MusicLib) GetLyrics(song *Song) (string, error) {
	m.mu.Lock()
	cached, hasCached := m.songCache[song.ID]
	m.mu.Unlock()
	var s *model.Song
	if hasCached {
		songModel := cached
		s = &songModel
	} else {
		s = &model.Song{ID: song.ID, Name: song.Title, Artist: song.Artist, Album: song.Album, Source: m.platform}
	}
	switch m.platform {
	case "kugou":
		return kugou.GetLyrics(s)
	case "kuwo":
		text, err := kuwo.GetLyrics(s)
		if err != nil {
			return "", err
		}
		return KuwoLyricToLRC(text), nil
	case "migu":
		return migu.GetLyrics(s)
	case "soda":
		return soda.GetLyrics(s)
	case "netease":
		return netease.GetLyrics(s)
	case "qq":
		return qq.GetLyrics(s)
	}
	return "", fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
}

// KuwoLyricToLRC 把酷我的逐字歌词转成普通行级 LRC。
//
// 酷我格式（music-lib 返回）：
//
//	[kuwo:127]
//	[ver:v1.0]
//	[ti:晴天]
//	[offset:0]
//	[00:01.23]<0,300,0>词<300,300,0>语
//
// 逐字偏移是 `<起始毫秒,时长毫秒,0>` 三元组，行首时间是行级时间轴。
// 标签里存普通 LRC（播放器普遍支持），逐字内容保留在 KRC 字段供 .lrc 边车使用。
func KuwoLyricToLRC(text string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	out := make([]string, 0, len(lines))
	wordRe := regexp.MustCompile(`<\d+,\d+,\d+>`)
	tagRe := regexp.MustCompile(`^\[(kuwo|ver|ti|ar|al|offset|by):`)
	timeRe := regexp.MustCompile(`^\[(\d{1,2}:\d{1,2}(?:[.:]\d{1,3})?)\]`)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if tagRe.MatchString(line) {
			// 去掉酷我特有标签，保留 offset/ti/ar/al。
			if strings.HasPrefix(line, "[kuwo:") || strings.HasPrefix(line, "[ver:") || strings.HasPrefix(line, "[by:") {
				continue
			}
			out = append(out, line)
			continue
		}
		if m := timeRe.FindStringSubmatch(line); m != nil {
			body := wordRe.ReplaceAllString(line, "")
			out = append(out, "["+m[1]+"]"+strings.TrimSpace(body))
			continue
		}
		// 无行首时间轴但含逐字偏移的行：无法定位，跳过。
		if wordRe.MatchString(line) {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// AlbumSongs 获取专辑歌曲列表（仅部分平台支持）。
// AlbumSongs 获取专辑的歌曲列表。
// 支持全部 6 个平台（kugou/kuwo/migu/soda/netease/qq）。
func (m *MusicLib) AlbumSongs(albumID string) ([]Song, error) {
	var songs []model.Song
	var err error
	switch m.platform {
	case "kugou":
		songs, err = kugou.GetAlbumSongs(albumID)
	case "kuwo":
		songs, err = kuwo.GetAlbumSongs(albumID)
	case "migu":
		songs, err = migu.GetAlbumSongs(albumID)
	case "soda":
		songs, err = soda.GetAlbumSongs(albumID)
	case "netease":
		songs, err = netease.GetAlbumSongs(albumID)
	case "qq":
		songs, err = qq.GetAlbumSongs(albumID)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Song, 0, len(songs))
	for _, s := range songs {
		out = append(out, mlSongToSong(s, m.platform))
	}
	return out, nil
}

// SearchAlbum 搜索专辑，返回专辑列表。
func (m *MusicLib) SearchAlbum(keyword string) ([]model.Playlist, error) {
	var pl []model.Playlist
	var err error
	switch m.platform {
	case "kugou":
		pl, err = kugou.SearchAlbum(keyword)
	case "kuwo":
		pl, err = kuwo.SearchAlbum(keyword)
	case "migu":
		pl, err = migu.SearchAlbum(keyword)
	case "soda":
		pl, err = soda.SearchAlbum(keyword)
	case "netease":
		pl, err = netease.SearchAlbum(keyword)
	case "qq":
		pl, err = qq.SearchAlbum(keyword)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	return pl, err
}

// SearchPlaylist 搜索歌单，返回歌单列表。
func (m *MusicLib) SearchPlaylist(keyword string) ([]model.Playlist, error) {
	var pl []model.Playlist
	var err error
	switch m.platform {
	case "kugou":
		pl, err = kugou.SearchPlaylist(keyword)
	case "kuwo":
		pl, err = kuwo.SearchPlaylist(keyword)
	case "migu":
		pl, err = migu.SearchPlaylist(keyword)
	case "soda":
		pl, err = soda.SearchPlaylist(keyword)
	case "netease":
		pl, err = netease.SearchPlaylist(keyword)
	case "qq":
		pl, err = qq.SearchPlaylist(keyword)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	return pl, err
}

// PlaylistSongs 获取歌单的歌曲列表。
func (m *MusicLib) PlaylistSongs(playlistID string) ([]Song, error) {
	var songs []model.Song
	var err error
	switch m.platform {
	case "kugou":
		songs, err = kugou.GetPlaylistSongs(playlistID)
	case "kuwo":
		songs, err = kuwo.GetPlaylistSongs(playlistID)
	case "migu":
		songs, err = migu.GetPlaylistSongs(playlistID)
	case "soda":
		songs, err = soda.GetPlaylistSongs(playlistID)
	case "netease":
		songs, err = netease.GetPlaylistSongs(playlistID)
	case "qq":
		songs, err = qq.GetPlaylistSongs(playlistID)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	if err != nil {
		return nil, err
	}
	out := make([]Song, 0, len(songs))
	for _, s := range songs {
		out = append(out, mlSongToSong(s, m.platform))
	}
	return out, nil
}

// CreateQRLogin 生成二维码登录会话。
func (m *MusicLib) CreateQRLogin() (*QRCodeInfo, error) {
	var session *model.QRLoginSession
	var err error
	switch m.platform {
	case "kugou":
		session, err = kugou.CreateQRLogin()
	case "kuwo":
		return nil, fmt.Errorf("酷我暂不支持二维码登录")
	case "netease":
		session, err = netease.CreateQRLogin()
	case "qq":
		session, err = qq.CreateQRLogin()
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	if err != nil {
		return nil, err
	}
	info := &QRCodeInfo{
		Key:     session.Key,
		URL:     session.URL,
		Content: session.URL,
	}
	// music-lib 的 ImageURL 是 data:image/png;base64,... 或 https 图片地址。
	if strings.HasPrefix(session.ImageURL, "data:image/png;base64,") {
		info.ImageBase64 = session.ImageURL
		// 服务端直接给了 PNG，无法重新编码成 URL，只能写文件。
		info.Content = ""
	} else if strings.HasPrefix(session.ImageURL, "http") {
		// 远程图片地址：可以作为二维码内容重新编码（微信场景是 uuid 链接）。
		info.Content = session.ImageURL
	}
	return info, nil
}

// CheckQRLogin 轮询二维码登录状态。
func (m *MusicLib) CheckQRLogin(key string) (*QRCodeStatus, error) {
	var res *model.QRLoginResult
	var err error
	switch m.platform {
	case "kugou":
		res, err = kugou.CheckQRLogin(key)
	case "netease":
		res, err = netease.CheckQRLogin(key)
	case "qq":
		res, err = qq.CheckQRLogin(key)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	if err != nil {
		return nil, err
	}
	switch res.Status {
	case model.QRLoginStatusSuccess:
		m.cookie = res.Cookie
		return &QRCodeStatus{Code: 4, Token: res.Cookie}, nil
	case model.QRLoginStatusWaiting:
		return &QRCodeStatus{Code: 1}, nil
	case model.QRLoginStatusScanned:
		return &QRCodeStatus{Code: 2}, nil
	case model.QRLoginStatusExpired:
		return &QRCodeStatus{Code: 0}, nil
	case model.QRLoginStatusFailed:
		return &QRCodeStatus{Code: 68, Token: res.Message}, nil
	}
	return &QRCodeStatus{Code: 1}, nil
}

// Cookie 返回当前会话 cookie（登录成功后更新）。
func (m *MusicLib) Cookie() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cookie
}

// SetCookie 设置会话 cookie。
func (m *MusicLib) SetCookie(c string) {
	m.mu.Lock()
	m.cookie = c
	m.mu.Unlock()
}

// LoginWithQRCode 生成二维码并轮询，成功返回 Cookie。
// qrWriter 非 nil 时写二维码图片；terminal=true 时终端渲染。
func (m *MusicLib) LoginWithQRCode(qrWriter interface{ Write([]byte) (int, error) }, timeout time.Duration, terminal bool) (string, error) {
	info, err := m.CreateQRLogin()
	if err != nil {
		return "", err
	}
	if qrWriter != nil {
		if png, perr := decodeQRImage(info); perr == nil && png != nil {
			qrWriter.Write(png)
		}
	}
	if terminal {
		fmt.Printf("请使用 %s 扫码登录：\n", m.Name())
		if info.Content != "" {
			fmt.Println(RenderQR(*info))
		} else if info.ImageBase64 != "" {
			// 服务端只给了 PNG（如 QQ 的 ptqrshow），无法在终端重新编码。
			fmt.Println("（该平台的二维码是图片，无法在终端渲染 —— 请用 -qr-file <路径> 保存后扫码）")
		}
		if info.URL != "" {
			fmt.Println(info.URL)
		}
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := m.CheckQRLogin(info.Key)
		if err != nil {
			return "", err
		}
		switch status.Code {
		case 0:
			return "", fmt.Errorf("%s: 二维码已过期，请重试", m.Name())
		case 1:
			// 等待扫码
		case 2:
			fmt.Println("已扫码，等待确认...")
		case 4:
			if status.Token == "" {
				return "", fmt.Errorf("%s: 登录成功但未返回 Cookie", m.Name())
			}
			return status.Token, nil
		case 68:
			return "", fmt.Errorf("%s: 登录失败 %s", m.Name(), status.Token)
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("%s: 二维码登录超时", m.Name())
}

// mlSongToSong 把 music-lib 的 model.Song 转成本项目的 Song。
func mlSongToSong(s model.Song, platform string) Song {
	name := platform
	switch platform {
	case "kugou":
		name = "酷狗音乐"
	case "kuwo":
		name = "酷我音乐"
	case "migu":
		name = "咪咕音乐"
	case "soda":
		name = "汽水音乐"
	case "netease":
		name = "网易云音乐"
	case "qq":
		name = "QQ音乐"
	}
	return Song{
		ID:        s.ID,
		Title:     s.Name,
		Artist:    s.Artist,
		Album:     s.Album,
		Platform:  name,
		Duration:  s.Duration,
		URL:       s.URL,
		CoverURL:  s.Cover,
		FetchedAt: nowUTC(),
	}
}

// decodeQRImage 从 QRCodeInfo 取出可写的 PNG 字节。
func decodeQRImage(info *QRCodeInfo) ([]byte, error) {
	if info == nil {
		return nil, fmt.Errorf("空二维码信息")
	}
	if info.ImageBase64 != "" {
		payload := strings.TrimPrefix(info.ImageBase64, "data:image/png;base64,")
		return base64Decode(payload)
	}
	if info.Content != "" {
		return QRCodePNG(info.Content)
	}
	return nil, fmt.Errorf("无二维码内容")
}

// 音质映射：把本项目的音质名转成 music-lib 的期望值。

// mlKugouQuality 酷狗音质映射。
func mlKugouQuality(q string) string {
	switch q {
	case "128", "128k", "low":
		return string(model.AudioQualityLow)
	case "320", "320k", "standard", "medium":
		return string(model.AudioQualityStandard)
	case "320high", "higher":
		return string(model.AudioQualityHigher)
	case "flac", "lossless":
		return string(model.AudioQualityLossless)
	case "high", "hires":
		return string(model.AudioQualityHiRes)
	}
	return string(model.AudioQualityStandard)
}

// mlKuwoQuality 酷我音质映射（库内部用的是 br 名）。
// 注意：kuwo 的 Lossless 档在本环境被服务端降级到 low，
// Hi-Res（2000k FLAC）实际可用，所以 flac/lossless 也映射到 HiRes。
func mlKuwoQuality(q string) string {
	switch q {
	case "128", "128k", "low":
		return string(model.AudioQualityStandard)
	case "320", "320k", "standard", "medium":
		return string(model.AudioQualityHigh)
	case "flac", "lossless", "high", "hires":
		return string(model.AudioQualityHiRes)
	}
	return string(model.AudioQualityStandard)
}

// mlNeteaseQuality 网易云音质映射。
// 注意：网易云没有独立的 64k「low」档，最低档是「标准音质 128k」(standard)；
// music-lib 的 neteaseCandidateForQuality 不接受 low，传 low 会报
// "unsupported netease audio quality: low"。所以 128 必须映射到 standard。
func mlNeteaseQuality(q string) string {
	switch q {
	case "128", "128k", "low", "standard":
		return string(model.AudioQualityStandard)
	case "320", "320k":
		return string(model.AudioQualityHigh)
	case "320high", "higher", "192", "192k":
		return string(model.AudioQualityHigher)
	case "flac", "lossless":
		return string(model.AudioQualityLossless)
	case "high", "hires":
		return string(model.AudioQualityHiRes)
	case "master":
		return string(model.AudioQualityMaster)
	}
	return string(model.AudioQualityStandard)
}

// mlQQQuality QQ 音乐音质映射。
func mlQQQuality(q string) string {
	switch q {
	case "128", "128k", "low":
		// QQ 的最低档就是 standard（128k），没有独立的 low 档。
		return string(model.AudioQualityStandard)
	case "320", "320k", "standard":
		return string(model.AudioQualityHigh)
	case "320high", "higher":
		return string(model.AudioQualityHigher)
	case "flac", "lossless":
		return string(model.AudioQualityLossless)
	case "high", "hires":
		return string(model.AudioQualityHiRes)
	}
	return string(model.AudioQualityStandard)
}

// mlMiguQuality 咪咕音质映射。
func mlMiguQuality(q string) string {
	switch q {
	case "128", "128k", "low":
		return string(model.AudioQualityStandard)
	case "320", "320k", "standard", "medium", "higher":
		return string(model.AudioQualityHigh)
	case "flac", "lossless":
		return string(model.AudioQualityLossless)
	}
	return string(model.AudioQualityStandard)
}

// mlSodaQuality 汽水音质映射（汽水是 AAC，最高 257k）。
func mlSodaQuality(q string) string {
	switch q {
	case "128", "128k", "low", "standard":
		return string(model.AudioQualityStandard)
	case "192", "192k", "higher", "medium":
		return string(model.AudioQualityHigher)
	case "320", "320k", "high":
		return string(model.AudioQualityHigh)
	}
	return string(model.AudioQualityStandard)
}

var _ Service = (*MusicLib)(nil)

// base64Decode 解 base64 字符串。
func base64Decode(s string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(s)
}
