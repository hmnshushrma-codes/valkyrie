// Package meta reads capture dates from photo and video files without
// external tools. Every reader works on an io.ReaderAt, checks every offset
// against the file size and reads only small, bounded pieces, so a damaged
// or hostile file cannot make it allocate much memory or loop for long.
package meta

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"time"
)

// ErrNoDate means the file carries no usable date.
var ErrNoDate = errors.New("no date in metadata")

const (
	tagExifIFD          = 0x8769
	tagDateTimeOriginal = 0x9003
	tagDateDigitized    = 0x9004
	maxIFDEntries       = 1024
)

// region is a bounded window into a file.
type region struct {
	r    io.ReaderAt
	off  int64
	size int64
}

func (g region) read(off int64, n int) ([]byte, error) {
	if off < 0 || n < 0 || off+int64(n) > g.size {
		return nil, ErrNoDate
	}
	buf := make([]byte, n)
	if _, err := g.r.ReadAt(buf, g.off+off); err != nil {
		return nil, ErrNoDate
	}
	return buf, nil
}

// exifFromTIFF reads the capture date from a TIFF structure (the body of an
// EXIF block, or a whole TIFF/DNG file). The time has no zone: EXIF stores the
// camera's wall-clock time, so it is returned in time.Local unchanged.
func exifFromTIFF(g region) (time.Time, error) {
	hdr, err := g.read(0, 8)
	if err != nil {
		return time.Time{}, err
	}
	var bo binary.ByteOrder
	switch string(hdr[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return time.Time{}, ErrNoDate
	}
	// 42 is TIFF. Olympus ORF ("IIRO", "IIRS") and Panasonic RW2 ("IIU")
	// use their own magic number with the same structure.
	switch bo.Uint16(hdr[2:]) {
	case 42, 0x4f52, 0x5352, 0x55:
	default:
		return time.Time{}, ErrNoDate
	}
	ifd0 := int64(bo.Uint32(hdr[4:]))
	exifOff, ok, err := findTag(g, bo, ifd0, tagExifIFD)
	if err != nil || !ok {
		return time.Time{}, ErrNoDate
	}
	for _, tag := range []uint16{tagDateTimeOriginal, tagDateDigitized} {
		if t, err := readDateTag(g, bo, int64(exifOff), tag); err == nil {
			return t, nil
		}
	}
	return time.Time{}, ErrNoDate
}

// findTag returns the LONG value of tag in the IFD at off.
func findTag(g region, bo binary.ByteOrder, off int64, tag uint16) (uint32, bool, error) {
	ent, err := ifdEntry(g, bo, off, tag)
	if err != nil || ent == nil {
		return 0, false, err
	}
	typ := bo.Uint16(ent[2:])
	if typ != 4 && typ != 13 { // LONG or IFD
		return 0, false, nil
	}
	return bo.Uint32(ent[8:]), true, nil
}

func ifdEntry(g region, bo binary.ByteOrder, off int64, tag uint16) ([]byte, error) {
	cnt, err := g.read(off, 2)
	if err != nil {
		return nil, err
	}
	n := int(bo.Uint16(cnt))
	if n > maxIFDEntries {
		return nil, ErrNoDate
	}
	entries, err := g.read(off+2, n*12)
	if err != nil {
		return nil, err
	}
	for i := 0; i < n; i++ {
		e := entries[i*12 : i*12+12]
		if bo.Uint16(e) == tag {
			return e, nil
		}
	}
	return nil, nil
}

func readDateTag(g region, bo binary.ByteOrder, ifd int64, tag uint16) (time.Time, error) {
	ent, err := ifdEntry(g, bo, ifd, tag)
	if err != nil || ent == nil {
		return time.Time{}, ErrNoDate
	}
	if bo.Uint16(ent[2:]) != 2 { // ASCII
		return time.Time{}, ErrNoDate
	}
	count := bo.Uint32(ent[4:])
	if count < 19 || count > 64 {
		return time.Time{}, ErrNoDate
	}
	val, err := g.read(int64(bo.Uint32(ent[8:])), int(count))
	if err != nil {
		return time.Time{}, ErrNoDate
	}
	return parseExifTime(string(val))
}

func parseExifTime(s string) (time.Time, error) {
	s = strings.TrimRight(s, "\x00 ")
	if len(s) < 19 {
		return time.Time{}, ErrNoDate
	}
	t, err := time.ParseInLocation("2006:01:02 15:04:05", s[:19], time.Local)
	if err != nil || t.Year() < 1900 {
		return time.Time{}, ErrNoDate
	}
	return t, nil
}

// ExifJPEG reads the capture date from a JPEG file.
func ExifJPEG(r io.ReaderAt, size int64) (time.Time, error) {
	g := region{r: r, size: size}
	soi, err := g.read(0, 2)
	if err != nil || soi[0] != 0xFF || soi[1] != 0xD8 {
		return time.Time{}, ErrNoDate
	}
	off := int64(2)
	// EXIF lives in an APP1 segment near the start; give up after a few segments.
	for i := 0; i < 64; i++ {
		h, err := g.read(off, 4)
		if err != nil || h[0] != 0xFF {
			return time.Time{}, ErrNoDate
		}
		marker := h[1]
		if marker == 0xDA || marker == 0xD9 { // start of scan or end of image
			return time.Time{}, ErrNoDate
		}
		segLen := int64(binary.BigEndian.Uint16(h[2:]))
		if segLen < 2 {
			return time.Time{}, ErrNoDate
		}
		if marker == 0xE1 && segLen >= 8 {
			id, err := g.read(off+4, 6)
			if err == nil && bytes.Equal(id, []byte("Exif\x00\x00")) {
				body := off + 10
				return exifFromTIFF(region{r: r, off: body, size: min(segLen-8, size-body)})
			}
		}
		off += 2 + segLen
	}
	return time.Time{}, ErrNoDate
}

// ExifTIFF reads the capture date from a TIFF-based file such as DNG.
func ExifTIFF(r io.ReaderAt, size int64) (time.Time, error) {
	return exifFromTIFF(region{r: r, size: size})
}

// ExifPNG reads the capture date from a PNG eXIf chunk.
func ExifPNG(r io.ReaderAt, size int64) (time.Time, error) {
	g := region{r: r, size: size}
	sig, err := g.read(0, 8)
	if err != nil || !bytes.Equal(sig, []byte("\x89PNG\r\n\x1a\n")) {
		return time.Time{}, ErrNoDate
	}
	off := int64(8)
	// eXIf may come before or after the image data; chunk headers are cheap to skip.
	for i := 0; i < 100000; i++ {
		h, err := g.read(off, 8)
		if err != nil {
			return time.Time{}, ErrNoDate
		}
		n := int64(binary.BigEndian.Uint32(h))
		switch string(h[4:]) {
		case "eXIf":
			if off+8+n > size {
				return time.Time{}, ErrNoDate
			}
			return exifFromTIFF(region{r: r, off: off + 8, size: n})
		case "IEND":
			return time.Time{}, ErrNoDate
		}
		off += 12 + n
	}
	return time.Time{}, ErrNoDate
}
