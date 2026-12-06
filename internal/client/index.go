package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// flexIndex 是配置里 index 字段的载体：同时接受数字与字符串两种写法。
//
// 为什么需要：index 从 int 升级成「支持多选的字符串」（"3"、"1,3,5"、
// "1,3-5,8"），但老用户的配置里躺着 `index: 1` 这样的数字。直接换类型
// 会让所有存量配置解析失败——不能让用户为了一个新语法去改旧文件。
//
// 三种格式各有解码入口，这里分别实现：
//   - JSON:      UnmarshalJSON
//   - TOML:      UnmarshalTOML（BurntSushi 在解码前会把值转成 any 交给这里）
//   - YAML:      UnmarshalYAML（yaml.v3 的 Node 形态，自己再按 kind 分派）
//
// 归一化后统一存成字符串，"1" 与 1 等价。
type flexIndex string

// UnmarshalJSON 同时接受 `1` 与 `"1"` / `"1,3-5"`。
func (f *flexIndex) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		*f = ""
		return nil
	}
	if data[0] == '"' {
		var s string
		if err := json.Unmarshal(data, &s); err != nil {
			return err
		}
		*f = flexIndex(s)
		return nil
	}
	// 数字：原样收下，交给 ParseIndexSpec 做范围校验。
	// 这里不提前转 int 再格式化，避免 1.0 / 1e2 这类写法被悄悄改字面量。
	var n json.Number
	if err := json.Unmarshal(data, &n); err != nil {
		return fmt.Errorf("index 只接受数字或字符串（如 1 / \"1,3-5\"）：%w", err)
	}
	*f = flexIndex(n.String())
	return nil
}

// UnmarshalTOML 让 BurntSushi/toml 在遇到 int/float 时也能填进字符串字段。
func (f *flexIndex) UnmarshalTOML(v any) error {
	switch t := v.(type) {
	case string:
		*f = flexIndex(t)
	case int64:
		*f = flexIndex(strconv.FormatInt(t, 10))
	case float64:
		*f = flexIndex(strconv.FormatFloat(t, 'f', -1, 64))
	default:
		return fmt.Errorf("index 只接受数字或字符串（如 1 / \"1,3-5\"），得到 %T", v)
	}
	return nil
}

// UnmarshalYAML 处理 yaml.v3 的 Node：标量按 tag 分派，空节点清空。
func (f *flexIndex) UnmarshalYAML(node *yaml.Node) error {
	if node == nil || node.Kind == 0 || node.Tag == "!!null" {
		*f = ""
		return nil
	}
	switch node.Kind {
	case yaml.ScalarNode:
		switch node.Tag {
		case "!!int", "!!float":
			*f = flexIndex(node.Value)
		case "!!str", "":
			*f = flexIndex(node.Value)
		default:
			*f = flexIndex(node.Value)
		}
		return nil
	default:
		return fmt.Errorf("index 只接受单个数字或字符串（如 1 / \"1,3-5\"），得到 %s 节点", nodeKindName(node.Kind))
	}
}

// nodeKindName 只为错误信息服务：把 yaml 的 Kind 常量翻成人话。
func nodeKindName(k yaml.Kind) string {
	switch k {
	case yaml.SequenceNode:
		return "列表"
	case yaml.MappingNode:
		return "键值对"
	case yaml.AliasNode:
		return "别名"
	default:
		return "未知类型"
	}
}

// ParseIndexSpec 解析「歌曲编号」的字符串写法，返回按升序去重后的序号列表。
//
// 语法与命令行的 -index 完全一致（两边共用这一个函数，避免同一种写法
// 在两处得出不同结果）：
//
//	""          未设置 —— 返回空切片、无错误
//	"3"         单个
//	"1,3,5"     逗号分隔多个
//	"2-6"       闭区间（含两端）
//	"1,3-5,8"   混合
//
// 空格与全角逗号都会被清掉/归一化，方便直接从聊天记录里粘贴。
// 拒绝：空段（"1," / ",1"）、0 与负数、右端小于左端（"5-3"）、非数字内容。
//
// 这个函数故意不 import cmd/mgd（internal/client 是库、cmd 是它的使用者），
// 而是反过来由 cmd/mgd 调用它 —— 单一实现，CLI 与配置文件行为必然一致。
func ParseIndexSpec(spec string) ([]int, error) {
	s := strings.TrimSpace(spec)
	if s == "" {
		return nil, nil
	}
	s = strings.ReplaceAll(s, "，", ",")
	s = strings.ReplaceAll(s, " ", "")

	seen := make(map[int]bool)
	var out []int
	for _, part := range strings.Split(s, ",") {
		if part == "" {
			return nil, fmt.Errorf("编号列表 %q 里有空段（逗号前后不能为空）", spec)
		}
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			// 区间：两端都必须是正整数，且 lo <= hi。
			// 注意 "-1" 这种负数会被 Cut 切成 ("", "1")，
			// 所以这里必须先查空段，否则错误信息里会出现空的编号名。
			if lo == "" || hi == "" {
				return nil, fmt.Errorf("编号 %q 不是数字（整段是 %q，写成了区间但一侧为空）", part, spec)
			}
			a, err := parseIndexNumber(lo, spec)
			if err != nil {
				return nil, err
			}
			b, err := parseIndexNumber(hi, spec)
			if err != nil {
				return nil, err
			}
			if a > b {
				return nil, fmt.Errorf("编号区间 %s-%s 起点大于终点", lo, hi)
			}
			for n := a; n <= b; n++ {
				if !seen[n] {
					seen[n] = true
					out = append(out, n)
				}
			}
			continue
		}
		n, err := parseIndexNumber(part, spec)
		if err != nil {
			return nil, err
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	sort.Ints(out)
	return out, nil
}

// parseIndexNumber 解析单个编号，拒绝 0 与负数。
// raw 只用于错误信息回显，让用户知道出错的那一整段是什么。
func parseIndexNumber(s, raw string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("编号 %q 不是数字（整段是 %q）", s, raw)
	}
	if n < 1 {
		return 0, fmt.Errorf("编号 %d 小于 1（序号从 1 开始，整段是 %q）", n, raw)
	}
	return n, nil
}
