package id3

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// MP4/M4A (AAC) 标签写入。
//
// MP4 容器（ISO BMFF）的标签在 `moov.udta.meta.ilst` 里，每个元数据项
// 形如 `©nam` + `data`（含类型标记 + locale + 内容）。
//
// 结构：
//
//	ftyp
//	moov
//	  udta
//	    meta            ← 4 字节 version/flags 前缀
//	      hdlr          ← handler（必须是 'mdir' + 'appl'）
//	      ilst
//	        ©nam  data  ← 标题
//	        ©ART  data  ← 艺术家
//	        ©alb  data  ← 专辑
//	        trkn  data  ← 音轨号
//	        disk  data  ← 碟片号
//	        ©lyr  data  ← 歌词
//	        covr  data  ← 封面（13 = JPEG，14 = PNG）
//
// 说明：
//   - 如果文件已有 `moov.udta.meta.ilst`，就地替换对应条目；
//   - 如果没有 `udta`，就新建 `udta` 挂到 `moov` 下；
//   - 如果连 `moov` 都没有（裸 AAC 码流），无法写标签，返回错误。
//
// 汽水音乐下载的是 AAC/M4A，走这里。

// MP4 数据类型标记（meta 里的 data box type 字段）。
const (
	mp4DataTypeImplicit = 0 // 隐式（用于二进制，如 trkn/disk）
	mp4DataTypeUTF8     = 1 // UTF-8 文本
	mp4DataTypeJPEG     = 13
	mp4DataTypePNG      = 14
)

// MP4 原子名。
const (
	mp4AtomMoov = "moov"
	mp4AtomUdta = "udta"
	mp4AtomMeta = "meta"
	mp4AtomIlst = "ilst"
	mp4AtomHdlr = "hdlr"
)

// mp4MetaItem 是一条 ilst 元数据项。
type mp4MetaItem struct {
	name string
	typ  uint32
	data []byte
}

// WriteMP4Tags 给 MP4/M4A 数据写入标签，返回新数据。
func WriteMP4Tags(data []byte, tag *Tag) ([]byte, error) {
	if tag == nil {
		return data, nil
	}
	if len(data) < 8 {
		return nil, errors.New("mp4: 数据过短")
	}
	// 找 moov
	moovStart, moovSize, err := mp4FindAtom(data, 0, len(data), mp4AtomMoov)
	if err != nil {
		return nil, err
	}
	moovBody := data[moovStart : moovStart+moovSize]

	// 在 moov 内找 udta
	udtaStart, udtaSize, uErr := mp4FindAtom(moovBody, 0, len(moovBody), mp4AtomUdta)
	if uErr != nil {
		// 没有 udta：新建并挂到 moov 末尾
		newUdta := mp4BuildUdta(tag)
		newMoov := append([]byte{}, moovBody...)
		newMoov = append(newMoov, newUdta...)
		out := append([]byte{}, data[:moovStart-8]...)
		out = append(out, mp4Box(mp4AtomMoov, newMoov)...)
		out = append(out, data[moovStart+moovSize:]...)
		return out, nil
	}

	udtaBody := moovBody[udtaStart : udtaStart+udtaSize]
	newUdta, err := mp4RewriteUdta(udtaBody, tag)
	if err != nil {
		return nil, err
	}
	// udtaStart 是 udta 的 body 起点，原子头在它前面 8 字节 —— 要跳过，
	// 否则旧头会留在新 udta 前面，破坏结构。
	newMoov := append([]byte{}, moovBody[:udtaStart-8]...)
	newMoov = append(newMoov, mp4Box(mp4AtomUdta, newUdta)...)
	newMoov = append(newMoov, moovBody[udtaStart+udtaSize:]...)

	out := append([]byte{}, data[:moovStart-8]...)
	out = append(out, mp4Box(mp4AtomMoov, newMoov)...)
	out = append(out, data[moovStart+moovSize:]...)
	return out, nil
}

