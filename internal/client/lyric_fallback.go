package client

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ---------------------------------------------------------------------------
// 歌词多源回退
//
// 单平台歌词接口经常拿不到歌词（版权下架、地区限制、接口抖动），
// 或者拿到的歌词元数据对不上（同一首歌在酷狗可能叫「晴天 (DJ 阿若版)」）。
// 因此在这里按「首选平台顺序」依次尝试：
//
//   - 第一个平台用 song.ID 精确匹配（命中率最高，但 ID 不一定跨平台可用）；
//   - 后续平台用「歌名 歌手」关键词搜索，挑一首标题/歌手/时长最像的再取歌词。
//
// 任一来源拿到非空歌词即返回；单平台失败只记录不中断，
// 全部失败时返回聚合错误，便于排查「为什么六个平台都没歌词」。
// ---------------------------------------------------------------------------

// lyricPlatformGap 是两次平台调用之间的间隔：
// 各平台歌词接口对连续请求敏感，密集调用容易触发限流/空响应。
var lyricPlatformGap = 300 * time.Millisecond

// defaultLyricOrder 是 order 为空时的回退顺序。
// 酷狗歌词库最全且常带翻译放最前；网易云/QQ 覆盖率高次之；
// 酷我/咪咕/汽水兜底（后三者不少歌没有歌词）。
var defaultLyricOrder = []string{"kugou", "netease", "qq", "kuwo", "migu", "soda"}

// lyricFallbackPlatforms 是支持歌词回退的平台集合，与 MusicLib 的 6 个平台一致。
var lyricFallbackPlatforms = map[string]bool{
	"kugou":   true,
	"kuwo":    true,
	"migu":    true,
	"soda":    true,
	"netease": true,
	"qq":      true,
}

// LyricSource 描述一次歌词来源：平台标识与该平台取到的歌词文本。
type LyricSource struct {
	// Platform 是平台标识（kugou/netease/qq/kuwo/migu/soda）。
	Platform string
	// Text 是取到的歌词文本（纯 LRC），失败时为空。
	Text string
}

// lyricAttempt 记录一次平台尝试的结果，用于聚合错误信息。
type lyricAttempt struct {
	Platform string
	Err      error
}

// lyricSourceProvider 把「按平台取歌词」抽象成两步可替换操作。
// 生产实现走 music-lib；测试换成假实现后即可完全脱离真实网络。
type lyricSourceProvider interface {
	// ByID 在 platform 上用歌曲 ID 精确匹配取歌词。
	ByID(platform string, song *Song) (LyricSource, error)
	// Search 在 platform 上按关键词搜索，返回候选歌曲（可直接交给 ByID）。
	Search(platform, keyword string) ([]Song, error)
}

// currentLyricProvider 是当前生效的歌词来源实现。
// 通过 withLyricProvider 临时替换（测试注入假实现用）。
var (
	lyricProviderMu      sync.RWMutex
	currentLyricProvider lyricSourceProvider = &musicLibLyricProvider{}
)

// withLyricProvider 临时替换歌词来源实现，返回恢复函数。
// 测试用它注入假实现，避免打真实网络；并发调用时读写都加锁。
func withLyricProvider(p lyricSourceProvider) (restore func()) {
	lyricProviderMu.Lock()
	old := currentLyricProvider
	currentLyricProvider = p
	lyricProviderMu.Unlock()
	return func() {
		lyricProviderMu.Lock()
		currentLyricProvider = old
		lyricProviderMu.Unlock()
	}
}

// currentLyricSourceProvider 读取当前歌词来源实现。
func currentLyricSourceProvider() lyricSourceProvider {
	lyricProviderMu.RLock()
	defer lyricProviderMu.RUnlock()
	return currentLyricProvider
}

// musicLibLyricProvider 是生产实现：每个平台复用一个 MusicLib（无 cookie，公开接口免登录）。
// 复用同一个客户端有额外好处：Search 的候选会进 songCache，
// 后续 ByID 能拿到完整元数据（Extra 里的 rid / songmid / content_id 等），
// 各平台的 GetLyrics 对这些字段是可选优先使用的。
type musicLibLyricProvider struct {
	mu   sync.Mutex
	libs map[string]*MusicLib
}

// lib 取出（或创建）某个平台的客户端。
func (p *musicLibLyricProvider) lib(platform string) *MusicLib {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.libs == nil {
		p.libs = make(map[string]*MusicLib)
	}
	lib, ok := p.libs[platform]
	if !ok {
		lib = NewMusicLib(platform, "", "")
		p.libs[platform] = lib
	}
	return lib
}

