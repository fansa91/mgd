package downloader

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"mgd/internal/client"
)

// HTTP Range 断点续传。
//
// 思路：音乐文件动辄十几 MB，网络闪断时整包重下既慢又容易反复失败。
// 这里给下载流程加一层「续传」：
//
//  1. .part 文件保留在磁盘上，失败时不再立刻删除；
//  2. 重试前读 .part 的当前大小，作为已下载偏移；
//  3. 发请求时带 Range: bytes=<offset>-，服务端支持时返回 206 并只给剩余部分，
//     直接 append 到文件尾部；
//  4. 服务端返回 200（不支持 Range / 忽略 Range）= 从头下，覆盖写；
//     返回 416（范围越界）= .part 与服务端口径不一致，删掉从零开始。
//
// 只在重试路径上启用：首次失败后还要再试几次，才值得付续传的复杂度。
// 首次下载行为与之前完全一致。

// resumeHeader 记录续传进度的边车文件名后缀（紧跟 .part 之后）。
// 例：歌名.mp3.part​.resume
const resumeHeaderSuffix = ".resume"

// resumableRequest 构造带 Range 头的请求。
// offset > 0 才加头；为 0 时退化成普通 GET（避免某些 CDN 对 Range: bytes=0- 报错）。
func resumableRequest(urlStr string, offset int64, referer, ua string) (*http.Request, error) {
	req, err := http.NewRequest(http.MethodGet, urlStr, nil)
	if err != nil {
		return nil, err
	}
	if ua != "" {
		req.Header.Set("User-Agent", ua)
	}
	if referer != "" {
		req.Header.Set("Referer", referer)
	}
	if offset > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", offset))
	}
	return req, nil
}

// existingPartSize 返回 .part 文件当前大小；文件不存在或读不到信息时返回 0。
// 故意不在这里报错：续传是优化，读不到就当成「从头下」。
func existingPartSize(path string) int64 {
	st, err := os.Stat(path)
	if err != nil || st.IsDir() {
		return 0
	}
	return st.Size()
}

// resumeOffsetFor 判断磁盘上的 .part 能否为这次下载续传，能则返回字节偏移。
//
// 三条全部满足才算可续传：
//  1. .part 存在且非空——空文件/不存在都当从头下；
//  2. 边车记录里的 URL 与本次 URL 完全一致。CDN 直链常带过期签名（
//     ?t=xxx&sig=xxx），link 每次都可能变；URL 一变，旧的字节就可能是
//     另一个文件的内容，继续 append 只会写出损坏文件；
//  3. 返回非 0 偏移。
//
// 任何一条不满足都返回 0，调用方随后用 O_TRUNC 覆盖写，天然清掉脏数据。
func resumeOffsetFor(urlStr, tmpPath string) int64 {
	if urlStr == "" {
		return 0
	}
	size := existingPartSize(tmpPath)
	if size <= 0 {
		return 0
	}
	if loadResumeNote(tmpPath) != urlStr {
		return 0
	}
	return size
}

