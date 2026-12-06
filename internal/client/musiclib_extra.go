package client

import (
	"fmt"
	"strings"
	"time"

	"github.com/guohuiyuan/music-lib/kugou"
	"github.com/guohuiyuan/music-lib/kuwo"
	"github.com/guohuiyuan/music-lib/migu"
	"github.com/guohuiyuan/music-lib/model"
	"github.com/guohuiyuan/music-lib/netease"
	"github.com/guohuiyuan/music-lib/qq"
	"github.com/guohuiyuan/music-lib/soda"
)

// musiclib_extra.go 提供 music-lib 已实现、但主适配层尚未暴露的能力：
//   - 平台链接解析（Parse / ParseAlbum / ParsePlaylist）
//   - 排行榜与热门（GetTopLists / GetTopListSongs / GetHotSongs）
//   - 动态音质枚举（ListQualityOptions）
//   - 用户/分类歌单（GetUserPlaylists / GetPlaylistCategories / GetCategoryPlaylists）
//   - VIP 检测（IsVipAccount，kugou/soda）
//   - 微信二维码登录（LoginWithWXQRCode，仅 qq）
//
// 全部 6 个平台（kugou/kuwo/migu/soda/netease/qq）都有对应实现；
// 个别平台不支持的能力在返回错误里说明（例如 kugou 的 VIP 检测需要有效 cookie）。

// ---------------------------------------------------------------- 链接解析

