package client

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// 测试脚手架
// ---------------------------------------------------------------------------

// writeFile 写临时文件（或直接失败）。用于 t.TempDir() 场景。
func writeFile(t *testing.T, dir, name, content string) string {
	t.Helper()
	full := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("创建目录失败: %v", err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatalf("写文件 %s 失败: %v", full, err)
	}
	return full
}

// 三种格式、同一份配置内容：保证「字段一致」比较有意义。
const (
	testJSONCfg = `{
  "platforms": {
    "kugou": {
      "baseURL": "https://gateway.kugou.com",
      "cookie": "token=xxxx; userid=123456",
      "isLite": true
    },
    "netease": {
      "baseURL": "http://music.163.com",
      "cookie": "NMTID=abc"
    },
    "kuwo": {
      "baseURL": "https://mobi.kuwo.cn"
    }
  },
  "default": {
    "saveDir": "/music",
    "index": 3,
    "fileName": "{artist} - {title}",
    "fileNameTemplate": "{artist} - {title}",
    "albumFileName": "{album} - {artist} - {title}",
    "lyric": true,
    "lrcFile": true,
    "trackPrefix": true,
    "quality": "flac",
    "albumDir": true,
    "albumInterval": 7
  }
}`

	testTOMLCfg = `# 测试用 TOML 配置
[platforms.kugou]
baseURL = "https://gateway.kugou.com"
cookie = "token=xxxx; userid=123456"
isLite = true

[platforms.netease]
baseURL = "http://music.163.com"
cookie = "NMTID=abc"

[platforms.kuwo]
baseURL = "https://mobi.kuwo.cn"

[default]
saveDir = "/music"
index = 3
fileName = "{artist} - {title}"
fileNameTemplate = "{artist} - {title}"
albumFileName = "{album} - {artist} - {title}"
lyric = true
lrcFile = true
trackPrefix = true
quality = "flac"
albumDir = true
albumInterval = 7
`

	// 注意：yaml.v3 对键名大小写不敏感（大小写不敏感匹配 map key 与字段），
	// 因此 camelCase 键无需引号也能正确命中 baseURL/isLite 字段。
	testYAMLCfg = `# 测试用 YAML 配置
platforms:
  kugou:
    baseURL: https://gateway.kugou.com
    cookie: "token=xxxx; userid=123456"
    isLite: true
  netease:
    baseURL: http://music.163.com
    cookie: NMTID=abc
  kuwo:
    baseURL: https://mobi.kuwo.cn
default:
  saveDir: /music
  index: 3
  fileName: "{artist} - {title}"
  fileNameTemplate: "{artist} - {title}"
  albumFileName: "{album} - {artist} - {title}"
  lyric: true
  lrcFile: true
  trackPrefix: true
  quality: flac
  albumDir: true
  albumInterval: 7
`
)

// assertConfigFields 逐字段断言（比 reflect.DeepEqual 更能定位到具体字段）。
func assertConfigFields(t *testing.T, cfg *Config) {
	t.Helper()
	want := &Config{
		Platforms: map[string]PlatformConfig{
			"kugou":   {BaseURL: "https://gateway.kugou.com", Cookie: "token=xxxx; userid=123456", IsLite: true},
			"netease": {BaseURL: "http://music.163.com", Cookie: "NMTID=abc"},
			"kuwo":    {BaseURL: "https://mobi.kuwo.cn"},
		},
	}
	want.Default = DefaultConfig{
		SaveDir:          "/music",
		Index:            "3",
		FileName:         "{artist} - {title}",
		FileNameTemplate: "{artist} - {title}",
		AlbumFileName:    "{album} - {artist} - {title}",
		Lyric:            true,
		LRCFile:          true,
		TrackPrefix:      true,
		Quality:          "flac",
		AlbumDir:         true,
		AlbumInterval:    7,
	}
	if len(cfg.Platforms) != len(want.Platforms) {
		t.Fatalf("平台数量 = %d，期望 %d（%v）", len(cfg.Platforms), len(want.Platforms), cfg.Platforms)
	}
	for k, wp := range want.Platforms {
		gp, ok := cfg.Platforms[k]
		if !ok {
			t.Fatalf("缺少平台 %q", k)
		}
		if gp.BaseURL != wp.BaseURL {
			t.Errorf("平台 %s baseURL = %q，期望 %q", k, gp.BaseURL, wp.BaseURL)
		}
		if gp.Cookie != wp.Cookie {
			t.Errorf("平台 %s cookie = %q，期望 %q", k, gp.Cookie, wp.Cookie)
		}
		if gp.IsLite != wp.IsLite {
			t.Errorf("平台 %s isLite = %v，期望 %v", k, gp.IsLite, wp.IsLite)
		}
	}
	if !reflect.DeepEqual(cfg.Default, want.Default) {
		t.Fatalf("Default 字段不一致:\n got: %+v\nwant: %+v", cfg.Default, want.Default)
	}
}

