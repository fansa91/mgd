# 各平台接口实测报告

> 记录时间：2026-11-28
> 测试环境：Ubuntu 24.04 ECS（2 vCPU / 3.8GB），出口 IP `36.133.197.181`（阿里云）
> 所有结论均为**本机实测**，非文档推断。

---

## 总览：免登录可用音质

| 平台 | 128k | 320k | FLAC | M4A/AAC | WAV | 说明 |
|---|---|---|---|---|---|---|
| **酷我 kuwo** | ✅ | ✅ | ✅ **Hi-Res 2000k** | ❌ | ❌ | 免登录可拿 2000k FLAC（`hi-res` 档）；`flac`/`lossless` 档被服务端降级 |
| **咪咕 migu** | ✅ | ❌* | ❌* | ❌ | ❌ | *h5v2.4 免登录全 tone 降级到 128k；高音质需登录（pacmtoken） |
| **酷狗 kugou** | ✅ | ❌ | ❌ | ❌ | ❌ | 高音质（320k/FLAC）在本机云 IP 被风控拦截 |
| **汽水 soda** | ✅ | ❌ | ❌ | ⚠️ AAC/M4A | ❌ | 免登录可取 AAC/M4A 链接；搜索接口在本环境返回空 |
| **网易云 netease** | ❌ | ❌ | ❌ | ❌ | ❌ | 必须登录（QR/SMS） |
| **QQ 音乐 qq** | ❌ | ❌ | ❌ | ❌ | ❌ | 必须登录；VIP 曲目需 VIP 权限 |

**结论**：**酷我**是唯一免登录能拿到 FLAC（Hi-Res 2000k）的平台。咪咕免登录只有 128k MP3，高音质需登录。

---

## 一、酷我（KuWo）

### 搜索 ✅ 免登录、免 secret

```
GET http://search.kuwo.cn/r.s?client=kt&all=<urlencoded>&pn=0&rn=30
    &uid=794762570&ver=kwplayer_ar_9.2.2.1&vipver=1&show_copyright_off=1&newver=1
    &ft=music&cluster=0&strategy=2012&encoding=utf8&rformat=json&vermerge=1&mobi=1&issubtitle=1
Referer: http://www.kuwo.cn/
```

响应关键字段：

| 字段 | 说明 |
|---|---|
| `abslist[].MUSICRID` | 歌曲 ID，格式 `MUSIC_228908`（去掉前缀即 rid） |
| `abslist[].N_MINFO` | 全部可用码率，如 `level:ff,bitrate:2000,format:flac` |
| `abslist[].MINFO` | 常用码率子集 |
| `abslist[].name` / `artist` / `album` | 标题 / 歌手 / 专辑 |

### 取链接 ✅ 免登录、免加密，只需伪装 IP

```
GET https://mobi.kuwo.cn/mobi.s
  ?f=web
  &source=kwplayercar_ar_6.0.0.9_B_jiakong_vh.apk
  &from=PC
  &type=convert_url_with_sign
  &br=<码率>
  &rid=<rid>
  &user=C_APK_guanwang_<纳秒><6位随机>

Headers:
  Referer: https://www.kuwo.cn/
  X-Forwarded-For: <随机国内 IP>     ← 云服务器必需
  X-Real-IP:      <同一个 IP>
```

响应：`{"code":200,"data":{"url":"...","bitrate":320,"format":"mp3","duration":269}}`

#### br 取值矩阵（实测）

| br | bitrate | format | 可用 | 实测文件 |
|---|---|---|---|---|
| `128kmp3` | 128 | mp3 | ✅ | — |
| `320kmp3` | 320 | mp3 | ✅ | 10.83 MB，`MPEG ADTS 320 kbps` |
| `2000kflac` | 2000 | flac | ✅ | **55.43 MB，`FLAC 24 bit stereo 44.1 kHz`** |
| `1000kape` | 2000 | flac | ✅ | 同 flac |
| `192kogg` | 192 | ogg | ✅ | — |
| `flac` | 48 | aac | ⚠️ 降级 | 不带码率前缀会降级成 48k aac |
| `320kflac` | 48 | aac | ⚠️ 降级 | 同上 |
| `ape` | 48 | aac | ⚠️ 降级 | 同上 |
| `320kogg` | 48 | aac | ⚠️ 降级 | 同上 |

