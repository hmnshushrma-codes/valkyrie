// Package apply copies the files a manifest lists, verifies every copy,
// journals every file it creates so an interrupted run can resume, and undoes
// a run by removing only files it created that are still unchanged.
//
// It never deletes, moves or modifies a source file, and never replaces an
// existing destination file.
package apply

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/muninn"
	"github.com/hmnshushrma-codes/valkyrie/internal/pathsafe"
	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
	"github.com/hmnshushrma-codes/valkyrie/internal/storage"
)

// How a file is put in place.
const (
	// modeRename copies to a temp file, verifies it, then renames it into
	// place with an atomic no-replace rename.
	modeRename = "rename"
	// modeExclusive creates the final file with O_EXCL and copies into it.
	// Used where the file system has no no-replace rename. The final name
	// holds a partial file while copying; the journal tracks it.
	modeExclusive = "exclusive"
)

const tempPrefix = ".valkyrie-tmp-"

var (
	// ErrDriveLost means the source or destination disappeared mid-run.
	// Run apply again with the same manifest to resume.
	ErrDriveLost = errors.New("a drive was disconnected")
	// ErrNoSpace means the destination lacks room for the copy. Nothing was copied.
	ErrNoSpace = errors.New("not enough free space")
	// ErrAlreadyApplied means this manifest was already applied to these folders.
	ErrAlreadyApplied = errors.New("this manifest was already applied")
)

// Phases of one file, as Progress reports them.
const (
	PhaseStart  = "start"     // about to copy; Bytes is 0
	PhaseCopy   = "copying"   // Bytes copied so far
	PhaseVerify = "verifying" // Bytes of the copy checked so far
)

// Progress reports one file starting, then its copy and its check moving
// along, at most once per chunk.
type Progress struct {
	Row   int // 1-based manifest row
	Total int
	Path  string
	Phase string
	Bytes int64 // of this file, in this phase
	Size  int64 // of this file
}

// Options configure a run.
type Options struct {
	ManifestData []byte // the manifest exactly as approved
	Source       string
	Dest         string
	RunsDir      string
	Storage      storage.Storage // defaults to storage.Local
	Progress     func(Progress)
	History      Recorder // optional long-term memory (Muninn)

	// For tests: called at each step; a non-nil error stops the run at
	// once, as if the process had died, with no clean-up.
	hook      func(step string, row int) error
	chunkSize int
}

// Recorder keeps the long-term history of verified copies. The journal stays
// the source of truth: SyncRun rebuilds a run's history from it, so a
// history write lost to a crash is repaired on resume.
type Recorder interface {
	FileCopied(run muninn.RunRecord, f muninn.CopiedFile) error
	SyncRun(run muninn.RunRecord, files []muninn.CopiedFile) error
}

// Report is the outcome of a run.
type Report struct {
	RunID       string
	Resumed     bool
	Rows        []plan.Entry // the manifest with final destinations and statuses
	Copied      int
	AlreadyDone int
	Failed      int
	Skipped     int
	Warnings    []string
	ResultPath  string
}

type applier struct {
	ctx     context.Context
	opt     Options
	st      storage.Storage
	roots   pathsafe.Roots
	id      string
	j       *journal
	state   *runState
	mode    string
	rows    []plan.Entry
	listing map[string]map[string]bool // folder -> name keys, for case-insensitive clash checks
	report  *Report
	chunk   int

	historyWarned bool
}

type crash struct{ err error }

func (c crash) Error() string { return "stopped: " + c.err.Error() }
func (c crash) Unwrap() error { return c.err }

func (a *applier) hook(step string, row int) error {
	if a.opt.hook == nil {
		return nil
	}
	if err := a.opt.hook(step, row); err != nil {
		return crash{err}
	}
	return nil
}

