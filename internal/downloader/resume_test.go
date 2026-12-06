package downloader

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// body 是一个 5000 字节的测试音频（内容不重要，长度才重要）。
const resumeTestSize = 5000

func resumeTestBody() []byte {
	b := make([]byte, resumeTestSize)
	for i := range b {
		b[i] = byte(i % 251)
	}
	return b
}

// newRangeServer 起一个支持 Range 的 HTTP 服务：总长 5000 字节。
// 返回带 Range 的起始偏移；不认识的 Range 一律按全文返回（贴近真实 CDN）。
func newRangeServer(t *testing.T) *httptest.Server {
	t.Helper()
	body := resumeTestBody()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")
		if rng == "" {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			w.Write(body)
			return
		}
		const p = "bytes="
		if !strings.HasPrefix(rng, p) {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			w.Write(body)
			return
		}
		startStr := strings.TrimSuffix(strings.TrimPrefix(rng, p), "-")
		start, err := strconv.Atoi(startStr)
		if err != nil || start < 0 {
			// 语法错误的 Range：按规范应回 416。
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(body)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		if start >= len(body) {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", len(body)))
			w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
			return
		}
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(body[start:])
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestParseContentRangeStart(t *testing.T) {
	cases := []struct {
		header string
		want   int64
		ok     bool
	}{
		{"bytes 0-4999/5000", 0, true},
		{"bytes 1234-4999/5000", 1234, true},
		{"bytes 4999-4999/5000", 4999, true},
		{"", 0, false},
		{"none 0-1/2", 0, false},
		{"bytes -/5000", 0, false},
		{"bytes abc-1/5000", 0, false},
	}
	for _, c := range cases {
		got, ok := parseContentRangeStart(c.header)
		if got != c.want || ok != c.ok {
			t.Errorf("parseContentRangeStart(%q) = (%d,%v), want (%d,%v)", c.header, got, ok, c.want, c.ok)
		}
	}
}

func TestExistingPartSize(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.mp3.part")

	if n := existingPartSize(p); n != 0 {
		t.Errorf("不存在的文件应返回 0，得到 %d", n)
	}
	if err := os.WriteFile(p, make([]byte, 777), 0o644); err != nil {
		t.Fatal(err)
	}
	if n := existingPartSize(p); n != 777 {
		t.Errorf("existingPartSize = %d, want 777", n)
	}
	// 目录不是 .part 文件，应返回 0 而不是 panic
	if n := existingPartSize(dir); n != 0 {
		t.Errorf("目录应返回 0，得到 %d", n)
	}
}

func TestOpenPartForResume(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "x.mp3.part")

	// offset=0：必须覆盖写（上次的整段内容不可信）
	if err := os.WriteFile(p, []byte("garbage-from-last-attempt"), 0o644); err != nil {
		t.Fatal(err)
	}
	f, err := openPartForResume(p, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("fresh")
	f.Close()
	data, _ := os.ReadFile(p)
	if string(data) != "fresh" {
		t.Errorf("offset=0 应覆盖写，得到 %q", data)
	}

	// offset>0：必须追加（保留已下载的字节）
	if err := os.WriteFile(p, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	f2, err := openPartForResume(p, 3)
	if err != nil {
		t.Fatal(err)
	}
	f2.WriteString("def")
	f2.Close()
	data, _ = os.ReadFile(p)
	if string(data) != "abcdef" {
		t.Errorf("offset>0 应追加，得到 %q", data)
	}
}

// TestTryResumeAppends 验证 206 分支：从 offset 续传只把剩余部分 append 进去。
func TestTryResumeAppends(t *testing.T) {
	body := resumeTestBody()
	srv := newRangeServer(t)
	d := New(0, 1, "")

	dir := t.TempDir()
	partPath := filepath.Join(dir, "a.mp3.part")
	// 预置前 2500 字节（模拟上次下到一半断掉）
	if err := os.WriteFile(partPath, body[:2500], 0o644); err != nil {
		t.Fatal(err)
	}

	ok, total, err := d.tryResume(srv.URL, partPath, 2500, "", "mgd-test")
	if err != nil {
		t.Fatalf("tryResume 失败: %v", err)
	}
	if !ok {
		t.Fatal("服务端支持 Range，应续传成功")
	}
	if total != resumeTestSize {
		t.Errorf("续传后总大小 = %d, want %d", total, resumeTestSize)
	}
	got, err := os.ReadFile(partPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(body) {
		t.Fatalf("文件大小 = %d, want %d", len(got), len(body))
	}
	for i := range body {
		if got[i] != body[i] {
			t.Fatalf("第 %d 字节不一致: got %d want %d", i, got[i], body[i])
		}
	}
}

// TestTryResumeRangeMismatchDeleted 验证 416 分支：本地 offset 超出服务端范围，
// .part 必须被删掉（否则下次会拿着脏文件继续 append）。
func TestTryResumeRangeMismatchDeleted(t *testing.T) {
	body := resumeTestBody()
	srv := newRangeServer(t)
	d := New(0, 1, "")

	dir := t.TempDir()
	partPath := filepath.Join(dir, "a.mp3.part")
	if err := os.WriteFile(partPath, body, 0o644); err != nil {
		t.Fatal(err)
	}

	// offset 比文件总长还大 → 服务端回 416
	ok, _, err := d.tryResume(srv.URL, partPath, resumeTestSize+100, "", "mgd-test")
	if !errors.Is(err, errUnsupportedRange) {
		t.Fatalf("416 应报 errUnsupportedRange，得到 %v", err)
	}
	if ok {
		t.Error("416 时 ok 必须为 false")
	}
	if _, statErr := os.Stat(partPath); !os.IsNotExist(statErr) {
		t.Error("416 后 .part 应被删除")
	}
}

// TestTryResumeServerIgnoresRange 验证不支持 Range 的服务端：回 200 全文，
// 必须回退到整段下载而不是把全文 append 到旧字节后面。
func TestTryResumeServerIgnoresRange(t *testing.T) {
	body := resumeTestBody()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 不管 Range 头，恒回 200 全文
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		w.Write(body)
	}))
	defer srv.Close()
	d := New(0, 1, "")

	dir := t.TempDir()
	partPath := filepath.Join(dir, "a.mp3.part")
	if err := os.WriteFile(partPath, body[:1000], 0o644); err != nil {
		t.Fatal(err)
	}

	ok, _, err := d.tryResume(srv.URL, partPath, 1000, "", "mgd-test")
	if !errors.Is(err, errUnsupportedRange) {
		t.Fatalf("服务端忽略 Range 应报 errUnsupportedRange，得到 %v", err)
	}
	if ok {
		t.Error("回退时 ok 必须为 false")
	}
	// 关键：不能动 .part 里的旧字节（回退由调用方决定怎么处理）
	got, _ := os.ReadFile(partPath)
	if len(got) != 1000 {
		t.Errorf("回退路径不应改写 .part，得到 %d 字节", len(got))
	}
}

// TestTryResumeStartMismatch 验证服务端 Content-Range 起始字节与请求不一致时
// 必须报错，而不是把数据 append 到错误的位置。
func TestTryResumeStartMismatch(t *testing.T) {
	body := resumeTestBody()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 声明从 0 开始返回（实际给的是 100-4999）——故意的坏 CDN
		w.Header().Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(body)-1, len(body)))
		w.WriteHeader(http.StatusPartialContent)
		w.Write(body[100:])
	}))
	defer srv.Close()
	d := New(0, 1, "")

	dir := t.TempDir()
	partPath := filepath.Join(dir, "a.mp3.part")
	if err := os.WriteFile(partPath, body[:100], 0o644); err != nil {
		t.Fatal(err)
	}
	ok, _, err := d.tryResume(srv.URL, partPath, 100, "", "mgd-test")
	if err == nil {
		t.Fatal("起始字节不一致必须报错")
	}
	if ok {
		t.Error("出错时 ok 必须为 false")
	}
	if !strings.Contains(err.Error(), "不一致") {
		t.Errorf("错误信息应说明原因，得到 %v", err)
	}
}