// ParseLink 解析一条平台歌曲 URL，返回对应 Song。
// 支持形如：
//
//	https://www.kugou.com/song/12345.html
//	https://y.qq.com/portal/player.html?songmid=003aVXmJ0DmQJw
//	...
//
// 解析后缓存进 songCache，使后续 GetSongURL / GetSongInfo 可用 ID 直接取链接。
func (m *MusicLib) ParseLink(link string) (*Song, error) {
	var s *model.Song
	var err error
	switch m.platform {
	case "kugou":
		s, err = kugou.Parse(link)
	case "kuwo":
		s, err = kuwo.Parse(link)
	case "migu":
		s, err = migu.Parse(link)
	case "soda":
		s, err = soda.Parse(link)
	case "netease":
		s, err = netease.Parse(link)
	case "qq":
		s, err = qq.Parse(link)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.songCache[s.ID] = *s
	m.mu.Unlock()
	out := mlSongToSong(*s, m.platform)
	return &out, nil
}

// ParseAlbumLink 解析一条平台专辑 URL，返回专辑信息与其全部歌曲。
func (m *MusicLib) ParseAlbumLink(link string) (*model.Playlist, []Song, error) {
	var pl *model.Playlist
	var songs []model.Song
	var err error
	switch m.platform {
	case "kugou":
		pl, songs, err = kugou.ParseAlbum(link)
	case "kuwo":
		pl, songs, err = kuwo.ParseAlbum(link)
	case "migu":
		pl, songs, err = migu.ParseAlbum(link)
	case "soda":
		pl, songs, err = soda.ParseAlbum(link)
	case "netease":
		pl, songs, err = netease.ParseAlbum(link)
	case "qq":
		pl, songs, err = qq.ParseAlbum(link)
	default:
		return nil, nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	if err != nil {
		return nil, nil, err
	}
	out := make([]Song, 0, len(songs))
	m.mu.Lock()
	for _, s := range songs {
		m.songCache[s.ID] = s
		out = append(out, mlSongToSong(s, m.platform))
	}
	m.mu.Unlock()
	return pl, out, nil
}

// ParsePlaylistLink 解析一条平台歌单 URL，返回歌单信息与其全部歌曲。
func (m *MusicLib) ParsePlaylistLink(link string) (*model.Playlist, []Song, error) {
	var pl *model.Playlist
	var songs []model.Song
	var err error
	switch m.platform {
	case "kugou":
		pl, songs, err = kugou.ParsePlaylist(link)
	case "kuwo":
		pl, songs, err = kuwo.ParsePlaylist(link)
	case "migu":
		pl, songs, err = migu.ParsePlaylist(link)
	case "soda":
		pl, songs, err = soda.ParsePlaylist(link)
	case "netease":
		pl, songs, err = netease.ParsePlaylist(link)
	case "qq":
		pl, songs, err = qq.ParsePlaylist(link)
	default:
		return nil, nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
	if err != nil {
		return nil, nil, err
	}
	out := make([]Song, 0, len(songs))
	m.mu.Lock()
	for _, s := range songs {
		m.songCache[s.ID] = s
		out = append(out, mlSongToSong(s, m.platform))
	}
	m.mu.Unlock()
	return pl, out, nil
}

// ---------------------------------------------------------------- 排行榜 / 热门

// GetTopLists 返回当前平台的排行榜目录（无 ID 的「列表」入口）。
func (m *MusicLib) GetTopLists() ([]model.TopList, error) {
	switch m.platform {
	case "kugou":
		return kugou.GetTopLists()
	case "kuwo":
		return kuwo.GetTopLists()
	case "migu":
		return migu.GetTopLists()
	case "soda":
		return soda.GetTopLists()
	case "netease":
		return netease.GetTopLists()
	case "qq":
		return qq.GetTopLists()
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
}

// GetTopListSongs 按榜单 ID 取榜单歌曲。
func (m *MusicLib) GetTopListSongs(topListID string) ([]Song, error) {
	var songs []model.Song
	var err error
	switch m.platform {
	case "kugou":
		songs, err = kugou.GetTopListSongs(topListID)
	case "kuwo":
		songs, err = kuwo.GetTopListSongs(topListID)
	case "migu":
		songs, err = migu.GetTopListSongs(topListID)
	case "soda":
		songs, err = soda.GetTopListSongs(topListID)
	case "netease":
		songs, err = netease.GetTopListSongs(topListID)
	case "qq":
		songs, err = qq.GetTopListSongs(topListID)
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

// GetHotSongs 取当前热门歌曲，limit<=0 时各平台默认 30。
func (m *MusicLib) GetHotSongs(limit int) ([]Song, error) {
	var songs []model.Song
	var err error
	switch m.platform {
	case "kugou":
		songs, err = kugou.GetHotSongs(limit)
	case "kuwo":
		songs, err = kuwo.GetHotSongs(limit)
	case "migu":
		songs, err = migu.GetHotSongs(limit)
	case "soda":
		songs, err = soda.GetHotSongs(limit)
	case "netease":
		songs, err = netease.GetHotSongs(limit)
	case "qq":
		songs, err = qq.GetHotSongs(limit)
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

// ---------------------------------------------------------------- 动态音质

// ListQualityOptions 返回当前平台实际可用的音质档位（含 label / format / vip 标记）。
// 供 CLI 在 -quality 校验与帮助信息中展示，替代硬编码列表。
func (m *MusicLib) ListQualityOptions() []model.AudioQualityOption {
	switch m.platform {
	case "kugou":
		return kugou.ListQualityOptions()
	case "kuwo":
		return kuwo.ListQualityOptions()
	case "migu":
		return migu.ListQualityOptions()
	case "soda":
		return soda.ListQualityOptions()
	case "netease":
		return netease.ListQualityOptions()
	case "qq":
		return qq.ListQualityOptions()
	default:
		return nil
	}
}

// QualityOptionsText 把 ListQualityOptions 渲染成一行（如 "128k / 320k / FLAC(Hi-Res)"）。
func QualityOptionsText(platform, cookie string) string {
	m := NewMusicLib(platform, cookie, "")
	opts := m.ListQualityOptions()
	if len(opts) == 0 {
		return ""
	}
	parts := make([]string, 0, len(opts))
	for _, o := range opts {
		label := strings.TrimSpace(o.Label)
		if label == "" {
			label = string(o.Value)
		}
		if o.VIP {
			label += "(VIP)"
		}
		parts = append(parts, label)
	}
	return strings.Join(parts, " / ")
}

// ---------------------------------------------------------------- 用户 / 分类歌单

// GetUserPlaylists 取当前登录账号的用户歌单（page 从 1 起；limit<=0 时默认 30）。
// 无 cookie 或平台不支持时返回错误。
func (m *MusicLib) GetUserPlaylists(page, limit int) ([]model.Playlist, error) {
	switch m.platform {
	case "kugou":
		return kugou.GetUserPlaylists(page, limit)
	case "kuwo":
		return kuwo.GetUserPlaylists(page, limit)
	case "migu":
		return migu.GetUserPlaylists(page, limit)
	case "soda":
		return soda.GetUserPlaylists(page, limit)
	case "netease":
		return netease.GetUserPlaylists(page, limit)
	case "qq":
		return qq.GetUserPlaylists(page, limit)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
}

// GetPlaylistCategories 取歌单分类目录（无 cookie 也能用）。
func (m *MusicLib) GetPlaylistCategories() ([]model.PlaylistCategory, error) {
	switch m.platform {
	case "kugou":
		return kugou.GetPlaylistCategories()
	case "kuwo":
		return kuwo.GetPlaylistCategories()
	case "migu":
		return migu.GetPlaylistCategories()
	case "soda":
		return soda.GetPlaylistCategories()
	case "netease":
		return netease.GetPlaylistCategories()
	case "qq":
		return qq.GetPlaylistCategories()
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
}

// GetCategoryPlaylists 取某分类下的歌单列表（page 从 1 起；limit<=0 时默认 30）。
func (m *MusicLib) GetCategoryPlaylists(categoryID string, page, limit int) ([]model.Playlist, error) {
	switch m.platform {
	case "kugou":
		return kugou.GetCategoryPlaylists(categoryID, page, limit)
	case "kuwo":
		return kuwo.GetCategoryPlaylists(categoryID, page, limit)
	case "migu":
		return migu.GetCategoryPlaylists(categoryID, page, limit)
	case "soda":
		return soda.GetCategoryPlaylists(categoryID, page, limit)
	case "netease":
		return netease.GetCategoryPlaylists(categoryID, page, limit)
	case "qq":
		return qq.GetCategoryPlaylists(categoryID, page, limit)
	default:
		return nil, fmt.Errorf("music-lib: 不支持的平台 %s", m.platform)
	}
}

// ---------------------------------------------------------------- VIP 检测

// IsVipAccount 检测当前 cookie 是否为 VIP 账号。
// 仅 kugou / soda 支持；其他平台返回 (false, 不支持) 错误。
// 无 cookie 时直接返回 false, nil（无需探测）。
func (m *MusicLib) IsVipAccount() (bool, error) {
	m.mu.Lock()
	cookie := m.cookie
	m.mu.Unlock()
	switch m.platform {
	case "kugou":
		if strings.TrimSpace(cookie) == "" {
			return false, nil
		}
		return kugou.New(cookie).IsVipAccount()
	case "soda":
		if strings.TrimSpace(cookie) == "" {
			return false, nil
		}
		return soda.New(cookie).IsVipAccount()
	default:
		return false, fmt.Errorf("music-lib: %s 暂不支持 VIP 检测", m.platform)
	}
}

// ---------------------------------------------------------------- 微信二维码登录（QQ）

// LoginWithWXQRCode 用「微信扫码」方式登录 QQ 音乐。
// 与 LoginWithQRCode（ptlogin2）不同：本函数走 qq.CreateWXQRLogin / CheckWXQRLogin，
// 生成的是微信风格二维码，对 ptlogin2 风控严的环境（云服务器、频繁登录）是条退路。
//
// qrWriter 非 nil 时写二维码 PNG；terminal=true 时终端渲染。
func (m *MusicLib) LoginWithWXQRCode(qrWriter interface{ Write([]byte) (int, error) }, timeout time.Duration) (string, error) {
	return m.loginWithQRType("wx", qrWriter, timeout)
}

// LoginWithQRType 按类型登录："" / "ptlogin2" 走默认，"wx" 走微信扫码。仅 qq 平台支持。
func (m *MusicLib) LoginWithQRType(loginType string, qrWriter interface{ Write([]byte) (int, error) }, timeout time.Duration) (string, error) {
	return m.loginWithQRType(loginType, qrWriter, timeout)
}

// loginWithQRType 是 LoginWithQRCode 与 LoginWithWXQRCode 共用的内部实现。
// loginType: "" | "ptlogin2" 走默认 ptlogin2；"wx" 走微信扫码。
func (m *MusicLib) loginWithQRType(loginType string, qrWriter interface{ Write([]byte) (int, error) }, timeout time.Duration) (string, error) {
	if m.platform != "qq" {
		return "", fmt.Errorf("music-lib: 微信扫码登录仅支持 qq 平台（当前 %s）", m.platform)
	}

	var session *model.QRLoginSession
	var err error
	if loginType == "wx" {
		session, err = qq.CreateWXQRLogin()
	} else {
		session, err = qq.CreateQRLogin()
	}
	if err != nil {
		return "", err
	}
	checker := qq.CheckQRLogin
	if loginType == "wx" {
		checker = qq.CheckWXQRLogin
	}

	info := &QRCodeInfo{Key: session.Key, URL: session.URL, Content: session.URL}
	if strings.HasPrefix(session.ImageURL, "data:image/png;base64,") {
		info.ImageBase64 = session.ImageURL
		info.Content = ""
	} else if strings.HasPrefix(session.ImageURL, "http") {
		info.Content = session.ImageURL
	}

	if qrWriter != nil {
		if png, perr := decodeQRImage(info); perr == nil && png != nil {
			qrWriter.Write(png)
		}
	}
	if qrWriter == nil {
		mode := ""
		if loginType == "wx" {
			mode = "微信"
		}
		fmt.Printf("请使用 %s %s扫码登录 QQ 音乐：\n", m.Name(), mode)
		if info.Content != "" {
			fmt.Println(RenderQR(*info))
		} else if info.ImageBase64 != "" {
			fmt.Println("（该平台的二维码是图片，无法在终端渲染 —— 请用 -qr-file <路径> 保存后扫码）")
		}
		if info.URL != "" {
			fmt.Println(info.URL)
		}
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		res, cerr := checker(info.Key)
		if cerr != nil {
			return "", cerr
		}
		switch res.Status {
		case model.QRLoginStatusSuccess:
			m.mu.Lock()
			m.cookie = res.Cookie
			m.mu.Unlock()
			return res.Cookie, nil
		case model.QRLoginStatusWaiting:
		case model.QRLoginStatusScanned:
			fmt.Println("已扫码，等待确认...")
		case model.QRLoginStatusExpired:
			return "", fmt.Errorf("%s: 二维码已过期，请重试", m.Name())
		case model.QRLoginStatusFailed:
			return "", fmt.Errorf("%s: 登录失败 %s", m.Name(), res.Message)
		}
		time.Sleep(2 * time.Second)
	}
	return "", fmt.Errorf("%s: 二维码登录超时", m.Name())
}
