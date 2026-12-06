// Package batchfile 解析批量下载任务文件（一行一个任务）。
//
// 每个任务形如「平台\t关键词\t音质」，也兼容竖线、多空格与全角空格分隔，
// 方便用户直接粘贴终端里已有的列表。
package batchfile

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

// ValidPlatforms 是任务文件支持的平台名（与 cmd/mgd 的 -p 参数一致）。
var ValidPlatforms = []string{"qq", "netease", "kugou", "kuwo", "migu", "soda"}

// platformAliases 是平台名归一化表：大小写与常见中文/别名都收敛到标准名。
var platformAliases = map[string]string{
	"qq": "qq", "qq音乐": "qq", "qq音乐平台": "qq", "tencent": "qq", "腾讯": "qq",
	"netease": "netease",
	"wy":      "netease",
	"网易云":     "netease",
	"网易云音乐":   "netease",
	"163":     "netease",
	"kugou":   "kugou",
	"酷狗":      "kugou",
	"酷狗音乐":    "kugou",
	"酷狗概念版":   "kugou",
	"kuwo":    "kuwo",
	"酷我":      "kuwo",
	"酷我音乐":    "kuwo",
	"migu":    "migu",
	"咪咕":      "migu",
	"咪咕音乐":    "migu",
	"soda":    "soda",
	"汽水":      "soda",
	"汽水音乐":    "soda",
}

// validQualities 与 internal/client/config.go 的 validQuality 集合保持一致
// （复制一份，batchfile 不 import internal 包）。空字符串表示「用默认音质」。
var validQualities = map[string]bool{
	"128": true, "320": true, "flac": true, "high": true,
	"multitrack": true, "magic_128": true, "magic_320": true,
	"magic_flac": true, "magic_high": true, "": true,
}

// Task 是批量任务文件中的一行。
type Task struct {
	Platform string // 归一化后的平台名：qq|netease|kugou|kuwo|migu|soda
	Keyword  string // 搜索关键词/歌曲名/链接（不带 #序号 后缀）
	Quality  string // 音质；空 = 跟随默认配置
	Index    int    // 搜索结果里取第几首（从 1 开始）；0 = 取第一个匹配
	Line     int    // 原始行号（从 1 开始），用于报错定位
}

// String 输出一行可读的任务描述（日志用）。
func (t Task) String() string {
	base := fmt.Sprintf("%s\t%s", t.Platform, t.Keyword)
	if t.Index > 0 {
		base += fmt.Sprintf("#%d", t.Index)
	}
	if t.Quality != "" {
		base += "\t" + t.Quality
	}
	return base
}

// NormalizePlatform 把用户输入的平台名收敛到标准名。
// 返回 (标准名, true) 或 ("", false) 表示不认识。
func NormalizePlatform(s string) (string, bool) {
	key := strings.ToLower(strings.TrimSpace(s))
	if key == "" {
		return "", false
	}
	if name, ok := platformAliases[key]; ok {
		return name, true
	}
	return "", false
}

// ValidQuality 判断音质是否在允许集合内（空串 = 合法，表示用默认）。
func ValidQuality(q string) bool {
	return validQualities[q]
}

// indexSuffixRe 匹配关键词尾部的「#序号」（如 海阔天空#3）。
// 只在关键词**之后**、音质列之前的形式合法：这样用户可以写
// 「kugou 海阔天空#3 flac」而不必新增第四列，老文件完全不受影响。
var indexSuffixRe = regexp.MustCompile(`#(\d+)$`)

// splitIndexSuffix 从关键词里拆出 #序号，返回 (纯关键词, 序号, ok)。
// 序号合法范围 1-999；0、越界、非数字都视为「不是序号」——保留原样
// 当关键词的一部分，避免把歌名里的 #（如 "#that power"）误判。
func splitIndexSuffix(s string) (string, int, bool) {
	m := indexSuffixRe.FindStringSubmatch(s)
	if m == nil {
		return s, 0, false
	}
	n, err := strconv.Atoi(m[1])
	if err != nil || n < 1 || n > 999 {
		return s, 0, false
	}
	kw := strings.TrimSpace(s[:len(s)-len(m[0])])
	if kw == "" {
		// "#3" 这种只剩序号的形式没有关键词，不合法。
		return s, 0, false
	}
	return kw, n, true
}

