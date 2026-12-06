package main

import (
	"flag"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mgd/internal/batchfile"
	"mgd/internal/client"
	"mgd/internal/downloader"
	"mgd/internal/history"
	"mgd/internal/syncstate"
)

// 版本信息（通过 -ldflags 注入）
var (
	version   = "dev"
	buildTime = "unknown"
	gitCommit = "unknown"
)

// fail 打印错误信息并以退出码 1 结束程序。
// 统一 57 处 fmt.Printf + os.Exit(1) 样板，也方便将来接入日志 / i18n。
func fail(format string, args ...any) {
	fmt.Printf(format, args...)
	os.Exit(1)
}

// linkFormatHint 根据平台给出可用链接格式提示。
// music-lib 各平台的链接解析器要求特定形式（如网易云单曲必须是 ?id= 形式，
// /song/xxx 路径形式反而解析失败），所以失败时给出可直接复制的示例。
func linkFormatHint(platform string) string {
	switch platform {
	case "netease":
		return "  提示: 请使用带 ?id= 参数的规范链接，例如\n" +
			"    单曲 https://music.163.com/song?id=xxx\n" +
			"    专辑 https://music.163.com/album?id=xxx\n" +
			"    歌单 https://music.163.com/#/playlist?id=xxx\n" +
			"  注意: /song/xxx 路径形式不被支持\n"
	case "qq":
		return "  提示: 请使用带 songmid 的规范链接，例如\n" +
			"    https://y.qq.com/portal/player.html?songmid=xxx\n"
	case "kugou":
		return "  提示: 请使用规范链接，例如\n" +
			"    https://www.kugou.com/song/xxx.html\n"
	case "kuwo":
		return "  提示: 请使用带 fid 的规范链接，例如\n" +
			"    https://www.kuwo.cn/yinyue/xxx.html\n"
	case "migu":
		return "  提示: 请使用带 copyrightId 的规范链接，例如\n" +
			"    https://music.migu.cn/v3/music/song/xxx.html\n"
	case "soda":
		return "  提示: 请使用带 songid 的规范链接，例如\n" +
			"    https://www.douyin.com/song/xxx\n"
	default:
		return "  提示: 请使用平台官网的歌曲/专辑/歌单链接\n"
	}
}

// noIndexHint 是「列出候选但用户没给 -index」时的提示行。
//
// 出现在四个非歌曲消费点（用户歌单、分类歌单、MV 搜索、专辑/歌单目录）：
// 这些路径列出的不是可下载的文件，而是「合集/MV 清单」，
// 用户得先选一个编号才能继续。措辞与歌曲搜索略有不同 ——
// 这里要说明的是「选哪一项」，不是「下不下」。
func noIndexHint() string {
	return "\n未指定编号（-index），未下载。可加 -index 1 或使用 -search-only 只看列表。"
}

// searchOnlySummary 是「搜完就停」的收尾行：告诉用户搜到多少条、以及这里没有下载。
// noun 用「条」计歌曲，用「个」计专辑/歌单/MV。
//
// 文案刻意不提 -search-only：走到这里有两种原因（主动传了 -search-only，
// 还是压根没给 -index），说「已启用」会让人以为漏看了某个 flag。
func searchOnlySummary(n int, noun string) string {
	return fmt.Sprintf("共 %d %s，未下载", n, noun)
}

