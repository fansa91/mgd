package downloader

import (
	"net/http"
	"strings"
	"testing"

	"mgd/internal/client"
)

func TestExtensionFor(t *testing.T) {
	tests := []struct {
		url  string
		want string
	}{
		{"https://cdn.example.com/track.flac", ".flac"},
		{"https://cdn.example.com/track.mkv", ".mkv"},
		{"https://cdn.example.com/track.mgg", ".mgg"},
		{"https://cdn.example.com/track.ogg", ".ogg"},
		{"https://cdn.example.com/track.m4a", ".m4a"},
		{"https://cdn.example.com/track.mp4", ".m4a"},
		{"https://cdn.example.com/audio?mime_type=audio_mp4", ".m4a"},
		{"https://cdn.example.com/track.mp3", ".mp3"},
		{"https://cdn.example.com/track", ".mp3"},
	}
	for _, tt := range tests {
		got := extensionFor(tt.url)
		if got != tt.want {
			t.Errorf("extensionFor(%q) = %q, want %q", tt.url, got, tt.want)
		}
	}
}

func TestRefererFor(t *testing.T) {
	tests := []struct {
		platform string
		want     string
	}{
		{"汽水音乐", "https://www.qishui.com/"},
		{"酷我音乐", "https://www.kuwo.cn/"},
		{"咪咕音乐", "https://music.migu.cn/"},
		{"酷狗音乐", "https://www.kugou.com/"},
		{"其他", "https://www.kugou.com/"},
	}
	for _, tt := range tests {
		song := client.Song{Platform: tt.platform}
		got := refererFor(song)
		if got != tt.want {
			t.Errorf("refererFor(%q) = %q, want %q", tt.platform, got, tt.want)
		}
	}
}

func TestPreserveReferer(t *testing.T) {
	// 模拟第一次请求带 Referer
	req1 := &http.Request{Header: make(http.Header)}
	req1.Header.Set("Referer", "https://www.qishui.com/")

	// 模拟重定向后的新请求
	req2 := &http.Request{Header: make(http.Header)}

	err := preserveReferer(req2, []*http.Request{req1})
	if err != nil {
		t.Fatalf("preserveReferer error: %v", err)
	}
	got := req2.Header.Get("Referer")
	if got != "https://www.qishui.com/" {
		t.Errorf("preserveReferer: got Referer %q, want %q", got, "https://www.qishui.com/")
	}
}

func makeSong(artist, title, album string, trackNo, trackTotal int, platform string) client.Song {
	return client.Song{
		Artist:     artist,
		Title:      title,
		Album:      album,
		TrackNo:    trackNo,
		TrackTotal: trackTotal,
		Platform:   platform,
	}
}

func TestBuildFilename(t *testing.T) {
	d := New(0, 1, "{artist} - {title}")

	// 基本
	song := makeSong("Artist", "Title", "Album", 0, 0, "kugou")
	filename := d.buildFilename(song)
	if filename != "Artist - Title" {
		t.Errorf("buildFilename = %q, want \"Artist - Title\"", filename)
	}

	// 带音轨号前缀
	d.SetTrackPrefix(true)
	song2 := makeSong("Artist", "Title", "Album", 3, 0, "kugou")
	filename2 := d.buildFilename(song2)
	if !strings.HasPrefix(filename2, "03 - ") {
		t.Errorf("buildFilename with track prefix = %q, want prefix \"03 - \"", filename2)
	}

	// 清理非法字符
	song3 := makeSong("A/B", "T:U", "Al*M", 0, 0, "kugou")
	filename3 := d.buildFilename(song3)
	if strings.ContainsAny(filename3, "/:*?\"<>|\\") {
		t.Errorf("buildFilename left illegal chars: %q", filename3)
	}
}

func TestBuildFilenameWithTemplate(t *testing.T) {
	d := New(0, 1, "{artist} - {title} [{album}]")
	song := makeSong("A", "T", "Al", 0, 0, "kugou")
	filename := d.buildFilename(song)
	if filename != "A - T [Al]" {
		t.Errorf("buildFilename template = %q, want \"A - T [Al]\"", filename)
	}
}
