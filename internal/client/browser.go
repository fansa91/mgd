package client

import (
	"fmt"
	"os/exec"
	"runtime"
)

// OpenInBrowser 用系统默认浏览器打开 URL（无头/无桌面环境则失败，调用方回退到打印链接）。
// 跨平台：macOS=open，Linux=xdg-open，Windows=start。
func OpenInBrowser(u string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		cmd = exec.Command("xdg-open", u)
	}
	return cmd.Run()
}

// 占位：保持 fmt 引用（部分构建路径）。
var _ = fmt.Sprintf
