package client

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestParseIndexSpec 覆盖 -index / 配置 index 共用的那一套语法。
// 这张表就是「用户能想到的大部分写法」的清单，加新语法时先在这里加用例。
func TestParseIndexSpec(t *testing.T) {
	ok := []struct {
		in   string
		want []int
	}{
		// 空/空白 = 未设置：不是错误，交由调用方决定「不下载」。
		{"", nil},
		{"   ", nil},
		// 单个
		{"3", []int{3}},
		{" 3 ", []int{3}}, // 前后空格容忍（方便粘贴终端输出）
		// 多个
		{"1,3,5", []int{1, 3, 5}},
		{"5,3,1", []int{1, 3, 5}}, // 升序归一，调用方不必自己排序
		{"1,1,3", []int{1, 3}},    // 去重：重复编号只下一遍
		// 区间
		{"2-6", []int{2, 3, 4, 5, 6}},
		{"3-3", []int{3}}, // 单点区间合法
		{"1-4", []int{1, 2, 3, 4}},
		// 混合
		{"1,3-5,8", []int{1, 3, 4, 5, 8}},
		{"8,6-7,1", []int{1, 6, 7, 8}},
		{"1,3-5,5,6", []int{1, 3, 4, 5, 6}}, // 区间与单点重叠仍去重
		// 中文标点与空格：从聊天记录/文档粘贴过来也要能用
		{"1，3", []int{1, 3}},
		{"1, 3 , 5", []int{1, 3, 5}},
		{"1 ，3-5， 8", []int{1, 3, 4, 5, 8}},
		// 大区间不在解析期拦：范围校验在消费点做（那里才知道有几首）
		{"1-100", []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20,
			21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31, 32, 33, 34, 35, 36, 37, 38, 39, 40,
			41, 42, 43, 44, 45, 46, 47, 48, 49, 50, 51, 52, 53, 54, 55, 56, 57, 58, 59, 60,
			61, 62, 63, 64, 65, 66, 67, 68, 69, 70, 71, 72, 73, 74, 75, 76, 77, 78, 79, 80,
			81, 82, 83, 84, 85, 86, 87, 88, 89, 90, 91, 92, 93, 94, 95, 96, 97, 98, 99, 100}},
	}
	for _, tc := range ok {
		got, err := ParseIndexSpec(tc.in)
		if err != nil {
			t.Errorf("ParseIndexSpec(%q) 报错: %v（应合法）", tc.in, err)
			continue
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("ParseIndexSpec(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	bad := []struct {
		in   string
		want string // 错误信息里必须出现的片段
	}{
		{"1,", "空段"},
		{",1", "空段"},
		{"1,,2", "空段"},
		{"0", "小于 1"},
		{"-1", "编号 \"-1\" 不是数字"}, // "-1" 会被当成区间 "-" 切开
		{"1,0,3", "小于 1"},
		{"0-5", "小于 1"},
		{"abc", "不是数字"},
		{"1,x,3", "不是数字"},
		{"5-3", "起点大于终点"},
		{"8-2,1", "起点大于终点"},
		{"1-", "不是数字"}, // 空右端
		{"-5", "不是数字"},
	}
	for _, tc := range bad {
		_, err := ParseIndexSpec(tc.in)
		if err == nil {
			t.Errorf("ParseIndexSpec(%q) 应报错，却成功了", tc.in)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("ParseIndexSpec(%q) 错误 %q 未包含 %q", tc.in, err.Error(), tc.want)
		}
	}
}

// 错误信息必须带回原始输入：用户对着 `-index 1,3-5,8` 排查时，
// 只报「编号 a 不是数字」是猜不出哪一段写错的。
func TestParseIndexSpecErrorCarriesRawInput(t *testing.T) {
	_, err := ParseIndexSpec("1,a,3")
	if err == nil {
		t.Fatal("应报错")
	}
	if !strings.Contains(err.Error(), "1,a,3") {
		t.Errorf("错误信息未回显整段: %q", err.Error())
	}
}

// TestFlexIndexThreeFormats 确认 index 字段三种格式都同时接受数字与字符串。
//
// 这是向后兼容的核心用例：老配置写 `index: 1`（数字），新语法写
// `index: "1,3-5"`（字符串），两者都必须能加载。
func TestFlexIndexThreeFormats(t *testing.T) {
	cases := []struct {
		name   string
		file   string
		body   string
		want   flexIndex
		parsed []int
	}{
		{
			name: "json int（老写法）",
			file: "config.json",
			body: `{"default": {"index": 1}}`,
			want: "1", parsed: []int{1},
		},
		{
			name: "json string（新写法）",
			file: "config.json",
			body: `{"default": {"index": "1,3-5"}}`,
			want: "1,3-5", parsed: []int{1, 3, 4, 5},
		},
		{
			name: "toml int（老写法）",
			file: "config.toml",
			body: "[default]\nindex = 1\n",
			want: "1", parsed: []int{1},
		},
		{
			name: "toml string（新写法）",
			file: "config.toml",
			body: "[default]\nindex = \"3,8\"\n",
			want: "3,8", parsed: []int{3, 8},
		},
		{
			name: "yaml int（老写法）",
			file: "config.yaml",
			body: "default:\n  index: 1\n",
			want: "1", parsed: []int{1},
		},
		{
			name: "yaml string（新写法）",
			file: "config.yaml",
			body: "default:\n  index: \"2-4\"\n",
			want: "2-4", parsed: []int{2, 3, 4},
		},
		{
			name: "yaml 未写 index（新默认：不下载）",
			file: "config.yaml",
			body: "default:\n  saveDir: /tmp\n",
			want: "", parsed: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, tc.file)
			if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
				t.Fatalf("写文件: %v", err)
			}
			cfg, err := LoadConfigAny(path)
			if err != nil {
				t.Fatalf("LoadConfigAny: %v", err)
			}
			if cfg.Default.Index != tc.want {
				t.Errorf("index = %q, want %q", cfg.Default.Index, tc.want)
			}
			got, perr := ParseIndexSpec(string(cfg.Default.Index))
			if perr != nil {
				t.Fatalf("解析: %v", perr)
			}
			if !reflect.DeepEqual(got, tc.parsed) {
				t.Errorf("解析结果 = %v, want %v", got, tc.parsed)
			}
		})
	}
}

