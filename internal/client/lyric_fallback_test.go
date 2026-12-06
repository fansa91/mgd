package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

// ---------------------------------------------------------------------------
// 测试的网络隔离策略
//
// FetchLyricMultiSource(song, order) 的签名固定，不能加 http client / baseURL 参数，
// 因此 lyric_fallback.go 把「按平台取歌词」抽象成 lyricSourceProvider 接口，
// 并让全局持有可替换实例（withLyricProvider 恢复原值）。测试借此注入假实现，
// 完全不触真实网络：
//
//   - fakeLyricProvider：脚本化假来源（不发起任何请求）；
//   - fakeServerProvider：真的发 HTTP 请求，但只打 httptest.Server ——
//     用于验证回退编排在真实网络栈下的行为（第一个平台失败 → 第二个平台成功）。
// ---------------------------------------------------------------------------

// fakeLyricProvider 是脚本化假歌词来源：按平台预置 ByID 的歌词/错误、Search 的候选。
// ByID 的查找顺序：candidateErr[歌曲ID] -> byIDErr[平台] -> byIDText[平台]。
type fakeLyricProvider struct {
	byIDText     map[string]string // 平台 -> ByID 返回的歌词
	byIDErr      map[string]error  // 平台 -> ByID 返回的错误
	candidateErr map[string]error  // 歌曲 ID -> ByID 返回的错误（优先，用于模拟「搜到了却拿不到歌词」）
	searchSongs  map[string][]Song // 平台 -> 关键词搜索候选
	searchErr    map[string]error  // 平台 -> 关键词搜索错误
	searchCalls  atomic.Value      // []string，按顺序记录 Search 的平台
	byIDCalls    atomic.Value      // []string，按顺序记录 ByID 的平台
}

func newFakeLyricProvider() *fakeLyricProvider {
	return &fakeLyricProvider{
		byIDText:     map[string]string{},
		byIDErr:      map[string]error{},
		candidateErr: map[string]error{},
		searchSongs:  map[string][]Song{},
		searchErr:    map[string]error{},
	}
}

func (f *fakeLyricProvider) ByID(platform string, song *Song) (LyricSource, error) {
	old, _ := f.byIDCalls.Load().([]string)
	f.byIDCalls.Store(append(old, platform))
	// 候选歌曲的专属错误优先（用于模拟「搜到了但该平台拿不到歌词」）。
	if err, ok := f.candidateErr[song.ID]; ok {
		return LyricSource{Platform: platform}, err
	}
	if err, ok := f.byIDErr[platform]; ok {
		return LyricSource{Platform: platform}, err
	}
	text, ok := f.byIDText[platform]
	if !ok {
		return LyricSource{Platform: platform}, fmt.Errorf("fake: %s 未预设歌词", platform)
	}
	return LyricSource{Platform: platform, Text: text}, nil
}

func (f *fakeLyricProvider) Search(platform, keyword string) ([]Song, error) {
	old, _ := f.searchCalls.Load().([]string)
	f.searchCalls.Store(append(old, platform))
	if err, ok := f.searchErr[platform]; ok {
		return nil, err
	}
	return f.searchSongs[platform], nil
}

func (f *fakeLyricProvider) searched() []string {
	v, _ := f.searchCalls.Load().([]string)
	return v
}

func (f *fakeLyricProvider) byIDs() []string {
	v, _ := f.byIDCalls.Load().([]string)
	return v
}

// installProvider 替换全局歌词来源并在测试结束后恢复。
func installProvider(t *testing.T, p lyricSourceProvider) {
	t.Helper()
	restore := withLyricProvider(p)
	t.Cleanup(restore)
}

// zeroLyricGap 把平台间间隔调成 0，避免测试被 sleep 拖慢。
func zeroLyricGap(t *testing.T) {
	t.Helper()
	orig := lyricPlatformGap
	lyricPlatformGap = 0
	t.Cleanup(func() { lyricPlatformGap = orig })
}