// Apply runs (or resumes) the copy described by the manifest.
func Apply(ctx context.Context, opt Options) (*Report, error) {
	entries, err := plan.Read(bytes.NewReader(opt.ManifestData))
	if err != nil {
		return nil, err
	}
	roots, err := pathsafe.CheckRoots(opt.Source, opt.Dest)
	if err != nil {
		return nil, err
	}
	if err := plan.Validate(entries, roots.Source, roots.Dest); err != nil {
		return nil, fmt.Errorf("the manifest does not match these folders, or was edited unsafely:\n%w", err)
	}
	if opt.RunsDir == "" {
		return nil, errors.New("no runs folder")
	}
	unlock, err := lockRuns(opt.RunsDir)
	if err != nil {
		return nil, err
	}
	defer unlock()
	a := &applier{
		ctx: ctx, opt: opt, st: opt.Storage, roots: roots, rows: entries,
		mode:    modeRename,
		listing: make(map[string]map[string]bool),
		report:  &Report{},
		chunk:   1 << 20,
	}
	if a.st == nil {
		a.st = storage.Local{}
	}
	if opt.chunkSize > 0 {
		a.chunk = opt.chunkSize
	}
	sum := sha256.Sum256(opt.ManifestData)
	manifestSHA := hex.EncodeToString(sum[:])

	if err := a.openRun(manifestSHA); err != nil {
		return nil, err
	}
	defer a.j.close()
	a.report.RunID = a.id

	if err := a.syncHistory(muninn.RunRunning); err != nil {
		return nil, err
	}
	err = a.run()
	a.report.Rows = a.rows
	if err != nil {
		if !errors.As(err, new(crash)) {
			// A real crash cannot do this; resume repairs the history.
			_ = a.syncHistory(muninn.RunInterrupted)
		}
		return a.report, err
	}
	if err := a.j.write(Record{Op: opEnd}); err != nil {
		return a.report, err
	}
	if err := a.syncHistory(muninn.RunFinished); err != nil {
		return a.report, err
	}
	a.report.ResultPath, err = writeResult(opt.RunsDir, a.id, a.rows)
	return a.report, err
}

func (a *applier) runRecord(status string) muninn.RunRecord {
	r := muninn.RunRecord{
		ID: a.id, Source: a.roots.Source, Dest: a.roots.Dest, ManifestSHA: a.state.start.ManifestSHA,
		Status: status, Failed: a.report.Failed, Skipped: a.report.Skipped,
	}
	if !a.state.start.Time.IsZero() {
		r.StartedAt = a.state.start.Time.UTC().Format(time.RFC3339)
	}
	for _, st := range a.state.rows {
		if st.done != nil {
			r.Copied++
		}
	}
	return r
}

// syncHistory rewrites this run's history from the journal.
func (a *applier) syncHistory(status string) error {
	if a.opt.History == nil {
		return nil
	}
	var files []muninn.CopiedFile
	for n, st := range a.state.rows {
		if st.done == nil || n < 1 || n > len(a.rows) {
			continue
		}
		state := muninn.FilePresent
		if st.changed {
			state = muninn.FileChanged
		}
		files = append(files, muninn.CopiedFile{Source: a.rows[n-1].Source, Dest: st.done.Path, Hash: st.done.Hash, Size: st.done.Size, State: state})
	}
	if err := a.opt.History.SyncRun(a.runRecord(status), files); err != nil {
		return fmt.Errorf("updating Muninn's history: %w", err)
	}
	return nil
}

func newRunID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return time.Now().Format("20060102-150405") + "-" + hex.EncodeToString(b)
}

// openRun resumes the newest unfinished run of the same manifest and
// folders, or starts a new one.
func (a *applier) openRun(manifestSHA string) error {
	runs, err := ListRuns(a.opt.RunsDir)
	if err != nil {
		return err
	}
	for _, r := range runs {
		if r.Undone || r.Source != a.roots.Source || r.Dest != a.roots.Dest {
			continue
		}
		p, _ := journalPath(a.opt.RunsDir, r.ID)
		recs, err := loadJournal(p)
		if err != nil || recs[0].ManifestSHA != manifestSHA {
			continue
		}
		if r.Finished {
			return fmt.Errorf("%w in run %s; scan again to pick up new files, or undo that run first", ErrAlreadyApplied, r.ID)
		}
		if a.j, err = openJournal(p); err != nil {
			return err
		}
		a.id, a.state, a.report.Resumed = r.ID, replay(recs), true
		a.mode = a.state.mode
		return a.recover()
	}
	a.id = newRunID()
	p, _ := journalPath(a.opt.RunsDir, a.id)
	if a.j, err = createJournal(p); err != nil {
		return err
	}
	start := Record{Op: opStart, Run: a.id, ManifestSHA: manifestSHA, Source: a.roots.Source, Dest: a.roots.Dest}
	if err := a.j.write(start); err != nil {
		return err
	}
	start.Time = time.Now().UTC()
	a.state = &runState{start: start, rows: make(map[int]*rowState), mode: modeRename}
	return nil
}

