package scan

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/fixture"
	"github.com/hmnshushrma-codes/valkyrie/internal/pathsafe"
	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
)

// A mid-month noon date never changes month across time zones.
var mtime = time.Date(2020, 2, 15, 12, 0, 0, 0, time.Local)

type env struct {
	t   *testing.T
	src string
	dst string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := t.TempDir()
	e := &env{t: t, src: filepath.Join(base, "src"), dst: filepath.Join(base, "dst")}
	if err := os.MkdirAll(e.src, 0o755); err != nil {
		t.Fatal(err)
	}
	return e
}

func write(t *testing.T, p string, data []byte, mt time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mt, mt); err != nil {
		t.Fatal(err)
	}
}

func (e *env) file(rel string, data []byte) string {
	p := filepath.Join(e.src, filepath.FromSlash(rel))
	write(e.t, p, data, mtime)
	return p
}

func (e *env) destFile(rel string, data []byte) string {
	p := filepath.Join(e.dst, filepath.FromSlash(rel))
	write(e.t, p, data, mtime)
	return p
}

func (e *env) run(cfg rules.Config, hist History) *Result {
	e.t.Helper()
	res, err := Run(context.Background(), Options{Source: e.src, Dest: e.dst, Config: cfg, History: hist})
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

// find returns the item for a source path relative to the source root.
func (e *env) find(res *Result, rel string) Item {
	e.t.Helper()
	want := filepath.Join(res.Roots.Source, filepath.FromSlash(rel))
	for _, it := range res.Items {
		if it.Source == want {
			return it
		}
	}
	e.t.Fatalf("no item for %s; items: %v", rel, res.Items)
	return Item{}
}

// dest returns an item's destination relative to the destination root.
func (e *env) dest(res *Result, rel string) string {
	e.t.Helper()
	it := e.find(res, rel)
	if it.Action != plan.ActionCopy {
		e.t.Fatalf("%s: expected copy, got %s (%s)", rel, it.Action, it.Reason)
	}
	r, err := filepath.Rel(res.Roots.Dest, it.Destination)
	if err != nil {
		e.t.Fatal(err)
	}
	return filepath.ToSlash(r)
}

func (e *env) skipped(res *Result, rel, reasonPart string) {
	e.t.Helper()
	it := e.find(res, rel)
	if it.Action != plan.ActionSkip {
		e.t.Fatalf("%s: expected skip, got %s to %s", rel, it.Action, it.Destination)
	}
	if !strings.Contains(it.Reason, reasonPart) {
		e.t.Fatalf("%s: reason %q does not mention %q", rel, it.Reason, reasonPart)
	}
}

func cfg(mod func(*rules.Config)) rules.Config {
	c := rules.Default()
	if mod != nil {
		mod(&c)
	}
	if err := c.Validate(); err != nil {
		panic(err)
	}
	return c
}

func TestPatterns(t *testing.T) {
	want := map[string]string{
		rules.PatternCategory:          "Documents/report.pdf",
		rules.PatternCategoryYearMonth: "Documents/2020/02/report.pdf",
		rules.PatternYearMonthCategory: "2020/02/Documents/report.pdf",
	}
	for pattern, dest := range want {
		e := newEnv(t)
		e.file("deep/inside/report.pdf", []byte("pdf"))
		res := e.run(cfg(func(c *rules.Config) { c.Pattern = pattern }), nil)
		if got := e.dest(res, "deep/inside/report.pdf"); got != dest {
			t.Errorf("%s: got %s want %s", pattern, got, dest)
		}
		if r := e.find(res, "deep/inside/report.pdf").Reason; r != "Documents by file type; date from modified time" {
			t.Errorf("reason %q", r)
		}
	}
}

func TestCategories(t *testing.T) {
	e := newEnv(t)
	files := map[string]string{
		"a.MP4": "Videos", "b.mov": "Videos", "c.mkv": "Videos",
		"d.JPG": "Images", "e.jpeg": "Images", "f.png": "Images", "g.heic": "Images", "h.dng": "Raw photos",
		"i.pdf": "Documents", "j.docx": "Documents", "k.xlsx": "Spreadsheets", "l.txt": "Documents", "m.md": "Documents",
		"n.mp3": "Audio", "o.wav": "Audio", "p.m4a": "Audio",
		"q.zip": "Archives", "r.epub": "eBooks", "s.pptx": "Presentations", "t.psd": "Design", "u.ttf": "Fonts",
		"v.py": "Code", "w.dmg": "Installers", "x.stl": "3D models", "y.CR3": "Raw photos",
		"noext": "Others", "orphan.srt": "Others", "orphan.lrf": "Others", "z.unknownext": "Others",
	}
	for name := range files {
		e.file(name, []byte("content of "+name))
	}
	res := e.run(cfg(func(c *rules.Config) { c.Pattern = rules.PatternCategory }), nil)
	for name, cat := range files {
		if got := e.dest(res, name); got != cat+"/"+name {
			t.Errorf("%s: got %s want %s/%s", name, got, cat, name)
		}
	}
}

func TestExifDate(t *testing.T) {
	e := newEnv(t)
	shot := time.Date(2021, 5, 9, 8, 0, 0, 0, time.Local)
	e.file("exif.jpg", fixture.JPEG(shot, "a"))
	e.file("plain.jpg", fixture.PlainJPEG("b"))
	e.file("phone.heic", fixture.HEIC(shot))
	e.file("raw.dng", fixture.TIFF(shot))
	res := e.run(rules.Default(), nil)
	for _, n := range []string{"exif.jpg", "phone.heic", "raw.dng"} {
		cat := "Images"
		if n == "raw.dng" {
			cat = "Raw photos"
		}
		if got := e.dest(res, n); got != cat+"/2021/05/"+n {
			t.Errorf("%s: %s", n, got)
		}
		it := e.find(res, n)
		if it.DateSource != DateEXIF || !strings.HasSuffix(it.Reason, "date from EXIF") {
			t.Errorf("%s: date source %q reason %q", n, it.DateSource, it.Reason)
		}
	}
	if got := e.dest(res, "plain.jpg"); got != "Images/2020/02/plain.jpg" {
		t.Errorf("plain.jpg: %s", got)
	}
	if e.find(res, "plain.jpg").DateSource != DateModified {
		t.Error("plain.jpg should use modified time")
	}
}

func withLocal(t *testing.T, loc *time.Location) {
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
}

func TestVideoDate(t *testing.T) {
	withLocal(t, time.FixedZone("UTC+5", 5*3600))
	created := time.Date(2022, 8, 31, 23, 30, 0, 0, time.UTC) // 1 Sep 04:30 at UTC+5
	for mode, want := range map[string]string{
		rules.VideoTimeUTC:   "Videos/2022/09/clip.mp4",
		rules.VideoTimeLocal: "Videos/2022/08/clip.mp4",
	} {
		e := newEnv(t)
		e.file("clip.mp4", fixture.MP4(created, 0, "frames"))
		res := e.run(cfg(func(c *rules.Config) { c.VideoTime = mode }), nil)
		if got := e.dest(res, "clip.mp4"); got != want {
			t.Errorf("%s: got %s want %s", mode, got, want)
		}
		if r := e.find(res, "clip.mp4").Reason; !strings.HasSuffix(r, "date from video metadata") {
			t.Errorf("reason %q", r)
		}
	}
	e := newEnv(t)
	e.file("zero.mov", fixture.MP4(time.Time{}, 1, "frames"))
	res := e.run(rules.Default(), nil)
	if it := e.find(res, "zero.mov"); it.DateSource != DateModified {
		t.Errorf("zero creation time should fall back to modified time, got %q", it.DateSource)
	}
}

func djiFolder(e *env) {
	e.file("DCIM/DJI_0001.MP4", fixture.MP4(time.Date(2023, 6, 10, 12, 0, 0, 0, time.UTC), 0, "video"))
	// Sidecars carry their own, different modified times; they must inherit the video's.
	write(e.t, filepath.Join(e.src, "DCIM", "DJI_0001.LRF"), []byte("proxy"), time.Date(2019, 1, 15, 12, 0, 0, 0, time.Local))
	write(e.t, filepath.Join(e.src, "DCIM", "dji_0001.srt"), []byte("telemetry"), time.Date(2019, 1, 15, 12, 0, 0, 0, time.Local))
}

func TestSidecarsWithVideo(t *testing.T) {
	e := newEnv(t)
	djiFolder(e)
	res := e.run(rules.Default(), nil)
	want := map[string]string{
		"DCIM/DJI_0001.MP4": "Videos/2023/06/DJI_0001.MP4",
		"DCIM/DJI_0001.LRF": "Videos/2023/06/DJI_0001.LRF",
		"DCIM/dji_0001.srt": "Videos/2023/06/DJI_0001.srt",
	}
	for src, dst := range want {
		if got := e.dest(res, src); got != dst {
			t.Errorf("%s: got %s want %s", src, got, dst)
		}
	}
	if r := e.find(res, "DCIM/dji_0001.srt").Reason; !strings.Contains(r, "paired with DJI_0001.MP4") || !strings.Contains(r, "video metadata") {
		t.Errorf("sidecar reason %q", r)
	}
}

func TestSidecarsProxiesAndLeave(t *testing.T) {
	e := newEnv(t)
	djiFolder(e)
	res := e.run(cfg(func(c *rules.Config) { c.LRF = rules.LRFProxies }), nil)
	if got := e.dest(res, "DCIM/DJI_0001.LRF"); got != "Proxies/2023/06/DJI_0001.LRF" {
		t.Errorf("proxies: %s", got)
	}
	if got := e.dest(res, "DCIM/dji_0001.srt"); got != "Videos/2023/06/DJI_0001.srt" {
		t.Errorf("srt should stay with video: %s", got)
	}

	e = newEnv(t)
	djiFolder(e)
	res = e.run(cfg(func(c *rules.Config) { c.LRF = rules.LRFLeave }), nil)
	e.skipped(res, "DCIM/DJI_0001.LRF", "left behind")
	e.dest(res, "DCIM/dji_0001.srt")
}

func TestSidecarsRenamedTogether(t *testing.T) {
	e := newEnv(t)
	djiFolder(e)
	e.destFile("Videos/2023/06/dji_0001.mp4", []byte("a different video"))
	e.destFile("Videos/2023/06/DJI_0001 (2).SRT", []byte("someone else's subtitles"))
	res := e.run(rules.Default(), nil)
	want := map[string]string{
		"DCIM/DJI_0001.MP4": "Videos/2023/06/DJI_0001 (3).MP4",
		"DCIM/DJI_0001.LRF": "Videos/2023/06/DJI_0001 (3).LRF",
		"DCIM/dji_0001.srt": "Videos/2023/06/DJI_0001 (3).srt",
	}
	for src, dst := range want {
		if got := e.dest(res, src); got != dst {
			t.Errorf("%s: got %s want %s", src, got, dst)
		}
		if r := e.find(res, src).Reason; !strings.Contains(r, "renamed") {
			t.Errorf("%s: reason should mention the rename: %q", src, r)
		}
	}
}

func TestPrecedence(t *testing.T) {
	e := newEnv(t)
	djiFolder(e)
	e.file("Screen Shot 1.png", []byte("shot"))
	e.file("normal.png", []byte("normal"))
	c := cfg(func(c *rules.Config) {
		c.Pattern = rules.PatternCategory
		c.Rules = []rules.Rule{
			{Match: rules.Match{Ext: []string{"srt"}}, Category: "Subtitles"},
			{Match: rules.Match{Glob: "screen shot*"}, Category: "Screenshots"},
		}
	})
	res := e.run(c, nil)
	// A user rule beats sidecar pairing.
	if got := e.dest(res, "DCIM/dji_0001.srt"); got != "Subtitles/dji_0001.srt" {
		t.Errorf("srt: %s", got)
	}
	if r := e.find(res, "DCIM/dji_0001.srt").Reason; !strings.HasPrefix(r, "Subtitles by rule 1") {
		t.Errorf("reason %q", r)
	}
	// Pairing still applies to the LRF.
	if got := e.dest(res, "DCIM/DJI_0001.LRF"); got != "Videos/DJI_0001.LRF" {
		t.Errorf("lrf: %s", got)
	}
	// A user rule beats file type.
	if got := e.dest(res, "Screen Shot 1.png"); got != "Screenshots/Screen Shot 1.png" {
		t.Errorf("screenshot: %s", got)
	}
	if got := e.dest(res, "normal.png"); got != "Images/normal.png" {
		t.Errorf("normal: %s", got)
	}
}

func TestDuplicatesInSource(t *testing.T) {
	e := newEnv(t)
	first := e.file("a/photo.jpg", []byte("same bytes"))
	e.file("b/copy of photo.jpg", []byte("same bytes"))
	res := e.run(rules.Default(), nil)
	e.dest(res, "a/photo.jpg")
	e.skipped(res, "b/copy of photo.jpg", "duplicate of "+filepath.Join(res.Roots.Source, "a", "photo.jpg"))
	_ = first
}

func TestDuplicateVideoSkipsSidecars(t *testing.T) {
	e := newEnv(t)
	djiFolder(e)
	e.file("backup/DJI_0001.MP4", fixture.MP4(time.Date(2023, 6, 10, 12, 0, 0, 0, time.UTC), 0, "video"))
	e.file("backup/DJI_0001.SRT", []byte("telemetry"))
	res := e.run(rules.Default(), nil)
	// Sources are processed in byte order, so DCIM comes before backup.
	e.dest(res, "DCIM/DJI_0001.MP4")
	e.dest(res, "DCIM/dji_0001.srt")
	e.skipped(res, "backup/DJI_0001.MP4", "duplicate of")
	e.skipped(res, "backup/DJI_0001.SRT", "is a duplicate")
}

func TestAlreadyInDestination(t *testing.T) {
	e := newEnv(t)
	e.file("a.txt", []byte("hello"))
	e.file("b.txt", []byte("new content"))
	e.file("c.txt", []byte("12345")) // same size as dest file, different content
	e.destFile("Documents/2020/02/A.TXT", []byte("other"))
	e.destFile("Documents/2020/02/a (4).txt", []byte("hello"))
	e.destFile("Documents/2020/02/b.txt", []byte("old content"))
	e.destFile("Documents/2020/02/c.txt", []byte("abcde"))
	res := e.run(rules.Default(), nil)
	e.skipped(res, "a.txt", "already in destination as "+filepath.Join(res.Roots.Dest, "Documents", "2020", "02", "a (4).txt"))
	if got := e.dest(res, "b.txt"); got != "Documents/2020/02/b (2).txt" {
		t.Errorf("b: %s", got)
	}
	if got := e.dest(res, "c.txt"); got != "Documents/2020/02/c (2).txt" {
		t.Errorf("c: %s", got)
	}
}

func TestAlreadyInDestinationKeepsSidecarsTogether(t *testing.T) {
	e := newEnv(t)
	djiFolder(e)
	video, _ := os.ReadFile(filepath.Join(e.src, "DCIM", "DJI_0001.MP4"))
	e.destFile("Videos/2023/06/DJI_0001 (2).MP4", video)
	e.destFile("Videos/2023/06/DJI_0001 (2).LRF", []byte("proxy"))
	res := e.run(rules.Default(), nil)
	e.skipped(res, "DCIM/DJI_0001.MP4", "already in destination")
	e.skipped(res, "DCIM/DJI_0001.LRF", "already in destination")
	if got := e.dest(res, "DCIM/dji_0001.srt"); got != "Videos/2023/06/DJI_0001 (2).srt" {
		t.Errorf("srt should join the existing video's name: %s", got)
	}
}

type fakeHistory map[string][]string

func (h fakeHistory) CopiedTo(hash string) []string { return h[hash] }

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

func TestHistory(t *testing.T) {
	e := newEnv(t)
	e.file("kept.txt", []byte("kept"))
	e.file("changed.txt", []byte("original"))
	e.file("outside.txt", []byte("outside"))
	e.file("gone.txt", []byte("gone"))
	keptAt := e.destFile("Old/Place/kept-renamed.txt", []byte("kept"))
	changedAt := e.destFile("Old/changed.txt", []byte("tampered"))
	outsideAt := filepath.Join(filepath.Dir(e.dst), "elsewhere", "outside.txt")
	write(t, outsideAt, []byte("outside"), mtime)
	h := fakeHistory{
		sum([]byte("kept")):     {filepath.Join(e.dst, "missing.txt"), keptAt},
		sum([]byte("original")): {changedAt},
		sum([]byte("outside")):  {outsideAt},
		sum([]byte("gone")):     {filepath.Join(e.dst, "Old", "gone.txt")},
	}
	res := e.run(rules.Default(), h)
	resolved, _ := pathsafe.ResolveExisting(keptAt)
	e.skipped(res, "kept.txt", "copied before to "+resolved)
	e.dest(res, "changed.txt")
	e.dest(res, "outside.txt")
	e.dest(res, "gone.txt")
}

func TestCaseInsensitiveClash(t *testing.T) {
	e := newEnv(t)
	e.file("one/Photo.jpg", fixture.PlainJPEG("one"))
	e.file("two/PHOTO.JPG", fixture.PlainJPEG("two"))
	e.file("three/photo.jpg", fixture.PlainJPEG("three"))
	res := e.run(cfg(func(c *rules.Config) { c.Pattern = rules.PatternCategory }), nil)
	got := []string{e.dest(res, "one/Photo.jpg"), e.dest(res, "three/photo.jpg"), e.dest(res, "two/PHOTO.JPG")}
	want := []string{"Images/Photo.jpg", "Images/photo (2).jpg", "Images/PHOTO (3).JPG"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
	if err := plan.Validate(res.Entries(), res.Roots.Source, res.Roots.Dest); err != nil {
		t.Fatalf("scan produced an invalid manifest: %v", err)
	}
}

func TestBundlesSkipped(t *testing.T) {
	e := newEnv(t)
	e.file("Tool.app/Contents/Info.plist", []byte("plist"))
	e.file("Lib.photoslibrary/database/x", []byte("db"))
	e.file("project/.git/HEAD", []byte("ref"))
	e.file("project/node_modules/pkg/index.js", []byte("js"))
	e.file("project/main.go", []byte("package main"))
	res := e.run(rules.Default(), nil)
	e.skipped(res, "Tool.app", ".app folder is kept whole")
	e.skipped(res, "Lib.photoslibrary", ".photoslibrary folder")
	e.skipped(res, "project/.git", ".git folder")
	e.skipped(res, "project/node_modules", "node_modules folder")
	e.dest(res, "project/main.go")
	for _, it := range res.Items {
		if strings.Contains(it.Source, "Info.plist") || strings.Contains(it.Source, "index.js") {
			t.Errorf("file inside a skipped bundle was listed: %s", it.Source)
		}
	}
}

func TestBundlesCopiedWhole(t *testing.T) {
	e := newEnv(t)
	e.file("Tool.app/Contents/Info.plist", []byte("plist"))
	e.file("Tool.app/Contents/.DS_Store", []byte("junk travels with the bundle"))
	e.file("Tool.app/Contents/dup.txt", []byte("same"))
	e.file("dup.txt", []byte("same")) // a loose duplicate of a bundle file is still copied
	e.destFile("Others/tool.app/existing", []byte("x"))
	res := e.run(cfg(func(c *rules.Config) {
		c.Bundles = rules.BundlesCopyWhole
		c.Pattern = rules.PatternCategory
	}), nil)
	if got := e.dest(res, "Tool.app/Contents/Info.plist"); got != "Others/Tool (2).app/Contents/Info.plist" {
		t.Errorf("got %s", got)
	}
	e.dest(res, "Tool.app/Contents/.DS_Store")
	e.dest(res, "Tool.app/Contents/dup.txt")
	e.dest(res, "dup.txt")
	if err := plan.Validate(res.Entries(), res.Roots.Source, res.Roots.Dest); err != nil {
		t.Fatal(err)
	}
}

func TestBundleWithSymlinkSkippedWhole(t *testing.T) {
	e := newEnv(t)
	e.file("Tool.app/Contents/Info.plist", []byte("plist"))
	if err := os.Symlink("Info.plist", filepath.Join(e.src, "Tool.app", "Contents", "link")); err != nil {
		t.Skip("symlinks not available:", err)
	}
	res := e.run(cfg(func(c *rules.Config) { c.Bundles = rules.BundlesCopyWhole }), nil)
	e.skipped(res, "Tool.app", "symbolic link")
	for _, it := range res.Items {
		if it.Action == plan.ActionCopy {
			t.Errorf("nothing from the bundle should be copied: %s", it.Source)
		}
	}
}

func TestSymlinksNotFollowed(t *testing.T) {
	e := newEnv(t)
	outside := filepath.Join(filepath.Dir(e.src), "outside")
	write(t, filepath.Join(outside, "secret.txt"), []byte("secret"), mtime)
	if err := os.Symlink(outside, filepath.Join(e.src, "dirlink")); err != nil {
		t.Skip("symlinks not available:", err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(e.src, "filelink.txt")); err != nil {
		t.Fatal(err)
	}
	res := e.run(rules.Default(), nil)
	e.skipped(res, "dirlink", "symbolic link")
	e.skipped(res, "filelink.txt", "symbolic link")
	for _, it := range res.Items {
		if strings.Contains(it.Source, "secret") {
			t.Errorf("followed a symlink: %s", it.Source)
		}
	}
}

func TestJunkSkipped(t *testing.T) {
	e := newEnv(t)
	e.file(".DS_Store", []byte("x"))
	e.file("._photo.jpg", []byte("x"))
	e.file("Thumbs.db", []byte("x"))
	e.file(".Trashes/501/old.jpg", []byte("x"))
	e.file(".valkyrie-tmp-123", []byte("x"))
	e.file(".hidden-but-real.txt", []byte("keep me"))
	res := e.run(rules.Default(), nil)
	e.skipped(res, ".DS_Store", "system file")
	e.skipped(res, "._photo.jpg", "system file")
	e.skipped(res, "Thumbs.db", "system file")
	e.skipped(res, ".Trashes", "system folder")
	e.skipped(res, ".valkyrie-tmp-123", "temporary")
	e.dest(res, ".hidden-but-real.txt")
}

func TestUnreadableFileSkipped(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("permissions cannot block reads here")
	}
	e := newEnv(t)
	p := e.file("locked.txt", []byte("x"))
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
	res := e.run(rules.Default(), nil)
	e.skipped(res, "locked.txt", "cannot read")
}

func TestOverlapRefused(t *testing.T) {
	e := newEnv(t)
	_, err := Run(context.Background(), Options{Source: e.src, Dest: filepath.Join(e.src, "out"), Config: rules.Default()})
	if !errors.Is(err, pathsafe.ErrOverlap) {
		t.Fatalf("got %v", err)
	}
}

func TestInvalidConfigRefused(t *testing.T) {
	e := newEnv(t)
	c := rules.Default()
	c.Pattern = "{nope}"
	if _, err := Run(context.Background(), Options{Source: e.src, Dest: e.dst, Config: c}); err == nil {
		t.Fatal("bad config accepted")
	}
}

type snap struct {
	mode  fs.FileMode
	size  int64
	mtime time.Time
	hash  string
}

func snapshot(t *testing.T, root string) map[string]snap {
	t.Helper()
	out := make(map[string]snap)
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(p)
		if err != nil {
			return err
		}
		s := snap{mode: info.Mode(), size: info.Size(), mtime: info.ModTime()}
		if info.Mode().IsRegular() {
			b, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			s.hash = sum(b)
		}
		out[p] = s
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestScanIsReadOnly(t *testing.T) {
	e := newEnv(t)
	djiFolder(e)
	e.file("a.jpg", fixture.JPEG(time.Date(2021, 1, 10, 9, 0, 0, 0, time.Local), "x"))
	e.file("same.txt", []byte("dup"))
	e.file("same2.txt", []byte("dup"))
	e.file("Tool.app/Contents/x", []byte("x"))
	e.destFile("Documents/2020/02/same.txt", []byte("dup"))
	before := snapshot(t, filepath.Dir(e.src)) // source and destination
	for _, c := range []rules.Config{rules.Default(), cfg(func(c *rules.Config) { c.Bundles = rules.BundlesCopyWhole })} {
		res := e.run(c, nil)
		if res.CopyCount == 0 {
			t.Fatal("expected some copies in the plan")
		}
	}
	after := snapshot(t, filepath.Dir(e.src))
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("scan changed the file system:\nbefore %v\nafter  %v", before, after)
	}
}

func TestIsVariant(t *testing.T) {
	yes := []string{"clip.mp4", "clip (2).mp4", "clip (12).mp4"}
	no := []string{"clip (0).mp4", "clip (02).mp4", "clip ().mp4", "clip (x).mp4", "clip2.mp4", "clip (2).mov", "clips.mp4"}
	for _, k := range yes {
		if !isVariant(k, "clip", ".mp4") {
			t.Errorf("%s should be a variant", k)
		}
	}
	for _, k := range no {
		if isVariant(k, "clip", ".mp4") {
			t.Errorf("%s should not be a variant", k)
		}
	}
}

func TestDuplicateKeeperRanking(t *testing.T) {
	e := newEnv(t)
	// Shortest name wins, even when it sorts later.
	e.file("docs/notes copy.md", []byte("notes"))
	e.file("docs/notes.md", []byte("notes"))
	// Same name length: the shallowest folder wins, even when it sorts later.
	e.file("a/b/x.txt", []byte("x"))
	e.file("z/x.txt", []byte("x"))
	// Full tie: sort order decides.
	e.file("m/y.txt", []byte("y"))
	e.file("n/y.txt", []byte("y"))
	res := e.run(rules.Default(), nil)
	src := res.Roots.Source
	e.dest(res, "docs/notes.md")
	e.skipped(res, "docs/notes copy.md", "duplicate of "+filepath.Join(src, "docs", "notes.md"))
	e.dest(res, "z/x.txt")
	e.skipped(res, "a/b/x.txt", "duplicate of "+filepath.Join(src, "z", "x.txt"))
	e.dest(res, "m/y.txt")
	e.skipped(res, "n/y.txt", "duplicate of "+filepath.Join(src, "m", "y.txt"))
}

func TestDuplicateGroupsStayWhole(t *testing.T) {
	e := newEnv(t)
	clip := fixture.MP4(time.Date(2023, 6, 10, 12, 0, 0, 0, time.UTC), 0, "video")
	// Group A carries more sidecars, so it wins even though it is deeper.
	e.file("DCIM/100MEDIA/DJI_0001.MP4", clip)
	e.file("DCIM/100MEDIA/DJI_0001.LRF", []byte("proxy"))
	e.file("DCIM/100MEDIA/DJI_0001.SRT", []byte("telemetry"))
	// Group B's only sidecar has the same content as one of A's.
	e.file("Backup/DJI_0001.MP4", clip)
	e.file("Backup/DJI_0001.SRT", []byte("telemetry"))
	// A lone file with a sidecar's content must not pull the SRT away.
	e.file("t.srt", []byte("telemetry"))
	res := e.run(rules.Default(), nil)
	src := res.Roots.Source
	keptVideo := filepath.Join(src, "DCIM", "100MEDIA", "DJI_0001.MP4")
	if got := e.dest(res, "DCIM/100MEDIA/DJI_0001.MP4"); got != "Videos/2023/06/DJI_0001.MP4" {
		t.Errorf("kept video: %s", got)
	}
	e.dest(res, "DCIM/100MEDIA/DJI_0001.LRF")
	e.dest(res, "DCIM/100MEDIA/DJI_0001.SRT")
	e.skipped(res, "Backup/DJI_0001.MP4", "duplicate of "+keptVideo)
	e.skipped(res, "Backup/DJI_0001.SRT", "paired video DJI_0001.MP4 is a duplicate")
	e.skipped(res, "t.srt", "duplicate of "+filepath.Join(src, "DCIM", "100MEDIA", "DJI_0001.SRT"))
	assertSidecarsBesideVideos(t, res)
	assertNoUniqueContentLost(t, e, res)
}

// assertSidecarsBesideVideos checks every copied sidecar lands next to a
// copied video with the same name.
func assertSidecarsBesideVideos(t *testing.T, res *Result) {
	t.Helper()
	kept := map[string]bool{}
	for _, it := range res.Items {
		if it.Action == plan.ActionCopy {
			kept[strings.ToLower(it.Destination)] = true
		}
	}
	for d := range kept {
		if ext := filepath.Ext(d); ext == ".srt" || ext == ".lrf" {
			if !kept[strings.TrimSuffix(d, ext)+".mp4"] {
				t.Errorf("sidecar %s was separated from its video", d)
			}
		}
	}
}

// assertNoUniqueContentLost checks that every distinct content in the source
// (except LRFs left behind on purpose) is copied at least once.
func assertNoUniqueContentLost(t *testing.T, e *env, res *Result) {
	t.Helper()
	copied := map[string]bool{}
	for _, it := range res.Items {
		if it.Action == plan.ActionCopy {
			copied[it.Hash] = true
		}
	}
	for _, it := range res.Items {
		if it.Action == plan.ActionSkip && it.Hash != "" && !copied[it.Hash] && !strings.Contains(it.Reason, "left behind") {
			t.Errorf("unique content skipped: %s (%s)", it.Source, it.Reason)
		}
	}
}

func TestDuplicateVideoOnlyOneHasSidecars(t *testing.T) {
	e := newEnv(t)
	clip := fixture.MP4(time.Date(2023, 6, 10, 12, 0, 0, 0, time.UTC), 0, "video")
	// The bare copy has the better name and folder, but no sidecars.
	e.file("c.mp4", clip)
	e.file("DCIM/100MEDIA/DJI_0001.MP4", clip)
	e.file("DCIM/100MEDIA/DJI_0001.SRT", []byte("telemetry"))
	res := e.run(rules.Default(), nil)
	e.dest(res, "DCIM/100MEDIA/DJI_0001.MP4")
	e.dest(res, "DCIM/100MEDIA/DJI_0001.SRT")
	e.skipped(res, "c.mp4", "duplicate of "+filepath.Join(res.Roots.Source, "DCIM", "100MEDIA", "DJI_0001.MP4"))
	assertSidecarsBesideVideos(t, res)
	assertNoUniqueContentLost(t, e, res)
}

func TestDuplicateVideoDifferentSidecarsKeepsBoth(t *testing.T) {
	e := newEnv(t)
	clip := fixture.MP4(time.Date(2023, 6, 10, 12, 0, 0, 0, time.UTC), 0, "video")
	e.file("A/DJI_0001.MP4", clip)
	e.file("A/DJI_0001.SRT", []byte("flight one telemetry"))
	e.file("A/DJI_0001.LRF", []byte("proxy"))
	e.file("B/DJI_0001.MP4", clip)
	e.file("B/DJI_0001.SRT", []byte("flight two telemetry"))
	e.file("B/DJI_0001.LRF", []byte("proxy")) // same as A's
	res := e.run(rules.Default(), nil)
	src := res.Roots.Source
	if got := e.dest(res, "A/DJI_0001.MP4"); got != "Videos/2023/06/DJI_0001.MP4" {
		t.Errorf("A video: %s", got)
	}
	if got := e.dest(res, "B/DJI_0001.MP4"); got != "Videos/2023/06/DJI_0001 (2).MP4" {
		t.Errorf("B video: %s", got)
	}
	if got := e.dest(res, "B/DJI_0001.SRT"); got != "Videos/2023/06/DJI_0001 (2).SRT" {
		t.Errorf("B srt: %s", got)
	}
	// B's LRF has the same content as A's, but the group stays whole.
	if got := e.dest(res, "B/DJI_0001.LRF"); got != "Videos/2023/06/DJI_0001 (2).LRF" {
		t.Errorf("B lrf: %s", got)
	}
	want := "same video as " + filepath.Join(src, "A", "DJI_0001.MP4") + ", kept as well because its sidecars differ (DJI_0001.SRT)"
	if r := e.find(res, "B/DJI_0001.MP4").Reason; !strings.Contains(r, want) {
		t.Errorf("reason %q should contain %q", r, want)
	}
	assertSidecarsBesideVideos(t, res)
	assertNoUniqueContentLost(t, e, res)
}

func TestDuplicateVideoSidecarsSubsetSkipped(t *testing.T) {
	e := newEnv(t)
	clip := fixture.MP4(time.Date(2023, 6, 10, 12, 0, 0, 0, time.UTC), 0, "video")
	e.file("A/DJI_0001.MP4", clip)
	e.file("A/DJI_0001.SRT", []byte("telemetry"))
	e.file("A/DJI_0001.LRF", []byte("proxy"))
	e.file("B/DJI_0001.MP4", clip)
	e.file("B/DJI_0001.LRF", []byte("proxy"))
	e.file("C/DJI_0001.MP4", clip)
	e.file("C/DJI_0001.SRT", []byte("telemetry"))
	e.file("C/DJI_0001.LRF", []byte("a different proxy"))
	res := e.run(rules.Default(), nil)
	e.dest(res, "A/DJI_0001.MP4")
	e.skipped(res, "B/DJI_0001.MP4", "duplicate of")
	e.skipped(res, "B/DJI_0001.LRF", "is a duplicate")
	// C has one unique sidecar, so its whole group is kept.
	e.dest(res, "C/DJI_0001.MP4")
	e.dest(res, "C/DJI_0001.SRT")
	if r := e.find(res, "C/DJI_0001.MP4").Reason; !strings.Contains(r, "sidecars differ (DJI_0001.LRF)") {
		t.Errorf("reason %q", r)
	}
	assertSidecarsBesideVideos(t, res)
	assertNoUniqueContentLost(t, e, res)
}

func TestDuplicateVideoLRFLeftBehindDoesNotCount(t *testing.T) {
	e := newEnv(t)
	clip := fixture.MP4(time.Date(2023, 6, 10, 12, 0, 0, 0, time.UTC), 0, "video")
	e.file("A/DJI_0001.MP4", clip)
	e.file("A/DJI_0001.SRT", []byte("telemetry"))
	e.file("B/DJI_0001.MP4", clip)
	e.file("B/DJI_0001.SRT", []byte("telemetry"))
	e.file("B/DJI_0001.LRF", []byte("proxy that will be left behind"))
	res := e.run(cfg(func(c *rules.Config) { c.LRF = rules.LRFLeave }), nil)
	e.dest(res, "A/DJI_0001.MP4")
	e.skipped(res, "B/DJI_0001.MP4", "duplicate of")
	e.skipped(res, "B/DJI_0001.LRF", "left behind")
	assertNoUniqueContentLost(t, e, res)
}

func TestGroupAndDuplicateLinks(t *testing.T) {
	e := newEnv(t)
	djiFolder(e)
	clip, _ := os.ReadFile(filepath.Join(e.src, "DCIM", "DJI_0001.MP4"))
	e.file("old/DJI_0001.MP4", clip) // duplicate with no sidecars
	res := e.run(rules.Default(), nil)
	src := res.Roots.Source
	video := filepath.Join(src, "DCIM", "DJI_0001.MP4")
	if g := e.find(res, "DCIM/dji_0001.srt").GroupLeader; g != video {
		t.Errorf("srt group %q", g)
	}
	if g := e.find(res, "DCIM/DJI_0001.LRF").GroupLeader; g != video {
		t.Errorf("lrf group %q", g)
	}
	if g := e.find(res, "DCIM/DJI_0001.MP4").GroupLeader; g != "" {
		t.Errorf("video should lead its own group, got %q", g)
	}
	if d := e.find(res, "old/DJI_0001.MP4").DupOf; d != video {
		t.Errorf("dup link %q", d)
	}
}

func TestCategoryByContent(t *testing.T) {
	e := newEnv(t)
	e.file("scan0001", fixture.PNG(time.Date(2020, 1, 1, 0, 0, 0, 0, time.Local))) // no extension
	e.file("backup.bak", fixture.Zip())                                            // unknown extension
	e.file("invoice", fixture.PDF(time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)))
	e.file("notes", []byte("just some text\n"))
	e.file("photo.jpg", append(fixture.Zip(), 0)) // a known extension wins over content
	res := e.run(cfg(func(c *rules.Config) { c.Pattern = rules.PatternCategory }), nil)
	for name, want := range map[string]string{
		"scan0001": "Images", "backup.bak": "Archives", "invoice": "Documents", "notes": "Others", "photo.jpg": "Images",
	} {
		if got := e.dest(res, name); got != want+"/"+name {
			t.Errorf("%s: got %s want %s", name, got, want)
		}
	}
	if r := e.find(res, "backup.bak").Reason; !strings.HasPrefix(r, "Archives by file content") {
		t.Errorf("reason %q", r)
	}
	if r := e.find(res, "notes").Reason; !strings.HasPrefix(r, "Others by file type") {
		t.Errorf("reason %q", r)
	}
}

func TestDocumentDatesUsed(t *testing.T) {
	e := newEnv(t)
	e.file("report.pdf", fixture.PDF(time.Date(2019, 6, 15, 12, 0, 0, 0, time.UTC)))
	e.file("letter.docx", fixture.DOCX(time.Date(2018, 3, 10, 12, 0, 0, 0, time.UTC)))
	e.file("old.pdf", fixture.PDFNoDate())
	res := e.run(cfg(func(c *rules.Config) { c.Pattern = rules.PatternCategoryYear }), nil)
	if got := e.dest(res, "report.pdf"); got != "Documents/2019/report.pdf" {
		t.Errorf("pdf: %s", got)
	}
	if got := e.dest(res, "letter.docx"); got != "Documents/2018/letter.docx" {
		t.Errorf("docx: %s", got)
	}
	if it := e.find(res, "report.pdf"); it.DateSource != DateDocument || !strings.HasSuffix(it.Reason, "date from document metadata") {
		t.Errorf("%q %q", it.DateSource, it.Reason)
	}
	if it := e.find(res, "old.pdf"); it.DateSource != DateModified {
		t.Errorf("unreadable pdf: %q", it.DateSource)
	}
}
