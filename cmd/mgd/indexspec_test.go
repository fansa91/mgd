package main

import (
	"flag"
	"reflect"
	"testing"

	"mgd/internal/client"
)

// 三种合法形式都由 internal/client.ParseIndexSpec 保证，
// 这里只验证 indexSpec 的 flag 协议适配：String/Set/set/parse/缓存。
func TestIndexSpecParseForms(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want []int
	}{
		{"", nil},
		{"3", []int{3}},
		{"1,3,5", []int{1, 3, 5}},
		{"2-6", []int{2, 3, 4, 5, 6}},
		{"1,3-5,8", []int{1, 3, 4, 5, 8}},
	} {
		var s indexSpec
		if err := s.Set(tc.in); err != nil {
			t.Fatalf("Set(%q): %v", tc.in, err)
		}
		got, err := s.parse()
		if err != nil {
			t.Fatalf("parse(%q): %v", tc.in, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("parse(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// 无效输入必须在 Set 之后的 parse 才报错 —— Set 本身永不失败，
// 这样配置文件里的坏值也能被灌进来再统一报「配置里的 index 无效」。
func TestIndexSpecDeferValidationToParse(t *testing.T) {
	var s indexSpec
	if err := s.Set("1,x,3"); err != nil {
		t.Fatalf("Set 应永不为空语法报错: %v", err)
	}
	if s.indices != nil {
		t.Error("Set 不应触发解析")
	}
	if _, err := s.parse(); err == nil {
		t.Error("含非数字时应报错")
	}
}

// 命令行与配置必须共用同一套语义：同样的字符串在两边得到同样的序号列表。
func TestIndexSpecSharesSemanticsWithConfig(t *testing.T) {
	for _, in := range []string{"3", "1,3,5", "2-6", "1,3-5,8", "", "1,1,3"} {
		cliGot, cliErr := (&indexSpec{raw: in}).parse()
		cfgGot, cfgErr := client.ParseIndexSpec(in)
		if (cliErr == nil) != (cfgErr == nil) {
			t.Errorf("%q: CLI 错误=%v 配置错误=%v", in, cliErr, cfgErr)
			continue
		}
		if !reflect.DeepEqual(cliGot, cfgGot) {
			t.Errorf("%q: CLI=%v 配置=%v", in, cliGot, cfgGot)
		}
	}
}

// set() 的语义：空白字符串等于没设置。配置文件里的
// index = "   " 不该被当成「用户选了空白编号」。
func TestIndexSpecSetBlankMeansUnset(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want bool
	}{
		{"", false},
		{"   ", false},
		{"0", true}, // "0" 是非空字符串：设置过、但内容无效，parse 时报错
		{"1", true},
		{"1,3-5", true},
	} {
		var s indexSpec
		if err := s.Set(tc.in); err != nil {
			t.Fatal(err)
		}
		if got := s.set(); got != tc.want {
			t.Errorf("set(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
}

// parse 结果要缓存：调用方在 loop 里反复 parse 同一个 spec
// （例如 5 个消费点各查一次），不该每次都重排一遍。
// 验证方式：手动填一个哨兵缓存，parse 必须原样返回它。
func TestIndexSpecParseCaches(t *testing.T) {
	var s indexSpec
	if err := s.Set("1,3-5"); err != nil {
		t.Fatal(err)
	}
	first, err := s.parse()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first, []int{1, 3, 4, 5}) {
		t.Fatalf("首次解析 = %v", first)
	}
	sentinel := []int{99}
	s.indices = sentinel
	s.hasCache = true
	s.cachedRaw = "1,3-5" // 标明这份哨兵就是为当前 raw 算的
	second, err := s.parse()
	if err != nil {
		t.Fatal(err)
	}
	if &second[0] != &sentinel[0] {
		t.Error("parse 未复用缓存，每次都重算")
	}
	// 顺手确认 raw 不变时重复调用命中同一份缓存（哨兵依旧）。
	third, err := s.parse()
	if err != nil {
		t.Fatal(err)
	}
	if &third[0] != &sentinel[0] {
		t.Error("raw 未变时缓存应持续命中")
	}
}

// Set 必须作废缓存：否则「命令行覆盖配置」时，新值会配上旧配置的缓存序号。
func TestIndexSpecSetInvalidatesCache(t *testing.T) {
	var s indexSpec
	if err := s.Set("1,3"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.parse(); err != nil {
		t.Fatal(err)
	}
	if err := s.Set("7"); err != nil {
		t.Fatal(err)
	}
	s.indices = []int{42}
	s.hasCache = true
	s.cachedRaw = "1,3" // 模拟「上一份 raw 的缓存还挂着」，但 current raw 已是 "7"
	got, err := s.parse()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []int{7}) {
		t.Errorf("Set 后未重算: %v", got)
	}
}

// String() 返回原始字符串而非解析结果，nil 接收者也必须安全 ——
// flag 的 PrintDefaults 会无条件调用 String()。
func TestIndexSpecStringNilSafe(t *testing.T) {
	var s indexSpec
	if err := s.Set("1,3-5"); err != nil {
		t.Fatal(err)
	}
	if s.String() != "1,3-5" {
		t.Errorf("String() = %q，应原样返回", s.String())
	}
	if _, err := s.parse(); err != nil {
		t.Fatal(err)
	}
	if s.String() != "1,3-5" {
		t.Error("parse 不应改变 String 的输入")
	}
	var np *indexSpec
	if np.String() != "" {
		t.Errorf("nil String() = %q，应为空", np.String())
	}
}

// 同一 flag 注册多个名字（-index/-i/-n）时，后一次 Set 覆盖前一次。
// 这是「命令行赢过配置文件」的实现基础：配置值先灌进来，
// 命令行一到就整体替换，而不是拼成 "1,3" 这种四不像。
func TestIndexSpecSpecVarOverridesRatherThanMerges(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	var spec indexSpec
	fs.Var(&spec, "index", "选哪几首")
	fs.Var(&spec, "i", "-index 的短名")
	fs.Var(&spec, "n", "-index 的别名")

	if err := fs.Parse([]string{"-index", "1,3-5"}); err != nil {
		t.Fatal(err)
	}
	// 短名/别名各自单独跑，都应整体替换而不是拼接。
	for _, args := range [][]string{
		{"-i", "7"},
		{"-n", "2,4"},
		{"-index", "1,3-5,8"},
	} {
		if err := fs.Parse(args); err != nil {
			t.Fatal(err)
		}
		got, err := spec.parse()
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		want, _ := client.ParseIndexSpec(args[len(args)-1])
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%v: 覆盖语义错，得到 %v 期望 %v", args, got, want)
		}
		if spec.raw != args[len(args)-1] {
			t.Errorf("%v: raw = %q，应被整体替换", args, spec.raw)
		}
	}
}

// 空输入不报错也不返回下标：调用方靠「空 + 无错」判定「只搜不下载」。
func TestIndexSpecEmptyIsNotError(t *testing.T) {
	var s indexSpec
	if err := s.Set(""); err != nil {
		t.Fatal(err)
	}
	got, err := s.parse()
	if err != nil || got != nil {
		t.Errorf("空 spec = %v / %v，应为 nil / nil", got, err)
	}
	if s.set() {
		t.Error("空 spec 不应算 set")
	}
}

// 解析层不设上限："有几条结果"只有消费点知道。写 8 但只有 2 条时，
// 解析照常返回 [8]，由 pickIndices 按 len 过滤 —— 职责分开，
// 解析器才能同时服务 CLI 与配置文件。
func TestIndexSpecParseHasNoUpperBound(t *testing.T) {
	var s indexSpec
	if err := s.Set("8"); err != nil {
		t.Fatal(err)
	}
	got, err := s.parse()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, []int{8}) {
		t.Fatalf("解析层 = %v", got)
	}
}
