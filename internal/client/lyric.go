package client

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// 歌词
//
// 对应 MakcRe/KuGouMusicApi module/lyric.js：
//
//	GET https://lyrics.kugou.com/download?ver=1&client=android&id=<id>
//	    &accesskey=<accesskey>&fmt=krc&charset=utf8
//
// accesskey 来自歌词搜索接口 https://lyrics.kugou.com/v1/search?keyword=...
// 的 candidates[].accesskey（不是音频的 hash_token）。
//
// fmt=krc 返回的是加密内容：跳过 4 字节文件头后，用固定 16 字节密钥
// XOR，再 zlib 解压。fmt=lrc 直接返回明文 LRC（整体 base64 编码）。
// ---------------------------------------------------------------------------

// krcXORKey 是 KRC 歌词的 XOR 解密密钥（16 字节，循环使用）。
var krcXORKey = []byte{64, 71, 97, 119, 94, 50, 116, 71, 81, 54, 49, 45, 206, 210, 110, 105}

// LyricResult 描述一次歌词获取的结果。
type LyricResult struct {
	// Lyrics 是同步歌词文本（优先 LRC，便于播放器显示时间轴）。
	Lyrics string
	// Translation 是翻译歌词文本（没有翻译时为空）。
	Translation string
	// KRC 是逐字歌词（KRC 格式原文，含逐字偏移）。
	KRC string
	// Source 描述歌词来源（官方推荐歌词 / 用户上传 等）。
	Source string
}

// lyricCandidate 是歌词搜索接口的候选条目。
type lyricCandidate struct {
	ID          string `json:"id"`
	AccessKey   string `json:"accesskey"`
	ProductFrom string `json:"product_from"`
	Song        string `json:"song"`
	Singer      string `json:"singer"`
	Language    string `json:"language"`
	TransUID    string `json:"transuid"`
	TransName   string `json:"transname"`
	ContentType int    `json:"contenttype"`
	Duration    int64  `json:"duration"`
}

