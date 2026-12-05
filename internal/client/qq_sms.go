package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// QQ 音乐手机验证码登录（基于 QQMusicApi send_authcode + phone_authorize）。
//
// 走 u.y.qq.com/cgi-bin/musics.fcg（zzc_sign 签名，和 vkey 同一接口），
// 不碰 ssl.ptlogin2.qq.com —— 因此不受 ptlogin2 的 IP 风控影响。
//
// 流程：
//  1. POST musics.fcg  module=music.login.LoginServer method=SendPhoneAuthCode
//     comm: {tmeLoginMethod:3}
//     param: {tmeAppid:"qqmusic", areaCode:"86", phoneNo:"<手机号>"}
//     成功 code=0；code=20276 需滑块 / 100001 太频繁
//  2. POST musics.fcg  module=music.login.LoginServer method=Login
//     comm: {tmeLoginMethod:3, tmeLoginType:0}
//     param: {phoneNo:"<手机号>", code:"<验证码>", loginMode:1}
//     成功返回 data 里带 openid/access_token/refresh_token 等 → 组成登录 Cookie。
//
// 注：手机号可直接明文 phoneNo 传（不需要 encryptedPhoneNo，那条是给已加密场景）。
type qqLoginResp struct {
	Code int    `json:"code"`
	Msg  string `json:"msg"`
	Req0 struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data struct {
			OpenID       string `json:"openid"`
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			ExpiredIn    int    `json:"expired_in"`
			MusicID      int    `json:"musicid"`
			StrMusicID   string `json:"str_musicid"`
			MusicKey     string `json:"musickey"`
			UnionID      string `json:"unionid"`
			RefreshKey   string `json:"refresh_key"`
			SecurityURL  string `json:"securityURL"`
		} `json:"data"`
	} `json:"req_0"`
}

// qqCGIPost 走 musics.fcg + zzc 签名发一个 LoginServer 调用。
// commExtra / paramJSON 手动构造（键顺序需与 Python 一致）。
func (q *QQMusic) qqCGIPost(method, commJSON, paramJSON string) (*qqLoginResp, error) {
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)

	// comm 手动构造，键顺序：ct,cv,platform,chid,uin,g_tk,g_tk_new_20200303,format,inCharset,outCharset,notice,need_new_code + 额外
	comm := `{"ct":24,"cv":4747474,"platform":"yqq.json","chid":"0","uin":"","g_tk":5381,"g_tk_new_20200303":5381,"format":"json","inCharset":"utf-8","outCharset":"utf-8","notice":0,"need_new_code":1`
	if commJSON != "" {
		// commJSON 是额外字段的 JSON（无首尾大括号），拼进 comm 尾部。
		comm = comm + "," + commJSON + `}`
	} else {
		comm = comm + `}`
	}
	req0 := `{"module":"music.login.LoginServer","method":"` + method + `","param":` + paramJSON + `}`
	payload := `{"comm":` + comm + `,"req_0":` + req0 + `}`

	sign := zzcSign(payload)
	vkeyURL := "https://u.y.qq.com/cgi-bin/musics.fcg?_=" + ts + "&sign=" + sign

	req, err := http.NewRequest(http.MethodPost, vkeyURL, strings.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "QQMusic 20090008(android 15)")
	req.Header.Set("Referer", "https://y.qq.com/")
	req.Header.Set("Content-Type", "application/json")
	if q.cookie != "" {
		req.Header.Set("Cookie", q.cookie)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("QQ 登录请求: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("QQ 登录 status %d: %s", resp.StatusCode, string(body))
	}
	var parsed qqLoginResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 QQ 登录响应: %w (%s)", err, string(body))
	}
	return &parsed, nil
}

// SendAuthCode 发送 QQ 音乐手机验证码。
func (q *QQMusic) SendAuthCode(phone string) error {
	param := `{"tmeAppid":"qqmusic","areaCode":"86","phoneNo":"` + phone + `"}`
	r, err := q.qqCGIPost("SendPhoneAuthCode", `"tmeLoginMethod":3`, param)
	if err != nil {
		return err
	}
	c := r.Req0.Code
	switch c {
	case 0:
		return nil
	case 20276:
		if r.Req0.Data.SecurityURL != "" {
			return fmt.Errorf("QQ: 发送验证码需滑块验证，请打开: %s", r.Req0.Data.SecurityURL)
		}
		return fmt.Errorf("QQ: 发送验证码需滑块验证（未返回 securityURL）")
	case 100001:
		return fmt.Errorf("QQ: 请求过于频繁，请稍后再试")
	case 20271:
		return fmt.Errorf("QQ: 验证码错误")
	case 20272, 20274:
		return fmt.Errorf("QQ: 账号绑定异常/缺失")
	case 20450:
		return fmt.Errorf("QQ: 账号已被封禁")
	default:
		return fmt.Errorf("QQ: 发送验证码失败 (code=%d, msg=%s)", c, r.Req0.Msg)
	}
}

// AuthorizeByCode 用手机验证码完成 QQ 音乐登录，返回登录 Cookie 串。
func (q *QQMusic) AuthorizeByCode(phone, code string) (string, error) {
	param := `{"phoneNo":"` + phone + `","code":"` + code + `","loginMode":1}`
	r, err := q.qqCGIPost("Login", `"tmeLoginMethod":3,"tmeLoginType":0`, param)
	if err != nil {
		return "", err
	}
	c := r.Req0.Code
	if c != 0 {
		switch c {
		case 20271:
			return "", fmt.Errorf("QQ: 验证码错误 (code=20271)")
		case 1000, 104401, 104400:
			return "", fmt.Errorf("QQ: 登录态已失效 (code=%d)", c)
		}
		return "", fmt.Errorf("QQ: 登录失败 (code=%d, msg=%s)", c, r.Req0.Msg)
	}
	d := r.Req0.Data
	// 组成会话 Cookie：QQ 音乐各接口靠这些 cookie 识别登录态。
	parts := make([]string, 0, 6)
	if d.OpenID != "" {
		parts = append(parts, "qqmusic_openid="+d.OpenID)
	}
	if d.AccessToken != "" {
		parts = append(parts, "qqmusic_access_token="+d.AccessToken)
	}
	if d.RefreshToken != "" {
		parts = append(parts, "qqmusic_refresh_token="+d.RefreshToken)
	}
	if d.MusicID != 0 {
		parts = append(parts, fmt.Sprintf("qqmusic_uin=%d", d.MusicID))
	}
	if d.StrMusicID != "" {
		parts = append(parts, "qqmusic_str_musicid="+d.StrMusicID)
	}
	if d.MusicKey != "" {
		parts = append(parts, "qqmusic_key="+d.MusicKey)
	}
	if len(parts) == 0 {
		return "", fmt.Errorf("QQ: 登录成功但响应缺少会话字段")
	}
	return strings.Join(parts, "; "), nil
}

// Cookie 返回当前 QQ 会话 cookie。
func (q *QQMusic) Cookie() string { return q.cookie }

// SetCookie 设置 QQ 会话 cookie。
func (q *QQMusic) SetCookie(c string) { q.cookie = c }