// mp4RewriteUdta 重写 udta 内的 meta/ilst。
func mp4RewriteUdta(udta []byte, tag *Tag) ([]byte, error) {
	metaStart, metaSize, err := mp4FindAtom(udta, 0, len(udta), mp4AtomMeta)
	if err != nil {
		// udta 里没有 meta：直接建一个
		return mp4BuildUdta(tag), nil
	}
	metaBody := udta[metaStart : metaStart+metaSize]

	// meta 体前 4 字节是 version/flags
	if len(metaBody) < 4 {
		return nil, errors.New("mp4: meta 原子损坏")
	}
	header := metaBody[:4]
	rest := metaBody[4:]

	// 找 ilst
	ilstStart, ilstSize, iErr := mp4FindAtom(rest, 0, len(rest), mp4AtomIlst)
	if iErr != nil {
		newMeta := append([]byte{}, header...)
		newMeta = append(newMeta, mp4Box(mp4AtomHdlr, mp4BuildHdlr())...)
		newMeta = append(newMeta, mp4Box(mp4AtomIlst, mp4BuildIlst(tag))...)
		out := append([]byte{}, udta[:metaStart-8]...)
		out = append(out, mp4Box(mp4AtomMeta, newMeta)...)
		out = append(out, udta[metaStart+metaSize:]...)
		return out, nil
	}

	newIlst := mp4MergeIlst(rest[ilstStart:ilstStart+ilstSize], tag)
	// ilstStart 是 ilst 的 body 起点，原子头在它前面 8 字节 —— 要跳过，
	// 否则会把旧头和新头叠在一起。
	newRest := append([]byte{}, rest[:ilstStart-8]...)
	newRest = append(newRest, mp4Box(mp4AtomIlst, newIlst)...)
	newRest = append(newRest, rest[ilstStart+ilstSize:]...)

	newMeta := append([]byte{}, header...)
	newMeta = append(newMeta, newRest...)

	out := append([]byte{}, udta[:metaStart-8]...)
	out = append(out, mp4Box(mp4AtomMeta, newMeta)...)
	out = append(out, udta[metaStart+metaSize:]...)
	return out, nil
}

// mp4MergeIlst 把新标签项合并进已有 ilst（同名的替换，其余保留）。
func mp4MergeIlst(existing []byte, tag *Tag) []byte {
	items := mp4ParseIlst(existing)
	newItems := mp4BuildIlstItems(tag)

	// 用新项覆盖同名旧项
	byName := make(map[string][]byte, len(newItems))
	for _, it := range newItems {
		byName[it.name] = it.data
	}
	// 保留旧项（顺序），替换同名
	var out []byte
	for _, it := range items {
		if repl, ok := byName[it.name]; ok {
			out = append(out, mp4Box(it.name, repl)...)
			delete(byName, it.name)
			continue
		}
		out = append(out, mp4Box(it.name, it.data)...)
	}
	// 追加新项
	for _, it := range newItems {
		if _, ok := byName[it.name]; !ok {
			continue
		}
		out = append(out, mp4Box(it.name, it.data)...)
	}
	return out
}

// mp4ParseIlst 解析 ilst 内的条目。
func mp4ParseIlst(ilst []byte) []mp4MetaItem {
	var items []mp4MetaItem
	pos := 0
	for pos+8 <= len(ilst) {
		size := int(binary.BigEndian.Uint32(ilst[pos : pos+4]))
		name := string(ilst[pos+4 : pos+8])
		if size < 8 || pos+size > len(ilst) {
			break
		}
		items = append(items, mp4MetaItem{name: name, data: ilst[pos+8 : pos+size]})
		pos += size
	}
	return items
}

// mp4BuildUdta 构造完整的 udta（含 meta/ilst）。
func mp4BuildUdta(tag *Tag) []byte {
	meta := append([]byte{}, 0, 0, 0, 0) // version/flags
	meta = append(meta, mp4Box(mp4AtomHdlr, mp4BuildHdlr())...)
	meta = append(meta, mp4Box(mp4AtomIlst, mp4BuildIlst(tag))...)
	return mp4Box(mp4AtomUdta, mp4Box(mp4AtomMeta, meta))
}

// mp4BuildHdlr 构造 meta 必需的 hdlr 原子。
func mp4BuildHdlr() []byte {
	h := make([]byte, 0, 25)
	h = append(h, 0, 0, 0, 0) // version/flags
	h = append(h, 0, 0, 0, 0) // pre_defined
	h = append(h, 'm', 'd', 'i', 'r')
	h = append(h, 'a', 'p', 'p', 'l')
	h = append(h, 0, 0, 0, 0) // reserved
	h = append(h, 0, 0, 0, 0) // reserved
	return h
}

// mp4BuildIlst 构造 ilst 内容。
func mp4BuildIlst(tag *Tag) []byte {
	var out []byte
	for _, it := range mp4BuildIlstItems(tag) {
		out = append(out, mp4Box(it.name, it.data)...)
	}
	return out
}