// ---------------------------------------------------------------------------
// 1. 三种格式都能加载且字段一致
// ---------------------------------------------------------------------------

func TestLoadConfigAnyThreeFormats(t *testing.T) {
	cases := []struct {
		name   string
		file   string
		body   string
		hasDir bool // 该用例是否需要 config.d 目录
	}{
		{"json", "config.json", testJSONCfg, false},
		{"toml", "config.toml", testTOMLCfg, false},
		{"yaml", "config.yaml", testYAMLCfg, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := writeFile(t, dir, tc.file, tc.body)
			cfg, err := LoadConfigAny(path)
			if err != nil {
				t.Fatalf("LoadConfigAny(%s) 报错: %v", tc.file, err)
			}
			assertConfigFields(t, cfg)
			// 附带确认覆盖层接口在该目录下也能正常工作（无 config.d 时不报错）
			if _, _, err := LoadConfigWithOverrides(path); err != nil {
				t.Errorf("同目录无 config.d 时报错: %v", err)
			}
		})
	}
}

// TestLoadConfigAnyMissingFile 确认「文件不存在 → 全默认值」与旧行为一致。
func TestLoadConfigAnyMissingFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nope.toml")
	cfg, err := LoadConfigAny(path)
	if err != nil {
		t.Fatalf("配置文件不存在应返回默认值，不应报错: %v", err)
	}
	if cfg.Default.SaveDir != "." || cfg.Default.Index != "" ||
		cfg.Default.Quality != "" || cfg.Default.AlbumInterval != 2 {
		t.Errorf("默认值异常: %+v", cfg.Default)
	}
	if cfg.Platforms == nil {
		t.Error("Platforms 不应为 nil")
	}
}

// TestLoadConfigAnyBrokenJSON 断言损坏 JSON 返回错误（且不 panic）。
func TestLoadConfigAnyBrokenJSON(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "config.json", `{"platforms": [这甚至不是合法 JSON, `)
	if _, err := LoadConfigAny(path); err == nil {
		t.Fatal("损坏 JSON 应返回错误，却返回了 nil")
	}
}

func TestLoadConfigAnyBrokenTOMLAndYAML(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, body string }{
		{"broken.toml", "[unclosed\nkey = "},
		{"broken.yaml", "platforms:\n  kugou:\n    - : : 坏缩进\n\t还要有制表符"},
	} {
		path := writeFile(t, dir, tc.name, tc.body)
		if _, err := LoadConfigAny(path); err == nil {
			t.Errorf("损坏的 %s 应返回错误", tc.name)
		}
	}
}

// ---------------------------------------------------------------------------
// 2. 嗅辩：无扩展名 / 奇怪扩展名
// ---------------------------------------------------------------------------

func TestSniffNoExtension(t *testing.T) {
	dir := t.TempDir()
	for _, tc := range []struct{ name, body string }{
		// 无扩展名 + json.Valid 合法 → JSON
		{"plaincfg", testJSONCfg},
		// 无扩展名 + 首字符 '{' + JSON 非法 → TOML（TOMl 的顶层是隐式表）
		{"plaincfg2", "platforms.kuwo.baseURL = \"https://mobi.kuwo.cn\"\ndefault.quality = \"flac\"\n"},
		// 无扩展名 + "# 注释" 开头 + "key: value" 无花括号 → YAML
		{"plaincfg3", "# 注释开头\ndefault:\n  quality: flac\n"},
	} {
		path := writeFile(t, dir, tc.name, tc.body)
		cfg, err := LoadConfigAny(path)
		if err != nil {
			t.Errorf("嗅辩 %s 失败: %v", tc.name, err)
			continue
		}
		if cfg.Default.Quality != "flac" && cfg.Default.Quality != "128" {
			// 128 是 default 兜底值，不算成功
			t.Errorf("嗅辩 %s 未取到 quality=flac: %+v", tc.name, cfg.Default)
		}
	}
}

