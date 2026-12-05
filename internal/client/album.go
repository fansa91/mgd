package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// 专辑
//
// 对应 MakcRe/KuGouMusicApi module/album_songs.js：
//
//	POST http://gateway.kugou.com/v1/album_audio/lite
//	body: {album_id, is_buy, page, pagesize}
//	headers: x-router: openapi.kugou.com, kg-tid: 255
//
// 返回的 songs[] 里 extend.sort 是音轨序号、extend.disc 是碟片号；
// mvdata[].hash / mvdata[].trk 也带音轨号。
// ---------------------------------------------------------------------------

// AlbumSong 是专辑中的一首歌。
type AlbumSong struct {
	// ID 是歌曲 hash（用于取下载链接）。
	ID string
	// Title / Artist / Album 是歌曲信息。
	Title  string
	Artist string
	Album  string
	// TrackNo 是音轨序号（1 起）。
	TrackNo int
	// DiscNo 是碟片号（1 起）。
	DiscNo int
	// Duration 是时长（秒）。
	Duration int
	// AlbumAudioID 是该曲目在专辑中的 id（取高音质时需要）。
	AlbumAudioID string
	// CoverURL 是封面模板（可能含 {size} 占位）。
	CoverURL string
	// Privilege 越大说明版权限制越宽松（10 = 可播放）。
	Privilege int
}

// Album 描述一张专辑。
type Album struct {
	ID     string
	Name   string
	Artist string
	Cover  string
	Songs  []AlbumSong
	Total  int
}

// albumAudioItem 是 /v1/album_audio/lite 返回的单曲结构。
//
// 字段是嵌套的：歌名/歌手/专辑在 base 与 authors 里，各音质的 hash 在
// audio_info 里，音轨号在 extend.sort。
type albumAudioItem struct {
	Base struct {
		AlbumID      json.RawMessage `json:"album_id"`
		AudioID      int             `json:"audio_id"`
		AudioName    string          `json:"audio_name"`
		AlbumAudioID json.RawMessage `json:"album_audio_id"`
		AuthorName   string          `json:"author_name"`
		IsPublish    int             `json:"is_publish"`
	} `json:"base"`
	AudioInfo struct {
		Hash         string `json:"hash"`
		Hash128      string `json:"hash_128"`
		Hash320      string `json:"hash_320"`
		HashFLAC     string `json:"hash_flac"`
		HashHigh     string `json:"hash_high"`
		HashSuper    string `json:"hash_super"`
		Duration     int    `json:"duration"`
		Duration128  int    `json:"duration_128"`
		Duration320  int    `json:"duration_320"`
		DurationFLAC int    `json:"duration_flac"`
		Bitrate      int    `json:"bitrate"`
		ExtName      string `json:"extname"`
	} `json:"audio_info"`
	AlbumInfo struct {
		AlbumName string `json:"album_name"`
		Cover     string `json:"cover"`
	} `json:"album_info"`
	Authors []struct {
		AuthorName string `json:"author_name"`
		AuthorID   int    `json:"author_id"`
	} `json:"authors"`
	Extend struct {
		Sort int `json:"sort"`
		Disc int `json:"disc"`
	} `json:"extend"`
	MVData []struct {
		Hash string `json:"hash"`
		Trk  string `json:"trk"`
		ID   string `json:"id"`
	} `json:"mvdata"`
	TransParam struct {
		UnionCover string `json:"union_cover"`
	} `json:"trans_param"`
	Copyright struct {
		Privilege     int `json:"privilege"`
		Privilege128  int `json:"privilege_128"`
		PrivilegeFLAC int `json:"privilege_flac"`
	} `json:"copyright"`
}

// AlbumSongs 获取专辑的歌曲列表（自动翻页）。
func (k *Kugou) AlbumSongs(albumID string) ([]AlbumSong, error) {
	if strings.TrimSpace(albumID) == "" {
		return nil, fmt.Errorf("kugou: 专辑 id 为空")
	}

	var songs []AlbumSong
	total := 0
	pageSize := 50

	for page := 1; ; page++ {
		items, pageTotal, err := k.albumSongsPage(albumID, page, pageSize)
		if err != nil {
			if page == 1 {
				return nil, err
			}
			break // 后续页失败就用已有的
		}
		total = pageTotal
		for _, it := range items {
			songs = append(songs, k.convertAlbumSong(it))
		}
		if len(items) == 0 || len(songs) >= total {
			break
		}
		if page > 50 { // 安全上限
			break
		}
	}

	// 按碟片号 + 音轨号排序
	sort.SliceStable(songs, func(i, j int) bool {
		if songs[i].DiscNo != songs[j].DiscNo {
			return songs[i].DiscNo < songs[j].DiscNo
		}
		return songs[i].TrackNo < songs[j].TrackNo
	})
	return songs, nil
}