// inDest reports whether a journal path is a file Valkyrie may touch.
func (a *applier) inDest(p string) bool {
	return p != "" && filepath.Clean(p) == p && pathsafe.Within(a.roots.Dest, p)
}

// recover settles files left half-done by an interrupted run.
func (a *applier) recover() error {
	for n, st := range a.state.rows {
		if n < 1 || n > len(a.rows) {
			continue
		}
		e := a.rows[n-1]
		if st.temp != "" {
			if !a.inDest(st.temp) || !strings.HasPrefix(filepath.Base(st.temp), tempPrefix) {
				return fmt.Errorf("journal row %d names an unexpected temp file %s", n, st.temp)
			}
			if _, err := os.Lstat(st.temp); err == nil {
				// The rename never happened. The temp file is ours: remove it.
				if err := os.Remove(st.temp); err != nil {
					return err
				}
				if err := a.j.write(Record{Op: opCleared, Row: n, Path: st.temp}); err != nil {
					return err
				}
			} else if a.inDest(st.target) && fileMatches(a.ctx, st.target, e.Size, e.Hash) {
				// The temp file is gone and the target holds the verified
				// content: the rename happened, but "done" was not recorded.
				if err := a.done(n, st.target, e); err != nil {
					return err
				}
				continue
			} else if err := a.j.write(Record{Op: opCleared, Row: n, Path: st.temp}); err != nil {
				return err
			}
			st.temp = ""
		}
		if st.create != "" {
			if !a.inDest(st.create) {
				return fmt.Errorf("journal row %d names an unexpected file %s", n, st.create)
			}
			switch {
			case st.created && fileMatches(a.ctx, st.create, e.Size, e.Hash):
				if err := a.done(n, st.create, e); err != nil {
					return err
				}
				continue
			case st.created:
				// We created it; it is incomplete. Remove it.
				if err := os.Remove(st.create); err != nil && !errors.Is(err, fs.ErrNotExist) {
					return err
				}
			default:
				// The create may or may not have happened before the stop.
				// The file at this name may not be ours, so it is left alone.
				if _, err := os.Lstat(st.create); err == nil {
					a.report.Warnings = append(a.report.Warnings, fmt.Sprintf(
						"left %s untouched: Valkyrie stopped while creating it, so it may be an empty or partial copy; check it and delete it if so", st.create))
				}
			}
			if err := a.j.write(Record{Op: opCleared, Row: n, Path: st.create}); err != nil {
				return err
			}
			st.create, st.created = "", false
		}
	}
	return nil
}

func (a *applier) done(n int, final string, e plan.Entry) error {
	if err := a.j.write(Record{Op: opDone, Row: n, Path: final, Hash: e.Hash, Size: e.Size}); err != nil {
		return err
	}
	st := a.state.row(n)
	st.done = &Record{Op: opDone, Row: n, Path: final, Hash: e.Hash, Size: e.Size}
	st.temp, st.create, st.created = "", "", false
	// The copy is in place and verified: only now does it enter the history.
	if err := a.hook("before-history", n); err != nil {
		return err
	}
	if a.opt.History != nil {
		f := muninn.CopiedFile{Source: e.Source, Dest: final, Hash: e.Hash, Size: e.Size, State: muninn.FilePresent}
		if err := a.opt.History.FileCopied(a.runRecord(muninn.RunRunning), f); err != nil && !a.historyWarned {
			a.historyWarned = true
			a.report.Warnings = append(a.report.Warnings, "could not update Muninn's history ("+err.Error()+"); it will be repaired at the end of the run")
		}
	}
	return nil
}

func fileMatches(ctx context.Context, p string, size int64, hash string) bool {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() || info.Size() != size {
		return false
	}
	h, err := hashFile(ctx, p)
	return err == nil && h == hash
}

