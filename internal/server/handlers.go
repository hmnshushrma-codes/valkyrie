package server

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/apply"
	"github.com/hmnshushrma-codes/valkyrie/internal/drives"
	"github.com/hmnshushrma-codes/valkyrie/internal/health"
	"github.com/hmnshushrma-codes/valkyrie/internal/muninn"
	"github.com/hmnshushrma-codes/valkyrie/internal/pathsafe"
	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
	"github.com/hmnshushrma-codes/valkyrie/internal/scan"
)

// toAPIError maps internal errors to the API's error codes.
func toAPIError(err error) *apiError {
	var ae *apiError
	switch {
	case errors.As(err, &ae):
		return ae
	case errors.Is(err, apply.ErrBusy):
		return errf(http.StatusConflict, "conflict_job_running", "%v", err)
	case errors.Is(err, apply.ErrAlreadyApplied):
		return errf(http.StatusConflict, "plan_already_applied", "%v", err)
	case errors.Is(err, apply.ErrNoSpace):
		return errf(http.StatusConflict, "no_space", "%v", err)
	case errors.Is(err, apply.ErrDriveLost):
		return errf(http.StatusConflict, "drive_lost", "%v", err)
	case errors.Is(err, pathsafe.ErrOverlap):
		return errf(http.StatusBadRequest, "invalid_path", "%v", err)
	case errors.Is(err, muninn.ErrCorrupt), errors.Is(err, muninn.ErrTooNew), errors.Is(err, muninn.ErrNotOurs):
		return errf(http.StatusServiceUnavailable, "memory_damaged", "%v", err)
	}
	return errf(http.StatusInternalServerError, "internal", "%v", err)
}

func fail(w http.ResponseWriter, err error) { writeError(w, toAPIError(err)) }

// ---- health, drives, folders

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	addr := s.ln.Addr().(*net.TCPAddr)
	checks := health.Run(health.Inputs{
		Home: s.cfg.Home, DBError: s.memErr, ListenAddr: addr.String(),
		LocalOnly: addr.IP.IsLoopback(), DrivesRoot: s.cfg.DrivesRoot,
	})
	ok := true
	for _, c := range checks {
		ok = ok && c.OK
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": ok, "checks": checks})
}

func (s *Server) handleDrives(w http.ResponseWriter, r *http.Request) {
	ds, err := drives.List(s.cfg.DrivesRoot)
	if err != nil {
		fail(w, err)
		return
	}
	if ds == nil {
		ds = []drives.Drive{}
	}
	writeJSON(w, http.StatusOK, ds)
}

type folderEntry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Symlink bool   `json:"symlink"`
}

const maxFolderEntries = 5000

// cleanAbs accepts only absolute, already-clean paths with no NUL bytes.
func cleanAbs(p string) error {
	switch {
	case p == "":
		return errf(http.StatusBadRequest, "invalid_path", "a path is required")
	case len(p) > 4096:
		return errf(http.StatusBadRequest, "invalid_path", "the path is too long")
	case strings.ContainsRune(p, 0):
		return errf(http.StatusBadRequest, "invalid_path", "the path contains a NUL byte")
	case !filepath.IsAbs(p):
		return errf(http.StatusBadRequest, "invalid_path", "the path must be absolute").with("path", p)
	case filepath.Clean(p) != p:
		return errf(http.StatusBadRequest, "invalid_path", "the path must be clean, without . or .. parts").with("path", p)
	}
	return nil
}

