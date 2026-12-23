package meta

import (
	"encoding/binary"
	"io"
	"time"
)

// box is one ISO base media file format box (an "atom" in QuickTime terms).
type box struct {
	typ     string
	payload int64 // offset of the payload, relative to the region
	end     int64 // offset just past the box
}

const maxBoxes = 10000

// eachBox calls fn for every box between off and end, stopping when fn
// returns true. Malformed sizes end the walk with ErrNoDate.
func eachBox(g region, off, end int64, fn func(b box) (bool, error)) error {
	for i := 0; off+8 <= end; i++ {
		if i >= maxBoxes {
			return ErrNoDate
		}
		h, err := g.read(off, 8)
		if err != nil {
			return err
		}
		size := int64(binary.BigEndian.Uint32(h))
		hdr := int64(8)
		switch size {
		case 0:
			size = end - off
		case 1:
			l, err := g.read(off+8, 8)
			if err != nil {
				return err
			}
			u := binary.BigEndian.Uint64(l)
			if u > uint64(end-off) {
				return ErrNoDate
			}
			size, hdr = int64(u), 16
		}
		if size < hdr || off+size > end {
			return ErrNoDate
		}
		stop, err := fn(box{typ: string(h[4:8]), payload: off + hdr, end: off + size})
		if err != nil || stop {
			return err
		}
		off += size
	}
	return nil
}

func findBox(g region, off, end int64, typ string) (box, bool, error) {
	var found box
	ok := false
	err := eachBox(g, off, end, func(b box) (bool, error) {
		if b.typ == typ {
			found, ok = b, true
			return true, nil
		}
		return false, nil
	})
	return found, ok, err
}

// macEpoch is the start of QuickTime time: 1904-01-01 00:00:00 UTC.
var macEpoch = time.Date(1904, 1, 1, 0, 0, 0, 0, time.UTC)

// VideoCreationTime reads the creation time from the movie header (mvhd) of
// an MP4 or MOV file. The value is returned as stored, in UTC. Some cameras
// write local wall-clock time here instead; callers decide how to read it.
// A zero or implausibly early value counts as missing.
func VideoCreationTime(r io.ReaderAt, size int64) (time.Time, error) {
	g := region{r: r, size: size}
	moov, ok, err := findBox(g, 0, size, "moov")
	if err != nil || !ok {
		return time.Time{}, ErrNoDate
	}
	mvhd, ok, err := findBox(g, moov.payload, moov.end, "mvhd")
	if err != nil || !ok {
		return time.Time{}, ErrNoDate
	}
	vf, err := g.read(mvhd.payload, 4)
	if err != nil {
		return time.Time{}, ErrNoDate
	}
	var secs uint64
	switch vf[0] {
	case 0:
		b, err := g.read(mvhd.payload+4, 4)
		if err != nil {
			return time.Time{}, ErrNoDate
		}
		secs = uint64(binary.BigEndian.Uint32(b))
	case 1:
		b, err := g.read(mvhd.payload+4, 8)
		if err != nil {
			return time.Time{}, ErrNoDate
		}
		secs = binary.BigEndian.Uint64(b)
	default:
		return time.Time{}, ErrNoDate
	}
	// Anything before 1971 is a camera that never set its clock, or
	// a value written from the Unix epoch by mistake.
	const minSecs = 67 * 365 * 24 * 3600
	const maxSecs = 400 * 365 * 24 * 3600
	if secs < minSecs || secs > maxSecs {
		return time.Time{}, ErrNoDate
	}
	return macEpoch.Add(time.Duration(secs) * time.Second), nil
}

// ExifHEIC reads the capture date from the Exif item of a HEIC/HEIF file.
func ExifHEIC(r io.ReaderAt, size int64) (time.Time, error) {
	g := region{r: r, size: size}
	meta, ok, err := findBox(g, 0, size, "meta")
	if err != nil || !ok {
		return time.Time{}, ErrNoDate
	}
	inner := meta.payload + 4 // meta is a full box
	iinf, ok1, err1 := findBox(g, inner, meta.end, "iinf")
	iloc, ok2, err2 := findBox(g, inner, meta.end, "iloc")
	if err1 != nil || err2 != nil || !ok1 || !ok2 {
		return time.Time{}, ErrNoDate
	}
	id, err := exifItemID(g, iinf)
	if err != nil {
		return time.Time{}, err
	}
	off, length, err := itemLocation(g, iloc, id)
	if err != nil {
		return time.Time{}, err
	}
	if length < 4+8 || off+length > size {
		return time.Time{}, ErrNoDate
	}
	h, err := g.read(off, 4)
	if err != nil {
		return time.Time{}, err
	}
	skip := int64(binary.BigEndian.Uint32(h))
	if skip > length-4-8 {
		return time.Time{}, ErrNoDate
	}
	start := off + 4 + skip
	return exifFromTIFF(region{r: r, off: start, size: off + length - start})
}

