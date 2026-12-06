package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"mgd/internal/client"
)

// 三个示例配置是「用户第一次配置会照抄的东西」，必须与代码语义同步：
// index 现在的默认行为是「只搜不下载」，示例里写死一个编号会让新用户
// 打开工具就莫名其妙开始下载。
func TestExampleConfigsDefaultToNoDownload(t *testing.T) {
	for _, name := range []string{"config.example.json", "config.example.toml", "config.example.yaml"} {
		t.Run(name, func(t *testing.T) {
			// 从仓库根目录（本测试的父目录）读。
			path := filepath.Join("..", "..", name)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("读不到 %s: %v", name, err)
			}

			// 写进临时目录后按路径加载：走的是与用户完全相同的入口，
			// 而不是在内存里拼字符串 —— 那样测不出注释破坏语法之类的问题。
			dir := t.TempDir()
			dst := filepath.Join(dir, filepath.Base(name))
			if err := os.WriteFile(dst, data, 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := client.LoadConfigAny(dst)
			if err != nil {
				t.Fatalf("示例配置加载失败: %v", err)
			}

			// index 为空 = 不下载。示例文件写任何具体编号都是回归。
			if string(cfg.Default.Index) != "" {
				t.Errorf("%s 的 default.index = %q，应为空（只搜不下载的默认行为）",
					name, cfg.Default.Index)
			}
			idx, perr := client.ParseIndexSpec(string(cfg.Default.Index))
			if perr != nil || idx != nil {
				t.Errorf("空 index 应解析为空列表，得到 %v / %v", idx, perr)
			}
		})
	}
}

// 示例配置里必须写清楚「省略 index 会怎样」：这是本次行为的核心变更，
// 老用户与从旧版升级过来的人全靠这句话理解为什么搜完没文件。
func TestExampleConfigsDocumentNoIndexBehavior(t *testing.T) {
	// YAML/TOML 支持注释，可直接检查说明文字。
	for _, name := range []string{"config.example.toml", "config.example.yaml"} {
		path := filepath.Join("..", "..", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		body := string(data)
		if !strings.Contains(body, "只搜不下载") {
			t.Errorf("%s 未说明「省略 index = 只搜不下载」", name)
		}
		if !strings.Contains(body, "search-only") {
			t.Errorf("%s 未提及 -search-only 备选", name)
		}
	}
}