// ---------------------------------------------------------------------------
// 相似度工具

func TestLyricNormalizeTitleStripsVersionSuffixes(t *testing.T) {
	// 括号版本标注、feat.、连字符、下划线、标点、大小写都应被抹掉。
	cases := [][2]string{
		{"晴天 (DJ 阿若版)", "晴天"},
		{"告白气球 - 翻唱：张三", "告白气球"},
		{"平凡之路（Live）", "平凡之路"},
		{"稻香 feat. 周杰伦", "稻香"},
		{"Hello,  World!", "hello world"},
		{"A_B-C", "a b c"},
	}
	for _, c := range cases {
		if got := normalizeTitle(c[0]); got != normalizeTitle(c[1]) {
			t.Errorf("normalizeTitle(%q) = %q, want %q", c[0], got, normalizeTitle(c[1]))
		}
	}
}

func TestLyricSimilarEnough(t *testing.T) {
	same := [][2]string{
		{"晴天", "晴天"},
		{"晴天", "Sunny Day 晴天"},  // 后缀差异
		{"告白气球", "告白气球 (Live)"}, // 版本标注
		{"青花瓷", "青花磯"},          // 一字之差（编辑距离兜底）
	}
	for _, c := range same {
		if !similarEnough(c[0], c[1]) {
			t.Errorf("similarEnough(%q, %q) = false, want true", c[0], c[1])
		}
	}
	different := [][2]string{
		{"晴天", "雨天"},
		{"告白气球", "半岛铁盒"},
		{"", "晴天"}, // 一边没信息时不猜
	}
	for _, c := range different {
		if similarEnough(c[0], c[1]) {
			t.Errorf("similarEnough(%q, %q) = true, want false", c[0], c[1])
		}
	}
}

func TestLyricArtistsSimilarAndDurationClose(t *testing.T) {
	if !artistsSimilar("周杰伦", "周杰伦/方文山") {
		t.Error("artistsSimilar 应容忍共同歌手")
	}
	if artistsSimilar("周杰伦", "林俊杰") {
		t.Error("artistsSimilar 不应把不同歌手判成相同")
	}
	if !durationClose(200, 205) {
		t.Error("durationClose 5s 差应通过")
	}
	if durationClose(200, 230) {
		t.Error("durationClose 30s 差应被跳过（超过 15s 容差）")
	}
	if !durationClose(0, 300) {
		t.Error("时长未知时不应否决")
	}
}

func TestLyricPickLyricSongSkipsWrongDurationAndVariant(t *testing.T) {
	target := &Song{Title: "晴天", Artist: "周杰伦", Duration: 269}
	candidates := []Song{
		{ID: "live", Title: "晴天 (Live)", Artist: "周杰伦", Duration: 400}, // 时长差太多
		{ID: "other", Title: "七里香", Artist: "周杰伦", Duration: 269},      // 歌名不符
		{ID: "right", Title: "Sunny Day 晴天", Artist: "周杰伦", Duration: 271},
	}
	picked := pickLyricSong(target, candidates)
	if picked == nil || picked.ID != "right" {
		t.Fatalf("pickLyricSong = %+v, want ID=right", picked)
	}
	if pickLyricSong(target, nil) != nil {
		t.Error("空候选应返回 nil")
	}
}

// ---------------------------------------------------------------------------
// 平台顺序

func TestLyricDefaultOrderCoversAllPlatforms(t *testing.T) {
	order := normalizeLyricOrder(nil)
	if len(order) != len(lyricFallbackPlatforms) {
		t.Fatalf("默认顺序 %d 个平台, want %d", len(order), len(lyricFallbackPlatforms))
	}
	if len(lyricFallbackPlatforms) != 6 {
		t.Fatalf("歌词回退平台数 = %d, want 6", len(lyricFallbackPlatforms))
	}
	for _, p := range order {
		if !lyricFallbackPlatforms[p] {
			t.Errorf("默认顺序包含未知平台 %q", p)
		}
	}
}

