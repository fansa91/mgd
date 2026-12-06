# 配置说明

`config.example.json` 是可直接使用的配置模板（纯 JSON，无注释）。
本文件逐项解释每个字段。

## 配置文件位置

不传 `-c` 时，配置文件放在系统的标准用户配置目录：

| 系统 | 路径 |
| --- | --- |
| macOS | `~/Library/Application Support/mgd/config.json` |
| Windows | `%AppData%\mgd\config.json`（`AppData` 缺失时退回 `%UserProfile%\.config\mgd`） |
| Linux | `$XDG_CONFIG_HOME/mgd/config.json`，未设时 `~/.config/mgd/config.json` |

优先级：**`MGD_CONFIG` 环境变量 > 平台默认位置 > 工作目录旧 `config.json`（向后兼容）**。

- `XDG_CONFIG_HOME` 必须是绝对路径，相对值按规范忽略
- 默认位置还没有配置、而当前目录有 `config.json` 时先沿用旧那份，并在启动时提示迁移
- 目录不存在时在首次写 cookie 前自动创建（`0700`）
- `config.d/` 覆盖层与 `.sync.json` 都在主配置所在目录，跟着一起走

## 优先级

```
命令行参数  >  配置文件  >  内置默认值
```

只有**显式写出的**命令行参数才会覆盖配置文件。程序用 `flag.Visit` 区分
「没传这个参数」和「显式传了 false / 0」，所以：

```bash
# 配置里 isLite=true
mgd -p kugou ...              # 沿用配置 -> 概念版
mgd -p kugou -is-lite=false ... # 显式覆盖 -> 标准版
```

## 配置格式

文件名后缀决定用哪个解析器：`.json` / `.toml` / `.yaml` / `.yml`。

```bash
mgd -c config.toml
mgd -c config.yaml
```

字段与 JSON 版一一对应，详见 [`config.example.toml`](../config.example.toml) 与
[`config.example.yaml`](../config.example.yaml)。

### config.d/ 覆盖层

主配置同目录下的 `config.d/` 目录里，所有 `*.json` / `*.toml` / `*.yaml` / `*.yml`
会**按文件名排序依次合并**，后者胜出：

```text
config.json
config.d/
  10-team.toml      # 团队共享（入 git）
  20-local.yaml     # 本机私有，如 cookie（不入 git）
```

忽略项：隐藏文件（`.` 开头，方便临时停用）、`~` 结尾的编辑器备份、非配置扩展名、
子目录（不递归）。

合并语义（有意的取舍 —— JSON/YAML/TOML 都分不清「没写」和「写成空值」）：

| 类型 | 规则 | 副作用 |
|---|---|---|
| 标量（字符串/整数） | 非空/非零才覆盖 | `index: ""`、`albumInterval: 0` 在覆盖层里等于「不设置」 |
| 布尔 | `true` 才覆盖 | 覆盖层无法把 `lyric`/`lrcFile`/`trackPrefix`/`albumDir` 改回 `false`，需要反向值请改主配置 |
| `platforms` | 按 key 合并 | 新 key 整个插入，已有 key 逐字段覆盖，不会丢 key |

## platforms

每个平台一个对象。

| 字段 | 类型 | 说明 |
|---|---|---|
| `baseURL` | string | 接口地址。留空会用内置默认值 |
| `cookie` | string | 登录会话。酷狗的会在登录成功后自动写入 |
| `isLite` | bool | 酷狗概念版开关。登录成功后自动写成 `true` |
| `device` | object | 设备身份，登录成功后自动写入 |

### kugou.device

| 字段 | 说明 |
|---|---|
| `guid` | 设备 GUID（md5） |
| `mid` | 设备 MID（md5 的十进制） |
| `dfid` | 设备指纹 ID，注册设备后由服务端下发 |
| `dev` | 设备型号标识 |
| `mac` | 模拟 MAC 地址 |

> **别手动删这个字段。** 短信验证码与设备绑定 —— 换了设备，已发的验证码就失效了。
> 发码和用码必须是同一台「设备」。

## default

所有平台的通用默认值。

| 字段 | 类型 | 默认值 | 说明 |
|---|---|---|---|
| `saveDir` | string | `"."` | 下载目录。`.` 表示当前路径 |
| `index` | string \| int | `""` | 默认下载哪些编号，语法同 `-index`，见下 |
| `fileName` | string | `"{artist} - {title}"` | 单曲文件名模板 |
| `fileNameTemplate` | string | — | `fileName` 的别名，两者都认，优先用这个 |
| `albumFileName` | string | `"{artist} - {title}"` | 专辑内单曲的文件名模板 |
| `lyric` | bool | `false` | 获取歌词并写入标签（含翻译） |
| `lrcFile` | bool | `false` | 额外写同名 `.lrc` 边车文件（逐字格式）；**依赖 `lyric`**，单独开启无效 |
| `trackPrefix` | bool | `false` | 文件名加音轨号前缀（`"01 - "`） |
| `quality` | string | `"128"` | 默认音质，见下 |
| `albumDir` | bool | `true` | 专辑下载放进 `<保存目录>/<专辑名>/` |
| `albumInterval` | int | `2` | 专辑队列下载间隔秒数（防限流） |