// Parse 读取批量任务文件。
//
// 规则：
//   - 行首是 # 或 // 的行、空行跳过（空行不占用逻辑，但行号按原始行号记）；
//   - 分隔符支持 |、\t、连续空格与全角空格（　）；
//   - 包裹成对的单引号或双引号会被剥掉；
//   - 首行若第一列是 platform（表头），整行跳过；
//   - 支持「平台+关键词」（音质默认空）与「平台+关键词+音质」两种。
//
// 错误带行号：fmt.Errorf("第 %d 行: %w", line, err)。
func Parse(path string) ([]Task, error) {
	tasks, err := parsePath(path)
	if err != nil {
		return nil, err
	}
	return tasks, nil
}

// parsePath 读取文件并逐行解析；只在 Parse 内部使用，拆出来是为了
// 读文件与行解析分离、报错只带行号。
func parsePath(path string) ([]Task, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("任务文件 %s 不存在", path)
		}
		return nil, fmt.Errorf("读取任务文件 %s: %w", path, err)
	}

	var tasks []Task
	lines := strings.Split(string(data), "\n")
	for i, line := range lines {
		lineNo := i + 1
		// 去掉 Windows 风格的 \r，否则全角/空格切分会带上尾巴。
		line = strings.TrimSuffix(line, "\r")
		task, ok, perr := parseLine(line, lineNo)
		if perr != nil {
			return nil, perr
		}
		if ok {
			tasks = append(tasks, task)
		}
	}
	return tasks, nil
}

// parseLine 解析一行，返回 (Task, ok, error)。
// ok=false 表示该行是注释/空行/表头，应跳过；error 非空表示该行非法。
func parseLine(line string, lineNo int) (Task, bool, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "//") {
		return Task{}, false, nil
	}

	fields := splitFields(trimmed)
	if len(fields) == 0 {
		return Task{}, false, nil // 整行只有空白/分隔符，等价空行
	}

	// 表头行：第一列是 platform 就整行跳过。只在第一行调用方会传，这里
	// 统一判断，行为无害（用户把表头写在中间也跳过）。
	if len(fields) > 0 && strings.EqualFold(fields[0], "platform") {
		return Task{}, false, nil
	}

	platform, ok := NormalizePlatform(fields[0])
	if !ok {
		return Task{}, false, fmt.Errorf("第 %d 行: 未知平台 %q，可选: %s", lineNo, fields[0], strings.Join(ValidPlatforms, "|"))
	}

	if len(fields) < 2 {
		return Task{}, false, fmt.Errorf("第 %d 行: 缺少搜索关键词（格式: 平台\\t关键词\\t音质）", lineNo)
	}
	// 空平台列（如 "\t周杰伦"）归到「缺少平台」这一支：NormalizePlatform 对
	// 空串返回 false，上面已覆盖；这里只补空关键词/空音质列。
	// 只有真正的两列/三列布局才查空列 —— 下面的 keyword 拼接会把
	// "a | b" 这种 SEO 式写法（空格分隔的多个词）折叠成一个关键词。
	if len(fields) <= 3 && fields[1] == "" {
		return Task{}, false, fmt.Errorf("第 %d 行: 搜索关键词为空（格式: 平台\\t关键词\\t音质）", lineNo)
	}

	var keyword, quality string
	switch {
	case len(fields) == 2:
		keyword = fields[1]
		quality = ""
	default:
		// 关键词可能本身含分隔符（例如 "a b"）：中间列用空格拼回，
		// 只把最后一列当作音质候选。这样「qq a b|320」也能正确解析。
		// 注意 len(fields)>3 时（如 "a | b"）不会走到空列校验，所以
		// 这里要显式忽略空串，否则拼出来的关键词会有连续空格。
		for _, f := range fields[1 : len(fields)-1] {
			if keyword != "" {
				keyword += " "
			}
			keyword += f
		}
		quality = fields[len(fields)-1]
	}

	if keyword == "" {
		return Task{}, false, fmt.Errorf("第 %d 行: 搜索关键词为空", lineNo)
	}
	// 关键词里残留的连续空格（"a | b" 折叠时产生）压回一个。
	keyword = collapseSpaces(keyword)
	// 关键词尾部的 #序号 决定取搜索结果的第几首；不带就是第一个匹配。
	keyword, index, _ := splitIndexSuffix(keyword)
	if keyword == "" {
		return Task{}, false, fmt.Errorf("第 %d 行: 搜索关键词为空", lineNo)
	}
	if !ValidQuality(quality) {
		return Task{}, false, fmt.Errorf("第 %d 行: 无效音质 %q，可选: 128|320|flac|high|multitrack|magic_* 或留空", lineNo, quality)
	}

	return Task{
		Platform: platform,
		Keyword:  keyword,
		Index:    index,
		Quality:  quality,
		Line:     lineNo,
	}, true, nil
}

