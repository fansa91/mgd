package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// MVClient 提供各平台 MV 下载能力。
type MVClient struct {
	Platform string // kugou / netease / migu / qq
	cookie   string
	client   *http.Client
}

// NewMVClient 创建 MV 客户端。
func NewMVClient(platform, cookie string) *MVClient {
	return &MVClient{
		Platform: platform,
		cookie:   cookie,
		client:   &http.Client{Timeout: 30 * time.Second},
	}
}

// SetProxy 为 MV 客户端挂上代理（空串清除）。
func (c *MVClient) SetProxy(proxyURL string) {
	if proxyURL == "" {
		c.client.Transport = nil
		return
	}
	if u, err := ParseProxyURL(proxyURL); err == nil && u != nil {
		c.client.Transport = &http.Transport{Proxy: http.ProxyURL(u)}
	}
}

// MVInfo 描述一个可下载的 MV。
type MVInfo struct {
	ID       string
	Title    string
	Artist   string
	URL      string
	Format   string // mp4 / m3u8
	Size     int64
	Bitrate  int
	CoverURL string
}

// SearchMV 按关键词搜索 MV。
func (m *MVClient) SearchMV(keyword string) ([]MVInfo, error) {
	switch m.Platform {
	case "kugou":
		return m.searchKugouMV(keyword)
	case "netease":
		return m.searchNeteaseMV(keyword)
	case "migu":
		return m.searchMiguMV(keyword)
	case "kuwo":
		return m.searchKuwoMV(keyword)
	case "qq":
		return m.searchQQMV(keyword)
	default:
		return nil, fmt.Errorf("MV 搜索不支持平台: %s", m.Platform)
	}
}

// GetMVURL 获取 MV 下载链接。
func (m *MVClient) GetMVURL(mvID string) (*MVInfo, error) {
	switch m.Platform {
	case "kugou":
		return m.getKugouMVURL(mvID)
	case "netease":
		return m.getNeteaseMVURL(mvID)
	case "migu":
		return m.getMiguMVURL(mvID)
	case "kuwo":
		return m.getKuwoMVURL(mvID)
	case "qq":
		return m.getQQMVURL(mvID)
	default:
		return nil, fmt.Errorf("MV 取链接不支持平台: %s", m.Platform)
	}
}

// --- 酷狗 MV ---

