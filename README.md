# mgd

多平台音乐下载器。Go 实现，核心下载逻辑只用标准库；唯一第三方依赖是终端二维码渲染用的 `github.com/skip2/go-qrcode`（纯 Go、无 C 依赖）。

支持平台：**酷狗**、**酷我**、**网易云**、**QQ 音乐**。

---

## 特性

- **多音质**：128 / 320 / FLAC / Hi-Res FLAC / 多轨 MKV / AI 声部分离（钢琴伴奏、纯人声等）
- **酷我免登录高音质**：匿名即可下 320k MP3 与 24bit FLAC 无损（`mobi.kuwo.cn` + IP 伪装）
- **明文音频**：128 与 320 走酷狗 `/tracker/v5/url`，拿到的是未加密的 Ogg Vorbis；FLAC 也是明文
- **完整标签**：标题、艺术家、专辑、封面、歌词、翻译、音轨号、碟片号
- **歌词**：按歌曲 ID 精确匹配，含逐字（KRC）与普通（LRC）两种格式
- **专辑批量下载**：串行队列 + 间隔节流，防止触发服务端限流
- **流式下载**：音频边下边写，不把整个文件读进内存；临时文件 + 原子改名
- **二维码扫码登录**：酷狗 / QQ 音乐 / 网易云三平台均支持，终端直接渲染块字符二维码，手机 App 即扫
- **参数简写**：每个长名都有短别名
- **配置优先**：命令行 > 配置文件 > 内置默认值
- **基于 [`music-lib`](https://github.com/guohuiyuan/music-lib)**：多平台接口封装（搜索/取直链/登录/歌词）构建在该库之上，详见「免责声明」致谢/依赖

---

## 快速开始

```bash
# 构建（需要 Go 1.22+）
go build -o mgd ./cmd/mgd/

# 酷狗登录（扫码，终端直接出二维码）
./mgd -qr

# 搜索并下载
./mgd -p kugou -k "周杰伦 晴天" -i 1

# 320k 无损 + 歌词
./mgd -p kugou -q 320 -meta -k "周杰伦 晴天" -i 1

# 整张专辑（队列下载）
./mgd -p kugou -meta -a 966846

# 酷我（免登录即可拿 320k / FLAC 无损）
./mgd -p kuwo -k "周杰伦 晴天" -i 1 -q flac -ly
```

登录成功后，概念版开关会自动写入配置，之后**不用再带 `-lite`**。

---

## 参数

所有参数都有简写，用 `-h` 查看完整列表。

| 长名 | 简写 | 说明 |
|---|---|---|
| `-config` | `-c` | 配置文件路径（默认 `config.json`） |
| `-platform` | `-p` | 平台：`qq` \| `netease` \| `kugou` \| `kuwo` \| `migu` \| `soda` |
| `-keyword` | `-k` `-kw` | 搜索关键词 |
| `-index` | `-i` `-n` | 要下载的歌曲编号（从 1 开始，0 表示用配置默认值） |
| `-save-dir` | `-d` `-out` `-o` | 保存目录 |
| `-is-lite` | `-lite` `-L` | 酷狗概念版（登录后自动沿用） |
| `-quality` | `-q` `-bit` | 音质：`128`\|`320`\|`flac`\|`high`\|`multitrack`\|`magic_*` |
| `-album` | `-a` `-al` | 下载整张专辑（专辑 id） |
| `-album-dir` | `-adir` | 专辑下载到独立子目录（`-flat` 可关闭） |
| `-flat` | `-noflat` | 专辑歌曲直接放保存目录（不建子目录） |
| `-album-interval` | `-ai` `-gap` | 专辑下载间隔秒数（防限流） |
| `-playlist` | `-l` `-pl` | 下载整个歌单（歌单 id） |
| `-type` | `-t` `-search` | 搜索目标：`song`（默认）\|`album`\|`playlist`（配合 `-keyword` 批量下载） |
| `-lyric` | `-ly` `-word` | 下载歌词并写入标签（含翻译） |
| `-lrc-file` | `-lrc` `-lf` | 额外写 `.lrc` 边车文件 |
| `-track-prefix` | `-tp` `-no` `-trk` | 文件名加音轨号前缀 |
| `-meta` | `-all-meta` `-M` | 一键开启上面三项 |
| `-login` | `-lg` | 执行酷狗验证码登录并保存 Cookie 到配置文件 |
| `-mobile` | `-m` `-phone` | 手机号（配合 -login，避免交互输入） |
| `-code` | `-v` `-sms` | 短信验证码（配合 -login -mobile） |
| `-qr-login` | `-qr` | 二维码登录（kugou/qq/netease，默认 kugou） |
| `-qr-file` | `-qrf` | 二维码保存路径（留空则终端渲染） |
| `-qr-wait` | `-qrw` | 二维码登录轮询超时秒数 |
| `-cookie` | `-ck` | 登录 Cookie（一般不用手填） |
| `-mv` | `-mv-id` `-mvdl` | 下载 MV（MV id） |
| `-mv-search` | `-mvk` `-mvkw` | 搜索 MV（关键词） |
| `-mv-dir` | `-mvout` `-mvo` | MV 保存目录（空表示用配置默认值） |
| `-version` | `-ver` `-V` | 显示版本信息 |

### 一站式开关

```bash
-meta
```

一次性打开：**歌词 + `.lrc` 边车文件 + 音轨号前缀**。

---

## 音质

| `-quality` | 实际码率 | 容器 | 明文 | 说明 |
|---|---|---|---|---|
| `128` | 128k | Ogg Vorbis | ✅ | 默认 |
| `320` | 320k | Ogg Vorbis | ✅ | |
| `flac` | ~900k | FLAC | ✅ | 无损 |
| `high` | ~1600k | FLAC 24-bit | ✅ | Hi-Res |
| `multitrack` | — | MKV | ✅ | 多声部独立轨道（约 54 MB） |
| `magic_piano` | 192k | MP3 | ✅ | AI 钢琴伴奏 |
| `magic_acappella` | 192k | MKV | ✅ | AI 纯人声（去伴奏） |
| `magic_subwoofer` | 192k | MP3 | ✅ | AI 低音/鼓点 |
| `magic_ancient` | 192k | MP3 | ✅ | AI 尤克里里风格伴奏 |
| `magic_dj` | 192k | MP3 | ✅ | AI DJ 风格伴奏 |
| `magic_surnay` | 192k | MP3 | ✅ | AI 苏纳笛风格伴奏 |

`magic_*` 是酷狗的「魔法音乐」——AI 声部分离，各声部单独成轨。

### 各平台免登录可用音质（实测）

不登录（无 cookie）时各平台能拿到的最高音质：

| 平台 | 128k | 192k | 320k | 无损 | 说明 |
|---|---|---|---|---|---|
| **酷我** | ✅ | ✅ | ✅ | ✅ **24bit FLAC** | 匿名即可，无损 55MB |
| **酷狗** | ✅ | ✅ | ✅ | ⚠️ 需 VIP | 320k 走 `/tracker/v5/url` 明文 |
| **网易云** | ✅ | ✅ | ⚠️ 需登录 | ❌ 需 VIP | 匿名最高 192k |
| **QQ 音乐** | ❌ 需登录 | ❌ | ❌ | ❌ | vkey 返回 `104003` 无权限 |

> QQ 音乐**必须先登录**才能下载任何音质：`./mgd -qr -p qq`（手机 QQ 扫码）。
> 网易云 320k 需要登录：`-qr -p netease`；无损另需 VIP 账号。

---

## 文件命名

| 场景 | 默认结果 |
|---|---|
| 单曲 | `周杰伦 - 晴天.ogg` |
| 专辑 | `叶惠美/周杰伦 - 晴天.ogg` |
| 专辑 + 音轨号 | `叶惠美/03 - 周杰伦 - 晴天.ogg` |

模板占位符：`{artist}` `{title}` `{album}` `{platform}`。

- 单曲模板：`default.fileName`（别名 `fileNameTemplate`）
- 专辑内单曲模板：`default.albumFileName`
- 专辑目录名：`default.albumDir` 决定是否建 `<专辑名>/` 子目录

---

## 标签

不同容器用各自的标签格式（写错会产出损坏文件）：

| 容器 | 标签 | 字段 |
|---|---|---|
| MP3 | ID3v2.3 | TIT2 / TPE1 / TALB / TRCK / TPOS / USLT / APIC |
| FLAC | Vorbis Comment | TITLE / ARTIST / ALBUM / TRACKNUMBER / LYRICS / PICTURE |
| OGG | Vorbis Comment | 同上（封面包在 `METADATA_BLOCK_PICTURE`） |
| MKV | Matroska Tags | SimpleTag + AttachedFile |

歌词有两种形态：

- **普通 LRC** —— 写进标签（`LYRICS` / `USLT`），整行时间轴，播放器普遍支持
- **逐字 KRC** —— 写成同名 `.lrc` 边车文件，需要 `-lrc-file` 开启

翻译歌词单独一条（`TRANSLATION` / `USLT` 描述符 `translation`），没有翻译时自动省略。

---

## 配置文件

见 [`config.example.json`](config.example.json)（可直接复制使用）与 [`docs/config.md`](docs/config.md)（逐项说明）。

```json
{
  "platforms": {
    "kugou": {
      "baseURL": "https://gateway.kugou.com",
      "cookie": "token=...",
      "isLite": true,
      "device": { "guid": "...", "mid": "...", "dfid": "...", "dev": "...", "mac": "..." }
    }
  },
  "default": {
    "saveDir": ".",
    "index": 1,
    "fileName": "{artist} - {title}",
    "albumFileName": "{artist} - {title}",
    "lyric": false,
    "lrcFile": false,
    "trackPrefix": false,
    "quality": "128",
    "albumDir": true,
    "albumInterval": 2
  }
}
```

`platforms.kugou.cookie` / `isLite` / `device` 会在登录成功后自动写入，不需要手填。

---

## 登录

三个平台（酷狗 / QQ 音乐 / 网易云）均支持二维码扫码与手机验证码登录，终端直接渲染块字符二维码；另提供浏览器登录页与 PNG 二维码附件。

### 二维码登录（扫码）

```bash
# 酷狗（默认，可省略 -p）
./mgd -qr
# QQ 音乐（手机 QQ 扫码）
./mgd -qr -p qq
# 网易云（网易云 App / 手机浏览器扫码）
./mgd -qr -p netease
```

- 不带 `-qr-file`：终端渲染块字符二维码（█ ▀ ▄，~40 列宽）。
- 带 `-qr-file <路径>`：写可扫的 PNG（酷狗/QQ/网易云），终端不渲染。
- 终端渲染同时在标准输出打印**浏览器登录页链接**（网易云 `music.163.com/login?codekey=`、QQ `ssl.ptlogin2.qq.com/ptqrshow`），无桌面环境可复制到浏览器打开扫码。
- `-qr-wait`（默认 120s）控制轮询超时；登录成功 Cookie 自动写入配置。

### 手机验证码登录（绕开扫码风控，云 IP 推荐）

```bash
# 发码（只发一次）
./mgd -login -p netease -m 18637686035
# 完成登录
./mgd -login -p netease -m 18637686035 -v 3846

# 酷狗
./mgd -login -m 18637686035          # 酷狗默认，可省略 -p
./mgd -login -m 18637686035 -v 123456
```

| 平台 | 扫码 | 短信 | 云 IP 现状 |
|---|---|---|---|
| 酷狗 | ✅ | ✅ | 正常（概念版） |
| 网易云 | ⚠️ 8821 风控 | ✅ | 扫码被 IP 风控，**短信可用** |
| QQ 音乐 | ⚠️ 403 风控 | ⚠️ 滑块 | 扫码/短信均被 IP 风控（正常网络可用） |

> 云 IP（数据中心）常被各平台风控：网易云扫码返回 `8821`、QQ 扫码返回 `403`、QQ 发短信触发滑块（`20276`）。同一功能在家庭/手机网络下正常。优先用**短信登录**。

> 设备身份（酷狗 `device`）必须与发码时一致，否则验证码失效 —— 发码后不要删配置里的 `device`。

---

## 项目结构

```
cmd/mgd/
  main.go        命令行入口与业务流程
  alias.go       参数别名（长名/简写指向同一变量）
internal/client/
  base.go        Service 接口与 Song 数据结构
  config.go      配置加载/保存
  musiclib.go    music-lib 适配层（酷我/网易云/QQ 搜索、取链接、登录、歌词）
  kugou.go       酷狗客户端（搜索、登录、取链接、风控）
  lyric.go       歌词获取（按 hash 精确匹配 + KRC 解密）
  album.go       专辑歌曲列表与专辑详情
  qrcode.go      跨平台终端二维码渲染（skip2/go-qrcode 块字符）
  qq.go          QQ 音乐客户端（搜索、vkey）
  qq_qr.go       QQ 音乐二维码登录（ptlogin2 方案）
  netease.go     网易云客户端（搜索、外链）
  netease_qr.go  网易云二维码登录（unikey 方案）
  netease_sms.go 网易云短信验证码登录
  qq_sms.go      QQ 音乐手机验证码登录
  browser.go     浏览器打开登录页
internal/id3/
  id3.go         ID3v2.3 标签
  flac.go        FLAC Vorbis Comment
  ogg.go         OGG Vorbis Comment
  mkv.go         Matroska Tags
internal/downloader/
  downloader.go  下载 + 流式写入 + 标签注入
  stream.go      流式下载辅助
  album.go       专辑队列下载
docs/
  config.md      配置文件逐项说明
```

---

## 实现要点

几个反直觉的地方，记下来省得再踩：

- **酷狗签名覆盖的是「默认参数」，不是请求体字段**。请求体只是被哈希进去，签名参数是 `dfid/mid/uuid/appid/clientver/clienttime`。
- **RSA `pk` 是左对齐填充**（JS `padded.set(buffer)`），右对齐算出的数不同，服务端解不开。
- **下载地址不在 `url` 字段**，而在 `/v6/priv_url` 响应的 `data[i].info` 里：
  `climax_info.url`（mp3）、`tracker_url`（flac）、`en_tracker_url`（加密 mgg，最后才用）。
- **`/tracker/v5/url` 是唯一给明文音频的接口**，`need_ogg=1` 会把 mp3 转成 ogg 容器。请求它时**不能加 `x-router` 头**，否则签名校验失败。
- **高音质必须带 `album_audio_id`**，否则服务端会静默降级回 128k。
- **音轨号是 `extend.sort`**，不是 `mvdata[].trk`（后者是 MV 在专辑里的序号，每首常常都是 "3"）。
- **歌词按 hash 查最准**：`/v1/search?hash=<音频hash>`。按关键词搜经常匹配到翻唱版或 DJ 版。
- **`/v1/authorization` 需要 `authorization` + `token` + `userid` 三者齐全**，少一个都返回 `parameter incomplete`。
- **专辑下载要串行 + 间隔**：每首歌要打好几次服务端（授权、取链接、歌词、封面、音频），并发会被限流。
- **QQ 音乐二维码走 ptlogin2 方案**（`ssl.ptlogin2.qq.com`）：`ptqrshow` 拿 PNG + `qrsig`，轮询 `ptqrlogin` 解 `ptuiCB('0'|'66'|'65'|...)`，成功后用 `ptsigx`+`uin` 调 `check_sig` 换 `p_skey` 会话。扫码方是**手机 QQ**，不是 QQ 音乐 App。**`ptqrtoken` 必须 = `hash33(qrsig)`**（写死常量会静默失败），云 IP 上 ptqrlogin 常被 WAF 拒（403 空响应）。
- **QQ 音乐手机验证码走 `musics.fcg`**（module `music.login.LoginServer`，method `SendPhoneAuthCode`/`Login`，zzc 签名）：不碰 ptlogin2，但云 IP 会触发滑块（`code 20276` + `securityURL`）；`code 20274` = 该手机号未绑定 QQ 音乐账号（业务问题，非代码 bug）。
- **网易云二维码走 unikey 方案**：`/api/login/qrcode/unikey` 拿 `unikey`，扫码地址 `music.163.com/login?codekey=<unikey>`，轮询 `/api/login/qrcode/client/login`（`code=801` 等待 / `200` 成功），成功再 `/api/login/token/refresh` 换长效 Cookie。`/api/*` 走**明文 form 表单**即可，无需 weapi 加密。
- **网易云手机验证码走 `/api/sms/captcha/sent` + `/api/w/login/cellphone`**（明文 form，无需 weapi）：`existence/check` 的 `code==200` 即可（`exist` 字段实测为 -1，非"未注册"语义，不能据此拒绝）；发码拿 NMTID 会话，登录拿 NeteaseCloudMusicToken。
- **终端二维码用半高块字符**（█ ▀ ▄，2:1）渲染：一个 QR 模块 = 1 字符宽 × 2 行高，典型 33×33 矩阵出 ~41 列 × 17 行，手机 App 可直接扫。用 `github.com/skip2/go-qrcode` 的 `ToSmallString`，纯 Go 实现。
- **酷我免登录高音质**：`https://mobi.kuwo.cn/mobi.s?f=web&source=kwplayercar_ar_6.0.0.9_B_jiakong_vh.apk&from=PC&type=convert_url_with_sign&br=<br>&rid=<rid>&user=C_APK_guanwang_<纳秒><随机>`。**不需要 DES 加密或 secret**，但必须伪装国内 IP（`X-Forwarded-For` / `X-Real-IP`）——否则云服务器 IP 被限流。`br` 取值：`128kmp3` / `320kmp3` / `2000kflac` / `192kogg`（`flac`/`320kflac` 这类不带码率前缀的会降级成 48k aac）。
- **网易云扫码要用 `interface.music.163.com`**（不是 `music.163.com`）+ 伪装 IP，否则云 IP 会撞 8821「请切换其他登录方式」。
- **QQ 扫码要用 `xui.ptlogin2.qq.com`**（新域名）+ 先 GET `cgi-bin/xlogin` 预热拿 `pt_login_sig`；老的 `ssl.ptlogin2.qq.com` 会被 WAF 403。
- **QQ vkey 的文件名带音质前缀**：`M500`=128k、`M800`=320k、`F000`=FLAC、`O801`=640k ogg。无登录态时服务端返回 `result=104003`（无权限），连 128k 都拿不到。
- **酷我歌词是逐字格式**（`[kuwo:127]` 标记 + `<起始,时长,0>` 逐字偏移），写进标签前要转成普通行级 LRC（`KuwoLyricToLRC`）。
- **music-lib 的 `GetDownloadURLWithQuality` 会校验实际码率**，拿不到无损时静默降级成 320k；酷我无损需要直连 `mobi.kuwo.cn` 的 `br=2000kflac`。

---

## 免责声明

本项目仅供学习研究使用。音频版权归原作者及权利人所有，请勿用于商业用途或侵权传播。

接口实现参考了以下开源项目（各自声明仅供学习研究、尊重版权）：

- [MakcRe/KuGouMusicApi](https://github.com/MakcRe/KuGouMusicApi) —— MIT
- [lfhy/kugou-music-api](https://github.com/lfhy/kugou-music-api) —— Go 实现参考
- [L-1124/QQMusicApi](https://github.com/L-1124/QQMusicApi) —— GNU GPL v3.0
- [NeteaseCloudMusicApiEnhanced/api-enhanced](https://github.com/NeteaseCloudMusicApiEnhanced/api-enhanced)

### 致谢 / 依赖

核心能力基于 [`github.com/guohuiyuan/music-lib`](https://github.com/guohuiyuan/music-lib)：酷我 / 网易云 / QQ / 酷狗（部分）/ 咪咕 / Soda 的搜索、取直链、登录、歌词等底层接口封装，均构建在 `music-lib` 之上（`internal/client/musiclib.go` 适配层）。其 IP 伪装、免登录高音质直链、`xui.ptlogin2` 二维码登录等方案，直接决定了本工具在云服务器环境下的可用性；该依赖也是 `go.mod` 最低要求 **Go 1.25** 的来源。

终端二维码渲染使用 [`github.com/skip2/go-qrcode`](https://github.com/skip2/go-qrcode)（块字符 █ ▀ ▄，约 40 列宽，手机 App 扫码枪均可识别）。

---

## 环境要求

- Go 1.25+（`music-lib` 要求最低 1.25）
- 构建时拉取依赖（已写入 go.mod/go.sum）：
  - `github.com/guohuiyuan/music-lib`（核心接口封装）
  - `github.com/skip2/go-qrcode`（终端二维码渲染）
  - `GOPROXY=https://goproxy.cn,direct` 可直接拉取
- Linux / macOS / Windows