func exifItemID(g region, iinf box) (uint32, error) {
	vf, err := g.read(iinf.payload, 4)
	if err != nil {
		return 0, err
	}
	children := iinf.payload + 6
	if vf[0] != 0 {
		children = iinf.payload + 8
	}
	var id uint32
	found := false
	err = eachBox(g, children, iinf.end, func(b box) (bool, error) {
		if b.typ != "infe" {
			return false, nil
		}
		h, err := g.read(b.payload, 4)
		if err != nil {
			return false, err
		}
		var itemID uint32
		var typeOff int64
		switch h[0] {
		case 2:
			v, err := g.read(b.payload+4, 2)
			if err != nil {
				return false, err
			}
			itemID, typeOff = uint32(binary.BigEndian.Uint16(v)), b.payload+8
		case 3:
			v, err := g.read(b.payload+4, 4)
			if err != nil {
				return false, err
			}
			itemID, typeOff = binary.BigEndian.Uint32(v), b.payload+10
		default:
			return false, nil
		}
		t, err := g.read(typeOff, 4)
		if err != nil {
			return false, err
		}
		if string(t) == "Exif" {
			id, found = itemID, true
			return true, nil
		}
		return false, nil
	})
	if err != nil || !found {
		return 0, ErrNoDate
	}
	return id, nil
}

// itemLocation returns the file offset and length of the first extent of item id.
func itemLocation(g region, iloc box, id uint32) (int64, int64, error) {
	pos := iloc.payload
	next := func(n int) (uint64, error) {
		if n == 0 {
			return 0, nil
		}
		b, err := g.read(pos, n)
		if err != nil {
			return 0, err
		}
		pos += int64(n)
		switch n {
		case 2:
			return uint64(binary.BigEndian.Uint16(b)), nil
		case 4:
			return uint64(binary.BigEndian.Uint32(b)), nil
		case 8:
			return binary.BigEndian.Uint64(b), nil
		}
		return 0, ErrNoDate
	}
	vf, err := g.read(pos, 6)
	if err != nil {
		return 0, 0, err
	}
	pos += 6
	version := vf[0]
	offSize, lenSize := int(vf[4]>>4), int(vf[4]&0xF)
	baseSize, idxSize := int(vf[5]>>4), int(vf[5]&0xF)
	if version == 0 {
		idxSize = 0
	}
	if version > 2 {
		return 0, 0, ErrNoDate
	}
	for _, s := range []int{offSize, lenSize, baseSize, idxSize} {
		if s != 0 && s != 4 && s != 8 {
			return 0, 0, ErrNoDate
		}
	}
	idSize := 2
	if version == 2 {
		idSize = 4
	}
	count, err := next(idSize)
	if err != nil || count > 65535 {
		return 0, 0, ErrNoDate
	}
	for i := uint64(0); i < count; i++ {
		itemID, err := next(idSize)
		if err != nil {
			return 0, 0, err
		}
		method := uint64(0)
		if version >= 1 {
			if method, err = next(2); err != nil {
				return 0, 0, err
			}
			method &= 0xF
		}
		if _, err = next(2); err != nil { // data_reference_index
			return 0, 0, err
		}
		base, err := next(baseSize)
		if err != nil {
			return 0, 0, err
		}
		extents, err := next(2)
		if err != nil {
			return 0, 0, err
		}
		for e := uint64(0); e < extents; e++ {
			if _, err := next(idxSize); err != nil {
				return 0, 0, err
			}
			eo, err := next(offSize)
			if err != nil {
				return 0, 0, err
			}
			el, err := next(lenSize)
			if err != nil {
				return 0, 0, err
			}
			if uint32(itemID) == id && e == 0 {
				if method != 0 { // only plain file offsets are supported
					return 0, 0, ErrNoDate
				}
				o, l := base+eo, el
				if o > uint64(g.size) || l > uint64(g.size) {
					return 0, 0, ErrNoDate
				}
				return int64(o), int64(l), nil
			}
		}
	}
	return 0, 0, ErrNoDate
}
