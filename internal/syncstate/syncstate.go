// Package syncstate 保存歌单/专辑增量同步的「已见歌曲」状态。
//
// 用途：同步一个歌单/专辑时，远端会返回全部曲目，而用户通常只想下新增的。
// 本包记录每个 (平台, collectionID, 歌曲ID) 第一次见到的时间，比对后只把
// 远端有、本地没见过的交给下载器。
//
// 与 history 的区别：history 记录「已下载」，以歌曲为主键；
// syncstate 记录「已见过」，必须区分是哪个歌单里的同一首歌
// （同一首歌出现在多个歌单里，同步语义完全不同）。
package syncstate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// State 是增量同步的持久化状态。并发安全（与 history.History 一致）：
// 批量下载里会有多个 goroutine 同时查询/标记已见状态。
type State struct {
	// Version 便于将来格式演进，load 时 >=1 都视为当前结构。
	Version int `json:"version"`
	// Items: key = "platform|collectionID|songID" -> 首次见到的 RFC3339 时间。
	Items map[string]string `json:"items"`

	// path 是 Load 时记住的文件路径，Save 用它落盘。不写进 JSON。
	path string `json:"-"`

	// mu 保护 Items（以及 Save 时对 Version 的补齐）。
	mu sync.RWMutex `json:"-"`
}

// key 拼出同步状态的键。导出 Key，调用方在日志里可以用同一格式。
func Key(platform, collectionID, songID string) string {
	return platform + "|" + collectionID + "|" + songID
}

// Load 从文件加载同步状态。
//
// 文件不存在 = 空状态，不算错误。
// 损坏文件备份为 <path>.corrupt-<unix> 后以空状态继续，并返回 warning
// 级别的 error（已用 %w 包装），调用方可以打印但不应该就此退出
// —— 最坏情况只是这次把已见过的曲目当成新曲目再过一遍。
func Load(path string) (*State, error) {
	s := &State{Version: 1, Items: make(map[string]string), path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("读取同步状态 %s: %w", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return s, nil // 空文件按空状态处理
	}

	var loaded State
	if err := json.Unmarshal(data, &loaded); err != nil {
		backup := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
		if rerr := os.Rename(path, backup); rerr != nil {
			return s, fmt.Errorf("同步状态 %s 解析失败且备份失败(%v)，本次按空状态处理: %w", path, rerr, err)
		}
		return s, fmt.Errorf("同步状态 %s 解析失败，已备份为 %s，本次按空状态处理: %w", path, backup, err)
	}
	for k, v := range loaded.Items {
		if k == "" {
			continue
		}
		s.Items[k] = v
	}
	return s, nil
}

// Seen 判断某首歌在某歌单下是否已见过。
func (s *State) Seen(platform, collectionID, songID string) bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.Items[Key(platform, collectionID, songID)]
	return ok
}

// Mark 记录「已见过」。空值被忽略，否则所有空 ID 会撞上同一个
// "||" 键互相覆盖。
//
// 注意：Mark 只在内存里改，是否落盘由调用方决定（Save）。下载失败时
// 调用方不 Save，就不会把「未下载成功」的曲目标成已见。
func (s *State) Mark(platform, collectionID, songID string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Items == nil {
		s.Items = make(map[string]string)
	}
	if platform == "" || collectionID == "" || songID == "" {
		return
	}
	k := Key(platform, collectionID, songID)
	if _, ok := s.Items[k]; ok {
		return // 保留首次见到的时间，不覆盖
	}
	s.Items[k] = time.Now().UTC().Format(time.RFC3339)
}

// Save 原子写回文件（临时文件 + rename，0o644），先 fsync 再 rename。
//
// 序列化的是一份快照而不是 State 本身：json.Marshal 会直接读 map，
// 绕过 s.mu，并发 Mark 时会和 Save 产生竞态。
func (s *State) Save() error {
	if s == nil {
		return fmt.Errorf("同步状态为空")
	}

	// 只锁住构建快照这一段；文件 IO 在锁外做，避免阻塞 Mark/Seen。
	s.mu.Lock()
	if s.Version == 0 {
		s.Version = 1 // 兼容直接构造 State{} 的调用方
	}
	if s.Items == nil {
		s.Items = make(map[string]string)
	}
	snap := make(map[string]string, len(s.Items))
	for k, v := range s.Items {
		snap[k] = v
	}
	version := s.Version
	s.mu.Unlock()

	data, err := json.MarshalIndent(struct {
		Version int               `json:"version"`
		Items   map[string]string `json:"items"`
	}{Version: version, Items: snap}, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化同步状态: %w", err)
	}
	p, err := statePath(s)
	if err != nil {
		return err
	}
	return atomicWrite(p, data)
}

