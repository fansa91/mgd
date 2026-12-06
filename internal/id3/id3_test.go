package id3

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// 歌词进标签是「-lyric / lyric: true」这条链路的最后一环，
// 也是最容易悄悄坏掉的一环：歌词字段是纯文本，任何格式错位都只会
// 让标签「写进去了但播放器读不出来」——程序不报错，用户也不知道。
// 这个包此前只会写、不会读。现在 read.go 补上了 ParseID3，
// 读回直接用它 —— 测试不该自己复制一份解析器，否则实现错了、
// 测试跟着一起错，两边都看不出来。

// ---- 最小音频夹具 ----

// minimalMP3 只含 MPEG 帧头，校验位正确，ID3v2 头部必须插在它前面。
func minimalMP3() []byte {
	hdr := []byte{0xFF, 0xFB, 0x90, 0x00}
	return append(hdr, make([]byte, 417)...)
}

// writeAndParse 落盘再读回，走真实文件路径。
func writeAndParse(t *testing.T, out []byte) *ParsedTag {
	t.Helper()
	p := filepath.Join(t.TempDir(), "t.mp3")
	if err := os.WriteFile(p, out, 0o644); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	tag, err := ParseID3(data)
	if err != nil {
		t.Fatalf("解析失败: %v（输出 %d 字节）", err, len(data))
	}
	return tag
}

func TestMP3TagsRoundTripLyrics(t *testing.T) {
	lyric := "[00:01.00]第一句歌词\n[00:05.00]第二句歌词\n"
	out, err := ApplyToBytes(minimalMP3(), &Tag{
		Title:  "海阔天空",
		Artist: "BEYOND",
		Lyrics: lyric,
	})
	if err != nil {
		t.Fatalf("ApplyToBytes: %v", err)
	}
	got := writeAndParse(t, out)
	if got.Title != "海阔天空" || got.Artist != "BEYOND" {
		t.Errorf("基础字段丢失: title=%q artist=%q", got.Title, got.Artist)
	}
	if got.Lyrics != lyric {
		t.Errorf("歌词写后读回不一致:\n 期望 %q\n 实际 %q", lyric, got.Lyrics)
	}
}

func TestMP3TagsRoundTripTranslation(t *testing.T) {
	tr := "[00:01.00]翻译第一句\n"
	out, err := ApplyToBytes(minimalMP3(), &Tag{
		Lyrics:      "[00:01.00]原文\n",
		Translation: tr,
	})
	if err != nil {
		t.Fatal(err)
	}
	got := writeAndParse(t, out)
	if got.Translation != tr {
		t.Errorf("翻译歌词丢失:\n 期望 %q\n 实际 %q", tr, got.Translation)
	}
}

// 空歌词不该写 USLT 帧：空帧会覆盖播放器自己找到的歌词，
// 而且「没开 -lyric」与「开了但平台没歌词」表现一致，看不出差别。
func TestMP3NoEmptyLyricsFrame(t *testing.T) {
	out, err := ApplyToBytes(minimalMP3(), &Tag{Title: "只有标题"})
	if err != nil {
		t.Fatal(err)
	}
	got := writeAndParse(t, out)
	if got.Lyrics != "" || got.Translation != "" {
		t.Errorf("未提供歌词时应为空，实际 lyrics=%q translation=%q",
			got.Lyrics, got.Translation)
	}
}

// 标签必须前置：ID3v2 在音频之前。晚年的实现把标签追加到文件尾，
// 播放器整首不出声。
func TestMP3AudioSurvivesTagging(t *testing.T) {
	src := minimalMP3()
	out, err := ApplyToBytes(src, &Tag{Lyrics: "[00:02.00]测试\n"})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out[len(out)-len(src):], src) {
		t.Error("音频数据不在文件尾部 —— 标签可能插错了位置")
	}
}

// 歌词含多语言/emoji 时走 UTF-16 分支，与纯 ASCII 的 Latin-1 分支
// 是两条路，容易只在其中一条上对。
func TestMP3LyricsUTF16Path(t *testing.T) {
	lyric := "[00:01.00]海阔天空 🌊\n"
	out, err := ApplyToBytes(minimalMP3(), &Tag{Lyrics: lyric})
	if err != nil {
		t.Fatal(err)
	}
	got := writeAndParse(t, out)
	if got.Lyrics != lyric {
		t.Errorf("UTF-16 歌词读回不一致:\n 期望 %q\n 实际 %q", lyric, got.Lyrics)
	}
}