// splitFields 按「|、\t、连续空格/全角空格」切分，并剥掉成对引号。
//
// 空列会被保留为空字符串交给调用方判错："qq\t\t320" -> ["qq", "", "320"]。
// 若静默丢弃空列，音质列就会滑到关键词位置，把用户的排版错误变成
// 静默的错位下载（下载 320 而不是目标歌），所以这里必须显式报错。
//
// 首尾的连续分隔符仍按一个切分处理，避免 "|周杰伦|" 产生奇怪的
// ["", "周杰伦", ""]（首尾空列在 parseLine 会以「缺少平台/关键词」报错）。
// splitFields 把一行切成列。
//
// 分隔符分两类：
//   - 硬分隔符（Tab / 竖线）：每一列都要单独占位，空列会真的产出一个空串。
//     这样才能把 `qq\t\t320` 这种排版错误报出来，而不是静默把音质滑到关键词位。
//   - 软分隔符（各种空白，含全角空格 U+3000、不换行空格 U+00A0）：连续多个
//     折叠成一个。用户从别处粘贴时常混用 `|` 和空格，若这里也严格占位，
//     `a | b | 320` 就会变成 7 列、关键词变成空串。
//
// 规则：遇到硬分隔符 -> flush 当前列；遇到软分隔符 -> 只有当前列已有内容才
// flush（等价于「折叠连续软分隔符」，且不会吞掉第一个硬分隔符产生的空列）。
func splitFields(s string) []string {
	var (
		out []string
		cur strings.Builder
		// started 标记「本行已经开始产出内容」，用于吃掉行首多余分隔符。
		started bool
		// pending 标记「刚吃掉一个硬分隔符、下一列还没开始写」——只有它能让
		// 连续硬分隔符之间真的夹出一个空列，也是 `qq\t\t320` 能被报错的前提。
		pending bool
	)
	flush := func() {
		out = append(out, unquote(cur.String()))
		cur.Reset()
		started = false
	}
	for _, r := range s {
		switch {
		case r == '|' || r == '\t':
			// 硬分隔符：严格占位。行首的那个不吃出空列（"\t周杰伦" 是
			// 常见的缩进写法），但第二个起必须占位。
			if !started && !pending {
				pending = true
				continue
			}
			flush()
			pending = true
		case unicode.IsSpace(r):
			// 软分隔符：连续空白折叠成一个，永不产生空列。用户从别处
			// 粘贴时常混用 `|` 和空格，若这里也严格占位，
			// `a | b | 320` 就会变成 7 列、关键词变成空串。
			if started {
				flush()
			}
		default:
			cur.WriteRune(r)
			started = true
			pending = false
		}
	}
	// 行尾的硬分隔符不补空列，否则每行都多出一个字段。
	if started {
		flush()
	}
	return out
}

// collapseSpaces 把连续空白压成一个半角空格，并去掉首尾空白。
func collapseSpaces(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// unquote 剥掉成对的单引号或双引号。
func unquote(s string) string {
	if len(s) >= 2 {
		first, last := s[0], s[len(s)-1]
		if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
			return s[1 : len(s)-1]
		}
	}
	return s
}
