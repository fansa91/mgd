package main

import (
	"flag"
	"os"
	"strings"
	"testing"
)

// searchOnlySummary 的措辞要带上「未下载」，否则用户无法从输出判断
// 为什么没有文件落盘（尤其是 -S 与 -i 编号一起给的时候）。
func TestSearchOnlySummary(t *testing.T) {
	for _, tc := range []struct {
		n    int
		noun string
		want string
	}{
		{1, "条结果", "共 1 条结果（-search-only 已启用，未下载）"},
		{30, "条结果", "共 30 条结果（-search-only 已启用，未下载）"},
		{5, "个专辑", "共 5 个专辑（-search-only 已启用，未下载）"},
		{12, "个歌单", "共 12 个歌单（-search-only 已启用，未下载）"},
		{3, "个 MV", "共 3 个 MV（-search-only 已启用，未下载）"},
		{0, "个 MV", "共 0 个 MV（-search-only 已启用，未下载）"},
	} {
		got := searchOnlySummary(tc.n, tc.noun)
		if got != tc.want {
			t.Errorf("searchOnlySummary(%d, %q) = %q, want %q", tc.n, tc.noun, got, tc.want)
		}
	}
}

// 措辞必须自解释：只搜不下是世界各地 CLI 的常见期望，
// 但摘要行是唯一的确认信号，漏掉「未下载」会让人以为搜完就下了。
func TestSearchOnlySummaryStatesNoDownload(t *testing.T) {
	for _, noun := range []string{"条结果", "个专辑", "个 MV"} {
		got := searchOnlySummary(7, noun)
		if !strings.Contains(got, "-search-only") || !strings.Contains(got, "未下载") {
			t.Errorf("noun=%q 得到 %q，缺少开关名或未下载声明", noun, got)
		}
	}
}

// newTestFlagSet 造一个不碰全局 flag.CommandLine 的注册器，
// 这样测试之间不会互相污染（flag 包的全局注册表不可重置）。
func newTestFlagSet() *flagSet {
	fs := flag.NewFlagSet("mgd-test", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	return &flagSet{fs: fs, set: make(map[string]bool)}
}

// -search-only 必须以 alias 机制注册全部三个名字，否则用户敲
// `-S` 时 flag 包报 unknown flag，功能等于不存在。
func TestSearchOnlyFlagRegistration(t *testing.T) {
	for _, name := range []string{"search-only", "so", "S"} {
		fs := newTestFlagSet()
		var searchOnly bool
		fs.BoolVar(&searchOnly, false, "只搜索不下载", "search-only", "so", "S")

		if err := fs.fs.Parse([]string{"-" + name}); err != nil {
			t.Fatalf("解析 -%s 失败: %v（别名没注册上，用户会拿到 unknown flag）", name, err)
		}
		if !searchOnly {
			t.Errorf("-%s 解析成功但变量仍为 false，名字没绑到同一目标", name)
		}
	}
}

// 三个名字必须指向同一个变量：写 -so 生效，写 -S 也要生效，
// 不能出现「换个写法就悄悄回到下载模式」。
func TestSearchOnlyAliasesShareOneTarget(t *testing.T) {
	fs := newTestFlagSet()
	var searchOnly bool
	fs.BoolVar(&searchOnly, false, "只搜索不下载", "search-only", "so", "S")

	if err := fs.fs.Parse([]string{"-S"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !searchOnly {
		t.Fatal("-S 未置位")
	}

	searchOnly = false
	if err := fs.fs.Parse([]string{"-so"}); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !searchOnly {
		t.Error("-so 未置位：别名指向了不同变量")
	}
}

// 默认必须是 false：不带 -S 时下载链路一行都不能少，
// 否则这个开关会悄悄改变既有行为。
func TestSearchOnlyDefaultsFalse(t *testing.T) {
	fs := newTestFlagSet()
	var searchOnly bool
	fs.BoolVar(&searchOnly, false, "只搜索不下载", "search-only", "so", "S")

	if err := fs.fs.Parse(nil); err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if searchOnly {
		t.Error("未显式指定时 -search-only 应为 false，否则会破坏既有下载行为")
	}
}
