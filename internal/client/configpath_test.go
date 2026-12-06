package client

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// clearEnv 把相关环境变量清空，确保测试不受宿主环境影响。
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{envHome, envXDG, envAppData, envProfile, envConfigPath} {
		t.Setenv(k, "")
	}
}

// 平台默认路径必须落在各系统的惯例位置：这是「方便后续读取」的
// 全部意义所在，路径错了用户换个目录运行就读不到。
func TestDefaultConfigDirPerPlatform(t *testing.T) {
	clearEnv(t)
	home := t.TempDir()
	t.Setenv(envHome, home)

	switch runtime.GOOS {
	case "darwin":
		got := DefaultConfigDir()
		if want := filepath.Join(home, "Library", "Application Support", "mgd"); got != want {
			t.Errorf("darwin: DefaultConfigDir() = %q, want %q", got, want)
		}
	case "windows":
		appData := filepath.Join(home, "AppData", "Roaming")
		t.Setenv(envAppData, appData)
		got := DefaultConfigDir()
		if want := filepath.Join(appData, "mgd"); got != want {
			t.Errorf("windows: DefaultConfigDir() = %q, want %q", got, want)
		}
	default:
		t.Setenv(envXDG, "")
		got := DefaultConfigDir()
		if want := filepath.Join(home, ".config", "mgd"); got != want {
			t.Errorf("linux: DefaultConfigDir() = %q, want %q", got, want)
		}
	}
}

// XDG_CONFIG_HOME 被设为绝对路径时必须采信。
func TestDefaultConfigDirHonorsXDG(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不走 XDG 分支")
	}
	clearEnv(t)
	xdg := filepath.Join(t.TempDir(), "xdgroot")
	t.Setenv(envXDG, xdg)

	got := DefaultConfigDir()
	if want := filepath.Join(xdg, "mgd"); got != want {
		t.Errorf("DefaultConfigDir() = %q, want %q（XDG 未生效）", got, want)
	}
}

// XDG 必须是绝对路径。相对路径等于把配置写到进程启动目录，违背「系统默认位置」的本意。
func TestDefaultConfigDirRejectsRelativeXDG(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 不走 XDG 分支")
	}
	clearEnv(t)
	home := t.TempDir()
	t.Setenv(envHome, home)
	t.Setenv(envXDG, "relative/config")

	got := DefaultConfigDir()
	if want := filepath.Join(home, ".config", "mgd"); got != want {
		t.Errorf("相对 XDG 未被忽略: got %q, want %q", got, want)
	}
}

// MGD_CONFIG 是显式逃生门，必须压过平台默认值。
func TestResolveConfigPathEnvOverride(t *testing.T) {
	clearEnv(t)
	t.Setenv(envHome, t.TempDir())
	explicit := filepath.Join(t.TempDir(), "my-config.json")
	t.Setenv(envConfigPath, explicit)

	got, source := ResolveConfigPath()
	if got != explicit {
		t.Errorf("path = %q, want %q（MGD_CONFIG 未生效）", got, explicit)
	}
	if source != envConfigPath {
		t.Errorf("source = %q, want %q", source, envConfigPath)
	}
}

// 默认位置已有配置时直接用，不该被工作目录的旧文件抢走。
func TestResolveConfigPathPrefersPlatformDefault(t *testing.T) {
	clearEnv(t)
	home := t.TempDir()
	t.Setenv(envHome, home)
	if runtime.GOOS != "windows" {
		t.Setenv(envXDG, filepath.Join(home, ".config"))
	}

	defPath := DefaultConfigPath()
	if err := os.MkdirAll(filepath.Dir(defPath), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(defPath, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, source := ResolveConfigPath()
	if got != defPath {
		t.Errorf("path = %q, want %q", got, defPath)
	}
	if source != "platform-default" {
		t.Errorf("source = %q, want platform-default", source)
	}
}

// 向后兼容：默认位置还没有配置、而工作目录有旧 config.json 时，
// 必须继续用旧那份 —— 否则老用户升级后登录态突然失效。
func TestResolveConfigPathFallsBackToCwdLegacy(t *testing.T) {
	clearEnv(t)
	// 主目录故意指向一个不存在的路径，确保默认位置肯定没有配置。
	t.Setenv(envHome, filepath.Join(t.TempDir(), "no-such-home"))

	work := t.TempDir()
	legacy := filepath.Join(work, "config.json")
	if err := os.WriteFile(legacy, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}

	got, source := inDir(t, work, ResolveConfigPath)
	if got != legacy {
		t.Errorf("path = %q, want %q（旧工作目录配置未被沿用）", got, legacy)
	}
	if source != "cwd-legacy" {
		t.Errorf("source = %q, want cwd-legacy", source)
	}
}

// 全新机器：默认位置和工作目录都没有配置，就落到平台默认路径
// （而不是继续写进 cwd，否则又回到起点）。
func TestResolveConfigPathFreshInstallUsesPlatformDefault(t *testing.T) {
	clearEnv(t)
	t.Setenv(envHome, filepath.Join(t.TempDir(), "empty-home"))

	work := t.TempDir() // 空目录，没有 config.json
	got, source := inDir(t, work, ResolveConfigPath)
	if want := DefaultConfigPath(); got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
	if source != "platform-default" {
		t.Errorf("source = %q, want platform-default", source)
	}
}

// EnsureConfigDir 必须在写 cookie 前把目录建好：
// 首次登录时 ~/.config/mgd 还不存在，os.WriteFile 会直接失败。
func TestEnsureConfigDirCreatesNested(t *testing.T) {
	base := t.TempDir()
	p := filepath.Join(base, "a", "b", "config.json")
	if err := EnsureConfigDir(p); err != nil {
		t.Fatalf("EnsureConfigDir: %v", err)
	}
	st, err := os.Stat(filepath.Dir(p))
	if err != nil || !st.IsDir() {
		t.Fatalf("目录未创建: %v", err)
	}
}

// 相对路径不该被强行建目录（"." 保持现状即可）。
func TestEnsureConfigDirRejectsArbitrary(t *testing.T) {
	if err := EnsureConfigDir("config.json"); err != nil {
		t.Errorf("相对路径报错了: %v", err)
	}
}

// inDir 在指定目录下执行 f，再恢复原来的工作目录。
func inDir(t *testing.T, dir string, f func() (string, string)) (string, string) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Skip("无法读取当前工作目录")
	}
	if err := os.Chdir(dir); err != nil {
		t.Skip("无法切换工作目录")
	}
	defer func() { _ = os.Chdir(wd) }()
	return f()
}
