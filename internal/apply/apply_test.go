package apply

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/fixture"
	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
	"github.com/hmnshushrma-codes/valkyrie/internal/scan"
	"github.com/hmnshushrma-codes/valkyrie/internal/storage"
)

var mtime = time.Date(2020, 2, 15, 12, 0, 0, 0, time.Local)

type env struct {
	t        *testing.T
	base     string
	src, dst string
	runs     string
	manifest []byte
	planned  []plan.Entry
	st       storage.Storage
}

func write(t *testing.T, p string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
}

func newEnv(t *testing.T) *env { return newEnvOn(t, "") }

// newEnvOn puts the destination on another volume when volume is set.
func newEnvOn(t *testing.T, volume string) *env {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, base: base, src: filepath.Join(base, "src"), dst: filepath.Join(base, "drive", "sorted"), runs: filepath.Join(base, "home", "runs")}
	if volume != "" {
		drive, err := os.MkdirTemp(volume, "valkyrie-test-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.RemoveAll(drive) })
		e.dst = filepath.Join(drive, "sorted")
	}
	files := map[string][]byte{
		"DCIM/DJI_0001.MP4": fixture.MP4(time.Date(2023, 6, 10, 12, 0, 0, 0, time.UTC), 0, strings.Repeat("frame", 20)),
		"DCIM/DJI_0001.SRT": []byte("telemetry telemetry telemetry"),
		"docs/report.pdf":   []byte(strings.Repeat("%PDF ", 30)),
		"photos/a.jpg":      fixture.JPEG(time.Date(2021, 5, 9, 8, 0, 0, 0, time.Local), "pixels pixels"),
		"photos/b.png":      []byte("not really a png but fine"),
		"notes.txt":         []byte("remember the milk"),
		"notes-copy.txt":    []byte("remember the milk"),
		"empty.txt":         nil,
	}
	for rel, data := range files {
		write(t, filepath.Join(e.src, filepath.FromSlash(rel)), data)
	}
	if err := os.MkdirAll(filepath.Dir(e.dst), 0o755); err != nil {
		t.Fatal(err)
	}
	e.rescan()
	return e
}

