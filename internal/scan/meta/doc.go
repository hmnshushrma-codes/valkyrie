package meta

import (
	"archive/zip"
	"bytes"
	"io"
	"regexp"
	"strconv"
	"time"
)

// Creation dates stored inside documents. A copied or downloaded document
// gets a new modified time, but the date it was written stays inside it.

const (
	pdfHead    = 1 << 20  // the Info dictionary is usually near the start…
	pdfTail    = 64 << 10 // …or the end, after an incremental update
	maxDocPart = 1 << 20  // largest metadata part read from an Office file
)

var (
	pdfInfoDate = regexp.MustCompile(`/CreationDate\s*\(D:(\d{4})(\d{2})?(\d{2})?(\d{2})?(\d{2})?(\d{2})?([Zz+\-])?(\d{2})?'?(\d{2})?'?\)`)
	xmpDate     = regexp.MustCompile(`xmp:CreateDate(?:>|\s*=\s*")\s*(\d{4}-\d{2}-\d{2}(?:T[\d:.]+(?:Z|[+\-]\d{2}:\d{2})?)?)`)
	ooxmlDate   = regexp.MustCompile(`<dcterms:created[^>]*>\s*([^<\s]+)\s*<`)
	odfDate     = regexp.MustCompile(`<meta:creation-date>\s*([^<\s]+)\s*<`)
)

// PDFCreated reads a PDF's creation date from its Info dictionary or XMP
// metadata, when they are stored uncompressed.
func PDFCreated(r io.ReaderAt, size int64) (time.Time, error) {
	head := readAt(r, 0, min(size, pdfHead))
	if !bytes.HasPrefix(head, []byte("%PDF-")) {
		return time.Time{}, ErrNoDate
	}
	parts := [][]byte{head}
	if size > pdfHead {
		parts = append(parts, readAt(r, max(pdfHead, size-pdfTail), size))
	}
	// The last Info date wins: an incremental update appends a new one.
	for i := len(parts) - 1; i >= 0; i-- {
		all := pdfInfoDate.FindAllSubmatch(parts[i], -1)
		for j := len(all) - 1; j >= 0; j-- {
			if t, ok := pdfTime(all[j]); ok {
				return t, nil
			}
		}
	}
	for _, p := range parts {
		if m := xmpDate.FindSubmatch(p); m != nil {
			if t, ok := isoTime(string(m[1])); ok {
				return t, nil
			}
		}
	}
	return time.Time{}, ErrNoDate
}

// OfficeCreated reads the creation date of a Word, Excel or PowerPoint file
// (docProps/core.xml) or an OpenDocument file (meta.xml).
func OfficeCreated(r io.ReaderAt, size int64) (time.Time, error) {
	z, err := zip.NewReader(r, size)
	if err != nil {
		return time.Time{}, ErrNoDate
	}
	for _, f := range z.File {
		var re *regexp.Regexp
		switch f.Name {
		case "docProps/core.xml":
			re = ooxmlDate
		case "meta.xml":
			re = odfDate
		default:
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return time.Time{}, ErrNoDate
		}
		data, _ := io.ReadAll(io.LimitReader(rc, maxDocPart))
		rc.Close()
		if m := re.FindSubmatch(data); m != nil {
			if t, ok := isoTime(string(m[1])); ok {
				return t, nil
			}
		}
		return time.Time{}, ErrNoDate
	}
	return time.Time{}, ErrNoDate
}

func readAt(r io.ReaderAt, from, to int64) []byte {
	if to <= from {
		return nil
	}
	b := make([]byte, to-from)
	n, _ := r.ReadAt(b, from)
	return b[:n]
}

// pdfTime turns D:YYYYMMDDHHmmSS±HH'mm' into a time. Missing parts default
// to the start of the period; a missing zone means local time.
func pdfTime(m [][]byte) (time.Time, bool) {
	num := func(i, def int) int {
		if len(m[i]) == 0 {
			return def
		}
		n, _ := strconv.Atoi(string(m[i]))
		return n
	}
	loc := time.Local
	switch string(m[7]) {
	case "Z", "z":
		loc = time.UTC
	case "+", "-":
		off := num(8, 0)*3600 + num(9, 0)*60
		if string(m[7]) == "-" {
			off = -off
		}
		loc = time.FixedZone("", off)
	}
	t := time.Date(num(1, 0), time.Month(num(2, 1)), num(3, 1), num(4, 0), num(5, 0), num(6, 0), 0, loc)
	return t, plausible(t)
}

// isoTime parses the ISO 8601 forms documents use. No zone means local time.
func isoTime(s string) (time.Time, bool) {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, plausible(t)
		}
	}
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t, plausible(t)
		}
	}
	return time.Time{}, false
}

// plausible rejects placeholder dates such as 1601-01-01 or 1980-01-01,
// and dates in the future.
func plausible(t time.Time) bool {
	return t.Year() >= 1985 && t.Before(time.Now().Add(48*time.Hour))
}
