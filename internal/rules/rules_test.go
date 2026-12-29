package rules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseDefaults(t *testing.T) {
	cfg, err := Parse([]byte(""))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Pattern != PatternCategoryYearMonth || cfg.LRF != LRFWithVideo || cfg.Bundles != BundlesSkip || cfg.VideoTime != VideoTimeUTC {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestParseFull(t *testing.T) {
	cfg, err := Parse([]byte(`
pattern: "{year}/{month}/{category}"
lrf: proxies
bundles: copy_whole
video_time: local
rules:
  - match: { ext: [".CR3", "raf"] }
    category: Raw
  - match: { glob: "Screen Shot*" }
    category: Screenshots
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Pattern != PatternYearMonthCategory || cfg.LRF != LRFProxies || cfg.VideoTime != VideoTimeLocal {
		t.Fatalf("bad parse: %+v", cfg)
	}
	if got := cfg.Rules[0].Match.Ext; got[0] != "cr3" || got[1] != "raf" {
		t.Fatalf("extensions not normalised: %v", got)
	}
	if i := cfg.MatchUser("IMG_1.cr3"); i != 0 {
		t.Fatalf("cr3 should match rule 0, got %d", i)
	}
	if i := cfg.MatchUser("screen shot 2024.png"); i != 1 {
		t.Fatalf("glob should match case-insensitively, got %d", i)
	}
	if i := cfg.MatchUser("photo.jpg"); i != -1 {
		t.Fatalf("no rule should match, got %d", i)
	}
}

func TestParseRejects(t *testing.T) {
	cases := map[string]string{
		"unknown key":      "colour: red\n",
		"bad pattern":      "pattern: \"{category}/{day}\"\n",
		"bad lrf":          "lrf: bin\n",
		"bad duplicates":   "duplicates: keep\n",
		"bad bundles":      "bundles: unpack\n",
		"bad video_time":   "video_time: gmt\n",
		"empty match":      "rules:\n  - category: X\n",
		"slash in glob":    "rules:\n  - match: {glob: \"a/b\"}\n    category: X\n",
		"bad glob":         "rules:\n  - match: {glob: \"[\"}\n    category: X\n",
		"traversal":        "rules:\n  - match: {ext: [txt]}\n    category: \"..\"\n",
		"path category":    "rules:\n  - match: {ext: [txt]}\n    category: \"a/b\"\n",
		"windows reserved": "rules:\n  - match: {ext: [txt]}\n    category: CON\n",
		"trailing dot":     "rules:\n  - match: {ext: [txt]}\n    category: \"Docs.\"\n",
		"no category":      "rules:\n  - match: {ext: [txt]}\n",
		"bad ext":          "rules:\n  - match: {ext: [\"t*t\"]}\n    category: X\n",
	}
	for name, src := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Parse([]byte(src)); err == nil {
				t.Fatalf("expected an error for %q", src)
			}
		})
	}
}

func TestCategoryForExt(t *testing.T) {
	want := map[string]string{
		"MP4": Videos, "mov": Videos, "mkv": Videos,
		"JPG": Images, "jpeg": Images, "png": Images, "heic": Images, "GIF": Images, "svg": Images,
		"dng": RawPhotos, "CR3": RawPhotos, "nef": RawPhotos, "arw": RawPhotos,
		"pdf": Documents, "docx": Documents, "txt": Documents, "md": Documents,
		"xlsx": Spreadsheets, "csv": Spreadsheets, "pptx": Presentations, "key": Presentations,
		"mp3": Audio, "wav": Audio, "m4a": Audio, "flac": Audio,
		"zip": Archives, "7z": Archives, "epub": Ebooks, "dmg": Installers, "exe": Installers,
		"go": Code, "py": Code, "psd": Design, "woff2": Fonts, "stl": Models3D,
		"lrf": Others, "srt": Others, "": Others, "ts": Others, "unknownext": Others,
	}
	for ext, c := range want {
		if got := CategoryForExt(ext); got != c {
			t.Errorf("%q: got %s want %s", ext, got, c)
		}
	}
}

func TestExt(t *testing.T) {
	for in, want := range map[string]string{"a.JPG": "jpg", ".bashrc": "", "noext": "", "a.": "", "a.tar.gz": "gz"} {
		if got := Ext(in); got != want {
			t.Errorf("Ext(%q)=%q want %q", in, got, want)
		}
	}
}

func TestLoadFileTooLarge(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big.yaml")
	if err := os.WriteFile(p, []byte("# "+strings.Repeat("x", 1<<20)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(p); err == nil {
		t.Fatal("expected size error")
	}
}

func TestExampleFileIsValid(t *testing.T) {
	if _, err := LoadFile(filepath.Join("..", "..", "valkyrie.example.yaml")); err != nil {
		t.Fatal(err)
	}
}

func TestCategoriesAreValidFolderNames(t *testing.T) {
	for _, c := range Categories {
		if err := ValidCategory(c); err != nil {
			t.Error(err)
		}
	}
	seen := map[string]bool{}
	for _, e := range BuiltinExtensions() {
		if e != strings.ToLower(e) || strings.ContainsAny(e, ". ") {
			t.Errorf("extension %q should be lower case, without a dot", e)
		}
		seen[CategoryForExt(e)] = true
	}
	for _, c := range Categories {
		if c != Others && !seen[c] {
			t.Errorf("category %s has no extensions", c)
		}
	}
}

func TestCategoryForMIME(t *testing.T) {
	for mime, want := range map[string]string{
		"image/png": Images, "image/vnd.adobe.photoshop": Design, "video/mp4": Videos, "audio/mpeg": Audio,
		"application/pdf": Documents, "application/zip": Archives, "application/x-7z-compressed": Archives,
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet": Spreadsheets,
		"application/epub+zip": Ebooks, "font/woff2": Fonts, "model/gltf-binary": Models3D,
		"application/x-iso9660-image": Installers, "TEXT/PLAIN; charset=utf-8": "", "text/plain": "",
		"application/octet-stream": "", "application/x-elf": "",
	} {
		if got := CategoryForMIME(mime); got != want {
			t.Errorf("%s: got %q want %q", mime, got, want)
		}
	}
}
