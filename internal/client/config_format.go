package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

// ============================================================================
// 配置文件多格式支持：JSON / TOML / YAML + config.d/ 覆盖层
//
// 设计要点：
//  1. encoding/json 的 tag 只有 json 一套，yaml.v3 默认按「字段名全小写」
//     匹配键名（BaseURL 会变成 baseurl），BurntSushi/toml 则是大小写不敏感。
//     若直接拿 Config 去反序列化，同一份配置在三种格式里的键名会不一致。
//     因此这里用带三套 tag 的「影子结构」解码，再转成 Config。
//  2. 覆盖层（config.d/*.toml 等）按文件名排序依次合并，后者胜出。
//  3. 三种格式都无法区分「没写」与「写成零值」，所以合并采用「非零才覆盖」
//     的有意取舍，详见 mergeConfig 上的注释。
// ============================================================================

// ---------------------------------------------------------------------------
// 影子结构：三套 tag 指向同一组键名，与 config.example.json 完全一致
// ---------------------------------------------------------------------------

// configDoc 是 Config 的「多格式影子结构」。
type configDoc struct {
	Platforms map[string]platformDoc `json:"platforms" toml:"platforms" yaml:"platforms"`
	Default   defaultDoc             `json:"default" toml:"default" yaml:"default"`
}

// platformDoc 对应 PlatformConfig。
// Device 直接复用 *DeviceState：它的字段名（GUID/MID/DFID/DEV/MAC）都有
// 小写 json tag，toml 大小写不敏感、yaml 按小写字段名匹配，三种格式天然一致。
type platformDoc struct {
	BaseURL string       `json:"baseURL" toml:"baseURL" yaml:"baseURL"`
	Cookie  string       `json:"cookie,omitempty" toml:"cookie,omitempty" yaml:"cookie,omitempty"`
	IsLite  bool         `json:"isLite,omitempty" toml:"isLite,omitempty" yaml:"isLite,omitempty"`
	Device  *DeviceState `json:"device,omitempty" toml:"device,omitempty" yaml:"device,omitempty"`
}

// defaultDoc 对应 DefaultConfig（逐字段镜像，改 DefaultConfig 时记得同步这里）。
type defaultDoc struct {
	SaveDir          string    `json:"saveDir,omitempty" toml:"saveDir,omitempty" yaml:"saveDir,omitempty"`
	Index            flexIndex `json:"index,omitempty" toml:"index,omitempty" yaml:"index,omitempty"`
	FileName         string    `json:"fileName,omitempty" toml:"fileName,omitempty" yaml:"fileName,omitempty"`
	FileNameTemplate string    `json:"fileNameTemplate,omitempty" toml:"fileNameTemplate,omitempty" yaml:"fileNameTemplate,omitempty"`
	AlbumFileName    string    `json:"albumFileName,omitempty" toml:"albumFileName,omitempty" yaml:"albumFileName,omitempty"`
	Lyric            bool      `json:"lyric,omitempty" toml:"lyric,omitempty" yaml:"lyric,omitempty"`
	LRCFile          bool      `json:"lrcFile,omitempty" toml:"lrcFile,omitempty" yaml:"lrcFile,omitempty"`
	TrackPrefix      bool      `json:"trackPrefix,omitempty" toml:"trackPrefix,omitempty" yaml:"trackPrefix,omitempty"`
	Quality          string    `json:"quality,omitempty" toml:"quality,omitempty" yaml:"quality,omitempty"`
	AlbumDir         bool      `json:"albumDir,omitempty" toml:"albumDir,omitempty" yaml:"albumDir,omitempty"`
	AlbumInterval    int       `json:"albumInterval,omitempty" toml:"albumInterval,omitempty" yaml:"albumInterval,omitempty"`
	ProxyURL         string    `json:"proxyUrl,omitempty" toml:"proxyUrl,omitempty" yaml:"proxyUrl,omitempty"`
}

// toConfig 把影子结构转成正式 Config。
func (d *configDoc) toConfig() *Config {
	cfg := &Config{}
	if len(d.Platforms) > 0 {
		cfg.Platforms = make(map[string]PlatformConfig, len(d.Platforms))
		for name, p := range d.Platforms {
			cfg.Platforms[name] = PlatformConfig{
				BaseURL: p.BaseURL,
				Cookie:  p.Cookie,
				IsLite:  p.IsLite,
				Device:  p.Device,
			}
		}
	}
	def := d.Default
	cfg.Default = DefaultConfig{
		SaveDir:          def.SaveDir,
		Index:            def.Index,
		FileName:         def.FileName,
		FileNameTemplate: def.FileNameTemplate,
		AlbumFileName:    def.AlbumFileName,
		Lyric:            def.Lyric,
		LRCFile:          def.LRCFile,
		TrackPrefix:      def.TrackPrefix,
		Quality:          def.Quality,
		AlbumDir:         def.AlbumDir,
		AlbumInterval:    def.AlbumInterval,
		ProxyURL:         def.ProxyURL,
	}
	return cfg
}