**必须检查响应里的 `data.bitrate` + `data.format`**，不能相信请求的 br。

### 已失效的路径

| 端点 | 状态 | 说明 |
|---|---|---|
| `www.kuwo.cn/api/www/search/*` | ❌ | 需要 `Secret` 头（`secret.js` 的 `h(v(f), f)`），云 IP 仍被 WAF 拦 |
| `www.kuwo.cn/api/v1/www/music/playUrl` | ❌ | 同上 |
| `nmobi.kuwo.cn/mobi.s` | ❌ 404 | 旧的 DES 加密接口已下线（参数 `q=<DES加密>`） |
| `antiserver.kuwo.cn/anti.s?type=convert_url` | ⚠️ | 只放行 128k；`format=flac` → `refuse request!`；`br=320kmp3` 返回的仍是 128k URL |

### 歌词

逐字格式。`http://newlyric.kuwo.cn/newlyric.lrc?user=12345,web,web,web&requester=localhost&req=1&rid=MUSIC_<rid>&lrcx=1`（base64 + XOR 混淆）；
回退 `http://m.kuwo.cn/newh5/singles/songinfoandlrc?musicId=<rid>`。

酷我逐字歌词格式：

```
[kuwo:127]
[ver:v1.0]
[ti:晴天]
[offset:0]
[00:01.23]<0,300,0>词<300,300,0>语
```

- `[kuwo:127]` = 偏移编码标记
- `<起始毫秒,时长毫秒,0>` = 逐字偏移
- 写进标签前要转成普通行级 LRC（去掉 `<...>` 与 `[kuwo:]`/`[ver:]`/`[by:]`）

---

## 二、咪咕（Migu）✅ 免登录 + 无损

### 搜索 ✅

```
GET http://pd.musicapp.migu.cn/MIGUM2.0/v1.0/content/search_all.do
  ?ua=Android_migu&version=5.0.1&text=<关键词>&pageNo=1&pageSize=10
  &searchSwitch={"song":0,"album":1,"singer":0,"tagSong":0,"mvSong":0,"songlist":0,"bestShow":1}
Referer: https://music.migu.cn/
```

实测「周杰伦 晴天」返回 20 条。

### 取链接 ✅ 免登录

music-lib 的 `migu.GetDownloadURLWithQuality` 直接可用，返回的 URL 形如：

```
https://freetyst.nf.migu.cn/public/product9th/product47/.../MP3_128_16_Stero/60054701923151339.mp3
  ?channelid=02&msisdn=<uuid>&Tim=<ms>&Key=<hash>&playSessionId=<uuid>&cdnParams=<hash>
```

URL 路径里直接标明档位：`MP3_128_16_Stero` / `MP3_320_16_Stero` / `flac`。

### 音质矩阵（实测下载验证）

| quality | 路径档位 | 实测文件 | 验证 |
|---|---|---|---|
| `standard` | `MP3_128_16_Stero` | 4.32 MB | `MPEG ADTS 128 kbps, 44.1 kHz` |
| `high` | `MP3_320_16_Stero` | 10.79 MB | `MPEG ADTS 320 kbps, 44.1 kHz` |
| `lossless` | `flac` | **31.53 MB** | `FLAC 16 bit stereo 44.1 kHz` |
| `higher` | — | ❌ `unsupported migu audio quality` | 不支持此档名 |
| `hires` | — | ❌ `unavailable for this song or account` | 咪咕没有 Hi-Res 档 |

---

## 三、汽水音乐（Soda / 汽水音乐）

⚠️ **music-lib v1.1.2 的默认路径在本环境返回空响应**，需换两个端点。

### 搜索 ⚠️ 需换端点

| 端点 | 结果 |
|---|---|
| `https://api.qishui.com/luna/search/track?...` | ❌ HTTP 200 但 **body 为空** |
| **`https://api.qishui.com/luna/search/all?...`** | ✅ **返回真实数据**（52733 字节） |

`search/all` 的响应结构与 `search/track` 完全相同：

```json
{
  "status_info": {...},
  "result_groups": [
    { "data": [ { "entity": { "track": { "id": "7711446756395255843", "name": "晴天（杰伦）", ... } } } ] }
  ],
  "extra": { "query_intention_type": "music_related" }
}
```