// 配置里 index 写错时必须是「加载即报错」，而不是等到下载时才炸 ——
// 一个拼错的配置不该让人先搜完、看到结果、点下载才失败。
func TestConfigIndexInvalidRejectedAtLoad(t *testing.T) {
	for _, tc := range []struct{ file, body string }{
		{"config.json", `{"default": {"index": "1,x"}}`},
		{"config.json", `{"default": {"index": "0"}}`},
		{"config.json", `{"default": {"index": "5-3"}}`},
		{"config.json", `{"default": {"index": "1,"}}`},
		{"config.json", `{"default": {"index": [1,2]}}`},
	} {
		dir := t.TempDir()
		path := filepath.Join(dir, tc.file)
		if err := os.WriteFile(path, []byte(tc.body), 0o644); err != nil {
			t.Fatalf("写文件: %v", err)
		}
		if _, err := LoadConfigAny(path); err == nil {
			t.Errorf("%s 写 %s 应报错，却加载成功", tc.file, tc.body)
		}
	}
}

// 未指定 index 时默认值是空串（= 只搜不下载），不再是旧的 1。
// 这条就是「默认搜索不下载」在配置层的落点。
func TestConfigDefaultIndexIsEmpty(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"platforms": {}}`), 0o644); err != nil {
		t.Fatalf("写文件: %v", err)
	}
	cfg, err := LoadConfigAny(path)
	if err != nil {
		t.Fatalf("LoadConfigAny: %v", err)
	}
	if cfg.Default.Index != "" {
		t.Errorf("默认 index = %q，期望空串（未指定 = 不下载）", cfg.Default.Index)
	}
	got, perr := ParseIndexSpec(string(cfg.Default.Index))
	if perr != nil || got != nil {
		t.Errorf("空 index 应解析为空列表，得到 %v / %v", got, perr)
	}
}

// 覆盖层规则跟着改：字符串用「非空」判断，布尔与数字沿用旧规则不变。
func TestOverrideIndexStringRule(t *testing.T) {
	dst := &Config{Default: DefaultConfig{Index: "1"}}
	src := &Config{Default: DefaultConfig{Index: ""}}
	mergeConfig(dst, src)
	if dst.Default.Index != "1" {
		t.Errorf("空 index 不应覆盖，得到 %q", dst.Default.Index)
	}
	src = &Config{Default: DefaultConfig{Index: "1,3-5"}}
	mergeConfig(dst, src)
	if dst.Default.Index != "1,3-5" {
		t.Errorf("非空 index 应覆盖，得到 %q", dst.Default.Index)
	}
}
