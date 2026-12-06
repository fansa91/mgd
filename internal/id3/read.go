package id3

import (
	"errors"
	"io"
	"strings"
	"unicode/utf16"
)

// ID3v2.3 标签读取器。
//
// 这个包此前只会写、不会读。能读回才有意义：
// 否则「歌词写进标签了吗」这类问题只能靠肉眼，或者干脆无人问津。
// 读取只覆盖本项目会写出的帧：TIT2/TPE1/TALB/TCON/TYER/APIC/USLT。

// ParsedTag 是从 ID3v2.3 标签里读出的字段。
type ParsedTag struct {
	Title       string
	Artist      string
	Album       string
	Genre       string
	Year        string
	Lyrics      string // USLT，描述符为空
	Translation string // USLT，描述符为 "translation"
	HasAPIC     bool
}

var errNotID3 = errors.New("不是 ID3v2 标签")

// ParseID3 从字节里解析 ID3v2.3 标签。data 可以是「标签 + 音频」。
func ParseID3(data []byte) (*ParsedTag, error) {
	if len(data) < 10 || string(data[0:3]) != "ID3" {
		return nil, errNotID3
	}
	total := unsyncSize(data[6:10])
	body := data[10:]
	if total < 0 || total > len(body) {
		return nil, io.ErrUnexpectedEOF
	}
	body = body[:total]

	out := &ParsedTag{}
	pos := 0
	for pos+10 <= len(body) {
		id := string(body[pos : pos+4])
		size := plainSize(body[pos+4 : pos+8])
		if pos+10+size > len(body) {
			return out, io.ErrUnexpectedEOF // 已解析到的部分仍可用
		}
		content := body[pos+10 : pos+10+size]

		switch id {
		case "TIT2":
			out.Title = decodeText(content)
		case "TPE1":
			out.Artist = decodeText(content)
		case "TALB":
			out.Album = decodeText(content)
		case "TCON":
			out.Genre = decodeText(content)
		case "TYER", "TDRC":
			out.Year = decodeText(content)
		case "APIC":
			out.HasAPIC = true
		case "USLT":
			// 布局：编码(1) + 语言(3) + 描述符(按编码 + 结束符) + 文本
			if len(content) < 5 {
				break
			}
			enc := content[0]
			rest := content[4:]
			descLen := cStringLen(rest, enc)
			// 结束符宽度随编码变化：UTF-16 是 2 字节。
			skip := 1
			if enc == 0x01 || enc == 0x02 {
				skip = 2
			}
			if descLen+skip > len(rest) {
				break
			}
			desc := decodeText(append([]byte{enc}, rest[:descLen]...))
			txt := decodeText(append([]byte{enc}, rest[descLen+skip:]...))
			switch desc {
			case "":
				out.Lyrics = txt
			case "translation":
				out.Translation = txt
			}
		}
		pos += 10 + size
	}
	return out, nil
}

// unsyncSize 解同步安全整数（ID3v2 头部尺寸用）。
func unsyncSize(b []byte) int {
	n := 0
	for _, c := range b {
		n = (n << 7) | int(c&0x7F)
	}
	return n
}

// plainSize 解普通大端整数（帧尺寸用）。
//
// frameFrame 写尺寸时用的是普通整数而不是同步安全整数 —— 函数注释
// 声称是同步安全，实际不是。这里是按实际布局读。
func plainSize(b []byte) int {
	return int(b[0])<<21 | int(b[1])<<14 | int(b[2])<<7 | int(b[3])
}

// cStringLen 返回第一个字符串结束符之前的内容长度。
func cStringLen(b []byte, enc byte) int {
	if enc == 0x01 || enc == 0x02 {
		for i := 0; i+1 < len(b); i += 2 {
			if b[i] == 0 && b[i+1] == 0 {
				return i
			}
		}
		return len(b)
	}
	for i, c := range b {
		if c == 0 {
			return i
		}
	}
	return len(b)
}

// decodeText 解 textFrame 的输出：首字节是编码标记。
func decodeText(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	switch b[0] {
	case 0x01, 0x02:
		return decodeUTF16(b[1:])
	default: // 0x00 = ISO-8859-1
		out := make([]byte, len(b)-1)
		copy(out, b[1:])
		return string(out)
	}
}

// decodeUTF16 解 UTF-16（带 BOM）文本。
// 超出 BMP 的字符（emoji 等）在 UTF-16 里是代理对，必须经
// utf16.Decode 重组，直接当 uint16 写会碎成两个怪字符。
func decodeUTF16(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	big := true // ID3v2.3 默认高位优先
	switch {
	case b[0] == 0xFF && b[1] == 0xFE:
		big = false
	case b[0] == 0xFE && b[1] == 0xFF:
		big = true
	}
	var units []uint16
	for i := 2; i+1 < len(b); i += 2 {
		if big {
			units = append(units, uint16(b[i])<<8|uint16(b[i+1]))
		} else {
			units = append(units, uint16(b[i+1])<<8|uint16(b[i]))
		}
	}
	var sb strings.Builder
	for _, r := range utf16.Decode(units) {
		sb.WriteRune(r)
	}
	return sb.String()
}