实测「周杰伦 晴天」返回 6 条。

需要的公共参数（模拟安卓客户端）：

```
device_platform=android & os=android & ssmix=a
cdid=46556f98-1720-4248-83da-62b74b60b46a & channel=xiaomi_8478_64
aid=8478 & app_name=luna & version_code=100198030 & version_name=19.8.0
device_type=ABR-AL80 & device_brand=HUAWEI & device_model=ABR-AL80
os_api=35 & os_version=15 & ac=wifi & resolution=1080*1920 & dpi=480
language=zh & tz_name=Asia/Shanghai & tz_offset=28800
package=com.luna.music & luna_apk_type=normal_apk & luna_first_launch_apk_type=normal_apk
iid=2204957404569386 & device_id=2204957404565290
_rticket=<毫秒时间戳>
```

UA：`com.luna.music/100198030 (Linux; U; Android 15; zh_CN_#Hans; ABR-AL80; Build/V417IR;tt-ok/3.12.13.19)`

### 取链接 ⚠️ 需换端点

| 端点 | 结果 |
|---|---|
| `https://api.qishui.com/luna/pc/track_v2?track_id=<id>&media_type=track&aid=386088&device_platform=web&channel=pc_web` | ❌ HTTP 200 但 body 为空 |
| **`https://beta-luna.douyin.com/luna/h5/seo_track?track_id=<id>&device_platform=web`** | ✅ **返回三档音质** |

**注意响应是嵌套的 JSON 字符串**，需要二次解析：

```json
{
  "status_info": {...},
  "lyric": {...},
  "seo_track": {...},
  "track_player": "{\"video_model\":{\"video_list\":\"[{\\\"main_url\\\":...}]\", ...}}",  ← 字符串
  "comments": [...],
  "artist_tracks": [...],
  "chart_tracks": [...]
}
```

解析链：`d["track_player"]` → `json.loads` → `["video_model"]` → `json.loads` → `["video_list"]` → `json.loads` → 数组。

### 音质矩阵（实测下载验证）

| quality | codec | bitrate | size | 实测文件 |
|---|---|---|---|---|
| medium | aac | 65 kbps | 1.42 MB | `ISO Media, Apple iTunes ALAC/AAC-LC (.M4A) Audio` |
| higher | aac | 129 kbps | 2.80 MB | 同上 |
| highest | aac | 257 kbps | 5.57 MB | 同上 |

**汽水的天花板是 257k AAC，没有 FLAC**。音频走抖音 CDN（`*.douyinvod.com`），格式统一为 M4A/AAC。

`video_meta` 字段：

```json
{
  "quality": "highest", "vtype": "m4a", "bitrate": 257519,
  "codec_type": "aac", "size": 5566310,
  "real_bitrate": 257519, "audio_sample_rate": "44100"
}
```

---

## 四、QQ 音乐

### 扫码登录 ✅（本次首次打通）

之前失败的两个原因，都由 `github.com/guohuiyuan/music-lib` 解决：

| 项 | 旧实现（失败） | music-lib（可用） |
|---|---|---|
| 域名 | `ssl.ptlogin2.qq.com` | **`xui.ptlogin2.qq.com`** |
| 预热 | 无 | 先 GET `cgi-bin/xlogin` |
| cookie | 手拼 qrsig | cookie jar + `pt_login_sig` |
| IP | 真实 IP | 伪装国内 IP |

端点：
- 二维码：`GET https://xui.ptlogin2.qq.com/ssl/ptqrshow?appid=716027609&e=2&l=M&s=3&d=72&v=4&t=<rand>&daid=383&pt_3rd_aid=100497308&u1=https://graph.qq.com/oauth2.0/login_jump`
- 轮询：`GET https://xui.ptlogin2.qq.com/ssl/ptqrlogin?...&ptqrtoken=<hash33(qrsig)>&login_sig=<sig>&pt_js_version=c1987b96&js_ver=26071711`
- 扫码方：**手机 QQ**（不是 QQ 音乐 App）

**`ptqrtoken` 必须 = `hash33(qrsig)`**（33 进制 djb 哈希，`seed=5381; seed=seed*33+byte; & 0x7fffffff`）。写死常量会让轮询永远返回空。

