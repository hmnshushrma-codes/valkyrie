package fixture

import (
	"archive/zip"
	"bytes"
	"fmt"
	"time"
)

// PDF returns a small PDF whose Info dictionary says it was created at t,
// written as D:YYYYMMDDHHmmSS with the zone t carries.
func PDF(t time.Time) []byte {
	_, off := t.Zone()
	sign := '+'
	if off < 0 {
		sign, off = '-', -off
	}
	date := fmt.Sprintf("D:%s%c%02d'%02d'", t.Format("20060102150405"), sign, off/3600, off%3600/60)
	return []byte("%PDF-1.4\n1 0 obj\n<< /Title (Report) /CreationDate (" + date + ") >>\nendobj\ntrailer\n<< /Info 1 0 R >>\n%%EOF\n")
}

// PDFNoDate returns a PDF whose metadata is compressed (unreadable here).
func PDFNoDate() []byte {
	return []byte("%PDF-1.7\n1 0 obj\n<< /Type /ObjStm /Filter /FlateDecode /Length 4 >>\nstream\nx\x9c\x03\x00\nendstream\nendobj\n%%EOF\n")
}

// DOCX returns a minimal Office file whose core properties say it was created at t.
func DOCX(t time.Time) []byte {
	return zipOf(map[string]string{
		"[Content_Types].xml": `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`,
		"docProps/core.xml": `<?xml version="1.0"?><cp:coreProperties xmlns:cp="x" xmlns:dcterms="http://purl.org/dc/terms/">` +
			`<dcterms:created xsi:type="dcterms:W3CDTF">` + t.UTC().Format(time.RFC3339) + `</dcterms:created></cp:coreProperties>`,
		"word/document.xml": `<w:document/>`,
	})
}

// ODT returns a minimal OpenDocument file created at t (local time, no zone).
func ODT(t time.Time) []byte {
	return zipOf(map[string]string{
		"mimetype": "application/vnd.oasis.opendocument.text",
		"meta.xml": `<office:document-meta><office:meta><meta:creation-date>` + t.Format("2006-01-02T15:04:05") +
			`</meta:creation-date></office:meta></office:document-meta>`,
	})
}

// Zip returns a zip archive holding one text file.
func Zip() []byte { return zipOf(map[string]string{"readme.txt": "hello"}) }

func zipOf(files map[string]string) []byte {
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	// mimetype first, as OpenDocument requires.
	order := []string{"mimetype", "[Content_Types].xml"}
	for n := range files {
		if n != "mimetype" && n != "[Content_Types].xml" {
			order = append(order, n)
		}
	}
	for _, n := range order {
		data, ok := files[n]
		if !ok {
			continue
		}
		w, _ := z.CreateHeader(&zip.FileHeader{Name: n, Method: zip.Store, Modified: time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)})
		w.Write([]byte(data))
	}
	z.Close()
	return b.Bytes()
}
