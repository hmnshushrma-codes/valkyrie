// Package plan reads and writes the CSV manifest that the user approves
// before anything is copied. A manifest read back from disk is untrusted:
// Validate must pass before it is acted on.
package plan

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/hmnshushrma-codes/valkyrie/internal/pathsafe"
)

// Header is the manifest's column list, in order.
var Header = []string{"source", "destination", "size", "hash", "action", "status", "reason"}

// Actions.
const (
	ActionCopy = "copy"
	ActionSkip = "skip"
)

// Statuses.
const (
	StatusPlanned = "planned"
	StatusSkipped = "skipped"
	StatusDone    = "done"
	StatusFailed  = "failed"
)

// Entry is one row of the manifest. Paths are absolute. Destination is empty
// for skipped rows.
type Entry struct {
	Source      string
	Destination string
	Size        int64
	Hash        string // lower-case hex SHA-256; empty if the file was not read
	Action      string
	Status      string
	Reason      string
}

// MaxRows bounds how many rows Read accepts.
const MaxRows = 5_000_000

// Write writes entries as CSV.
func Write(w io.Writer, entries []Entry) error {
	cw := csv.NewWriter(w)
	if err := cw.Write(Header); err != nil {
		return err
	}
	for _, e := range entries {
		rec := []string{e.Source, e.Destination, strconv.FormatInt(e.Size, 10), e.Hash, e.Action, e.Status, e.Reason}
		if err := cw.Write(rec); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// WriteFile creates name and writes the manifest to it. It never replaces an
// existing file.
func WriteFile(name string, entries []Entry) (err error) {
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = os.Remove(name)
		}
	}()
	if err = Write(f, entries); err != nil {
		return err
	}
	return f.Sync()
}

// Read parses a manifest. It checks the shape of every row but not the
// paths; call Validate for that.
func Read(r io.Reader) ([]Entry, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = len(Header)
	cr.ReuseRecord = true
	head, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("manifest header: %w", err)
	}
	if len(head) > 0 {
		head[0] = strings.TrimPrefix(head[0], "\ufeff") // spreadsheet apps may add a BOM
	}
	for i, h := range Header {
		if strings.TrimSpace(head[i]) != h {
			return nil, fmt.Errorf("manifest header: column %d is %q, expected %q", i+1, head[i], h)
		}
	}
	var out []Entry
	for line := 2; ; line++ {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("manifest: %w", err)
		}
		if len(out) >= MaxRows {
			return nil, fmt.Errorf("manifest has more than %d rows", MaxRows)
		}
		size, err := strconv.ParseInt(rec[2], 10, 64)
		if err != nil || size < 0 {
			return nil, fmt.Errorf("manifest line %d: bad size %q", line, rec[2])
		}
		out = append(out, Entry{
			Source: rec[0], Destination: rec[1], Size: size, Hash: strings.ToLower(rec[3]),
			Action: rec[4], Status: rec[5], Reason: rec[6],
		})
	}
}

// ReadFile reads a manifest from disk.
func ReadFile(name string) ([]Entry, error) {
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return Read(f)
}

func validHash(h string) bool {
	if len(h) != 64 {
		return false
	}
	for _, c := range h {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func cleanAbs(p string) bool {
	return p != "" && filepath.IsAbs(p) && filepath.Clean(p) == p && !strings.ContainsRune(p, 0)
}

// Validate treats entries as untrusted and checks them against the roots the
// user chose. Every copy row must name a file inside source and a new path
// inside dest, with a valid hash, and no two rows may target the same path
// (compared case-insensitively). All problems are reported together.
func Validate(entries []Entry, sourceRoot, destRoot string) error {
	var errs []error
	bad := func(i int, format string, args ...any) {
		if len(errs) < 50 {
			errs = append(errs, fmt.Errorf("row %d: %s", i+2, fmt.Sprintf(format, args...)))
		}
	}
	seen := make(map[string]int)
	for i, e := range entries {
		switch e.Action {
		case ActionSkip:
			continue
		case ActionCopy:
		default:
			bad(i, "unknown action %q", e.Action)
			continue
		}
		switch e.Status {
		case StatusPlanned, StatusDone, StatusFailed:
		default:
			bad(i, "unknown status %q", e.Status)
		}
		if !cleanAbs(e.Source) || !pathsafe.Within(sourceRoot, e.Source) {
			bad(i, "source %q is not inside %s", e.Source, sourceRoot)
		}
		if !cleanAbs(e.Destination) || !pathsafe.Within(destRoot, e.Destination) {
			bad(i, "destination %q is not inside %s", e.Destination, destRoot)
		} else {
			key := destKey(destRoot, e.Destination)
			if j, dup := seen[key]; dup {
				bad(i, "destination %q is also used by row %d", e.Destination, j+2)
			}
			seen[key] = i
		}
		if !validHash(e.Hash) {
			bad(i, "hash %q is not a SHA-256", e.Hash)
		}
	}
	// A file cannot also be a folder another row writes into.
	for key, i := range seen {
		for d := key; ; {
			j := strings.LastIndexByte(d, '/')
			if j < 0 {
				break
			}
			d = d[:j]
			if k, clash := seen[d]; clash {
				bad(i, "destination is inside %q, which row %d writes as a file", entries[k].Destination, k+2)
			}
		}
	}
	return errors.Join(errs...)
}

// destKey is the case-insensitive key for a destination relative to its root.
func destKey(root, p string) string {
	rel, _ := filepath.Rel(root, p)
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i, s := range parts {
		parts[i] = pathsafe.NameKey(s)
	}
	return strings.Join(parts, "/")
}