### 搜索 ✅ 免登录

```
GET http://c.y.qq.com/soso/fcgi-bin/search_for_qq_cp?w=<关键词>&format=json&p=1&n=10
Referer: https://y.qq.com/
```

响应 `data.song.list[]` 含 `songmid`、`songname`、`albumname`、`interval`、以及关键的付费标记：

| 字段 | 含义 | 实测可下性 |
|---|---|---|
| `pay.paydownload` | 需付费下载 | `0` = 免费可下 |
| `pay.payplay` | 需 VIP 播放 | `0` = 可试听 |
| `pay.paytrackprice` | 价格（积分） | `200` = 付费曲 |

### 取链接 ✅ 需登录

vkey 请求（`music.vkey.GetVkey` / `UrlGetVkey`），filename 前缀决定档位：

| 前缀 | 档位 |
|---|---|
| `M500` | 128k mp3 |
| `M800` | 320k mp3 |
| `F000` | FLAC |
| `O801` | 640k ogg |
| `AI00` | 臻品母带 flac（VIP） |
| `Q000` / `Q001` | 全景声（VIP） |

**必须带 cookie 里的真实 uin**（`musicid` 或 `uin`），写成 `0` 会被判无权限。

**Auto 模式**（`GetDownloadURL`，不指定 quality）一次性请求所有档位，服务端按账号权限决定哪些 purl 非空，客户端取第一个非空的。

#### 免费 vs 付费实测对照

| 歌曲 | paydownload | payplay | 结果 | 实际档位 |
|---|---|---|---|---|
| 起风了 (2019圣所2.0巡演) | 0 免费 | 0 | ✅ | `M500` = 128k |
| 起风了 (Live 抒情版) | 0 免费 | 0 | ✅ | **`O801` = 640k ogg** |
| 起风了 (吴青峰) | 1 付费 | 0 | ✅ | **`O801` = 640k ogg** |
| 起风了 (旧版) | 1 付费 | 1 VIP | ❌ | — |
| 晴天 (周杰伦) | 1 付费 | 1 VIP | ❌ | — |

**规律**：
- 免费曲 → ✅ 能下，Auto 自动挑最高档（可达 640k ogg）
- 付费但可试听（`payplay=0`）→ ✅ 能下
- VIP 曲（`payplay=1`）→ ❌ `no valid download url found or vip required`

**逐曲版权限制**，不是账号级限制。

### 已失效 / 被拦

| 端点 | 状态 |
|---|---|
| `ssl.ptlogin2.qq.com/ptqrlogin`（旧域名） | ❌ 完整参数集 HTTP 403 空 body；简化参数返回 `ptuiCB('7')` 参数错误，随后连简化参数也被封 |
| `ptqrlogin` 未扫码时 | 返回空 body（正常，非错误） |

---

## 五、网易云音乐

### 扫码登录 ✅

**端点域名必须是 `interface.music.163.com`**（不是 `music.163.com`）+ 伪装国内 IP，否则撞 `8821`「请切换其他登录方式或升级新版本再试」。

| 用途 | 端点 |
|---|---|
| 申请 unikey | `POST https://interface.music.163.com/api/login/qrcode/unikey`（form: `type=3`） |
| 扫码地址 | `https://music.163.com/login?codekey=<unikey>` |
| 轮询 | `POST https://interface.music.163.com/api/login/qrcode/client/login`（form: `key=<unikey>&type=3`） |
| 刷新 | `POST https://interface.music.163.com/api/login/token/refresh` |

状态码：`801` 等待扫码 / `800` 二维码不存在或过期 / `200` 成功。

### 短信验证码登录 ✅（免 weapi 加密）

| 用途 | 端点 | body |
|---|---|---|
| 检查号码 | `POST /api/cellphone/existence/check` | `cellphone=<ph>&countrycode=86` |
| 发验证码 | `POST /api/sms/captcha/sent` | `ctcode=86&secrete=music_middleuser_pclogin&cellphone=<ph>` |
| 校验验证码 | `POST /api/sms/captcha/verify` | `ctcode=86&cellphone=<ph>&captcha=<code>` |
| 登录 | `POST /api/w/login/cellphone` | `type=1&https=true&phone=<ph>&countrycode=86&captcha=<code>&remember=true` |

