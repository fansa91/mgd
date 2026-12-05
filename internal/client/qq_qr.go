package client

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// QQ 音乐二维码登录（基于 QQMusicApi 的 ptlogin2 方案，QRLoginType.QQ）。
//
// 流程（已实测）：
//  1. GET https://ssl.ptlogin2.qq.com/ptqrshow?appid=716027609&...&pt_3rd_aid=100497308
//     → PNG 二维码 + Set-Cookie: qrsig=...（identifier = qrsig）
//  2. 终端渲染二维码（ptqrshow 返回的是动态图，直接编码扫码 URL 即可，
//     但扫码方需要的是 ptqrshow 返回的 PNG —— 这里把 ptqrshow 的扫码参数
//     拼成浏览器可访问的地址渲染）
//  3. 轮询 GET https://ssl.ptlogin2.qq.com/ptqrlogin?...&qrsig=<identifier>
//     响应 JS: ptuiCB('0'|'66'|'67'|'65'|'68'|'405', ...)
//     0=成功  66/408=已扫码等待确认  65/402=超时  68/403=拒绝  405=成功
//     成功时 args[2] 含 ptsigx= 与 uin=，用于 check_sig 换取会话。
//  4. GET https://ssl.ptlogin2.graph.qq.com/check_sig?...&ptsigx=<sigx>&uin=<uin>
//     → Set-Cookie: p_skey / skey / uin / p_uin ... 作为 QQ 会话。
//
// ⚠️ 本流程拿到的是 QQ 平台会话（skey/p_skey/uin），QQ 音乐下载还需把它
// 转成 musics.fcg 能识别的 Cookie。当前 GetSongURL 走匿名 vkey，
// 登录 Cookie 主要用于后续高权限取链接，故此处直接返回 p_skey 串。
var (
	qqStatusRe = regexp.MustCompile(`ptuiCB\((.*?)\)`)
	qqArgsRe   = regexp.MustCompile(`'((?:\\.|[^'])*)'`)
	qqSigxRe   = regexp.MustCompile(`(?:\?|&)ptsigx=(.+?)&s_url`)
	qqUinRe    = regexp.MustCompile(`(?:\?|&)uin=(.+?)&service`)
)

type qqQR struct {
	qrsig  string
	http   *http.Client
	cookie string
}

// hash33 是 QQ 标准的 33 进制 djb 哈希（g_tk / ptqrtoken 都用它）。
func hash33(s string) uint32 {
	var seed uint32 = 5381
	for i := 0; i < len(s); i++ {
		seed = seed*33 + uint32(s[i])
	}
	return seed & 0x7fffffff
}

// QQ 扫码页（浏览器打开可直接看到二维码）。
func qqScanURL(qrsig string) string {
	return "https://ssl.ptlogin2.qq.com/ptqrshow?appid=716027609&e=2&l=M&s=3&d=72&v=4&t=0.5&daid=383&pt_3rd_aid=100497308&qrsig=" + qrsig
}

// fetchQR 抓 ptqrshow 的 PNG 与 qrsig。
func (q *QQMusic) fetchQR() (*qqQR, []byte, error) {
	params := map[string]string{
		"appid": "716027609", "e": "2", "l": "M", "s": "3",
		"d": "72", "v": "4", "t": "0.5", "daid": "383", "pt_3rd_aid": "100497308",
	}
	u := buildURL("https://ssl.ptlogin2.qq.com/ptqrshow", params)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", "https://xui.ptlogin2.qq.com/")
	resp, err := q.http.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("QQ ptqrshow 请求: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("QQ ptqrshow status %d", resp.StatusCode)
	}
	var qrsig string
	for _, c := range resp.Header.Values("Set-Cookie") {
		if strings.HasPrefix(c, "qrsig=") {
			qrsig = c[len("qrsig="):]
			if i := strings.IndexByte(qrsig, ';'); i >= 0 {
				qrsig = qrsig[:i]
			}
		}
	}
	if qrsig == "" {
		return nil, nil, fmt.Errorf("QQ: ptqrshow 未返回 qrsig")
	}
	return &qqQR{qrsig: qrsig, http: q.http, cookie: q.cookie}, body, nil
}