func TestLyricNormalizeOrderDedupesAndFilters(t *testing.T) {
	got := normalizeLyricOrder([]string{"QQ", "qq", " bogus ", "kugou", ""})
	if want := "qq,kugou"; strings.Join(got, ",") != want {
		t.Fatalf("normalizeLyricOrder = %v, want %s", got, want)
	}
	// 全非法输入退回默认顺序
	got = normalizeLyricOrder([]string{"nope", ""})
	if len(got) != len(defaultLyricOrder) {
		t.Fatalf("全非法输入应退回默认顺序, got %v", got)
	}
}

func TestLyricPlatformName(t *testing.T) {
	if got := lyricPlatformName("netease"); got != "网易云音乐" {
		t.Errorf("lyricPlatformName(netease) = %q", got)
	}
	if got := lyricPlatformName("bogus"); got != "bogus" {
		t.Errorf("未知平台应原样返回, got %q", got)
	}
}

// ---------------------------------------------------------------------------
// 回退编排（脚本化假来源）

func TestLyricFallbackFirstPlatformExactHit(t *testing.T) {
	zeroLyricGap(t)
	fake := newFakeLyricProvider()
	fake.byIDText["kugou"] = "[00:00.00]晴天\n[00:12.00]故事的最后\n"
	installProvider(t, fake)

	song := &Song{ID: "kg-hash", Title: "晴天", Artist: "周杰伦", Duration: 269}
	res, err := FetchLyricMultiSource(song, []string{"kugou", "netease"})
	if err != nil {
		t.Fatalf("FetchLyricMultiSource error: %v", err)
	}
	if res.Source != "kugou" {
		t.Fatalf("res.Source = %q, want kugou", res.Source)
	}
	// 第一个平台 ID 精确命中后不应再发起任何搜索。
	if got := fake.searched(); len(got) != 0 {
		t.Fatalf("精确命中后不应搜索, got %v", got)
	}
	if got := fake.byIDs(); len(got) != 1 || got[0] != "kugou" {
		t.Fatalf("byIDs = %v, want [kugou]", got)
	}
}

func TestLyricFallbackFallsBackToSecondPlatform(t *testing.T) {
	zeroLyricGap(t)
	fake := newFakeLyricProvider()
	// kugou：ID 精确匹配失败，关键词也搜不到 → 彻底失败。
	fake.byIDErr["kugou"] = errors.New("kugou: 无版权歌词")
	// netease：搜到一首匹配的歌，取歌词成功。
	fake.searchSongs["netease"] = []Song{
		{ID: "ne-1", Title: "晴天", Artist: "周杰伦", Duration: 269},
	}
	fake.byIDText["netease"] = "[00:00.00]晴天\n[00:12.00]故事的最后\n"
	installProvider(t, fake)

	song := &Song{ID: "kg-id", Title: "晴天", Artist: "周杰伦", Duration: 269}
	res, err := FetchLyricMultiSource(song, []string{"kugou", "netease"})
	if err != nil {
		t.Fatalf("FetchLyricMultiSource error: %v", err)
	}
	if res.Source != "netease" {
		t.Fatalf("res.Source = %q, want netease", res.Source)
	}
	if !strings.Contains(res.Lyrics, "[00:12.00]") {
		t.Fatalf("歌词内容不对: %q", res.Lyrics)
	}
	// 回退应按 order 依次走：两个平台都搜过；kugou 只走了 ID 精确匹配
	//（空候选，没有再调 ByID），netease 是搜到后才再按 ID 取歌词。
	searched := fake.searched()
	if len(searched) != 2 || searched[0] != "kugou" || searched[1] != "netease" {
		t.Fatalf("搜索调用顺序 = %v", searched)
	}
	byIDs := fake.byIDs()
	if len(byIDs) != 2 || byIDs[0] != "kugou" || byIDs[1] != "netease" {
		t.Fatalf("ByID 调用顺序 = %v, want [kugou netease]", byIDs)
	}
}