// handleFolders lists sub-folders only. Files are never listed and never read.
func (s *Server) handleFolders(w http.ResponseWriter, r *http.Request) {
	p := r.URL.Query().Get("path")
	if err := cleanAbs(p); err != nil {
		fail(w, err)
		return
	}
	info, err := os.Lstat(p)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		fail(w, errf(http.StatusNotFound, "not_found", "that folder does not exist").with("path", p))
		return
	case err != nil:
		fail(w, errf(http.StatusBadRequest, "invalid_path", "cannot open that folder: %v", errors.Unwrap(err)).with("path", p))
		return
	case info.Mode()&fs.ModeSymlink != 0:
		fail(w, errf(http.StatusBadRequest, "invalid_path", "that is a symbolic link; Valkyrie does not follow links").with("path", p))
		return
	case !info.IsDir():
		fail(w, errf(http.StatusBadRequest, "invalid_path", "that is not a folder").with("path", p))
		return
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		fail(w, errf(http.StatusBadRequest, "invalid_path", "cannot list that folder: %v", errors.Unwrap(err)).with("path", p))
		return
	}
	out := []folderEntry{}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "$") {
			continue
		}
		full := filepath.Join(p, name)
		switch {
		case e.IsDir():
			out = append(out, folderEntry{Name: name, Path: full})
		case e.Type()&fs.ModeSymlink != 0:
			if fi, err := os.Stat(full); err == nil && fi.IsDir() {
				out = append(out, folderEntry{Name: name, Path: full, Symlink: true})
			}
		}
		if len(out) >= maxFolderEntries {
			break
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	var parent *string
	if d := filepath.Dir(p); d != p {
		parent = &d
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": p, "parent": parent, "entries": out})
}

// ---- apply progress

// applyTracker turns apply's per-file reports into the job's progress: files
// done, bytes copied including the file in hand, speed and time left.
type applyTracker struct {
	mu        sync.Mutex
	sizes     map[int]int64 // manifest row -> size, for rows to copy
	files     int
	total     int64
	done      int
	doneBytes int64
	lastRow   int
	meter     speedMeter
}

func newApplyTracker(sizes map[int]int64) *applyTracker {
	t := &applyTracker{sizes: sizes, files: len(sizes)}
	for _, n := range sizes {
		t.total += n
	}
	return t
}

func (t *applyTracker) update(now time.Time, pr apply.Progress) progress {
	t.mu.Lock()
	defer t.mu.Unlock()
	if pr.Row != t.lastRow {
		if t.lastRow != 0 {
			t.done++
			t.doneBytes += t.sizes[t.lastRow]
		}
		t.lastRow = pr.Row
	}
	b := t.doneBytes
	switch pr.Phase {
	case apply.PhaseCopy:
		b += pr.Bytes
	case apply.PhaseVerify:
		b += pr.Size
	}
	bps := t.meter.add(now, b)
	var eta int64
	if bps > 0 && t.total > b {
		eta = (t.total - b + bps - 1) / bps
	}
	return progress{
		Done: t.done, Total: t.files, BytesDone: b, BytesTotal: t.total, Current: pr.Path,
		Phase: pr.Phase, FileBytes: pr.Bytes, FileSize: pr.Size, BytesPerSec: bps, ETASeconds: eta,
	}
}

// ---- file types

type fileTypeGroup struct {
	Category   string   `json:"category"`
	Extensions []string `json:"extensions"`
}

// handleFileTypes lists the built-in categories and their extensions, for
// the in-app help.
func (s *Server) handleFileTypes(w http.ResponseWriter, r *http.Request) {
	by := map[string][]string{}
	for _, e := range rules.BuiltinExtensions() {
		c := rules.CategoryForExt(e)
		by[c] = append(by[c], e)
	}
	out := []fileTypeGroup{}
	for _, c := range rules.Categories {
		exts := by[c]
		sort.Strings(exts)
		if exts == nil {
			exts = []string{}
		}
		out = append(out, fileTypeGroup{Category: c, Extensions: exts})
	}
	writeJSON(w, http.StatusOK, out)
}

// ---- rules

type userRuleJSON struct {
	Ext      []string `json:"ext,omitempty"`
	Glob     string   `json:"glob,omitempty"`
	Category string   `json:"category"`
}

type rulesJSON struct {
	Pattern    string         `json:"pattern"`
	LRF        string         `json:"lrf"`
	Duplicates string         `json:"duplicates"`
	Bundles    string         `json:"bundles"`
	VideoTime  string         `json:"video_time"`
	Rules      []userRuleJSON `json:"rules"`
}

func toJSONRules(c rules.Config) rulesJSON {
	out := rulesJSON{Pattern: c.Pattern, LRF: c.LRF, Duplicates: c.Duplicates, Bundles: c.Bundles, VideoTime: c.VideoTime, Rules: []userRuleJSON{}}
	for _, r := range c.Rules {
		out.Rules = append(out.Rules, userRuleJSON{Ext: r.Match.Ext, Glob: r.Match.Glob, Category: r.Category})
	}
	return out
}

func fromJSONRules(j rulesJSON) (rules.Config, error) {
	c := rules.Config{Pattern: j.Pattern, LRF: j.LRF, Duplicates: j.Duplicates, Bundles: j.Bundles, VideoTime: j.VideoTime}
	if len(j.Rules) > 500 {
		return c, errors.New("at most 500 rules")
	}
	for _, r := range j.Rules {
		c.Rules = append(c.Rules, rules.Rule{Match: rules.Match{Ext: append([]string(nil), r.Ext...), Glob: r.Glob}, Category: r.Category})
	}
	// Round-trip through YAML so normalisation and validation are exactly
	// the same as for a hand-written file.
	y, err := rules.Marshal(c)
	if err != nil {
		return c, err
	}
	return rules.Parse(y)
}

func (s *Server) rulesPath() string { return filepath.Join(s.cfg.Home, "rules.yaml") }

func (s *Server) handleGetRules(w http.ResponseWriter, r *http.Request) {
	cfg, found, err := rules.LoadOrDefault(s.rulesPath())
	if err != nil {
		fail(w, errf(http.StatusConflict, "invalid_rules", "%v", err).with("path", s.rulesPath()))
		return
	}
	src := "default"
	if found {
		src = "file"
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": toJSONRules(cfg), "source": src, "path": s.rulesPath()})
}

func (s *Server) handleValidateRules(w http.ResponseWriter, r *http.Request) {
	var j rulesJSON
	if err := decode(r, 256<<10, &j); err != nil {
		fail(w, err)
		return
	}
	errs := []string{}
	if _, err := fromJSONRules(j); err != nil {
		errs = strings.Split(err.Error(), "\n")
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": len(errs) == 0, "errors": errs})
}

func (s *Server) handlePutRules(w http.ResponseWriter, r *http.Request) {
	var j rulesJSON
	if err := decode(r, 256<<10, &j); err != nil {
		fail(w, err)
		return
	}
	cfg, err := fromJSONRules(j)
	if err != nil {
		fail(w, errf(http.StatusBadRequest, "invalid_rules", "%v", err).with("errors", strings.Split(err.Error(), "\n")))
		return
	}
	y, err := rules.Marshal(cfg)
	if err != nil {
		fail(w, err)
		return
	}
	if err := replaceKeepingBackup(s.rulesPath(), y); err != nil {
		fail(w, err)
		return
	}
	s.plans.markOutdated()
	writeJSON(w, http.StatusOK, map[string]any{"config": toJSONRules(cfg), "source": "file", "path": s.rulesPath()})
}

// replaceKeepingBackup writes Valkyrie's own config file atomically and keeps
// the previous version as .bak.
func replaceKeepingBackup(path string, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".rules-*.yaml")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	tmp.Close()
	if old, err := os.ReadFile(path); err == nil {
		if err := os.WriteFile(path+".bak", old, 0o600); err != nil {
			os.Remove(tmp.Name())
			return err
		}
	}
	return os.Rename(tmp.Name(), path)
}

// ---- scans and plans

type scanRequest struct {
	Source string `json:"source"`
	Dest   string `json:"dest"`
}

func (s *Server) handleScan(w http.ResponseWriter, r *http.Request) {
	var req scanRequest
	if err := decode(r, 16<<10, &req); err != nil {
		fail(w, err)
		return
	}
	for _, p := range []string{req.Source, req.Dest} {
		if err := cleanAbs(p); err != nil {
			fail(w, err)
			return
		}
	}
	s.startScan(w, req.Source, req.Dest, nil)
}

// startScan runs a scan job that stores a new plan. If prev is set, its
// exclusions are carried over to rows with the same source and content.
func (s *Server) startScan(w http.ResponseWriter, source, dest string, prev *storedPlan) {
	cfg, _, err := rules.LoadOrDefault(s.rulesPath())
	if err != nil {
		fail(w, errf(http.StatusConflict, "invalid_rules", "%v", err))
		return
	}
	mem, err := s.memory()
	if err != nil {
		fail(w, err)
		return
	}
	learned, err := mem.LearnedRules()
	if err != nil {
		fail(w, err)
		return
	}
	cfg.Rules = append(cfg.Rules, learned...)
	roots, err := pathsafe.CheckRoots(source, dest)
	if err != nil {
		fail(w, errf(http.StatusBadRequest, "invalid_path", "%v", err))
		return
	}
	j := newJob("scan")
	err = s.runJob(j, func(ctx context.Context, j *job) (*jobResult, error) {
		res, err := scan.Run(ctx, scan.Options{
			Source: roots.Source, Dest: roots.Dest, Config: cfg, History: mem,
			Progress: func(done, total int, bd, bt int64, cur string) {
				j.update(done == total, func(v *jobView) {
					v.Progress = progress{Done: done, Total: total, BytesDone: bd, BytesTotal: bt, Current: cur}
				})
			},
		})
		if err != nil {
			return nil, err
		}
		p := &storedPlan{ID: randomHex(8), Source: res.Roots.Source, Dest: res.Roots.Dest, CreatedAt: time.Now().UTC(), Items: res.Items}
		result := &jobResult{}
		if prev != nil {
			carryExclusions(prev, p, result)
		}
		if err := s.plans.add(p); err != nil {
			return nil, err
		}
		seen := map[string]string{}
		for _, it := range res.Items {
			if it.Action == plan.ActionCopy && it.Category != "" {
				seen[rules.Ext(filepath.Base(it.Source))] = it.Category
			}
		}
		_ = mem.NoteSeen(seen)
		j.update(true, func(v *jobView) { v.PlanID = p.ID })
		return result, nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	v, _, _ := j.snapshot()
	writeJSON(w, http.StatusAccepted, v)
}

// carryExclusions keeps the user's exclusions across a rescan, matching
// rows by source path and content hash. Exclusions that no longer match
// are reported.
func carryExclusions(prev, next *storedPlan, res *jobResult) {
	next.index()
	type key struct{ src, hash string }
	want := map[key]bool{}
	for i, it := range prev.Items {
		if prev.Excluded[i] {
			want[key{it.Source, it.Hash}] = true
		}
	}
	for i, it := range next.Items {
		k := key{it.Source, it.Hash}
		if want[k] && next.toggleable(i) {
			next.Excluded[i] = true
			res.CarriedExclusions++
			delete(want, k)
		}
	}
	for k := range want {
		res.DroppedExclusions = append(res.DroppedExclusions, k.src)
	}
	sort.Strings(res.DroppedExclusions)
}

func (s *Server) planFromPath(w http.ResponseWriter, r *http.Request) *storedPlan {
	p, err := s.plans.get(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return nil
	}
	return p
}

func (s *Server) handlePlan(w http.ResponseWriter, r *http.Request) {
	if p := s.planFromPath(w, r); p != nil {
		s.plans.mu.Lock()
		v := p.view()
		s.plans.mu.Unlock()
		writeJSON(w, http.StatusOK, v)
	}
}

func (s *Server) handleRows(w http.ResponseWriter, r *http.Request) {
	p := s.planFromPath(w, r)
	if p == nil {
		return
	}
	q := r.URL.Query()
	offset, limit := 0, 100
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			fail(w, errf(http.StatusBadRequest, "bad_request", "offset must be a whole number of 0 or more"))
			return
		}
		offset = n
	}
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			fail(w, errf(http.StatusBadRequest, "bad_request", "limit must be between 1 and 500"))
			return
		}
		limit = n
	}
	action := q.Get("action")
	switch action {
	case "", "copy", "skip", "excluded", "failed":
	default:
		fail(w, errf(http.StatusBadRequest, "bad_request", "unknown action filter %q", action))
		return
	}
	search := q.Get("q")
	if len(search) > 200 {
		fail(w, errf(http.StatusBadRequest, "bad_request", "search text is too long"))
		return
	}
	s.plans.mu.Lock()
	ids := p.filterRows(action, search)
	rows := []rowView{}
	for i := offset; i < len(ids) && i < offset+limit; i++ {
		rows = append(rows, p.row(ids[i]))
	}
	s.plans.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"rows": rows, "total": len(ids), "offset": offset, "limit": limit})
}

