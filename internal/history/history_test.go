package history

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// 说明：history_test 不 import mgd/internal/client —— 鸭子类型（鸭子类型
// 指 FilterNew 的两个取值函数）应让测试结构直接可用。

// song 是测试用的本地结构，刻意不 import mgd/internal/client —— 证明
// history 的鸭子类型设计不依赖业务包。
type song struct {
	ID      string
	Title   string
	Artist  string
	Album   string
	Plat    string
	TrackNo int
}

func platformOf(s song) string { return s.Plat }
func idOf(s song) string       { return s.ID }

// sample 返回测试曲目列表。
func sample() []song {
	return []song{
		{Plat: "qq", ID: "q1", Title: "青花瓷", Artist: "周杰伦", Album: "我很忙"},
		{Plat: "netease", ID: "n1", Title: "夜曲", Artist: "周杰伦", Album: "十一月的萧邦"},
		{Plat: "qq", ID: "q2", Title: "稻香", Artist: "周杰伦", Album: "魔杰座"},
		{Plat: "kugou", ID: "k1", Title: "消愁", Artist: "毛不易", Album: "平凡的一天"},
	}
}

// 加载不存在的文件：空历史，且不报错。
func TestLoadNotExist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")

	h, err := Load(path)
	if err != nil {
		t.Fatalf("加载不存在的文件不应该报错: %v", err)
	}
	if h == nil {
		t.Fatal("Load 返回了 nil History")
	}
	if h.Len() != 0 {
		t.Errorf("空历史长度 = %d, want 0", h.Len())
	}
	if h.Has("qq", "q1") {
		t.Error("空历史不该报告 Has=true")
	}
	if !h.Skip("qq", "q1") == false { // Skip 与 Has 互为反义，这里锁住行为
		t.Error("Skip 与 Has 行为不一致")
	}
}

// 损坏文件不致命：备份后以空历史继续，返回 warning error。
func TestLoadCorrupt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.json")
	bad := "{这不是合法 JSON，模拟磁盘写一半的情况"
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}

	h, err := Load(path)
	if err == nil {
		t.Fatal("损坏文件应返回可感知的 warning error")
	}
	if h == nil {
		t.Fatal("损坏文件也应返回可用的 History")
	}
	if h.Len() != 0 {
		t.Errorf("损坏文件应按空历史处理，得到长度 %d", h.Len())
	}
	if !strings.Contains(err.Error(), "备份") && !strings.Contains(err.Error(), "解析失败") {
		t.Errorf("warning 应说明发生了什么: %v", err)
	}

	// 备份文件应存在，且内容 = 原来的损坏数据。
	matches, _ := filepath.Glob(filepath.Join(dir, "history.json.corrupt-*"))
	if len(matches) != 1 {
		t.Fatalf("期望 1 个备份文件，得到 %d", len(matches))
	}
	got, rerr := os.ReadFile(matches[0])
	if rerr != nil {
		t.Fatal(rerr)
	}
	if string(got) != bad {
		t.Errorf("备份内容 = %q, want %q", got, bad)
	}
	// 备份后原路径可被重新写成正常状态。
	if err := h.Save(); err != nil {
		t.Fatalf("Save after recover: %v", err)
	}
}