func (e *env) rescan() {
	e.t.Helper()
	res, err := scan.Run(context.Background(), scan.Options{Source: e.src, Dest: e.dst, Config: rules.Default()})
	if err != nil {
		e.t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := plan.Write(&buf, res.Entries()); err != nil {
		e.t.Fatal(err)
	}
	e.manifest = buf.Bytes()
	e.planned = res.Entries()
}

func (e *env) opts(hook func(string, int) error) Options {
	return Options{ManifestData: e.manifest, Source: e.src, Dest: e.dst, RunsDir: e.runs, Storage: e.st, hook: hook, chunkSize: 4}
}

func (e *env) apply(hook func(string, int) error) (*Report, error) {
	return Apply(context.Background(), e.opts(hook))
}

func (e *env) mustApply() *Report {
	e.t.Helper()
	rep, err := e.apply(nil)
	if err != nil {
		e.t.Fatal(err)
	}
	return rep
}

// copyRows returns the 1-based row numbers of planned copies.
func (e *env) copyRows() []int {
	var out []int
	for i, p := range e.planned {
		if p.Action == plan.ActionCopy {
			out = append(out, i+1)
		}
	}
	return out
}

func sum(b []byte) string { s := sha256.Sum256(b); return hex.EncodeToString(s[:]) }

// tree returns every regular file under root (relative path -> hash) and
// fails on anything else that is not a folder.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == root {
			return fs.SkipAll
		}
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		// macOS writes AppleDouble "._name" metadata files on FAT and exFAT.
		// The OS owns them and removes them with their file or folder.
		if runtime.GOOS == "darwin" && strings.HasPrefix(d.Name(), "._") {
			return nil
		}
		if !d.Type().IsRegular() {
			t.Errorf("unexpected non-file %s", p)
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = sum(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// expected is what the destination holds after a clean run of the plan.
func (e *env) expected() map[string]string {
	out := map[string]string{}
	for _, p := range e.planned {
		if p.Action == plan.ActionCopy {
			rel, _ := filepath.Rel(e.dst, p.Destination)
			out[filepath.ToSlash(rel)] = p.Hash
		}
	}
	return out
}

func (e *env) assertComplete(rep *Report) {
	e.t.Helper()
	got := tree(e.t, e.dst)
	if want := e.expected(); !reflect.DeepEqual(got, want) {
		e.t.Fatalf("destination is not exactly the plan:\n got  %v\n want %v", keys(got), keys(want))
	}
	for _, r := range rep.Rows {
		if r.Action == plan.ActionCopy && r.Status != plan.StatusDone {
			e.t.Fatalf("row %s: status %s (%s)", r.Source, r.Status, r.Reason)
		}
	}
}

func (e *env) assertEmptyDest() {
	e.t.Helper()
	if got := tree(e.t, e.dst); len(got) != 0 {
		e.t.Fatalf("destination should be empty, has %v", keys(got))
	}
	if _, err := os.Stat(e.dst); !errors.Is(err, fs.ErrNotExist) {
		e.t.Fatalf("undo should remove the folders it created: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(e.dst)); err != nil {
		e.t.Fatal("undo removed a folder it did not create")
	}
}

func keys(m map[string]string) []string {
	var k []string
	for x := range m {
		k = append(k, x)
	}
	sort.Strings(k)
	return k
}

func TestApplyCopiesVerifiesAndPreservesTime(t *testing.T) {
	e := newEnv(t)
	before := tree(t, e.src)
	rep := e.mustApply()
	e.assertComplete(rep)
	if rep.Copied != len(e.copyRows()) || rep.Failed != 0 || rep.Skipped != 1 {
		t.Fatalf("counts: %+v", rep)
	}
	for _, r := range rep.Rows {
		if r.Action != plan.ActionCopy {
			continue
		}
		info, err := os.Stat(r.Destination)
		if err != nil {
			t.Fatal(err)
		}
		if !info.ModTime().Equal(mtime) {
			t.Errorf("%s: modified time %v, want %v", r.Destination, info.ModTime(), mtime)
		}
	}
	if !reflect.DeepEqual(before, tree(t, e.src)) {
		t.Fatal("source changed")
	}
	if _, err := os.Stat(rep.ResultPath); err != nil {
		t.Fatal("no result manifest:", err)
	}
	// The same manifest cannot be applied twice.
	if _, err := e.apply(nil); !errors.Is(err, ErrAlreadyApplied) {
		t.Fatalf("second apply: %v", err)
	}
}

type noRename struct{ storage.Local }

func (noRename) RenameNoReplace(string, string) error { return storage.ErrUnsupported }

func modes(t *testing.T, f func(t *testing.T, st storage.Storage)) {
	t.Run("rename", func(t *testing.T) { f(t, storage.Local{}) })
	t.Run("exclusive", func(t *testing.T) { f(t, noRename{}) })
}

func TestNeverOverwrite(t *testing.T) {
	modes(t, func(t *testing.T, st storage.Storage) {
		e := newEnv(t)
		e.st = st
		// After the scan, files appear at two planned names: one exact, one
		// differing only in case.
		var exact, cased string
		for _, p := range e.planned {
			switch {
			case strings.HasSuffix(p.Source, "report.pdf"):
				exact = p.Destination
			case strings.HasSuffix(p.Source, "notes.txt"):
				cased = filepath.Join(filepath.Dir(p.Destination), "NOTES.TXT")
			}
		}
		write(t, exact, []byte("someone else's report"))
		write(t, cased, []byte("someone else's notes"))
		rep := e.mustApply()
		if b, _ := os.ReadFile(exact); string(b) != "someone else's report" {
			t.Fatal("existing file was replaced")
		}
		if b, _ := os.ReadFile(cased); string(b) != "someone else's notes" {
			t.Fatal("existing case-variant file was replaced")
		}
		for _, r := range rep.Rows {
			if strings.HasSuffix(r.Source, "report.pdf") && filepath.Base(r.Destination) != "report (2).pdf" {
				t.Errorf("report went to %s", r.Destination)
			}
			if strings.HasSuffix(r.Source, "notes.txt") && filepath.Base(r.Destination) != "notes (2).txt" {
				t.Errorf("notes went to %s", r.Destination)
			}
			if r.Action == plan.ActionCopy && r.Status != plan.StatusDone {
				t.Errorf("%s: %s %s", r.Source, r.Status, r.Reason)
			}
		}
	})
}

// A file appears at the final name in the instant before the rename (or the
// exclusive create). The no-replace primitive must catch it.
func TestNeverOverwriteRace(t *testing.T) {
	modes(t, func(t *testing.T, st storage.Storage) {
		e := newEnv(t)
		e.st = st
		var target string
		row := 0
		for i, p := range e.planned {
			if strings.HasSuffix(p.Source, "report.pdf") {
				target, row = p.Destination, i+1
			}
		}
		step := "before-rename"
		if _, ok := st.(noRename); ok {
			step = "before-intent"
		}
		raced := false
		rep, err := e.apply(func(s string, n int) error {
			// In exclusive mode the first row switches modes; race on the
			// report's own exclusive create.
			if s == step && n == row && !raced {
				raced = true
				write(t, target, []byte("racer"))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if !raced {
			t.Fatal("hook never ran")
		}
		if b, _ := os.ReadFile(target); string(b) != "racer" {
			t.Fatal("the racing file was replaced")
		}
		for _, r := range rep.Rows {
			if strings.HasSuffix(r.Source, "report.pdf") {
				if r.Status != plan.StatusDone || filepath.Base(r.Destination) != "report (2).pdf" {
					t.Fatalf("report: %s %s %s", r.Status, r.Destination, r.Reason)
				}
			}
		}
	})
}

func TestSourceChangedSinceScan(t *testing.T) {
	e := newEnv(t)
	write(t, filepath.Join(e.src, "notes.txt"), []byte("remember the MILK")) // same size, new content
	write(t, filepath.Join(e.src, "photos", "b.png"), []byte("bigger than it was before the scan"))
	if err := os.Remove(filepath.Join(e.src, "docs", "report.pdf")); err != nil {
		t.Fatal(err)
	}
	symlinked := false
	srt := filepath.Join(e.src, "DCIM", "DJI_0001.SRT")
	if runtime.GOOS != "windows" {
		if err := os.Remove(srt); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(e.src, "notes-copy.txt"), srt); err != nil {
			t.Fatal(err)
		}
		symlinked = true
	}
	rep := e.mustApply()
	want := map[string]string{
		"notes.txt":    "content no longer matches",
		"b.png":        "size was",
		"report.pdf":   "the file is gone",
		"DJI_0001.SRT": "no longer a regular file",
	}
	for _, r := range rep.Rows {
		part, ok := want[filepath.Base(r.Source)]
		if !ok || (filepath.Base(r.Source) == "DJI_0001.SRT" && !symlinked) {
			continue
		}
		if r.Status != plan.StatusFailed || !strings.Contains(r.Reason, "changed since the scan") || !strings.Contains(r.Reason, part) {
			t.Errorf("%s: status %s reason %q", r.Source, r.Status, r.Reason)
		}
		if _, err := os.Lstat(r.Destination); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s was copied anyway", r.Source)
		}
	}
	for rel := range tree(t, e.dst) {
		if strings.Contains(rel, tempPrefix) {
			t.Errorf("temp file left behind: %s", rel)
		}
	}
	if rep.Failed < 3 {
		t.Fatalf("failed count %d", rep.Failed)
	}
}

func TestHostileManifestRefused(t *testing.T) {
	e := newEnv(t)
	evil := bytes.Replace(e.manifest, []byte(e.dst), []byte(filepath.Join(e.base, "elsewhere")), 1)
	_, err := Apply(context.Background(), Options{ManifestData: evil, Source: e.src, Dest: e.dst, RunsDir: e.runs})
	if err == nil || !strings.Contains(err.Error(), "not inside") {
		t.Fatalf("got %v", err)
	}
	// Pointing the roots elsewhere does not help either.
	_, err = Apply(context.Background(), Options{ManifestData: e.manifest, Source: e.src, Dest: filepath.Join(e.base, "other"), RunsDir: e.runs})
	if err == nil {
		t.Fatal("manifest applied to a different destination")
	}
	if _, err := os.Stat(e.dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("destination created by a refused run")
	}
}

type smallDisk struct {
	storage.Local
	free uint64
	fs   string
}

func (s smallDisk) Volume(string) (storage.Volume, error) {
	return storage.Volume{FSType: s.fs, Free: s.free}, nil
}

func TestNoSpace(t *testing.T) {
	e := newEnv(t)
	e.st = smallDisk{free: 1000, fs: "apfs"}
	if _, err := e.apply(nil); !errors.Is(err, ErrNoSpace) {
		t.Fatalf("got %v", err)
	}
	if _, err := os.Stat(e.dst); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("something was written despite the space check")
	}
}

func TestFAT32LargeFiles(t *testing.T) {
	e := newEnv(t)
	e.st = smallDisk{free: 1 << 50, fs: "fat"}
	// Claim one file is 5 GiB; it is refused before any reading.
	rows, _ := plan.Read(bytes.NewReader(e.manifest))
	for i := range rows {
		if strings.HasSuffix(rows[i].Source, "report.pdf") {
			rows[i].Size = 5 << 30
		}
	}
	var buf bytes.Buffer
	_ = plan.Write(&buf, rows)
	e.manifest = buf.Bytes()
	rep := e.mustApply()
	if len(rep.Warnings) == 0 || !strings.Contains(rep.Warnings[0], "FAT32") {
		t.Fatalf("no FAT32 warning: %v", rep.Warnings)
	}
	for _, r := range rep.Rows {
		if strings.HasSuffix(r.Source, "report.pdf") && (r.Status != plan.StatusFailed || !strings.Contains(r.Reason, "FAT32")) {
			t.Fatalf("big file: %s %s", r.Status, r.Reason)
		}
	}
	if rep.Copied != len(e.copyRows())-1 {
		t.Fatalf("copied %d", rep.Copied)
	}
}

var errBoom = errors.New("simulated power cut")

// The interruption matrix: stop at every step, then check that resume
// finishes the plan exactly and that undo removes everything.
func TestInterruptions(t *testing.T) {
	type tc struct {
		mode string
		step string
	}
	var cases []tc
	for _, s := range []string{"before-intent", "during-copy", "before-rename", "before-done"} {
		cases = append(cases, tc{"rename", s})
	}
	for _, s := range []string{"before-intent", "before-created", "during-copy", "before-done"} {
		cases = append(cases, tc{"exclusive", s})
	}
	for _, c := range cases {
		for _, after := range []string{"resume", "undo"} {
			t.Run(fmt.Sprintf("%s/%s/then-%s", c.mode, c.step, after), func(t *testing.T) {
				e := newEnv(t)
				if c.mode == "exclusive" {
					e.st = noRename{}
				}
				srcBefore := tree(t, e.src)
				// Stop on the second copy, so a first file is already done.
				target := e.copyRows()[1]
				_, err := e.apply(func(step string, n int) error {
					if step == c.step && n == target {
						return errBoom
					}
					return nil
				})
				if !errors.Is(err, errBoom) {
					t.Fatalf("expected the simulated crash, got %v", err)
				}
				e.checkCrashState(c.mode, c.step, target)

				// The process died: a half-written journal line is possible.
				e.appendGarbageToJournal()

				// The empty file case: the exclusive create happened but was
				// never confirmed, so Valkyrie cannot know it is its own.
				orphan := c.mode == "exclusive" && c.step == "before-created"
				orphanPath := e.planned[target-1].Destination

				switch after {
				case "resume":
					rep, err := e.apply(nil)
					if err != nil {
						t.Fatal(err)
					}
					if !rep.Resumed {
						t.Fatal("did not resume")
					}
					if orphan {
						e.checkOrphanResume(rep, target, orphanPath)
					} else {
						e.assertComplete(rep)
						if rep.AlreadyDone < 1 {
							t.Fatalf("finished rows were redone: %+v", rep)
						}
					}
					if _, err := Undo(context.Background(), e.runs, rep.RunID, nil); err != nil {
						t.Fatal(err)
					}
				case "undo":
					runs, _ := ListRuns(e.runs)
					if _, err := Undo(context.Background(), e.runs, runs[0].ID, nil); err != nil {
						t.Fatal(err)
					}
				}
				if orphan {
					// Undo leaves the unconfirmed file alone.
					got := tree(t, e.dst)
					rel, _ := filepath.Rel(e.dst, orphanPath)
					if len(got) != 1 || got[filepath.ToSlash(rel)] != sum(nil) {
						t.Fatalf("expected only the empty orphan to remain, got %v", got)
					}
				} else {
					e.assertEmptyDest()
				}
				if !reflect.DeepEqual(srcBefore, tree(t, e.src)) {
					t.Fatal("source changed")
				}
			})
		}
	}
}

// checkCrashState checks the destination right after the stop.
func (e *env) checkCrashState(mode, step string, row int) {
	e.t.Helper()
	planned := e.planned[row-1].Destination
	temps := 0
	for rel := range tree(e.t, e.dst) {
		if strings.Contains(rel, tempPrefix) {
			temps++
		}
	}
	_, finalErr := os.Lstat(planned)
	switch {
	case mode == "rename" && (step == "during-copy" || step == "before-rename"):
		if temps != 1 || finalErr == nil {
			e.t.Fatalf("%s: want one temp file and no final file, got %d temps, final %v", step, temps, finalErr)
		}
	case step == "before-done":
		if temps != 0 || finalErr != nil {
			e.t.Fatalf("%s: want the final file and no temp, got %d temps, final %v", step, temps, finalErr)
		}
	case mode == "exclusive" && step != "before-intent":
		if finalErr != nil {
			e.t.Fatalf("%s: the exclusive create should have happened", step)
		}
	default:
		if temps != 0 || finalErr == nil {
			e.t.Fatalf("%s: nothing should exist yet, got %d temps, final %v", step, temps, finalErr)
		}
	}
}

func (e *env) checkOrphanResume(rep *Report, row int, orphan string) {
	e.t.Helper()
	if len(rep.Warnings) == 0 || !strings.Contains(strings.Join(rep.Warnings, "\n"), "untouched") {
		e.t.Fatalf("expected a warning about the orphan, got %v", rep.Warnings)
	}
	if b, err := os.ReadFile(orphan); err != nil || len(b) != 0 {
		e.t.Fatal("the orphan should be left as it was")
	}
	r := rep.Rows[row-1]
	if r.Status != plan.StatusDone || r.Destination == orphan {
		e.t.Fatalf("row should be copied under a new name: %s %s", r.Status, r.Destination)
	}
	if !fileMatches(context.Background(), r.Destination, r.Size, r.Hash) {
		e.t.Fatal("copy does not match")
	}
}

func (e *env) appendGarbageToJournal() {
	e.t.Helper()
	runs, err := ListRuns(e.runs)
	if err != nil || len(runs) != 1 {
		e.t.Fatalf("runs: %v %v", runs, err)
	}
	p, _ := journalPath(e.runs, runs[0].ID)
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	_, _ = f.WriteString(`{"op":"done","row":99,"pa`)
	f.Close()
}

func TestUndoKeepsChangedFiles(t *testing.T) {
	e := newEnv(t)
	// Something already in the destination before the run.
	pre := filepath.Join(e.dst, "Documents", "mine.txt")
	write(t, pre, []byte("mine"))
	e.rescan()
	rep := e.mustApply()
	var changed string
	for _, r := range rep.Rows {
		if strings.HasSuffix(r.Source, "a.jpg") {
			changed = r.Destination
		}
	}
	if err := os.WriteFile(changed, []byte("edited after the copy"), 0o644); err != nil {
		t.Fatal(err)
	}
	u, err := Undo(context.Background(), e.runs, rep.RunID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.Kept) != 1 || !strings.Contains(u.Kept[0], "changed since") {
		t.Fatalf("kept: %v", u.Kept)
	}
	got := tree(t, e.dst)
	relChanged, _ := filepath.Rel(e.dst, changed)
	want := map[string]string{"Documents/mine.txt": sum([]byte("mine")), filepath.ToSlash(relChanged): sum([]byte("edited after the copy"))}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("after undo: %v", got)
	}
	// Undo again: nothing more to do, nothing breaks.
	u2, err := Undo(context.Background(), e.runs, rep.RunID, nil)
	if err != nil || u2.Removed != 0 {
		t.Fatalf("second undo: %+v %v", u2, err)
	}
	// After undo, the manifest can be applied again.
	e.mustApply()
}

func TestUndoRejectsBadRunID(t *testing.T) {
	for _, id := range []string{"../../etc/passwd", "", "20240101-000000-zzzzzzzz"} {
		if _, err := Undo(context.Background(), t.TempDir(), id, nil); err == nil {
			t.Errorf("accepted %q", id)
		}
	}
}

// A journal edited to point at files outside the destination is not obeyed.
func TestUndoIgnoresPathsOutsideDestination(t *testing.T) {
	e := newEnv(t)
	rep := e.mustApply()
	victim := filepath.Join(e.base, "victim.txt")
	write(t, victim, []byte("precious"))
	p, _ := journalPath(e.runs, rep.RunID)
	j, err := openJournal(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = j.write(Record{Op: opDone, Row: 1, Path: victim, Hash: sum([]byte("precious")), Size: 8})
	_ = j.write(Record{Op: opMkdir, Path: e.base})
	j.close()
	u, err := Undo(context.Background(), e.runs, rep.RunID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatal("undo deleted a file outside the destination")
	}
	if len(u.Kept) != 1 {
		t.Fatalf("kept: %v", u.Kept)
	}
}

func TestDriveLostThenResume(t *testing.T) {
	e := newEnv(t)
	// "Unplug" a drive by renaming its folder. Windows can't rename a folder
	// that holds an open file, and the current source file is still open at
	// this point, so there the destination drive goes away instead.
	gone := e.src
	if runtime.GOOS == "windows" {
		gone = e.dst
	}
	away := gone + "-unplugged"
	target := e.copyRows()[2]
	_, err := e.apply(func(step string, n int) error {
		if step == "before-done" && n == target {
			if err := os.Rename(gone, away); err != nil {
				t.Fatal(err)
			}
		}
		return nil
	})
	if !errors.Is(err, ErrDriveLost) {
		t.Fatalf("got %v", err)
	}
	if err := os.Rename(away, gone); err != nil {
		t.Fatal(err)
	}
	rep, err := e.apply(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Resumed {
		t.Fatal("did not resume")
	}
	e.assertComplete(rep)
}

func TestCancelCleansUp(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	target := e.copyRows()[1]
	opt := e.opts(func(step string, n int) error {
		if step == "during-copy" && n == target {
			cancel()
		}
		return nil
	})
	if _, err := Apply(ctx, opt); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	for rel := range tree(t, e.dst) {
		if strings.Contains(rel, tempPrefix) {
			t.Fatalf("temp file left after cancel: %s", rel)
		}
	}
	rep := e.mustApply()
	e.assertComplete(rep)
}

func TestDestinationSymlinkRefused(t *testing.T) {
	e := newEnv(t)
	outside := filepath.Join(e.base, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.dst, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(e.dst, "Documents")); err != nil {
		t.Skip("symlinks not available:", err)
	}
	e.rescan()
	rep := e.mustApply()
	if got := tree(t, outside); len(got) != 0 {
		t.Fatalf("wrote through a symlink: %v", got)
	}
	failed := 0
	for _, r := range rep.Rows {
		if strings.Contains(r.Destination, string(filepath.Separator)+"Documents"+string(filepath.Separator)) {
			if r.Status != plan.StatusFailed || !strings.Contains(r.Reason, "not a plain folder") {
				t.Errorf("%s: %s %s", r.Source, r.Status, r.Reason)
			}
			failed++
		}
	}
	if failed == 0 {
		t.Fatal("no rows targeted the symlinked folder")
	}
}

func TestStripVariant(t *testing.T) {
	cases := map[string][2]any{
		"clip":       {"clip", 1},
		"clip (3)":   {"clip", 3},
		"clip (1)":   {"clip (1)", 1},
		"clip (x)":   {"clip (x)", 1},
		"(2)":        {"(2)", 1},
		"a (2) (14)": {"a (2)", 14},
	}
	for in, want := range cases {
		s, n := stripVariant(in)
		if s != want[0] || n != want[1] {
			t.Errorf("%q: got %q %d", in, s, n)
		}
	}
}

// TestOnVolumes runs the safety checks against real file systems, such as
// FAT32 or exFAT disk images, listed in VALKYRIE_TEST_VOLUMES (separated by
// the OS path-list separator). It is skipped when the variable is unset.
func TestOnVolumes(t *testing.T) {
	list := os.Getenv("VALKYRIE_TEST_VOLUMES")
	if list == "" {
		if os.Getenv("VALKYRIE_REQUIRE_VOLUMES") != "" {
			t.Fatal("VALKYRIE_REQUIRE_VOLUMES is set but VALKYRIE_TEST_VOLUMES is empty")
		}
		t.Skip("VALKYRIE_TEST_VOLUMES not set")
	}
	for _, vol := range filepath.SplitList(list) {
		t.Run(filepath.Base(filepath.Dir(vol))+"-"+filepath.Base(vol), func(t *testing.T) {
			v, err := storage.Local{}.Volume(vol)
			if err != nil {
				t.Fatal(err)
			}
			if os.Getenv("VALKYRIE_REQUIRE_VOLUMES") != "" && !v.HasNoPermissions() {
				t.Fatalf("%s is %q, not FAT or exFAT", vol, v.FSType)
			}
			probe := filepath.Join(vol, ".valkyrie-probe-a")
			write(t, probe, []byte("a"))
			write(t, probe+"b", []byte("b"))
			rerr := storage.Local{}.RenameNoReplace(probe, probe+"b")
			b, _ := os.ReadFile(probe + "b")
			os.Remove(probe)
			os.Remove(probe + "b")
			t.Logf("%s: file system %q, no-replace rename: %v", vol, v.FSType, rerr)
			if string(b) != "b" {
				t.Fatal("RenameNoReplace replaced a file")
			}

			// Full run with a racing file, then an interrupted run resumed, then undo.
			e := newEnvOn(t, vol)
			var target string
			row := 0
			for i, p := range e.planned {
				if strings.HasSuffix(p.Source, "report.pdf") {
					target, row = p.Destination, i+1
				}
			}
			raced := false
			rep, err := e.apply(func(s string, n int) error {
				if n == row && !raced && (s == "before-rename" || s == "before-intent") {
					raced = true
					write(t, target, []byte("racer"))
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			if b, _ := os.ReadFile(target); string(b) != "racer" {
				t.Fatal("racing file replaced")
			}
			t.Logf("warnings: %v", rep.Warnings)
			if _, err := Undo(context.Background(), e.runs, rep.RunID, nil); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(target); err != nil {
				t.Fatal(err)
			}

			for _, step := range []string{"during-copy", "before-rename", "before-created", "before-done"} {
				e := newEnvOn(t, vol)
				hit := e.copyRows()[1]
				_, err := e.apply(func(s string, n int) error {
					if s == step && n == hit {
						return errBoom
					}
					return nil
				})
				if !errors.Is(err, errBoom) {
					// This step does not occur in the mode the volume uses.
					continue
				}
				rep, err := e.apply(nil)
				if err != nil {
					t.Fatalf("%s: resume: %v", step, err)
				}
				if step != "before-created" {
					e.assertComplete(rep)
				}
				if _, err := Undo(context.Background(), e.runs, rep.RunID, nil); err != nil {
					t.Fatal(err)
				}
				if step != "before-created" {
					e.assertEmptyDest()
				}
				t.Logf("%s: crash, resume and undo ok", step)
			}
		})
	}
}

// While one apply runs, a second apply or an undo is refused, even from
// another process (the lock is an OS file lock).
func TestOnlyOneApplyOrUndo(t *testing.T) {
	e := newEnv(t)
	other := newEnv(t)
	other.runs = e.runs // same data folder
	first := e.mustApply()
	held := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := other.apply(func(step string, n int) error {
			if step == "before-intent" && n == other.copyRows()[0] {
				close(held)
				<-release
			}
			return nil
		})
		done <- err
	}()
	<-held
	if _, err := e.apply(nil); !errors.Is(err, ErrBusy) {
		t.Errorf("second apply: %v", err)
	}
	if _, err := Undo(context.Background(), e.runs, first.RunID, nil); !errors.Is(err, ErrBusy) {
		t.Errorf("undo during apply: %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := Undo(context.Background(), e.runs, first.RunID, nil); err != nil {
		t.Fatalf("undo after apply finished: %v", err)
	}
}

// Each file reports start, then its copy and its check climbing to its size,
// in that order, so the app can show a bar for the file being copied.
func TestProgressPerFile(t *testing.T) {
	e := newEnv(t)
	var got []Progress
	o := e.opts(nil)
	o.Progress = func(p Progress) { got = append(got, p) }
	if _, err := Apply(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	rows := map[int]plan.Entry{}
	for _, n := range e.copyRows() {
		rows[n] = e.planned[n-1]
	}
	seen := map[int]bool{}
	for i, p := range got {
		want, ok := rows[p.Row]
		if !ok || p.Path != want.Source || p.Size != want.Size || p.Total != len(e.planned) {
			t.Fatalf("%d: %+v", i, p)
		}
		var prev *Progress
		if i > 0 {
			prev = &got[i-1]
		}
		switch p.Phase {
		case PhaseStart:
			if p.Bytes != 0 || seen[p.Row] {
				t.Fatalf("%d: %+v", i, p)
			}
			seen[p.Row] = true
			if prev != nil && (prev.Phase != PhaseVerify || prev.Bytes != prev.Size) && prev.Size > 0 {
				t.Errorf("row %d started before row %d finished checking: %+v", p.Row, prev.Row, prev)
			}
		case PhaseCopy:
			if prev == nil || prev.Row != p.Row || prev.Phase == PhaseVerify || p.Bytes <= prev.Bytes || p.Bytes > p.Size {
				t.Fatalf("%d: %+v after %+v", i, p, prev)
			}
		case PhaseVerify:
			if prev == nil || prev.Row != p.Row || (prev.Phase == PhaseCopy && prev.Bytes != p.Size) ||
				(prev.Phase == PhaseVerify && p.Bytes <= prev.Bytes) || p.Bytes > p.Size {
				t.Fatalf("%d: %+v after %+v", i, p, prev)
			}
		default:
			t.Fatalf("phase %q", p.Phase)
		}
	}
	if len(seen) != len(rows) {
		t.Errorf("started %d files, want %d", len(seen), len(rows))
	}
	if last := got[len(got)-1]; last.Phase != PhaseVerify || last.Bytes != last.Size {
		t.Errorf("last %+v", last)
	}
}