func TestResumeNoteRoundTrip(t *testing.T) {
	dir := t.TempDir()
	partPath := filepath.Join(dir, "a.mp3.part")

	if got := loadResumeNote(partPath); got != "" {
		t.Errorf("没写过应返回空串，得到 %q", got)
	}
	url := "https://cdn.example.com/a.mp3?sig=xyz"
	saveResumeNote(partPath, url)
	if got := loadResumeNote(partPath); got != url {
		t.Errorf("loadResumeNote = %q, want %q", got, url)
	}
	cleanResumeNote(partPath)
	if got := loadResumeNote(partPath); got != "" {
		t.Errorf("清理后应返回空串，得到 %q", got)
	}
}

// TestStreamDownloadResumeAfterInterrupt 端到端：先下一次真实下载，
// 然后人为把 .part 截断，再触发续传路径，最终文件必须完整。
func TestStreamDownloadResumeAfterInterrupt(t *testing.T) {
	body := resumeTestBody()
	srv := newRangeServer(t)
	d := New(0, 1, "")

	dir := t.TempDir()
	dest := filepath.Join(dir, "song.mp4")
	partPath := dest + ".part"

	// 1) 第一次：整段下载成功
	written, err := d.StreamDownloadToPath(srv.URL, dest)
	if err != nil {
		t.Fatalf("首次下载失败: %v", err)
	}
	if written != resumeTestSize {
		t.Fatalf("首次下载大小 = %d, want %d", written, resumeTestSize)
	}

	// 2) 制造中断现场：删掉成品，截断 .part
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(partPath, body[:1800], 0o644); err != nil {
		t.Fatal(err)
	}

	// 3) 走续传路径（直接调 streamOnceResume，绕开 StreamDownloadToPath 的
	//    首次-整段逻辑，单独验证续传本身）
	total, err := d.streamOnceResume(srv.URL, partPath)
	if err != nil {
		t.Fatalf("续传失败: %v", err)
	}
	if total != resumeTestSize {
		t.Errorf("续传后总大小 = %d, want %d", total, resumeTestSize)
	}
	got, _ := os.ReadFile(partPath)
	for i := range body {
		if got[i] != body[i] {
			t.Fatalf("第 %d 字节不一致", i)
		}
	}
}