// openPartForResume 为续传打开 .part 文件。
// offset > 0 时用 O_APPEND（接着尾部写，不需要 Seek 到末尾——append 语义就是这样）；
// offset == 0 时用 O_TRUNC 覆盖，因为上一次尝试的字节不可信（可能是 200 全文）。
func openPartForResume(path string, offset int64) (*os.File, error) {
	if offset > 0 {
		return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
}

// checkRangeSupport 判断响应是否真的按 Range 给了部分内容。
// 206 = 服务端接受并只返回请求的范围；其他状态码一律视为「不支持/忽略」。
func isPartialContent(resp *http.Response) bool {
	return resp.StatusCode == http.StatusPartialContent
}

// tryResume 尝试带 Range 续传。
//
// 返回：
//   - (true, nil)        续传成功，文件已补齐（调用方负责改名/收尾）
//   - (false, err)       这次尝试失败（可能是网络错误，也可能是服务端 416）
//   - (false, nil)       服务端不支持续传，调用方应走整段下载的老路径
//
// 之所以把「不支持」与「失败」区分开：前者不该触发重试循环，直接换路径即可。
func (d *Downloader) tryResume(urlStr, tmpPath string, offset int64, referer, ua string) (bool, int64, error) {
	req, err := resumableRequest(urlStr, offset, referer, ua)
	if err != nil {
		return false, 0, err
	}
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return false, offset, err
	}
	defer resp.Body.Close()

	// 416：客户端给的偏移超出文件实际范围。多半是上次写到一半时文件被
	// 截断/替换过，删掉 .part 让下一轮从零开始最安全。
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		os.Remove(tmpPath)
		cleanResumeNote(tmpPath)
		return false, 0, errUnsupportedRange
	}
	// 200：服务端忽略 Range 给了全文。续传前提不成立。
	if resp.StatusCode == http.StatusOK {
		return false, 0, errUnsupportedRange
	}
	if resp.StatusCode != http.StatusPartialContent {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return false, offset, fmt.Errorf("%s status %d: %s", urlStr, resp.StatusCode, string(body))
	}

	// 检验 Content-Range 的起始字节与我们的 offset 一致，防止服务端
	// 从别处开始返回（极少数 CDN 会这么干，直接 append 会写出坏文件）。
	if start, ok := parseContentRangeStart(resp.Header.Get("Content-Range")); ok && start != offset {
		return false, offset, fmt.Errorf("服务端返回的起始字节 %d 与本地偏移 %d 不一致", start, offset)
	}

	f, err := openPartForResume(tmpPath, offset)
	if err != nil {
		return false, offset, fmt.Errorf("打开续传文件: %w", err)
	}
	defer f.Close()

	n, err := io.Copy(f, resp.Body)
	if err != nil {
		return false, offset + n, fmt.Errorf("写入音频数据: %w", err)
	}
	// 只有真的把后续字节追加进去了，边车里的 URL 才有意义
	// （等于声明「这些字节属于这个 URL」）。
	saveResumeNote(tmpPath, urlStr)
	return true, offset + n, nil
}

// parseContentRangeStart 解析 Content-Range: bytes <start>-<end>/<total>。
// ok=false 表示头缺失/格式不认识（此时调用方不校验，按服务端说的算）。
func parseContentRangeStart(h string) (int64, bool) {
	if h == "" {
		return 0, false
	}
	const p = "bytes "
	if !strings.HasPrefix(h, p) {
		return 0, false
	}
	rest := strings.TrimPrefix(h, p)
	dash := strings.IndexByte(rest, '-')
	if dash < 0 {
		return 0, false
	}
	start, err := strconv.ParseInt(strings.TrimSpace(rest[:dash]), 10, 64)
	if err != nil {
		return 0, false
	}
	return start, true
}

// errUnsupportedRange 表示「这次续传的尝试不成立」，调用方应回退到整段下载。
// 单独定义而不是用 errors.New，便于调用方用 == 判断。
var errUnsupportedRange = fmt.Errorf("服务端不支持 Range 续传")

// saveResumeNote 记录上次下载尝试的元信息，便于下次续传时对比 URL 是否变化
// （CDN 直链常带过期签名，URL 一变就必须从头下）。
// 写失败不影响续传主流程，只打印警告。
func saveResumeNote(path, urlStr string) {
	note := resumeNotePath(path)
	_ = os.WriteFile(note, []byte(urlStr), 0o644)
}