// SearchLyricByHash 按音频 hash 精确匹配歌词。
//
// GET https://lyrics.kugou.com/v1/search?hash=<audio hash>&client=android
//
// 这是**按歌曲 ID 取歌词**的正确方式：不依赖歌名/歌手关键词，命中率高，
// 而且返回的候选带有准确的歌名/歌手/专辑/时长。
// 相比之下，按关键词搜索经常匹配到翻唱版或 DJ 版（标题变成「晴天 (DJ 阿若版)」）。
//
// audioHash 可以是任意音质的 hash；服务端会自己归一到歌曲。
func (k *Kugou) SearchLyricByHash(audioHash string) ([]lyricCandidate, error) {
	audioHash = strings.TrimSpace(audioHash)
	if audioHash == "" {
		return nil, errors.New("kugou: 音频 hash 为空")
	}

	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		params := map[string]string{
			"dfid":       k.dfid,
			"mid":        k.mid,
			"uuid":       "-",
			"appid":      k.appID(),
			"clientver":  k.clientVer(),
			"clienttime": fmt.Sprintf("%d", time.Now().Unix()),
			"hash":       strings.ToLower(audioHash),
			"client":     "android",
		}
		params["signature"] = signatureAndroidParams(params, "", k.salt())

		query := url.Values{}
		queryKeys := make([]string, 0, len(params))
		for key := range params {
			queryKeys = append(queryKeys, key)
		}
		sort.Strings(queryKeys)
		for _, key := range queryKeys {
			query.Set(key, params[key])
		}
		endpoint := "https://lyrics.kugou.com/v1/search?" + query.Encode()

		req, err := http.NewRequest(http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
		if k.cookie != "" {
			req.Header.Set("Cookie", k.cookie)
		}

		resp, err := k.http.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		var result struct {
			Status     int              `json:"status"`
			ErrCode    int              `json:"errcode"`
			Proposal   string           `json:"proposal"`
			Candidates []lyricCandidate `json:"candidates"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			lastErr = fmt.Errorf("解析歌词响应失败: %w", err)
			time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
			continue
		}
		if len(result.Candidates) > 0 {
			return result.Candidates, nil
		}
		lastErr = fmt.Errorf("该歌曲没有歌词")
		time.Sleep(time.Duration(attempt+1) * 800 * time.Millisecond)
	}
	if lastErr == nil {
		lastErr = errors.New("该歌曲没有歌词")
	}
	return nil, lastErr
}

// searchLyric 在酷狗歌词库中搜索候选。
//
// 关键词用「歌名 歌手」效果最好。
// 接口对连续请求敏感 —— 短时间密集调用会返回 0 候选，这里做带退避的重试，
// 并在重试之间留出间隔，避免专辑批量下载时被限流。
func (k *Kugou) searchLyric(keyword string) ([]lyricCandidate, error) {
	var lastErr error
	for attempt := 0; attempt < 5; attempt++ {
		params := map[string]string{
			"dfid":       k.dfid,
			"mid":        k.mid,
			"uuid":       "-",
			"appid":      k.appID(),
			"clientver":  k.clientVer(),
			"clienttime": fmt.Sprintf("%d", time.Now().Unix()),
			"keyword":    keyword,
			"client":     "android",
		}
		params["signature"] = signatureAndroidParams(params, "", k.salt())

		query := url.Values{}
		queryKeys := make([]string, 0, len(params))
		for key := range params {
			queryKeys = append(queryKeys, key)
		}
		sort.Strings(queryKeys)
		for _, key := range queryKeys {
			query.Set(key, params[key])
		}
		endpoint := "https://lyrics.kugou.com/v1/search?" + query.Encode()

		req, err := http.NewRequest(http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
		if k.cookie != "" {
			req.Header.Set("Cookie", k.cookie)
		}

		resp, err := k.http.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
			continue
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		var result struct {
			Status     int              `json:"status"`
			ErrCode    int              `json:"errcode"`
			Candidates []lyricCandidate `json:"candidates"`
		}
		if err := json.Unmarshal(body, &result); err != nil {
			lastErr = fmt.Errorf("解析歌词搜索响应失败: %w", err)
			time.Sleep(time.Duration(attempt+1) * 500 * time.Millisecond)
			continue
		}
		if len(result.Candidates) > 0 {
			return result.Candidates, nil
		}
		lastErr = fmt.Errorf("未找到歌词")
		// 退避：第一次 0 候选多半是接口抖动，后面逐级加长间隔。
		wait := time.Duration(attempt+1) * 800 * time.Millisecond
		if attempt >= 2 {
			wait = time.Duration(attempt+1) * 1500 * time.Millisecond
		}
		time.Sleep(wait)
	}
	if lastErr == nil {
		lastErr = errors.New("未找到歌词")
	}
	return nil, lastErr
}

// downloadLyric 按 accesskey 下载歌词内容。
// format 取 "lrc"（明文 LRC）或 "krc"（逐字，需解密）。
func (k *Kugou) downloadLyric(id, accessKey, format string) (string, error) {
	params := map[string]string{
		"dfid":       k.dfid,
		"mid":        k.mid,
		"uuid":       "-",
		"appid":      k.appID(),
		"clientver":  k.clientVer(),
		"clienttime": fmt.Sprintf("%d", time.Now().Unix()),
		"ver":        "1",
		"client":     "android",
		"id":         id,
		"accesskey":  accessKey,
		"fmt":        format,
		"charset":    "utf8",
	}
	params["signature"] = signatureAndroidParams(params, "", k.salt())

	query := url.Values{}
	queryKeys := make([]string, 0, len(params))
	for key := range params {
		queryKeys = append(queryKeys, key)
	}
	sort.Strings(queryKeys)
	for _, key := range queryKeys {
		query.Set(key, params[key])
	}
	endpoint := "https://lyrics.kugou.com/download?" + query.Encode()

	req, err := http.NewRequest(http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Android15-1070-11083-46-0-DiscoveryDRADProtocol-wifi")
	if k.cookie != "" {
		req.Header.Set("Cookie", k.cookie)
	}

	resp, err := k.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("歌词下载请求失败: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取歌词响应失败: %w", err)
	}

	var result struct {
		Status      int    `json:"status"`
		Content     string `json:"content"`
		ContentType int    `json:"contenttype"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("解析歌词响应失败: %w (body: %s)", err, string(body))
	}
	if result.Status != 200 || result.Content == "" {
		return "", fmt.Errorf("歌词下载失败 (status=%d)", result.Status)
	}

	// 服务端返回的是 base64
	raw, err := base64.StdEncoding.DecodeString(result.Content)
	if err != nil {
		return "", fmt.Errorf("歌词 base64 解码失败: %w", err)
	}

	if format == "krc" {
		return decodeKRC(raw), nil
	}
	return string(raw), nil
}

// decodeKRC 解密 KRC 歌词：跳过 4 字节文件头 -> XOR -> zlib 解压。
func decodeKRC(data []byte) string {
	if len(data) <= 4 {
		return ""
	}
	body := make([]byte, len(data)-4)
	for i := 0; i < len(body); i++ {
		body[i] = data[i+4] ^ krcXORKey[i%len(krcXORKey)]
	}
	out, err := zlib.NewReader(bytes.NewReader(body))
	if err != nil {
		return ""
	}
	defer out.Close()
	plain, err := io.ReadAll(out)
	if err != nil {
		return ""
	}
	return string(plain)
}

// lyricKeywords 生成歌词搜索的候选关键词。
//
// 实测酷狗的歌词搜索对关键词格式很敏感：
// 「歌名-歌手」（连字符）命中率最高，「歌名 歌手」（空格）有时返回 0 候选。
// 另外注意响应的 song/singer 字段是反的（song 里放歌手，singer 里放歌名）。
func lyricKeywords(title, artist string) []string {
	title = strings.TrimSpace(title)
	artist = strings.TrimSpace(artist)
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		for _, existing := range out {
			if existing == s {
				return
			}
		}
		out = append(out, s)
	}
	if title != "" && artist != "" {
		add(title + "-" + artist)
		add(title + " " + artist)
		add(artist + " " + title)
	}
	add(title)
	add(artist)
	return out
}