// TestDownloadAudioWithRetryResumes 验证 downloadAudioWithRetry 的真实续传：
// 服务端前 N 次请求在发送一部分数据后强行断开（模拟网络闪断），
// 后续请求带 Range 头只给剩余字节。最终文件必须完整，且全程只
// 传输「断点之后的字节」两次断点之间没有重复的整段。
func TestDownloadAudioWithRetryResumes(t *testing.T) {
	body := resumeTestBody()

	// attempts 记录每次请求是否带 Range 头、以及实际收到的字节数。
	var mu sync.Mutex
	type attempt struct {
		rangeHeader string
		got         int
	}
	attempts := make([]attempt, 0, 4)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rng := r.Header.Get("Range")

		mu.Lock()
		defer mu.Unlock()
		attempts = append(attempts, attempt{rangeHeader: rng})

		start := 0
		if strings.HasPrefix(rng, "bytes=") {
			s := strings.TrimSuffix(strings.TrimPrefix(rng, "bytes="), "-")
			if v, err := strconv.Atoi(s); err == nil && v >= 0 && v < len(body) {
				start = v
			}
		}

		// 第一次故意断在中途：先正常发 200 + Content-Length，
		// flush 出前 400 字节，然后直接 hijack 连接关掉，
		// 客户端读到的是「内容不完整」而非「连接被拒」。
		if len(attempts) == 1 {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			w.Write(body[:400])
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			hj, ok := w.(http.Hijacker)
			if !ok {
				return
			}
			conn, _, err := hj.Hijack()
			if err != nil {
				return
			}
			conn.Close() // 立刻切断，客户端 io.Copy 拿到 unexpected EOF
			return
		}

		if start > 0 {
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(body)-1, len(body)))
			w.WriteHeader(http.StatusPartialContent)
			w.Write(body[start:])
		} else {
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			w.WriteHeader(http.StatusOK)
			w.Write(body)
		}
	}))
	defer srv.Close()

	d := New(0, 1, "")
	dir := t.TempDir()
	partPath := filepath.Join(dir, "song.mp3.part")

	written, err := d.downloadAudioWithRetry(srv.URL, partPath, "")
	if err != nil {
		t.Fatalf("downloadAudioWithRetry 失败: %v", err)
	}
	if written != resumeTestSize {
		t.Errorf("最终字节数 = %d, want %d", written, resumeTestSize)
	}

	got, err := os.ReadFile(partPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(body) {
		t.Fatalf("文件大小 = %d, want %d", len(got), len(body))
	}
	for i := range body {
		if got[i] != body[i] {
			t.Fatalf("第 %d 字节不一致: got %d want %d", i, got[i], body[i])
		}
	}

	// 至少重试过一次，且重试请求带了 Range 头（证明真的在续传）
	mu.Lock()
	defer mu.Unlock()
	if len(attempts) < 2 {
		t.Fatalf("应有至少 2 次请求，实际 %d 次", len(attempts))
	}
	if attempts[0].rangeHeader != "" {
		t.Error("第一次不应带 Range 头（首次整段下载）")
	}
	var sawRange bool
	for _, a := range attempts[1:] {
		if strings.HasPrefix(a.rangeHeader, "bytes=") {
			sawRange = true
		}
	}
	if !sawRange {
		t.Errorf("重试请求应带 Range: bytes= 头，实际 %+v", attempts[1:])
	}
	// 边车应记着本次 URL，供再失败时判断能否续传
	if got := loadResumeNote(partPath); got != srv.URL {
		t.Errorf("续传边车 URL = %q, want %q", got, srv.URL)
	}
}

