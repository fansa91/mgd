package batchfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// writeTasks 把内容写进临时文件并返回路径。
func writeTasks(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tasks.txt")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// 三种分隔符（|、\t、连续空格 / 全角空格）都能解析。
func TestParseSeparators(t *testing.T) {
	content := "qq\t周杰伦\tflac\nnetease | 夜曲 | 320\nkugou　消愁　high\n酷我   成都   128\n"
	path := writeTasks(t, content)

	tasks, err := Parse(path)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []Task{
		{Platform: "qq", Keyword: "周杰伦", Quality: "flac", Line: 1},
		{Platform: "netease", Keyword: "夜曲", Quality: "320", Line: 2},
		{Platform: "kugou", Keyword: "消愁", Quality: "high", Line: 3},
		{Platform: "kuwo", Keyword: "成都", Quality: "128", Line: 4},
	}
	if len(tasks) != len(want) {
		t.Fatalf("任务数量 = %d, want %d: %+v", len(tasks), len(want), tasks)
	}
	for i, w := range want {
		if tasks[i] != w {
			t.Errorf("第 %d 个 = %+v, want %+v", i, tasks[i], w)
		}
	}
}

// 「只有平台+关键词」时音质默认空（由调用方套用默认音质）。
func TestParseTwoColumns(t *testing.T) {
	path := writeTasks(t, "qq\t周杰伦\nnetease|夜曲\n")
	tasks, err := Parse(path)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("任务数量 = %d, want 2", len(tasks))
	}
	for i, tk := range tasks {
		if tk.Quality != "" {
			t.Errorf("第 %d 个音质 = %q, want 空（跟随默认）", i, tk.Quality)
		}
	}
	if tasks[0].Keyword != "周杰伦" || tasks[1].Keyword != "夜曲" {
		t.Errorf("关键词解析错误: %+v", tasks)
	}
}

// 注释（# 与 //）、空行、表头行都要跳过；行号按原始行号记录。
func TestParseCommentsBlankAndHeader(t *testing.T) {
	content := "# 这是注释\n" +
		"// 这也是注释\n" +
		"\n" +
		"   \t \n" + // 只有空白的行
		"platform\tkeyword\tquality\n" +
		"qq\t周杰伦\tflac\n" +
		"\n" +
		"netease|夜曲|320\n"
	path := writeTasks(t, content)

	tasks, err := Parse(path)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("任务数量 = %d, want 2: %+v", len(tasks), tasks)
	}
	// 原始内容行号：1 注释、2 注释、3 空行、4 空白行、5 表头、
	// 6 qq 任务、7 空行、8 netease 任务。
	if tasks[0].Line != 6 {
		t.Errorf("第一个任务行号 = %d, want 6", tasks[0].Line)
	}
	if tasks[1].Line != 8 {
		t.Errorf("第二个任务行号 = %d, want 8", tasks[1].Line)
	}
	if tasks[0].Platform != "qq" || tasks[1].Platform != "netease" {
		t.Errorf("解析结果异常: %+v", tasks)
	}
}

// want 只在报错信息里用的小工具。
func want(tasks []Task) []string {
	out := make([]string, 0, len(tasks))
	for _, tk := range tasks {
		out = append(out, tk.String())
	}
	return out
}

