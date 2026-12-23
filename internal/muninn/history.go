package muninn

import (
	"context"
	"fmt"
)

// Run states.
const (
	RunRunning     = "running"
	RunFinished    = "finished"
	RunInterrupted = "interrupted"
	RunUndone      = "undone"
)

// History states of a copied file.
const (
	FilePresent = "present" // copied, verified, and not undone
	FileRemoved = "removed" // removed by undo, or found gone
	FileChanged = "changed" // undo found it edited and kept it
)

// RunRecord describes a run for the history.
type RunRecord struct {
	ID          string
	StartedAt   string
	UpdatedAt   string
	Source      string
	Dest        string
	ManifestSHA string
	Status      string
	Copied      int
	Failed      int
	Skipped     int
}

// CopiedFile is one verified copy.
type CopiedFile struct {
	Source string
	Dest   string
	Hash   string
	Size   int64
	State  string
}

// FileCopied records one verified copy. Call it only after the copy is in
// place and its hash checked.
func (m *DB) FileCopied(run RunRecord, f CopiedFile) error {
	if err := m.upsertRun(run); err != nil {
		return err
	}
	now := m.stamp()
	_, err := m.db.Exec(`INSERT INTO history (run_id, source, dest, hash, size, state, copied_at, updated_at)
		VALUES (?, ?, ?, ?, ?, 'present', ?, ?)
		ON CONFLICT (run_id, dest) DO UPDATE SET hash = excluded.hash, size = excluded.size,
			state = 'present', updated_at = excluded.updated_at`,
		run.ID, f.Source, f.Dest, f.Hash, f.Size, now, now)
	return err
}

func (m *DB) upsertRun(r RunRecord) error {
	now := m.stamp()
	started := r.StartedAt
	if started == "" {
		started = now
	}
	_, err := m.db.Exec(`INSERT INTO runs (id, started_at, updated_at, source, dest, manifest_sha, status, copied, failed, skipped)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET updated_at = excluded.updated_at, status = excluded.status,
			copied = excluded.copied, failed = excluded.failed, skipped = excluded.skipped`,
		r.ID, started, now, r.Source, r.Dest, r.ManifestSHA, r.Status, r.Copied, r.Failed, r.Skipped)
	return err
}

// SyncRun makes the history for a run match the journal exactly: files is
// every file the journal says the run copied, each with its current state.
// Rows the journal does not list are marked removed. It is idempotent, so
// it repairs any history write lost to a crash.
func (m *DB) SyncRun(run RunRecord, files []CopiedFile) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := m.stamp()
	started := run.StartedAt
	if started == "" {
		started = now
	}
	_, err = tx.Exec(`INSERT INTO runs (id, started_at, updated_at, source, dest, manifest_sha, status, copied, failed, skipped)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET updated_at = excluded.updated_at, status = excluded.status,
			copied = excluded.copied, failed = excluded.failed, skipped = excluded.skipped`,
		run.ID, started, now, run.Source, run.Dest, run.ManifestSHA, run.Status, run.Copied, run.Failed, run.Skipped)
	if err != nil {
		return err
	}
	listed := make(map[string]bool, len(files))
	for _, f := range files {
		switch f.State {
		case FilePresent, FileRemoved, FileChanged:
		default:
			return fmt.Errorf("unknown file state %q", f.State)
		}
		listed[f.Dest] = true
		_, err := tx.Exec(`INSERT INTO history (run_id, source, dest, hash, size, state, copied_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (run_id, dest) DO UPDATE SET hash = excluded.hash, size = excluded.size,
				state = excluded.state, updated_at = excluded.updated_at,
				source = CASE WHEN excluded.source = '' THEN history.source ELSE excluded.source END`,
			run.ID, f.Source, f.Dest, f.Hash, f.Size, f.State, now, now)
		if err != nil {
			return err
		}
	}
	rows, err := tx.Query("SELECT dest FROM history WHERE run_id = ? AND state != 'removed'", run.ID)
	if err != nil {
		return err
	}
	var stale []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			rows.Close()
			return err
		}
		if !listed[d] {
			stale = append(stale, d)
		}
	}
	rows.Close()
	for _, d := range stale {
		if _, err := tx.Exec("UPDATE history SET state = 'removed', updated_at = ? WHERE run_id = ? AND dest = ?", now, run.ID, d); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CopiedTo returns every destination a file with this hash was copied to
// and is still believed present. It implements scan.History; callers must
// still check the file on disk.
func (m *DB) CopiedTo(hash string) []string {
	rows, err := m.db.Query("SELECT dest FROM history WHERE hash = ? AND state = 'present' ORDER BY id", hash)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if rows.Scan(&d) == nil {
			out = append(out, d)
		}
	}
	return out
}

// Runs lists past runs, newest first.
func (m *DB) Runs(ctx context.Context) ([]RunRecord, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT id, started_at, updated_at, source, dest, manifest_sha, status, copied, failed, skipped
		FROM runs ORDER BY started_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RunRecord
	for rows.Next() {
		var r RunRecord
		if err := rows.Scan(&r.ID, &r.StartedAt, &r.UpdatedAt, &r.Source, &r.Dest, &r.ManifestSHA, &r.Status, &r.Copied, &r.Failed, &r.Skipped); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RunFiles lists a run's history, for tests and the UI.
func (m *DB) RunFiles(runID string) ([]CopiedFile, error) {
	rows, err := m.db.Query("SELECT source, dest, hash, size, state FROM history WHERE run_id = ? ORDER BY dest", runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CopiedFile
	for rows.Next() {
		var f CopiedFile
		if err := rows.Scan(&f.Source, &f.Dest, &f.Hash, &f.Size, &f.State); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}
