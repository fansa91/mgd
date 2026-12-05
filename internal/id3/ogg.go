package id3

import (
	"encoding/binary"
	"strings"
)

// Ogg 同样用 Vorbis Comment 承载元数据，但封装在 Ogg 页（page）里。
//
// Ogg 文件结构：
//
//	"OggS" | version(1) | header_type(1) | granule(8) | serial(4) | seq(4) | crc(4) | seg_table | payload
//
// 每一页最多 255 个 segment（lacing value），segment 长度 <= 255，
// 一个 comment 包需要放进连续的页里。这里用「重新分页」的方式，
// 把原来的音频页原样保留，把新的 comment 页插在识别头之后。

const (
	oggCaptureHeader = 0x01
	oggContinuation  = 0x00
	oggEndOfStream   = 0x04
	oggContinuedPkt  = 0x01
)

// WriteOGGTags 给 Ogg 文件写入 Vorbis Comment + 封面。
func WriteOGGTags(data []byte, tag *Tag) ([]byte, error) {
	if len(data) < 4 || string(data[:4]) != "OggS" {
		return data, nil
	}
	if tag == nil {
		return data, nil
	}

	payload := buildOggCommentPacket(tag)
	if len(payload) == 0 {
		return data, nil
	}

	// 解析所有页
	type oggPage struct {
		raw []byte
	}
	var pages []oggPage
	off := 0
	for off+27 <= len(data) {
		if string(data[off:off+4]) != "OggS" {
			break
		}
		nseg := int(data[off+26])
		segsEnd := off + 27 + nseg
		if segsEnd > len(data) {
			break
		}
		bodyLen := 0
		for i := 0; i < nseg; i++ {
			bodyLen += int(data[off+27+i])
		}
		pageEnd := segsEnd + bodyLen
		if pageEnd > len(data) {
			break
		}
		pages = append(pages, oggPage{raw: data[off:pageEnd]})
		off = pageEnd
	}
	if len(pages) == 0 {
		return data, nil
	}

	// 找到第一个音频页（识别头之后），把 comment 页插在它前面
	insertAt := 0
	for i, p := range pages {
		if len(p.raw) > 27 && p.raw[27] == 0x01 && len(p.raw) > 28 {
			// 段长为 1 且 payload 以 \x01vorbis 开头 -> 识别头
			if strings.Contains(string(p.raw[28:]), "vorbis") {
				insertAt = i + 1
				break
			}
		}
	}
	if insertAt == 0 {
		insertAt = 1
	}

	commentPage := buildOggCommentPage(pages[0].raw, payload)

	out := make([]byte, 0, len(data)+len(commentPage))
	for i, p := range pages {
		if i == insertAt {
			out = append(out, commentPage...)
		}
		out = append(out, p.raw...)
	}
	return out, nil
}

// buildOggCommentPacket 组装 Vorbis Comment 包。
// Vorbis 的 comment 包以 0x03 开头（comment header）。
func buildOggCommentPacket(tag *Tag) []byte {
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
	add("LYRICS", tag.Lyrics)
	add("TRANSLATION", tag.Translation)

	if len(entries) == 0 && (tag.Picture == nil || len(tag.Picture.Data) == 0) {
		return nil
	}

	// 封面作为 METADATA_BLOCK_PICTURE（base64 编码的 FLAC PICTURE 块）
	// 它也是一条 comment，所以必须计入条目数。
	pictureEntry := ""
	if tag.Picture != nil && len(tag.Picture.Data) > 0 {
		pic := buildFLACPicture(tag)
		pictureEntry = "METADATA_BLOCK_PICTURE=" + base64Encode(pic)
	}
	commentCount := len(entries)
	if pictureEntry != "" {
		commentCount++
	}

	var b []byte
	b = append(b, 0x03)
	// 包标识 "vorbis"（6 字节）—— 漏掉它解码器就认不出这是 comment 包
	b = append(b, []byte("vorbis")...)
	// vendor length (LE) + vendor
	vendor := "mgd"
	b = appendUint32LE(b, uint32(len(vendor)))
	b = append(b, []byte(vendor)...)
	// comment count (LE) —— 必须包含封面那条
	b = appendUint32LE(b, uint32(commentCount))
	for _, e := range entries {
		b = appendUint32LE(b, uint32(len(e)))
		b = append(b, []byte(e)...)
	}
	if pictureEntry != "" {
		b = appendUint32LE(b, uint32(len(pictureEntry)))
		b = append(b, []byte(pictureEntry)...)
	}
	// framing bit
	b = append(b, 0x01)
	return b
}

