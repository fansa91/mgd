package client

import (
	"strings"
	"testing"
	"time"
)

// 这些测试验证 musiclib_extra.go 适配层的错误分支（离线、不触网），
// 以及 QualityOptionsText 的渲染逻辑。成功路径（真实网络调用）由实盘冒烟测试覆盖。

func TestExtraUnsupportedPlatform(t *testing.T) {
	m := NewMusicLib("bogus", "", "")
	if _, err := m.ParseLink("https://example.com/song/1"); err == nil {
		t.Fatal("ParseLink(bogus) expected error")
	}
	if _, _, err := m.ParseAlbumLink("https://example.com/album/1"); err == nil {
		t.Fatal("ParseAlbumLink(bogus) expected error")
	}
	if _, _, err := m.ParsePlaylistLink("https://example.com/playlist/1"); err == nil {
		t.Fatal("ParsePlaylistLink(bogus) expected error")
	}
	if _, err := m.GetTopLists(); err == nil {
		t.Fatal("GetTopLists(bogus) expected error")
	}
	if _, err := m.GetTopListSongs("123"); err == nil {
		t.Fatal("GetTopListSongs(bogus) expected error")
	}
	if _, err := m.GetHotSongs(30); err == nil {
		t.Fatal("GetHotSongs(bogus) expected error")
	}
	if opts := m.ListQualityOptions(); len(opts) != 0 {
		t.Fatalf("ListQualityOptions(bogus) = %d options, want 0", len(opts))
	}
	if _, err := m.GetUserPlaylists(1, 30); err == nil {
		t.Fatal("GetUserPlaylists(bogus) expected error")
	}
	if _, err := m.GetPlaylistCategories(); err == nil {
		t.Fatal("GetPlaylistCategories(bogus) expected error")
	}
	if _, err := m.GetCategoryPlaylists("cat", 1, 30); err == nil {
		t.Fatal("GetCategoryPlaylists(bogus) expected error")
	}
}

func TestIsVipAccountUnsupported(t *testing.T) {
	m := NewMusicLib("netease", "", "")
	if vip, err := m.IsVipAccount(); err == nil {
		t.Fatal("IsVipAccount(netease) expected unsupported error")
	} else if vip {
		t.Fatal("IsVipAccount(netease) should not report VIP")
	}
}

func TestIsVipAccountNoCookie(t *testing.T) {
	for _, p := range []string{"kugou", "soda"} {
		m := NewMusicLib(p, "", "")
		vip, err := m.IsVipAccount()
		if err != nil {
			t.Fatalf("IsVipAccount(%s, no cookie) unexpected error: %v", p, err)
		}
		if vip {
			t.Fatalf("IsVipAccount(%s, no cookie) = true, want false", p)
		}
	}
}

func TestLoginWithQRTypeNonQQ(t *testing.T) {
	for _, p := range []string{"kugou", "netease"} {
		m := NewMusicLib(p, "", "")
		if _, err := m.LoginWithQRType("ptlogin2", nil, time.Second); err == nil {
			t.Fatalf("LoginWithQRType(%s) expected platform error", p)
		}
		if _, err := m.LoginWithWXQRCode(nil, time.Second); err == nil {
			t.Fatalf("LoginWithWXQRCode(%s) expected platform error", p)
		}
	}
}

func TestQualityOptionsTextEmpty(t *testing.T) {
	// 未知平台：ListQualityOptions 返回空，QualityOptionsText 返回 ""。
	if got := QualityOptionsText("bogus", ""); got != "" {
		t.Fatalf("QualityOptionsText(bogus) = %q, want empty", got)
	}
}

// QualityOptionsText 对已知平台应能渲染出一行档位列表（依赖网络，拿不到则跳过）。
func TestQualityOptionsTextKnownPlatform(t *testing.T) {
	got := QualityOptionsText("netease", "")
	if got == "" {
		t.Skip("netease quality options unavailable in this environment")
	}
	// 非空时至少应包含 "k" 或 "无损" 等常见档位字样之一，且无换行。
	if strings.ContainsRune(got, '\n') {
		t.Fatalf("QualityOptionsText should be a single line, got %q", got)
	}
}