// ---------------------------------------------------------------------------
// 默认值与校验（与 config.go 中 LoadConfig 的逻辑保持一致；旧文件不许动，
// 所以在不碰它的前提下复制一份，改默认值时两处都要改）
// ---------------------------------------------------------------------------

// applyConfigDefaults 补齐默认值并做 schema 校验。
func applyConfigDefaults(cfg *Config) (*Config, error) {
	if cfg.Platforms == nil {
		cfg.Platforms = make(map[string]PlatformConfig)
	}
	if cfg.Default.SaveDir == "" {
		cfg.Default.SaveDir = "." // 当前路径
	}
	if cfg.Default.FileNamePattern() == "" {
		cfg.Default.FileName = "{artist} - {title}"
	}
	if cfg.Default.AlbumFileName == "" {
		cfg.Default.AlbumFileName = "{artist} - {title}"
	}
	if cfg.Default.AlbumInterval <= 0 {
		cfg.Default.AlbumInterval = 2
	}
	if err := validateConfig(cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

// validateConfig 校验字段取值范围（与 config.go 的 schema 校验等价）。
func validateConfig(cfg *Config) error {
	validQuality := map[string]bool{
		"128": true, "320": true, "flac": true, "high": true,
		"multitrack": true, "magic_128": true, "magic_320": true,
		"magic_flac": true, "magic_high": true, "": true,
	}
	if !validQuality[cfg.Default.Quality] {
		return fmt.Errorf("无效音质 %q，可选: 128|320|flac|high|multitrack|magic_*", cfg.Default.Quality)
	}
	if _, ierr := ParseIndexSpec(string(cfg.Default.Index)); ierr != nil {
		return fmt.Errorf("index 无效: %w", ierr)
	}
	if cfg.Default.AlbumInterval < 0 {
		return fmt.Errorf("albumInterval 不能为负数（当前 %d）", cfg.Default.AlbumInterval)
	}
	return nil
}

// ---------------------------------------------------------------------------
// 嗅辩：扩展名优先，内容兜底
// ---------------------------------------------------------------------------

// formatByExt 按扩展名判断格式。返回 (格式, 是否认识该扩展名)。
func formatByExt(path string) (string, bool) {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		return "json", true
	case ".toml":
		return "toml", true
	case ".yaml", ".yml":
		return "yaml", true
	}
	return "", false
}

// firstMeaningfulByte 跳过开头空白与整行注释，返回第一个「有意义」的字节。
// 为什么需要：配置文件开头常带 # 注释说明，直接看第 0 个字节会误判。
// TOML 与 YAML 的整行注释都是 #，JSON 没有注释但容忍被跳过。
func firstMeaningfulByte(data []byte) byte {
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") || strings.HasPrefix(t, "//") {
			continue
		}
		return t[0]
	}
	return 0
}

// configFormatCandidates 返回嗅辩出的「候选格式列表」，按优先级排列。
//
// 规则（扩展名最可信，内容只是兜底）：
//   - 认识扩展名：只听扩展名的（.json/.toml/.yaml/.yml）。
//   - 扩展名未知/无扩展名：先 json.Valid，合法就是 JSON。
//   - 再看内容：
//     '{' / '[' 开头更像 JSON 对象或 TOML 表/数组表；
//     出现 " = "（前后带空格的等号）是 TOML "key = value" 的标志写法——
//     要求带空格，避免把 URL 查询串里 "?a=b" 的 "=" 误判成 TOML；
//     含 ": " 且不含 {} 更像 YAML 的 "key: value"。
//   - 兜底统一以 JSON 收尾：所有候选都失败时，返回 JSON 的解析错误
//     （JSON 是这三种里最严格的，报错信息也最能说明问题）。
//
// 顺序说明：JSON 是最先被排除的（json.Valid 已不通过），而 TOML 语法
// 基本是 JSON 的扩展（注释、裸键、点号键、隐式表），所以花括号/方括号
// 开头时优先试 TOML 而不是 JSON。
//
// 已知局限：既没有注释、没有 " = "、也不是合法 JSON、且不含 ": " 的
// YAML（例如 "foo\nbar" 这种裸标量/文档）会被判成 YAML 之外的格式；
// 这类写法极少见于配置文件，故不专门处理。
func configFormatCandidates(path string, data []byte) []string {
	if f, ok := formatByExt(path); ok {
		return []string{f}
	}
	if json.Valid(data) {
		return []string{"json"}
	}
	first := firstMeaningfulByte(data)
	raw := string(data)
	hasAssign := strings.Contains(raw, " = ")
	looksYAML := strings.Contains(raw, ": ") && !strings.ContainsAny(raw, "{}")
	switch {
	case first == '{' || first == '[':
		// JSON 已确认非法，但 { / [ 开头更像 TOML（[table] / [[array]]）
		// 或 JSON 对象，故先试 TOML，再试 YAML，最后回退 JSON 报错。
		return []string{"toml", "yaml", "json"}
	case first == 0:
		// 空文件或只有注释：没有可嗅辩的内容，交给 JSON 报错。
		return []string{"json"}
	case hasAssign:
		// " = " 出现在非 JSON 内容里，几乎必是 TOML。
		return []string{"toml", "yaml", "json"}
	case looksYAML:
		// 典型的 YAML "key: value" 形态。
		return []string{"yaml", "toml", "json"}
	default:
		return []string{"json"}
	}
}

