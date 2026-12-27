package apply

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"
)

// Journal operations. Each record is written and fsynced before the action
// it announces, or after the action it confirms, as noted.
const (
	opStart    = "start"    // first record: run, manifest hash, roots
	opMode     = "mode"     // switched to exclusive-create mode
	opMkdir    = "mkdir"    // before creating a folder
	opTemp     = "temp"     // before creating a temp file; target is the planned final path
	opRetarget = "retarget" // the final path changed because the name was taken
	opCreate   = "create"   // exclusive mode: before creating the final path with O_EXCL
	opCreated  = "created"  // exclusive mode: after the O_EXCL create succeeded
	opDone     = "done"     // after the file is in place and verified
	opCleared  = "cleared"  // a temp or partial file was removed
	opFail     = "fail"     // the row was not copied; reason says why
	opEnd      = "end"      // the run reached the end of the manifest
	opRemoved  = "removed"  // undo removed a file
	opKept     = "kept"     // undo kept a file; reason says why
	opRmdir    = "rmdir"    // undo removed an empty folder
	opUndone   = "undone"   // undo finished
)

// Record is one journal line.
type Record struct {
	Op          string    `json:"op"`
	Time        time.Time `json:"time"`
	Run         string    `json:"run,omitempty"`
	ManifestSHA string    `json:"manifest_sha,omitempty"`
	Source      string    `json:"source,omitempty"`
	Dest        string    `json:"dest,omitempty"`
	Row         int       `json:"row,omitempty"` // manifest row, counting the first data row as 1
	Path        string    `json:"path,omitempty"`
	Target      string    `json:"target,omitempty"`
	Hash        string    `json:"hash,omitempty"`
	Size        int64     `json:"size,omitempty"`
	Mode        string    `json:"mode,omitempty"`
	Reason      string    `json:"reason,omitempty"`
}

type journal struct {
	f    *os.File
	path string
	now  func() time.Time
}

var runIDPattern = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{8}$`)

func journalPath(runsDir, id string) (string, error) {
	if !runIDPattern.MatchString(id) {
		return "", fmt.Errorf("%q is not a run id", id)
	}
	return filepath.Join(runsDir, id+".jsonl"), nil
}

func createJournal(path string) (*journal, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	return &journal{f: f, path: path, now: time.Now}, nil
}

// openJournal opens an existing journal for appending. A record cut short
// by a crash is left in place; a newline is added so the next record starts
// on its own line, and loadJournal ignores the broken one.
func openJournal(path string) (*journal, error) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	if info, err := f.Stat(); err == nil && info.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, info.Size()-1); err == nil && last[0] != '\n' {
			if _, err := f.Write([]byte("\n")); err != nil {
				f.Close()
				return nil, err
			}
		}
	}
	return &journal{f: f, path: path, now: time.Now}, nil
}

func (j *journal) write(r Record) error {
	r.Time = j.now().UTC()
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	if _, err := j.f.Write(b); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	if err := j.f.Sync(); err != nil {
		return fmt.Errorf("journal: %w", err)
	}
	return nil
}

func (j *journal) close() error { return j.f.Close() }

// loadJournal reads every complete record. Lines that do not parse are
// skipped: only the last line can be broken (by a crash mid-write), and
// skipping it is the same as the record never having been written.
func loadJournal(path string) ([]Record, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Record
	r := bufio.NewReader(f)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var rec Record
			if json.Unmarshal(line, &rec) == nil && rec.Op != "" {
				out = append(out, rec)
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if len(out) == 0 || out[0].Op != opStart {
		return nil, fmt.Errorf("%s is not a Valkyrie journal", path)
	}
	return out, nil
}

// rowState is what the journal says about one manifest row.
type rowState struct {
	done    *Record // the file is in place, as recorded
	temp    string  // a temp file may exist here
	target  string  // where the temp file was going
	create  string  // exclusive mode: a final file may have been created here
	created bool    // the exclusive create is confirmed
	failed  string
	changed bool   // undo found the file edited and kept it
	hash    string // expected content of the temp or created file
	size    int64
}

type runState struct {
	start   Record
	rows    map[int]*rowState
	mkdirs  []string
	mode    string
	ended   bool
	undone  bool
	partial bool // some record after start
}

func (s *runState) row(n int) *rowState {
	r := s.rows[n]
	if r == nil {
		r = &rowState{}
		s.rows[n] = r
	}
	return r
}

func replay(recs []Record) *runState {
	s := &runState{start: recs[0], rows: make(map[int]*rowState), mode: modeRename}
	for _, r := range recs[1:] {
		s.partial = true
		switch r.Op {
		case opMode:
			s.mode = r.Mode
		case opMkdir:
			s.mkdirs = append(s.mkdirs, r.Path)
		case opTemp:
			st := s.row(r.Row)
			st.temp, st.target, st.hash, st.size = r.Path, r.Target, r.Hash, r.Size
		case opRetarget:
			s.row(r.Row).target = r.Target
		case opCreate:
			st := s.row(r.Row)
			st.create, st.created, st.hash, st.size = r.Path, false, r.Hash, r.Size
		case opCreated:
			s.row(r.Row).created = true
		case opCleared:
			st := s.row(r.Row)
			if r.Path == st.temp {
				st.temp, st.target = "", ""
			}
			if r.Path == st.create {
				st.create, st.created = "", false
			}
		case opDone:
			st := s.row(r.Row)
			rec := r
			st.done = &rec
			st.temp, st.target, st.create, st.created, st.failed, st.changed = "", "", "", false, "", false
		case opFail:
			s.row(r.Row).failed = r.Reason
		case opRemoved:
			st := s.row(r.Row)
			if st.done != nil && st.done.Path == r.Path {
				st.done = nil
			}
			if st.temp == r.Path {
				st.temp, st.target = "", ""
			}
			if st.create == r.Path {
				st.create, st.created = "", false
			}
		case opKept:
			if st := s.row(r.Row); st.done != nil && st.done.Path == r.Path {
				st.changed = true
			}
		case opEnd:
			s.ended = true
		case opUndone:
			s.undone = true
		}
	}
	return s
}

// RunInfo summarises a run for listings.
type RunInfo struct {
	ID          string
	ManifestSHA string
	Started     time.Time
	Source      string
	Dest        string
	Copied      int
	Finished    bool
	Undone      bool
}

// ListRuns returns the runs in runsDir, newest first.
func ListRuns(runsDir string) ([]RunInfo, error) {
	matches, err := filepath.Glob(filepath.Join(runsDir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var out []RunInfo
	for _, m := range matches {
		id := filepath.Base(m)
		id = id[:len(id)-len(".jsonl")]
		if !runIDPattern.MatchString(id) {
			continue
		}
		recs, err := loadJournal(m)
		if err != nil {
			continue
		}
		s := replay(recs)
		info := RunInfo{ID: id, ManifestSHA: s.start.ManifestSHA, Started: s.start.Time, Source: s.start.Source, Dest: s.start.Dest, Finished: s.ended, Undone: s.undone}
		for _, r := range s.rows {
			if r.done != nil {
				info.Copied++
			}
		}
		out = append(out, info)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID > out[j].ID })
	return out, nil
}