type rowsPatch struct {
	Include []int `json:"include"`
	Skip    []int `json:"skip"`
}

// handlePatchRows includes or excludes planned copies. Any member of a
// video group changes the whole group. Rows the scan skipped cannot be
// forced in.
func (s *Server) handlePatchRows(w http.ResponseWriter, r *http.Request) {
	p := s.planFromPath(w, r)
	if p == nil {
		return
	}
	var req rowsPatch
	if err := decode(r, 2<<20, &req); err != nil {
		fail(w, err)
		return
	}
	s.plans.mu.Lock()
	defer s.plans.mu.Unlock()
	if p.RunID != "" {
		fail(w, errf(http.StatusConflict, "plan_already_applied", "this plan was already applied in run %s", p.RunID))
		return
	}
	var bad, forced []int
	for _, ids := range [][]int{req.Include, req.Skip} {
		for _, id := range ids {
			switch {
			case id < 0 || id >= len(p.Items):
				bad = append(bad, id)
			case !p.toggleable(id):
				forced = append(forced, id)
			}
		}
	}
	if len(bad) > 0 {
		fail(w, errf(http.StatusBadRequest, "bad_request", "unknown row ids").with("ids", bad))
		return
	}
	if len(forced) > 0 {
		fail(w, errf(http.StatusBadRequest, "bad_request", "rows the scan skipped cannot be included; their reason says why").with("ids", forced))
		return
	}
	changed := map[int]bool{}
	var warnings []string
	set := func(ids []int, excluded bool) {
		for _, id := range ids {
			lead := p.leaderOf(id)
			group := append([]int{lead}, p.members[lead]...)
			dups := 0
			for _, m := range group {
				if p.toggleable(m) && p.Excluded[m] != excluded {
					p.Excluded[m] = excluded
					changed[m] = true
					dups += p.keptDups[m]
				}
			}
			if excluded && dups > 0 {
				warnings = append(warnings, fmt.Sprintf(
					"%d other copies of %s were skipped because this one was planned. If you exclude it, none of them will be copied.",
					dups, filepath.Base(p.Items[lead].Source)))
			}
		}
	}
	set(req.Include, false)
	set(req.Skip, true)
	if err := s.plans.save(p); err != nil {
		fail(w, err)
		return
	}
	ids := make([]int, 0, len(changed))
	for id := range changed {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	if warnings == nil {
		warnings = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": p.view(), "changed": ids, "warnings": warnings})
}

func (s *Server) handleManifest(w http.ResponseWriter, r *http.Request) {
	p := s.planFromPath(w, r)
	if p == nil {
		return
	}
	s.plans.mu.Lock()
	data := p.manifest()
	s.plans.mu.Unlock()
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="valkyrie-manifest-%s.csv"`, p.ID))
	w.Write(data)
}

func (s *Server) handleRescan(w http.ResponseWriter, r *http.Request) {
	p := s.planFromPath(w, r)
	if p == nil {
		return
	}
	s.startScan(w, p.Source, p.Dest, p)
}

// ---- apply, runs, resume, undo

type confirmation struct {
	Files int   `json:"files"`
	Bytes int64 `json:"bytes"`
}

type applyRequest struct {
	Confirm *confirmation `json:"confirm"`
}

func (s *Server) handleApply(w http.ResponseWriter, r *http.Request) {
	p := s.planFromPath(w, r)
	if p == nil {
		return
	}
	var req applyRequest
	if err := decode(r, 4<<10, &req); err != nil {
		fail(w, err)
		return
	}
	if req.Confirm == nil {
		fail(w, errf(http.StatusBadRequest, "bad_request", "confirm is required"))
		return
	}
	// A second click, or a reloaded page, gets the job already running.
	s.startMu.Lock()
	defer s.startMu.Unlock()
	if cur := s.jobs.running(); cur != nil {
		if v, _, _ := cur.snapshot(); v.Kind == "apply" && v.PlanID == p.ID {
			writeJSON(w, http.StatusAccepted, v)
			return
		}
	}
	s.plans.mu.Lock()
	view := p.view()
	data := p.manifest()
	applied := p.RunID
	s.plans.mu.Unlock()
	if applied != "" {
		fail(w, errf(http.StatusConflict, "plan_already_applied", "this plan was already applied in run %s", applied))
		return
	}
	if req.Confirm.Files != view.Counts.Copy || req.Confirm.Bytes != view.CopyBytes {
		fail(w, errf(http.StatusConflict, "stale_confirmation", "the plan changed since you confirmed it; check the numbers again").
			with("files", view.Counts.Copy).with("bytes", view.CopyBytes))
		return
	}
	if _, err := s.plans.saveApplied(p, data); err != nil {
		fail(w, err)
		return
	}
	s.startApply(w, p, data)
}

// startApply runs apply (or resumes it: apply finds the unfinished run of
// the same manifest by itself).
func (s *Server) startApply(w http.ResponseWriter, p *storedPlan, data []byte) {
	mem, err := s.memory()
	if err != nil {
		fail(w, err)
		return
	}
	sizes := map[int]int64{}
	if rows, err := plan.Read(strings.NewReader(string(data))); err == nil {
		for i, e := range rows {
			if e.Action == plan.ActionCopy {
				sizes[i+1] = e.Size
			}
		}
	}
	j := newJob("apply")
	j.view.PlanID = p.ID
	tracker := newApplyTracker(sizes)
	err = s.runJob(j, func(ctx context.Context, j *job) (*jobResult, error) {
		rep, err := apply.Apply(ctx, apply.Options{
			ManifestData: data, Source: p.Source, Dest: p.Dest, RunsDir: s.runsDir(), History: mem,
			Progress: func(pr apply.Progress) {
				pg := tracker.update(time.Now(), pr)
				j.update(false, func(v *jobView) { v.Progress = pg })
				if pr.Phase != apply.PhaseStart {
					return
				}
				if s.cfg.FileDelay > 0 {
					select {
					case <-time.After(s.cfg.FileDelay):
					case <-ctx.Done():
					}
				}
			},
		})
		if rep != nil {
			j.update(true, func(v *jobView) { v.RunID = rep.RunID })
			s.plans.mu.Lock()
			for i, row := range rep.Rows {
				if i < len(p.Items) && p.Items[i].Action == plan.ActionCopy {
					p.Items[i].Status = row.Status
					if row.Status == plan.StatusFailed {
						p.Items[i].Reason = row.Reason
					}
					if row.Destination != "" {
						p.Items[i].Destination = row.Destination
					}
				}
			}
			if err == nil {
				p.RunID = rep.RunID
			}
			_ = s.plans.save(p)
			s.plans.mu.Unlock()
		}
		if err != nil {
			return nil, err
		}
		j.update(true, func(v *jobView) {
			v.Progress.Done, v.Progress.BytesDone, v.Progress.Current = v.Progress.Total, v.Progress.BytesTotal, ""
			v.Progress.Phase, v.Progress.FileBytes, v.Progress.FileSize, v.Progress.ETASeconds = "", 0, 0, 0
		})
		return &jobResult{Copied: rep.Copied, AlreadyDone: rep.AlreadyDone, Failed: rep.Failed, Skipped: rep.Skipped, Warnings: rep.Warnings}, nil
	})
	if err != nil {
		fail(w, err)
		return
	}
	v, _, _ := j.snapshot()
	writeJSON(w, http.StatusAccepted, v)
}

type runView struct {
	ID        string `json:"id"`
	StartedAt string `json:"started_at"`
	Source    string `json:"source"`
	Dest      string `json:"dest"`
	Status    string `json:"status"`
	Copied    int    `json:"copied"`
	Failed    int    `json:"failed"`
	Skipped   int    `json:"skipped"`
	Resumable bool   `json:"resumable"`
}

func (s *Server) listRuns() ([]runView, error) {
	infos, err := apply.ListRuns(s.runsDir())
	if err != nil {
		return nil, err
	}
	stats := map[string]muninn.RunRecord{}
	if mem, err := s.memory(); err == nil {
		if rs, err := mem.Runs(context.Background()); err == nil {
			for _, r := range rs {
				stats[r.ID] = r
			}
		}
	}
	running := ""
	if cur := s.jobs.running(); cur != nil {
		v, _, _ := cur.snapshot()
		running = v.RunID
	}
	out := []runView{}
	for _, in := range infos {
		v := runView{ID: in.ID, StartedAt: in.Started.UTC().Format(time.RFC3339), Source: in.Source, Dest: in.Dest, Copied: in.Copied}
		st := stats[in.ID]
		v.Failed, v.Skipped = st.Failed, st.Skipped
		switch {
		case in.ID == running:
			v.Status = "running"
		case in.Undone:
			v.Status = "undone"
		case in.Finished:
			v.Status = "finished"
		default:
			v.Status = "interrupted"
			if _, _, err := s.plans.findApplied(in.ManifestSHA); err == nil {
				v.Resumable = true
			}
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Server) handleRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := s.listRuns()
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, runs)
}

func (s *Server) findRun(id string) (*apply.RunInfo, error) {
	infos, err := apply.ListRuns(s.runsDir())
	if err != nil {
		return nil, err
	}
	for i := range infos {
		if infos[i].ID == id {
			return &infos[i], nil
		}
	}
	return nil, errf(http.StatusNotFound, "not_found", "no such run")
}

func (s *Server) handleResume(w http.ResponseWriter, r *http.Request) {
	s.startMu.Lock()
	defer s.startMu.Unlock()
	run, err := s.findRun(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	if run.Finished || run.Undone {
		fail(w, errf(http.StatusConflict, "not_resumable", "run %s is not interrupted", run.ID))
		return
	}
	p, data, err := s.plans.findApplied(run.ManifestSHA)
	if err != nil {
		fail(w, errf(http.StatusConflict, "not_resumable", "the manifest for run %s is not stored; resume it from the command line with the manifest file", run.ID))
		return
	}
	s.startApply(w, p, data)
}

type undoRequest struct {
	Confirm *struct {
		Files int `json:"files"`
	} `json:"confirm"`
}

func (s *Server) handleUndo(w http.ResponseWriter, r *http.Request) {
	run, err := s.findRun(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	var req undoRequest
	if err := decode(r, 4<<10, &req); err != nil {
		fail(w, err)
		return
	}
	if req.Confirm == nil {
		fail(w, errf(http.StatusBadRequest, "bad_request", "confirm is required"))
		return
	}
	if req.Confirm.Files != run.Copied {
		fail(w, errf(http.StatusConflict, "stale_confirmation", "the run's file count changed; check again").with("files", run.Copied))
		return
	}
	mem, err := s.memory()
	if err != nil {
		fail(w, err)
		return
	}
	j := newJob("undo")
	j.view.RunID = run.ID
	j.view.Progress.Total = run.Copied
	id := run.ID
	err = s.runJob(j, func(ctx context.Context, j *job) (*jobResult, error) {
		rep, err := apply.Undo(ctx, s.runsDir(), id, mem)
		if rep == nil {
			return nil, err
		}
		j.update(true, func(v *jobView) { v.Progress.Done = v.Progress.Total })
		res := &jobResult{Removed: rep.Removed, Kept: rep.Kept}
		return res, err
	})
	if err != nil {
		fail(w, err)
		return
	}
	v, _, _ := j.snapshot()
	writeJSON(w, http.StatusAccepted, v)
}

// ---- memory

type suggestions struct {
	mu sync.Mutex
	m  map[string]muninn.Suggestion
}

func (s *Server) handleMemory(w http.ResponseWriter, r *http.Request) {
	mem, err := s.memory()
	if err != nil {
		fail(w, err)
		return
	}
	types, err := mem.FileTypes()
	if err != nil {
		fail(w, err)
		return
	}
	rs, err := mem.Rules()
	if err != nil {
		fail(w, err)
		return
	}
	runs, err := s.listRuns()
	if err != nil {
		fail(w, err)
		return
	}
	ft := []map[string]any{}
	for _, t := range types {
		ft = append(ft, map[string]any{"ext": t.Ext, "category": t.Category, "origin": t.Origin, "last_seen": t.LastSeen})
	}
	lr := []map[string]any{}
	for _, r := range rs {
		lr = append(lr, ruleJSON(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"file_types": ft, "rules": lr, "runs": runs})
}

func ruleJSON(r muninn.Rule) map[string]any {
	return map[string]any{"id": r.ID, "kind": r.Kind, "pattern": r.Pattern, "category": r.Category, "confirmed_at": r.ConfirmedAt, "note": r.Note}
}

type learnRequest struct {
	PlanID   string `json:"plan_id"`
	RowID    int    `json:"row_id"`
	Category string `json:"category"`
}

// handleLearn turns a correction into a suggestion. It saves nothing and
// does not change the plan.
func (s *Server) handleLearn(w http.ResponseWriter, r *http.Request) {
	var req learnRequest
	if err := decode(r, 4<<10, &req); err != nil {
		fail(w, err)
		return
	}
	p, err := s.plans.get(req.PlanID)
	if err != nil {
		fail(w, err)
		return
	}
	s.plans.mu.Lock()
	if req.RowID < 0 || req.RowID >= len(p.Items) {
		s.plans.mu.Unlock()
		fail(w, errf(http.StatusBadRequest, "bad_request", "unknown row id"))
		return
	}
	it := p.Items[req.RowID]
	s.plans.mu.Unlock()
	from := it.Category
	if from == "" {
		from = rules.CategoryForExt(rules.Ext(filepath.Base(it.Source)))
	}
	sg, err := muninn.Suggest(filepath.Base(it.Source), from, req.Category)
	if err != nil {
		fail(w, errf(http.StatusBadRequest, "bad_request", "%v", err))
		return
	}
	id := randomHex(8)
	s.sugg.mu.Lock()
	s.sugg.m[id] = sg
	s.sugg.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "kind": sg.Kind, "pattern": sg.Pattern, "category": sg.Category, "description": sg.Describe()})
}

type confirmRequest struct {
	SuggestionID string `json:"suggestion_id"`
}

func (s *Server) handleConfirm(w http.ResponseWriter, r *http.Request) {
	var req confirmRequest
	if err := decode(r, 4<<10, &req); err != nil {
		fail(w, err)
		return
	}
	s.sugg.mu.Lock()
	sg, ok := s.sugg.m[req.SuggestionID]
	delete(s.sugg.m, req.SuggestionID)
	s.sugg.mu.Unlock()
	if !ok {
		fail(w, errf(http.StatusNotFound, "not_found", "no such suggestion; ask for a new one"))
		return
	}
	mem, err := s.memory()
	if err != nil {
		fail(w, err)
		return
	}
	rule, err := mem.Confirm(sg)
	if err != nil {
		fail(w, err)
		return
	}
	outdated := s.plans.markOutdated()
	if outdated == nil {
		outdated = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"rule": ruleJSON(rule), "outdated_plans": outdated})
}

func (s *Server) handleForget(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, errf(http.StatusBadRequest, "bad_request", "rule id must be a positive number"))
		return
	}
	mem, err := s.memory()
	if err != nil {
		fail(w, err)
		return
	}
	if err := mem.Forget(id); err != nil {
		if errors.Is(err, muninn.ErrNoRule) {
			fail(w, errf(http.StatusNotFound, "not_found", "%v", err))
			return
		}
		fail(w, err)
		return
	}
	s.plans.markOutdated()
	w.WriteHeader(http.StatusNoContent)
}