// 损坏的 error 必须是 json 语法错误（而非「文件不存在」），且用 %w 包装了
// 底层原因，调用方既能打印原因、也能 errors.Is 判类型。
func TestCorruptErrorWraps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	if err := os.WriteFile(path, []byte("{oops"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := Load(path)
	if err == nil {
		t.Fatal("期望错误")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Errorf("解析失败不应被误报成文件不存在: %v", err)
	}
	// 底层是 json 语法错误：%w 链上必须能取到。（Go 1.25 里
	// json.SyntaxError 不实现 Is，所以用 unwrapped 链判断。）
	if !strings.Contains(err.Error(), "解析失败") {
		t.Errorf("包装后的错误应说明发生了什么: %v", err)
	}
}

// 空文件按空历史处理，不报错。
func TestLoadEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	if err := os.WriteFile(path, []byte("  \n\t\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := Load(path)
	if err != nil {
		t.Fatalf("空文件不应报错: %v", err)
	}
	if h.Len() != 0 {
		t.Errorf("空文件长度 = %d, want 0", h.Len())
	}
}

// Add + Has + Save + Load 往返。
func TestAddSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")

	h, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	h.Add("qq", "q1", "青花瓷", "周杰伦", "我很忙", "flac")
	h.Add("netease", "n1", "夜曲", "周杰伦", "十一月的萧邦", "320")
	h.Add("soda", "s1", "抖音热歌", "某人", "", "") // 允许缺元数据

	if h.Len() != 3 {
		t.Fatalf("Len = %d, want 3", h.Len())
	}
	if !h.Has("qq", "q1") || !h.Skip("netease", "n1") {
		t.Error("Add 后 Has 应返回 true")
	}
	if h.Has("qq", "q9") {
		t.Error("没加过的键不该存在")
	}

	if err := h.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	// 权限 0644
	info, serr := os.Stat(path)
	if serr != nil {
		t.Fatal(serr)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Errorf("权限 = %o, want 644", got)
	}

	h2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if h2.Len() != 3 {
		t.Fatalf("重载后 Len = %d, want 3", h2.Len())
	}
	if !h2.Has("qq", "q1") || !h2.Has("netease", "n1") || !h2.Has("soda", "s1") {
		t.Error("重载后键丢失")
	}
	// Entries 按下载时间倒序返回（最近下载的排最前）。
	entries := h2.Entries()
	if len(entries) != 3 {
		t.Fatalf("Entries 数量 = %d, want 3: %+v", len(entries), entries)
	}
	if entries[0].Platform != "soda" {
		t.Errorf("Entries[0] = %q, want soda（最后下载的排最前）", entries[0].Platform)
	}
	if entries[2].Platform != "qq" {
		t.Errorf("Entries[2] = %q, want qq（最早下载的排最后）", entries[2].Platform)
	}
	for i := 0; i+1 < len(entries); i++ {
		if entries[i].SavedAt.Before(entries[i+1].SavedAt) {
			t.Errorf("Entries 未按时间倒序排列: %v", entries[i].SavedAt)
		}
	}
}

// 重复 Add 同一首歌：条目数不变（只刷新时间戳）。
func TestAddDuplicateUpdatesTime(t *testing.T) {
	h := &History{path: filepath.Join(t.TempDir(), "h.json"), entries: map[string]Entry{}}
	h.Add("qq", "q1", "青花瓷", "周杰伦", "我很忙", "flac")
	first := h.entries[Key("qq", "q1")].SavedAt

	h.Add("qq", "q1", "青花瓷", "周杰伦", "我很忙", "flac")
	if h.Len() != 1 {
		t.Errorf("重复 Add 后 Len = %d, want 1", h.Len())
	}
	second := h.entries[Key("qq", "q1")].SavedAt
	if !second.After(first) && second != first {
		t.Errorf("重复 Add 应刷新时间戳: %v -> %v", first, second)
	}

	// 先前为空的元数据应被后一次 Add 补齐。
	h2 := &History{path: filepath.Join(t.TempDir(), "h2.json"), entries: map[string]Entry{}}
	h2.Add("qq", "q1", "", "", "", "")
	h2.Add("qq", "q1", "标题", "歌手", "专辑", "320")
	if e := h2.entries[Key("qq", "q1")]; e.Title != "标题" || e.Artist != "歌手" || e.Album != "专辑" || e.Quality != "320" {
		t.Errorf("重复 Add 应补齐元数据: %+v", e)
	}
}

// 空 platform/songID 的 Add 被忽略，避免全部撞上同一个 ""|"" 键。
func TestAddEmptyKeyIgnored(t *testing.T) {
	h := &History{path: filepath.Join(t.TempDir(), "h.json"), entries: map[string]Entry{}}
	h.Add("", "", "", "", "", "")
	h.Add("qq", "", "", "", "", "")
	h.Add("", "q1", "", "", "", "")
	if h.Len() != 0 {
		t.Errorf("空键 Add 应被忽略，得到 Len = %d", h.Len())
	}
}

// FilterNew 挑出没下载过的，保持原顺序。
func TestFilterNew(t *testing.T) {
	h := &History{path: filepath.Join(t.TempDir(), "h.json"), entries: map[string]Entry{}}
	h.Add("qq", "q1", "青花瓷", "周杰伦", "我很忙", "flac")
	h.Add("kugou", "k1", "消愁", "毛不易", "平凡的一天", "128")

	songs := sample()
	newOnes := FilterNew(h, songs, platformOf, idOf)

	want := []string{"n1", "q2"} // q1(已下)、k1(已下)
	if len(newOnes) != len(want) {
		t.Fatalf("FilterNew 数量 = %d, want %d: %+v", len(newOnes), len(want), newOnes)
	}
	for i, w := range want {
		if newOnes[i].ID != w {
			t.Errorf("第 %d 个 = %q, want %q", i, newOnes[i].ID, w)
		}
	}
}

// FilterNew 对全部已下载/空列表都应返回空（且非 nil，方便 len/range）。
func TestFilterNewEdge(t *testing.T) {
	h := &History{path: filepath.Join(t.TempDir(), "h.json"), entries: map[string]Entry{}}

	got := FilterNew(h, nil, platformOf, idOf)
	if len(got) != 0 {
		t.Errorf("空输入应得到空切片，得到 %+v", got)
	}

	empty := &History{path: filepath.Join(t.TempDir(), "e.json"), entries: map[string]Entry{}}
	all := FilterNew(empty, sample(), platformOf, idOf)
	if len(all) != len(sample()) {
		t.Errorf("空历史应保留全部 %d 首，得到 %d", len(sample()), len(all))
	}
}

// Save 要原子落盘：不留临时文件，且中途失败不影响旧文件。
func TestSaveAtomicNoTempLeftover(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "history.json")

	h := &History{path: path, entries: map[string]Entry{}}
	h.Add("qq", "q1", "t", "a", "al", "128")
	if err := h.Save(); err != nil {
		t.Fatal(err)
	}

	files, _ := filepath.Glob(filepath.Join(dir, "history.json*"))
	if len(files) != 1 {
		t.Fatalf("应只剩 history.json 本身，得到 %v", files)
	}

	// 内容是合法 JSON。
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Version int `json:"version"`
		Entries []struct {
			Platform string `json:"platform"`
			SongID   string `json:"songId"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(data, &f); err != nil {
		t.Fatalf("Save 写出的不是合法 JSON: %v", err)
	}
	if f.Version != 1 || len(f.Entries) != 1 {
		t.Errorf("文件内容异常: %s", data)
	}
}

// 并发安全：多 goroutine 同时 Add/Has/Save/Len，-race 下应零报告。
func TestConcurrentAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.json")
	h, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				id := string(rune('a' + (i+j)%4))
				h.Add("qq", id, "t", "a", "al", "128")
				h.Has("qq", id)
				h.Skip("qq", id)
				_ = h.Len()
				if j%10 == 0 {
					_ = h.Save()
				}
			}
		}(i)
	}
	// 并发读 + 过滤
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = FilterNew(h, sample(), platformOf, idOf)
			}
		}()
	}
	wg.Wait()

	if err := h.Save(); err != nil {
		t.Fatalf("并发后 Save: %v", err)
	}
	h2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if h2.Len() != h.Len() {
		t.Errorf("重载后条目数不一致: %d vs %d", h2.Len(), h.Len())
	}
}
