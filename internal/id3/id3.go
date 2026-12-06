package id3

import (
	"encoding/binary"
	"os"
	"unicode/utf16"
)

// ID3v2.3 标签编码器。
// 仅实现最常用的帧：TIT2(标题)、TPE1(艺术家)、TALB(专辑)、TCON(流派)、TYER(年份)、APIC(封面图片)。

// Tag 表示 ID3v2.3 标签。
type Tag struct {
	Title   string
	Artist  string
	Album   string
	Genre   string
	Year    string
	Picture *Picture // 封面图片

	// Lyrics 是同步歌词（USLT 帧）。推荐存 LRC 文本，
	// 播放器才能识别时间轴。
	Lyrics string
	// Translation 是翻译歌词（单独的 USLT 帧，描述符为 "translation"）。
	Translation string
	// TrackNo 是音轨序号（TRCK 帧，形如 "3/11"）。
	TrackNo string
	// TrackTotal 是总音轨数。
	TrackTotal string
	// DiscNo 是碟片号（TPOS 帧）。
	DiscNo string
	// DiscTotal 是总碟片数。
	DiscTotal string
}

// Picture 表示一张图片（用于 APIC 帧）。
type Picture struct {
	Data        []byte
	MimeType    string // 例如 "image/jpeg" 或 "image/png"
	PictureType byte   // 0x03 = 前面封面 (front cover)
}