全部**明文 form**（`application/x-www-form-urlencoded` + 浏览器 UA + Referer），**无需 weapi 加密**。

⚠️ `existence/check` 的 `exist` 字段实测为 **-1**，不是「未注册」语义；应以 `code==200` 为准。

登录成功 Cookie 含 `MUSIC_U`（用户标识）、`NMTID`、`__remember_me`。多账号时整条替换，不能合并（会串号）。

### 音质矩阵（实测）

| quality | 无 cookie | 有 cookie | 实测文件 |
|---|---|---|---|
| `standard` (128k) | ✅ | ✅ | 4.33 MB，`MPEG ADTS 128 kbps` |
| `higher` (192k) | ✅ | ✅ | 6.50 MB，`MPEG ADTS 192 kbps` |
| `high` (320k) | ❌ `exhigh is unavailable` | ✅ | — |
| `lossless` | ❌ | ❌（账号非 VIP） | — |
| `hires` / `jymaster` | ❌ | ❌ | — |

### 搜索 ⚠️

music-lib 的 eapi 搜索（`POST http://music.163.com/api/local/forward`，参数 `eparams=<eapi加密>`）在本环境返回 **HTTP 502**（与 cookie 无关）。
可用替代：内置客户端的 `GET https://music.163.com/api/search/get?s=<kw>&type=1&limit=30&offset=0`（稳定）。

---

## 六、酷狗音乐

已验证可用，详见 `kugou-music-api-go` 技能。要点：

- 扫码登录：`https://login-user.kugou.com/v2/qrcode`（appid 3116 概念版）+ `v2/get_userinfo_qrcode`
- **二维码 appid 必须与 token 所属平台一致**（概念版 3116 / 标准版 1005），混用报 `error_code 20018`
- 明文 320k：`/tracker/v5/url` + `need_ogg=1` → Ogg Vorbis 320k
- **该请求不能加 `x-router` 头**，否则签名校验失败
- 设备身份（dfid/guid/mid）必须与发码时一致

---

## 七、云 IP 风控总结

本机出口 IP `36.133.197.181`（阿里云）。各平台风控表现：

| 平台 | 表现 | 绕过方法 |
|---|---|---|
| 酷我 | `www.kuwo.cn` 系列 illegal | 换 `mobi.kuwo.cn` + 伪装 IP |
| 咪咕 | 无 | — |
| 汽水 | `search/track` / `track_v2` 空 body | 换 `search/all` + `seo_track` |
| 网易云 | 扫码 `8821` | 换 `interface.` 域名 + 伪装 IP |
| QQ | `ptqrlogin` 403 空 | 换 `xui.` 域名 + 预热 + 伪装 IP |

**伪装 IP 的实现**（`X-Forwarded-For` + `X-Real-IP`）：

```go
prefixes := [][2]int{
    {116, 255}, {116, 228}, {218, 192}, {124, 0}, {14, 132},
    {183, 14}, {58, 14}, {113, 116}, {120, 230},
}
ip := fmt.Sprintf("%d.%d.%d.%d", p[0], p[1], rand.Intn(254)+1, rand.Intn(254)+1)
```

这是**绕过风控的通用手段**，不限于某个平台。

---

## 参考实现

| 项目 | 用途 |
|---|---|
| `github.com/guohuiyuan/music-lib` v1.1.2 | 主要参考：多平台搜索/取链接/扫码登录/歌词，含 IP 伪装工具 |
| `github.com/guohuiyuan/go-music-dl` | music-lib 的上层项目（6.8k stars） |
| `github.com/marsfans/python-getkey` | 酷我的 DES 接口（已失效）与 `secret.js`（`www.kuwo.cn` 用） |
| `github.com/lyswhut/lx-music-desktop` | `src/renderer/utils/musicSdk/kw/` —— 酷我 `search.kuwo.cn/r.s` 端点来源 |
| `github.com/L-1124/QQMusicApi` | QQ 音乐 ptlogin2 方案与 zzc 签名 |
| `github.com/NeteaseCloudMusicApiEnhanced/api-enhanced` | 网易云二维码/短信登录模块 |

---

## 免责声明

本报告仅供学习研究。音频版权归原作者及权利人所有，请勿用于商业用途或侵权传播。
