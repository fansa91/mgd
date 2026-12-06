package client

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// Config 是应用程序的配置结构。
type Config struct {
	Platforms map[string]PlatformConfig `json:"platforms"`
	Default   DefaultConfig             `json:"default"`
}

// PlatformConfig 是单个平台的配置。
type PlatformConfig struct {
	BaseURL string `json:"baseURL"`
	Cookie  string `json:"cookie,omitempty"`
	IsLite  bool   `json:"isLite,omitempty"`
	// Device 保存酷狗的设备身份（dfid/guid/mid），使验证码与登录使用同一设备。
	Device *DeviceState `json:"device,omitempty"`
}

// DefaultConfig 是默认配置。
type DefaultConfig struct {
	// SaveDir 是下载目录。默认 "."（当前路径）。
	SaveDir string `json:"saveDir,omitempty"`
	// Index 是默认选中的歌曲序号（从 1 开始）。支持多选写法，与命令行的
	// -index 同一套语法："3"、"1,3,5"、"1,3-5,8"。空字符串 = 未设置，
	// 此时 CLI 只搜不下载（0 不再等于"第 1 首"）。
	//
	// 类型是 flexIndex（string 的别名）：配置里写 `index: 1` 或
	// `index: "1,3-5"` 都能解析，见 flexIndex 的各格式 Unmarshal 实现。
	Index flexIndex `json:"index,omitempty"`
	// FileName 是单曲文件名模板，支持 {artist}、{title}、{album}、{platform}
	// 占位符。默认 "{artist} - {title}"。
	FileName string `json:"fileName,omitempty"`
	// FileNameTemplate 与 FileName 等价（两个名字都认，
	// 便于按习惯写配置）。优先使用 FileNameTemplate。
	FileNameTemplate string `json:"fileNameTemplate,omitempty"`
	// AlbumFileName 是专辑内单曲的文件名模板。默认 "{artist} - {title}"。
	// （专辑目录名由 AlbumDirName 单独决定。）
	AlbumFileName string `json:"albumFileName,omitempty"`

	// Lyric 表示是否获取歌词并写入标签。
	Lyric bool `json:"lyric,omitempty"`
	// LRCFile 表示是否额外写出 .lrc 边车歌词文件（逐字格式）。
	// 默认 false —— 歌词只写进标签，不产生额外文件。
	LRCFile bool `json:"lrcFile,omitempty"`
	// TrackPrefix 表示文件名是否加音轨号前缀（"01 - "）。
	TrackPrefix bool `json:"trackPrefix,omitempty"`
	// Quality 是默认下载音质：128|320|flac|high|multitrack|magic_*。
	Quality string `json:"quality,omitempty"`
	// AlbumDir 表示专辑下载时是否放进以专辑名命名的子目录。
	AlbumDir bool `json:"albumDir,omitempty"`
	// AlbumInterval 是专辑队列下载的间隔秒数（防限流）。
	AlbumInterval int `json:"albumInterval,omitempty"`
	// ProxyURL 是全局默认代理地址（云 IP 被限流时用），例如
	// http://127.0.0.1:7890、socks5://127.0.0.1:1080。
	// 命令行 -proxy 优先于此字段。
	ProxyURL string `json:"proxyUrl,omitempty"`
}

// FileNamePattern 返回文件名模板（优先 FileNameTemplate，其次 FileName）。
func (d DefaultConfig) FileNamePattern() string {
	if d.FileNameTemplate != "" {
		return d.FileNameTemplate
	}
	return d.FileName
}

// AlbumFileNamePattern 返回专辑内单曲的文件名模板。
func (d DefaultConfig) AlbumFileNamePattern() string {
	if d.AlbumFileName != "" {
		return d.AlbumFileName
	}
	return d.FileNamePattern()
}

// LoadConfig 从文件加载配置。如果文件不存在，返回空配置。
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return &Config{
				Platforms: make(map[string]PlatformConfig),
				Default: DefaultConfig{
					SaveDir:       ".", // 当前路径
					FileName:      "{artist} - {title}",
					AlbumFileName: "{artist} - {title}",
					Lyric:         false,
					LRCFile:       false, // 默认不生成 .lrc 边车文件
					TrackPrefix:   false,
					Quality:       "128",
					AlbumDir:      true,
					AlbumInterval: 2,
				},
			}, nil
		}
		return nil, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	if cfg.Platforms == nil {
		cfg.Platforms = make(map[string]PlatformConfig)
	}
	if cfg.Default.SaveDir == "" {
		cfg.Default.SaveDir = "."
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

	// --- schema 校验：字段取值范围 ---
	validQuality := map[string]bool{
		"128": true, "320": true, "flac": true, "high": true,
		"multitrack": true, "magic_128": true, "magic_320": true,
		"magic_flac": true, "magic_high": true, "": true,
	}
	if !validQuality[cfg.Default.Quality] {
		return nil, fmt.Errorf("无效音质 %q，可选: 128|320|flac|high|multitrack|magic_*", cfg.Default.Quality)
	}
	if _, ierr := ParseIndexSpec(string(cfg.Default.Index)); ierr != nil {
		return nil, fmt.Errorf("index 无效: %w", ierr)
	}
	if cfg.Default.AlbumInterval < 0 {
		return nil, fmt.Errorf("albumInterval 不能为负数（当前 %d）", cfg.Default.AlbumInterval)
	}
	return &cfg, nil
}

// SaveConfig 将配置保存到文件。
// 配置默认放在系统用户配置目录（见 configpath.go），首次写入时目录可能还不存在，
// 所以这里先确保父目录存在。
func SaveConfig(path string, cfg *Config) error {
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}

// PlatformOption 从配置中获取平台选项。
func (c *Config) PlatformOption(name string) (baseURL string, cookie string, isLite bool, ok bool) {
	p, exists := c.Platforms[name]
	if !exists {
		return "", "", false, false
	}
	return p.BaseURL, p.Cookie, p.IsLite, true
}

// SetPlatform 设置平台配置。
func (c *Config) SetPlatform(name, baseURL, cookie string, isLite bool) {
	if c.Platforms == nil {
		c.Platforms = make(map[string]PlatformConfig)
	}
	p := c.Platforms[name]
	p.BaseURL = baseURL
	p.Cookie = cookie
	p.IsLite = isLite
	c.Platforms[name] = p
}

// SetDevice 保存平台的设备身份。
func (c *Config) SetDevice(name string, dev *DeviceState) {
	if c.Platforms == nil {
		c.Platforms = make(map[string]PlatformConfig)
	}
	p := c.Platforms[name]
	p.Device = dev
	c.Platforms[name] = p
}

// DeviceOf 读取平台的设备身份。
func (c *Config) DeviceOf(name string) *DeviceState {
	p, ok := c.Platforms[name]
	if !ok {
		return nil
	}
	return p.Device
}