// decodeInto 按指定格式把 data 解进 doc。
func decodeInto(doc *configDoc, data []byte, format string) error {
	switch format {
	case "toml":
		return toml.Unmarshal(data, doc)
	case "yaml":
		return yaml.Unmarshal(data, doc)
	default:
		return json.Unmarshal(data, doc)
	}
}

// loadConfigLayer 读入单个配置文件，按嗅辩格式解码成 Config。
//
// 注意：这里刻意「不填默认值、不校验」——覆盖层合并必须在「零值即未设置」
// 的原始状态下进行，否则每个文件都被填上默认值后，后一个文件的默认值会
// 把前一个文件的显式值覆盖掉。默认值与校验统一由 applyConfigDefaults
// 在最后一步完成。
func loadConfigLayer(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	candidates := configFormatCandidates(path, data)
	var lastErr error
	for _, format := range candidates {
		var doc configDoc // 每次重试都新建，避免上一次的部分解码残留
		if err := decodeInto(&doc, data, format); err != nil {
			lastErr = err
			continue
		}
		cfg := doc.toConfig()
		if cfg.Platforms == nil {
			cfg.Platforms = make(map[string]PlatformConfig)
		}
		return cfg, nil
	}
	return nil, fmt.Errorf("解析配置 %s 失败（尝试过格式: %s）: %w",
		path, strings.Join(candidates, "/"), lastErr)
}

// ---------------------------------------------------------------------------
// 对外入口
// ---------------------------------------------------------------------------

// LoadConfigAny 从文件加载配置，按扩展名/内容嗅辩支持 JSON/TOML/YAML。
//
// 行为对齐 LoadConfig：文件不存在时返回带默认值的空配置、不报错。
// 与 LoadConfig 的区别只是「认更多格式」，默认值/校验逻辑完全相同。
func LoadConfigAny(path string) (*Config, error) {
	cfg, err := loadConfigLayer(path)
	if err != nil {
		if os.IsNotExist(err) {
			// 与 LoadConfig 一致：配置文件缺失 = 全默认值
			return applyConfigDefaults(&Config{Platforms: make(map[string]PlatformConfig)})
		}
		return nil, err
	}
	return applyConfigDefaults(cfg)
}

// LoadConfigWithOverrides 加载主配置，并叠加同目录 config.d/ 下的覆盖层。
//
// 覆盖层规则：
//   - 目录不存在/不是目录 → 跳过，返回 nil 来源列表（不报错）。
//   - 只收 *.json/*.toml/*.yaml/*.yml，按文件名排序依次合并，后者胜出。
//   - 以 . 开头的文件（可用来临时停用）和以 ~ 结尾的编辑器备份被忽略。
//   - 单个覆盖文件解析失败 → 立即返回错误并带上文件名。
//
// 第二个返回值是被应用的覆盖文件列表（相对于主配置所在目录，
// 例如 "config.d/10-proxy.toml"），便于调用方打印
// 「已应用覆盖: config.d/10-proxy.toml」。
func LoadConfigWithOverrides(path string) (*Config, []string, error) {
	base, err := LoadConfigAny(path)
	if err != nil {
		return nil, nil, err
	}
	applied, err := applyConfigOverrides(base, path)
	if err != nil {
		return nil, nil, err
	}
	return base, applied, nil
}

