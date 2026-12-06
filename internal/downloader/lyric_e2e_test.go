package downloader

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mgd/internal/client"
	"mgd/internal/id3"
)

// -lyric / lyric:true 这条链路此前只有「提示文案」级别的测试：
// 子进程跑一遍二进制、grep 一下有没有吐提示。没有任何测试真的把
// 一首带歌词的歌下下来，再打开文件看歌词写没写进去 —— 而
// internal/id3 整个包一个测试都没有，它是歌词落盘的唯一实现。
//
// 这里用本地 httptest 喂一个最小 mp3，端到端跑到落盘为止：
// 下载 → 写标签 → 原子改名 → .lrc 边车，全程不碰外网
// （这台机器的平台账号都拿不到直链，测不了真实音源）。

// minimalMP3 是一个带合法 MPEG 帧头的最小音频，够标签器嵌入。
func minimalMP3() []byte {
	hdr := []byte{0xFF, 0xFB, 0x90, 0x00}
	return append(hdr, make([]byte, 417)...)
}

func serveSongFile(t *testing.T) (*client.Song, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(minimalMP3())
	}))
	t.Cleanup(srv.Close)

	song := client.Song{
		Platform:    "test",
		ID:          "test-1",
		Title:       "海阔天空",
		Artist:      "BEYOND",
		Album:       "乐与怒",
		URL:         srv.URL + "/song.mp3",
		Lyrics:      "[00:01.00]今天我 寒夜里看雪飘过\n[00:05.00]怀着冷却了的心窝跳远方\n",
		KRC:         "[00:01.00]<0,500>今天<500,400>我\n",
		SaveLRCFile: true,
	}
	return &song, srv.URL
}

// 下载后文件里的歌词字段必须是完整的同步歌词，
// 不是空、不是半截 —— 早年的 lyricsFrame 漏写 BOM、
// 用 1 字节描述符结束符，写进去的歌词在播放器里全是乱码，
// 而程序一声不吭。这个测试就是用来接住那类回归的。
func TestDownloadWritesLyricsIntoTag(t *testing.T) {
	song, _ := serveSongFile(t)
	dir := t.TempDir()

	d := New(client.DefaultTimeout, 1, "{artist} - {title}")
	path, err := d.Download(*song, dir)
	if err != nil {
		t.Fatalf("下载失败: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	tag, err := id3.ParseID3(data)
	if err != nil {
		t.Fatalf("读回标签失败: %v", err)
	}
	if tag.Title != song.Title || tag.Artist != song.Artist {
		t.Errorf("基础字段丢失: title=%q artist=%q", tag.Title, tag.Artist)
	}
	if tag.Lyrics != song.Lyrics {
		t.Errorf("文件里的歌词与期望不一致:\n 期望 %q\n 实际 %q", song.Lyrics, tag.Lyrics)
	}
}

// &#8976;车文件必须与音频「同名不同扩展名」，不能是「名字+.lrc」
// 那样会同时存在 xxx.mp3.lrc 和 xxx.lrc 两种形态，播放器只认后者。
func TestDownloadLRCNameMatchesAudioBase(t *testing.T) {
	song, _ := serveSongFile(t)
	dir := t.TempDir()
	d := New(client.DefaultTimeout, 1, "{artist} - {title}")
	path, err := d.Download(*song, dir)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSuffix(path, filepath.Ext(path)) + ".lrc"
	if _, err := os.Stat(want); err != nil {
		t.Errorf("边车应为 %s: %v\n实际文件: %v", filepath.Base(want), err, listDir(dir))
	}
	if _, err := os.Stat(path + ".lrc"); !os.IsNotExist(err) {
		t.Errorf("不该出现追加型命名 %q", filepath.Base(path)+".lrc")
	}
}

func listDir(dir string) []string {
	entries, _ := os.ReadDir(dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// .lrc 边车只在 SaveLRCFile 为真时出现，内容是逐字 KRC。
// 默认 false 是「歌词只进标签」的关键 —— 用户没要边车却多一个
// 文件，比少一个更烦。
func TestDownloadLRCCarriagehouseFollowsFlag(t *testing.T) {
	lyric := "[00:01.00]<0,500>逐字<500,400>歌词\n"

	t.Run("开启时写边车", func(t *testing.T) {
		song, _ := serveSongFile(t)
		song.KRC = lyric
		song.SaveLRCFile = true
		d := New(client.DefaultTimeout, 1, "{artist} - {title}")
		path, err := d.Download(*song, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		lrcPath := strings.TrimSuffix(path, filepath.Ext(path)) + ".lrc"
		b, err := os.ReadFile(lrcPath)
		if err != nil {
			t.Fatalf("没写出 .lrc 边车: %v", err)
		}
		if string(b) != lyric {
			t.Errorf("边车内容不对:\n 期望 %q\n 实际 %q", lyric, b)
		}
	})

	t.Run("关闭时不写边车", func(t *testing.T) {
		song, _ := serveSongFile(t)
		song.SaveLRCFile = false
		d := New(client.DefaultTimeout, 1, "{artist} - {title}")
		path, err := d.Download(*song, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		lrcPath := strings.TrimSuffix(path, filepath.Ext(path)) + ".lrc"
		if _, err := os.Stat(lrcPath); !os.IsNotExist(err) {
			t.Errorf("SaveLRCFile=false 时不该有 .lrc，但它存在（err=%v）", err)
		}
	})

	t.Run("没有 KRC 时即使开了也不写", func(t *testing.T) {
		song, _ := serveSongFile(t)
		song.KRC = ""
		song.SaveLRCFile = true
		d := New(client.DefaultTimeout, 1, "{artist} - {title}")
		path, err := d.Download(*song, t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		lrcPath := strings.TrimSuffix(path, filepath.Ext(path)) + ".lrc"
		if _, err := os.Stat(lrcPath); !os.IsNotExist(err) {
			t.Errorf("KRC 为空时不该写 .lrc")
		}
	})
}

// 半成品不能留在目标目录：.part 必须在成功后改名走。
func TestDownloadLeavesNoPartFile(t *testing.T) {
	song, _ := serveSongFile(t)
	dir := t.TempDir()
	d := New(client.DefaultTimeout, 1, "{artist} - {title}")
	if _, err := d.Download(*song, dir); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".part") {
			t.Errorf("留下半成品: %s", e.Name())
		}
	}
}
