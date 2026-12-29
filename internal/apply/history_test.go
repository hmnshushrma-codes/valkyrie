package apply

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/hmnshushrma-codes/valkyrie/internal/muninn"
	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
	"github.com/hmnshushrma-codes/valkyrie/internal/scan"
)

// withMuninn opens a Muninn database in a temporary VALKYRIE_HOME.
func withMuninn(t *testing.T) *muninn.DB {
	t.Helper()
	h := t.TempDir()
	t.Setenv("VALKYRIE_HOME", h)
	db, err := muninn.Open(filepath.Join(h, muninn.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func (e *env) applyWith(db *muninn.DB, hook func(string, int) error) (*Report, error) {
	o := e.opts(hook)
	o.History = db
	return Apply(context.Background(), o)
}

// history returns the run's history as dest -> state, and checks there is
// at most one row per destination.
func history(t *testing.T, db *muninn.DB, run string) map[string]string {
	t.Helper()
	files, err := db.RunFiles(run)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		if _, dup := out[f.Dest]; dup {
			t.Fatalf("duplicate history row for %s", f.Dest)
		}
		out[f.Dest] = f.State
	}
	return out
}

func runStatus(t *testing.T, db *muninn.DB, id string) muninn.RunRecord {
	t.Helper()
	runs, err := db.Runs(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range runs {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("run %s not in history", id)
	return muninn.RunRecord{}
}

// journalDone returns the destinations the journal says are done.
func journalDone(t *testing.T, e *env, id string) []string {
	t.Helper()
	p, _ := journalPath(e.runs, id)
	recs, err := loadJournal(p)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, st := range replay(recs).rows {
		if st.done != nil {
			out = append(out, st.done.Path)
		}
	}
	sort.Strings(out)
	return out
}

func presentKeys(h map[string]string) []string {
	var out []string
	for d, s := range h {
		if s == muninn.FilePresent {
			out = append(out, d)
		}
	}
	sort.Strings(out)
	return out
}

func TestHistoryRecordsVerifiedCopies(t *testing.T) {
	db := withMuninn(t)
	e := newEnv(t)
	// One source changes after the scan: it fails and must not enter history.
	write(t, filepath.Join(e.src, "notes.txt"), []byte("remember the MILK"))
	rep, err := e.applyWith(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := history(t, db, rep.RunID)
	if len(h) != rep.Copied || rep.Failed != 1 {
		t.Fatalf("history has %d rows for %d copies (%d failed)", len(h), rep.Copied, rep.Failed)
	}
	for _, r := range rep.Rows {
		_, inHistory := h[r.Destination]
		if r.Status == plan.StatusDone != inHistory {
			t.Errorf("%s: status %s, in history %v", r.Source, r.Status, inHistory)
		}
		if r.Status == plan.StatusDone {
			if got := db.CopiedTo(r.Hash); len(got) != 1 || got[0] != r.Destination {
				t.Errorf("CopiedTo(%s) = %v", r.Source, got)
			}
		}
	}
	if s := runStatus(t, db, rep.RunID); s.Status != muninn.RunFinished || s.Copied != rep.Copied || s.Failed != 1 {
		t.Fatalf("run record %+v", s)
	}
}

// Stop at each step; the history must never claim more than the journal
// says is done, and after resume it must match the journal exactly.
func TestHistoryAcrossCrashResumeAndUndo(t *testing.T) {
	steps := []string{"before-intent", "during-copy", "before-rename", "before-done", "before-history"}
	for _, step := range steps {
		for _, after := range []string{"resume", "undo"} {
			t.Run(step+"/then-"+after, func(t *testing.T) {
				db := withMuninn(t)
				e := newEnv(t)
				target := e.copyRows()[2]
				_, err := e.applyWith(db, func(s string, n int) error {
					if s == step && n == target {
						return errBoom
					}
					return nil
				})
				if !errors.Is(err, errBoom) {
					t.Fatalf("got %v", err)
				}
				runs, _ := ListRuns(e.runs)
				id := runs[0].ID
				done := journalDone(t, e, id)
				got := presentKeys(history(t, db, id))
				// Verified-only: everything in history is done in the journal.
				for _, d := range got {
					if i := sort.SearchStrings(done, d); i == len(done) || done[i] != d {
						t.Fatalf("history lists %s, which the journal does not show as verified", d)
					}
				}
				if step == "before-history" && len(got) != len(done)-1 {
					t.Fatalf("expected the crash to lose exactly one history write: %d vs %d", len(got), len(done))
				}

				switch after {
				case "resume":
					rep, err := e.applyWith(db, nil)
					if err != nil {
						t.Fatal(err)
					}
					e.assertComplete(rep)
					got := presentKeys(history(t, db, id))
					if want := journalDone(t, e, id); strings.Join(got, "\n") != strings.Join(want, "\n") {
						t.Fatalf("after resume, history %v != journal %v", got, want)
					}
					if len(got) != len(e.copyRows()) {
						t.Fatalf("history has %d of %d files", len(got), len(e.copyRows()))
					}
					if s := runStatus(t, db, id); s.Status != muninn.RunFinished || s.Copied != len(got) {
						t.Fatalf("run %+v", s)
					}
					if _, err := Undo(context.Background(), e.runs, id, db); err != nil {
						t.Fatal(err)
					}
				case "undo":
					if _, err := Undo(context.Background(), e.runs, id, db); err != nil {
						t.Fatal(err)
					}
				}
				h := history(t, db, id)
				for d, s := range h {
					if s != muninn.FileRemoved {
						t.Errorf("after undo %s is %s", d, s)
					}
				}
				if s := runStatus(t, db, id); s.Status != muninn.RunUndone {
					t.Fatalf("run status %s", s.Status)
				}
			})
		}
	}
}

func TestHistoryAfterUndoKeepsChanged(t *testing.T) {
	db := withMuninn(t)
	e := newEnv(t)
	rep, err := e.applyWith(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	var edited, editedHash string
	for _, r := range rep.Rows {
		if strings.HasSuffix(r.Source, "a.jpg") {
			edited, editedHash = r.Destination, r.Hash
		}
	}
	if err := os.WriteFile(edited, []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Undo(context.Background(), e.runs, rep.RunID, db); err != nil {
		t.Fatal(err)
	}
	for d, s := range history(t, db, rep.RunID) {
		want := muninn.FileRemoved
		if d == edited {
			want = muninn.FileChanged
		}
		if s != want {
			t.Errorf("%s: %s, want %s", d, s, want)
		}
	}
	if len(db.CopiedTo(editedHash)) != 0 {
		t.Fatal("an edited file is still offered as a copy")
	}
	// Undoing again changes nothing.
	if _, err := Undo(context.Background(), e.runs, rep.RunID, db); err != nil {
		t.Fatal(err)
	}
	if history(t, db, rep.RunID)[edited] != muninn.FileChanged {
		t.Fatal("second undo changed the history")
	}
}

// A later scan into the same destination uses the history to skip files
// already copied, even when the new pattern would put them elsewhere; after
// undo it no longer does.
func TestRescanUsesHistory(t *testing.T) {
	db := withMuninn(t)
	e := newEnv(t)
	rep, err := e.applyWith(db, nil)
	if err != nil {
		t.Fatal(err)
	}
	rescan := func() *scan.Result {
		cfg := rules.Default()
		cfg.Pattern = rules.PatternCategory
		res, err := scan.Run(context.Background(), scan.Options{Source: e.src, Dest: e.dst, Config: cfg, History: db})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	res := rescan()
	if res.CopyCount != 0 {
		for _, it := range res.Items {
			if it.Action == plan.ActionCopy {
				t.Errorf("would copy again: %s (%s)", it.Source, it.Reason)
			}
		}
	}
	found := false
	for _, it := range res.Items {
		if strings.Contains(it.Reason, "(Muninn history)") {
			found = true
		}
	}
	if !found {
		t.Fatal("no file was skipped because of the history")
	}
	if _, err := Undo(context.Background(), e.runs, rep.RunID, db); err != nil {
		t.Fatal(err)
	}
	if res := rescan(); res.CopyCount != len(e.copyRows()) {
		t.Fatalf("after undo, %d of %d files would be copied", res.CopyCount, len(e.copyRows()))
	}
}

type brokenHistory struct{ *muninn.DB }

func (brokenHistory) FileCopied(muninn.RunRecord, muninn.CopiedFile) error {
	return errors.New("disk full")
}

func TestHistoryWriteFailureIsRepaired(t *testing.T) {
	db := withMuninn(t)
	e := newEnv(t)
	o := e.opts(nil)
	o.History = brokenHistory{db}
	rep, err := Apply(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) == 0 || !strings.Contains(rep.Warnings[0], "repaired") {
		t.Fatalf("warnings %v", rep.Warnings)
	}
	if got := presentKeys(history(t, db, rep.RunID)); len(got) != rep.Copied {
		t.Fatalf("history %d of %d after repair", len(got), rep.Copied)
	}
}
