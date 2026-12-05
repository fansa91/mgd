package id3

import (
	"encoding/binary"
	"strings"
)

// FLAC 用 Vorbis Comment 承载元数据，不是 ID3。
// 下面是最小可用的 VORBIS_COMMENT 写入实现。

const (
	flacVorbisCommentType = 4
	flacPictureType       = 6
)

// WriteFLACTags 把标签写进 FLAC 文件（原地修改）。
//
// FLAC 的元数据块布局：
//
//	"fLaC" | METADATA_BLOCK_HEADER | METADATA_BLOCK_DATA ...
//
// 这里只处理 STREAMINFO（块 0，必须是第一个），把 Vorbis Comment
// 和 Picture 块插到它后面，并更新文件头的块类型标记。
func WriteFLACTags(data []byte, tag *Tag) ([]byte, error) {
	if len(data) < 4 || string(data[:4]) != "fLaC" {
		return data, nil
	}
	if tag == nil {
		return data, nil
	}

	// 解析现有元数据块
	type block struct {
		isLast bool
		typ    int
		body   []byte
	}
	var blocks []block
	off := 4
	for off+4 <= len(data) {
		hdr := data[off]
		size := int(data[off+1])<<16 | int(data[off+2])<<8 | int(data[off+3])
		if off+4+size > len(data) {
			break
		}
		blocks = append(blocks, block{
			isLast: hdr&0x80 != 0,
			typ:    int(hdr & 0x7F),
			body:   data[off+4 : off+4+size],
		})
		off += 4 + size
		if hdr&0x80 != 0 {
			break
		}
	}
	audio := data[off:]

	// 组装新的元数据块：保留原有块（去掉旧的 VORBIS_COMMENT / PICTURE），
	// 再追加我们写的。
	var newBlocks []block
	for _, b := range blocks {
		if b.typ == flacVorbisCommentType || b.typ == flacPictureType {
			continue
		}
		newBlocks = append(newBlocks, block{typ: b.typ, body: b.body})
	}

	if vc := buildVorbisComment(tag); len(vc) > 0 {
		newBlocks = append(newBlocks, block{typ: flacVorbisCommentType, body: vc})
	}
	if pic := buildFLACPicture(tag); len(pic) > 0 {
		newBlocks = append(newBlocks, block{typ: flacPictureType, body: pic})
	}
	if len(newBlocks) == 0 {
		return data, nil
	}

	out := make([]byte, 0, len(data)+1024)
	out = append(out, "fLaC"...)
	for i, b := range newBlocks {
		hdr := byte(b.typ & 0x7F)
		if i == len(newBlocks)-1 {
			hdr |= 0x80
		}
		out = append(out, hdr,
			byte(len(b.body)>>16), byte(len(b.body)>>8), byte(len(b.body)))
		out = append(out, b.body...)
	}
	out = append(out, audio...)
	return out, nil
}

// buildVorbisComment 生成 VORBIS_COMMENT 块内容。
func buildVorbisComment(tag *Tag) []byte {
	var entries []string
	add := func(key, value string) {
		if value != "" {
			entries = append(entries, key+"="+value)
		}
	}
	add("TITLE", tag.Title)
	add("ARTIST", tag.Artist)
	add("ALBUM", tag.Album)
	add("GENRE", tag.Genre)
	add("DATE", tag.Year)
	add("TRACKNUMBER", tag.TrackNo)
	add("TRACKTOTAL", tag.TrackTotal)
	add("DISCNUMBER", tag.DiscNo)
	add("DISCTOTAL", tag.DiscTotal)
	// LYRICS 与 TRANSLATION 用 Vorbis Comment 的标准字段名
	add("LYRICS", tag.Lyrics)
	add("TRANSLATION", tag.Translation)

	if len(entries) == 0 {
		return nil
	}

	var b []byte
	// vendor string（长度 + 内容）
	b = appendUint32LE(b, uint32(len("mgd")))
	b = append(b, []byte("mgd")...)
	// comment 数量
	b = appendUint32LE(b, uint32(len(entries)))
	for _, e := range entries {
		b = appendUint32LE(b, uint32(len(e)))
		b = append(b, []byte(e)...)
	}
	return b
}

// buildFLACPicture 生成 PICTURE 块内容。
func buildFLACPicture(tag *Tag) []byte {
	if tag.Picture == nil || len(tag.Picture.Data) == 0 {
		return nil
	}
	p := tag.Picture

	mime := p.MimeType
	if mime == "" {
		mime = "image/jpeg"
	}
	mime = strings.ToLower(mime)

	var b []byte
	// picture type（3 = 封面）
	b = appendUint32BE(b, uint32(p.PictureType))
	// mime length + mime
	b = appendUint32BE(b, uint32(len(mime)))
	b = append(b, []byte(mime)...)
	// description length（空）
	b = appendUint32BE(b, 0)
	// width / height / depth / colors（未知填 0）
	b = appendUint32BE(b, 0)
	b = appendUint32BE(b, 0)
	b = appendUint32BE(b, 0)
	b = appendUint32BE(b, 0)
	// data length + data
	b = appendUint32BE(b, uint32(len(p.Data)))
	b = append(b, p.Data...)
	return b
}

func appendUint32LE(b []byte, v uint32) []byte {
	var tmp [4]byte
	binary.LittleEndian.PutUint32(tmp[:], v)
	return append(b, tmp[:]...)
}

func appendUint32BE(b []byte, v uint32) []byte {
	var tmp [4]byte
	binary.BigEndian.PutUint32(tmp[:], v)
	return append(b, tmp[:]...)
}