// Encode 将标签编码为 ID3v2.3 二进制数据。
func (t *Tag) Encode() ([]byte, error) {
	var frames []byte

	// TIT2 - 标题
	if t.Title != "" {
		frame, err := textFrame("TIT2", t.Title)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// TPE1 - 艺术家
	if t.Artist != "" {
		frame, err := textFrame("TPE1", t.Artist)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// TALB - 专辑
	if t.Album != "" {
		frame, err := textFrame("TALB", t.Album)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// TCON - 流派
	if t.Genre != "" {
		frame, err := textFrame("TCON", t.Genre)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// TYER - 年份
	if t.Year != "" {
		frame, err := textFrame("TYER", t.Year)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// TRCK - 音轨序号/总数
	if t.TrackNo != "" || t.TrackTotal != "" {
		frame, err := textFrame("TRCK", formatTrack(t.TrackNo, t.TrackTotal))
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// TPOS - 碟片号/总数
	if t.DiscNo != "" || t.DiscTotal != "" {
		frame, err := textFrame("TPOS", formatTrack(t.DiscNo, t.DiscTotal))
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// USLT - 同步歌词
	if t.Lyrics != "" {
		frame, err := lyricsFrame("", t.Lyrics)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// USLT - 翻译歌词（描述符 "translation"）
	if t.Translation != "" {
		frame, err := lyricsFrame("translation", t.Translation)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}
	// APIC - 封面图片
	if t.Picture != nil && len(t.Picture.Data) > 0 {
		frame, err := pictureFrame(t.Picture)
		if err != nil {
			return nil, err
		}
		frames = append(frames, frame...)
	}

	if len(frames) == 0 {
		return nil, nil
	}

	// 构造 ID3v2.3 头部
	totalSize := len(frames)
	header := make([]byte, 10)
	copy(header[0:3], []byte("ID3"))
	header[3] = 0x03 // 版本 3
	header[4] = 0x00 // 修订版 0
	header[5] = 0x00 // 标志
	// 尺寸使用同步安全整数（每字节最高位为 0）
	header[6] = byte((totalSize >> 21) & 0x7F)
	header[7] = byte((totalSize >> 14) & 0x7F)
	header[8] = byte((totalSize >> 7) & 0x7F)
	header[9] = byte(totalSize & 0x7F)

	result := make([]byte, 0, len(header)+len(frames))
	result = append(result, header...)
	result = append(result, frames...)
	return result, nil
}

// textFrame 构造文本信息帧（TXXX 系列）。
func textFrame(frameID, text string) ([]byte, error) {
	// ID3v2.3 文本编码：0x00 = ISO-8859-1, 0x01 = UTF-16 with BOM
	encoding := byte(0x00)
	textBytes := []byte(text)
	// 尝试 UTF-8，如果包含非 ASCII 字符则用 UTF-16
	for _, b := range textBytes {
		if b > 0x7F {
			encoding = 0x01
			break
		}
	}

	var content []byte
	if encoding == 0x01 {
		content = append(content, 0x01)
		content = append(content, 0xFF, 0xFE) // UTF-16 BOM
		content = append(content, utf16LEBytes(text)...)
	} else {
		content = append(content, 0x00)
		content = append(content, textBytes...)
	}

	return frameFrame(frameID, content)
}

// utf16LEBytes 把一个字符串编码成 UTF-16LE 字节序列。
// 用 utf16.Encode 而不是 uint16(r) 直接转 —— emoji 等超出 BMP 的
// 字符在 UTF-16 里是一个代理对（两个码元），直接截断会丢字。
func utf16LEBytes(text string) []byte {
	units := utf16.Encode([]rune(text))
	out := make([]byte, 0, len(units)*2)
	for _, u := range units {
		b := make([]byte, 2)
		binary.LittleEndian.PutUint16(b, u)
		out = append(out, b...)
	}
	return out
}

// formatTrack 组合音轨/碟片字段，形如 "3/11"。
func formatTrack(no, total string) string {
	switch {
	case no != "" && total != "":
		return no + "/" + total
	case no != "":
		return no
	default:
		return total
	}
}

// lyricsFrame 构造 USLT（同步歌词）帧。
//
// USLT 帧内容：编码(1) + 语言(3) + 内容描述符(以 0x00 结尾) + 歌词文本。
// 描述符为空表示主歌词，"translation" 表示翻译歌词。
func lyricsFrame(descriptor, text string) ([]byte, error) {
	var content []byte
	content = append(content, 0x01)     // UTF-16 with BOM
	content = append(content, "chi"...) // 语言：中文
	// 描述符与文本都用 UTF-16。描述符的结束符必须是 2 字节 0x0000 ——
	// 写 1 字节会让解析器少读半个字符，后面的歌词全部偏移错乱。
	content = append(content, 0xFF, 0xFE) // 描述符从此开始，UTF-16 BOM
	content = append(content, utf16LEBytes(descriptor)...)
	content = append(content, 0x00, 0x00) // 描述符结束符（UTF-16 双字节）
	content = append(content, 0xFF, 0xFE) // 文本的 BOM
	content = append(content, utf16LEBytes(text)...)
	return frameFrame("USLT", content)
}

// pictureFrame 构造 APIC 帧（附带图片）。
func pictureFrame(p *Picture) ([]byte, error) {
	var content []byte
	// 编码：0x00 = ISO-8859-1
	content = append(content, 0x00)
	// MIME 类型
	content = append(content, []byte(p.MimeType)...)
	content = append(content, 0x00)
	// 图片类型：0x03 = 前面封面
	content = append(content, p.PictureType)
	// 描述（可选，留空）
	content = append(content, 0x00)
	// 图片数据
	content = append(content, p.Data...)

	return frameFrame("APIC", content)
}

// frameFrame 构造通用帧：帧ID + 大小 + 标志 + 内容。
func frameFrame(frameID string, content []byte) ([]byte, error) {
	frameSize := len(content)
	frame := make([]byte, 10+frameSize)
	copy(frame[0:4], []byte(frameID))
	// 大小使用同步安全整数
	frame[4] = byte((frameSize >> 21) & 0x7F)
	frame[5] = byte((frameSize >> 14) & 0x7F)
	frame[6] = byte((frameSize >> 7) & 0x7F)
	frame[7] = byte(frameSize & 0x7F)
	// 标志
	frame[8] = 0x00
	frame[9] = 0x00
	copy(frame[10:], content)
	return frame, nil
}

// Apply 将 ID3 标签写入 MP3 文件前面（原地替换文件）。
func Apply(filePath string, tag *Tag) error {
	if tag == nil {
		return nil
	}
	tagData, err := tag.Encode()
	if err != nil {
		return err
	}
	if len(tagData) == 0 {
		return nil
	}

	// 读取原始文件内容
	original, err := os.ReadFile(filePath)
	if err != nil {
		return err
	}

	result := ApplyTagBytes(original, tagData)

	// 写回文件
	f, err := os.Create(filePath)
	if err != nil {
		return err
	}
	defer f.Close()

	if _, err := f.Write(result); err != nil {
		return err
	}
	return nil
}

// ApplyToBytes 将 ID3 标签前置到已有的 MP3 字节流中。
func ApplyToBytes(original []byte, tag *Tag) ([]byte, error) {
	if tag == nil {
		return original, nil
	}
	tagData, err := tag.Encode()
	if err != nil {
		return nil, err
	}
	if len(tagData) == 0 {
		return original, nil
	}
	return ApplyTagBytes(original, tagData), nil
}

// ApplyTagBytes 将已编码的 ID3 标签字节写入 MP3 数据。
//
// 酷狗下发的音频本身已带 ID3v2 标签，如果直接前置就会形成「双重标签」，
// 播放器只会读到第一个（旧）标签。因此这里先剥离原有的 ID3v2 头，
// 再写入新标签。
func ApplyTagBytes(original []byte, tagData []byte) []byte {
	if len(tagData) == 0 {
		return original
	}
	audio := StripID3(original)
	result := make([]byte, 0, len(tagData)+len(audio))
	result = append(result, tagData...)
	result = append(result, audio...)
	return result
}

// StripID3 去掉数据开头的 ID3v2 标签（返回纯音频数据）。
func StripID3(data []byte) []byte {
	if len(data) < 10 || string(data[0:3]) != "ID3" {
		return data
	}
	// ID3v2 头部的尺寸是 4 个同步安全整数（每字节最高位为 0）
	size := int(data[6]&0x7F)<<21 | int(data[7]&0x7F)<<14 |
		int(data[8]&0x7F)<<7 | int(data[9]&0x7F)
	end := 10 + size
	// 头部可能带 footer（v2.4 的 0x10 标志），v2.3 一般没有
	if data[5]&0x10 != 0 {
		end += 10
	}
	if end < 0 || end > len(data) {
		return data
	}
	return data[end:]
}
