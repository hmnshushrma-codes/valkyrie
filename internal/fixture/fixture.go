// Package fixture builds small, valid media files in memory for tests, so the
// repository needs no binary sample files. It is imported only by tests.
package fixture

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"time"
)

// TIFF returns a little-endian TIFF structure whose EXIF IFD holds
// DateTimeOriginal set to t (written as wall-clock time, as cameras do).
func TIFF(t time.Time) []byte {
	date := []byte(t.Format("2006:01:02 15:04:05") + "\x00") // 20 bytes
	var b bytes.Buffer
	le := binary.LittleEndian
	w := func(v any) { _ = binary.Write(&b, le, v) }
	b.WriteString("II")
	w(uint16(42))
	w(uint32(8)) // IFD0 at 8
	// IFD0: one entry, ExifIFD pointer
	w(uint16(1))
	w(uint16(0x8769))
	w(uint16(4))
	w(uint32(1))
	w(uint32(26)) // ExifIFD at 8+2+12+4 = 26
	w(uint32(0))
	// ExifIFD: one entry, DateTimeOriginal
	w(uint16(1))
	w(uint16(0x9003))
	w(uint16(2))
	w(uint32(len(date)))
	w(uint32(44)) // value at 26+2+12+4 = 44
	w(uint32(0))
	b.Write(date)
	return b.Bytes()
}

// JPEG returns a minimal JPEG with an EXIF capture date, plus some payload.
func JPEG(t time.Time, payload string) []byte {
	tiff := TIFF(t)
	var b bytes.Buffer
	b.Write([]byte{0xFF, 0xD8})
	// An APP0 segment first, as real files have.
	b.Write([]byte{0xFF, 0xE0, 0x00, 0x07})
	b.WriteString("JFIF\x00")
	b.Write([]byte{0xFF, 0xE1})
	_ = binary.Write(&b, binary.BigEndian, uint16(2+6+len(tiff)))
	b.WriteString("Exif\x00\x00")
	b.Write(tiff)
	b.Write([]byte{0xFF, 0xDA, 0x00, 0x02})
	b.WriteString(payload)
	b.Write([]byte{0xFF, 0xD9})
	return b.Bytes()
}

// PlainJPEG returns a JPEG without EXIF.
func PlainJPEG(payload string) []byte {
	var b bytes.Buffer
	b.Write([]byte{0xFF, 0xD8, 0xFF, 0xDA, 0x00, 0x02})
	b.WriteString(payload)
	b.Write([]byte{0xFF, 0xD9})
	return b.Bytes()
}

// PNG returns a PNG with an eXIf chunk placed after the image data.
func PNG(t time.Time) []byte {
	var b bytes.Buffer
	b.WriteString("\x89PNG\r\n\x1a\n")
	chunk := func(typ string, data []byte) {
		_ = binary.Write(&b, binary.BigEndian, uint32(len(data)))
		b.WriteString(typ)
		b.Write(data)
		_ = binary.Write(&b, binary.BigEndian, crc32.ChecksumIEEE(append([]byte(typ), data...)))
	}
	chunk("IHDR", make([]byte, 13))
	chunk("IDAT", []byte("not really pixels"))
	chunk("eXIf", TIFF(t))
	chunk("IEND", nil)
	return b.Bytes()
}

func box(typ string, payload ...[]byte) []byte {
	n := 8
	for _, p := range payload {
		n += len(p)
	}
	var b bytes.Buffer
	_ = binary.Write(&b, binary.BigEndian, uint32(n))
	b.WriteString(typ)
	for _, p := range payload {
		b.Write(p)
	}
	return b.Bytes()
}

func be32(v uint32) []byte { return binary.BigEndian.AppendUint32(nil, v) }
func be16(v uint16) []byte { return binary.BigEndian.AppendUint16(nil, v) }

// MP4 returns a minimal MP4 whose movie header records created (in UTC).
// version selects a 32-bit (0) or 64-bit (1) mvhd. A zero time writes 0.
func MP4(created time.Time, version byte, payload string) []byte {
	var secs uint64
	if !created.IsZero() {
		secs = uint64(created.Sub(time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)) / time.Second)
	}
	var mvhd []byte
	if version == 1 {
		mvhd = append([]byte{1, 0, 0, 0}, binary.BigEndian.AppendUint64(nil, secs)...)
		mvhd = append(mvhd, make([]byte, 8+4+8+80)...)
	} else {
		mvhd = append([]byte{0, 0, 0, 0}, be32(uint32(secs))...)
		mvhd = append(mvhd, make([]byte, 4+4+4+80)...)
	}
	ftyp := box("ftyp", []byte("isom"), be32(0x200), []byte("isomiso2mp41"))
	mdat := box("mdat", []byte(payload))
	// mdat before moov, as many cameras write it.
	return bytes.Join([][]byte{ftyp, mdat, box("moov", box("mvhd", mvhd))}, nil)
}

// HEIC returns a minimal HEIF file with an Exif item holding t.
func HEIC(t time.Time) []byte {
	exif := append(be32(6), []byte("Exif\x00\x00")...)
	exif = append(exif, TIFF(t)...)
	ftyp := box("ftyp", []byte("heic"), be32(0), []byte("mif1heic"))
	infe := box("infe", []byte{2, 0, 0, 0}, be16(1), be16(0), []byte("Exif"), []byte{0})
	iinf := box("iinf", []byte{0, 0, 0, 0}, be16(1), infe)
	build := func(off uint32) []byte {
		iloc := box("iloc", []byte{0, 0, 0, 0}, []byte{0x44, 0x00}, be16(1),
			be16(1), be16(0), be16(1), be32(off), be32(uint32(len(exif))))
		return box("meta", []byte{0, 0, 0, 0}, iinf, iloc)
	}
	meta := build(0)
	off := uint32(len(ftyp) + len(meta) + 8) // mdat header
	meta = build(off)
	return bytes.Join([][]byte{ftyp, meta, box("mdat", exif)}, nil)
}