// ByID 用歌曲 ID 精确匹配歌词。
func (p *musicLibLyricProvider) ByID(platform string, song *Song) (LyricSource, error) {
	text, err := p.lib(platform).GetLyrics(song)
	if err != nil {
		return LyricSource{Platform: platform}, err
	}
	return LyricSource{Platform: platform, Text: text}, nil
}

// Search 在平台上按关键词搜索歌曲。
func (p *musicLibLyricProvider) Search(platform, keyword string) ([]Song, error) {
	return p.lib(platform).Search(keyword)
}

// ---------------------------------------------------------------------------
// 回退主流程

// FetchLyricMultiSource 跨平台取歌词：按 order 依次尝试，任一来源拿到非空歌词即返回。
//
// song 是目标歌曲；order 是首选平台顺序（为空时用 defaultLyricOrder）。
// 第一个平台先用 song.ID 精确匹配，失败再走关键词；后续平台只走关键词。
func FetchLyricMultiSource(song *Song, order []string) (*LyricResult, error) {
	if song == nil {
		return nil, errors.New("歌词多源回退: 歌曲为空")
	}
	platforms := normalizeLyricOrder(order)
	if len(platforms) == 0 {
		return nil, errors.New("歌词多源回退: 没有可尝试的平台")
	}

	attempts := make([]lyricAttempt, 0, len(platforms))
	for i, platform := range platforms {
		// 平台间留间隔，避免限流；第一次调用前面没有请求，不需要等待。
		if i > 0 && lyricPlatformGap > 0 {
			time.Sleep(lyricPlatformGap)
		}
		// ID 精确匹配只在第一个平台试：song.ID 是原平台的标识（酷狗 hash、
		// 网易云 id），换平台后不通用，硬试只会拿到错的歌词或白白多一次请求。
		// 所以 i==0 时优先按 ID 取，其他平台一律走关键词搜索。
		text, err := fetchLyricFromPlatform(song, platform, i == 0)
		if err == nil && strings.TrimSpace(text) != "" {
			return &LyricResult{Lyrics: text, Source: platform}, nil
		}
		// 单平台失败只记录不中断：后面的平台可能就有这首的歌词。
		attempts = append(attempts, lyricAttempt{Platform: platform, Err: err})
	}
	return nil, aggregateLyricErrors(song, attempts)
}

// fetchLyricFromPlatform 从单个平台取歌词。
// exact 为 true 时先用 song.ID 精确匹配（第一个平台），失败再退回关键词匹配。
func fetchLyricFromPlatform(song *Song, platform string, exact bool) (string, error) {
	name := lyricPlatformName(platform)
	provider := currentLyricSourceProvider()

	// 第一步：按 ID 精确匹配（命中率最高）。失败只记下原因，继续走关键词。
	var idErr error
	if exact && strings.TrimSpace(song.ID) != "" {
		src, err := provider.ByID(platform, song)
		switch {
		case err == nil && strings.TrimSpace(src.Text) != "":
			return src.Text, nil
		case err != nil:
			idErr = err
		default:
			idErr = errors.New("歌词为空")
		}
	}

	keyword := lyricFallbackKeyword(song)
	if keyword == "" {
		if idErr != nil {
			return "", fmt.Errorf("%s: %v（且缺少搜索关键词）", name, idErr)
		}
		return "", fmt.Errorf("%s: 缺少搜索关键词（歌名和歌手都为空）", name)
	}

	// 第二步：按「歌名 歌手」关键词搜索，挑最像的一首再取歌词。
	candidates, err := provider.Search(platform, keyword)
	if err != nil {
		if idErr != nil {
			return "", fmt.Errorf("%s: ID 精确匹配失败(%v)，关键词搜索也失败(%v)", name, idErr, err)
		}
		return "", fmt.Errorf("%s: 关键词搜索失败: %v", name, err)
	}
	if idErr != nil {
		// 精确匹配失败时把原因带进聚合错误，排查更有用。
		return "", fmt.Errorf("%s: ID 精确匹配失败(%v)，关键词也未找到匹配歌曲", name, idErr)
	}

	picked := pickLyricSong(song, candidates)
	if picked == nil {
		return "", fmt.Errorf("%s: 关键词未匹配到歌曲", name)
	}
	src, err := provider.ByID(platform, picked)
	if err != nil {
		return "", fmt.Errorf("%s: %v", name, err)
	}
	text := strings.TrimSpace(src.Text)
	if text == "" {
		return "", fmt.Errorf("%s: 歌词为空", name)
	}
	return text, nil
}