// mp4BuildIlstItems 生成标签项列表。
func mp4BuildIlstItems(tag *Tag) []mp4MetaItem {
	var items []mp4MetaItem
	addText := func(name, text string) {
		if text == "" {
			return
		}
		items = append(items, mp4MetaItem{name: name, typ: mp4DataTypeUTF8, data: mp4DataBox(mp4DataTypeUTF8, []byte(text))})
	}
	// 注意：atom 名里的 '©' 用单字节 0xA9（latin1），
	// 这是 Apple / FFmpeg 的惯例；写成 UTF-8 的 0xC2 0xA9 反而不对。
	addText("\xa9nam", tag.Title)
	addText("\xa9ART", tag.Artist)
	addText("\xa9alb", tag.Album)
	addText("\xa9day", tag.Year)
	addText("\xa9gen", tag.Genre)

	if tag.TrackNo != "" {
		items = append(items, mp4MetaItem{name: "trkn", typ: mp4DataTypeImplicit, data: mp4DataBox(mp4DataTypeImplicit, mp4BuildTrack(tag.TrackNo, tag.TrackTotal))})
	}
	if tag.DiscNo != "" {
		items = append(items, mp4MetaItem{name: "disk", typ: mp4DataTypeImplicit, data: mp4DataBox(mp4DataTypeImplicit, mp4BuildTrack(tag.DiscNo, tag.DiscTotal))})
	}
	if tag.Lyrics != "" {
		items = append(items, mp4MetaItem{name: "\xa9lyr", typ: mp4DataTypeUTF8, data: mp4DataBox(mp4DataTypeUTF8, []byte(tag.Lyrics))})
	}
	if tag.Translation != "" {
		items = append(items, mp4MetaItem{name: "\xa9lyr", typ: mp4DataTypeUTF8, data: mp4DataBox(mp4DataTypeUTF8, []byte(tag.Lyrics+"\n"+tag.Translation))})
	}
	if tag.Picture != nil && len(tag.Picture.Data) > 0 {
		typ := uint32(mp4DataTypeJPEG)
		if tag.Picture.MimeType == "image/png" {
			typ = mp4DataTypePNG
		}
		items = append(items, mp4MetaItem{name: "covr", typ: typ, data: mp4DataBox(typ, tag.Picture.Data)})
	}
	return items
}

// mp4DataBox 构造 ilst 条目里的 data 原子。
// 结构：size(4) + 'data'(4) + type(4) + locale(4) + 内容
func mp4DataBox(typ uint32, content []byte) []byte {
	out := make([]byte, 0, 16+len(content))
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], uint32(16+len(content)))
	out = append(out, buf[:]...)
	out = append(out, 'd', 'a', 't', 'a')
	// type（低 24 位是数据类型，高 8 位是 WellKnownType 标志）
	binary.BigEndian.PutUint32(buf[:], typ&0x00ffffff)
	out = append(out, buf[:]...)
	// locale（0 = 未知）
	binary.BigEndian.PutUint32(buf[:], 0)
	out = append(out, buf[:]...)
	out = append(out, content...)
	return out
}

// mp4BuildTrack 构造 trkn/disk 的二进制内容：2 字节 padding + 2 字节编号 + 2 字节总数。
func mp4BuildTrack(no, total string) []byte {
	n := atoiSafe(no)
	t := atoiSafe(total)
	out := make([]byte, 8)
	binary.BigEndian.PutUint16(out[2:4], uint16(n))
	binary.BigEndian.PutUint16(out[4:6], uint16(t))
	return out
}

// atoiSafe 解析数字，失败返回 0。
func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// mp4Box 构造一个原子（size + type + payload）。
func mp4Box(name string, payload []byte) []byte {
	size := 8 + len(payload)
	out := make([]byte, 0, size)
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], uint32(size))
	out = append(out, buf[:]...)
	out = append(out, name...)
	out = append(out, payload...)
	return out
}

// mp4FindAtom 在 data 的 [start,end) 区间里查找指定原子。
// 返回原子 body 的起始偏移与 body 长度（不含 8 字节原子头）。
func mp4FindAtom(data []byte, start, end int, name string) (int, int, error) {
	pos := start
	for pos+8 <= end {
		size := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		typ := string(data[pos+4 : pos+8])
		if size == 1 {
			// 64 位长度
			if pos+16 > end {
				return 0, 0, fmt.Errorf("mp4: 原子 %s 长度头损坏", name)
			}
			large := binary.BigEndian.Uint64(data[pos+8 : pos+16])
			if large > uint64(end-pos) {
				return 0, 0, fmt.Errorf("mp4: 原子 %s 长度越界", name)
			}
			size = int(large)
		} else if size == 0 {
			size = end - pos
		}
		if size < 8 || pos+size > end {
			return 0, 0, fmt.Errorf("mp4: 未找到原子 %s", name)
		}
		if typ == name {
			return pos + 8, size - 8, nil
		}
		pos += size
	}
	return 0, 0, fmt.Errorf("mp4: 未找到原子 %s", name)
}