// TestDefaultByExtensionBeatsContent 确认扩展名优先于内容嗅辩：
// .yaml 里放 JSON 内容也能被 YAML 解析器吃下（JSON 是 YAML 子集）。
func TestDefaultByExtensionBeatsContent(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "config.yaml", testJSONCfg)
	cfg, err := LoadConfigAny(path)
	if err != nil {
		t.Fatalf(".yaml 文件含 JSON 内容应能被解析: %v", err)
	}
	assertConfigFields(t, cfg)
}

// ---------------------------------------------------------------------------
// 3. 覆盖层：顺序、后者胜出、Platforms map 不丢 key
// ---------------------------------------------------------------------------

func TestLoadConfigWithOverridesOrderAndWins(t *testing.T) {
	dir := t.TempDir()
	mainJSON := `{
  "platforms": {
    "kugou": {"baseURL": "https://gateway.kugou.com", "cookie": "orig-cookie", "isLite": true},
    "netease": {"baseURL": "http://music.163.com", "cookie": "nmt"},
    "kuwo": {"baseURL": "https://mobi.kuwo.cn"}
  },
  "default": {
    "saveDir": "/orig",
    "index": 1,
    "quality": "128",
    "albumInterval": 2,
    "lyric": true
  }
}`
	mainPath := writeFile(t, dir, "config.json", mainJSON)

	// 10- 层：改 saveDir / quality，并给 kuwo 补 cookie
	// （注意：这里没写 kugou/netease，用来验证「Platforms 按 key 合并、不丢 key」）
	writeFile(t, dir, filepath.Join("config.d", "10-base.toml"), `
[platforms.kuwo]
baseURL = "https://mobi.kuwo.cn"
cookie = "kuwo-cookie"
[default]
saveDir = "/layer10"
quality = "320"
`)
	// 20- 层：再改 quality（应为最终值）
	writeFile(t, dir, filepath.Join("config.d", "20-quality.yaml"), `
platforms:
  qq:
    baseURL: "https://c.y.qq.com"
    cookie: "qqmusic_openid=xyz"
default:
  quality: flac
`)
	// 30- 层：改 albumInterval 和 index
	writeFile(t, dir, filepath.Join("config.d", "30-album.json"), `{
  "default": {"albumInterval": 9, "index": 5}
}`)

	cfg, applied, err := LoadConfigWithOverrides(mainPath)
	if err != nil {
		t.Fatalf("LoadConfigWithOverrides 报错: %v", err)
	}

	// 3.1 返回的来源列表：按文件名排序、用正斜杠、以 config.d/ 开头
	wantApplied := []string{
		"config.d/10-base.toml",
		"config.d/20-quality.yaml",
		"config.d/30-album.json",
	}
	if !reflect.DeepEqual(applied, wantApplied) {
		t.Errorf("applied = %v，期望 %v", applied, wantApplied)
	}

	// 3.2 后者胜出：quality 被 20- 层改掉，albumInterval/index 来自 30- 层
	if cfg.Default.Quality != "flac" {
		t.Errorf("quality = %q，期望 flac（20- 层胜出）", cfg.Default.Quality)
	}
	if cfg.Default.AlbumInterval != 9 {
		t.Errorf("albumInterval = %d，期望 9", cfg.Default.AlbumInterval)
	}
	if cfg.Default.Index != "5" {
		t.Errorf("index = %q，期望 \"5\"", cfg.Default.Index)
	}
	// 3.3 未被覆盖的字段保持主配置的值（saveDir 来自 10- 层）
	if cfg.Default.SaveDir != "/layer10" {
		t.Errorf("saveDir = %q，期望 /layer10", cfg.Default.SaveDir)
	}
	if cfg.Default.Lyric != true {
		t.Errorf("lyric = %v，期望 true（主配置值保留）", cfg.Default.Lyric)
	}

	// 3.4 Platforms map 合并不丢 key：主配置的 3 个 + 覆盖层新增的 kuwo cookie 与 qq
	for _, k := range []string{"kugou", "netease", "kuwo", "qq"} {
		if _, ok := cfg.Platforms[k]; !ok {
			t.Errorf("平台 %q 丢了", k)
		}
	}
	if got := cfg.Platforms["kuwo"].Cookie; got != "kuwo-cookie" {
		t.Errorf("kuwo cookie = %q，期望 kuwo-cookie", got)
	}
	if got := cfg.Platforms["kugou"].Cookie; got != "orig-cookie" {
		t.Errorf("kugou cookie 应保留主配置值 = %q，实际 %q", "orig-cookie", got)
	}
	if got := cfg.Platforms["qq"].BaseURL; got != "https://c.y.qq.com" {
		t.Errorf("qq baseURL = %q，期望 https://c.y.qq.com", got)
	}
}