// aggregateLyricErrors 汇总每个平台试过什么，全部失败时返回。
func aggregateLyricErrors(song *Song, attempts []lyricAttempt) error {
	if len(attempts) == 0 {
		return fmt.Errorf("歌词多源回退: 「%s - %s」没有可尝试的平台", song.Title, song.Artist)
	}
	parts := make([]string, 0, len(attempts))
	for _, a := range attempts {
		reason := "未返回歌词"
		if a.Err != nil {
			reason = a.Err.Error()
		}
		parts = append(parts, reason)
	}
	return fmt.Errorf("歌词多源回退失败「%s - %s」: %s", song.Title, song.Artist, strings.Join(parts, "; "))
}

// lyricFallbackKeyword 生成关键词搜索用的关键词。
// 实测「歌名 歌手」在各平台的召回都还可以。
func lyricFallbackKeyword(song *Song) string {
	return strings.TrimSpace(song.Title + " " + song.Artist)
}

// normalizeLyricOrder 清洗平台列表：去空白、去重、剔除未知平台，保留调用方给的优先级。
// 传入空列表（或全非法）时退回默认顺序。
func normalizeLyricOrder(order []string) []string {
	if len(order) == 0 {
		order = defaultLyricOrder
	}
	out := dedupeLyricPlatforms(order)
	if len(out) == 0 {
		out = dedupeLyricPlatforms(defaultLyricOrder)
	}
	return out
}

