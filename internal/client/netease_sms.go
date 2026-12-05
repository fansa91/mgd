package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// 网易云短信验证码登录（基于 NeteaseCloudMusicApiEnhanced 的 login_cellphone + captcha_sent）。
//
// 已实测（明文 form 即可，无需 weapi 加密）：
//  1. GET  /api/cellphone/existence/check  body: cellphone=<ph>&countrycode=86
//     exist=-1 表示号码已注册、需验证码登录
//  2. POST /api/sms/captcha/sent  body: ctcode=86&secrete=music_middleuser_pclogin&cellphone=<ph>
//     成功 code=200；Set-Cookie 带 NMTID（后续 verify 要用）
//  3. POST /api/sms/captcha/verify  body: ctcode=86&cellphone=<ph>&captcha=<code>
//     成功 code=200
//  4. POST /api/w/login/cellphone  body: type=1&https=true&phone=<ph>&countrycode=86&captcha=<code>&remember=true
//     成功 code=200；Set-Cookie 带 NeteaseCloudMusicToken / NMTID / MUSIC_U 等 → 长效会话
//
// 关键：整条链路走 /api/* 明文 form（浏览器 UA + Referer + Origin），不加密。
type neteaseSMS struct {
	phone  string
	cookie string // 发短信后拿到的 NMTID 会话
	http   *http.Client
}

func (n *Netease) postForm(endpoint string, form map[string]string, cookie string) (map[string]interface{}, string, error) {
	u := n.baseURL + endpoint
	vals := url.Values{}
	for k, v := range form {
		vals.Set(k, v)
	}
	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(vals.Encode()))
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "https://music.163.com/login/")
	req.Header.Set("Origin", "https://music.163.com")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	resp, err := n.http.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("请求 %s: %w", endpoint, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("%s status %d: %s", endpoint, resp.StatusCode, string(body))
	}
	var out map[string]interface{}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, "", fmt.Errorf("解析 %s 响应: %w (%s)", endpoint, err, string(body))
	}
	// 合并 Set-Cookie（保留已带 cookie + 响应里新增的）。
	cookieOut := cookie
	for _, c := range resp.Header.Values("Set-Cookie") {
		c = strings.TrimSpace(c)
		if i := strings.Index(c, ";"); i >= 0 {
			c = c[:i]
		}
		cookieOut = appendCookie(cookieOut, c)
	}
	return out, cookieOut, nil
}

// appendCookie 把单个 k=v 合并进 cookie 串（同名覆盖）。
func appendCookie(cookie, kv string) string {
	if kv == "" {
		return cookie
	}
	parts := strings.Split(kv, "=")
	if len(parts) < 2 {
		return cookie
	}
	key := parts[0]
	val := strings.Trim(strings.Join(parts[1:], "="), " ")
	if strings.TrimSpace(cookie) == "" {
		return kv
	}
	// 去掉同名旧值
	entries := strings.Split(cookie, ";")
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		e = strings.TrimSpace(e)
		if idx := strings.Index(e, "="); idx >= 0 && e[:idx] == key {
			continue
		}
		if e != "" {
			out = append(out, e)
		}
	}
	out = append(out, key+"="+val)
	return strings.Join(out, "; ")
}

// CheckPhone 检查手机号能否走验证码登录（existence/check 的 code==200 即可；
// exist 字段实测为 -1，并非"未注册"语义，不能据此拒绝）。
func (n *Netease) CheckPhone(phone string) (bool, error) {
	out, _, err := n.postForm("/api/cellphone/existence/check", map[string]string{
		"cellphone":   phone,
		"countrycode": "86",
	}, n.cookie)
	if err != nil {
		return false, err
	}
	if c, ok := out["code"].(float64); ok && c != 200 {
		return false, fmt.Errorf("网易云: 手机号 %s 检查失败 (code=%v)", phone, c)
	}
	return true, nil
}

// Cookie 返回当前会话 cookie（SendSms 后会有 NMTID）。
func (n *Netease) Cookie() string { return n.cookie }

// SetCookie 设置会话 cookie（登录分两步时，发码后把 NMTID 存下）。
func (n *Netease) SetCookie(c string) { n.cookie = c }

// SendSmsCodeOnly 只发短信（两步登录的第一步），并把 NMTID 会话存到 n.cookie。
func (n *Netease) SendSmsCodeOnly(phone string) error {
	cookie, err := n.SendSms(phone, n.cookie)
	if err != nil {
		return err
	}
	n.cookie = cookie // 记下 NMTID，下一步 verify + login 复用
	return nil
}

// SendSms 发送短信验证码，返回带 NMTID 的会话 cookie。
func (n *Netease) SendSms(phone, sessionCookie string) (string, error) {
	out, cookie, err := n.postForm("/api/sms/captcha/sent", map[string]string{
		"ctcode":    "86",
		"secrete":   "music_middleuser_pclogin",
		"cellphone": phone,
	}, sessionCookie)
	if err != nil {
		return "", err
	}
	code, _ := out["code"].(float64)
	if code != 200 {
		return "", fmt.Errorf("网易云: 发送验证码失败 (code=%v)", code)
	}
	return cookie, nil
}

// LoginWithSms 用短信验证码完成登录，返回长效 Cookie 串。
func (n *Netease) LoginWithSms(phone, code, sessionCookie string) (string, error) {
	// 校验验证码
	out, cookie, err := n.postForm("/api/sms/captcha/verify", map[string]string{
		"ctcode":    "86",
		"cellphone": phone,
		"captcha":   code,
	}, sessionCookie)
	if err != nil {
		return "", err
	}
	if v, ok := out["code"].(float64); ok && v != 200 {
		return "", fmt.Errorf("网易云: 验证码校验失败 (code=%v, msg=%v)", v, out["message"])
	}
	// 登录
	out, cookie, err = n.postForm("/api/w/login/cellphone", map[string]string{
		"type":          "1",
		"https":         "true",
		"phone":         phone,
		"countrycode":   "86",
		"captcha":       code,
		"remember":      "true",
		"secureCaptcha": "",
	}, cookie)
	if err != nil {
		return "", err
	}
	if c, ok := out["code"].(float64); ok && c != 200 {
		return "", fmt.Errorf("网易云: 登录失败 (code=%v, msg=%v)", c, out["message"])
	}
	if cookie == "" {
		return "", fmt.Errorf("网易云: 登录成功但未返回 Cookie")
	}
	return cookie, nil
}

var _ = strings.TrimSpace
