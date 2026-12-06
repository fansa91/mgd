package syncstate

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// song 又是本地测试结构 —— 鸭子类型（platformOf/idOf 两个取值函数）
// 让测试与调用方都不必 import mgd/internal/client。
type song struct {
	ID      string
	Title   string
	Plat    string
	TrackNo int
}

func platformOf(s song) string { return s.Plat }
func idOf(s song) string       { return s.ID }

func sample() []song {
	return []song{
		{Plat: "qq", ID: "q1", Title: "青花瓷"},
		{Plat: "qq", ID: "q2", Title: "稻香"},
		{Plat: "netease", ID: "n1", Title: "夜曲"},
		{Plat: "netease", ID: "n2", Title: "如愿"},
	}
}

// 加载不存在的文件：空状态，不报错。
func TestLoadNotExist(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.json")

	s, err := Load(path)
	if err != nil {
		t.Fatalf("加载不存在的文件不应该报错: %v", err)
	}
	if s == nil {
		t.Fatal("Load 返回 nil State")
	}
	if s.Len() != 0 {
		t.Errorf("空状态长度 = %d, want 0", s.Len())
	}
	if s.Seen("qq", "pl1", "q1") {
		t.Error("空状态不该报告 Seen=true")
	}
	// 空状态保存也应可用（首次同步结束时落盘）。
	if err := s.Save(); err != nil {
		t.Fatalf("Save 空状态: %v", err)
	}
}

// 损坏文件不致命：备份后以空状态继续，返回 warning error。
func TestLoadCorrupt(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sync.json")
	bad := "{坏掉的 JSON"
	if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := Load(path)
	if err == nil {
		t.Fatal("损坏文件应返回可感知的 warning error")
	}
	if s == nil {
		t.Fatal("损坏文件也应返回可用的 State")
	}
	if s.Len() != 0 {
		t.Errorf("损坏文件应按空状态处理，得到 %d", s.Len())
	}
	if !strings.Contains(err.Error(), "备份") {
		t.Errorf("warning 应说明备份动作: %v", err)
	}

	matches, _ := filepath.Glob(filepath.Join(dir, "sync.json.corrupt-*"))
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
}

// Seen / Mark / Save / Load 往返。
func TestMarkSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.json")

	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	s.Mark("qq", "playlist-1", "q1")
	s.Mark("qq", "playlist-1", "q2")
	s.Mark("netease", "album-7", "n1")

	if s.Len() != 3 {
		t.Fatalf("Len = %d, want 3", s.Len())
	}
	if !s.Seen("qq", "playlist-1", "q1") {
		t.Error("Mark 后 Seen 应为 true")
	}
	if s.Seen("qq", "playlist-2", "q1") {
		t.Error("同一首歌在不同歌单下不算已见")
	}
	if s.Seen("kugou", "playlist-1", "q1") {
		t.Error("不同平台下不算已见")
	}

	if err := s.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}
	info, serr := os.Stat(path)
	if serr != nil {
		t.Fatal(serr)
	}
	if got := info.Mode().Perm(); got != 0o644 {
		t.Errorf("权限 = %o, want 644", got)
	}

	s2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Len() != 3 {
		t.Fatalf("重载后 Len = %d, want 3", s2.Len())
	}
	if !s2.Seen("qq", "playlist-1", "q1") || !s2.Seen("netease", "album-7", "n1") {
		t.Error("重载后键丢失")
	}
	// 值是首次见到的时间（RFC3339），第二次 Mark 不应覆盖。
	first := s.Items["qq|playlist-1|q1"]
	s.Mark("qq", "playlist-1", "q1")
	if s.Items["qq|playlist-1|q1"] != first {
		t.Errorf("重复 Mark 覆盖了首次时间: %s -> %s", first, s.Items["qq|playlist-1|q1"])
	}
	if perr := parseRFC3339(first); perr != nil {
		t.Errorf("保存的时间不是 RFC3339: %v", perr)
	}
}

// NewSongs 只返回没见过的曲目，且不修改状态。
func TestNewSongsDoesNotMutateState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.json")
	st, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	st.Mark("qq", "playlist-1", "q1")

	before := st.Len()
	newOnes := NewSongs(st, sample(), "qq", "playlist-1", platformOf, idOf)

	// q1 已见 -> 剩下 3 首。
	if len(newOnes) != 3 {
		t.Fatalf("NewSongs 数量 = %d, want 3: %+v", len(newOnes), newOnes)
	}
	for _, s := range newOnes {
		if s.ID == "q1" {
			t.Error("已见的 q1 不该出现在结果里")
		}
	}
	if st.Len() != before {
		t.Errorf("NewSongs 不应修改状态: %d -> %d", before, st.Len())
	}

	// 调用方下载成功后才 Mark + Save。
	for _, s := range newOnes {
		st.Mark(s.Plat, "playlist-1", s.ID)
	}
	if st.Len() != 4 {
		t.Errorf("Mark 后 Len = %d, want 4", st.Len())
	}
}