func hashFile(ctx context.Context, p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, ctxReader{ctx, f}); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// hashFileWith is hashFile reading in chunks of size chunk, calling read
// with the bytes hashed so far after each one.
func hashFileWith(ctx context.Context, p string, chunk int, read func(int64)) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyBuffer(h, &countReader{r: ctxReader{ctx, f}, read: read}, make([]byte, chunk)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type countReader struct {
	r    io.Reader
	n    int64
	read func(int64)
}

func (c *countReader) Read(p []byte) (int, error) {
	k, err := c.r.Read(p)
	if k > 0 {
		c.n += int64(k)
		c.read(c.n)
	}
	return k, err
}

type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

func (a *applier) run() error {
	// Work out what is left, then check space before copying anything.
	var todo []int
	var need int64
	for i := range a.rows {
		e := &a.rows[i]
		if e.Action != plan.ActionCopy {
			e.Status = plan.StatusSkipped
			a.report.Skipped++
			continue
		}
		if st := a.state.rows[i+1]; st != nil && st.done != nil {
			info, err := os.Lstat(st.done.Path)
			if err == nil && info.Mode().IsRegular() && info.Size() == e.Size {
				e.Destination, e.Status = st.done.Path, plan.StatusDone
				a.report.AlreadyDone++
				continue
			}
		}
		todo = append(todo, i)
		need += e.Size
	}
	vol, err := a.st.Volume(a.roots.Dest)
	if err != nil {
		return fmt.Errorf("checking the destination drive: %w", err)
	}
	margin := max(need/100, 16<<20)
	if len(todo) > 0 && vol.Free < uint64(need+margin) {
		return fmt.Errorf("%w: the copy needs %d bytes plus a %d byte margin, and %d are free", ErrNoSpace, need, margin, vol.Free)
	}
	if vol.IsFAT() {
		kept := todo[:0]
		big := 0
		for _, i := range todo {
			if a.rows[i].Size > storage.FATMaxFile {
				big++
				a.fail(i, "too large for FAT32, which cannot hold files of 4 GiB or more; use an exFAT or NTFS drive")
				continue
			}
			kept = append(kept, i)
		}
		todo = kept
		if big > 0 {
			a.report.Warnings = append(a.report.Warnings, fmt.Sprintf("%d files are 4 GiB or larger and cannot be stored on this FAT32 drive; they were not copied", big))
		}
	}
	if len(todo) > 0 {
		if err := a.ensureRoot(); err != nil {
			return err
		}
	}
	for _, i := range todo {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		a.tell(i+1, PhaseStart, 0)
		if err := a.copyRow(i); err != nil {
			return err
		}
	}
	return nil
}

// ensureRoot creates the destination folder and any missing parents,
// journaling each so undo can remove them again if they end up empty.
func (a *applier) ensureRoot() error {
	var missing []string
	for d := a.roots.Dest; ; {
		info, err := os.Lstat(d)
		if err == nil {
			if !info.IsDir() {
				return fmt.Errorf("%s is not a folder", d)
			}
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		missing = append(missing, d)
		parent := filepath.Dir(d)
		if parent == d {
			return fmt.Errorf("destination %s has no existing parent", a.roots.Dest)
		}
		d = parent
	}
	for k := len(missing) - 1; k >= 0; k-- {
		if err := a.j.write(Record{Op: opMkdir, Path: missing[k]}); err != nil {
			return err
		}
		if err := os.Mkdir(missing[k], 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	return nil
}

func (a *applier) fail(i int, reason string) {
	e := &a.rows[i]
	e.Status, e.Reason = plan.StatusFailed, reason
	a.report.Failed++
	_ = a.j.write(Record{Op: opFail, Row: i + 1, Reason: reason})
}

// rowError is a problem with one file; the run carries on.
type rowError struct{ reason string }

func (r rowError) Error() string { return r.reason }

func rowErr(format string, args ...any) error { return rowError{fmt.Sprintf(format, args...)} }

// lost checks whether a failure was caused by a drive going away.
func (a *applier) lost() bool {
	if _, err := os.Stat(a.roots.Source); err != nil {
		return true
	}
	_, err := os.Stat(a.roots.Dest)
	return err != nil
}

// copyRow copies one file. It returns an error only when the run must stop.
// tell reports progress on manifest row n (1-based).
func (a *applier) tell(n int, phase string, b int64) {
	if a.opt.Progress == nil {
		return
	}
	e := &a.rows[n-1]
	a.opt.Progress(Progress{Row: n, Total: len(a.rows), Path: e.Source, Phase: phase, Bytes: b, Size: e.Size})
}

func (a *applier) copyRow(i int) error {
	err := a.copyOne(i)
	var re rowError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &re):
		a.fail(i, re.reason)
		return nil
	case errors.As(err, new(crash)):
		return err
	case a.ctx.Err() != nil:
		return a.ctx.Err()
	case a.lost():
		return fmt.Errorf("%w; reconnect it and run apply again with the same manifest to resume", ErrDriveLost)
	default:
		a.fail(i, err.Error())
		return nil
	}
}

func (a *applier) copyOne(i int) error {
	e := &a.rows[i]
	n := i + 1
	src, info, err := a.openSource(e)
	if err != nil {
		return err
	}
	defer src.Close()

	dir := filepath.Dir(e.Destination)
	if err := a.ensureDir(dir); err != nil {
		return err
	}
	final, err := a.freeName(e.Destination)
	if err != nil {
		return err
	}
	if a.mode == modeExclusive {
		return a.copyExclusive(n, e, src, info, final)
	}

	if err := a.hook("before-intent", n); err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf("%s%s-%d-%s", tempPrefix, a.id, n, randHex()))
	if err := a.j.write(Record{Op: opTemp, Row: n, Path: tmp, Target: final, Hash: e.Hash, Size: e.Size}); err != nil {
		return err
	}
	clear := func() {
		if os.Remove(tmp) == nil || !exists(tmp) {
			_ = a.j.write(Record{Op: opCleared, Row: n, Path: tmp})
		}
	}
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		_ = a.j.write(Record{Op: opCleared, Row: n, Path: tmp})
		return err
	}
	if err := a.copyData(n, e, src, f); err != nil {
		f.Close()
		if !errors.As(err, new(crash)) && !a.lost() {
			clear()
		}
		return err
	}
	if err := a.verify(n, tmp, e, info); err != nil {
		clear()
		return err
	}
	if err := a.hook("before-rename", n); err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		err := a.st.RenameNoReplace(tmp, final)
		if err == nil {
			break
		}
		switch {
		case errors.Is(err, storage.ErrExist) && attempt < 100:
			// Someone created this name since we checked. Take the next one.
			a.claim(final)
			if final, err = a.freeName(final); err != nil {
				clear()
				return err
			}
			if err := a.j.write(Record{Op: opRetarget, Row: n, Target: final}); err != nil {
				return err
			}
		case errors.Is(err, storage.ErrUnsupported):
			clear()
			if err := a.j.write(Record{Op: opMode, Mode: modeExclusive}); err != nil {
				return err
			}
			a.mode = modeExclusive
			a.report.Warnings = append(a.report.Warnings, "this drive cannot rename without replacing, so files are created directly under their final names; the journal tracks any partial file")
			if _, err := src.Seek(0, io.SeekStart); err != nil {
				return err
			}
			return a.copyExclusive(n, e, src, info, final)
		default:
			if !a.lost() {
				clear()
			}
			return err
		}
	}
	a.claim(final)
	if err := a.st.SyncDir(dir); err != nil {
		return err
	}
	if err := a.hook("before-done", n); err != nil {
		return err
	}
	if err := a.done(n, final, *e); err != nil {
		return err
	}
	e.Destination, e.Status = final, plan.StatusDone
	a.report.Copied++
	return nil
}