// applyConfigOverrides 把 <主配置所在目录>/config.d/ 下的覆盖层合并进 base。
// 返回被应用的文件名列表（相对路径，斜杠统一成 /）。
func applyConfigOverrides(base *Config, path string) ([]string, error) {
	dir := filepath.Join(filepath.Dir(path), "config.d")
	st, err := os.Stat(dir)
	if err != nil || !st.IsDir() {
		// 目录不存在/不可读/其实是文件：都当作「没有覆盖层」，不报错。
		return nil, nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读取覆盖目录 %s 失败: %w", dir, err)
	}

	// ReadDir 已按文件名排序，这里再排一次只是防御性明确「按文件名排序」的语义。
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })

	var applied []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			continue // 子目录不递归，避免 /etc/mgd.d 之类的意外递归
		}
		if strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") {
			continue // 隐藏文件（可用来停用）与编辑器备份
		}
		if _, ok := formatByExt(name); !ok {
			continue // README、.bak、.swp 等直接忽略
		}
		full := filepath.Join(dir, name)
		layer, err := loadConfigLayer(full)
		if err != nil {
			return nil, err // 报错已带完整路径，调用方可直接展示
		}
		// 单层先校验：坏味道在这一层就报出来，不用猜是哪一层把值改坏了。
		if err := validateConfig(layer); err != nil {
			return nil, fmt.Errorf("覆盖配置 %s 校验失败: %w", filepath.ToSlash(full), err)
		}
		mergeConfig(base, layer)
		// 记录「相对主配置所在目录」的可读形式（config.d/xxx），而不是
		// 绝对路径——展示给用户时更短，也不泄露临时目录/用户家目录结构。
		applied = append(applied, "config.d/"+name)
	}
	return applied, nil
}

// ---------------------------------------------------------------------------
// 合并
// ---------------------------------------------------------------------------

// mergeConfig 把 src 合并进 dst（后者覆盖前者）。
//
// 有意取舍：JSON/TOML/YAML 都无法可靠区分「字段没写」与「写成了零值」
// （JSON 有 omitempty 但没有原生缺省概念，TOML/YAML 解码进结构体同样是
// 零值）。因此约定「非零才覆盖」：
//   - 字符串：src != "" 才覆盖
//   - 整数：  src != 0 才覆盖
//   - 布尔：  src == true 才覆盖
//   - 指针：  src != nil 才整体替换
//
// 副作用（用户需知）：覆盖层无法把布尔显式改回 false、也无法把 index 改成 0。
// 需要相反值时请直接改主配置文件，或在覆盖层里写其它非零显式值。
func mergeConfig(dst, src *Config) {
	if src == nil {
		return
	}
	if dst.Platforms == nil {
		dst.Platforms = make(map[string]PlatformConfig)
	}
	// Platforms：按 key 合并，同 key 的平台逐字段覆盖，不丢其他平台的 key。
	for name, sp := range src.Platforms {
		dp, ok := dst.Platforms[name]
		if !ok {
			dst.Platforms[name] = sp
			continue
		}
		if sp.BaseURL != "" {
			dp.BaseURL = sp.BaseURL
		}
		if sp.Cookie != "" {
			dp.Cookie = sp.Cookie
		}
		if sp.IsLite {
			dp.IsLite = true
		}
		if sp.Device != nil {
			// 拷贝一份再挂上去，避免覆盖层结构体被后续改动间接污染。
			dev := *sp.Device
			dp.Device = &dev
		}
		dst.Platforms[name] = dp
	}

	// Default：标量非零才覆盖，布尔为 true 才覆盖。
	d := &dst.Default
	s := &src.Default
	if s.SaveDir != "" {
		d.SaveDir = s.SaveDir
	}
	if s.Index != "" {
		d.Index = s.Index
	}
	if s.FileName != "" {
		d.FileName = s.FileName
	}
	if s.FileNameTemplate != "" {
		d.FileNameTemplate = s.FileNameTemplate
	}
	if s.AlbumFileName != "" {
		d.AlbumFileName = s.AlbumFileName
	}
	if s.Lyric {
		d.Lyric = true
	}
	if s.LRCFile {
		d.LRCFile = true
	}
	if s.TrackPrefix {
		d.TrackPrefix = true
	}
	if s.Quality != "" {
		d.Quality = s.Quality
	}
	if s.AlbumDir {
		d.AlbumDir = true
	}
	if s.AlbumInterval != 0 {
		d.AlbumInterval = s.AlbumInterval
	}
	if s.ProxyURL != "" {
		d.ProxyURL = s.ProxyURL
	}
}
