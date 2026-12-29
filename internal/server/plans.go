package server

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
	"github.com/hmnshushrma-codes/valkyrie/internal/scan"
)

var hexID = regexp.MustCompile(`^[0-9a-f]{16}$`)

// storedPlan is a scan result the server owns. The client only ever refers
// to its rows by index.
type storedPlan struct {
	ID        string      `json:"id"`
	Source    string      `json:"source"`
	Dest      string      `json:"dest"`
	CreatedAt time.Time   `json:"created_at"`
	Outdated  bool        `json:"outdated"`
	RunID     string      `json:"run_id,omitempty"`
	Items     []scan.Item `json:"items"`
	Excluded  []bool      `json:"excluded"`

	// derived, not stored
	group    []int // row -> row of its video, or -1
	members  map[int][]int
	keptDups []int
}

func (p *storedPlan) index() {
	bySource := make(map[string]int, len(p.Items))
	for i, it := range p.Items {
		bySource[it.Source] = i
	}
	p.group = make([]int, len(p.Items))
	p.members = make(map[int][]int)
	p.keptDups = make([]int, len(p.Items))
	for i, it := range p.Items {
		p.group[i] = -1
		if it.GroupLeader != "" {
			if g, ok := bySource[it.GroupLeader]; ok {
				p.group[i] = g
				p.members[g] = append(p.members[g], i)
			}
		}
		if it.DupOf != "" {
			if k, ok := bySource[it.DupOf]; ok {
				p.keptDups[k]++
			}
		}
	}
	if len(p.Excluded) != len(p.Items) {
		p.Excluded = make([]bool, len(p.Items))
	}
}

func (p *storedPlan) toggleable(i int) bool { return p.Items[i].Action == plan.ActionCopy }

// leaderOf returns the row that decides a row's group.
func (p *storedPlan) leaderOf(i int) int {
	if g := p.group[i]; g >= 0 {
		return g
	}
	return i
}

type counts struct {
	Copy     int `json:"copy"`
	Skip     int `json:"skip"`
	Excluded int `json:"excluded"`
	Failed   int `json:"failed"`
}

type planView struct {
	ID        string    `json:"id"`
	Source    string    `json:"source"`
	Dest      string    `json:"dest"`
	CreatedAt time.Time `json:"created_at"`
	Outdated  bool      `json:"outdated"`
	Counts    counts    `json:"counts"`
	CopyBytes int64     `json:"copy_bytes"`
	TotalRows int       `json:"total_rows"`
	RunID     string    `json:"run_id,omitempty"`
}

func (p *storedPlan) view() planView {
	v := planView{ID: p.ID, Source: p.Source, Dest: p.Dest, CreatedAt: p.CreatedAt, Outdated: p.Outdated, RunID: p.RunID, TotalRows: len(p.Items)}
	for i, it := range p.Items {
		switch {
		case it.Status == plan.StatusFailed:
			v.Counts.Failed++
		case it.Action != plan.ActionCopy:
			v.Counts.Skip++
		case p.Excluded[i]:
			v.Counts.Excluded++
		default:
			v.Counts.Copy++
			v.CopyBytes += it.Size
		}
	}
	return v
}

type rowView struct {
	ID             int    `json:"id"`
	Source         string `json:"source"`
	Destination    string `json:"destination"`
	Size           int64  `json:"size"`
	Hash           string `json:"hash"`
	Action         string `json:"action"`
	Status         string `json:"status"`
	Reason         string `json:"reason"`
	Category       string `json:"category"`
	DateSource     string `json:"date_source"`
	Excluded       bool   `json:"excluded"`
	Toggleable     bool   `json:"toggleable"`
	Group          *int   `json:"group"`
	KeptDuplicates int    `json:"kept_duplicates"`
}

func (p *storedPlan) row(i int) rowView {
	it := p.Items[i]
	r := rowView{
		ID: i, Source: it.Source, Destination: it.Destination, Size: it.Size, Hash: it.Hash,
		Action: it.Action, Status: it.Status, Reason: it.Reason, Category: it.Category,
		DateSource: it.DateSource, Excluded: p.Excluded[i], Toggleable: p.toggleable(i),
		KeptDuplicates: p.keptDups[i],
	}
	if g := p.group[i]; g >= 0 {
		r.Group = &g
	}
	if r.Excluded {
		r.Reason = "excluded by you; " + r.Reason
	}
	return r
}

// manifest builds the CSV to apply: excluded rows become skips.
func (p *storedPlan) manifest() []byte {
	rows := make([]plan.Entry, len(p.Items))
	for i, it := range p.Items {
		e := it.Entry
		if p.Excluded[i] && e.Action == plan.ActionCopy {
			e.Action, e.Status, e.Reason = plan.ActionSkip, plan.StatusSkipped, "excluded by you; "+e.Reason
			e.Destination = ""
		}
		if e.Action == plan.ActionCopy {
			e.Status = plan.StatusPlanned
		}
		rows[i] = e
	}
	var buf bytes.Buffer
	_ = plan.Write(&buf, rows)
	return buf.Bytes()
}