func TestLyricFallbackSkipsNoisyCandidate(t *testing.T) {
	zeroLyricGap(t)
	fake := newFakeLyricProvider()
	// 搜到的第一首是 DJ 版（时长差太多），第二首才对。
	fake.searchSongs["qq"] = []Song{
		{ID: "dj", Title: "晴天 (DJ 阿若版)", Artist: "周杰伦", Duration: 180},
		{ID: "ok", Title: "晴天", Artist: "周杰伦", Duration: 270},
	}
	fake.byIDText["qq"] = "[00:00.00]晴天\n"
	installProvider(t, fake)

	song := &Song{ID: "qq-id", Title: "晴天", Artist: "周杰伦", Duration: 269}
	res, err := FetchLyricMultiSource(song, []string{"qq"})
	if err != nil {
		t.Fatalf("FetchLyricMultiSource error: %v", err)
	}
	if res.Source != "qq" || !strings.Contains(res.Lyrics, "晴天") {
		t.Fatalf("res = %+v", res)
	}
}

func TestLyricFallbackAllFailAggregatesErrors(t *testing.T) {
	zeroLyricGap(t)
	fake := newFakeLyricProvider()
	for _, p := range []string{"kugou", "netease", "qq"} {
		fake.byIDErr[p] = errors.New(p + ": 歌词接口 502")
		fake.searchErr[p] = errors.New(p + ": 搜索超时")
	}
	installProvider(t, fake)

	song := &Song{ID: "x", Title: "晴天", Artist: "周杰伦", Duration: 269}
	_, err := FetchLyricMultiSource(song, []string{"kugou", "netease", "qq"})
	if err == nil {
		t.Fatal("全部平台失败时应返回聚合错误")
	}
	msg := err.Error()
	for _, want := range []string{"晴天", "kugou", "netease", "qq"} {
		if !strings.Contains(msg, want) {
			t.Errorf("聚合错误未包含 %q: %v", want, err)
		}
	}
}

func TestLyricFallbackNilSong(t *testing.T) {
	if _, err := FetchLyricMultiSource(nil, nil); err == nil {
		t.Fatal("nil song 应报错")
	}
}

func TestLyricFallbackMissingKeyword(t *testing.T) {
	// 全非法平台名会退化成默认顺序；歌名/歌手都为空时每个平台都应报「缺少搜索关键词」
	// 而不是去猜关键词打真实网络。装上假来源保证零外网请求。
	zeroLyricGap(t)
	installProvider(t, newFakeLyricProvider())

	_, err := FetchLyricMultiSource(&Song{ID: "x"}, []string{"bogus"})
	if err == nil {
		t.Fatal("缺少关键词且无 ID 命中时应返回聚合错误")
	}
	if !strings.Contains(err.Error(), "缺少搜索关键词") {
		t.Fatalf("错误应说明缺少关键词: %v", err)
	}
}

func TestLyricProviderConcurrentSwap(t *testing.T) {
	// 并发替换/读取 provider：锁的用法在 -race 下应保持干净。
	restore := withLyricProvider(newFakeLyricProvider())
	defer restore()

	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					// 只读当前提供者，不发起网络请求。
					_ = currentLyricSourceProvider()
				}
			}
		}()
	}
	for i := 0; i < 50; i++ {
		r := withLyricProvider(newFakeLyricProvider())
		r()
	}
	close(stop)
	wg.Wait()
}

// ---------------------------------------------------------------------------
// httptest 假 server：真实 HTTP 栈下的成功回退

// fakeServerProvider 是一个真的发 HTTP 请求的歌词来源，
// 但只打传给它的 httptest.Server（测试注入），因此完全不触外网。
type fakeServerProvider struct {
	base   string
	client *http.Client
}