func (k *Kugou) convertAlbumSong(it albumAudioItem) AlbumSong {
	artist := it.Base.AuthorName
	if artist == "" && len(it.Authors) > 0 {
		artist = it.Authors[0].AuthorName
	}

	s := AlbumSong{
		ID:           strings.ToLower(it.AudioInfo.Hash),
		Title:        it.Base.AudioName,
		Artist:       artist,
		Album:        it.AlbumInfo.AlbumName,
		Duration:     it.AudioInfo.Duration,
		AlbumAudioID: rawToString(it.Base.AlbumAudioID),
		TrackNo:      it.Extend.Sort,
		DiscNo:       it.Extend.Disc,
		Privilege:    it.Copyright.Privilege,
		CoverURL:     strings.Replace(it.TransParam.UnionCover, "{size}", "400", 1),
	}
	if s.CoverURL == "" {
		s.CoverURL = strings.Replace(it.AlbumInfo.Cover, "{size}", "400", 1)
	}
	if s.Duration == 0 {
		s.Duration = it.AudioInfo.Duration128
	}

	// 各音质有独立的 hash，按当前音质挑一个。
	// 注意：mvdata[].hash 是 MV 的 hash（不是音频），不要用。
	switch k.Quality() {
	case QualityFLAC:
		if h := it.AudioInfo.HashFLAC; h != "" {
			s.ID = strings.ToLower(h)
			s.Duration = it.AudioInfo.DurationFLAC
		}
	case Quality320:
		if h := it.AudioInfo.Hash320; h != "" {
			s.ID = strings.ToLower(h)
			s.Duration = it.AudioInfo.Duration320
		}
	case QualityHigh:
		if h := it.AudioInfo.HashHigh; h != "" {
			s.ID = strings.ToLower(h)
		}
	}
	if s.ID == "" {
		s.ID = strings.ToLower(it.AudioInfo.Hash128)
	}

	if s.DiscNo == 0 {
		s.DiscNo = 1
	}
	// 音轨号用 extend.sort。
	// 注意：mvdata[].trk 是「MV 在专辑里的序号」，不是音频音轨号，别用。
	if s.TrackNo == 0 {
		s.TrackNo = 1
	}
	return s
}

// rawToString 把 json.RawMessage（可能是数字或字符串）转成字符串。
func rawToString(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var num int64
	if err := json.Unmarshal(raw, &num); err == nil {
		return strconv.FormatInt(num, 10)
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		return str
	}
	return ""
}

// albumSongsPage 取专辑歌曲的一页。
func (k *Kugou) albumSongsPage(albumID string, page, pageSize int) ([]albumAudioItem, int, error) {
	bodyObj := map[string]interface{}{
		"album_id": albumID,
		"is_buy":   "",
		"page":     page,
		"pagesize": pageSize,
	}
	bodyBytes, err := json.Marshal(bodyObj)
	if err != nil {
		return nil, 0, err
	}
	body := string(bodyBytes)

	params := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": fmt.Sprintf("%d", time.Now().Unix()),
	}
	params["signature"] = signatureAndroidParams(params, body, k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(params))
	for key := range params {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, params[key])
	}
	endpoint := "http://gateway.kugou.com/v1/album_audio/lite?" + query.Encode()

	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-router", "openapi.kugou.com")
	req.Header.Set("kg-tid", "255")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", params["clienttime"])
	req.Header.Set("mid", k.mid)
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("专辑歌曲列表请求失败: %w", err)
	}
	defer resp.Body.Close()
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, 0, fmt.Errorf("读取专辑歌曲列表失败: %w", err)
	}

	var result struct {
		Status  int    `json:"status"`
		ErrCode int    `json:"error_code"`
		Message string `json:"message"`
		Data    struct {
			Total int              `json:"total"`
			Songs []albumAudioItem `json:"songs"`
		} `json:"data"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		return nil, 0, fmt.Errorf("解析专辑歌曲列表失败: %w (body: %s)", err, string(respBody))
	}
	if result.Status != 1 {
		msg := result.Message
		if msg == "" {
			msg = "获取专辑歌曲列表失败"
		}
		return nil, 0, fmt.Errorf("kugou: %s (code=%d)", msg, result.ErrCode)
	}
	return result.Data.Songs, result.Data.Total, nil
}

// AlbumDetail 获取专辑基本信息（名称、封面、歌手）。
func (k *Kugou) AlbumDetail(albumID string) (*Album, error) {
	bodyObj := map[string]interface{}{
		"data":   []map[string]interface{}{{"album_id": albumID}},
		"is_buy": 0,
		"fields": "album_id,album_name,publish_date,sizable_cover,intro,language,is_publish,heat,type,quality,authors,exclusive,author_name,trans_param",
	}
	bodyBytes, err := json.Marshal(bodyObj)
	if err != nil {
		return nil, err
	}
	body := string(bodyBytes)

	params := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": fmt.Sprintf("%d", time.Now().Unix()),
	}
	params["signature"] = signatureAndroidParams(params, body, k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(params))
	for key := range params {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, params[key])
	}
	endpoint := "http://gateway.kugou.com/kmr/v2/albums?" + query.Encode()

	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-router", "openapi.kugou.com")
	req.Header.Set("kg-tid", "255")
	req.Header.Set("dfid", k.dfid)
	req.Header.Set("clienttime", params["clienttime"])
	req.Header.Set("mid", k.mid)
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("专辑详情请求失败: %w", err)
	}
	defer resp.Body.Close()
	bodyBytesResp, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取专辑详情失败: %w", err)
	}

	var result struct {
		Status  int    `json:"status"`
		ErrCode int    `json:"error_code"`
		Message string `json:"message"`
		Data    struct {
			AlbumID      string `json:"album_id"`
			AlbumName    string `json:"album_name"`
			SizableCover string `json:"sizable_cover"`
			AuthorName   string `json:"author_name"`
			PublishDate  string `json:"publish_date"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bodyBytesResp, &result); err != nil {
		return nil, fmt.Errorf("解析专辑详情失败: %w (body: %s)", err, string(bodyBytesResp))
	}
	if result.Status != 1 {
		msg := result.Message
		if msg == "" {
			msg = "获取专辑详情失败"
		}
		return nil, fmt.Errorf("kugou: %s (code=%d)", msg, result.ErrCode)
	}

	return &Album{
		ID:     result.Data.AlbumID,
		Name:   result.Data.AlbumName,
		Artist: result.Data.AuthorName,
		Cover:  strings.Replace(result.Data.SizableCover, "{size}", "400", 1),
	}, nil
}
