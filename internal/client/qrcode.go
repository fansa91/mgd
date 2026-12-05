package client

import (
	"fmt"

	qrcode "github.com/skip2/go-qrcode"
)

// QRCodeInfo 描述一次二维码登录会话，供各平台（酷狗/QQ/网易云）的二维码登录共用。
//
// 注意：酷狗端此前已有一份同名的 QRCodeInfo（在 kugou.go 中）。为不破坏已有
// 酷狗逻辑，本类型命名为 QRCodeInfo 放在公共位置；酷狗侧的会迁移到此处，
// 避免命名冲突。
type QRCodeInfo struct {
	// Key 是轮询用标识（酷狗的 qrcode、网易云的 unikey、QQ 的 qrsig、微信的 uuid）。
	Key string
	// URL 是浏览器可直接访问的扫码地址（酷狗/网易云）。QQ/微信是动态二维码，没有固定 URL。
	URL string
	// ImageBase64 是服务端直接返回的二维码图片（data:image/png;base64,... 或纯 base64）。
	// 非空时直接解码写文件；为空时从 URL 生成。
	ImageBase64 string
	// Content 是要编码成二维码的文本（URL 或自定义 payload）。ImageBase64 为空时使用。
	Content string
}

// TerminalQR 把 URL 渲染成终端可扫的半高块字符二维码（▀ ▄ █ 2:1）。
// 使用 skip2/go-qrcode，零外部依赖（纯 Go 实现）。
//
// 渲染尺寸：一个二维码单元 = 1 字符宽 2 行高（块字符占半格），
// 典型 33×33 矩阵渲染成约 41 列 × 17 行，终端扫码枪/手机均可识别。
func TerminalQR(content string) string {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return fmt.Sprintf("（二维码渲染失败: %v）\n  请访问: %s", err, content)
	}
	return q.ToSmallString(false)
}

// QRCodePNG 把内容编码成可扫的 PNG（256×256，纠错级别 M）。
// 供 -qr-file 写图片二维码（扫码枪 / 手机相册可直接读）。
func QRCodePNG(content string) ([]byte, error) {
	q, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return nil, fmt.Errorf("编码二维码失败: %w", err)
	}
	return q.PNG(256)
}

// RenderQR 把 QRCodeInfo 渲染成终端字符串。
//
// 优先用 Content（URL/payload）生成；其次用 ImageBase64 解码（酷狗服务端直接给图，
// 无法再二次编码，只能保存文件）。这里对 ImageBase64 只返回提示语，
// 调用方自行决定写文件还是打 URL。
func RenderQR(info QRCodeInfo) string {
	if info.Content != "" {
		return TerminalQR(info.Content)
	}
	if info.URL != "" {
		return TerminalQR(info.URL)
	}
	if info.ImageBase64 != "" {
		return "（此平台返回二进制二维码图，请用 -qr-file 保存后扫码）\n"
	}
	return "（无二维码内容可渲染）"
}