func (p *fakeServerProvider) ByID(platform string, song *Song) (LyricSource, error) {
	q := url.Values{}
	q.Set("platform", platform)
	q.Set("id", song.ID)
	resp, err := p.client.Get(p.base + "/lyric?" + q.Encode())
	if err != nil {
		return LyricSource{Platform: platform}, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == http.StatusNotFound {
		return LyricSource{Platform: platform}, fmt.Errorf("%s: 该歌曲没有歌词", platform)
	}
	if resp.StatusCode != http.StatusOK {
		return LyricSource{Platform: platform}, fmt.Errorf("%s: lyrics status %d", platform, resp.StatusCode)
	}
	return LyricSource{Platform: platform, Text: string(body)}, nil
}

func (p *fakeServerProvider) Search(platform, keyword string) ([]Song, error) {
	q := url.Values{}
	q.Set("platform", platform)
	q.Set("kw", keyword)
	resp, err := p.client.Get(p.base + "/search?" + q.Encode())
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: search status %d", platform, resp.StatusCode)
	}
	var songs []Song
	if err := json.NewDecoder(resp.Body).Decode(&songs); err != nil {
		return nil, err
	}
	return songs, nil
}

// TestLyricFallbackHTTPServerSecondPlatformSucceeds 用 httptest 假 server 走一遍
// 完整回退：kugou（ID 精确匹配 404 + 关键词无候选）失败 → netease 搜到并取到歌词。
func TestLyricFallbackHTTPServerSecondPlatformSucceeds(t *testing.T) {
	zeroLyricGap(t)

	const wantLyrics = "[00:00.00]晴天 - 周杰伦\n[00:12.00]故事的最后\n"

	var mu sync.Mutex
	var requestOrder []string
	record := func(name string) {
		mu.Lock()
		requestOrder = append(requestOrder, name)
		mu.Unlock()
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		platform := r.URL.Query().Get("platform")
		record("search:" + platform)
		w.Header().Set("Content-Type", "application/json")
		switch platform {
		case "kugou":
			// 酷狗搜不到这首歌（版权下架）
			io.WriteString(w, "[]")
		case "netease":
			io.WriteString(w, `[{"id":"ne-1","title":"晴天","artist":"周杰伦","album":"叶惠美","duration":269}]`)
		default:
			io.WriteString(w, "[]")
		}
	})
	mux.HandleFunc("/lyric", func(w http.ResponseWriter, r *http.Request) {
		platform := r.URL.Query().Get("platform")
		record("lyric:" + platform + ":" + r.URL.Query().Get("id"))
		switch platform {
		case "kugou":
			// 第一个平台按 ID 精确匹配失败：没有这首的歌词。
			w.WriteHeader(http.StatusNotFound)
		case "netease":
			w.Header().Set("Content-Type", "text/plain")
			io.WriteString(w, wantLyrics)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	installProvider(t, &fakeServerProvider{base: srv.URL, client: srv.Client()})

	song := &Song{ID: "kg-hash", Title: "晴天", Artist: "周杰伦", Duration: 269}
	res, err := FetchLyricMultiSource(song, []string{"kugou", "netease"})
	if err != nil {
		t.Fatalf("FetchLyricMultiSource(httptest) error: %v", err)
	}
	if res.Source != "netease" {
		t.Fatalf("res.Source = %q, want netease", res.Source)
	}
	// 实现里对取到的文本做了 TrimSpace，断言同样去空白后比较。
	if got := strings.TrimSpace(res.Lyrics); got != strings.TrimSpace(wantLyrics) {
		t.Fatalf("歌词文本 = %q, want %q", got, wantLyrics)
	}

	// 回退顺序：kugou 先 ID 后搜索，全失败后才轮到 netease。
	mu.Lock()
	defer mu.Unlock()
	want := []string{"lyric:kugou:kg-hash", "search:kugou", "search:netease", "lyric:netease:ne-1"}
	if len(requestOrder) != len(want) {
		t.Fatalf("请求顺序 = %v, want %v", requestOrder, want)
	}
	for i := range want {
		if requestOrder[i] != want[i] {
			t.Fatalf("请求顺序 = %v, want %v", requestOrder, want)
		}
	}
}
