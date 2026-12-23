package plan

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

var hash = strings.Repeat("ab", 32)

func roots(t *testing.T) (string, string) {
	base := t.TempDir()
	return filepath.Join(base, "src"), filepath.Join(base, "dst")
}

func TestRoundTrip(t *testing.T) {
	src, dst := roots(t)
	in := []Entry{
		{Source: filepath.Join(src, "a, \"quoted\".jpg"), Destination: filepath.Join(dst, "Photos", "a.jpg"), Size: 12, Hash: hash, Action: ActionCopy, Status: StatusPlanned, Reason: "Photos by file type; date from EXIF"},
		{Source: filepath.Join(src, "line\nbreak.txt"), Size: 0, Action: ActionSkip, Status: StatusSkipped, Reason: "duplicate of x"},
	}
	var buf bytes.Buffer
	if err := Write(&buf, in); err != nil {
		t.Fatal(err)
	}
	out, err := Read(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip changed rows:\n%#v\n%#v", in, out)
	}
	if err := Validate(out, src, dst); err != nil {
		t.Fatal(err)
	}
}

func TestWriteFileNeverOverwrites(t *testing.T) {
	p := filepath.Join(t.TempDir(), "m.csv")
	if err := os.WriteFile(p, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := WriteFile(p, nil); err == nil {
		t.Fatal("existing manifest was replaced")
	}
	if b, _ := os.ReadFile(p); string(b) != "keep" {
		t.Fatal("existing file changed")
	}
}

func TestReadRejectsBadShape(t *testing.T) {
	cases := map[string]string{
		"wrong header":  "src,dst,size,hash,action,status,reason\n",
		"missing col":   strings.Join(Header, ",") + "\na,b,1,h,copy,planned\n",
		"negative size": strings.Join(Header, ",") + "\na,b,-1,h,copy,planned,r\n",
		"empty":         "",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Read(strings.NewReader(src)); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestReadAcceptsBOM(t *testing.T) {
	if _, err := Read(strings.NewReader("\ufeff" + strings.Join(Header, ",") + "\n")); err != nil {
		t.Fatal(err)
	}
}

func TestValidateRejectsHostileRows(t *testing.T) {
	src, dst := roots(t)
	ok := func() Entry {
		return Entry{Source: filepath.Join(src, "a.jpg"), Destination: filepath.Join(dst, "Photos", "a.jpg"), Size: 1, Hash: hash, Action: ActionCopy, Status: StatusPlanned}
	}
	mod := map[string]func(*Entry){
		"source outside root": func(e *Entry) { e.Source = filepath.Join(filepath.Dir(src), "secret") },
		"source is root":      func(e *Entry) { e.Source = src },
		"source with dot-dot": func(e *Entry) { e.Source = src + string(filepath.Separator) + ".." + string(filepath.Separator) + "x" },
		"relative source":     func(e *Entry) { e.Source = "a.jpg" },
		"dest outside root":   func(e *Entry) { e.Destination = filepath.Join(src, "a.jpg") },
		"dest with dot-dot": func(e *Entry) {
			e.Destination = dst + string(filepath.Separator) + ".." + string(filepath.Separator) + "x"
		},
		"dest prefix sibling": func(e *Entry) { e.Destination = dst + "2" + string(filepath.Separator) + "a" },
		"dest is root":        func(e *Entry) { e.Destination = dst },
		"empty dest":          func(e *Entry) { e.Destination = "" },
		"bad hash":            func(e *Entry) { e.Hash = "abc" },
		"unknown action":      func(e *Entry) { e.Action = "move" },
		"delete action":       func(e *Entry) { e.Action = "delete" },
		"unknown status":      func(e *Entry) { e.Status = "whatever" },
		"nul in path":         func(e *Entry) { e.Destination = filepath.Join(dst, "a\x00b") },
	}
	for name, f := range mod {
		t.Run(name, func(t *testing.T) {
			e := ok()
			f(&e)
			if err := Validate([]Entry{e}, src, dst); err == nil {
				t.Fatalf("accepted %+v", e)
			}
		})
	}
	if err := Validate([]Entry{ok()}, src, dst); err != nil {
		t.Fatalf("good row rejected: %v", err)
	}
}

func TestValidateRejectsClashingDestinations(t *testing.T) {
	src, dst := roots(t)
	a := Entry{Source: filepath.Join(src, "a"), Destination: filepath.Join(dst, "Photos", "A.jpg"), Hash: hash, Action: ActionCopy, Status: StatusPlanned}
	b := a
	b.Source = filepath.Join(src, "b")
	b.Destination = filepath.Join(dst, "photos", "a.JPG")
	if err := Validate([]Entry{a, b}, src, dst); err == nil {
		t.Fatal("case-insensitive clash accepted")
	}
	c := a
	c.Source = filepath.Join(src, "c")
	c.Destination = filepath.Join(dst, "Photos", "A.jpg", "inner")
	if err := Validate([]Entry{a, c}, src, dst); err == nil {
		t.Fatal("file used as folder accepted")
	}
}

func TestValidateIgnoresSkipRows(t *testing.T) {
	src, dst := roots(t)
	e := Entry{Source: "/anything", Action: ActionSkip, Status: StatusSkipped}
	if err := Validate([]Entry{e}, src, dst); err != nil {
		t.Fatal(err)
	}
}