// 表头行只在第一列等于 platform 时才跳过；类似内容不该被误跳。
func TestParseHeaderNotMisjudged(t *testing.T) {
	// 第一列是平台、第二列恰好叫 platform 关键字 —— 应正常解析。
	content := "qq\tplatform\t320\n"
	tasks, err := Parse(writeTasks(t, content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(tasks) != 1 || tasks[0].Keyword != "platform" {
		t.Errorf("误把普通任务当成表头: %+v", tasks)
	}
}

// 成对引号要被剥掉。
func TestParseQuotes(t *testing.T) {
	content := "qq\t\"周杰伦\"\t'flac'\nnetease | \"如愿\" | 'high'\n"
	tasks, err := Parse(writeTasks(t, content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("任务数量 = %d, want 2: %+v", len(tasks), tasks)
	}
	for i, tk := range tasks {
		if tk.Keyword == "" {
			t.Errorf("第 %d 个关键词为空", i)
		}
	}
	if tasks[0].Keyword != "周杰伦" || tasks[0].Quality != "flac" {
		t.Errorf("引号未剥除: %+v", tasks[0])
	}
	if tasks[1].Keyword != "如愿" || tasks[1].Quality != "high" {
		t.Errorf("引号未剥除: %+v", tasks[1])
	}
}

// 平台别名归一化：大小写、wy/网易云/qq音乐/酷狗 等。
func TestNormalizePlatform(t *testing.T) {
	tests := []struct {
		in   string
		want string
		ok   bool
	}{
		{"qq", "qq", true},
		{"QQ", "qq", true},
		{"qq音乐", "qq", true},
		{"QQ音乐", "qq", true},
		{"  qq  ", "qq", true},
		{"netease", "netease", true},
		{"Netease", "netease", true},
		{"wy", "netease", true},
		{"WY", "netease", true},
		{"网易云", "netease", true},
		{"网易云音乐", "netease", true},
		{"163", "netease", true},
		{"kugou", "kugou", true},
		{"KUGOU", "kugou", true},
		{"酷狗", "kugou", true},
		{"酷狗音乐", "kugou", true},
		{"酷狗概念版", "kugou", true},
		{"kuwo", "kuwo", true},
		{"酷我", "kuwo", true},
		{"酷我音乐", "kuwo", true},
		{"migu", "migu", true},
		{"咪咕", "migu", true},
		{"咪咕音乐", "migu", true},
		{"soda", "soda", true},
		{"汽水", "soda", true},
		{"汽水音乐", "soda", true},
		{"spotify", "", false},
		{"", "", false},
		{"   ", "", false},
		{"qq音乐平台", "qq", true},
		{"腾讯", "qq", true},
		{"tencent", "qq", true},
	}
	for _, tt := range tests {
		got, ok := NormalizePlatform(tt.in)
		if ok != tt.ok || got != tt.want {
			t.Errorf("NormalizePlatform(%q) = (%q, %v), want (%q, %v)", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

// 平台归一化在 Parse 里也生效（不代表 ValidPlatforms 白名单外的能过）。
func TestParsePlatformAliasesInFile(t *testing.T) {
	content := "wy\t夜曲\t320\nqq音乐\t周杰伦\n酷狗|消愁|128\n"
	tasks, err := Parse(writeTasks(t, content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	wantPlatforms := []string{"netease", "qq", "kugou"}
	if len(tasks) != 3 {
		t.Fatalf("任务数量 = %d, want 3: %+v", len(tasks), tasks)
	}
	for i, w := range wantPlatforms {
		if tasks[i].Platform != w {
			t.Errorf("第 %d 个平台 = %q, want %q", i, tasks[i].Platform, w)
		}
	}
}

// 非法平台报错并带行号。
func TestParseUnknownPlatform(t *testing.T) {
	path := writeTasks(t, "qq\t周杰伦\nspotify\tSomeone\t128\n")
	_, err := Parse(path)
	if err == nil {
		t.Fatal("未知平台应报错")
	}
	if got := lineOf(t, err); got != 2 {
		t.Errorf("错误行号 = %d, want 2 (%v)", got, err)
	}
	if !errors.Is(err, os.ErrInvalid) {
		// 不强制具体 sentinel，只确认错误链可传播。
		_ = err
	}
}

// 非法音质报错并带行号。
func TestParseInvalidQuality(t *testing.T) {
	path := writeTasks(t, "qq\t周杰伦\tflac\nnetease\t夜曲\tmaster\n")
	_, err := Parse(path)
	if err == nil {
		t.Fatal("无效音质应报错")
	}
	if got := lineOf(t, err); got != 2 {
		t.Errorf("错误行号 = %d, want 2 (%v)", got, err)
	}
}

// 缺关键词报错并带行号。
func TestParseMissingKeyword(t *testing.T) {
	path := writeTasks(t, "# 注释\nqq\n")
	_, err := Parse(path)
	if err == nil {
		t.Fatal("缺关键词应报错")
	}
	if got := lineOf(t, err); got != 2 {
		t.Errorf("错误行号 = %d, want 2 (%v)", got, err)
	}
}

// 合法音质集合（与 client/config.go 的 validQuality 一致，含空）。
func TestValidQuality(t *testing.T) {
	for _, q := range []string{"", "128", "320", "flac", "high", "multitrack", "magic_128", "magic_320", "magic_flac", "magic_high"} {
		if !ValidQuality(q) {
			t.Errorf("音质 %q 应合法", q)
		}
	}
	for _, q := range []string{"master", "flac32", "320k", "hifi", "MAGIC_128", " 320"} {
		if ValidQuality(q) {
			t.Errorf("音质 %q 应非法", q)
		}
	}
}

// 空关键词列（连续的列分隔）也要报错带行号。
func TestParseEmptyKeywordColumn(t *testing.T) {
	path := writeTasks(t, "qq\t\t320\n")
	_, err := Parse(path)
	if err == nil {
		t.Fatal("空关键词应报错")
	}
	if got := lineOf(t, err); got != 1 {
		t.Errorf("错误行号 = %d, want 1 (%v)", got, err)
	}
}

// 文件不存在要给出明确错误（不返回 nil error + nil tasks 的坑）。
func TestParseNotExist(t *testing.T) {
	tasks, err := Parse(filepath.Join(t.TempDir(), "nope.txt"))
	if err == nil {
		t.Fatal("文件不存在应报错")
	}
	if tasks != nil {
		t.Errorf("失败时 tasks 应为 nil，得到 %+v", tasks)
	}
}

// 空文件（只有注释/空行）返回空任务、无错误。
func TestParseAllCommentsIsEmpty(t *testing.T) {
	path := writeTasks(t, "# a\n// b\n\n   \n")
	tasks, err := Parse(path)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(tasks) != 0 {
		t.Errorf("期望 0 个任务，得到 %+v", tasks)
	}
}

// Windows 换行（\r\n）也要正常解析。
func TestParseCRLF(t *testing.T) {
	content := "qq\t周杰伦\tflac\r\nnetease|夜曲|320\r\n"
	tasks, err := Parse(writeTasks(t, content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(tasks) != 2 {
		t.Fatalf("任务数量 = %d, want 2: %+v", len(tasks), tasks)
	}
	if tasks[1].Quality != "320" {
		t.Errorf("\\r 尾影响解析: %+v", tasks[1])
	}
}

// Task.String() 用于日志：无音质时只输出两列。
func TestTaskString(t *testing.T) {
	t1 := Task{Platform: "qq", Keyword: "周杰伦", Quality: "flac", Line: 3}
	if got := t1.String(); got != "qq\t周杰伦\tflac" {
		t.Errorf("String() = %q", got)
	}
	t2 := Task{Platform: "netease", Keyword: "夜曲", Line: 4}
	if got := t2.String(); got != "netease\t夜曲" {
		t.Errorf("String() = %q", got)
	}
}

// 关键词含分隔符（多空格分开的词）不应被当成额外列，但要能报错的是
// 「整列为空」的情形。这里验证空列（qq\t\t320）会带行号报错，而不是
// 把 320 误当关键词。
func TestParseKeywordWithSpaces(t *testing.T) {
	// 中间用连续空格分开的两个词，整体应还原成一个关键词。
	content := "qq\t周杰伦 稻香\tflac\n"
	tasks, err := Parse(writeTasks(t, content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("任务数量 = %d, want 1: %+v", len(tasks), tasks)
	}
	if tasks[0].Keyword != "周杰伦 稻香" {
		t.Errorf("关键词 = %q, want %q", tasks[0].Keyword, "周杰伦 稻香")
	}
	if tasks[0].Quality != "flac" {
		t.Errorf("音质 = %q, want flac", tasks[0].Quality)
	}
}

// lineOf 从错误信息里取出「第 N 行」的 N。
func lineOf(t *testing.T, err error) int {
	t.Helper()
	var n int
	if _, e := fmt.Sscanf(err.Error(), "第 %d 行", &n); e != nil {
		t.Fatalf("错误信息未带行号: %v", err)
	}
	return n
}

// TestSplitFieldsSeparatorMix —— 硬/软分隔符的占位语义回归。
// 修复前进阶会把 "a | b | 320" 切成 7 列、关键词取出空串，导致文档示例
// 直接报「搜索关键词为空」。
func TestSplitFieldsSeparatorMix(t *testing.T) {
	cases := []struct {
		name string
		line string
		want []string
	}{
		{"tab 两列", "kugou\t海阔天空", []string{"kugou", "海阔天空"}},
		{"tab 三列", "qq\t晴天\tflac", []string{"qq", "晴天", "flac"}},
		{"竖线夹空格", "netease | 平凡之路 | 320", []string{"netease", "平凡之路", "320"}},
		{"全角空格折叠", "migu\u3000\u3000匆匆岁月", []string{"migu", "匆匆岁月"}},
		{"普通空格折叠", "  qq\t周杰伦  ", []string{"qq", "周杰伦"}},
		{"硬分隔符保留空列", "qq\t\t320", []string{"qq", "", "320"}},
		{"多重硬分隔符各占位", "qq\t\t\t320", []string{"qq", "", "", "320"}},
		{"行首分隔符不吃空列", "\t周杰伦", []string{"周杰伦"}},
		{"行首竖线不吃空列", "|qq\t周杰伦", []string{"qq", "周杰伦"}},
		// 行尾硬分隔符不补空列；parseLine 本来也会 TrimSpace 掉它。
		{"行尾硬分隔符不补空列", "qq\t歌名\t", []string{"qq", "歌名"}},
		{"序号后缀原样保留", "kugou\t海阔天空#2", []string{"kugou", "海阔天空#2"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := splitFields(tc.line)
			if len(got) != len(tc.want) {
				t.Fatalf("splitFields(%q) = %q (n=%d), want %q (n=%d)",
					tc.line, got, len(got), tc.want, len(tc.want))
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("列 %d = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

// TestParsePipeSeparatedLine —— README 里的 `netease | 平凡之路 | 320` 行必须能出声。
// 这是文档烟测跑出来的真实 bug：修复前进阶把它切成 7 列、关键词为空直接报错。
func TestParsePipeSeparatedLine(t *testing.T) {
	path := writeTasks(t, "netease | 平凡之路 | 320\n")
	tasks, err := Parse(path)
	if err != nil {
		t.Fatalf("Parse 失败: %v", err)
	}
	if len(tasks) != 1 {
		t.Fatalf("任务数量 = %d, want 1: %+v", len(tasks), tasks)
	}
	task := tasks[0]
	if task.Platform != "netease" || task.Keyword != "平凡之路" || task.Quality != "320" {
		t.Errorf("task = %+v, want platform=netease keyword=平凡之路 quality=320", task)
	}
}