// dedupeLyricPlatforms 过滤未知平台并去重，保持原顺序。
func dedupeLyricPlatforms(platforms []string) []string {
	seen := make(map[string]bool, len(platforms))
	out := make([]string, 0, len(platforms))
	for _, p := range platforms {
		p = strings.ToLower(strings.TrimSpace(p))
		if !lyricFallbackPlatforms[p] || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

// lyricPlatformNames 是平台标识到中文名的映射（与 MusicLib.Name 一致，便于错误阅读）。
var lyricPlatformNames = map[string]string{
	"kugou":   "酷狗音乐",
	"kuwo":    "酷我音乐",
	"migu":    "咪咕音乐",
	"soda":    "汽水音乐",
	"netease": "网易云音乐",
	"qq":      "QQ音乐",
}

// lyricPlatformName 返回平台中文名，未知平台原样返回。
func lyricPlatformName(platform string) string {
	if name, ok := lyricPlatformNames[platform]; ok {
		return name
	}
	return platform
}

// ---------------------------------------------------------------------------
// 候选匹配：跨平台同一首歌的歌名/歌手写法经常不一致

// lyricTitleSimThreshold 是标题相似度阈值：低于它宁可跳过也不乱取歌词
// （取错歌词比没有歌词更糟）。
const lyricTitleSimThreshold = 0.6

// lyricDurationTolerance 是跨平台匹配允许的最大时长差（秒）。
// 超过基本就是 DJ 版/现场版/翻唱，直接跳过。
const lyricDurationTolerance = 15

var (
	// lyricBracketRe 匹配「(DJ 阿若版)」「（翻唱：XXX）」这类版本标注括号段。
	lyricBracketRe = regexp.MustCompile(`[\(\[（【][^\)\]）】]*[\)\]）】]`)
	// lyricFeatRe 匹配 feat./ft. 嘉宾标注。
	lyricFeatRe = regexp.MustCompile(`(?i)\b(feat|ft)\.?\s*[^-–—]*`)
	// lyricDashRe 把各种连字符/下划线统一成空格，让「A - B」与「A B」可比。
	lyricDashRe = regexp.MustCompile(`[-–—_·]+`)
	// lyricPunctRe 去掉中英文标点，避免「平凡之路?」与「平凡之路」被判为不同。
	// 只覆盖标点区（ASCII 符号 + CJK 符号区 U+3000-U+303F），不动汉字与字母数字。
	lyricPunctRe = regexp.MustCompile(`[!-/:-@\[-` + "`" + `{-~　-〿]`)
	// lyricSpaceRe 压缩连续空白。
	lyricSpaceRe = regexp.MustCompile(`\s+`)
	// lyricArtistSplitRe 拆分多歌手字段（"A/B"、"A、B"、"A feat. B"）。
	lyricArtistSplitRe = regexp.MustCompile(`[/&,、|]|\b(feat|ft)\.?`)
)

// normalizeTitle 归一化歌名/歌手文本，便于跨平台比较：
// 小写、去括号版本标注、去 feat. 嘉宾、连字符转空格、去标点、压缩空白。
// lyricSplitRe first match：把「歌名 - 版本标注」从主标题里切掉，
// 处理「告白气球 - 翻唱：张三」→「告白气球」。
// unicode 的连字符/破折号/全角空格。
var lyricTailRe = regexp.MustCompile(`[-–—_·]+\s+`)

// lyricVersionWords 是常见版本/翻唱标注词。命中其一就把该段视为
// 版本后缀而不是歌名的一部分（"平凡之路 - 朴树" 里 "朴树" 是歌手名，
// 不能切；"平凡之路 - Live" 里 Live 是版本，要切）。
// 故意不用 \b 另一端：\b 对 CJK 字符不生效（"翻唱："里的「：」不是词边界），
// 中文要按「前后是否为字母数字」判断才能可靠截断。
var lyricVersionWords = regexp.MustCompile(`(?i)\b(live|dj|remix|cover|karaoke|remaster|deluxe|explicit|acoustic)\b|翻唱|现场|伴奏|纯音乐`)

func normalizeTitle(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = lyricBracketRe.ReplaceAllString(s, " ")
	s = lyricFeatRe.ReplaceAllString(s, " ")
	// 主标题 - 版本标注：只在 dash 后跟的是版本词时才切，避免误伤
	// 「歌名 - 歌手」这种合法标题。
	if loc := lyricTailRe.FindStringIndex(s); loc != nil {
		tail := s[loc[0]:]
		if lyricVersionWords.MatchString(tail) {
			s = s[:loc[0]]
		}
	}
	s = lyricDashRe.ReplaceAllString(s, " ")
	s = lyricPunctRe.ReplaceAllString(s, "")
	s = lyricSpaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

// similarEnough 判断两个歌名（或人名）是否大致相同。
// 归一化后相等或一方包含另一方即算相同；否则用编辑距离相似度兜底
// （容忍错别字和简繁/中英混排差异）。
func similarEnough(a, b string) bool {
	na, nb := normalizeTitle(a), normalizeTitle(b)
	if na == "" || nb == "" {
		// 一边没有信息时不猜：两边都空视为相同，一边空则不同。
		return na == nb
	}
	if na == nb {
		return true
	}
	if strings.Contains(na, nb) || strings.Contains(nb, na) {
		// 「平凡之路 周杰伦」与「平凡之路」这类后缀差异
		return true
	}
	maxLen := len([]rune(na))
	if l := len([]rune(nb)); l > maxLen {
		maxLen = l
	}
	if maxLen == 0 {
		return true
	}
	ratio := float64(maxLen-levenshteinRunes(na, nb)) / float64(maxLen)
	return ratio >= lyricTitleSimThreshold
}

// artistsSimilar 判断两个歌手字段是否指同一人（群）。
// 拆成单个歌手逐一比较，避免「朴树/张亚东」与「张亚东」被否定。
func artistsSimilar(a, b string) bool {
	ta, tb := splitArtistTokens(a), splitArtistTokens(b)
	if len(ta) == 0 || len(tb) == 0 {
		// 双方都缺歌手信息时不因歌手否决；只有一方缺则交给标题判断。
		return len(ta) == len(tb)
	}
	for _, x := range ta {
		for _, y := range tb {
			if similarEnough(x, y) {
				return true
			}
		}
	}
	return false
}

// splitArtistTokens 把歌手字段拆成归一化后的单个歌手列表。
func splitArtistTokens(s string) []string {
	parts := lyricArtistSplitRe.Split(s, -1)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = normalizeTitle(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// durationClose 判断两首歌曲时长是否足够接近；
// 一方时长未知（<=0）时不否决，交给标题/歌手判断。
func durationClose(a, b int) bool {
	if a <= 0 || b <= 0 {
		return true
	}
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	return diff <= lyricDurationTolerance
}

// pickLyricSong 从候选里挑出与目标歌曲最匹配的一首（按标题/歌手/时长）。
func pickLyricSong(target *Song, candidates []Song) *Song {
	for i := range candidates {
		c := &candidates[i]
		if durationClose(target.Duration, c.Duration) &&
			similarEnough(target.Title, c.Title) &&
			artistsSimilar(target.Artist, c.Artist) {
			return c
		}
	}
	return nil
}

// levenshteinRunes 计算两个字符串的编辑距离（按 rune，中文友好）。
func levenshteinRunes(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}
