package main

import (
	"strings"

	"mgd/internal/client"
)

// indexSpec 是 -index 的 flag 值：一组 1 起的序号，字符串形式，延迟解析。
//
// 为什么不用 []int 直接当 flag 值：Go 的 flag 包对同一个变量只能注册一次，
// 而 -index / -i / -n 是三个名字共用同一个目标；自定义 flag.Value 之后
// Set 会被调用多次（每个名字各一次），必须自己处理累积与解析时机。
// 这里选择「Set 只存字符串，解析后置」：命令行优先于配置文件，
// 而配置文件里默认值也是同样的字符串形式，两边可以统一走一个解析函数。
//
// 解析本身在 internal/client.ParseIndexSpec 里（CLI 与配置共用一份），
// 这里只负责 flag 协议的适配。
type indexSpec struct {
	// raw 是 Set 收到的原始字符串（可能是 "" / "3" / "1,3-5"）。
	raw string
	// indices 是 parse 之后的缓存结果。
	indices []int
	// cachedRaw 记录 indices 是为哪个 raw 算出来的。
	// 有它才算真正的缓存失效：Set 了但值没变（"-i 1" 后再 "-index 1"）
	// 时不重算，值变了则必然重算 —— 不可能出现「新值配旧缓存」。
	cachedRaw string
	// hasCache 标记 indices 是否已算过。空结果（解析出空列表）也走这条路，
	// 不会因为「结果是 nil」被误判成没缓存。
	hasCache bool
}

// String 实现 flag.Value：返回当前原始字符串（帮助信息与调试输出用）。
func (s *indexSpec) String() string {
	if s == nil {
		return ""
	}
	return s.raw
}

// Set 实现 flag.Value：只记录字符串，不做校验。
//
// 不做校验是有意的：配置文件的值也会经过同一条路径灌进来，
// 如果这里报错，用户改不了配置就会被卡死；真正报错放在解析之后。
func (s *indexSpec) Set(v string) error {
	s.raw = v
	s.indices = nil
	s.cachedRaw = ""
	s.hasCache = false
	return nil
}

// set 表示这个值是否收到过非空字符串。
func (s *indexSpec) set() bool {
	return s != nil && strings.TrimSpace(s.raw) != ""
}

// parse 解析 raw 成一组序号（升序、去重）。
//
// 支持的形式（空格与全角逗号都容忍）：
//
//	""          未设置
//	"3"         单个
//	"1,3,5"     逗号分隔多个
//	"2-6"       闭区间（含两端）
//	"1,3-5,8"   混合
func (s *indexSpec) parse() ([]int, error) {
	if !s.set() {
		return nil, nil
	}
	// 缓存只在「算过、且算的就是当前这个 raw」时有效。
	// 判 cachedRaw 而不是简单判 nil：解析结果本身可能是空列表(nil)，
	// 那时「有没有缓存」就不能靠内容判断。
	if s.hasCache && s.cachedRaw == s.raw {
		return s.indices, nil
	}
	out, err := client.ParseIndexSpec(s.raw)
	if err != nil {
		return nil, err
	}
	s.indices = out
	s.cachedRaw = s.raw
	s.hasCache = true
	return out, nil
}
