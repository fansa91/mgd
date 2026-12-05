package id3

import (
	"encoding/binary"
	"strings"
)

// Matroska (MKV) 用自己的标签机制（Tags 元素），不是 ID3。
// 下面是最小可用的实现：把标题/艺术家/专辑写进全局 Tags，
// 把封面作为附加文件（attachment）嵌入。

const (
	mkvEBMLID  = 0x1A45DFA3
	mkvSegment = 0x18538067
	mkvTags    = 0x1254C367
	mkvTag     = 0x7373
	mkvSimple  = 0x67C8
	mkvTargets = 0x63C0
	mkvAttach  = 0x1941A469
	mkvMime    = 0x4660
	mkvData    = 0x465C
	mkvName    = 0x45A3
	mkvDesc    = 0x4487
)

// WriteMKVTags 把标签写进 MKV 文件。
//
// Matroska 的 Tags 是一个 Segment 级元素，理论上可以追加到文件末尾；
// 但更稳妥的做法是插入到 Tracks 之后、Cluster 之前。这里采用
// 「在第一个 Cluster 之前插入 Tags 元素」的方式。
func WriteMKVTags(data []byte, tag *Tag) ([]byte, error) {
	if len(data) < 4 || binary.BigEndian.Uint32(data[:4]) != mkvEBMLID {
		return data, nil
	}
	if tag == nil {
		return data, nil
	}

	payload := buildMKVTags(tag)
	if len(payload) == 0 {
		return data, nil
	}
	element := encodeVInt(mkvTags, uint64(len(payload)))
	element = append(element, payload...)

	// 找到第一个 Cluster（0x1F43B675）所在位置，在它前面插入。
	pos := findEBML(data, 4, mkvCluster)
	if pos < 0 {
		// 找不到 Cluster，就追加到文件末尾（放在 Cues 之前更规范，
		// 但直接追加对绝大多数播放器也有效）。
		return append(data, element...), nil
	}
	out := make([]byte, 0, len(data)+len(element))
	out = append(out, data[:pos]...)
	out = append(out, element...)
	out = append(out, data[pos:]...)
	return out, nil
}

const mkvCluster = 0x1F43B675

// buildMKVTags 生成 Tags 元素的负载。
func buildMKVTags(tag *Tag) []byte {
	var simple []byte
	add := func(name, value string) {
		if value == "" {
			return
		}
		nameBytes := []byte(name)
		valBytes := []byte(value)
		e := encodeVInt(mkvSimple, uint64(len(nameBytes)+len(valBytes)))
		e = append(e, nameBytes...)
		e = append(e, valBytes...)
		simple = append(simple, e...)
	}
	add("TITLE", tag.Title)
	add("ARTIST", tag.Artist)
	add("ALBUM", tag.Album)
	add("GENRE", tag.Genre)
	add("DATE", tag.Year)

	if len(simple) == 0 && (tag.Picture == nil || len(tag.Picture.Data) == 0) {
		return nil
	}

	// Targets（空表示全局标签）
	targets := encodeVInt(mkvTargets, 0)

	tagElem := encodeVInt(mkvTag, uint64(len(targets)+len(simple)))
	tagElem = append(tagElem, targets...)
	tagElem = append(tagElem, simple...)

	// 封面作为附加文件
	if tag.Picture != nil && len(tag.Picture.Data) > 0 {
		p := tag.Picture
		mime := p.MimeType
		if mime == "" {
			mime = "image/jpeg"
		}
		name := "cover." + strings.TrimPrefix(mime, "image/")
		desc := "Cover"

		// FileName
		fn := encodeVInt(mkvName, uint64(len(name)))
		fn = append(fn, []byte(name)...)
		// FileMimeType
		mm := encodeVInt(mkvMime, uint64(len(mime)))
		mm = append(mm, []byte(mime)...)
		// FileDescription
		dd := encodeVInt(mkvDesc, uint64(len(desc)))
		dd = append(dd, []byte(desc)...)
		// FileData
		fd := encodeVInt(mkvData, uint64(len(p.Data)))
		fd = append(fd, p.Data...)

		attach := encodeVInt(mkvAttach, uint64(len(fn)+len(mm)+len(dd)+len(fd)))
		attach = append(attach, fn...)
		attach = append(attach, mm...)
		attach = append(attach, dd...)
		attach = append(attach, fd...)

		tagElem = append(tagElem, attach...)
	}

	return tagElem
}

// encodeVInt 按 Matroska 的可变长整数编码元素 ID 和长度。
func encodeVInt(id uint64, size uint64) []byte {
	var out []byte
	// 先按 ID 长度确定前缀字节数
	idLen := vintLen(id)
	out = append(out, encodeVIntBytes(id, idLen)...)

	// 长度用「描述长度」形式：最简洁的是直接用 1~8 字节
	sizeLen := vintLen(size)
	out = append(out, encodeVIntBytes(size, sizeLen)...)
	return out
}

// vintLen 计算某个值需要几个字节的 VINT。
func vintLen(v uint64) int {
	for i := 1; i <= 8; i++ {
		limit := uint64(1) << (7 * uint(i))
		if v < limit {
			return i
		}
	}
	return 8
}

// encodeVIntBytes 生成 Matroska VINT 字节。
//
// 长度字段（size）用的是「已知长度」形式，第一个字节的标志位全为 1；
// ID 字段用的是「保留形式」，第一个字节的标志位全为 0。
func encodeVIntBytes(v uint64, n int) []byte {
	out := make([]byte, n)
	for i := n - 1; i >= 0; i-- {
		out[i] = byte(v & 0xFF)
		v >>= 8
	}
	// 长度字段：标记为已知长度
	out[0] |= 0x80 >> uint(n-1)
	return out
}

// findEBML 在 data 中从 start 开始查找指定的元素 ID。
func findEBML(data []byte, start int, id uint64) int {
	idLen := vintLen(id)
	pattern := make([]byte, idLen)
	for i := idLen - 1; i >= 0; i-- {
		pattern[i] = byte(id & 0xFF)
		id >>= 8
	}
	// ID 字节的第一个标志位是 0
	pattern[0] &^= 0x80 >> uint(idLen-1)

	for i := start; i+idLen <= len(data); i++ {
		if string(data[i:i+idLen]) == string(pattern) {
			return i
		}
	}
	return -1
}