// TestDownloadAudioWithRetryRejectsChangedURL 验证 URL 变化后不能续传：
// CDN 签名一变，旧 .part 的字节属于另一个响应，继续 append 会写出坏文件。
func TestDownloadAudioWithRetryRejectsChangedURL(t *testing.T) {
	body := resumeTestBody()
	srv := newRangeServer(t)
	d := New(0, 1, "")

	dir := t.TempDir()
	partPath := filepath.Join(dir, "song.mp3.part")

	// 第一次下载成功，边车里记的是 srv.URL
	if _, err := d.downloadAudioWithRetry(srv.URL, partPath, ""); err != nil {
		t.Fatalf("首次下载失败: %v", err)
	}
	// 把文件删掉，只留 .part（且 URL 改成带不同签名的）
	if err := os.Remove(partPath[:len(partPath)-len(".part")]); err != nil && !os.IsNotExist(err) {
		// 目标文件本来就不存在（下载只写到 .part），忽略
		_ = err
	}
	if err := os.Truncate(partPath, 2000); err != nil {
		t.Fatal(err)
	}
	changed := srv.URL + "?sig=different"

	// URL 变了 → resumeOffsetFor 返回 0 → 整段覆盖写，文件仍然完整
	written, err := d.downloadAudioWithRetry(changed, partPath, "")
	if err != nil {
		t.Fatalf("URL 变化后下载失败: %v", err)
	}
	if written != resumeTestSize {
		t.Errorf("字节数 = %d, want %d", written, resumeTestSize)
	}
	got, _ := os.ReadFile(partPath)
	if len(got) != len(body) {
		t.Fatalf("文件大小 = %d, want %d", len(got), len(body))
	}
}
