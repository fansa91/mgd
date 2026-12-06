package client

import (
	"os"
	"path/filepath"
	"runtime"
)

// 配置文件与登录态的「系统默认位置」解析。
//
// 目的：把配置/cookie 从「当前目录的 config.json」搬到各系统的标准用户配置目录，
// 这样换目录运行、从任意位置调用都能读到同一份配置和登录态。
//
// 约定（与 XDG base directory spec 一致，macOS 用 Library，Windows 用 AppData）：
//
//	macOS:   ~/Library/Application Support/mgd/config.json
//	Windows: %AppData%\mgd\config.json      (AppData 不存在时退回 %UserProfile%\.config\mgd)
//	Linux:   $XDG_CONFIG_HOME/mgd/config.json，未设时 ~/.config/mgd/config.json
//
// 优先级（从高到低）：
//  1. 环境变量 MGD_CONFIG 显式指定完整路径
//  2. 上述平台默认路径
//
// 兼容：历史版本默认写当前目录的 config.json。若默认位置不存在、而工作目录下
// 有一份 config.json，就继续用工作目录那份 —— 老用户的配置和登录态不会突然失效。
const (
	// appName 是配置目录名。
	appName = "mgd"
	// configFileName 是默认配置文件名。
	configFileName = "config.json"
	// envConfigPath 允许显式覆盖配置文件路径（完整路径）。
	envConfigPath = "MGD_CONFIG"
)

// 平台配置目录的环境变量名（用于测试注入，避免测试真的去写用户的真实目录）。
var (
	envHome    = "HOME"
	envXDG     = "XDG_CONFIG_HOME"
	envAppData = "AppData"
	envProfile = "UserProfile"
)

// userHomeDir 返回用户主目录。与 os.UserHomeDir 的区别：测试可注入 HOME。
func userHomeDir() string {
	if h := os.Getenv(envHome); h != "" {
		return h
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

// DefaultConfigDir 返回 mgd 的默认配置目录（按平台区分）。
// 找不到主目录时返回空字符串，调用方需处理。
func DefaultConfigDir() string {
	switch runtime.GOOS {
	case "darwin":
		if h := userHomeDir(); h != "" {
			return filepath.Join(h, "Library", "Application Support", appName)
		}
	case "windows":
		// 漫游配置优先；没有 AppData（服务账户/精简环境）时退回 ~/.config。
		if appData := os.Getenv(envAppData); appData != "" {
			return filepath.Join(appData, appName)
		}
		if prof := os.Getenv(envProfile); prof != "" {
			return filepath.Join(prof, ".config", appName)
		}
		if h := userHomeDir(); h != "" {
			return filepath.Join(h, ".config", appName)
		}
	default: // linux / freebsd 等
		// XDG base directory spec：仅当 XDG_CONFIG_HOME 是绝对路径时才采信。
		if xdg := os.Getenv(envXDG); xdg != "" && filepath.IsAbs(xdg) {
			return filepath.Join(xdg, appName)
		}
		if h := userHomeDir(); h != "" {
			return filepath.Join(h, ".config", appName)
		}
	}
	return ""
}

// DefaultConfigPath 返回默认配置文件路径（不含兼容回退）。
// 目录确定不了时返回空字符串。
func DefaultConfigPath() string {
	dir := DefaultConfigDir()
	if dir == "" {
		return ""
	}
	return filepath.Join(dir, configFileName)
}

// ResolveConfigPath 决定本次运行使用的配置文件路径。
//
// 规则：
//  1. MGD_CONFIG 有值就直接用它（显式指定，最高优先）；
//  2. 否则用平台默认路径；
//  3. 默认位置不存在、而工作目录有 config.json 时，退回工作目录那份（向后兼容）。
//
// 返回的第二个值是「本次 paths 的来源」，便于启动时向用户说明配置在哪。
func ResolveConfigPath() (string, string) {
	if p := os.Getenv(envConfigPath); p != "" {
		return p, envConfigPath
	}
	def := DefaultConfigPath()
	if def == "" {
		return "", ""
	}
	if fileExists(def) {
		return def, "platform-default"
	}
	// 向后兼容：默认位置还没有配置文件时，沿用旧版行为（工作目录 config.json）。
	if cwd, err := os.Getwd(); err == nil {
		legacy := filepath.Join(cwd, configFileName)
		if fileExists(legacy) {
			return legacy, "cwd-legacy"
		}
	}
	return def, "platform-default"
}

// fileExists 判断路径存在且是普通文件。
func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// EnsureConfigDir 确保配置所在的目录存在（首次登录写 cookie 前调用）。
func EnsureConfigDir(path string) error {
	dir := filepath.Dir(path)
	if dir == "" || dir == "." {
		return nil
	}
	return os.MkdirAll(dir, 0o700)
}