### 歌词的三个开关

`lyric` 是总开关，另外两个只在它开启后有分别：

| 配置项 | 作用 | 依赖 |
|---|---|---|
| `lyric` | 抓取歌词并写入标签（含翻译） | — |
| `lrcFile` | 另存一份同名 `.lrc` 边车文件（逐字 KRC） | 需要 `lyric` |
| `trackPrefix` | 文件名加音轨号前缀（`"01 - "`） | — |

`lrcFile` 自己不会去抓歌词 —— 它只决定「歌词已经拿到之后，要不要另外
留一份边车文件」。所以 `lyric: false` + `lrcFile: true` 得到的是零个
`.lrc`，而不是两个。命令行上同理，只写 `-lrc-file` 时程序会提示补
`-lyric`；`-lyric -lrc-file`（或 `-meta`）才两者都要。

### `index`：默认下载哪些编号

`index` 与命令行的 `-index` 共用同一套语法，三种写法：

| 写法 | 含义 |
|---|---|
| `""` / 不写 | **只搜不下载**（默认行为） |
| `"3"` | 第 3 个 |
| `"1,3,5"` | 逗号分隔多个 |
| `"2-6"` | 闭区间（含两端） |
| `"1,3-5,8"` | 区间与单点混合 |

省略 `index` 时，搜索类命令列完结果就退出，不取链接、不写文件；
想显式声明同一件事可以用 `-search-only`（别名 `-so` / `-S`）。

类型刻意做成 `string | int`：老配置文件里的 `index: 1`（数字）继续有效，
只是语义从「默认下第 1 首」变成「默认下这 1 首」—— 数值写法等价于同值字符串。
写错时（`"1,x"`、`"0"`、`"5-3"`、`"1,"`）在加载配置阶段就会报错，
不会拖到下载时才炸。

多选时的边界行为：

- 编号超出搜索结果条数 → 跳过该项并打印提示，合法项照常下载
- 全部编号都越界 → 报错退出
- 只需要一个结果（专辑/歌单/MV 选择、单曲单选）→ 越界直接报错退出，
  不替用户换编号

### 文件名占位符

| 占位符 | 含义 |
|---|---|
| `{artist}` | 艺术家 |
| `{title}` | 标题 |
| `{album}` | 专辑名 |
| `{platform}` | 平台名 |

非法字符（`/ \ : * ? " < > |`）会自动替换成 `_`。

### 音质取值

| 值 | 码率 | 容器 | 明文 | 说明 |
|---|---|---|---|---|
| `128` | 128k | Ogg Vorbis | 是 | 默认 |
| `320` | 320k | Ogg Vorbis | 是 | |
| `flac` | ~900k | FLAC | 是 | 无损 |
| `high` | ~1600k | FLAC 24-bit | 是 | Hi-Res |
| `multitrack` | — | MKV | 是 | 多声部独立轨道（约 54 MB） |
| `magic_piano` | 192k | MP3 | 是 | AI 钢琴伴奏 |
| `magic_acappella` | 192k | MKV | 是 | AI 纯人声 |
| `magic_subwoofer` | 192k | MP3 | 是 | AI 低音/鼓点 |
| `magic_ancient` | 192k | MP3 | 是 | AI 尤克里里风格伴奏 |
| `magic_dj` | 192k | MP3 | 是 | AI DJ 风格伴奏 |
| `magic_surnay` | 192k | MP3 | 是 | AI 苏纳笛风格伴奏 |

## 目录结构

默认（`saveDir: "."`、`albumDir: true`）：

```
当前目录/
├── 周杰伦 - 晴天.ogg              ← 单曲
└── 叶惠美/                        ← 专辑
    ├── 01 - 周杰伦 - 以父之名.ogg
    ├── 02 - 周杰伦 - 懦夫.ogg
    └── ...
```

`albumDir: false`（或命令行 `-flat`）时，专辑歌曲直接放在保存目录。

## 登录后自动写入的字段

用 `-qr`（扫码）登录成功后，程序会自动更新 `config.json` 对应平台的 `cookie`：

| 平台 | 命令 | 写入的 Cookie 形态 |
|---|---|---|
| kugou | `-qr` | `token=...; userid=...; t1=...` + `device` + `isLite=true` |
| qq | `-qr -p qq` | `p_skey=...; uin=...`（手机 QQ 扫码） |
| netease | `-qr -p netease` | `NetsiteMusicToken=...; NeteaseCloudMusicToken=...`（网易云 App 扫码） |

酷狗扫码额外写 `isLite: true` 和 `device`（概念版 + 设备身份）。即使发短信失败，设备身份也会落盘 —— 因为下一步用验证码登录必须用同一个设备。

终端二维码：不带 `-qr-file` 时直接渲染块字符（█ ▀ ▄）；带 `-qr-file` 时写文件（酷狗/QQ 写 PNG，网易云写文本），终端不再渲染。