func (a *applier) copyExclusive(n int, e *plan.Entry, src *os.File, info fs.FileInfo, final string) error {
	var f *os.File
	for attempt := 0; ; attempt++ {
		if err := a.hook("before-intent", n); err != nil {
			return err
		}
		if err := a.j.write(Record{Op: opCreate, Row: n, Path: final, Hash: e.Hash, Size: e.Size}); err != nil {
			return err
		}
		var err error
		f, err = os.OpenFile(final, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err == nil {
			break
		}
		_ = a.j.write(Record{Op: opCleared, Row: n, Path: final})
		if !errors.Is(err, fs.ErrExist) || attempt >= 100 {
			return err
		}
		a.claim(final)
		if final, err = a.freeName(final); err != nil {
			return err
		}
	}
	a.claim(final)
	if err := a.hook("before-created", n); err != nil {
		f.Close()
		return err
	}
	if err := a.j.write(Record{Op: opCreated, Row: n, Path: final}); err != nil {
		f.Close()
		return err
	}
	clear := func() {
		if os.Remove(final) == nil {
			_ = a.j.write(Record{Op: opCleared, Row: n, Path: final})
		}
	}
	if err := a.copyData(n, e, src, f); err != nil {
		f.Close()
		if !errors.As(err, new(crash)) && !a.lost() {
			clear()
		}
		return err
	}
	if err := a.verify(n, final, e, info); err != nil {
		clear()
		return err
	}
	if err := a.st.SyncDir(filepath.Dir(final)); err != nil {
		return err
	}
	if err := a.hook("before-done", n); err != nil {
		return err
	}
	if err := a.done(n, final, *e); err != nil {
		return err
	}
	e.Destination, e.Status = final, plan.StatusDone
	a.report.Copied++
	return nil
}

// openSource opens a source file after checking it is the same regular file
// the scan saw: no symlinks on the way, same size. The content is checked
// against the hash while copying.
func (a *applier) openSource(e *plan.Entry) (*os.File, fs.FileInfo, error) {
	if _, err := os.Stat(a.roots.Source); err != nil {
		return nil, nil, fmt.Errorf("%w; reconnect it and run apply again with the same manifest to resume", ErrDriveLost)
	}
	if err := plainDirs(a.roots.Source, filepath.Dir(e.Source)); err != nil {
		return nil, nil, rowErr("source changed since the scan: %v", err)
	}
	info, err := os.Lstat(e.Source)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, rowErr("source changed since the scan: the file is gone")
	case err != nil:
		return nil, nil, rowErr("cannot read the source: %v", err)
	case !info.Mode().IsRegular():
		return nil, nil, rowErr("source changed since the scan: it is no longer a regular file")
	case info.Size() != e.Size:
		return nil, nil, rowErr("source changed since the scan: size was %d bytes, now %d", e.Size, info.Size())
	}
	f, err := os.Open(e.Source)
	if err != nil {
		return nil, nil, rowErr("cannot read the source: %v", err)
	}
	if fi, err := f.Stat(); err != nil || !os.SameFile(fi, info) {
		f.Close()
		return nil, nil, rowErr("source changed while opening it")
	}
	return f, info, nil
}

