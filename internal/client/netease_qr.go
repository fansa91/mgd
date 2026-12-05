package client

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 网易云二维码登录（基于 NeteaseCloudMusicApiEnhanced 的 login_qr_* 模块）。
//
// 流程（已实测）：
//  1. POST /api/login/qrcode/unikey  body: type=3  → {unikey}
//  2. 扫码地址: https://music.163.com/login?codekey=<unikey>
//     （手机端也可用此 URL 直接打开；终端渲染二维码供手机扫）
//  3. 轮询 POST /api/login/qrcode/client/login  body: key=<unikey>&type=3
//     code=801 等待扫码 / code=200 成功（返回 Cookie 头）
//  4. POST /api/login/token/refresh  → 刷新出长效登录态（Cookie 头）
//
// 关键点：/api/* 走明文 form 表单即可（实测无需 weapi 加密）；
// 登录成功与刷新后都要抓 Set-Cookie 头，作为后续下载用的会话。
type neteaseQR struct {
	key    string
	http   *http.Client
	cookie string
}

func (n *Netease) startQR() (*neteaseQR, error) {
	u := n.baseURL + "/api/login/qrcode/unikey"
	form := url.Values{"type": {"3"}}
	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "https://music.163.com/login/")
	req.Header.Set("Origin", "https://music.163.com")
	if n.cookie != "" {
		req.Header.Set("Cookie", n.cookie)
	}
	resp, err := n.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("网易云 unikey 请求: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("网易云 unikey status %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		Code   int    `json:"code"`
		Unikey string `json:"unikey"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("解析 unikey 响应: %w (%s)", err, string(body))
	}
	if out.Unikey == "" {
		return nil, fmt.Errorf("网易云: 未返回 unikey (code=%d)", out.Code)
	}
	return &neteaseQR{
		key:    out.Unikey,
		http:   n.http,
		cookie: n.cookie,
	}, nil
}

// qrURL 是扫码地址。
func (q *neteaseQR) qrURL() string {
	return "https://music.163.com/login?codekey=" + q.key
}

// pollStatus 查询扫码状态。返回 (code, cookie, err)。
func (q *neteaseQR) pollStatus() (int, string, error) {
	u := "https://music.163.com/api/login/qrcode/client/login"
	form := url.Values{"key": {q.key}, "type": {"3"}}
	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(form.Encode()))
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "https://music.163.com/login/")
	req.Header.Set("Origin", "https://music.163.com")
	resp, err := q.http.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("网易云 扫码轮询: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return 0, "", fmt.Errorf("网易云 扫码轮询 status %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return 0, "", fmt.Errorf("解析扫码状态: %w (%s)", err, string(body))
	}
	// 成功时 Cookie 在响应头里。
	cookie := strings.Join(resp.Header.Values("Set-Cookie"), "; ")
	return out.Code, cookie, nil
}

// refresh 刷新登录态，返回长效 Cookie 串。
func (q *neteaseQR) refresh() (string, error) {
	u := "https://music.163.com/api/login/token/refresh"
	req, err := http.NewRequest(http.MethodPost, u, strings.NewReader(""))
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Referer", "https://music.163.com/login/")
	if q.cookie != "" {
		req.Header.Set("Cookie", q.cookie)
	}
	resp, err := q.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("网易云 token 刷新: %w", err)
	}
	defer resp.Body.Close()
	cookies := resp.Header.Values("Set-Cookie")
	if len(cookies) == 0 {
		return "", fmt.Errorf("网易云: token 刷新未返回 Cookie")
	}
	return strings.Join(cookies, "; "), nil
}

// RequestQRCode 申请网易云登录二维码。
func (n *Netease) RequestQRCode() (*QRCodeInfo, error) {
	q, err := n.startQR()
	if err != nil {
		return nil, err
	}
	u := q.qrURL()
	return &QRCodeInfo{
		Key:     q.key,
		URL:     u,
		Content: u,
	}, nil
}

// CheckQRCode 轮询网易云二维码状态。
func (n *Netease) CheckQRCode(key string) (*QRCodeStatus, error) {
	q := &neteaseQR{key: key, http: n.http, cookie: n.cookie}
	code, cookie, err := q.pollStatus()
	if err != nil {
		return nil, err
	}
	switch code {
	case 200:
		// 扫码成功，刷新出长效 Cookie。
		refreshed, rerr := q.refresh()
		if rerr != nil {
			// 即便刷新失败，先用扫码阶段拿到的 Cookie。
			if cookie != "" {
				_ = cookie
			}
		}
		if cookie != "" {
			refreshed = cookie
		}
		return &QRCodeStatus{Code: 4, Token: refreshed}, nil
	case 801:
		return &QRCodeStatus{Code: 1}, nil // 等待扫码
	case 800:
		return &QRCodeStatus{Code: 0}, nil // 二维码不存在/过期
	}
	return &QRCodeStatus{Code: code}, nil
}

// LoginWithQRCode 生成网易云二维码并轮询，成功返回 Cookie 串。
// 行为：
//   - qrWriter != nil 时，把可扫的 PNG 二维码写进该 writer（配 -qr-file）；
//   - qrWriter == nil 时，在标准输出渲染终端块字符二维码。
//
// 两种模式互斥，与酷狗一致。
func (n *Netease) LoginWithQRCode(qrWriter io.Writer, timeout time.Duration, terminal bool) (string, error) {
	info, err := n.RequestQRCode()
	if err != nil {
		return "", err
	}

	if qrWriter != nil {
		// 写可扫的 PNG（从扫码 URL 生成），扫码枪 / 手机相册都能读。
		png, perr := QRCodePNG(info.Content)
		if perr == nil && png != nil {
			qrWriter.Write(png)
		}
		fmt.Fprintf(qrWriter, "\n扫码地址: %s\n", info.URL)
	}

	if terminal {
		fmt.Println("请用 网易云音乐 App、手机或电脑浏览器 扫码登录：")
		fmt.Println(RenderQR(*info))
		fmt.Println(info.URL)
		// 浏览器模式：自动打开登录页（无桌面则失败，回退到打印的链接）。
		if err := OpenInBrowser(info.URL); err == nil {
			fmt.Println("（已尝试在本机浏览器打开登录页；无桌面环境请手动复制上方链接）")
		} else {
			fmt.Printf("请复制链接在浏览器打开: %s\n", info.URL)
		}
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := n.CheckQRCode(info.Key)
		if err != nil {
			return "", err
		}
		switch status.Code {
		case 0:
			return "", fmt.Errorf("网易云: 二维码已过期，请重试")
		case 1:
			// 等待扫码
		case 4:
			if status.Token == "" {
				return "", fmt.Errorf("网易云: 登录成功但未返回 Cookie")
			}
			return status.Token, nil
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("网易云: 二维码登录超时")
}
