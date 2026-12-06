// Package history 保存「已下载歌曲」的去重记录（下载历史）。
//
// 设计取舍：本包刻意不 import mgd/internal/client。
// 下载历史属于通用基础设施，客户端包（client）未来可能要引用它做下载前去重；
// 若这里反向依赖 client 就会形成循环。因此本包只暴露基于键
// （platform + songID）的接口，并用泛型 FilterNew 让调用方把任意类型
// （client.Song、搜索结果、自定义结构）桥接进来，调用方自行决定
// 「谁提供平台名、谁提供歌曲 ID」。
package history

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

// Entry 是一条下载历史记录。SonaID/SavedAt 之外的字段时间只用于日志展示，
// 允许为空（老版本文件或调用方没传元数据时）。
type Entry struct {
	Platform string    `json:"platform"`
	SongID   string    `json:"songId"`
	Title    string    `json:"title,omitempty"`
	Artist   string    `json:"artist,omitempty"`
	Album    string    `json:"album,omitempty"`
	Quality  string    `json:"quality,omitempty"`
	SavedAt  time.Time `json:"savedAt"`
}

// fileFormat 是历史文件的 JSON 结构；带 version 便于将来格式演进。
type fileFormat struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

// History 是并发安全的下载历史表。
type History struct {
	path    string
	mu      sync.RWMutex
	entries map[string]Entry
}

// Key 拼出历史记录的键。导出它，调用方在日志/调试时可以用同一格式。
func Key(platform, songID string) string {
	return platform + "|" + songID
}

// Load 从文件加载历史。
//
// 文件不存在 = 空历史，不算错误（首次使用很正常）。
// 文件损坏不致命：备份为 <path>.corrupt-<unix> 后以空历史继续，返回一个
// warning 级别的 error（已用 %w 包装），调用方可以打印但不应该就此退出。
func Load(path string) (*History, error) {
	h := &History{path: path, entries: make(map[string]Entry)}

	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return h, nil
		}
		return nil, fmt.Errorf("读取下载历史 %s: %w", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return h, nil // 空文件按空历史处理
	}

	var f fileFormat
	if err := json.Unmarshal(data, &f); err != nil {
		// 损坏文件不能阻塞下载：改名备份，本次按空历史跑。
		backup := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
		if rerr := os.Rename(path, backup); rerr != nil {
			// 连备份都失败（只读目录等）也不致命——只是这次没有备份可查。
			return h, fmt.Errorf("下载历史 %s 解析失败且备份失败(%v)，本次按空历史处理: %w", path, rerr, err)
		}
		return h, fmt.Errorf("下载历史 %s 解析失败，已备份为 %s，本次按空历史处理: %w", path, backup, err)
	}
	for _, e := range f.Entries {
		// 缺平台的记录无法定位，跳过；其余元数据缺省无所谓。
		if e.Platform == "" || e.SongID == "" {
			continue
		}
		h.entries[Key(e.Platform, e.SongID)] = e
	}
	return h, nil
}

// Has 判断某首歌是否已在历史中。
func (h *History) Has(platform, songID string) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.entries[Key(platform, songID)]
	return ok
}

// Skip 与 Has 等价，供下载循环里读起来更自然（"跳过已下载"）。
func (h *History) Skip(platform, songID string) bool {
	return h.Has(platform, songID)
}

// Add 记录一次成功下载。
//
// 已存在的键只更新时间戳（并补齐先前为空的元数据），
// 因此反复下载同一首歌不会让历史无限增长。
// platform 或 songID 为空的调用被忽略：否则所有空值都会撞上同一个
// ""|"" 键，互相覆盖。
func (h *History) Add(platform, songID, title, artist, album, quality string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.entries == nil {
		h.entries = make(map[string]Entry)
	}
	if platform == "" || songID == "" {
		return
	}

	k := Key(platform, songID)
	e := Entry{
		Platform: platform,
		SongID:   songID,
		Title:    title,
		Artist:   artist,
		Album:    album,
		Quality:  quality,
		SavedAt:  time.Now().UTC(),
	}
	if old, ok := h.entries[k]; ok {
		// 保留首次下载时已知的元数据，只刷新时间戳。
		if e.Title == "" {
			e.Title = old.Title
		}
		if e.Artist == "" {
			e.Artist = old.Artist
		}
		if e.Album == "" {
			e.Album = old.Album
		}
		if e.Quality == "" {
			e.Quality = old.Quality
		}
	}
	h.entries[k] = e
}

// Save 原子写回文件（同目录临时文件 + rename，0o644）。
// 先 fsync 再 rename，避免断电时留下半截 JSON。
func (h *History) Save() error {
	h.mu.RLock()
	f := fileFormat{
		Version: 1,
		Entries: make([]Entry, 0, len(h.entries)),
	}
	for _, e := range h.entries {
		f.Entries = append(f.Entries, e)
	}
	h.mu.RUnlock()

	// 固定按时间排序，文件内容稳定，便于人看与 git diff。
	sort.Slice(f.Entries, func(i, j int) bool {
		return f.Entries[i].SavedAt.Before(f.Entries[j].SavedAt)
	})

	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化下载历史: %w", err)
	}
	return atomicWrite(h.path, data)
}

// Len 返回历史条目数。
func (h *History) Len() int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return len(h.entries)
}

// Entries 返回按下载时间倒序的快照（供日志/查询命令展示）。
func (h *History) Entries() []Entry {
	h.mu.RLock()
	out := make([]Entry, 0, len(h.entries))
	for _, e := range h.entries {
		out = append(out, e)
	}
	h.mu.RUnlock()

	sort.Slice(out, func(i, j int) bool {
		return out[i].SavedAt.After(out[j].SavedAt)
	})
	return out
}

// FilterNew 从 h 的 items 里挑出没有下载历史的条目，保持原顺序。
//
// 用泛型而不是 import mgd/internal/client：鸭子类型让调用方传两个取值
// 函数（platformOf / idOf），client.Song、搜索结果、甚至测试里的临时结构
// 都能直接用，history 也因此不依赖任何业务包（避免循环依赖）。
//
// go1.25 不允许在方法上声明类型参数，所以这里是包级函数而不是
// History 的方法；调用形如 history.FilterNew(h, songs, ...)。
//
// 注意：调用方要保证同一首歌的 platformOf/idOf 稳定，否则去重键会错位。
func FilterNew[T any](h *History, items []T, platformOf func(T) string, idOf func(T) string) []T {
	out := make([]T, 0, len(items))
	for _, it := range items {
		if !h.Skip(platformOf(it), idOf(it)) {
			out = append(out, it)
		}
	}
	return out
}

// atomicWrite 用「临时文件 + rename」落盘，避免写一半损坏原文件。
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
	// CreateTemp 建出来是 0600，显式改成 0644 与配置文件一致。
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