// plainDirs checks that every folder from root down to dir is a real folder,
// not a symlink or junction.
func plainDirs(root, dir string) error {
	if dir != root && !pathsafe.Within(root, dir) {
		return fmt.Errorf("%s is outside %s", dir, root)
	}
	for d := dir; ; d = filepath.Dir(d) {
		info, err := os.Lstat(d)
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("%s is not a plain folder", d)
		}
		if d == root {
			return nil
		}
	}
}

// copyData copies src into dst, hashing what it reads. It fails if the
// content no longer matches the manifest.
func (a *applier) copyData(n int, e *plan.Entry, src *os.File, dst *os.File) error {
	h := sha256.New()
	buf := make([]byte, a.chunk)
	var total int64
	first := true
	for {
		if err := a.ctx.Err(); err != nil {
			return err
		}
		k, rerr := src.Read(buf)
		if k > 0 {
			h.Write(buf[:k])
			if _, err := dst.Write(buf[:k]); err != nil {
				return err
			}
			total += int64(k)
			a.tell(n, PhaseCopy, total)
			if first {
				first = false
				if err := a.hook("during-copy", n); err != nil {
					return err
				}
			}
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := dst.Sync(); err != nil {
		return err
	}
	if err := dst.Close(); err != nil {
		return err
	}
	if total != e.Size || hex.EncodeToString(h.Sum(nil)) != e.Hash {
		return rowErr("source changed since the scan: its content no longer matches the manifest's hash")
	}
	return nil
}

// verify re-reads the written file, checks its hash, then copies the
// source's modification time onto it.
func (a *applier) verify(n int, p string, e *plan.Entry, info fs.FileInfo) error {
	a.tell(n, PhaseVerify, 0)
	h, err := hashFileWith(a.ctx, p, a.chunk, func(b int64) { a.tell(n, PhaseVerify, b) })
	if err != nil {
		return err
	}
	if h != e.Hash {
		return rowErr("the copy did not verify: its SHA-256 differs from the source")
	}
	mt := info.ModTime()
	return os.Chtimes(p, mt, mt)
}

// ensureDir creates missing folders inside the destination, journaling
// each one first, and checks none of them is a symlink.
func (a *applier) ensureDir(dir string) error {
	var missing []string
	for d := dir; ; {
		info, err := os.Lstat(d)
		if err == nil {
			if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
				return rowErr("destination folder %s is not a plain folder", d)
			}
			break
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		if d == a.roots.Dest || !pathsafe.Within(a.roots.Dest, d) {
			return fmt.Errorf("destination %s is missing", a.roots.Dest)
		}
		missing = append(missing, d)
		parent := filepath.Dir(d)
		if parent == d {
			break
		}
		d = parent
	}
	for k := len(missing) - 1; k >= 0; k-- {
		m := missing[k]
		if err := a.j.write(Record{Op: opMkdir, Path: m}); err != nil {
			return err
		}
		if err := os.Mkdir(m, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
	}
	if err := plainDirs(a.roots.Dest, dir); err != nil {
		return rowErr("destination folder changed: %v", err)
	}
	return nil
}

// names returns the name keys in a folder, read once and kept up to date.
func (a *applier) names(dir string) map[string]bool {
	if m, ok := a.listing[dir]; ok {
		return m
	}
	m := make(map[string]bool)
	if entries, err := os.ReadDir(dir); err == nil {
		for _, e := range entries {
			m[pathsafe.NameKey(e.Name())] = true
		}
	}
	a.listing[dir] = m
	return m
}

func (a *applier) claim(p string) {
	a.names(filepath.Dir(p))[pathsafe.NameKey(filepath.Base(p))] = true
}

// freeName returns p, or the first "name (n).ext" variant of it whose name
// is not taken, comparing names case-insensitively.
func (a *applier) freeName(p string) (string, error) {
	dir, base := filepath.Split(p)
	dir = filepath.Clean(dir)
	stem, ext := splitName(base)
	root, start := stripVariant(stem)
	names := a.names(dir)
	free := func(name string) bool {
		if names[pathsafe.NameKey(name)] {
			return false
		}
		_, err := os.Lstat(filepath.Join(dir, name))
		return errors.Is(err, fs.ErrNotExist)
	}
	if free(base) {
		return p, nil
	}
	for k := max(start+1, 2); k < start+10000; k++ {
		if name := fmt.Sprintf("%s (%d)%s", root, k, ext); free(name) {
			return filepath.Join(dir, name), nil
		}
	}
	return "", rowErr("no free name for %s", p)
}

func splitName(name string) (string, string) {
	i := strings.LastIndexByte(name, '.')
	if i <= 0 {
		return name, ""
	}
	return name[:i], name[i:]
}

// stripVariant turns "clip (3)" into ("clip", 3) and "clip" into ("clip", 1).
func stripVariant(stem string) (string, int) {
	if !strings.HasSuffix(stem, ")") {
		return stem, 1
	}
	open := strings.LastIndex(stem, " (")
	if open <= 0 {
		return stem, 1
	}
	n := 0
	for _, c := range stem[open+2 : len(stem)-1] {
		if c < '0' || c > '9' || n > 1e6 {
			return stem, 1
		}
		n = n*10 + int(c-'0')
	}
	if n < 2 {
		return stem, 1
	}
	return stem[:open], n
}

func randHex() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func exists(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

// writeResult writes the manifest with outcomes next to the journal.
func writeResult(runsDir, id string, rows []plan.Entry) (string, error) {
	for k := 1; k < 1000; k++ {
		name := id + ".result.csv"
		if k > 1 {
			name = fmt.Sprintf("%s.result-%d.csv", id, k)
		}
		p := filepath.Join(runsDir, name)
		err := plan.WriteFile(p, rows)
		if err == nil {
			return p, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", errors.New("could not name the result file")
}