// loadResumeNote 读回上次的 URL，用于判断 .part 是否还属于同一个下载目标。
func loadResumeNote(path string) string {
	data, err := os.ReadFile(resumeNotePath(path))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// resumeNotePath 给出 .part 对应的边车记录文件路径。
func resumeNotePath(tmpPath string) string {
	return tmpPath + resumeHeaderSuffix
}

// cleanResumeNote 删掉续传边车文件（下载成功/彻底放弃时调用）。
func cleanResumeNote(tmpPath string) {
	os.Remove(resumeNotePath(tmpPath))
}

// partialFileName 给出续传中的临时文件在错误信息里显示用的短名字。
// 只在日志里用，避免把完整绝对路径刷给用户。
func partialFileName(tmpPath string) string {
	return filepath.Base(tmpPath)
}

// downloadAudioWithRetry 把 URL 下到 tmpPath，失败时重试并尽量续传。
//
//   - 第 1 次：普通整段下载（与历史行为一致），失败后 .part 保留在磁盘
//   - 第 2 次起：读 .part 已下载的大小与记录的 URL，一致则发 Range 只补剩余；
//     服务端不吃 Range 就回退整段覆盖写；416 则删 .part 从零开始
//   - 只有网络类错误才继续重试；HTTP 4xx/5xx 这类确定性错误立即返回
//
// 返回实际落盘的字节数（续传时含续传前已有的部分）。
// 失败时会清理 .part 与续传边车，不把半成品留给调用方。
func (d *Downloader) downloadAudioWithRetry(urlStr, tmpPath, referer string) (int64, error) {
	if urlStr == "" {
		return 0, fmt.Errorf("URL 为空")
	}
	const maxRetries = 3
	var lastErr error

	for attempt := 0; attempt <= maxRetries; attempt++ {
		if attempt > 0 {
			backoff := time.Duration(1<<uint(attempt-1)) * 2 * time.Second // 2s, 4s, 8s
			if n := existingPartSize(tmpPath); n > 0 {
				fmt.Printf("  重试 %d/%d（等待 %s，从 %d 字节续传）...\n", attempt, maxRetries, backoff, n)
			} else {
				fmt.Printf("  重试 %d/%d（等待 %s）...\n", attempt, maxRetries, backoff)
			}
			time.Sleep(backoff)
		}

		var written int64
		var attemptErr error
		if attempt == 0 {
			written, attemptErr = d.downloadAudioOnce(urlStr, tmpPath, referer)
		} else {
			// 续传前先确认 .part 里的字节属于同一个 URL（CDN 签名会变）。
			offset := resumeOffsetFor(urlStr, tmpPath)
			if offset > 0 {
				ok, total, rerr := d.tryResume(urlStr, tmpPath, offset, referer, client.DefaultUA)
				switch {
				case errors.Is(rerr, errUnsupportedRange):
					// 服务端不吃 Range 或口径变了：整段重下
					written, attemptErr = d.downloadAudioOnce(urlStr, tmpPath, referer)
				case !ok:
					written, attemptErr = total, rerr
				default:
					written = total
				}
			} else {
				// 没有可续传的字节（或 URL 变了），整段覆盖写
				written, attemptErr = d.downloadAudioOnce(urlStr, tmpPath, referer)
			}
		}
		if attemptErr == nil {
			if written <= 0 {
				os.Remove(tmpPath)
				cleanResumeNote(tmpPath)
				return 0, fmt.Errorf("下载内容为空")
			}
			// 记录 URL：下次若因失败重试，可用它判断 .part 是否还能续传
			saveResumeNote(tmpPath, urlStr)
			return written, nil
		}
		lastErr = attemptErr
		if isNetworkErr(attemptErr) && attempt < maxRetries {
			// 保留 .part 供下一轮 Range 续传——这正是它存在的意义
			continue
		}
		os.Remove(tmpPath)
		cleanResumeNote(tmpPath)
		return 0, attemptErr
	}
	os.Remove(tmpPath)
	cleanResumeNote(tmpPath)
	return 0, fmt.Errorf("重试 %d 次后仍失败: %w", maxRetries, lastErr)
}

// downloadAudioOnce 整段下载一次到 tmpPath（不带 Range）。
//
// 语义与旧的下载路径一致：.part 打开即覆盖写，成功返回写入字节数；
// 失败时清理 .part。续传由 tryResume 负责，这里只管「完整的一次」。
func (d *Downloader) downloadAudioOnce(urlStr, tmpPath, referer string) (int64, error) {
	req, err := http.NewRequest(http.MethodGet, urlStr, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", client.DefaultUA)
	if referer != "" {
		req.Header.Set("Referer", referer)
	}

	resp, err := d.httpClient.Do(req)
	if err != nil {
		os.Remove(tmpPath)
		return 0, fmt.Errorf("download %s: %w", partialFileName(tmpPath), err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		os.Remove(tmpPath)
		cleanResumeNote(tmpPath)
		return 0, fmt.Errorf("%s status %d: %s", urlStr, resp.StatusCode, string(body))
	}

	// 边车先记下本次 URL：哪怕这轮在传输中途被切断，下一轮也能判断
	// 磁盘上这些已写入的字节还属于同一个响应，从而安全地 Range 续传。
	saveResumeNote(tmpPath, urlStr)

	tmp, err := openPartForResume(tmpPath, 0)
	if err != nil {
		return 0, fmt.Errorf("创建临时文件: %w", err)
	}
	written, err := io.Copy(tmp, resp.Body)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		// 传输被切断：保留已写入的字节供下一轮 Range 续传（这正是重点）。
		// 只有零字节时才删——空文件没有续传价值，还会污染目录。
		if existingPartSize(tmpPath) <= 0 {
			os.Remove(tmpPath)
			cleanResumeNote(tmpPath)
		}
		return 0, fmt.Errorf("写入音频数据: %w", err)
	}
	if written == 0 {
		os.Remove(tmpPath)
		cleanResumeNote(tmpPath)
		return 0, fmt.Errorf("下载内容为空")
	}
	return written, nil
}