// Len 返回已记录的条目数。
func (s *State) Len() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.Items)
}

// statePath 返回状态文件路径。Load 之外的调用方若手工构造 State，
// 路径为空，Save 会明确报错而不是写到当前目录。
func statePath(s *State) (string, error) {
	if s == nil || s.path == "" {
		return "", fmt.Errorf("同步状态路径未知（请用 Load 或 SaveTo 初始化）")
	}
	return s.path, nil
}

// NewSongs 从 st 的 items 里挑出该歌单下没见过的新曲目，保持原顺序。
//
// 只是「查询」，不修改状态：调用方下载成功后逐个 Mark 再 Save，
// 这样下载失败/中断时不会把没下成的曲目标成已见，下次重跑还能补上。
//
// 用泛型而不是 import client：鸭子类型让调用方传 platformOf/idOf，
// client.Song、搜索结果、测试结构都能直接用，本包因此不依赖业务包。
// go1.25 不允许泛型方法，所以这里是包级函数。
func NewSongs[T any](st *State, items []T, platform, collectionID string, platformOf func(T) string, idOf func(T) string) []T {
	out := make([]T, 0, len(items))
	if st == nil {
		return out
	}
	for _, it := range items {
		// platformOf 优先用歌曲自带的平台名（同一首歌可能标了别的平台），
		// 空时再退回调用方声明的 platform。
		p := platformOf(it)
		if p == "" {
			p = platform
		}
		if !st.Seen(p, collectionID, idOf(it)) {
			out = append(out, it)
		}
	}
	return out
}

// Snapshot 返回 Items 的拷贝（只读，避免调用方直接摸 map 触发竞态）。
func (s *State) Snapshot() map[string]string {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[string]string, len(s.Items))
	for k, v := range s.Items {
		out[k] = v
	}
	return out
}

// Diff 比较「远端 ID 集合」与「本地已见 ID 集合」，纯函数、不碰状态。
// added = 远端有本地没有（需要下载）；removed = 本地有远端没有（远端已下架）。
//
// 输入可能有重复 ID（用户手工编辑过的文件、远端接口偶发重复），
// 输出各 ID 只出现一次，并保持首次出现的顺序。
func Diff(remoteIDs, localIDs []string) (added, removed []string) {
	remote := make(map[string]bool, len(remoteIDs))
	for _, id := range remoteIDs {
		remote[id] = true
	}
	local := make(map[string]bool, len(localIDs))
	for _, id := range localIDs {
		local[id] = true
	}

	seenAdded := make(map[string]bool, len(remoteIDs))
	for _, id := range remoteIDs {
		if !local[id] && !seenAdded[id] {
			seenAdded[id] = true
			added = append(added, id)
		}
	}
	seenRemoved := make(map[string]bool, len(localIDs))
	for _, id := range localIDs {
		if !remote[id] && !seenRemoved[id] {
			seenRemoved[id] = true
			removed = append(removed, id)
		}
	}
	return added, removed
}

// atomicWrite 与 history 包相同的落盘策略。
func atomicWrite(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, filepath.Base(path)+".*.tmp")
	if err != nil {
		return fmt.Errorf("创建临时文件失败: %w", err)
	}
	name := tmp.Name()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("写入 %s: %w", name, err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(name)
		return fmt.Errorf("同步 %s: %w", name, err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return fmt.Errorf("关闭 %s: %w", name, err)
	}
	if err := os.Chmod(name, 0o644); err != nil {
		os.Remove(name)
		return fmt.Errorf("设置权限 %s: %w", name, err)
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return fmt.Errorf("替换 %s: %w", path, err)
	}
	return nil
}