// NewSongs：全部已见时返回空；空状态时返回全部。
func TestNewSongsEdges(t *testing.T) {
	st, err := Load(filepath.Join(t.TempDir(), "sync.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sample() {
		st.Mark(s.Plat, "playlist-1", s.ID)
	}
	if got := NewSongs(st, sample(), "qq", "playlist-1", platformOf, idOf); len(got) != 0 {
		t.Errorf("全部已见应返回空，得到 %+v", got)
	}

	empty, _ := Load(filepath.Join(t.TempDir(), "empty.json"))
	if got := NewSongs(empty, sample(), "qq", "playlist-1", platformOf, idOf); len(got) != len(sample()) {
		t.Errorf("空状态应返回全部 %d 首，得到 %d", len(sample()), len(got))
	}

	// nil 输入不应 panic。
	if got := NewSongs(empty, nil, "qq", "pl", platformOf, idOf); len(got) != 0 {
		t.Errorf("空输入应返回空，得到 %+v", got)
	}
}

// NewSongs 里 platformOf 优先于调用方声明的 platform（歌曲自带平台为准）。
func TestNewSongsPlatformPriority(t *testing.T) {
	st, _ := Load(filepath.Join(t.TempDir(), "sync.json"))
	st.Mark("netease", "playlist-1", "n1")

	// 歌曲自带 netease，即便调用方写 platform="qq"，n1 也应判定为已见。
	songs := []song{{Plat: "netease", ID: "n1"}, {Plat: "qq", ID: "q1"}}
	got := NewSongs(st, songs, "qq", "playlist-1", platformOf, idOf)
	if len(got) != 1 || got[0].ID != "q1" {
		t.Errorf("按歌曲自带平台判定失败: %+v", got)
	}
}

// Diff：added = 远端有本地没有；removed = 本地有远端没有（远端已下架）。
func TestDiff(t *testing.T) {
	remote := []string{"a", "b", "c", "d"}
	local := []string{"b", "c", "e", "f"}

	added, removed := Diff(remote, local)
	if strings.Join(added, ",") != "a,d" {
		t.Errorf("added = %v, want [a d]", added)
	}
	if strings.Join(removed, ",") != "e,f" {
		t.Errorf("removed = %v, want [e f]", removed)
	}
}

// Diff 的边界：全新增 / 全移除 / 空输入。
func TestDiffEdges(t *testing.T) {
	// 本地没有任何记录 -> 全部新增。
	added, removed := Diff([]string{"a", "b"}, nil)
	if len(added) != 2 || len(removed) != 0 {
		t.Errorf("全新增判定错误: added=%v removed=%v", added, removed)
	}

	// 远端空了 -> 本地全部算已下架。
	added, removed = Diff(nil, []string{"a", "b"})
	if len(added) != 0 || len(removed) != 2 {
		t.Errorf("全移除判定错误: added=%v removed=%v", added, removed)
	}

	// 两端都空。
	added, removed = Diff(nil, nil)
	if len(added) != 0 || len(removed) != 0 {
		t.Errorf("空输入应得到空结果: added=%v removed=%v", added, removed)
	}
}

// Diff 要去重（用户手动编辑过的文件可能有重复 ID）。
func TestDiffDedup(t *testing.T) {
	remote := []string{"a", "a", "b"}
	local := []string{"a", "c", "c"}

	added, removed := Diff(remote, local)
	if strings.Join(added, ",") != "b" {
		t.Errorf("added 去重失败: %v", added)
	}
	if strings.Join(removed, ",") != "c" {
		t.Errorf("removed 去重失败: %v", removed)
	}
}

// Mark 忽略空值，避免全部撞上同一个 "||" 键。
func TestMarkEmptyIgnored(t *testing.T) {
	st, _ := Load(filepath.Join(t.TempDir(), "sync.json"))
	st.Mark("", "", "")
	st.Mark("qq", "", "q1")
	st.Mark("", "pl", "q1")
	st.Mark("qq", "pl", "")
	if st.Len() != 0 {
		t.Errorf("空值 Mark 应被忽略，得到 Len = %d", st.Len())
	}
}

// Save 原子落盘：不留临时文件。
func TestSaveNoTempLeftover(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sync.json")

	st, _ := Load(path)
	st.Mark("qq", "pl", "q1")
	if err := st.Save(); err != nil {
		t.Fatal(err)
	}

	files, _ := filepath.Glob(filepath.Join(dir, "sync.json*"))
	if len(files) != 1 {
		t.Fatalf("应只剩 sync.json 本身，得到 %v", files)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "\"qq|pl|q1\"") {
		t.Errorf("键格式异常: %s", data)
	}
}

// 手工构造的 State{}（没走 Load）Save 应明确报错，而不是写到当前目录。
func TestSaveWithoutPath(t *testing.T) {
	st := &State{Items: map[string]string{"k": "2026-01-01T00:00:00Z"}}
	if err := st.Save(); err == nil {
		t.Fatal("无路径的 State.Save 应报错")
	}
}

// 并发安全：-race 下多 goroutine 同时 Mark/Seen/Save/NewSongs。
func TestConcurrentAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sync.json")
	st, err := Load(path)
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
				st.Mark("qq", "playlist-1", id)
				st.Seen("qq", "playlist-1", id)
				_ = st.Len()
				if j%10 == 0 {
					_ = st.Save()
				}
			}
		}(i)
	}
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = NewSongs(st, sample(), "qq", "playlist-1", platformOf, idOf)
				_, _ = Diff([]string{"a", "b"}, []string{"b", "c"})
			}
		}()
	}
	wg.Wait()

	if err := st.Save(); err != nil {
		t.Fatalf("并发后 Save: %v", err)
	}
	st2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if st2.Len() != st.Len() {
		t.Errorf("重载后条目数不一致: %d vs %d", st2.Len(), st.Len())
	}
}

// parseRFC3339 校验时间是 RFC3339 格式。
func parseRFC3339(s string) error {
	_, err := time.Parse(time.RFC3339, s)
	return err
}