// planStore keeps plans in memory and on disk under VALKYRIE_HOME/plans.
type planStore struct {
	mu    sync.Mutex
	dir   string
	plans map[string]*storedPlan
}

func (ps *planStore) path(id string) string { return filepath.Join(ps.dir, id, "plan.json") }

func (ps *planStore) save(p *storedPlan) error {
	if err := os.MkdirAll(filepath.Join(ps.dir, p.ID), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(p)
	if err != nil {
		return err
	}
	tmp := ps.path(p.ID) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, ps.path(p.ID)) // Valkyrie's own file
}

// get returns a plan, loading it from disk after a restart.
func (ps *planStore) get(id string) (*storedPlan, error) {
	if !hexID.MatchString(id) {
		return nil, errf(http.StatusNotFound, "not_found", "no such plan")
	}
	ps.mu.Lock()
	defer ps.mu.Unlock()
	if p, ok := ps.plans[id]; ok {
		return p, nil
	}
	b, err := os.ReadFile(ps.path(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errf(http.StatusNotFound, "not_found", "no such plan")
	}
	if err != nil {
		return nil, err
	}
	var p storedPlan
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, fmt.Errorf("plan %s is damaged: %w", id, err)
	}
	p.index()
	ps.plans[id] = &p
	return &p, nil
}

func (ps *planStore) add(p *storedPlan) error {
	p.index()
	ps.mu.Lock()
	ps.plans[p.ID] = p
	ps.mu.Unlock()
	return ps.save(p)
}

// markOutdated flags every plan not yet applied, after a rule change.
func (ps *planStore) markOutdated() []string {
	ps.mu.Lock()
	defer ps.mu.Unlock()
	entries, _ := os.ReadDir(ps.dir)
	var ids []string
	for _, e := range entries {
		if hexID.MatchString(e.Name()) {
			ids = append(ids, e.Name())
		}
	}
	var out []string
	for _, id := range ids {
		p, ok := ps.plans[id]
		if !ok {
			b, err := os.ReadFile(ps.path(id))
			if err != nil {
				continue
			}
			var q storedPlan
			if json.Unmarshal(b, &q) != nil {
				continue
			}
			q.index()
			p = &q
			ps.plans[id] = p
		}
		if p.RunID == "" && !p.Outdated {
			p.Outdated = true
			_ = ps.save(p)
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

// saveApplied stores the exact manifest being applied, named by its hash,
// so an interrupted run can be resumed after a restart.
func (ps *planStore) saveApplied(p *storedPlan, data []byte) (string, error) {
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	name := filepath.Join(ps.dir, p.ID, "applied-"+sha+".csv")
	if _, err := os.Stat(name); err == nil {
		return sha, nil
	}
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return "", err
	}
	return sha, os.WriteFile(name, data, 0o600)
}

// findApplied returns the plan and manifest bytes that were applied with sha.
func (ps *planStore) findApplied(sha string) (*storedPlan, []byte, error) {
	if !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(sha) {
		return nil, nil, errors.New("bad manifest hash")
	}
	matches, _ := filepath.Glob(filepath.Join(ps.dir, "*", "applied-"+sha+".csv"))
	for _, m := range matches {
		data, err := os.ReadFile(m)
		if err != nil {
			continue
		}
		if s := sha256.Sum256(data); hex.EncodeToString(s[:]) != sha {
			continue
		}
		p, err := ps.get(filepath.Base(filepath.Dir(m)))
		if err != nil {
			continue
		}
		return p, data, nil
	}
	return nil, nil, fs.ErrNotExist
}

// filterRows returns the row ids matching an action filter and search text.
func (p *storedPlan) filterRows(action, q string) []int {
	q = strings.ToLower(q)
	out := make([]int, 0, len(p.Items))
	for i, it := range p.Items {
		switch action {
		case "copy":
			if it.Action != plan.ActionCopy || p.Excluded[i] || it.Status == plan.StatusFailed {
				continue
			}
		case "skip":
			if it.Action == plan.ActionCopy {
				continue
			}
		case "excluded":
			if !p.Excluded[i] {
				continue
			}
		case "failed":
			if it.Status != plan.StatusFailed {
				continue
			}
		}
		if q != "" && !strings.Contains(strings.ToLower(it.Source), q) &&
			!strings.Contains(strings.ToLower(it.Destination), q) &&
			!strings.Contains(strings.ToLower(it.Reason), q) {
			continue
		}
		out = append(out, i)
	}
	return out
}
