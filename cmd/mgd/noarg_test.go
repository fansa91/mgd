package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"mgd/internal/client"
)

// buildBinary 把当前包编成可执行文件放到临时目录，返回其路径。
// 这些用例要测的是进程级行为（退出码、stderr 上的用法输出），
// 只能在子进程里跑。
func buildBinary(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "mgd-test")
	// 包路径写死：测试只在 cmd/mgd 下跑。
	cmd := exec.Command("go", "build", "-o", bin, "mgd/cmd/mgd")
	cmd.Dir = ".." // cmd/mgd
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("编译失败: %v\n%s", err, out)
	}
	return bin
}

// run 用一个隔离的 HOME/XDG 跑二进制，避免碰到真实配置文件
// （真实配置里写了登录态的话，输出会多出路况不一样的横幅）。
func run(t *testing.T, bin string, home string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Env = append(os.Environ(),
		"HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"),
		"AppData="+filepath.Join(home, "AppData"),
	)
	out, err := cmd.CombinedOutput()
	rc := 0
	if ee, ok := err.(*exec.ExitError); ok {
		rc = ee.ExitCode()
	} else if err != nil {
		t.Fatalf("运行失败: %v", err)
	}
	return string(out), rc
}

// 一个参数都不给时必须打印用法。此前它会掉到「请指定平台」——
// 刚装好、敲个 mgd 就回车的人看到一句他没读过的术语，
// 而不是怎么用。
func TestNoArgsShowsUsage(t *testing.T) {
	bin := buildBinary(t)
	out, rc := run(t, bin, t.TempDir())

	if !strings.Contains(out, "用法: mgd [参数]") {
		t.Errorf("无参数时应打印用法，实际输出:\n%s", out)
	}
	if !strings.Contains(out, "-keyword") {
		t.Errorf("用法里应包含 -keyword，实际输出:\n%s", out)
	}
	if rc != 0 {
		t.Errorf("打印用法应退出码 0，得到 %d", rc)
	}
}

// 无参数时不能偷偷开始下载 —— 搜索路径已经改成「只搜不下载」，
// 万一这里漏了，用户会以为白跑一趟。
func TestNoArgsDoesNotDownload(t *testing.T) {
	bin := buildBinary(t)
	home := t.TempDir()
	out, _ := run(t, bin, home)

	for _, bad := range []string{"正在获取下载链接", "下载链接: http"} {
		if strings.Contains(out, bad) {
			t.Errorf("无参数不应出现下载行为 %q，实际输出:\n%s", bad, out)
		}
	}
	var files []string
	err := filepath.Walk(home, func(path string, info os.FileInfo, _ error) error {
		if info != nil && !info.IsDir() {
			files = append(files, path)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 0 {
		t.Errorf("无参数不应写出任何文件，实际: %v", files)
	}
}

// -lrc-file 自己不会去取歌词，它只决定歌词取到之后要不要另外留一份
// .lrc。开着它却不开 -lyric 时静默无效最坑人：用户以为会有边车文件，
// 下完发现目录里什么都没有。程序必须点名说清楚组合键怎么写。
func TestLRCFileWithoutLyricWarns(t *testing.T) {
	bin := buildBinary(t)
	// -lrc-file 单独给：要么出提示，要么说明不生效，不能装作一切正常。
	out, _ := run(t, bin, t.TempDir(), "-platform", "qq", "-keyword", "海阔天空", "-lrc-file")

	if !strings.Contains(out, "-lrc-file") || !strings.Contains(out, "-lyric") {
		t.Errorf("只给 -lrc-file 时应提示需配合 -lyric，实际输出:\n%s", out)
	}
	if strings.Contains(out, "提示: -lrc-file 需配合") && strings.Contains(out, "用法: mgd") {
		t.Errorf("给了参数不该掉进用法输出，实际输出:\n%s", out)
	}
}

// 组合键一起给时不该再唠叨 —— 提示只在真的缺 -lyric 时出现，
// 用户明确写了两个 flag 还被打断是噪声。
func TestLyricWithLRCFileIsQuiet(t *testing.T) {
	bin := buildBinary(t)
	out, _ := run(t, bin, t.TempDir(), "-platform", "qq", "-keyword", "海阔天空", "-lyric", "-lrc-file")

	if strings.Contains(out, "需配合 -lyric") {
		t.Errorf("-lyric 与 -lrc-file 同时给时不该再提示，实际输出:\n%s", out)
	}
}

// 只给了平台没给关键词：这是漏参数，不能打一个空词到远端。
func TestPlatformWithoutKeywordSaysSo(t *testing.T) {
	bin := buildBinary(t)
	out, rc := run(t, bin, t.TempDir(), "-platform", "qq")

	if !strings.Contains(out, "-keyword") {
		t.Errorf("缺关键词时应提示 -keyword，实际输出:\n%s", out)
	}
	if rc == 0 {
		t.Errorf("漏关键词应以非 0 退出，得到 %d\n%s", rc, out)
	}
}

// -lyric 单独给时不该再唠叨「需配合」，也不该顺手下发 .lrc 边车文件。
// lrcFile 一度默认 true，于是「只想要标签内嵌歌词」的用户会被拖着
// 多收一个边车文件 —— 这个默认值就是上面那个坑的另一半。
func TestOnlyLyricDoesNotWarnAndKeepsDefault(t *testing.T) {
	bin := buildBinary(t)
	out, _ := run(t, bin, t.TempDir(), "-platform", "qq", "-keyword", "海阔天空", "-lyric")

	if strings.Contains(out, "需配合 -lyric") {
		t.Errorf("只给 -lyric 不该触发 -lrc-file 提示，实际输出:\n%s", out)
	}
	// 帮助信息里的「默认」字样是 flag.DefValue 渲染的。
	// lrcFile 默认 false 时它整段不出现，为 true 才会出现 ——
	// 这个文案一回来，就说明有人把默认值改回去了。
	if strings.Contains(out, "-lrc-file") && strings.Contains(out, "(默认 true)") {
		// 上面对 -lrc-file 的判断是宽松匹配（可能命中 -lyric 附近的行），
		// 这里只把「默认 true」当回归信号。
		t.Errorf("-lrc-file 不应再默认开启，实际输出:\n%s", out)
	}
}

// 配置文件侧默认值同样必须是 false：配置与 flag 必须一致，
// 否则「配置文件没写这项」时的行为取决于先走哪条分支，不可预测。
func TestConfigDefaultLRCFileIsFalse(t *testing.T) {
	cfg, err := client.LoadConfig(filepath.Join(t.TempDir(), "不存在.json"))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Default.LRCFile {
		t.Error("配置默认 lrcFile 应为 false")
	}
	if cfg.Default.Lyric {
		t.Error("配置默认 lyric 应为 false")
	}
}
