package client

import (
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

// proxy.go 负责把 -proxy 命令行参数（以及将来的 config.proxyURL）真正接到
// 出网请求上。
//
// 为什么走「环境变量 + 显式 transport」两条路：
//   - 我们自己的客户端（Kugou / Netease / QQMusic / MVClient / downloader）都是
//     直接 new 的 http.Client，可以显式挂 Transport，行为确定。
//   - music-lib 内部的 utils.Get/Post 用一个包级 defaultClient（未导出），
//     各平台还各自 new http.Client，都没有暴露注入点。但 Go 的
//     http.DefaultTransport 默认带 Proxy: ProxyFromEnvironment，而
//     Transport 为 nil 的 http.Client 正走 DefaultTransport ——
//     所以设好 HTTP_PROXY/HTTPS_PROXY 环境变量，music-lib 的请求也会走代理。
//
// 注意：http.ProxyFromEnvironment 内部用 sync.Once 缓存，只在第一次使用时读环境。
// 所以必须在任何网络请求之前调用 SetProcessProxy（main() 里必须放在最前面）。

// ParseProxyURL 解析代理地址，接受 http/https/socks5 协议，也接受省略协议的形式
// （省略时按 http 处理，写成 127.0.0.1:7890 这种最常见的写法）。
// 返回 nil 表示未配置代理（入参为空）。
func ParseProxyURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("无效代理地址 %q: %w", raw, err)
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("不支持的代理协议 %q（支持 http/https/socks5，来自 %q）", u.Scheme, raw)
	}
	if u.Host == "" {
		return nil, fmt.Errorf("代理地址缺少主机: %q", raw)
	}
	return u, nil
}

// NewHTTPClient 创建带超时的 http.Client；u 非空时挂上代理 transport。
//
// 直接构造 Transport 而不是 Clone DefaultTransport：项目里客户端都是
// 每次新建的，不共享连接池，裸构造更简单也避免继承 DefaultTransport 的
// 其它默认值。
func NewHTTPClient(timeout time.Duration, u *url.URL) *http.Client {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	hc := &http.Client{Timeout: timeout}
	if u != nil {
		hc.Transport = &http.Transport{Proxy: http.ProxyURL(u)}
	}
	return hc
}

// SetProcessProxy 把代理写进进程环境变量，覆盖 Go 默认出网路径。
//
// 必须在任何 HTTP 请求之前调用（见文件头说明）。NO_PROXY 一并清空，
// 避免用户机器上残留的 NO_PROXY 把目标域名意外排除在代理之外。
func SetProcessProxy(u *url.URL) {
	if u == nil {
		return
	}
	// 包级变量先落：musiclib.go 里的 mlHTTPClient() 读它，
	// 用来给绕过 music-lib 的手写请求（kuwo/soda/qq 直链）挂代理。
	processProxy = u
	_ = os.Setenv("HTTP_PROXY", u.String())
	_ = os.Setenv("HTTPS_PROXY", u.String())
	_ = os.Setenv("ALL_PROXY", u.String())
	// 小写也要设：某些运行时不看大写。
	_ = os.Setenv("http_proxy", u.String())
	_ = os.Setenv("https_proxy", u.String())
	_ = os.Setenv("all_proxy", u.String())
	_ = os.Setenv("NO_PROXY", "")
	_ = os.Setenv("no_proxy", "")
}

// ProxyString 返回用于日志展示的代理描述（不包含密码）。
func ProxyString(u *url.URL) string {
	if u == nil {
		return ""
	}
	safe := *u
	if safe.User != nil {
		safe.User = url.User("***")
	}
	return safe.String()
}
