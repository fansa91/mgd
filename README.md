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
- **二维码扫码登录**：酷狗 / QQ 音乐 / 网易云三平台均支持，终端直接渲染块字符二维码，手机 App 即扫；QQ 音乐另支持微信扫码（`-login-type wx`）
- **链接直下**：粘贴平台歌曲 / 专辑 / 歌单链接即可下载（`-link`）
- **排行榜与热门**：一键列出当前平台榜单目录并按 ID 批量下载（`-top` / `-top-id` / `-hot`）
- **歌单分类与我的歌单**：按分类浏览歌单，或列出登录账号的歌单（`-cat` / `-cat-id` / `-my-playlists`）
- **参数简写**：每个长名都有短别名
- **配置优先**：命令行 > 配置文件 > 内置默认值
- **配置多格式**：JSON / TOML / YAML，外加 `config.d/` 覆盖层按文件名排序依次合并
- **并发下载**：`-concurrency` 控制并发数，专辑下载走并发队列（默认 1 保持节流）
- **代理支持**：HTTP / HTTPS / SOCKS5 代理，云 IP 被限流时用 `-proxy`
- **批量任务文件**：一行一首歌（平台 + 关键词 + 音质，可加 `#N` 选第 N 个结果），一次跑完
- **下载历史 / 去重**：`-history` 记录已下载曲目，避免重复下载
- **增量同步**：`-sync` 对专辑/歌单只下载没听过的新曲目
- **音质自动降级**：目标音质拿不到链接时自动往下试一档（`-no-fallback` 可关）
- **只搜不下载**：搜索后不加 `-index` 就只列结果不下文件（`-search-only` / `-S` 可以显式声明同一件事）
- **多选下载**：`-index 1,3,5` 或 `-index 1,3-5,8` 一次下多首，单首失败不中断整批
- **歌词多源回退**：本平台歌词缺失时依次试其他平台，带版本/时长校验避免拿错歌
- **断点续传**：下载中断后重试走 HTTP `Range` 只补剩余字节，边车记录防止换链接后拼错文件
- **基于 [`music-lib`](https://github.com/guohuiyuan/music-lib)**：多平台接口封装（搜索/取直链/登录/歌词）构建在该库之上，详见「免责声明」

---

## 快速开始

```bash
# 构建（需要 Go 1.22+）
go build -o mgd ./cmd/mgd/

# 酷狗登录（扫码，终端直接出二维码）
./mgd -qr

# 搜索并下载第 1 首
./mgd -p kugou -k "周杰伦 晴天" -i 1

# 320k 无损 + 歌词
./mgd -p kugou -q 320 -meta -k "周杰伦 晴天" -i 1

# 整张专辑（队列下载）
./mgd -p kugou -meta -a 966846

# 酷我（免登录即可拿 320k / FLAC 无损）
./mgd -p kuwo -k "周杰伦 晴天" -i 1 -q flac -ly
```

**搜索后不加 `-index` 就只列结果、不下载** —— 想下哪首再报编号：

```bash
# 只搜索：列出结果后退出，不取链接、不写文件
./mgd -p kugou -k "海阔天空"

# 一次下多首（单首失败不中断整批）
./mgd -p kugou -k "海阔天空" -i 1,3,5
./mgd -p kugou -k "海阔天空" -i 1,3-5,8

# 同样的「只搜不下」适用于 MV 搜索和专辑/歌单搜索
./mgd -p kugou -mvk "海阔天空"
./mgd -p kuwo -k "海阔天空" -type album
```

`-index` 支持三种写法，空格和全角逗号都能容忍：`3` 单个、`1,3,5` 逗号多个、
`1,3-5,8` 区间混合（区间含两端）。搜索结果变少时，多选里越界的编号会被跳过并提示，
合法项照下；单选情景下越界仍然直接报错退出。专辑/歌单/MV 选择路径只接受单个编号。

登录成功后，概念版开关会自动写入配置，之后**不用再带 `-lite`**。

---

## 参数

所有参数都有简写，用 `-h` 查看完整列表。

| 长名 | 简写 | 说明 |
|---|---|---|
| `-config` | `-c` | 配置文件路径（默认取系统配置目录，见[上面的说明](#默认位置按系统)） |
| `-platform` | `-p` | 平台：`qq` \| `netease` \| `kugou` \| `kuwo` \| `migu` \| `soda` |
| `-keyword` | `-k` `-kw` | 搜索关键词 |
| `-index` | `-i` `-n` | 要下载的歌曲编号：`3` 单个、`1,3,5` 逗号多个、`1,3-5,8` 区间混合；省略则不下载 |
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
| `-lrc-file` | `-lrc` `-lf` | 额外写 `.lrc` 边车文件（**需配合 `-lyric`**，自己不会取歌词） |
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
| `-link` | `-url` `-u` | 直接下载平台歌曲/专辑/歌单链接 |
| `-top` | — | 列出当前平台排行榜目录 |
| `-top-id` | `-topid` `-tl` | 下载指定排行榜（配合 `-top` 查看 ID） |
| `-hot` | — | 下载当前平台热门歌曲 |
| `-hot-limit` | `-hl` | 热门歌曲数量（配合 `-hot`，默认 30） |
| `-cat` | — | 列出当前平台歌单分类目录 |
| `-cat-id` | `-cati` | 下载指定分类的歌单（配合 `-cat` 查看 ID） |
| `-cat-page` | `-catp` | 歌单分页页码（配合 `-cat-id`/`-my-playlists`，从 1 起） |
| `-cat-limit` | `-catl` | 歌单分页大小（配合 `-cat-id`/`-my-playlists`，默认 30） |
| `-my-playlists` | `-mypl` | 列出当前登录账号的用户歌单（需 `-cookie`） |
| `-search-only` | `-so` `-S` | 只搜索不下载：打印结果后退出（配合 `-keyword`/`-mv-search`/`-type album\|playlist`） |
| `-login-type` | `-ltype` | 二维码登录方式：`ptlogin2`（默认）\|`wx`（仅 QQ 音乐，配合 `-qr-login`） |
| `-concurrency` | `-cc` `-jobs` | 并发下载数（默认 1 保持节流；>1 时专辑下载走并发队列） |
| `-proxy` | `-px` | HTTP/HTTPS/SOCKS5 代理，如 `http://127.0.0.1:7890`（云 IP 被限流时用） |
| `-batch` | `-bf` | 批量任务文件：每行「平台<分隔符>关键词[<分隔符>音质]」，一次跑完 |
| `-history` | `-hf` | 下载历史/去重记录文件（默认不记录） |
| `-sync` | — | 对专辑/歌单启用增量同步：比对远端后只下载未见过的新曲目 |
| `-sync-file` | `-sf` | 增量同步状态文件（配合 `-sync` 使用） |
| `-no-fallback` | `-nofb` | 关闭音质自动降级：下载失败时不再尝试下一档可用音质 |
| `-version` | `-ver` `-V` | 显示版本信息 |

### 一站式开关

```bash
-meta
```

一次性打开：**歌词 + `.lrc` 边车文件 + 音轨号前缀**。

歌词这条注意：`-lrc-file` 只管「歌词取到之后要不要另外留一份 `.lrc`」，
它自己不会触发歌词抓取。只写 `-lrc-file` 而没开 `-lyric` 时一个 `.lrc`
都不会生成，程序会提示你补上 `-lyric`；反过来只写 `-lyric` 就只写进标签，
不会顺手下发边车文件。

---

## 链接 / 排行榜 / 歌单

这些功能走 `music-lib` 适配层（`internal/client/musiclib_extra.go`），支持酷我 / 网易云 / QQ 音乐 / 咪咕 / Soda；酷狗走内置客户端，**不支持**这些入口。

```bash
# 直接下载一条歌曲链接（自动识别单曲 / 专辑 / 歌单）
./mgd -p qq -link "https://y.qq.com/portal/player.html?songmid=<songmid>"
./mgd -p netease -link "https://music.163.com/song?id=330926"
./mgd -p netease -link "https://music.163.com/#/playlist?id=7507256008"
# 排行榜：先看目录，再按 ID 下载
./mgd -p netease -top
./mgd -p netease -top-id 3778678 -i 1

# 热门歌曲
./mgd -p netease -hot -hot-limit 10 -i 1

# 歌单分类：先看分类，再按分类 ID 下载
./mgd -p netease -cat
./mgd -p netease -cat-id "华语" -cat-page 1 -cat-limit 30 -i 1

# 我的歌单（需登录态 cookie）
./mgd -p netease -my-playlists -ck "$(cat cookie.txt)"
```

**注意事项：**

- **动态音质**：使用上述入口时，程序会先打印当前平台**实际可用**的音质档位（VIP 档位带 `(VIP)` 标记），再按 `-quality` 取链。
- **链接格式**：各平台的链接解析器要求特定形式，解析失败时程序会提示可直接复制的示例。实测可用形式：

  | 平台 | 单曲 | 专辑 | 歌单 |
  |---|---|---|---|
  | 网易云 | `https://music.163.com/song?id=xxx` | `https://music.163.com/album?id=xxx` | `https://music.163.com/#/playlist?id=xxx` |
  | QQ 音乐 | `https://y.qq.com/portal/player.html?songmid=xxx` | — | — |

  > 网易云的 `/song/xxx` 路径形式（无 `?id=`）**不被支持**，需改成 `?id=` 形式。
- **VIP 提示**：酷狗 / Soda 取链失败时会检查当前 cookie 是否为 VIP 账号，非 VIP 会明确提示「高音质直链需要登录态」，可用 `-qr-login` 扫码登录。
- **分类 ID**：`-cat` 输出的方括号里是分类 ID，直接传给 `-cat-id`；`-cat-page` / `-cat-limit` 控制分页（默认第 1 页、30 条）。

---

## 微信扫码登录（QQ 音乐）

QQ 音乐的默认二维码走 `ptlogin2`，在云服务器 / 频繁登录环境下容易被风控拦截。可切换为**微信扫码**（`music-lib` 的 `CreateWXQRLogin` / `CheckWXQRLogin`）：

```bash
# 微信扫码登录 QQ 音乐
./mgd -qr -p qq -login-type wx
```

> 仅 QQ 音乐支持 `-login-type wx`；其他平台传该参数会报错。扫码成功后的 Cookie 同样自动写入配置文件。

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
- **逐字 KRC** —— 写成同名 `.lrc` 边车文件，需要 `-lyric -lrc-file`
  一起给（或一步到位 `-meta`）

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
    "index": "",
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

#### 默认位置（按系统）

不传 `-config` 时，配置放在各系统的标准用户配置目录 —— 这样无论在哪个目录执行
`mgd`，读到的都是同一份配置和登录态：

| 系统 | 路径 |
| --- | --- |
| macOS | `~/Library/Application Support/mgd/config.json` |
| Windows | `%AppData%\mgd\config.json`（`AppData` 缺失时退回 `%UserProfile%\.config\mgd`） |
| Linux | `$XDG_CONFIG_HOME/mgd/config.json`，未设 `XDG_CONFIG_HOME` 时 `~/.config/mgd/config.json` |

优先级：**`MGD_CONFIG` 环境变量 > 平台默认位置 > 工作目录旧 `config.json`（向后兼容）**。

```bash
# 显式指定完整路径（覆盖一切默认解析）
MGD_CONFIG=~/my-mgd.json mgd -p kugou -k "海阔天空"

# 仍然可以用 -config 指定任意路径
mgd -c ./config.toml
```

**向后兼容**：如果默认位置还没有配置文件、而当前目录有一份 `config.json`，
就继续用当前目录那份，老配置和登录态不会突然失效；启动时会提示并建议迁移。

目录不存在时会在首次登录写 cookie 前自动创建（权限 `0700`）。
`config.d/` 覆盖层与 `.sync.json` 状态文件都跟着主配置所在目录走，一起搬到新位置。

---

### 配置格式与覆盖层

除原来的 `config.json` 外，也支持 **TOML** 与 **YAML**（按扩展名自动识别）：

```bash
-c config.toml      # 或 config.yaml
```

另有一个 `config.d/` 覆盖层：把配置的主文件名去掉扩展名，同目录下的 `config.d/` 里放的
`*.json` / `*.toml` / `*.yaml` / `*.yml` 会**按文件名排序依次合并**，后者胜出。
适合这样用：主配置入 git，`config.d/` 放本机 cookie 等私有字段。

```text
config.json
config.d/
  10-team.toml      # 团队共享的音质/目录
  20-local.yaml     # 本机覆盖（不入 git）
```

忽略项：隐藏文件（`.` 开头）、`~` 结尾的编辑器备份、非配置扩展名、子目录。

合并语义（有意的取舍，JSON/YAML/TOML 都分不清「没写」和「写成空值」）：

- **标量非空/非零才覆盖** —— `index: ""`、`albumInterval: 0` 在覆盖层里等于「不设置」（`index` 同时接受 `1` 与 `"1,3-5"` 两种写法）
- **布尔只能开不能关** —— 想关请改主配置
- **platforms 按 key 合并** —— 新 key 整个插入，已有 key 逐字段覆盖，不会丢 key

见 [`config.example.toml`](config.example.toml) 与 [`config.example.yaml`](config.example.yaml)。

---

## 批量下载

把任务写进文件，一行一首歌，一次跑完：

```bash
mgd -batch list.txt
```

```text
# 井号开头是注释；分隔符可以是 Tab / 竖线 / 多个空格 / 全角空格
kugou	海阔天空
qq	晴天	flac
netease | 平凡之路 | 320
migu　　匆匆那年
```

每行三段：**平台、关键词、音质（可选）**。行末可加 `#N` 选搜索结果里的第 N 首：

```text
kugou	海阔天空#2      # 取酷狗搜「海阔天空」的第 2 个结果
```

不写 `#N` 默认取第 1 首；越界会自动回退第 1 首并告警。
音质留空则用 `-quality` 或配置里的值。

---

## 下载历史与增量同步

```bash
# 记录下载历史（同一首歌不会重复下载）
mgd -k 海阔天空 -history ~/.mgd/history.json

# 专辑/歌单增量同步：只下载没听过的新曲目
mgd -a 12345 -sync -sync-file ~/.mgd/sync.json
```

- `-history` 记录的是**文件级**去重键（平台 + 歌曲 ID + 音质），换音质仍会重下
- `-sync` 记录的是**歌单/专辑级**快照，远端下架又上架的曲目会被当成新歌重下
- 两个文件都是 JSON，损坏时会备份为 `.corrupt-<unix>` 后以空库继续，不会挡住下载

---

## 断点续传

下载中途断网时，`.part` 文件会保留在磁盘上，重试时只补剩余字节：

```text
  重试 1/3（等待 2s，从 8421376 字节续传）...
```

续传判定同时满足两条才会启用：

1. `.part` 里已有下载了一半的字节
2. 这批字节还属于**同一个下载链接**（CDN 直链常带过期签名，URL 一变就从零下）

服务端不支持 `Range` 时自动回退整段下载；`416`（本地偏移超出实际文件）时清掉 `.part` 重下。
首次失败前的重试间隔为 2s / 4s / 8s，最多 3 次；只有网络类错误才继续试，HTTP 4xx/5xx 立即返回。

---

## 音质自动降级

请求的音质拿不到链接时（版权 / 账号权限 / 平台下线），默认会自动按档位往下试一档：

```bash
mgd -p qq -k 晴天 -q flac      # flac 没有 → 自动试 320 → 128
```

各平台的降级阶梯（从高到低）见 `internal/client/quality.go` 里的 `ListQualityOptions`。
`-no-fallback` 可关掉这个行为，拿不到就报错。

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
- QQ 音乐可加 `-login-type wx` 改用**微信扫码**（详见「微信扫码登录（QQ 音乐）」）。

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
  config_format.go  TOML/YAML 解析 + config.d 覆盖层
  proxy.go       代理地址解析与注入（HTTP/HTTPS/SOCKS5）
  quality.go     音质阶梯推导（自动降级用）
  lyric_fallback.go  歌词多源回退（含候选校验）
  musiclib.go    music-lib 适配层（酷我/网易云/QQ 搜索、取链接、登录、歌词）
  musiclib_extra.go  music-lib 扩展适配层（链接解析、排行榜/热门、动态音质、歌单分类/用户歌单、VIP 检测、微信扫码）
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
  resume.go      断点续传（Range / .part 保留 / 边车 URL 校验）
internal/batchfile/
  batchfile.go   批量任务文件解析（一行一首歌，支持 #N）
internal/history/
  history.go     下载历史与去重（JSON，原子写）
internal/syncstate/
  syncstate.go   专辑/歌单增量同步快照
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
- [guohuiyuan/music-lib](https://github.com/guohuiyuan/music-lib) —— 核心依赖：酷我 / 网易云 / QQ / 酷狗（部分）/ 咪咕 / Soda 的搜索、取直链、登录、歌词等底层接口封装均构建在该库之上（`internal/client/musiclib.go` 适配层），也是 `go.mod` 最低要求 **Go 1.25** 的来源
- [skip2/go-qrcode](https://github.com/skip2/go-qrcode) —— 终端二维码渲染（块字符 █ ▀ ▄，约 40 列宽）

---

## 环境要求

- Go 1.25+（`music-lib` 要求最低 1.25）
- 构建时拉取依赖（已写入 go.mod/go.sum）：
  - `github.com/guohuiyuan/music-lib`（核心接口封装）
  - `github.com/skip2/go-qrcode`（终端二维码渲染）
  - `GOPROXY=https://goproxy.cn,direct` 可直接拉取
- Linux / macOS / Windows