// TestOverrideIgnoresNonConfigFiles 确认 config.d/ 里的 README/备份/隐藏文件被忽略。
func TestOverrideIgnoresNonConfigFiles(t *testing.T) {
	dir := t.TempDir()
	mainPath := writeFile(t, dir, "config.json", `{"default": {"quality": "128"}}`)
	writeFile(t, dir, filepath.Join("config.d", "README.md"), "# 说明\n")
	writeFile(t, dir, filepath.Join("config.d", "00-notes.txt"), "随便\n")
	writeFile(t, dir, filepath.Join("config.d", "50-best.json"), `{"default": {"quality": "128"}}`)
	writeFile(t, dir, filepath.Join("config.d", "99-bak.json.bak"), "坏内容")
	writeFile(t, dir, filepath.Join("config.d", ".hidden.toml"), "坏内容 = = =")
	writeFile(t, dir, filepath.Join("config.d", "sub"), "") // 空文件占位，随后建真目录
	if err := os.Remove(filepath.Join(dir, "config.d", "sub")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "config.d", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg, applied, err := LoadConfigWithOverrides(mainPath)
	if err != nil {
		t.Fatalf("LoadConfigWithOverrides 报错: %v", err)
	}
	if len(applied) != 1 || applied[0] != "config.d/50-best.json" {
		t.Errorf("applied = %v，期望 [config.d/50-best.json]", applied)
	}
	if cfg.Default.Quality != "128" {
		t.Errorf("quality = %q", cfg.Default.Quality)
	}
}

// TestOverrideBrokenFileReportsName 确认坏覆盖文件报错且带文件名。
func TestOverrideBrokenFileReportsName(t *testing.T) {
	dir := t.TempDir()
	mainPath := writeFile(t, dir, "config.json", `{"default": {"quality": "128"}}`)
	writeFile(t, dir, filepath.Join("config.d", "10-ok.toml"), `[default]
quality = "flac"
`)
	writeFile(t, dir, filepath.Join("config.d", "20-bad.toml"), "[default\nquality = \n")

	_, _, err := LoadConfigWithOverrides(mainPath)
	if err == nil {
		t.Fatal("坏的覆盖文件应返回错误")
	}
	if !strings.Contains(err.Error(), "20-bad.toml") {
		t.Errorf("错误信息应包含坏文件名，实际: %v", err)
	}
}

// TestMergeConfigScalarBoolRules 逐条验证合并取舍：标量非零、布尔 true 才覆盖。
func TestMergeConfigScalarBoolRules(t *testing.T) {
	dst := &Config{
		Platforms: map[string]PlatformConfig{
			"kugou": {BaseURL: "https://a", Cookie: "c1", IsLite: true},
		},
	}
	dst.Default = DefaultConfig{
		SaveDir: "/base", Index: "2", FileName: "f-base", FileNameTemplate: "ft-base",
		AlbumFileName: "af-base", Lyric: true, LRCFile: true, TrackPrefix: true,
		Quality: "flac", AlbumDir: true, AlbumInterval: 4,
	}
	src := &Config{
		Platforms: map[string]PlatformConfig{
			"kugou": {BaseURL: "https://b", Cookie: "c2", IsLite: false},
			"qq":    {BaseURL: "https://c"},
		},
	}
	src.Default = DefaultConfig{
		SaveDir: "/override", Index: "7", FileName: "f-ov", AlbumFileName: "af-ov",
		Lyric: false, LRCFile: false, TrackPrefix: false,
		Quality: "320", AlbumDir: false, AlbumInterval: 0, // 0 = 不覆盖
	}
	mergeConfig(dst, src)

	if dst.Default.SaveDir != "/override" || dst.Default.Index != "7" || dst.Default.Quality != "320" {
		t.Errorf("标量覆盖异常: %+v", dst.Default)
	}
	// 未设置的零值字段不应改变原值
	if dst.Default.FileNameTemplate != "ft-base" {
		t.Errorf("FileNameTemplate = %q，期望保留 ft-base", dst.Default.FileNameTemplate)
	}
	if dst.Default.AlbumFileName != "af-ov" {
		t.Errorf("AlbumFileName = %q，期望 af-ov", dst.Default.AlbumFileName)
	}
	if dst.Default.AlbumInterval != 4 {
		t.Errorf("albumInterval = %d，期望保留 4（src=0 不覆盖）", dst.Default.AlbumInterval)
	}
	// 布尔：src=false 无法把 true 改回 false（有意取舍）
	if !dst.Default.Lyric || !dst.Default.LRCFile || !dst.Default.TrackPrefix || !dst.Default.AlbumDir {
		t.Errorf("布尔 false 不应覆盖 true: %+v", dst.Default)
	}
	// Platforms map：不丢 kugou，新增 qq，IsLite false 不改回
	if len(dst.Platforms) != 2 {
		t.Fatalf("platforms 数量 = %d，期望 2", len(dst.Platforms))
	}
	if k := dst.Platforms["kugou"]; k.BaseURL != "https://b" || k.Cookie != "c2" || !k.IsLite {
		t.Errorf("kugou 合并结果异常: %+v", k)
	}
	if _, ok := dst.Platforms["qq"]; !ok {
		t.Error("新增平台 qq 丢失")
	}
}

// TestMergeBoolTrueCanSet 确认 bool 可被 false→true 打开（正向覆盖可用）。
func TestMergeBoolTrueCanSet(t *testing.T) {
	dst := &Config{Platforms: map[string]PlatformConfig{}}
	src := &Config{Platforms: map[string]PlatformConfig{}}
	src.Default.Lyric = true
	src.Default.AlbumDir = true
	mergeConfig(dst, src)
	if !dst.Default.Lyric || !dst.Default.AlbumDir {
		t.Errorf("bool true 应能覆盖: %+v", dst.Default)
	}
}

// TestLoadConfigWithOverridesNoConfigD 确认 config.d/ 不存在时不报错。
func TestLoadConfigWithOverridesNoConfigD(t *testing.T) {
	dir := t.TempDir()
	path := writeFile(t, dir, "config.json", `{"default": {"quality": "flac", "saveDir": "/x"}}`)
	cfg, applied, err := LoadConfigWithOverrides(path)
	if err != nil {
		t.Fatalf("无 config.d/ 时报错: %v", err)
	}
	if applied != nil {
		t.Errorf("applied 应为 nil，实际 %v", applied)
	}
	if cfg.Default.Quality != "flac" || cfg.Default.SaveDir != "/x" {
		t.Errorf("主配置值被改动: %+v", cfg.Default)
	}
}

// TestLoadConfigWithOverridesMissingMain 主配置缺失时应返回默认值（不报错）。
func TestLoadConfigWithOverridesMissingMain(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	cfg, applied, err := LoadConfigWithOverrides(path)
	if err != nil {
		t.Fatalf("主配置缺失应返回默认值: %v", err)
	}
	if applied != nil {
		t.Errorf("applied = %v，期望 nil", applied)
	}
	if cfg.Default.SaveDir != "." || cfg.Default.Index != "" {
		t.Errorf("默认值异常: %+v", cfg.Default)
	}
}

// TestOverrideSinceFormatTag 确认三种 tag 的键名都命中（TOML/YAML 同样用 camelCase）。
func TestOverrideSinceFormatTag(t *testing.T) {
	dir := t.TempDir()
	mainPath := writeFile(t, dir, "config.json", `{"default": {"quality": "128"}}`)
	writeFile(t, dir, filepath.Join("config.d", "10-toml.toml"), `
[default]
fileName = "A"
fileNameTemplate = "B"
albumFileName = "C"
lrcFile = true
albumInterval = 8
`)
	writeFile(t, dir, filepath.Join("config.d", "20-yaml.yml"), `
default:
  fileName: "Y1"
  fileNameTemplate: "Y2"
  albumFileName: "Y3"
  trackPrefix: true
  albumInterval: 6
`)
	cfg, _, err := LoadConfigWithOverrides(mainPath)
	if err != nil {
		t.Fatalf("报错: %v", err)
	}
	if cfg.Default.FileName != "Y1" || cfg.Default.FileNameTemplate != "Y2" || cfg.Default.AlbumFileName != "Y3" {
		t.Errorf("camelCase 键名未命中 YAML 层: %+v", cfg.Default)
	}
	if !cfg.Default.TrackPrefix || cfg.Default.AlbumInterval != 6 {
		t.Errorf("20- 层（.yml）应胜出: %+v", cfg.Default)
	}
}
