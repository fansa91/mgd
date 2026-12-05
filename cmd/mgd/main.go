package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"mgd/internal/client"
	"mgd/internal/downloader"
)

// 版本信息（通过 -ldflags 注入）
var (
	version   = "dev"
	buildTime = "unknown"
	gitCommit = "unknown"
)

func main() {
	// 长名 / 简写。别名用同一个 flag.Value 注册，写哪个都改同一个变量。
	fs := &flagSet{fs: flag.CommandLine, set: make(map[string]bool)}

	var versionFlag bool
	fs.BoolVar(&versionFlag, false, "显示版本信息", "version", "ver", "V")

	var configPath, platform, keyword, saveDir, cookie, mobile, code string
	var qrFile, quality, albumID, playlistID, searchType, mvID, mvKeyword, mvSaveDir string
	var index, qrWait, albumInterval int
	var isLite, login, qrLogin, withLyric, lrcFile, albumDir, trackPrefix, allMeta, flatAlbum bool

	fs.StringVar(&configPath, "config.json", "配置文件路径", "config", "c")
	fs.StringVar(&platform, "", "平台：qq|netease|kugou|kuwo|migu|soda", "platform", "p")
	fs.StringVar(&keyword, "", "搜索关键词", "keyword", "k", "kw")
	fs.IntVar(&index, 0, "要下载的歌曲编号（从1开始，0表示使用配置文件默认值）", "index", "i", "n")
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
	fs.BoolVar(&withLyric, false, "下载歌词并写入标签（含翻译）", "lyric", "ly", "word")
	fs.BoolVar(&lrcFile, true, "同时保存 .lrc 边车歌词文件（逐字格式，关闭则只写进标签）", "lrc-file", "lrc", "lf")
	fs.IntVar(&albumInterval, 2, "专辑下载间隔秒数（队列节流，防限流）", "album-interval", "ai", "gap")
	fs.BoolVar(&albumDir, true, "专辑下载到独立子目录（-flat 可关闭）", "album-dir", "adir")
	fs.BoolVar(&flatAlbum, false, "专辑歌曲直接放在保存目录，不建专辑子目录", "flat", "noflat")
	fs.BoolVar(&trackPrefix, true, "文件名加音轨号前缀（01 - 歌名）", "track-prefix", "tp", "no", "trk")
	// -meta 是一站式开关：一次性打开歌词 + .lrc 边车 + 音轨号前缀。
	fs.BoolVar(&allMeta, false, "一键开启：歌词 + .lrc 边车文件 + 音轨号前缀", "meta", "all-meta", "M")

	flag.Usage = fs.Usage
	flag.Parse()

	if versionFlag {
		fmt.Printf("mgd version %s\n", version)
		fmt.Printf("  build time: %s\n", buildTime)
		fmt.Printf("  git commit: %s\n", gitCommit)
		os.Exit(0)
	}

	// 记录哪些命令行参数被显式指定 —— 未指定的用配置文件里的值。
	setFlags := fs.set

	// 加载配置文件
	cfg, err := client.LoadConfig(configPath)
	if err != nil {
		fmt.Printf("加载配置文件失败: %v\n", err)
		os.Exit(1)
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

	// 确定平台
	if platform == "" {
		// 登录模式只支持酷狗 —— 没指定平台就默认酷狗。
		if login || qrLogin {
			platform = "kugou"
		} else if len(cfg.Platforms) == 1 {
			for name := range cfg.Platforms {
				platform = name
			}
		} else {
			fmt.Println("请指定平台：-platform <qq|netease|kugou>（简写 -p）")
			os.Exit(1)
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
					fmt.Printf("创建二维码文件失败: %v\n", err)
					os.Exit(1)
				}
				defer f.Close()
				qrOut = f
			}
			newCookie, err := kg.LoginWithQRCodeOpts(qrOut, time.Duration(qrWait)*time.Second, qrOut == nil)
			if err != nil {
				fmt.Printf("二维码登录失败: %v\n", err)
				os.Exit(1)
			}
			cfg.SetPlatform(platform, baseURL, newCookie, isLite)
			dev := kg.DeviceState()
			cfg.SetDevice(platform, &dev)
			if err := client.SaveConfig(configPath, cfg); err != nil {
				fmt.Printf("保存配置失败: %v\n", err)
				os.Exit(1)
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
					fmt.Printf("创建二维码文件失败: %v\n", err)
					os.Exit(1)
				}
				defer f.Close()
				qrOut = f
			}
			newCookie, err := ml.LoginWithQRCode(qrOut, time.Duration(qrWait)*time.Second, qrOut == nil)
			if err != nil {
				fmt.Printf("二维码登录失败: %v\n", err)
				os.Exit(1)
			}
			cfg.SetPlatform(platform, baseURL, newCookie, isLite)
			if err := client.SaveConfig(configPath, cfg); err != nil {
				fmt.Printf("保存配置失败: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("QQ 音乐登录成功！Cookie 已保存到 %s\n", configPath)
			return

		case "netease":
			// 网易云走 music-lib：接口域名是 interface.music.163.com（不是 music.163.com），
			// 并且会伪装国内 IP，绕开云服务器 IP 的 8821 风控。
			ne := client.NewMusicLib("netease", cookie, "")
			var qrOut io.Writer
			if qrFile != "" {
				f, err := os.Create(qrFile)
				if err != nil {
					fmt.Printf("创建二维码文件失败: %v\n", err)
					os.Exit(1)
				}
				defer f.Close()
				qrOut = f
			}
			newCookie, err := ne.LoginWithQRCode(qrOut, time.Duration(qrWait)*time.Second, qrOut == nil)
			if err != nil {
				fmt.Printf("二维码登录失败: %v\n", err)
				os.Exit(1)
			}
			cfg.SetPlatform(platform, baseURL, newCookie, isLite)
			if err := client.SaveConfig(configPath, cfg); err != nil {
				fmt.Printf("保存配置失败: %v\n", err)
				os.Exit(1)
			}
			fmt.Printf("网易云登录成功！Cookie 已保存到 %s\n", configPath)
			return

		default:
			fmt.Printf("平台 %s 暂不支持二维码登录（支持: kugou|qq|netease）\n", platform)
			os.Exit(1)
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
					fmt.Printf("发送验证码失败: %v\n", err)
					os.Exit(1)
				}
				fmt.Println("验证码已发送，请查收短信。")
				dev := kg.DeviceState()
				cfg.SetDevice(platform, &dev)
				// 同时把 isLite=true 写进配置：登录成功后（或者下一步 -code）
				// 都会沿用概念版，不必再手动加 -lite。
				cfg.SetPlatform(platform, baseURL, cookie, isLite)
				if err = client.SaveConfig(configPath, cfg); err != nil {
					fmt.Printf("保存设备信息失败: %v\n", err)
					os.Exit(1)
				}
				fmt.Printf("设备信息已保存到 %s，请用 -code <验证码> 完成登录\n", configPath)
				return
			default:
				// 交互模式
				newCookie, err = kg.LoginKugou()
			}
			if err != nil {
				fmt.Printf("登录失败: %v\n", err)
				os.Exit(1)
			}
			cfg.SetPlatform(platform, baseURL, newCookie, isLite)
			dev := kg.DeviceState()
			cfg.SetDevice(platform, &dev)
			if err := client.SaveConfig(configPath, cfg); err != nil {
				fmt.Printf("保存配置失败: %v\n", err)
				os.Exit(1)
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
					fmt.Printf("检查手机号失败: %v\n", err)
					os.Exit(1)
				} else if !ok {
					fmt.Printf("网易云: 手机号 %s 未注册\n", mobile)
					os.Exit(1)
				}
				sess, err := ne.SendSms(mobile, ne.Cookie())
				if err != nil {
					fmt.Printf("发送验证码失败: %v\n", err)
					os.Exit(1)
				}
				newCookie, err := ne.LoginWithSms(mobile, code, sess)
				if err != nil {
					fmt.Printf("登录失败: %v\n", err)
					os.Exit(1)
				}
				cfg.SetPlatform(platform, baseURL, newCookie, isLite)
				if err := client.SaveConfig(configPath, cfg); err != nil {
					fmt.Printf("保存配置失败: %v\n", err)
					os.Exit(1)
				}
				fmt.Printf("网易云登录成功！Cookie 已保存到 %s\n", configPath)
				return
			case mobile != "":
				// 只发短信，稍后用 -code 完成登录。
				if ok, err := ne.CheckPhone(mobile); err != nil {
					fmt.Printf("检查手机号失败: %v\n", err)
					os.Exit(1)
				} else if !ok {
					fmt.Printf("网易云: 手机号 %s 未注册\n", mobile)
					os.Exit(1)
				}
				if err := ne.SendSmsCodeOnly(mobile); err != nil {
					fmt.Printf("发送验证码失败: %v\n", err)
					os.Exit(1)
				}
				fmt.Println("网易云验证码已发送，请查收短信。")
				cfg.SetPlatform(platform, baseURL, ne.Cookie(), isLite)
				if err := client.SaveConfig(configPath, cfg); err != nil {
					fmt.Printf("保存会话失败: %v\n", err)
					os.Exit(1)
				}
				fmt.Printf("请用 -code <验证码> 完成登录\n")
				return
			default:
				fmt.Println("网易云短信登录需要 -mobile <手机号>（发码）或 -mobile + -code（完成登录）")
				os.Exit(1)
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
					fmt.Printf("QQ 登录失败: %v\n", err)
					os.Exit(1)
				}
				cfg.SetPlatform(platform, baseURL, newCookie, isLite)
				if err := client.SaveConfig(configPath, cfg); err != nil {
					fmt.Printf("保存配置失败: %v\n", err)
					os.Exit(1)
				}
				fmt.Printf("QQ 音乐登录成功！Cookie 已保存到 %s\n", configPath)
				return
			case mobile != "":
				// 只发一次验证码。
				if err := qq.SendAuthCode(mobile); err != nil {
					fmt.Printf("QQ 发送验证码失败: %v\n", err)
					os.Exit(1)
				}
				fmt.Println("QQ 音乐验证码已发送，请查收短信（本步只发一次）。")
				fmt.Printf("收到后用 -login -p qq -m %s -code <验证码> 完成登录\n", mobile)
				return
			default:
				fmt.Println("QQ 音乐登录需要 -mobile <手机号>（发码）或 -mobile + -code（完成登录）")
				os.Exit(1)
			}

		default:
			fmt.Printf("平台 %s 暂不支持验证码登录（支持: kugou|netease|qq）\n", platform)
			os.Exit(1)
		}
	}

	svc := newService(platform, baseURL, isLite, cookie, quality)
	if svc == nil {
		fmt.Println("不支持的平台")
		os.Exit(1)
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
			fmt.Println("该平台暂不支持专辑下载")
			os.Exit(1)
		}

		if err != nil {
			fmt.Printf("获取专辑歌曲列表失败: %v\n", err)
			os.Exit(1)
		}
		if len(albumSongs) == 0 {
			fmt.Println("专辑没有歌曲")
			os.Exit(1)
		}
		fmt.Printf("共 %d 首歌曲\n\n", len(albumSongs))

		// 准备歌曲对象
		songs := make([]client.Song, 0, len(albumSongs))
		for _, as := range albumSongs {
			// music-lib 的专辑歌曲已带完整元数据，直接复用。
			as.Platform = platformName
			songs = append(songs, as)
		}
		trackTotal := len(songs)
		for i := range songs {
			songs[i].TrackTotal = trackTotal
		}

		// 目录：默认 <保存目录>/<专辑名>/
		targetDir := saveDir
		if targetDir == "" {
			targetDir = cfg.Default.SaveDir
		}
		if albumDir {
			dirName := downloader.AlbumDirName(songs[0].Album, songs[0].Artist)
			if dirName == "" {
				dirName = albumID
			}
			targetDir = filepath.Join(targetDir, dirName)
		}
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			fmt.Printf("创建目录失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("保存目录: %s\n", targetDir)

		// 专辑内单曲的文件名模板（默认 "{artist} - {title}"）
		albumTpl := cfg.Default.AlbumFileNamePattern()
		if albumTpl == "" {
			albumTpl = "{artist} - {title}"
		}

		// 逐首准备元数据（歌词、链接），再交给队列下载
		dl := downloader.New(client.DefaultTimeout, 1, albumTpl)
		dl.SetTrackPrefix(trackPrefix)
		ad := downloader.NewAlbumDownloader(dl, time.Duration(albumInterval)*time.Second)

		for i := range songs {
			s := &songs[i]
			// 歌词：先按 hash 精确匹配，再退回关键词搜索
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
			// 下载链接
			u, err := svc.GetSongURL(s.ID)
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
		okCount, failList, dlErr := ad.DownloadAlbum(songs, targetDir)
		if dlErr != nil {
			fmt.Printf("专辑下载出错: %v\n", dlErr)
			os.Exit(1)
		}
		fmt.Printf("\n完成: %d/%d 首成功", okCount, trackTotal)
		if len(failList) > 0 {
			fmt.Printf("，%d 首失败", len(failList))
		}
		fmt.Println()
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
			fmt.Println("该平台暂不支持歌单下载")
			os.Exit(1)
		}

		if err != nil {
			fmt.Printf("获取歌单歌曲列表失败: %v\n", err)
			os.Exit(1)
		}
		if len(plSongs) == 0 {
			fmt.Println("歌单没有歌曲")
			os.Exit(1)
		}
		fmt.Printf("共 %d 首歌曲\n\n", len(plSongs))

		songs := make([]client.Song, 0, len(plSongs))
		for _, as := range plSongs {
			as.Platform = platformName
			songs = append(songs, as)
		}
		trackTotal := len(songs)
		for i := range songs {
			songs[i].TrackTotal = trackTotal
		}

		targetDir := saveDir
		if targetDir == "" {
			targetDir = cfg.Default.SaveDir
		}
		if albumDir {
			dirName := downloader.AlbumDirName(playlistID, "")
			if dirName == "" {
				dirName = playlistID
			}
			targetDir = filepath.Join(targetDir, dirName)
		}
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			fmt.Printf("创建目录失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("保存目录: %s\n", targetDir)

		albumTpl := cfg.Default.AlbumFileNamePattern()
		if albumTpl == "" {
			albumTpl = "{artist} - {title}"
		}

		dl := downloader.New(client.DefaultTimeout, 1, albumTpl)
		dl.SetTrackPrefix(trackPrefix)
		ad := downloader.NewAlbumDownloader(dl, time.Duration(albumInterval)*time.Second)

		for i := range songs {
			s := &songs[i]
			if withLyric {
				if ml, ok := svc.(*client.MusicLib); ok {
					lr, lerr := fetchLyricFor(nil, ml, s)
					if lerr == nil && lr != nil {
						s.Lyrics = lr.Lyrics
						s.Translation = lr.Translation
						s.KRC = lr.KRC
						s.SaveLRCFile = lrcFile
					}
				}
			}
			u, err := svc.GetSongURL(s.ID)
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
		okCount, failList, dlErr := ad.DownloadAlbum(songs, targetDir)
		if dlErr != nil {
			fmt.Printf("歌单下载出错: %v\n", dlErr)
			os.Exit(1)
		}
		fmt.Printf("\n完成: %d/%d 首成功", okCount, trackTotal)
		if len(failList) > 0 {
			fmt.Printf("，%d 首失败", len(failList))
		}
		fmt.Println()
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
				fmt.Printf("MV 搜索失败: %v\n", err)
				os.Exit(1)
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
			selIdx := index
			if selIdx == 0 {
				selIdx = cfg.Default.Index
			}
			if selIdx < 1 || selIdx > len(mvs) {
				fmt.Printf("\n无效编号 %d，范围 1-%d\n", selIdx, len(mvs))
				os.Exit(1)
			}
			mvID = mvs[selIdx-1].ID
		}

		// 获取 MV 链接
		fmt.Printf("正在获取 MV %s 的播放地址 ...\n", mvID)
		mv, err := mvClient.GetMVURL(mvID)
		if err != nil {
			fmt.Printf("获取 MV 链接失败: %v\n", err)
			os.Exit(1)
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
			fmt.Printf("创建目录失败: %v\n", err)
			os.Exit(1)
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

		resp, err := http.Get(mv.URL)
		if err != nil {
			fmt.Printf("下载 MV 失败: %v\n", err)
			os.Exit(1)
		}
		defer resp.Body.Close()
		out, err := os.Create(outPath)
		if err != nil {
			fmt.Printf("创建文件失败: %v\n", err)
			os.Exit(1)
		}
		defer out.Close()
		written, err := io.Copy(out, resp.Body)
		if err != nil {
			fmt.Printf("下载 MV 失败: %v\n", err)
			os.Exit(1)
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

	// 获取文件名模板
	fileName := cfg.Default.FileNamePattern()
	if fileName == "" {
		fileName = "{artist} - {title}"
	}

	// 搜索专辑 / 歌单（-type album / -type playlist）
	if searchType == "album" || searchType == "playlist" {
		var m *client.MusicLib
		var ok bool
		if m, ok = svc.(*client.MusicLib); !ok {
			fmt.Println("专辑/歌单搜索仅支持 music-lib 平台（kugou/kuwo/migu/soda/netease/qq）")
			os.Exit(1)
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
				fmt.Printf("专辑搜索失败: %v\n", err)
				os.Exit(1)
			}
			for _, a := range als {
				pls = append(pls, struct{ ID, Name string }{a.ID, a.Name})
			}
		} else {
			fmt.Printf("正在 %s 搜索歌单: %s ...\n", platform, keyword)
			pls2, err := m.SearchPlaylist(keyword)
			if err != nil {
				fmt.Printf("歌单搜索失败: %v\n", err)
				os.Exit(1)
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

		selIdx := index
		if selIdx == 0 {
			selIdx = cfg.Default.Index
		}
		if selIdx < 1 || selIdx > len(pls) {
			fmt.Printf("\n无效编号 %d，范围 1-%d\n", selIdx, len(pls))
			os.Exit(1)
		}
		sel := pls[selIdx-1]

		// 直接下载选中的专辑/歌单
		if searchType == "album" {
			albumID = sel.ID
		} else {
			playlistID = sel.ID
		}
		// 跳转到专辑/歌单下载流程（通过重新执行逻辑）
		fmt.Printf("\n正在获取 %s [%s] 的歌曲列表 ...\n", sel.Name, sel.ID)
		var songs []client.Song
		var err error
		if searchType == "album" {
			songs, err = m.AlbumSongs(sel.ID)
		} else {
			songs, err = m.PlaylistSongs(sel.ID)
		}
		if err != nil {
			fmt.Printf("获取歌曲列表失败: %v\n", err)
			os.Exit(1)
		}
		if len(songs) == 0 {
			fmt.Println("没有歌曲")
			os.Exit(0)
		}
		fmt.Printf("共 %d 首歌曲\n\n", len(songs))

		targetDir := saveDir
		if targetDir == "" {
			targetDir = cfg.Default.SaveDir
		}
		if albumDir {
			dirName := downloader.AlbumDirName(sel.Name, "")
			if dirName == "" {
				dirName = sel.ID
			}
			targetDir = filepath.Join(targetDir, dirName)
		}
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			fmt.Printf("创建目录失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("保存目录: %s\n", targetDir)

		for i := range songs {
			s := &songs[i]
			s.Platform = m.Name()
			s.TrackTotal = len(songs)
			u, err := svc.GetSongURL(s.ID)
			if err != nil {
				fmt.Printf("  ⚠️ 取链接失败 %s: %v\n", s.Title, err)
				continue
			}
			s.URL = u
			if info, err := svc.GetSongInfo(s.ID); err == nil && info.CoverURL != "" {
				s.CoverURL = info.CoverURL
			}
		}

		dl := downloader.New(client.DefaultTimeout, 1, fileName)
		dl.SetTrackPrefix(trackPrefix)
		ad := downloader.NewAlbumDownloader(dl, time.Duration(albumInterval)*time.Second)
		fmt.Println()
		okCount, failList, dlErr := ad.DownloadAlbum(songs, targetDir)
		if dlErr != nil {
			fmt.Printf("下载出错: %v\n", dlErr)
			os.Exit(1)
		}
		fmt.Printf("\n完成: %d/%d 首成功", okCount, len(songs))
		if len(failList) > 0 {
			fmt.Printf("，%d 首失败", len(failList))
		}
		fmt.Println()
		return
	}

	fmt.Printf("正在 %s 搜索: %s ...\n", platform, keyword)
	songs, err := svc.Search(keyword)
	if err != nil {
		fmt.Printf("搜索失败: %v\n", err)
		os.Exit(1)
	}
	if len(songs) == 0 {
		fmt.Println("未找到歌曲")
		os.Exit(0)
	}

	fmt.Println("\n搜索结果:")
	for i, s := range songs {
		fmt.Printf("  %d) %s - %s (专辑: %s, 时长: %ds)\n", i+1, s.Artist, s.Title, s.Album, s.Duration)
	}

	// 确定下载索引
	selIdx := index
	if selIdx == 0 {
		selIdx = cfg.Default.Index
	}
	if selIdx < 1 || selIdx > len(songs) {
		fmt.Printf("\n无效编号 %d，范围 1-%d\n", selIdx, len(songs))
		os.Exit(1)
	}
	song := songs[selIdx-1]

	fmt.Printf("正在获取下载链接: %s - %s ...\n", song.Artist, song.Title)
	url, err := svc.GetSongURL(song.ID)
	if err != nil {
		fmt.Printf("获取下载链接失败: %v\n", err)
		os.Exit(1)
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
	if info, err := svc.GetSongInfo(song.ID); err == nil {
		if info.CoverURL != "" {
			song.CoverURL = info.CoverURL
		}
		if info.CoverData != nil {
			song.CoverData = info.CoverData
			song.CoverMime = info.CoverMime
		}
	}

	// 确定保存目录
	targetDir := saveDir
	if targetDir == "" {
		targetDir = cfg.Default.SaveDir
	}

	if err := os.MkdirAll(targetDir, 0o755); err != nil {
		fmt.Printf("创建目录失败: %v\n", err)
		os.Exit(1)
	}

	dl := downloader.New(client.DefaultTimeout, 3, fileName)
	path, err := dl.Download(song, targetDir)
	if err != nil {
		fmt.Printf("下载失败: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("✅ 下载完成: %s\n", path)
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

// fetchLyricFor 按平台取歌词。
// 酷狗走内置客户端（hash 精确匹配 + 关键词回退，支持翻译与逐字 KRC）；
// music-lib 平台（酷我/网易云/QQ）走其内置歌词接口。
func fetchLyricFor(kg *client.Kugou, ml *client.MusicLib, s *client.Song) (*client.LyricResult, error) {
	if kg != nil {
		lr, err := kg.FetchLyricByHash(s.ID)
		if err != nil {
			lr, err = kg.FetchLyric(s.Title, s.Artist)
		}
		return lr, err
	}
	if ml != nil {
		text, err := ml.GetLyrics(s)
		if err != nil {
			return nil, err
		}
		return &client.LyricResult{Lyrics: text, Source: ml.Name()}, nil
	}
	return nil, fmt.Errorf("无可用的歌词客户端")
}