func (m *MVClient) searchKugouMV(keyword string) ([]MVInfo, error) {
	// 酷狗 MV 搜索（mvsearch.kugou.com，免登录）
	u := "http://mvsearch.kugou.com/mv_search?keyword=" + url.QueryEscape(keyword) + "&pagesize=20&page=1"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data struct {
		Data struct {
			Lists []struct {
				MvName     string `json:"MvName"`
				MvHash     string `json:"MvHash"`
				AudioID    string `json:"AudioID"`
				SingerName string `json:"SingerName"`
				Duration   int    `json:"Duration"`
				ImgURL     string `json:"ImgURL"`
			} `json:"lists"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	var out []MVInfo
	for _, v := range data.Data.Lists {
		out = append(out, MVInfo{
			ID:       v.MvHash,
			Title:    v.MvName,
			Artist:   v.SingerName,
			Format:   "mkv",
			CoverURL: v.ImgURL,
		})
	}
	return out, nil
}

func (m *MVClient) getKugouMVURL(mvHash string) (*MVInfo, error) {
	// 酷狗 MV 取播放地址（cmd=104，免登录，免签名）
	// 直接返回视频流（302 重定向到 CDN）
	hash := strings.ToUpper(mvHash)
	u := "http://trackermv.kugou.com/interface/index/cmd=104&hash=" + hash + "&ext=mp4"
	return &MVInfo{
		ID:     mvHash,
		URL:    u,
		Format: "mkv",
	}, nil
}

// --- 网易云 MV ---

func (m *MVClient) searchNeteaseMV(keyword string) ([]MVInfo, error) {
	// 网易云歌曲搜索，从 songs 里提取有 MV 的
	songs, err := searchNeteaseFallback(keyword, m.cookie)
	if err != nil {
		return nil, err
	}
	var out []MVInfo
	for _, s := range songs {
		mvID := ""
		if s.Extra != nil {
			mvID = s.Extra["mv_id"]
		}
		if mvID != "" {
			out = append(out, MVInfo{
				ID:       mvID,
				Title:    s.Name,
				Artist:   s.Artist,
				Format:   "mp4",
				CoverURL: s.Cover,
			})
		}
	}
	if len(out) == 0 {
		// 回退：用网易云 mv 列表接口
		return m.searchNeteaseMVList(keyword)
	}
	return out, nil
}

func (m *MVClient) searchNeteaseMVList(keyword string) ([]MVInfo, error) {
	// 网易云 MV 列表（免登录）
	u := "https://music.163.com/api/mv/list?limit=20&offset=0&order=dm&area=CN"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://music.163.com/")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var data struct {
		Datas []struct {
			ID    string `json:"id"`
			Name  string `json:"name"`
			Cover string `json:"cover"`
		} `json:"datas"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	var out []MVInfo
	for _, d := range data.Datas {
		if keyword != "" && !strings.Contains(d.Name, keyword) {
			continue
		}
		out = append(out, MVInfo{
			ID:       d.ID,
			Title:    d.Name,
			Format:   "mp4",
			CoverURL: d.Cover,
		})
	}
	return out, nil
}

func (m *MVClient) getNeteaseMVURL(mvID string) (*MVInfo, error) {
	// 网易云 MV 播放地址（免登录）
	u := "https://music.163.com/api/song/enhance/play/mv/url?id=" + mvID + "&r=1080"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://music.163.com/")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data struct {
		Data struct {
			URL  string `json:"url"`
			Size int64  `json:"size"`
			R    int    `json:"r"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	if data.Data.URL == "" {
		return nil, fmt.Errorf("网易云 MV %s 无播放地址（可能需要 VIP）", mvID)
	}
	return &MVInfo{
		ID:     mvID,
		URL:    data.Data.URL,
		Format: "mp4",
		Size:   data.Data.Size,
	}, nil
}

// --- 咪咕 MV ---

func (m *MVClient) searchMiguMV(keyword string) ([]MVInfo, error) {
	// 咪咕 MV 搜索（resourceinfo + searchSwitch）
	params := url.Values{
		"keyword":      {keyword},
		"pageNo":       {"1"},
		"pageSize":     {"20"},
		"searchSwitch": {`{"song":0,"album":0,"singer":0,"tagSong":0,"mvSong":1,"songlist":0,"bestShow":1}`},
		"ua":           {"Android_migu"},
		"version":      {"5.0.1"},
	}
	u := "https://pd.musicapp.migu.cn/MIGUM2.0/v1.0/content/search_all.do?" + params.Encode()
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "Android_migu/7.41.13 okhttp/3.12.13")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data struct {
		Code         string `json:"code"`
		MVResultData struct {
			Result []struct {
				ID       string `json:"id"`
				Name     string `json:"name"`
				Artist   string `json:"artist"`
				Cover    string `json:"cover"`
				Duration int    `json:"duration"`
			} `json:"result"`
		} `json:"mvResultData"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	var out []MVInfo
	for _, v := range data.MVResultData.Result {
		out = append(out, MVInfo{
			ID:       v.ID,
			Title:    v.Name,
			Artist:   v.Artist,
			Format:   "mp4",
			CoverURL: v.Cover,
		})
	}
	return out, nil
}

func (m *MVClient) getMiguMVURL(mvID string) (*MVInfo, error) {
	// 咪咕 MV 取播放地址（resourceinfo + resourceType=D）
	u := "https://c.musicapp.migu.cn/MIGUM2.0/v1.0/content/resourceinfo.do?resourceId=" + mvID + "&resourceType=D&needSimple=01"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://music.migu.cn/")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data struct {
		Resource []struct {
			Title       string `json:"title"`
			RateFormats []struct {
				URL    string `json:"url"`
				Format string `json:"format"`
				Size   string `json:"size"`
			} `json:"rateFormats"`
		} `json:"resource"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	if len(data.Resource) == 0 || len(data.Resource[0].RateFormats) == 0 {
		return nil, fmt.Errorf("咪咕 MV %s 无播放地址", mvID)
	}
	// 取最大画质的 MP4
	best := data.Resource[0].RateFormats[0]
	for _, f := range data.Resource[0].RateFormats {
		if strings.Contains(f.Format, "0500") {
			best = f
			break
		}
	}
	var fullURL string
	if strings.HasPrefix(best.URL, "http") {
		fullURL = best.URL
	} else {
		fullURL = "https://freevod.nf.migu.cn" + best.URL
	}
	return &MVInfo{
		ID:     mvID,
		Title:  data.Resource[0].Title,
		URL:    fullURL,
		Format: "mp4",
		Size:   parseSize(best.Size),
	}, nil
}

// --- QQ 音乐 MV ---

func (m *MVClient) searchKuwoMV(keyword string) ([]MVInfo, error) {
	// 酷我 MV 搜索（用歌曲搜索代替，酷我搜索 API 没有独立 MV 搜索）
	songs, err := m.searchKuwoSongs(keyword)
	if err != nil {
		return nil, err
	}
	var out []MVInfo
	for _, s := range songs {
		out = append(out, MVInfo{
			ID:       s.ID,
			Title:    s.Title,
			Artist:   s.Artist,
			Format:   "mp4",
			CoverURL: s.CoverURL,
		})
	}
	return out, nil
}

func (m *MVClient) searchKuwoSongs(keyword string) ([]MVInfo, error) {
	u := "http://search.kuwo.cn/r.s?client=kt&all=" + url.QueryEscape(keyword) +
		"&pn=0&rn=20&ft=music&cluster=0&strategy=2012&encoding=utf8&rformat=json&vermerge=1&from=web"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "http://www.kuwo.cn/")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	// 酷我返回的是 Python dict 格式（单引号），需先转成 JSON
	buf := new(strings.Builder)
	if _, err := io.Copy(buf, resp.Body); err != nil {
		return nil, err
	}
	jsonStr := kuwoDictToJSON(buf.String())

	var data struct {
		Abslist []struct {
			RID    string `json:"RID"`
			NAME   string `json:"NAME"`
			ARTIST string `json:"ARTIST"`
			Pic    string `json:"PIC"`
		} `json:"abslist"`
	}
	if err := json.Unmarshal([]byte(jsonStr), &data); err != nil {
		return nil, fmt.Errorf("酷我搜索解析失败: %w", err)
	}
	var out []MVInfo
	for _, s := range data.Abslist {
		out = append(out, MVInfo{
			ID:       strings.TrimPrefix(s.RID, "MUSIC_"),
			Title:    s.NAME,
			Artist:   s.ARTIST,
			Format:   "mp4",
			CoverURL: s.Pic,
		})
	}
	return out, nil
}

// kuwoDictToJSON 把 Python dict 字面量（单引号）转成 JSON。
func kuwoDictToJSON(s string) string {
	// 简单替换：单引号 → 双引号（对酷我返回的数据足够安全）
	return strings.ReplaceAll(s, "'", "\"")
}

func (m *MVClient) getKuwoMVURL(rid string) (*MVInfo, error) {
	// 酷我 MV 取播放地址（anti.s format=mp4，免登录）
	u := "https://antiserver.kuwo.cn/anti.s?type=convert_url3&rid=" + rid + "&format=mp4"
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		URL  string `json:"url"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	if data.URL == "" {
		return nil, fmt.Errorf("酷我 rid=%s 无 MV（可能该歌曲没有 MV）", rid)
	}
	return &MVInfo{
		ID:     rid,
		URL:    data.URL,
		Format: "mp4",
	}, nil
}

// --- 工具函数 ---

func parseSize(s string) int64 {
	var n int64
	for _, c := range s {
		if c >= '0' && c <= '9' {
			n = n*10 + int64(c-'0')
		}
	}
	return n
}

func (m *MVClient) searchQQMV(keyword string) ([]MVInfo, error) {
	// QQ 音乐 MV 搜索（musicu.fcg searchType=4，免登录可用）
	data := `{"comm":{"ct":0,"cv":0,"uin":"","format":"json","in_time":"","in_uin":"","v":1,"g_tk":5381},"req":{"module":"search.SearchServer","method":"doSearchForRiseV2","param":{"searchid":"","keyword":"` + keyword + `","pageid":1,"pagesize":10,"type":4},"type":1}}`

	u := "https://u.y.qq.com/cgi-bin/musicu.fcg"
	req, _ := http.NewRequest("POST", u, strings.NewReader("json="+url.QueryEscape(data)))
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://y.qq.com/")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var out []MVInfo
	decoder := json.NewDecoder(resp.Body)
	var raw struct {
		Code int `json:"code"`
		Req  []struct {
			Data []struct {
				Vid     string `json:"vid"`
				Name    string `json:"name"`
				Artist  string `json:"singers"`
				Artist0 []struct {
					Name string `json:"name"`
				} `json:"singers_list"`
				Cover string `json:"pic_1x1"`
			} `json:"data"`
		} `json:"req"`
	}
	decoder.Decode(&raw)
	for _, r := range raw.Req {
		for _, item := range r.Data {
			artist := ""
			if len(item.Artist0) > 0 {
				artist = item.Artist0[0].Name
			}
			out = append(out, MVInfo{
				ID:       item.Vid,
				Title:    item.Name,
				Artist:   artist,
				Format:   "mp4",
				CoverURL: item.Cover,
			})
		}
	}
	return out, nil
}

func (m *MVClient) getQQMVURL(mvID string) (*MVInfo, error) {
	// QQ 音乐 MV 取播放地址（MvUrlProxy，免登录）
	guid := strings.ToLower(fmt.Sprintf("%x", time.Now().UnixNano()))
	data := `{"comm":{"ct":19,"cv":0,"uin":"","format":"json","in_time":"","in_uin":"","v":1,"g_tk":5381},"req":[{"module":"music.stream.MvUrlProxy","method":"GetMvUrls","param":{"vids":["` + mvID + `"],"request_type":10003,"guid":"` + guid + `","videoformat":1,"format":265,"dolby":1,"use_new_domain":1,"use_ipv6":1}}]}`

	u := "https://u.y.qq.com/cgi-bin/musicu.fcg"
	req, _ := http.NewRequest("POST", u, strings.NewReader("json="+url.QueryEscape(data)))
	req.Header.Set("User-Agent", "Mozilla/5.0")
	req.Header.Set("Referer", "https://y.qq.com/")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := m.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var raw struct {
		Req []struct {
			Data struct {
				Streams map[string]interface{} `json:"streams"`
			} `json:"data"`
		} `json:"req"`
	}
	json.NewDecoder(resp.Body).Decode(&raw)

	// 找最高画质的 URL
	bestURL := ""
	for _, r := range raw.Req {
		for _, v := range r.Data.Streams {
			if m, ok := v.(map[string]interface{}); ok {
				if u, ok := m["url"].(string); ok && u != "" {
					bestURL = u
				}
			}
		}
	}
	if bestURL == "" {
		return nil, fmt.Errorf("QQ 音乐 MV %s 无播放地址（可能需要登录/VIP）", mvID)
	}
	return &MVInfo{
		ID:     mvID,
		URL:    bestURL,
		Format: "mp4",
	}, nil
}

// KugouMVHighQuality 用 Android 签名取高画质 MV（cmd=123）。
// 复用歌曲搜索的签名方式（signatureAndroidParams）。
func KugouMVHighQuality(kugou *Kugou, mvHash string) (*MVInfo, error) {
	hash := strings.ToUpper(mvHash)
	now := fmt.Sprintf("%d", time.Now().Unix())

	params := map[string]string{
		"appid":        kugou.appID(),
		"backupdomain": "1",
		"clienttime":   now,
		"clientver":    kugou.clientVer(),
		"cmd":          "123",
		"dfid":         kugou.dfid,
		"ext":          "mp4",
		"hash":         hash,
		"ismp3":        "0",
		"mid":          kugou.mid,
		"pid":          "1",
		"srcappid":     "2919",
		"type":         "1",
		"uuid":         "-",
	}

	signature := signatureAndroidParams(params, "", kugou.signKeySalt())
	params["signature"] = signature

	u := "http://trackermv.kugou.com/v2/interface/index?" + encodeParams(params)
	req, _ := http.NewRequest("GET", u, nil)
	req.Header.Set("User-Agent", "com.kugou.android/10.0.0.1")
	req.Header.Set("dfid", kugou.dfid)
	req.Header.Set("mid", kugou.mid)
	req.Header.Set("uuid", "-")
	req.Header.Set("kg-rc", "1")
	req.Header.Set("kg-thash", "5d816a0")
	req.Header.Set("kg-rec", "1")
	req.Header.Set("kg-rf", "B9EDA08A64250DEFFBCADDEE00F8F25F")
	if kugou.cookie != "" {
		req.Header.Set("Cookie", kugou.cookie)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var data struct {
		ErrCode int    `json:"errcode"`
		Error   string `json:"error"`
		Data    struct {
			PlayURLs []struct {
				URL    string `json:"url"`
				Format string `json:"format"`
			} `json:"play_urls"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, err
	}
	if data.ErrCode != 0 {
		return nil, fmt.Errorf("酷狗 MV cmd=123 签名失败: %s", data.Error)
	}
	if len(data.Data.PlayURLs) == 0 {
		return nil, fmt.Errorf("酷狗 MV %s 无播放地址", mvHash)
	}
	return &MVInfo{
		ID:     mvHash,
		URL:    data.Data.PlayURLs[0].URL,
		Format: data.Data.PlayURLs[0].Format,
	}, nil
}

func encodeParams(params map[string]string) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, url.QueryEscape(k)+"="+url.QueryEscape(params[k]))
	}
	return strings.Join(parts, "&")
}