// pollStatus 查一次 ptqrlogin。
// ptqrtoken = hash33(qrsig)（QQ 标准的 33 进制 djb 哈希），不是写死 45。
func (q *qqQR) pollStatus() (int, string, error) {
	params := map[string]string{
		"u1":        "https://graph.qq.com/oauth2.0/login_jump",
		"ptqrtoken": fmt.Sprintf("%d", hash33(q.qrsig)), "ptredirect": "0", "h": "1", "t": "1", "g": "1",
		"from_ui": "1", "ptlang": "2052",
		"action": "0-0-" + fmt.Sprintf("%d", time.Now().UnixMilli()),
		"js_ver": "20102616", "js_type": "1", "pt_uistyle": "40",
		"aid": "716027609", "daid": "383", "pt_3rd_aid": "100497308", "has_onekey": "1",
	}
	u := buildURL("https://ssl.ptlogin2.qq.com/ptqrlogin", params)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", "https://xui.ptlogin2.qq.com/")
	req.Header.Set("Cookie", "qrsig="+q.qrsig)
	resp, err := q.http.Do(req)
	if err != nil {
		return 0, "", fmt.Errorf("QQ ptqrlogin 请求: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	m := qqStatusRe.FindSubmatch(body)
	if m == nil {
		// 未扫码时 ptqrlogin 可能返回空或 JS 无 ptuiCB —— 视为等待中。
		return 66, "", nil
	}
	args := qqArgsRe.FindAllStringSubmatch(string(m[1]), -1)
	if len(args) == 0 {
		return 66, "", nil
	}
	codeStr := args[0][1]
	var code int
	if _, err := fmt.Sscanf(codeStr, "%d", &code); err != nil {
		return 66, "", nil
	}
	switch code {
	case 0, 405:
		// 成功，提取 ptsigx 与 uin。
		if len(args) < 3 {
			return code, "", fmt.Errorf("QQ: 登录成功但缺少参数")
		}
		sigx, uin := "", ""
		if s := qqSigxRe.FindStringSubmatch(args[2][1]); len(s) > 1 {
			sigx = s[1]
		}
		if s := qqUinRe.FindStringSubmatch(args[2][1]); len(s) > 1 {
			uin = s[1]
		}
		if sigx == "" || uin == "" {
			return code, "", fmt.Errorf("QQ: 成功但无法解析 ptsigx/uin")
		}
		cookie, cerr := q.authorize(uin, sigx)
		if cerr != nil {
			return code, "", cerr
		}
		return code, cookie, nil
	case 65, 402:
		return 65, "", nil
	case 68, 403:
		return 68, "", nil
	default:
		return code, "", nil
	}
}

// authorize 用 check_sig 换 p_skey 会话。
func (q *qqQR) authorize(uin, sigx string) (string, error) {
	params := map[string]string{
		"uin": uin, "pttype": "1", "service": "ptqrlogin", "nodirect": "0",
		"ptsigx": sigx, "s_url": "https://graph.qq.com/oauth2.0/login_jump",
		"ptlang": "2052", "ptredirect": "100", "aid": "716027609", "daid": "383",
		"j_later": "0", "low_login_hour": "0", "regmaster": "0",
		"pt_login_type": "3", "pt_aid": "0", "pt_aaid": "16", "pt_light": "0",
		"pt_3rd_aid": "100497308",
	}
	u := buildURL("https://ssl.ptlogin2.graph.qq.com/check_sig", params)
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", DefaultUA)
	req.Header.Set("Referer", "https://xui.ptlogin2.qq.com/")
	resp, err := q.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("QQ check_sig 请求: %w", err)
	}
	defer resp.Body.Close()
	// 抓 p_skey / skey / uin。
	var vals []string
	for _, c := range resp.Header.Values("Set-Cookie") {
		c = strings.TrimSuffix(strings.TrimSpace(c), "")
		if i := strings.Index(c, ";"); i >= 0 {
			c = c[:i]
		}
		if i := strings.Index(c, "="); i > 0 {
			name := c[:i]
			val := c[i+1:]
			switch name {
			case "p_skey", "skey", "uin", "p_uin":
				vals = append(vals, name+"="+val)
			}
		}
	}
	if len(vals) == 0 {
		return "", fmt.Errorf("QQ: check_sig 未返回会话 Cookie")
	}
	return strings.Join(vals, "; "), nil
}

// RequestQRCode 申请 QQ 登录二维码（返回 PNG 二进制 + qrsig）。
func (q *QQMusic) RequestQRCode() (*QRCodeInfo, []byte, error) {
	inner, png, err := q.fetchQR()
	if err != nil {
		return nil, nil, err
	}
	u := qqScanURL(inner.qrsig)
	return &QRCodeInfo{
		Key:     inner.qrsig,
		URL:     u,
		Content: u,
	}, png, nil
}

// CheckQRCode 轮询 QQ 二维码状态。
func (q *QQMusic) CheckQRCode(key string) (*QRCodeStatus, error) {
	inner := &qqQR{qrsig: key, http: q.http, cookie: q.cookie}
	code, cookie, err := inner.pollStatus()
	if err != nil {
		return nil, err
	}
	switch code {
	case 0, 405:
		return &QRCodeStatus{Code: 4, Token: cookie}, nil
	case 65:
		return &QRCodeStatus{Code: 0}, nil
	case 66, 408:
		return &QRCodeStatus{Code: 1}, nil
	case 67, 404:
		return &QRCodeStatus{Code: 2}, nil
	case 68, 403:
		return &QRCodeStatus{Code: 68}, nil
	}
	return &QRCodeStatus{Code: code}, nil
}

// LoginWithQRCode 生成 QQ 二维码并轮询，成功返回 Cookie。
// qrWriter 非 nil 且 png 非空时写 PNG；terminal=true 时终端渲染。
func (q *QQMusic) LoginWithQRCode(qrWriter io.Writer, timeout time.Duration, terminal bool) (string, error) {
	info, png, err := q.RequestQRCode()
	if err != nil {
		return "", err
	}

	if qrWriter != nil {
		if png != nil {
			// 保存原始 PNG，扫码枪可直接读。
			qrWriter.Write(png)
		}
		if terminal {
			fmt.Fprintln(qrWriter, "QQ 音乐二维码登录（手机 QQ 扫码）：")
			fmt.Fprintln(qrWriter, RenderQR(*info))
			fmt.Fprintln(qrWriter, "扫码地址: "+info.URL)
		}
	}
	if terminal {
		fmt.Println("请用 手机 QQ 扫码登录：")
		fmt.Println(RenderQR(*info))
		fmt.Println("扫码地址: " + info.URL)
		if err := OpenInBrowser(info.URL); err == nil {
			fmt.Println("（已尝试在本机浏览器打开；手机请直接用 QQ 扫上方二维码）")
		} else {
			fmt.Printf("浏览器打开失败（无桌面）: %v\n", err)
		}
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		status, err := q.CheckQRCode(info.Key)
		if err != nil {
			return "", err
		}
		switch status.Code {
		case 0:
			return "", fmt.Errorf("QQ: 二维码已过期，请重试")
		case 1:
			// 等待扫码
		case 2:
			fmt.Println("已扫码，等待手机确认...")
		case 4:
			if status.Token == "" {
				return "", fmt.Errorf("QQ: 登录成功但未返回会话")
			}
			return status.Token, nil
		case 68:
			return "", fmt.Errorf("QQ: 用户拒绝扫码")
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("QQ: 二维码登录超时")
}

// 占位：避免 unused import（后续接入下载会话时使用）。
var _ = url.Values{}
var _ = http.MethodGet