func main() {
	// 长名 / 简写。别名用同一个 flag.Value 注册，写哪个都改同一个变量。
	fs := &flagSet{fs: flag.CommandLine, set: make(map[string]bool)}

	var versionFlag bool
	fs.BoolVar(&versionFlag, false, "显示版本信息", "version", "ver", "V")

	var configPath, platform, keyword, saveDir, cookie, mobile, code string
	var qrFile, quality, albumID, playlistID, searchType, mvID, mvKeyword, mvSaveDir string
	var link, topID, catID string
	var hotLimit, catPage, catLimit int
	// index 从 int 升级为字符串："3"、"1,3,5"、"1,3-5,8" 都接受。
	// 空字符串 = 未指定（此时看配置文件；配置也没有 = 只搜不下载）。
	var index indexSpec
	var qrWait, albumInterval int
	var isLite, login, qrLogin, withLyric, lrcFile, albumDir, trackPrefix, allMeta, flatAlbum bool
	var showTop, showHot, showCat, showMyPL bool
	var loginType string
	// 只搜索不下载：打印结果后退出，不取下载链接、不写文件。
	var searchOnly bool
	// 本次新增：并发下载 / 代理 / 批量任务 / 下载历史 / 增量同步 / 音质自动降级
	var concurrency int
	var proxyURL, batchFile, historyFile, syncStateFile string
	var noFallback, useSync bool

	// 配置文件默认位置按平台解析到系统用户配置目录（见 client.ResolveConfigPath），
	// 命令行显式给了 -config 就以命令行为准，这里只是默认值。
	defaultConfigPath, configPathSource := client.ResolveConfigPath()
	fs.StringVar(&configPath, defaultConfigPath, "配置文件路径", "config", "c")
	fs.StringVar(&platform, "", "平台：qq|netease|kugou|kuwo|migu|soda", "platform", "p")
	fs.StringVar(&keyword, "", "搜索关键词", "keyword", "k", "kw")
	// 说明里点明「不给就不下」：这是新的默认行为，老用户最需要知道的变化。
	fs.SpecVar(&index, "要下载的歌曲编号：单个 3、多个 1,3,5、区间 1,3-5,8（省略则不下载，仅搜索）", "index", "i", "n")
	fs.StringVar(&saveDir, "", "保存目录（空表示使用配置文件默认值）", "save-dir", "d", "out", "o")
	fs.BoolVar(&isLite, false, "酷狗概念版", "is-lite", "lite", "L")
	fs.StringVar(&cookie, "", "登录 Cookie（酷狗等平台需要登录才能下载）", "cookie", "ck")
	fs.BoolVar(&login, false, "执行酷狗验证码登录并保存 Cookie 到配置文件", "login", "lg")
	fs.StringVar(&mobile, "", "手机号（配合 -login 使用，避免交互输入）", "mobile", "m", "phone")
	fs.StringVar(&code, "", "短信验证码（配合 -login 使用，避免交互输入）", "code", "v", "sms")
	fs.BoolVar(&qrLogin, false, "二维码登录（支持 kugou/qq/netease；默认 kugou）", "qr-login", "qr")
	fs.StringVar(&qrFile, "", "二维码保存路径（配合 -qr-login；留空则终端渲染）", "qr-file", "qrf")
	fs.IntVar(&qrWait, 120, "二维码登录轮询超时（秒）", "qr-wait", "qrw")
	fs.StringVar(&quality, "", "下载音质：128|320|flac|high|multitrack|"+
		"magic_piano|magic_acappella|magic_subwoofer|magic_ancient|magic_dj|magic_surnay（默认 128）",
		"quality", "q", "bit")
	fs.StringVar(&albumID, "", "下载整张专辑（专辑 id）", "album", "a", "al")
	fs.StringVar(&playlistID, "", "下载整个歌单（歌单 id）", "playlist", "l", "pl")
	fs.StringVar(&searchType, "", "搜索目标：song(默认)|album|playlist", "type", "t", "search")
	fs.StringVar(&mvID, "", "下载 MV（MV id）", "mv", "mv-id", "mvdl")
	fs.StringVar(&mvKeyword, "", "搜索 MV（关键词）", "mv-search", "mvk", "mvkw")
	fs.StringVar(&mvSaveDir, "", "MV 保存目录（空表示使用配置文件默认值）", "mv-dir", "mvout", "mvo")
	// ---- music-lib 扩展：链接 / 排行榜 / 热门 / 歌单分类 / 用户歌单 / 微信登录 ----
	fs.StringVar(&link, "", "直接下载平台歌曲/专辑/歌单链接（如 https://y.qq.com/portal/player.html?songmid=<songmid>）", "link", "url", "u")
	fs.BoolVar(&showTop, false, "列出当前平台排行榜目录", "top")
	fs.StringVar(&topID, "", "下载指定排行榜（配合 -top 查看 ID）", "top-id", "topid", "tl")
	fs.BoolVar(&showHot, false, "下载当前平台热门歌曲（-hot-limit 控制数量，默认 30）", "hot")
	fs.IntVar(&hotLimit, 30, "热门歌曲数量（配合 -hot）", "hot-limit", "hl")
	fs.BoolVar(&showCat, false, "列出当前平台歌单分类目录", "cat")
	fs.StringVar(&catID, "", "下载指定分类的歌单（配合 -cat 查看 ID）", "cat-id", "cati")
	fs.IntVar(&catPage, 1, "歌单分页页码（配合 -cat-id，从 1 起）", "cat-page", "catp")
	fs.IntVar(&catLimit, 30, "歌单分页大小（配合 -cat-id）", "cat-limit", "catl")
	fs.BoolVar(&showMyPL, false, "列出当前登录账号的用户歌单（需 -cookie）", "my-playlists", "mypl")
	fs.StringVar(&loginType, "", "二维码登录方式：ptlogin2(默认)|wx（仅 qq，-qr-login）", "login-type", "ltype")
	fs.BoolVar(&withLyric, false, "下载歌词并写入标签（含翻译）", "lyric", "ly", "word")
	// 默认 false：它控制「歌词要不要另外留一份 .lrc 边车」，本身不取歌词。
	// 早先默认 true，但歌词总开关 -lyric 默认 false，于是「只写 -lrc-file」
	// 会因为没开 lyric 而一个 .lrc 都不生成；反过来「只写 -lyric」又会被
	// 这个 true 拖着多吐一个边车文件。两边单独都不灵、一组合又多余。
	fs.BoolVar(&lrcFile, false, "同时保存 .lrc 边车歌词文件（需配合 -lyric，仅写标签时不生效）", "lrc-file", "lrc", "lf")
	fs.IntVar(&albumInterval, 2, "专辑下载间隔秒数（队列节流，防限流）", "album-interval", "ai", "gap")
	fs.BoolVar(&albumDir, true, "专辑下载到独立子目录（-flat 可关闭）", "album-dir", "adir")
	fs.BoolVar(&flatAlbum, false, "专辑歌曲直接放在保存目录，不建专辑子目录", "flat", "noflat")
	fs.BoolVar(&trackPrefix, true, "文件名加音轨号前缀（01 - 歌名）", "track-prefix", "tp", "no", "trk")
	// -meta 是一站式开关：一次性打开歌词 + .lrc 边车 + 音轨号前缀。
	fs.BoolVar(&allMeta, false, "一键开启：歌词 + .lrc 边车文件 + 音轨号前缀", "meta", "all-meta", "M")

	// ---- 并发下载 / 代理 / 批量 / 历史 / 同步 / 音质降级 ----
	fs.IntVar(&concurrency, 1, "并发下载数（默认1保持节流；>1 时专辑下载走并发队列）", "concurrency", "cc", "jobs")
	fs.StringVar(&proxyURL, "", "HTTP/HTTPS/SOCKS5 代理，如 http://127.0.0.1:7890（云 IP 被限流时用）", "proxy", "px")
	fs.StringVar(&batchFile, "", "批量任务文件：每行「平台<分隔符>关键词[<分隔符>音质]」，一次跑完", "batch", "bf")
	fs.StringVar(&historyFile, "", "下载历史/去重记录文件（与 -sync 配合可避免重复下载）", "history", "hf")
	fs.StringVar(&syncStateFile, "", "增量同步状态文件（配合 -sync 只下新增曲目）", "sync-file", "sf")
	fs.BoolVar(&useSync, false, "对专辑/歌单启用增量同步：比对远端后只下载未见过的新曲目", "sync")
	fs.BoolVar(&noFallback, false, "关闭音质自动降级：下载失败时不再尝试下一档可用音质", "no-fallback", "nofb")
	// 与 -keyword / -mv-search / -type album|playlist 配合：只打印搜索结果，不下载。
	fs.BoolVar(&searchOnly, false, "只搜索不下载：打印结果后退出", "search-only", "so", "S")

	flag.Usage = fs.Usage
	flag.Parse()

	if versionFlag {
		fmt.Printf("mgd version %s\n", version)
		fmt.Printf("  build time: %s\n", buildTime)
		fmt.Printf("  git commit: %s\n", gitCommit)
		os.Exit(0)
	}

	// 一个 flag 都没给时打印帮助并退出。
	// 之前会掉到「请指定平台」那一行 —— 一个刚装好、敲了
	// `mgd` 就回车的人，看到的是一句他没读过的术语，而不是怎么用。
	// set 里只有真正解析到的 flag，一个都没解析到时长度为 0。
	// （不能用 flag.NArg()：它只数位置参数，`mgd -p kugou -k ...`
	//  一个位置参数都没有，照样是 0。）
	if len(fs.set) == 0 {
		flag.Usage()
		os.Exit(0)
	}

	// 记录哪些命令行参数被显式指定 —— 未指定的用配置文件里的值。
	setFlags := fs.set

	// 加载配置文件。默认支持 config.json，另外按扩展名/内容嗅辩支持 TOML/YAML，
	// 并叠加 <config.d/> 目录下的覆盖层（按文件名排序，后者胜出）。
	cfg, appliedOverrides, err := client.LoadConfigWithOverrides(configPath)
	if err != nil {
		fail("加载配置文件失败: %v\n", err)
	}
	for _, name := range appliedOverrides {
		fmt.Printf("已应用配置覆盖: %s\n", name)
	}
	// 让用户知道配置/cookie 实际落在哪：默认位置、显式指定、还是旧版工作目录回退。
	if !setFlags["config"] {
		switch configPathSource {
		case "cwd-legacy":
			fmt.Printf("配置文件: %s（旧版工作目录配置；用 -config 迁移到系统默认位置）\n", configPath)
		default:
			if _, statErr := os.Stat(configPath); os.IsNotExist(statErr) {
				fmt.Printf("配置文件: %s（不存在，首次登录会自动创建）\n", configPath)
			} else {
				fmt.Printf("配置文件: %s\n", configPath)
			}
		}
	}

	// 编号选择：命令行 > 配置文件 > 不下载。
	// 解析放在这里而不是 flag.Parse 后，因为配置文件也贡献一份候选值，
	// 要等两份都拿到才能决定最终选哪几个编号。
	if !index.set() && string(cfg.Default.Index) != "" {
		if serr := index.Set(string(cfg.Default.Index)); serr != nil {
			fail("配置里的 index 无效: %v\n", serr)
		}
	}
	if index.set() {
		if _, perr := index.parse(); perr != nil {
			from := "-index"
			if !setFlags["index"] {
				from = "配置里的 index"
			}
			fail("%s 无效: %v\n", from, perr)
		}
	}

	// -sync 未指定 -sync-file 时给一个默认路径（与配置文件同目录），
	// 否则 syncstate.Load("") 会把状态写在进程 cwd 下、多目录下载时互相覆盖。
	if useSync && syncStateFile == "" {
		syncStateFile = strings.TrimSuffix(configPath, filepath.Ext(configPath)) + ".sync.json"
		fmt.Printf("增量同步状态文件: %s（可用 -sync-file 覆盖）\n", syncStateFile)
	}

	// -proxy：命令行优先，其次配置文件里的 proxyUrl 字段。
	// music-lib 内部各平台的 http.Client 是自建的、没有注入点，
	// 所以这里同时设进程级 HTTP_PROXY/HTTPS_PROXY/ALL_PROXY，
	// 让那些请求也走同一个代理。
	if !setFlags["proxy"] {
		proxyURL = cfg.Default.ProxyURL
	}
	if proxyURL != "" {
		if _, perr := client.ParseProxyURL(proxyURL); perr != nil {
			fail("-proxy 地址无效: %v\n", perr)
		}
		client.SetProcessProxy(mustParseProxy(proxyURL))
		fmt.Printf("使用代理: %s\n", proxyURL)
	}

	// 批量任务模式优先：-batch 指定后，后面的平台/关键词都从这个文件读。
	if batchFile != "" {
		runBatchMode(batchFile, cfg, batchOptions{
			concurrency: concurrency,
			proxyURL:    proxyURL,
			useSync:     useSync,
			syncFile:    syncStateFile,
			historyFile: historyFile,
			noFallback:  noFallback,
			withLyric:   withLyric,
			lrcFile:     lrcFile,
			trackPrefix: trackPrefix,
			albumDir:    albumDir,
			interval:    albumInterval,
		})
		return
	}

	// -meta 是一站式开关：打开歌词 + .lrc 边车 + 音轨号前缀。
	// 显式指定的单项仍可单独覆盖。
	if allMeta {
		withLyric = true
		lrcFile = true
		trackPrefix = true
	}
	// -flat 是 -album-dir 的反面：显式指定时优先。
	if flatAlbum {
		albumDir = false
	}

	// 命令行优先于配置文件；都没给就用配置文件的默认值。
	// -meta 已经把这三项设成 true，标记为「已指定」，避免被配置文件覆盖。
	if allMeta {
		setFlags["lyric"] = true
		setFlags["lrc-file"] = true
		setFlags["track-prefix"] = true
	}
	if flatAlbum {
		setFlags["album-dir"] = true
	}
	applyConfigDefaults(cfg, setFlags, &cliOptions{
		lyric:         &withLyric,
		lrcFile:       &lrcFile,
		trackPrefix:   &trackPrefix,
		quality:       &quality,
		albumDir:      &albumDir,
		albumInterval: &albumInterval,
		saveDir:       &saveDir,
	})

	// -lrc-file 只决定「歌词取到之后要不要另外留一份 .lrc 边车」，
	// 它自己不会去取歌词。开着它却不开 -lyric 时静默无效最坑人：
	// 用户以为会有边车文件，下完发现目录里什么都没有。
	// 命令行与配置两种来源都以这里为准提示一次。
	if lrcFile && !withLyric {
		fmt.Println("提示: -lrc-file 需配合 -lyric 才会生成 .lrc 边车文件" +
			"（两者都要用 -lyric -lrc-file，或一步到位 -meta）")
	}

	// 确定平台
	if platform == "" {
		// 登录模式只支持酷狗 —— 没指定平台就默认酷狗
		if login || qrLogin {
			platform = "kugou"
		} else if len(cfg.Platforms) == 1 {
			for name := range cfg.Platforms {
				platform = name
			}
		} else {
			fail("请指定平台：-platform <qq|netease|kugou>（简写 -p）")
		}
	}

	// 获取平台配置
	baseURL, cfgCookie, cfgIsLite, hasPlatform := cfg.PlatformOption(platform)

	// 合并命令行参数和配置文件
	if !hasPlatform || baseURL == "" {
		switch platform {
		case "qq":
			baseURL = "https://c.y.qq.com"
		case "netease":
			baseURL = "http://music.163.com"
		case "kugou":
			baseURL = "https://gateway.kugou.com"
		}
	}
	if cookie == "" {
		cookie = cfgCookie
	}
	// 概念版开关：命令行 > 配置文件。
	// 登录成功后 isLite 会写进配置文件，之后自动沿用，不需要每次手动加 -lite。
	// （用 setFlags 区分「未指定」和「显式 -is-lite=false」。）
	if !setFlags["is-lite"] {
		isLite = cfgIsLite
	}

	// 二维码登录（支持 kugou / qq / netease）。没指定平台默认 kugou。
	if qrLogin {
		if platform == "" {
			platform = "kugou"
		}

		switch platform {
		case "kugou":
			// 酷狗二维码登录必须用概念版（appid 3116）：二维码的 appid 要与
			// token 所属平台一致，用标准版会报 20018。登录成功后把 isLite=true
			// 写进配置文件，之后下载就自动沿用，不用每次加 -lite。
			if loginType != "" {
				fail("-login-type 仅支持 qq 平台（微信扫码），当前 %s 不支持\n", platform)
			}
			isLite = true
			kg := client.NewKugou(client.Option{
				BaseURL: baseURL,
				Cookie:  cookie,
				IsLite:  isLite,
			})
			if st := cfg.DeviceOf(platform); st != nil {
				kg.SetDeviceState(*st)
			}
			var qrOut io.Writer
			if qrFile != "" {
				f, err := os.Create(qrFile)
				if err != nil {
					fail("创建二维码文件失败: %v\n", err)
				}
				defer f.Close()
				qrOut = f
			}
			newCookie, err := kg.LoginWithQRCodeOpts(qrOut, time.Duration(qrWait)*time.Second, qrOut == nil)
			if err != nil {
				fail("二维码登录失败: %v\n", err)
			}
			cfg.SetPlatform(platform, baseURL, newCookie, isLite)
			dev := kg.DeviceState()
			cfg.SetDevice(platform, &dev)
			if err := client.SaveConfig(configPath, cfg); err != nil {
				fail("保存配置失败: %v\n", err)
			}
			fmt.Printf("登录成功！Cookie 已保存到 %s\n", configPath)
			return

		case "qq":
			// QQ 音乐走 music-lib：使用 xui.ptlogin2.qq.com 新域名 + 预热登录页
			// 拿 pt_login_sig，比旧的 ssl.ptlogin2.qq.com 稳定（旧的会被 WAF 403）。
			ml := client.NewMusicLib("qq", cookie, "")
			var qrOut io.Writer
			if qrFile != "" {
				f, err := os.Create(qrFile)
				if err != nil {
					fail("创建二维码文件失败: %v\n", err)
				}
				defer f.Close()
				qrOut = f
			}
			newCookie, err := ml.LoginWithQRType(loginType, qrOut, time.Duration(qrWait)*time.Second)
			if err != nil {
				fail("二维码登录失败: %v\n", err)
			}
			cfg.SetPlatform(platform, baseURL, newCookie, isLite)
			if err := client.SaveConfig(configPath, cfg); err != nil {
				fail("保存配置失败: %v\n", err)
			}
			fmt.Printf("QQ 音乐登录成功！Cookie 已保存到 %s\n", configPath)
			return

		case "netease":
			// 网易云走 music-lib：接口域名是 interface.music.163.com（不是 music.163.com），
			// 并且会伪装国内 IP，绕开云服务器 IP 的 8821 风控。
			if loginType != "" {
				fail("-login-type 仅支持 qq 平台（微信扫码），当前 %s 不支持\n", platform)
			}
			ne := client.NewMusicLib("netease", cookie, "")
			var qrOut io.Writer
			if qrFile != "" {
				f, err := os.Create(qrFile)
				if err != nil {
					fail("创建二维码文件失败: %v\n", err)
				}
				defer f.Close()
				qrOut = f
			}
			newCookie, err := ne.LoginWithQRCode(qrOut, time.Duration(qrWait)*time.Second, qrOut == nil)
			if err != nil {
				fail("二维码登录失败: %v\n", err)
			}
			cfg.SetPlatform(platform, baseURL, newCookie, isLite)
			if err := client.SaveConfig(configPath, cfg); err != nil {
				fail("保存配置失败: %v\n", err)
			}
			fmt.Printf("网易云登录成功！Cookie 已保存到 %s\n", configPath)
			return

		default:
			fail("平台 %s 暂不支持二维码登录（支持: kugou|qq|netease）\n", platform)
		}
	}

	// 如果是登录模式
	if login {
		// 没指定平台时：酷狗走概念版，网易云走短信登录（默认平台按 mobile/code 有无定）。
		if platform == "" {
			platform = "kugou"
		}
		switch platform {
		case "kugou":
			// 验证码登录同样走概念版（appid 3116），并把 isLite=true 持久化。
			isLite = true

			kg := client.NewKugou(client.Option{
				BaseURL: baseURL,
				Cookie:  cookie,
				IsLite:  isLite,
			})
			// 恢复已保存的设备身份：验证码与登录必须使用同一设备
			if st := cfg.DeviceOf(platform); st != nil {
				kg.SetDeviceState(*st)
			}
			var newCookie string
			var err error
			switch {
			case mobile != "" && code != "":
				// 非交互模式：手机号和验证码都由命令行提供
				newCookie, err = kg.LoginWithCode(mobile, code)
			case mobile != "":
				// 只发验证码，稍后用 -code 完成登录
				if err = kg.SendSMSCode(mobile); err != nil {
					// 即使发送失败，也把设备身份与 isLite 落盘 ——
					// 下次 -code 登录必须用同一个设备。
					dev := kg.DeviceState()
					cfg.SetDevice(platform, &dev)
					cfg.SetPlatform(platform, baseURL, cookie, isLite)
					_ = client.SaveConfig(configPath, cfg)
					fail("发送验证码失败: %v\n", err)
				}
				fmt.Println("验证码已发送，请查收短信。")
				dev := kg.DeviceState()
				cfg.SetDevice(platform, &dev)
				// 同时把 isLite=true 写进配置：登录成功后（或者下一步 -code）
				// 都会沿用概念版，不必再手动加 -lite。
				cfg.SetPlatform(platform, baseURL, cookie, isLite)
				if err = client.SaveConfig(configPath, cfg); err != nil {
					fail("保存设备信息失败: %v\n", err)
				}
				fmt.Printf("设备信息已保存到 %s，请用 -code <验证码> 完成登录\n", configPath)
				return
			default:
				// 交互模式
				newCookie, err = kg.LoginKugou()
			}
			if err != nil {
				fail("登录失败: %v\n", err)
			}
			cfg.SetPlatform(platform, baseURL, newCookie, isLite)
			dev := kg.DeviceState()
			cfg.SetDevice(platform, &dev)
			if err := client.SaveConfig(configPath, cfg); err != nil {
				fail("保存配置失败: %v\n", err)
			}
			fmt.Printf("登录成功！Cookie 已保存到 %s\n", configPath)
			return

		case "netease":
			// 网易云短信验证码登录。
			ne := client.NewNetease(client.Option{
				BaseURL: baseURL,
				Cookie:  cookie,
			})
			switch {
			case mobile != "" && code != "":
				if ok, err := ne.CheckPhone(mobile); err != nil {
					fail("检查手机号失败: %v\n", err)
				} else if !ok {
					fail("网易云: 手机号 %s 未注册\n", mobile)
				}
				sess, err := ne.SendSms(mobile, ne.Cookie())
				if err != nil {
					fail("发送验证码失败: %v\n", err)
				}
				newCookie, err := ne.LoginWithSms(mobile, code, sess)
				if err != nil {
					fail("登录失败: %v\n", err)
				}
				cfg.SetPlatform(platform, baseURL, newCookie, isLite)
				if err := client.SaveConfig(configPath, cfg); err != nil {
					fail("保存配置失败: %v\n", err)
				}
				fmt.Printf("网易云登录成功！Cookie 已保存到 %s\n", configPath)
				return
			case mobile != "":
				// 只发短信，稍后用 -code 完成登录。
				if ok, err := ne.CheckPhone(mobile); err != nil {
					fail("检查手机号失败: %v\n", err)
				} else if !ok {
					fail("网易云: 手机号 %s 未注册\n", mobile)
				}
				if err := ne.SendSmsCodeOnly(mobile); err != nil {
					fail("发送验证码失败: %v\n", err)
				}
				fmt.Println("网易云验证码已发送，请查收短信。")
				cfg.SetPlatform(platform, baseURL, ne.Cookie(), isLite)
				if err := client.SaveConfig(configPath, cfg); err != nil {
					fail("保存会话失败: %v\n", err)
				}
				fmt.Printf("请用 -code <验证码> 完成登录\n")
				return
			default:
				fail("网易云短信登录需要 -mobile <手机号>（发码）或 -mobile + -code（完成登录）")
			}

		case "qq":
			// QQ 音乐手机验证码登录（走 musics.fcg，不碰 ptlogin2 风控）。
			qq := client.NewQQMusic(client.Option{
				BaseURL: baseURL,
				Cookie:  cookie,
			})
			switch {
			case mobile != "" && code != "":
				newCookie, err := qq.AuthorizeByCode(mobile, code)
				if err != nil {
					fail("QQ 登录失败: %v\n", err)
				}
				cfg.SetPlatform(platform, baseURL, newCookie, isLite)
				if err := client.SaveConfig(configPath, cfg); err != nil {
					fail("保存配置失败: %v\n", err)
				}
				fmt.Printf("QQ 音乐登录成功！Cookie 已保存到 %s\n", configPath)
				return
			case mobile != "":
				// 只发一次验证码。
				if err := qq.SendAuthCode(mobile); err != nil {
					fail("QQ 发送验证码失败: %v\n", err)
				}
				fmt.Println("QQ 音乐验证码已发送，请查收短信（本步只发一次）。")
				fmt.Printf("收到后用 -login -p qq -m %s -code <验证码> 完成登录\n", mobile)
				return
			default:
				fail("QQ 音乐登录需要 -mobile <手机号>（发码）或 -mobile + -code（完成登录）")
			}

		default:
			fail("平台 %s 暂不支持验证码登录（支持: kugou|netease|qq）\n", platform)
		}
	}

	svc := newService(platform, baseURL, isLite, cookie, quality)
	if svc == nil {
		fail("不支持的平台")
	}

	// music-lib 扩展功能：链接 / 排行榜 / 热门 / 歌单分类 / 用户歌单 / VIP / 动态音质
	// 这些功能都走 MusicLib（6 平台），非 music-lib 平台（kugou 走内置客户端）不可用。
	fileName := cfg.Default.FileNamePattern()
	if fileName == "" {
		fileName = "{artist} - {title}"
	}
	if link != "" || showTop || showHot || showCat || topID != "" || catID != "" || showMyPL {
		var m *client.MusicLib
		var ok bool
		if m, ok = svc.(*client.MusicLib); !ok {
			fail("-link/-top/-hot/-cat/-my-playlists 仅支持 music-lib 平台（kuwo|migu|soda|netease|qq；kugou 走内置客户端）")
		}
		if quality != "" {
			m.SetQuality(quality)
		}

		// 动态音质提示：当前平台实际可用档位
		if opts := m.ListQualityOptions(); len(opts) > 0 {
			labels := make([]string, 0, len(opts))
			for _, o := range opts {
				l := o.Label
				if l == "" {
					l = string(o.Value)
				}
				if o.VIP {
					l += "(VIP)"
				}
				labels = append(labels, l)
			}
			fmt.Printf("可选音质: %s\n", strings.Join(labels, " / "))
		}

		// -cat 列出分类目录（-cat-id 需配合使用）
		if showCat {
			cats, cerr := m.GetPlaylistCategories()
			if cerr != nil {
				fail("获取歌单分类失败: %v\n", cerr)
			}
			fmt.Printf("\n找到 %d 个歌单分类:\n", len(cats))
			for i, c := range cats {
				fmt.Printf("  %d) %s [%s]\n", i+1, c.Name, c.ID)
			}
			os.Exit(0)
		}

		// -my-playlists 列出登录账号的用户歌单
		if showMyPL {
			p, lim := 1, 30
			if setFlags["cat-page"] {
				p = catPage
			}
			if setFlags["cat-limit"] {
				lim = catLimit
			}
			pls, perr := m.GetUserPlaylists(p, lim)
			if perr != nil {
				fail("获取用户歌单失败: %v\n", perr)
			}
			if len(pls) == 0 {
				fmt.Println("未找到用户歌单（需登录态 cookie）")
				os.Exit(0)
			}
			fmt.Printf("\n找到 %d 个用户歌单:\n", len(pls))
			for i, pl := range pls {
				fmt.Printf("  %d) %s [%s]\n", i+1, pl.Name, pl.ID)
			}
			idx := pickIndices(index.raw, len(pls), false, "歌单")
			if len(idx) == 0 {
				fmt.Println(noIndexHint())
				os.Exit(0)
			}
			sel := pls[idx[0]-1]
			songs, err := m.PlaylistSongs(sel.ID)
			if err != nil {
				fail("获取歌单歌曲失败: %v\n", err)
			}
			if len(songs) == 0 {
				fail("歌单没有歌曲")
			}
			for i := range songs {
				songs[i].Platform = m.Name()
				songs[i].TrackTotal = len(songs)
			}
			dirName := downloader.AlbumDirName(sel.Name, "")
			if dirName == "" {
				dirName = sel.ID
			}
			runBatchDownload(cfg, svc, nil, m, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, fileName, concurrency, quality, noFallback)
			return
		}

		// -cat-id 下载指定分类的歌单
		if catID != "" {
			p, lim := catPage, catLimit
			if p <= 0 {
				p = 1
			}
			if lim <= 0 {
				lim = 30
			}
			pls, cerr := m.GetCategoryPlaylists(catID, p, lim)
			if cerr != nil {
				fail("获取分类歌单失败: %v\n", cerr)
			}
			if len(pls) == 0 {
				fmt.Println("分类下没有歌单")
				os.Exit(0)
			}
			fmt.Printf("\n找到 %d 个歌单:\n", len(pls))
			for i, pl := range pls {
				fmt.Printf("  %d) %s [%s]\n", i+1, pl.Name, pl.ID)
			}
			idx := pickIndices(index.raw, len(pls), false, "歌单")
			if len(idx) == 0 {
				fmt.Println(noIndexHint())
				os.Exit(0)
			}
			sel := pls[idx[0]-1]
			songs, err := m.PlaylistSongs(sel.ID)
			if err != nil {
				fail("获取歌单歌曲失败: %v\n", err)
			}
			if len(songs) == 0 {
				fail("歌单没有歌曲")
			}
			for i := range songs {
				songs[i].Platform = m.Name()
				songs[i].TrackTotal = len(songs)
			}
			dirName := downloader.AlbumDirName(sel.Name, "")
			if dirName == "" {
				dirName = sel.ID
			}
			runBatchDownload(cfg, svc, nil, m, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, fileName, concurrency, quality, noFallback)
			return
		}

		// -top 列出榜单目录；-top-id 直接下载榜单
		if showTop || topID != "" {
			if showTop {
				tops, terr := m.GetTopLists()
				if terr != nil {
					fail("获取排行榜目录失败: %v\n", terr)
				}
				fmt.Printf("\n找到 %d 个排行榜:\n", len(tops))
				for i, t := range tops {
					extra := ""
					if t.UpdateFrequency != "" {
						extra = fmt.Sprintf(" (%s)", t.UpdateFrequency)
					}
					fmt.Printf("  %d) %s [%s]%s\n", i+1, t.Name, t.ID, extra)
				}
				// 没指定 top-id 时到此结束；指定了则继续走 top-id 分支
				if topID == "" {
					os.Exit(0)
				}
			}
			songs, err := m.GetTopListSongs(topID)
			if err != nil {
				fail("获取榜单歌曲失败: %v\n", err)
			}
			if len(songs) == 0 {
				fail("榜单没有歌曲")
			}
			fmt.Printf("共 %d 首歌曲\n\n", len(songs))
			for i := range songs {
				songs[i].Platform = m.Name()
				songs[i].TrackTotal = len(songs)
			}
			dirName := downloader.AlbumDirName("toplist-"+topID, "")
			if dirName == "" {
				dirName = topID
			}
			runBatchDownload(cfg, svc, nil, m, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, fileName, concurrency, quality, noFallback)
			return
		}

		// -hot 下载热门歌曲
		if showHot {
			lim := hotLimit
			if lim <= 0 {
				lim = 30
			}
			songs, err := m.GetHotSongs(lim)
			if err != nil {
				fail("获取热门歌曲失败: %v\n", err)
			}
			if len(songs) == 0 {
				fail("热门歌曲为空")
			}
			fmt.Printf("共 %d 首热门歌曲\n\n", len(songs))
			for i := range songs {
				songs[i].Platform = m.Name()
				songs[i].TrackTotal = len(songs)
			}
			dirName := downloader.AlbumDirName("hot", "")
			if dirName == "" {
				dirName = "hot"
			}
			runBatchDownload(cfg, svc, nil, m, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, fileName, concurrency, quality, noFallback)
			return
		}

		// -link 解析平台歌曲/专辑/歌单链接并下载
		if link != "" {
			// 先按 song 链接试，失败再按 album / playlist 链接试。
			// song 链接命中后走单曲下载；album/playlist 命中后走批量下载。
			if pl, songs, perr := m.ParsePlaylistLink(link); perr == nil && pl != nil && len(songs) > 0 {
				fmt.Printf("歌单: %s（%d 首）\n\n", pl.Name, len(songs))
				for i := range songs {
					songs[i].Platform = m.Name()
					songs[i].TrackTotal = len(songs)
				}
				dirName := downloader.AlbumDirName(pl.Name, "")
				if dirName == "" {
					dirName = pl.ID
				}
				runBatchDownload(cfg, svc, nil, m, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, fileName, concurrency, quality, noFallback)
				return
			}
			if pl, songs, perr := m.ParseAlbumLink(link); perr == nil && pl != nil && len(songs) > 0 {
				fmt.Printf("专辑: %s（%d 首）\n\n", pl.Name, len(songs))
				for i := range songs {
					songs[i].Platform = m.Name()
					songs[i].TrackTotal = len(songs)
				}
				dirName := downloader.AlbumDirName(pl.Name, "")
				if dirName == "" {
					dirName = pl.ID
				}
				runBatchDownload(cfg, svc, nil, m, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, fileName, concurrency, quality, noFallback)
				return
			}
			// 单曲链接（也可能是 album/playlist 链接但上面没命中，此时按单曲解析）
			song, serr := m.ParseLink(link)
			if serr != nil {
				fail("解析链接失败: %v\n%s", serr, linkFormatHint(platform))
			}
			fmt.Printf("歌曲: %s - %s（专辑: %s）\n", song.Artist, song.Title, song.Album)
			songs := []client.Song{*song}
			for i := range songs {
				songs[i].Platform = m.Name()
				songs[i].TrackTotal = len(songs)
			}
			dirName := ""
			runBatchDownload(cfg, svc, nil, m, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, fileName, concurrency, quality, noFallback)
			return
		}
	}

	// 整张专辑下载（队列顺序下载，防限流）
	if albumID != "" {
		// 酷狗走内置客户端；酷我/网易云/QQ 走 music-lib。
		var albumSongs []client.Song
		var kg *client.Kugou
		var ml *client.MusicLib
		var err error
		platformName := svc.Name()

		if k, ok := svc.(*client.Kugou); ok {
			kg = k
			if st := cfg.DeviceOf(platform); st != nil {
				kg.SetDeviceState(*st)
			}
			if quality != "" {
				kg.SetQuality(client.Quality(quality))
				fmt.Printf("音质: %s\n", kg.Quality())
			}
			fmt.Printf("正在获取专辑 %s 的歌曲列表 ...\n", albumID)
			kgSongs, kerr := kg.AlbumSongs(albumID)
			err = kerr
			if err == nil {
				for _, as := range kgSongs {
					albumSongs = append(albumSongs, client.Song{
						ID:           as.ID,
						Title:        as.Title,
						Artist:       as.Artist,
						Album:        as.Album,
						Platform:     kg.Name(),
						Duration:     as.Duration,
						CoverURL:     as.CoverURL,
						TrackNo:      as.TrackNo,
						DiscNo:       as.DiscNo,
						AlbumAudioID: as.AlbumAudioID,
					})
				}
			}
			platformName = kg.Name()
		} else if m, ok := svc.(*client.MusicLib); ok {
			ml = m
			if quality != "" {
				ml.SetQuality(quality)
			}
			fmt.Printf("正在获取专辑 %s 的歌曲列表 ...\n", albumID)
			albumSongs, err = ml.AlbumSongs(albumID)
			platformName = ml.Name()
		} else {
			fail("该平台暂不支持专辑下载")
		}

		if err != nil {
			fail("获取专辑歌曲列表失败: %v\n", err)
		}
		if len(albumSongs) == 0 {
			fail("专辑没有歌曲")
		}
		fmt.Printf("共 %d 首歌曲\n\n", len(albumSongs))

		// 准备歌曲对象
		songs := make([]client.Song, 0, len(albumSongs))
		for _, as := range albumSongs {
			// music-lib 的专辑歌曲已带完整元数据，直接复用。
			as.Platform = platformName
			songs = append(songs, as)
		}
		for i := range songs {
			songs[i].TrackTotal = len(songs)
		}

		// 目录名：<专辑名>（albumDir 为真时生效）
		dirName := downloader.AlbumDirName(songs[0].Album, songs[0].Artist)
		if dirName == "" {
			dirName = albumID
		}
		// 专辑内单曲的文件名模板（默认 "{artist} - {title}"）
		albumTpl := cfg.Default.AlbumFileNamePattern()

		runBatchDownload(cfg, svc, kg, ml, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, albumTpl, concurrency, quality, noFallback)
		return
	}

	// 整个歌单下载（队列顺序下载，防限流）
	if playlistID != "" {
		// 全部 6 平台都走 music-lib 的 GetPlaylistSongs。
		var plSongs []client.Song
		var err error
		platformName := svc.Name()

		if m, ok := svc.(*client.MusicLib); ok {
			if quality != "" {
				m.SetQuality(quality)
			}
			fmt.Printf("正在获取歌单 %s 的歌曲列表 ...\n", playlistID)
			plSongs, err = m.PlaylistSongs(playlistID)
			platformName = m.Name()
		} else {
			fail("该平台暂不支持歌单下载")
		}

		if err != nil {
			fail("获取歌单歌曲列表失败: %v\n", err)
		}
		if len(plSongs) == 0 {
			fail("歌单没有歌曲")
		}
		fmt.Printf("共 %d 首歌曲\n\n", len(plSongs))

		songs := make([]client.Song, 0, len(plSongs))
		for _, as := range plSongs {
			as.Platform = platformName
			songs = append(songs, as)
		}
		for i := range songs {
			songs[i].TrackTotal = len(songs)
		}

		// 目录名：<歌单ID>（albumDir 为真时生效）
		dirName := downloader.AlbumDirName(playlistID, "")
		if dirName == "" {
			dirName = playlistID
		}
		// 歌单内单曲的文件名模板（默认 "{artist} - {title}"）
		albumTpl := cfg.Default.AlbumFileNamePattern()

		// 歌单只支持 music-lib 平台，kg 传 nil
		var ml *client.MusicLib
		if m, ok := svc.(*client.MusicLib); ok {
			ml = m
		}
		runBatchDownload(cfg, svc, nil, ml, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, albumTpl, concurrency, quality, noFallback)
		return
	}

	// MV 下载
	if mvKeyword != "" || mvID != "" {
		_, mvCookie, _, _ := cfg.PlatformOption(platform)
		mvClient := client.NewMVClient(platform, mvCookie)
		var mvs []client.MVInfo
		var err error
		if mvKeyword != "" {
			fmt.Printf("正在 %s 搜索 MV: %s ...\n", platform, mvKeyword)
			mvs, err = mvClient.SearchMV(mvKeyword)
			if err != nil {
				fail("MV 搜索失败: %v\n", err)
			}
			if len(mvs) == 0 {
				fmt.Println("未找到 MV")
				os.Exit(0)
			}
			fmt.Printf("\n找到 %d 个 MV:\n", len(mvs))
			for i, mv := range mvs {
				sizeStr := ""
				if mv.Size > 0 {
					sizeStr = fmt.Sprintf(", %.1fMB", float64(mv.Size)/1024/1024)
				}
				fmt.Printf("  %d) %s - %s [%s]%s\n", i+1, mv.Artist, mv.Title, mv.ID, sizeStr)
			}
			// -search-only：只列 MV 搜索结果，不获取播放地址、不下载。
			if searchOnly {
				fmt.Printf("\n%s\n", searchOnlySummary(len(mvs), "个 MV"))
				return
			}
			idx := pickIndices(index.raw, len(mvs), false, "MV")
			if len(idx) == 0 {
				fmt.Println(noIndexHint())
				os.Exit(0)
			}
			mvID = mvs[idx[0]-1].ID
		}

		// 获取 MV 链接
		fmt.Printf("正在获取 MV %s 的播放地址 ...\n", mvID)
		mv, err := mvClient.GetMVURL(mvID)
		if err != nil {
			fail("获取 MV 链接失败: %v\n", err)
		}
		fmt.Printf("MV 链接: %s\n", mv.URL)

		// 下载
		outDir := mvSaveDir
		if outDir == "" {
			outDir = saveDir
		}
		if outDir == "" {
			outDir = cfg.Default.SaveDir
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			fail("创建目录失败: %v\n", err)
		}
		// 文件名：歌手 - 标题.mp4
		fileName := mv.Title
		if mv.Artist != "" {
			fileName = mv.Artist + " - " + fileName
		}
		fileName = strings.NewReplacer("/", "_", ",", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_").Replace(fileName)
		outPath := filepath.Join(outDir, fileName+".mp4")
		fmt.Printf("保存目录: %s\n", outDir)
		fmt.Printf("保存文件: %s\n", outPath)

		// MV 也走流式下载（临时文件 + 原子改名 + 重试 + Content-Length 校验）
		dl := downloader.New(client.DefaultTimeout, 1, "")
		written, err := dl.StreamDownloadToPath(mv.URL, outPath)
		if err != nil {
			fail("下载 MV 失败: %v\n", err)
		}
		fmt.Printf("\n✅ MV 下载完成: %s（%.1fMB）\n", outPath, float64(written)/1024/1024)
		return
	}

	// 恢复已保存的设备身份：登录与取链接必须使用同一个设备，
	// 否则取链接会因 dfid 不匹配而拿不到播放地址。
	if kg, ok := svc.(*client.Kugou); ok {
		if st := cfg.DeviceOf(platform); st != nil {
			kg.SetDeviceState(*st)
		}
		if quality != "" {
			kg.SetQuality(client.Quality(quality))
			fmt.Printf("音质: %s\n", kg.Quality())
		}
	}

	// 获取文件名模板（fileName 已在扩展功能区声明；此处仅补齐默认值）
	if fileName == "" {
		fileName = cfg.Default.FileNamePattern()
	}
	if fileName == "" {
		fileName = "{artist} - {title}"
	}

	// 搜索专辑 / 歌单（-type album / -type playlist）
	if searchType == "album" || searchType == "playlist" {
		var m *client.MusicLib
		var ok bool
		if m, ok = svc.(*client.MusicLib); !ok {
			fail("专辑/歌单搜索仅支持 music-lib 平台（kugou/kuwo/migu/soda/netease/qq）")
		}
		if quality != "" {
			m.SetQuality(quality)
		}

		var pls []struct {
			ID   string
			Name string
		}
		if searchType == "album" {
			fmt.Printf("正在 %s 搜索专辑: %s ...\n", platform, keyword)
			als, err := m.SearchAlbum(keyword)
			if err != nil {
				fail("专辑搜索失败: %v\n", err)
			}
			for _, a := range als {
				pls = append(pls, struct{ ID, Name string }{a.ID, a.Name})
			}
		} else {
			fmt.Printf("正在 %s 搜索歌单: %s ...\n", platform, keyword)
			pls2, err := m.SearchPlaylist(keyword)
			if err != nil {
				fail("歌单搜索失败: %v\n", err)
			}
			for _, p := range pls2 {
				pls = append(pls, struct{ ID, Name string }{p.ID, p.Name})
			}
		}

		if len(pls) == 0 {
			fmt.Println("未找到结果")
			os.Exit(0)
		}

		label := "专辑"
		if searchType == "playlist" {
			label = "歌单"
		}
		fmt.Printf("\n找到 %d 个%s:\n", len(pls), label)
		for i, p := range pls {
			fmt.Printf("  %d) %s [%s]\n", i+1, p.Name, p.ID)
		}

		// -search-only：只列专辑/歌单目录，不进入下载。
		if searchOnly {
			fmt.Printf("\n%s\n", searchOnlySummary(len(pls), "个"+label))
			return
		}

		idx := pickIndices(index.raw, len(pls), false, "专辑/歌单")
		if len(idx) == 0 {
			fmt.Println(noIndexHint())
			os.Exit(0)
		}
		sel := pls[idx[0]-1]

		// 下载选中的专辑/歌单（与 -a / -l 共用 runBatchDownload）
		fmt.Printf("\n正在获取 %s [%s] 的歌曲列表 ...\n", sel.Name, sel.ID)
		var songs []client.Song
		var err error
		if searchType == "album" {
			songs, err = m.AlbumSongs(sel.ID)
		} else {
			songs, err = m.PlaylistSongs(sel.ID)
		}
		if err != nil {
			fail("获取歌曲列表失败: %v\n", err)
		}
		if len(songs) == 0 {
			fmt.Println("没有歌曲")
			os.Exit(0)
		}
		fmt.Printf("共 %d 首歌曲\n\n", len(songs))

		for i := range songs {
			songs[i].Platform = m.Name()
			songs[i].TrackTotal = len(songs)
		}

		// 目录名：<专辑/歌单名>（albumDir 为真时生效）
		dirName := downloader.AlbumDirName(sel.Name, "")
		if dirName == "" {
			dirName = sel.ID
		}

		runBatchDownload(cfg, svc, nil, m, songs, dirName, saveDir, albumDir, withLyric, lrcFile, trackPrefix, albumInterval, fileName, concurrency, quality, noFallback)
		return
	}

	// 没有任何可下载的目标、也没给搜索词：这是「给了平台但没给关键词」
	// 的漏参数场景。让它打到远端只会搜回一堆噪声（或空结果），
	// 不如直接告诉用户还缺哪一项、常用的是哪个 flag。
	if keyword == "" && albumID == "" && playlistID == "" && mvID == "" &&
		mvKeyword == "" && link == "" && topID == "" && !showHot && batchFile == "" {
		fail("请指定搜索关键词：-keyword <关键词>（简写 -k），" +
			"或改用 -album / -playlist / -mv / -top / -hot 直接指定目标")
	}

	fmt.Printf("正在 %s 搜索: %s ...\n", platform, keyword)
	songs, err := svc.Search(keyword)
	if err != nil {
		fail("搜索失败: %v\n", err)
	}
	if len(songs) == 0 {
		fmt.Println("未找到歌曲")
		os.Exit(0)
	}

	fmt.Println("\n搜索结果:")
	for i, s := range songs {
		fmt.Printf("  %d) %s - %s (专辑: %s, 时长: %ds)\n", i+1, s.Artist, s.Title, s.Album, s.Duration)
	}

	// -search-only：到此为止，不取链接、不下载。
	if searchOnly {
		fmt.Printf("\n%s\n", searchOnlySummary(len(songs), "条结果"))
		return
	}

	// 确定下载索引。空 = 没说要下哪首 = 新的默认行为：只搜不下载。
	idx := pickIndices(index.raw, len(songs), true, "歌曲")
	if len(idx) == 0 {
		fmt.Printf("\n%s\n", searchOnlySummary(len(songs), "条结果"))
		fmt.Println("提示: 加 -index <编号> 才会下载，例如 -index 1 或 -index 1,3-5")
		return
	}

	var picked []client.Song
	for _, n := range idx {
		picked = append(picked, songs[n-1])
	}
	if len(picked) == 1 {
		// 单首：沿用旧版路径，失败即 fail（退出码非 0），输出格式一字不变。
		// 老脚本靠「失败就非 0」判断成败，不能悄悄变成「打警告后 return 0」。
		if err := downloadOneSong(svc, picked[0], platform, withLyric, lrcFile, saveDir, fileName, cfg); err != nil {
			fail("%v\n", err)
		}
		return
	}

	// 多首：逐首独立处理。单首失败不中断整批 —— 选 8 首时第 3 首没版权，
	// 用户仍然想要另外 7 首；失败在末尾汇总。
	fmt.Printf("\n共选中 %d 首，开始下载:\n", len(picked))
	targetDir := saveDir
	if targetDir == "" {
		targetDir = cfg.Default.SaveDir
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		fail("创建目录失败: %v\n", err)
	}
	okCount := 0
	var errs []error
	for i, s := range picked {
		fmt.Printf("\n[%d/%d] %s - %s\n", i+1, len(picked), s.Artist, s.Title)
		if err := downloadOneSong(svc, s, platform, withLyric, lrcFile, saveDir, fileName, cfg); err != nil {
			fmt.Printf("  ⚠️  %v\n", err)
			errs = append(errs, fmt.Errorf("%s - %s: %w", s.Artist, s.Title, err))
			continue
		}
		okCount++
	}
	fmt.Printf("\n完成: %d/%d 首成功", okCount, len(picked))
	if len(errs) > 0 {
		fmt.Printf("，%d 首失败", len(errs))
	}
	fmt.Println()
	// 全失败时退出码非 0：批量路径对单首失败是容错的（继续下完其余的），
	// 但「一首都没成」必须让调用方看见 —— 否则 CI/脚本里
	// -index 1,3 全挂却返回成功，等于静默吞错。
	if okCount == 0 {
		fail("选中 %d 首全部失败\n", len(picked))
	}
}

// downloadOneSong 完成一首歌的完整下载：取链接（含 VIP 提示）→ 歌词 →
// 封面元数据 → 落盘。返回 error 而不调用 fail，好让多选路径逐首容错。
//
// 单首路径把这里返回的 error 直接交给 fail，输出与旧版一致。
func downloadOneSong(svc client.Service, song client.Song, platform string, withLyric, lrcFile bool, saveDir, fileName string, cfg *client.Config) error {
	fmt.Printf("正在获取下载链接: %s - %s ...\n", song.Artist, song.Title)
	url, err := svc.GetSongURL(song.ID)
	if err != nil {
		// VIP 检测提示：kugou/soda 取链失败时查一下 cookie 是否 VIP，给出明确原因。
		if m, ok := svc.(*client.MusicLib); ok && (platform == "kugou" || platform == "soda") {
			if isVip, verr := m.IsVipAccount(); verr == nil && !isVip {
				return fmt.Errorf("获取下载链接失败: %v\n  提示: 当前 %s 账号非 VIP，高音质直链需要登录态（可用 -qr-login 扫码）", err, m.Name())
			}
		}
		return fmt.Errorf("获取下载链接失败: %v", err)
	}
	song.URL = url
	fmt.Printf("下载链接: %s\n", url)

	// 歌词（含翻译）
	if withLyric {
		var kg *client.Kugou
		var ml *client.MusicLib
		if k, ok := svc.(*client.Kugou); ok {
			kg = k
		} else if m, ok := svc.(*client.MusicLib); ok {
			ml = m
		}
		lr, lerr := fetchLyricFor(kg, ml, &song)
		if lerr == nil && lr != nil {
			song.Lyrics = lr.Lyrics
			song.Translation = lr.Translation
			song.KRC = lr.KRC
			song.SaveLRCFile = lrcFile
			if lr.Translation != "" {
				fmt.Printf("歌词+翻译已获取 (来源: %s)\n", lr.Source)
			} else {
				fmt.Printf("歌词已获取 (来源: %s)\n", lr.Source)
			}
		} else {
			fmt.Printf("⚠️  歌词获取失败: %v\n", lerr)
		}
	}

	// 补齐封面等元数据（部分平台在取链接时才能拿到封面地址）
	if info, ierr := svc.GetSongInfo(song.ID); ierr == nil {
		if info.CoverURL != "" {
			song.CoverURL = info.CoverURL
		}
		if info.CoverData != nil {
			song.CoverData = info.CoverData
			song.CoverMime = info.CoverMime
		}
	}

	targetDir := saveDir
	if targetDir == "" {
		targetDir = cfg.Default.SaveDir
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		return fmt.Errorf("创建目录失败: %v", err)
	}

	dl := downloader.New(client.DefaultTimeout, 3, fileName)
	path, err := dl.Download(song, targetDir)
	if err != nil {
		return fmt.Errorf("下载失败: %v", err)
	}
	fmt.Printf("✅ 下载完成: %s\n", path)
	return nil
}

// resolveIndices 把 -index（命令行 + 配置文件合并后的字符串）解成一组序号。
//
// 空 spec 表示「没说要下哪首」：返回 nil、nil，由调用方决定是退出还是逐个
// 处理。解析失败时把错误原样带回，调用方用 fail 报出去。
//
// 为什么不让调用方自己 split(",")："1,3-5,8" 里的区间需要展开，五处
// 消费点各写一遍必然会出现不一致的边界处理，集中在一个人手里测一次就够。
func resolveIndices(spec string) ([]int, error) {
	return client.ParseIndexSpec(spec)
}

// pickIndices 是消费点最常用的一步：解出序号、校验上界、把 spec 里的
// 非法早退变成 fail()。upper 是候选列表长度（结果数 / 专辑数）。
//
// multiple 为真时放行多选（歌曲搜索结果）；为假时只允许一个编号 ——
// 专辑/歌单/MV 选择路径的后续动作是「取这个合集的歌曲列表」或「取这个
// MV 的地址」，天然一次只能做一个，多选会给用户"只下了第一个"的错觉。
//
// 计算全在 filterIndices 里（纯函数、可测），这里只负责把它返回的
// 「丢弃清单」打印出来并决定是否退出。
func pickIndices(spec string, upper int, multiple bool, noun string) []int {
	idx, err := resolveIndices(spec)
	if err != nil {
		fail("无效编号 %q: %v\n", spec, err)
	}
	if len(idx) == 0 {
		// 未指定：调用方各自决定（多数情况是"只搜不下载"后退出）。
		return nil
	}
	if !multiple && len(idx) > 1 {
		fail("%s 选择只支持单个编号（收到 %q，含 %d 个）。\n"+
			"  提示: %s 的 -index 多选暂未支持，可改用 -batch 批量文件逐条下载。\n", noun, spec, len(idx), noun)
	}
	kept, dropped := filterIndices(idx, upper, multiple)
	if len(dropped) > 0 {
		fmt.Printf("提示: 编号 ")
		for i, n := range dropped {
			if i > 0 {
				fmt.Print("、")
			}
			fmt.Printf("%d", n)
		}
		fmt.Printf(" 超出范围 1-%d，已跳过\n", upper)
	}
	if len(kept) == 0 {
		fail("\n没有可下载的编号（范围 1-%d，收到 %q）\n", upper, spec)
	}
	return kept
}

// filterIndices 按 upper 过滤序号，返回「留下的」与「丢掉的」两份。
//
// 越界处理按「单/多选」分流：
//
//   - 单选（multiple=false）语义是全有或全无：丢掉的非空就代表整批作废，
//     调用方收到 kept 为空即应退出 —— -index 8 而只有 4 条时这是明确的
//     用户错误，不能悄悄帮用户换一个编号。
//   - 多选（multiple=true）则是「尽量下”：丢掉的只是越界项，合法的照下。
//     搜索结果条数随时在变，昨天写下的 -index 1,3-5,8 今天可能只回来
//     6 条，此时用户要的是能下的几首，而不是整条命令失败。
//
// idx 已由 ParseIndexSpec 保证是升序、去重、全为正整数的。
func filterIndices(idx []int, upper int, multiple bool) (kept, dropped []int) {
	if !multiple {
		for _, n := range idx {
			if n < 1 || n > upper {
				return nil, idx // 整批作废，dropped 非空即信号
			}
		}
		return idx, nil
	}
	for _, n := range idx {
		if n < 1 || n > upper {
			dropped = append(dropped, n)
			continue
		}
		kept = append(kept, n)
	}
	return kept, dropped
}

// cliOptions 汇总那些需要「命令行覆盖配置文件」的开关。
type cliOptions struct {
	lyric         *bool
	lrcFile       *bool
	trackPrefix   *bool
	quality       *string
	albumDir      *bool
	albumInterval *int
	saveDir       *string
}

// applyConfigDefaults 用配置文件补齐未显式指定的命令行参数。
//
// 优先级：命令行 > 配置文件 > 内置默认值。
func applyConfigDefaults(cfg *client.Config, setFlags map[string]bool, o *cliOptions) {
	if !setFlags["lyric"] {
		*o.lyric = cfg.Default.Lyric
	}
	if !setFlags["lrc-file"] {
		*o.lrcFile = cfg.Default.LRCFile
	}
	if !setFlags["track-prefix"] {
		*o.trackPrefix = cfg.Default.TrackPrefix
	}
	if !setFlags["quality"] && cfg.Default.Quality != "" {
		*o.quality = cfg.Default.Quality
	}
	if !setFlags["album-dir"] {
		*o.albumDir = cfg.Default.AlbumDir
	}
	if !setFlags["album-interval"] && cfg.Default.AlbumInterval > 0 {
		*o.albumInterval = cfg.Default.AlbumInterval
	}
	if !setFlags["save-dir"] && cfg.Default.SaveDir != "" {
		*o.saveDir = cfg.Default.SaveDir
	}
}

// fileNameTemplate 返回文件名模板；需要音轨号前缀时做相应调整。
func fileNameTemplate(cfg *client.Config, trackPrefix bool) string {
	tpl := cfg.Default.FileNamePattern()
	if tpl == "" {
		tpl = "{artist} - {title} [{album}]"
	}
	return tpl
}

func newService(platform, baseURL string, isLite bool, cookie string, quality string) client.Service {
	opt := client.Option{
		BaseURL: baseURL,
		Cookie:  cookie,
		IsLite:  isLite,
	}
	switch platform {
	case "qq":
		// QQ 音乐走 music-lib：登录用 xui.ptlogin2.qq.com，取链接用带音质前缀的
		// vkey（music.vkey.GetVkey/UrlGetVkey），内置客户端只能拿 128k。
		return client.NewMusicLib("qq", cookie, quality)
	case "netease":
		// 网易云走 music-lib：interface.music.163.com + IP 伪装，登录与取链接都通；
		// 内置客户端只有 /song/media/outer/url（恒定 128k）。
		return client.NewMusicLib("netease", cookie, quality)
	case "kugou":
		return client.NewKugou(opt)
	case "kuwo":
		// 酷我：走 music-lib（mobi.kuwo.cn + IP 伪装，320k/FLAC 可用）。
		return client.NewMusicLib("kuwo", cookie, quality)
	case "migu":
		// 咪咕：music-lib 直接可用，免登录即可拿 128k/320k/FLAC。
		return client.NewMusicLib("migu", cookie, quality)
	case "soda":
		// 汽水：music-lib + 端点覆盖（search/all + seo_track），音频是 AAC/M4A。
		return client.NewMusicLib("soda", cookie, quality)
	default:
		return nil
	}
}

// runBatchDownload 是专辑 / 歌单 / 按类型搜索下载共用的批量下载核心。
// 三个入口（-a、-l、-t album|playlist）解析出自己的歌曲列表与目录名后，
// 都调这里完成：补元数据（歌词/链接/封面）→ 队列节流下载 → 打印结果。
//
// dirName 非空且 albumDir 为真时，会把 <saveDir>/<dirName>/ 作为目标目录；
// 否则直接用 saveDir。tpl 是文件名模板。
//
// concurrency 是 -concurrency 的值：>1 走并发队列，<=1 保持原来的顺序节流。
// quality 是用户请求的音质（降级失败的起点）；noFallback 为真时不做降级。
func runBatchDownload(cfg *client.Config, svc client.Service, kg *client.Kugou, ml *client.MusicLib,
	songs []client.Song, dirName string, saveDir string, albumDir bool, withLyric bool,
	lrcFile bool, trackPrefix bool, albumInterval int, tpl string, concurrency int,
	quality string, noFallback bool) {
	// 目录：默认 <保存目录>/<dirName>/
	targetDir := saveDir
	if targetDir == "" {
		targetDir = cfg.Default.SaveDir
	}
	if albumDir && dirName != "" {
		targetDir = filepath.Join(targetDir, dirName)
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		fail("创建目录失败: %v\n", err)
	}
	fmt.Printf("保存目录: %s\n", targetDir)

	if tpl == "" {
		tpl = "{artist} - {title}"
	}

	// 逐首准备元数据（歌词、链接），再交给队列下载
	if concurrency < 1 {
		concurrency = 1
	}
	dl := downloader.New(client.DefaultTimeout, concurrency, tpl)
	dl.SetTrackPrefix(trackPrefix)
	ad := downloader.NewAlbumDownloader(dl, time.Duration(albumInterval)*time.Second)

	for i := range songs {
		s := &songs[i]
		if withLyric {
			lr, lerr := fetchLyricFor(kg, ml, s)
			if lerr == nil && lr != nil {
				s.Lyrics = lr.Lyrics
				s.Translation = lr.Translation
				s.KRC = lr.KRC
				s.SaveLRCFile = lrcFile
				if lr.Translation != "" {
					fmt.Printf("  歌词+翻译: %s\n", s.Title)
				} else {
					fmt.Printf("  歌词: %s\n", s.Title)
				}
			} else {
				fmt.Printf("  ⚠️ 歌词获取失败 %s: %v\n", s.Title, lerr)
			}
		}
		// 下载链接（音质降级：取链失败时沿阶梯换下一档）
		u, _, err := songURLWithFallback(svc, s.ID, noFallback, quality)
		if err != nil {
			fmt.Printf("  ⚠️ 取链接失败 %s: %v\n", s.Title, err)
			continue
		}
		s.URL = u
		if info, err := svc.GetSongInfo(s.ID); err == nil && info.CoverURL != "" {
			s.CoverURL = info.CoverURL
		}
	}

	fmt.Println()
	var okCount int
	var failList []error
	var dlErr error
	if concurrency > 1 {
		okCount, failList, dlErr = ad.DownloadAlbumConcurrent(songs, targetDir, concurrency)
	} else {
		okCount, failList, dlErr = ad.DownloadAlbum(songs, targetDir)
	}
	if dlErr != nil {
		fail("下载出错: %v\n", dlErr)
	}
	fmt.Printf("\n完成: %d/%d 首成功", okCount, len(songs))
	if len(failList) > 0 {
		fmt.Printf("，%d 首失败", len(failList))
	}
	fmt.Println()
}

// fetchLyricFor 按平台取歌词。
// 酷狗走内置客户端（hash 精确匹配 + 关键词回退，支持翻译与逐字 KRC）；
// music-lib 平台（酷我/网易云/QQ）走其内置歌词接口。
// fetchLyricFor 取歌词：先试本平台，失败再跨平台回退（multi-source）。
//
// 本平台路径保持不变（Kugou 用 hash 精确匹配后关键词，MusicLib 用 GetLyrics），
// 多源回退只在它彻底失败时介入 —— 避免每首歌都为「本来就有歌词」的曲目
// 多付 5 个平台的请求。
func fetchLyricFor(kg *client.Kugou, ml *client.MusicLib, s *client.Song) (*client.LyricResult, error) {
	if kg != nil {
		lr, err := kg.FetchLyricByHash(s.ID)
		if err != nil {
			lr, err = kg.FetchLyric(s.Title, s.Artist)
		}
		if err == nil {
			return lr, nil
		}
	}
	if ml != nil {
		if text, err := ml.GetLyrics(s); err == nil && strings.TrimSpace(text) != "" {
			return &client.LyricResult{Lyrics: text, Source: ml.Name()}, nil
		}
	}
	if kg == nil && ml == nil {
		return nil, fmt.Errorf("无可用的歌词客户端")
	}
	// 本平台没拿到：跨平台回退（order 里带本平台优先，避免重复请求它）。
	order := lyricOrderFor(kg, ml, s)
	return client.FetchLyricMultiSource(s, order)
}

// lyricOrderFor 排出多源回退的平台顺序：当前平台排第一，其余按默认顺序。
//
// 本平台的取链路径已经在 fetchLyricFor 里试过且失败了，这里把它排第一
// 只是为了让错误信息里「第一个失败的平台」与用户所选一致；真正起作用的是
// 后面的顺序（酷狗歌词库最全，之后是网易云/QQ/酷我/咪咕/汽水）。
//
// 传空切片而非 nil：让 client 侧走它自己的默认顺序，这里就不重复一份列表。
func lyricOrderFor(kg *client.Kugou, ml *client.MusicLib, s *client.Song) []string {
	current := ""
	switch {
	case kg != nil:
		current = "kugou"
	case ml != nil:
		current = ml.Name()
	}
	if current == "" {
		return nil
	}
	return []string{current}
}

// ---------------------------------------------------------------------------
// 新增功能：并发下载 / 批量任务 / 下载历史 / 增量同步
// ---------------------------------------------------------------------------

// mustParseProxy 解析代理地址；失败时调用 fail 退出（调用前已校验过一次）。
func mustParseProxy(raw string) *url.URL {
	u, err := client.ParseProxyURL(raw)
	if err != nil || u == nil {
		fail("无效代理地址 %q: %v\n", raw, err)
	}
	return u
}

// applyProxyToClients 把代理显式挂到本进程 new 出来的 http.Client 上。
// SetProcessProxy 已经设好进程级环境变量（music-lib 内部请求走它），
// 这里只补我们自己 new 的那几个客户端。
func applyProxyToClients(proxyURL string, clients ...interface{}) {
	if proxyURL == "" {
		return
	}
	_ = mustParseProxy(proxyURL) // 校验一次；各客户端自己解析
	for _, c := range clients {
		switch v := c.(type) {
		case *client.Kugou:
			v.SetProxy(proxyURL)
		case *client.Netease:
			v.SetProxy(proxyURL)
		case *client.QQMusic:
			v.SetProxy(proxyURL)
		case *client.MVClient:
			v.SetProxy(proxyURL)
		}
	}
}

// batchOptions 汇总批量模式要用到的参数（避免 11 个参数的长签名）。
type batchOptions struct {
	concurrency int
	proxyURL    string
	useSync     bool
	syncFile    string
	historyFile string
	noFallback  bool
	withLyric   bool
	lrcFile     bool
	trackPrefix bool
	albumDir    bool
	interval    int
}

// runBatchMode 读取批量任务文件，逐条执行「搜索并下载」。
//
// 每行格式：平台<分隔符>关键词[<分隔符>音质]，分隔符支持 |、\t、空格。
// 例：
//
//	qq\t周杰伦\tflac
//	netease | 稻香
//	kugou 夜曲 320
func runBatchMode(batchPath string, cfg *client.Config, opts batchOptions) {
	tasks, err := batchfile.Parse(batchPath)
	if err != nil {
		fail("解析批量任务文件 %s 失败: %v\n", batchPath, err)
	}
	if len(tasks) == 0 {
		fail("批量任务文件 %s 里没有有效任务\n", batchPath)
	}

	saveDir := cfg.Default.SaveDir
	tpl := fileNameTemplate(cfg, opts.trackPrefix)

	// 下载历史：整个批量过程共用一份
	var hist *history.History
	if opts.historyFile != "" {
		h, herr := history.Load(opts.historyFile)
		if herr != nil {
			fmt.Printf("警告: %v\n", herr)
		}
		hist = h
		if hist != nil {
			fmt.Printf("下载历史: %s（已记录 %d 首）\n", opts.historyFile, hist.Len())
		}
	}
	defer func() {
		if hist != nil {
			if serr := hist.Save(); serr != nil {
				fmt.Printf("警告: 保存下载历史失败: %v\n", serr)
			}
		}
	}()

	// 增量同步状态：整个批量过程共用一份
	var st *syncstate.State
	if opts.useSync {
		s, serr := syncstate.Load(opts.syncFile)
		if serr != nil {
			fmt.Printf("警告: %v\n", serr)
		}
		st = s
	}

	fmt.Printf("批量任务: 共 %d 条，来自 %s\n\n", len(tasks), batchPath)

	for i, t := range tasks {
		fmt.Printf("=== [%d/%d] %s ===\n", i+1, len(tasks), t.String())

		// 平台配置：命令行未指定平台时用任务文件里写的
		platform := t.Platform
		baseURL, cookie, isLite, ok := cfg.PlatformOption(platform)
		if !ok || baseURL == "" {
			switch platform {
			case "qq":
				baseURL = "https://c.y.qq.com"
			case "netease":
				baseURL = "http://music.163.com"
			case "kugou":
				baseURL = "https://gateway.kugou.com"
			}
		}
		quality := t.Quality
		if quality == "" {
			quality = cfg.Default.Quality
		}

		svc := newService(platform, baseURL, isLite, cookie, quality)
		if svc == nil {
			fmt.Printf("任务失败: 不支持的平台 %s\n\n", platform)
			continue
		}
		// music-lib 客户端拿不到进程级变量，显式挂代理要靠它自己的
		// 进程级环境变量（SetProcessProxy 已设）；这里对酷狗走 SetProxy。
		if kg, isKugou := svc.(*client.Kugou); isKugou {
			applyProxyToClients(opts.proxyURL, kg)
		}

		songs, err := svc.Search(t.Keyword)
		if err != nil {
			fmt.Printf("任务失败: 搜索 %q 出错: %v\n\n", t.Keyword, err)
			continue
		}
		if len(songs) == 0 {
			fmt.Printf("任务失败: 未找到 %q 相关歌曲\n\n", t.Keyword)
			continue
		}
		// 一行一个任务 = 一首歌：默认只取第一个匹配。#序号 指定第几首
		//（从 1 起），越界时退回第一首并提示。
		if t.Index > 1 && t.Index <= len(songs) {
			songs = []client.Song{songs[t.Index-1]}
		} else {
			if t.Index > len(songs) {
				fmt.Printf("警告: 第 %d 行序号 #%d 超出搜索结果（共 %d 首），改用第 1 首\n", t.Line, t.Index, len(songs))
			}
			songs = songs[:1]
		}

		// 下载历史去重
		if hist != nil {
			fresh := history.FilterNew(hist, songs,
				func(s client.Song) string { return s.Platform },
				func(s client.Song) string { return s.ID })
			if skipped := len(songs) - len(fresh); skipped > 0 {
				fmt.Printf("下载历史命中: 跳过 %d 首已下载\n", skipped)
			}
			songs = fresh
		}
		// 增量同步（用关键词当歌单标识）
		if st != nil {
			fresh := syncstate.NewSongs(st, songs, platform, t.Keyword,
				func(s client.Song) string { return s.Platform },
				func(s client.Song) string { return s.ID })
			if skipped := len(songs) - len(fresh); skipped > 0 {
				fmt.Printf("增量同步命中: 跳过 %d 首已见过的曲目\n", skipped)
			}
			songs = fresh
		}
		if len(songs) == 0 {
			fmt.Println("没有需要下载的新曲目")
			fmt.Println()
			continue
		}

		// 下载（dirName 用关键词，把每个任务分到自己的子目录）
		runBatchDownloadWithHistory(cfg, svc, nil, nil, songs, t.Keyword, saveDir, opts, tpl, quality, hist, st)
		fmt.Println()
	}
}

// runBatchDownloadWithHistory 是 runBatchDownload 的增强版：
// 支持并发下载、下载历史去重与增量同步标记。
func runBatchDownloadWithHistory(cfg *client.Config, svc client.Service,
	kg *client.Kugou, ml *client.MusicLib,
	songs []client.Song, dirName string, saveDir string, opts batchOptions, tpl string,
	quality string, hist *history.History, st *syncstate.State) {

	if len(songs) == 0 {
		return
	}
	targetDir := saveDir
	if targetDir == "" {
		targetDir = cfg.Default.SaveDir
	}
	if opts.albumDir && dirName != "" {
		targetDir = filepath.Join(targetDir, dirName)
	}
	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		fail("创建目录失败: %v\n", err)
	}
	fmt.Printf("保存目录: %s\n", targetDir)

	if tpl == "" {
		tpl = "{artist} - {title}"
	}

	// 逐首准备元数据（歌词、链接）
	dl := downloader.New(client.DefaultTimeout, opts.concurrency, tpl)
	dl.SetTrackPrefix(opts.trackPrefix)
	ad := downloader.NewAlbumDownloader(dl, time.Duration(opts.interval)*time.Second)

	for i := range songs {
		s := &songs[i]
		if opts.withLyric {
			lr, lerr := fetchLyricFor(kg, ml, s)
			if lerr == nil && lr != nil {
				s.Lyrics = lr.Lyrics
				s.Translation = lr.Translation
				s.KRC = lr.KRC
				s.SaveLRCFile = opts.lrcFile
			} else {
				fmt.Printf("  ⚠️ 歌词获取失败 %s: %v\n", s.Title, lerr)
			}
		}
		u, _, err := songURLWithFallback(svc, s.ID, opts.noFallback, quality)
		if err != nil {
			fmt.Printf("  ⚠️ 取链接失败 %s: %v\n", s.Title, err)
			continue
		}
		s.URL = u
		if info, ierr := svc.GetSongInfo(s.ID); ierr == nil && info.CoverURL != "" {
			s.CoverURL = info.CoverURL
		}
	}

	fmt.Println()
	// concurrency > 1 时走并发队列，否则保持原来的顺序节流下载。
	var okCount int
	var failList []error
	if opts.concurrency > 1 {
		okCount, failList, _ = ad.DownloadAlbumConcurrent(songs, targetDir, opts.concurrency)
	} else {
		okCount, failList, _ = ad.DownloadAlbum(songs, targetDir)
	}
	for _, s := range songs {
		if hist != nil {
			hist.Add(s.Platform, s.ID, s.Title, s.Artist, s.Album, "")
		}
		if st != nil {
			st.Mark(s.Platform, collectionKey(svc.Name(), dirName), s.ID)
		}
	}
	fmt.Printf("\n完成: %d/%d 首成功", okCount, len(songs))
	if len(failList) > 0 {
		fmt.Printf("，%d 首失败", len(failList))
	}
	fmt.Println()
}

