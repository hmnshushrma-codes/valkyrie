package apply

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/valkyrie-sorter/valkyrie/internal/pathsafe"
)

// UndoReport is the outcome of an undo.
type UndoReport struct {
	RunID       string
	Removed     int
	Kept        []string // files left in place, with the reason
	Missing     int      // files already gone
	DirsRemoved int
}

// Undo removes the files a run created, but only those still matching the
// hash recorded when they were copied. Folders the run created are removed
// if they are empty. It never touches anything the journal does not list.
func Undo(ctx context.Context, runsDir, runID string) (*UndoReport, error) {
	p, err := journalPath(runsDir, runID)
	if err != nil {
		return nil, err
	}
	recs, err := loadJournal(p)
	if err != nil {
		return nil, err
	}
	s := replay(recs)
	dest := s.start.Dest
	if !filepath.IsAbs(dest) || filepath.Clean(dest) != dest {
		return nil, fmt.Errorf("journal %s has an invalid destination", p)
	}
	j, err := openJournal(p)
	if err != nil {
		return nil, err
	}
	defer j.close()
	rep := &UndoReport{RunID: runID}
	inDest := func(q string) bool { return q != "" && filepath.Clean(q) == q && pathsafe.Within(dest, q) }

	rows := make([]int, 0, len(s.rows))
	for n := range s.rows {
		rows = append(rows, n)
	}
	sort.Ints(rows)
	for _, n := range rows {
		if err := ctx.Err(); err != nil {
			return rep, err
		}
		st := s.rows[n]
		if d := st.done; d != nil {
			switch {
			case !inDest(d.Path):
				rep.Kept = append(rep.Kept, d.Path+": outside the run's destination")
			case !exists(d.Path):
				rep.Missing++
				if err := j.write(Record{Op: opRemoved, Row: n, Path: d.Path, Reason: "already gone"}); err != nil {
					return rep, err
				}
			case plainDirs(dest, filepath.Dir(d.Path)) != nil:
				rep.Kept = append(rep.Kept, d.Path+": its folder is no longer a plain folder")
			case !fileMatches(ctx, d.Path, d.Size, d.Hash):
				if ctx.Err() != nil {
					return rep, ctx.Err()
				}
				rep.Kept = append(rep.Kept, d.Path+": changed since it was copied")
				if err := j.write(Record{Op: opKept, Row: n, Path: d.Path, Reason: "changed since copy"}); err != nil {
					return rep, err
				}
			default:
				if err := os.Remove(d.Path); err != nil {
					return rep, err
				}
				rep.Removed++
				if err := j.write(Record{Op: opRemoved, Row: n, Path: d.Path}); err != nil {
					return rep, err
				}
			}
		}
		// Leftovers of an interrupted copy: an unrenamed temp file, or a
		// partial file whose exclusive create was confirmed.
		if st.temp != "" && inDest(st.temp) && strings.HasPrefix(filepath.Base(st.temp), tempPrefix) {
			if exists(st.temp) {
				if err := removeIfPresent(j, n, st.temp); err != nil {
					return rep, err
				}
			} else if st.hash != "" && inDest(st.target) && fileMatches(ctx, st.target, st.size, st.hash) {
				// The temp file was renamed into place just before the stop,
				// before "done" was written. The target holds exactly the
				// content Valkyrie verified, so it is this run's file.
				if err := removeIfPresent(j, n, st.target); err != nil {
					return rep, err
				}
				rep.Removed++
			}
		}
		if st.create != "" && st.created && inDest(st.create) {
			if err := removeIfPresent(j, n, st.create); err != nil {
				return rep, err
			}
		}
	}
	// Folders, deepest first. os.Remove only removes empty folders.
	dirs := append([]string(nil), s.mkdirs...)
	sort.Slice(dirs, func(a, b int) bool { return len(dirs[a]) > len(dirs[b]) })
	for _, d := range dirs {
		if d != dest && !inDest(d) && !pathsafe.Within(d, dest) {
			continue
		}
		info, err := os.Lstat(d)
		if err != nil || !info.IsDir() || info.Mode()&fs.ModeSymlink != 0 {
			continue
		}
		if os.Remove(d) == nil {
			rep.DirsRemoved++
			if err := j.write(Record{Op: opRmdir, Path: d}); err != nil {
				return rep, err
			}
		}
	}
	return rep, j.write(Record{Op: opUndone})
}

func removeIfPresent(j *journal, n int, p string) error {
	info, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	if err := os.Remove(p); err != nil {
		return err
	}
	return j.write(Record{Op: opRemoved, Row: n, Path: p, Reason: "unfinished copy"})
}