// buildOggCommentPage 把一个包封装成一页（或多页）。
func buildOggCommentPage(firstPage []byte, payload []byte) []byte {
	// 复用第一页的 serial number 和 sequence number
	var serial, seq uint32
	if len(firstPage) >= 18 {
		serial = binary.LittleEndian.Uint32(firstPage[14:18])
	}
	if len(firstPage) >= 22 {
		seq = binary.LittleEndian.Uint32(firstPage[18:22])
	}

	// 一个 Ogg 页最多 255 个 segment，每个 segment 最多 255 字节，
	// 所以单页最多 65025 字节。包超过一页时：
	//   后续页的 segment table 以 255 开头表示「包未结束」，
	//   最后一个 segment 长度 < 255 表示「包在此结束」。
	// 一个包若长度恰好是 255 的整数倍，需要额外的 0 长 segment 来终止。
	const maxSegments = 255
	const maxSegmentPayload = 255

	var pages [][]byte
	seqNo := seq

	for offset := 0; offset < len(payload); {
		remaining := len(payload) - offset

		// 本页能放多少个 segment？
		// 每段最多 255 字节。若剩下的数据需要 n 个 255 段再加一个收尾段，
		// 那么 n*255 + 1 个 segment 才够；n*255 个不够（还需要结束标记）。
		fullSegs := remaining / maxSegmentPayload
		needsTerminator := remaining%maxSegmentPayload == 0
		segsNeeded := fullSegs
		if needsTerminator {
			segsNeeded++
		} else {
			segsNeeded++ // 最后一段是余数
		}
		maxSegs := segsNeeded
		if maxSegs > maxSegments {
			maxSegs = maxSegments
		}
		if maxSegs < 1 {
			maxSegs = 1
		}

		var segs []byte
		var body []byte
		for i := 0; i < maxSegs && offset < len(payload); i++ {
			n := len(payload) - offset
			if n > maxSegmentPayload {
				n = maxSegmentPayload
			}
			segs = append(segs, byte(n))
			body = append(body, payload[offset:offset+n]...)
			offset += n
		}
		// 本页正好把包切完，但最后一个 segment 是满 255 字节 ->
		// 需要补一个 0 长 segment 表示包结束，否则解码器会以为包还��续。
		if offset >= len(payload) && len(segs) > 0 && segs[len(segs)-1] == maxSegmentPayload {
			segs = append(segs, 0)
		}

		page := make([]byte, 0, 27+len(segs)+len(body))
		page = append(page, 'O', 'g', 'g', 'S')
		page = append(page, 0x00)               // version
		page = append(page, 0x00)               // header type
		page = append(page, make([]byte, 8)...) // granule position
		var b4 [4]byte
		binary.LittleEndian.PutUint32(b4[:], serial)
		page = append(page, b4[:]...)
		binary.LittleEndian.PutUint32(b4[:], seqNo)
		page = append(page, b4[:]...)
		seqNo++
		page = append(page, make([]byte, 4)...) // crc placeholder
		page = append(page, byte(len(segs)))
		page = append(page, segs...)
		page = append(page, body...)

		crc := oggCRC(page)
		binary.LittleEndian.PutUint32(page[22:26], crc)
		pages = append(pages, page)
	}

	out := make([]byte, 0, len(payload)+64)
	for _, p := range pages {
		out = append(out, p...)
	}
	return out
}

// oggCRC 计算 Ogg 页的 CRC32。
func oggCRC(data []byte) uint32 {
	const (
		poly = 0x04c11db7
	)
	crc := uint32(0)
	for _, b := range data {
		crc ^= uint32(b) << 24
		for i := 0; i < 8; i++ {
			if crc&0x80000000 != 0 {
				crc = (crc << 1) ^ poly
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

// base64Encode 是标准 base64 编码（避免额外依赖）。
func base64Encode(data []byte) string {
	const chars = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var sb strings.Builder
	for i := 0; i < len(data); i += 3 {
		var b [3]byte
		n := copy(b[:], data[i:])
		sb.WriteByte(chars[b[0]>>2])
		sb.WriteByte(chars[(b[0]&0x03)<<4|b[1]>>4])
		if n > 1 {
			sb.WriteByte(chars[(b[1]&0x0f)<<2|b[2]>>6])
		} else {
			sb.WriteByte('=')
		}
		if n > 2 {
			sb.WriteByte(chars[b[2]&0x3f])
		} else {
			sb.WriteByte('=')
		}
	}
	return sb.String()
}