// songURLWithFallback 取下载链接，失败时按音质降级阶梯逐级重试。
//
// 为什么不让调用方自己循环：阶梯依赖 MusicLib 的实例状态（SetQuality 会改
// 后续 GetSongURL 的行为），而 svc 可能是 Kugou/Netease 等非 MusicLib 实现，
// 把它们统一包在这里，调用方只多传一个 noFallback 开关。
//
// fallbackFrom 仅用于日志（例如 "flac"）。返回空字符串表示底层不支持降级，
// 调用方应回退到原始错误。
func songURLWithFallback(svc client.Service, songID string, noFallback bool, fallbackFrom string) (string, string, error) {
	url, err := svc.GetSongURL(songID)
	if err == nil {
		return url, fallbackFrom, nil
	}
	m, ok := svc.(*client.MusicLib)
	if !ok || noFallback {
		return "", fallbackFrom, err
	}
	ladder := m.QualityLadder(fallbackFrom)
	from := fallbackFrom
	for _, step := range ladder[1:] {
		if step.Name == from {
			continue
		}
		m.JumpToQuality(step.Name)
		if u, e := svc.GetSongURL(songID); e == nil {
			fmt.Printf("  ⚠️  %s\n", client.FormatQualityFallbackLine(from, step, err))
			return u, step.Name, nil
		}
		from = step.Name
	}
	return "", fallbackFrom, err
}

// collectionKey 拼出增量同步的歌单/集合标识（平台名 + 目录名）。
func collectionKey(platform, dirName string) string {
	if dirName == "" {
		return platform + "|default"
	}
	return platform + "|" + dirName
}