// FetchLyricByHash 按音频 hash 精确取歌词，含翻译（如果有）。
//
// 优先用这个方法：按 ID 匹配比按关键词匹配准确得多。
func (k *Kugou) FetchLyricByHash(audioHash string) (*LyricResult, error) {
	candidates, err := k.SearchLyricByHash(audioHash)
	if err != nil {
		return nil, err
	}
	return k.fetchLyricFromCandidates(candidates)
}

// FetchLyric 按歌名+歌手搜索并下载歌词，含翻译（如果有）。
func (k *Kugou) FetchLyric(title, artist string) (*LyricResult, error) {
	keywords := lyricKeywords(title, artist)
	if len(keywords) == 0 {
		return nil, errors.New("kugou: 歌词关键词为空")
	}

	var candidates []lyricCandidate
	var lastErr error
	for _, kw := range keywords {
		c, err := k.searchLyric(kw)
		if err == nil && len(c) > 0 {
			candidates = c
			break
		}
		if err != nil {
			lastErr = err
		}
	}
	if len(candidates) == 0 {
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, fmt.Errorf("kugou: 未找到「%s %s」的歌词", title, artist)
	}

	return k.fetchLyricFromCandidates(candidates)
}

// fetchLyricFromCandidates 从候选条目里下载歌词与翻译。
func (k *Kugou) fetchLyricFromCandidates(candidates []lyricCandidate) (*LyricResult, error) {
	result := &LyricResult{}
	// 优先官方推荐
	sort.SliceStable(candidates, func(i, j int) bool {
		return candidates[i].ProductFrom == "官方推荐歌词" &&
			candidates[j].ProductFrom != "官方推荐歌词"
	})

	for _, c := range candidates {
		if result.Lyrics == "" {
			if lrc, err := k.downloadLyric(c.ID, c.AccessKey, "lrc"); err == nil && lrc != "" {
				result.Lyrics = lrc
				result.Source = c.ProductFrom
			}
		}
		if result.KRC == "" {
			if krc, err := k.downloadLyric(c.ID, c.AccessKey, "krc"); err == nil && krc != "" {
				result.KRC = krc
			}
		}
		// 翻译歌词：transuid 指向另一个歌词条目
		if result.Translation == "" && c.TransUID != "" && c.TransUID != "0" {
			if t, err := k.downloadLyric(c.TransUID, c.AccessKey, "lrc"); err == nil && t != "" {
				result.Translation = t
			}
		}
		if result.Lyrics != "" && result.Translation != "" {
			break
		}
	}

	if result.Lyrics == "" && result.KRC == "" {
		return nil, errors.New("kugou: 未找到歌词")
	}
	return result, nil
}
