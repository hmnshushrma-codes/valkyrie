// Package pathsafe holds the path checks every other package relies on:
// root overlap, containment and case-insensitive name comparison.
package pathsafe

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

var folder = cases.Fold()

// NameKey returns the key used to compare file names. Names that differ only
// in case or Unicode normalisation (as on macOS and Windows) get the same key.
func NameKey(name string) string {
	return folder.String(norm.NFC.String(name))
}

// SameName reports whether two names would clash on a case-insensitive file system.
func SameName(a, b string) bool { return NameKey(a) == NameKey(b) }

// ResolveExisting makes p absolute and resolves symlinks in the longest part
// of it that exists. The part that does not exist yet is appended unchanged.
func ResolveExisting(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	cur := abs
	var rest []string
	for {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			parts := append([]string{r}, rest...)
			return filepath.Join(parts...), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		rest = append([]string{filepath.Base(cur)}, rest...)
		cur = parent
	}
}

// Within reports whether p is strictly inside root, comparing the cleaned
// paths lexically and exactly. Neither path is touched on disk.
func Within(root, p string) bool {
	if !filepath.IsAbs(root) || !filepath.IsAbs(p) {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(root), filepath.Clean(p))
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// withinOrSameFold is a lexical check that ignores case. It is deliberately
// broader than Within, to catch overlaps on case-insensitive file systems.
func withinOrSameFold(root, p string) bool {
	rp := splitPath(filepath.Clean(root))
	pp := splitPath(filepath.Clean(p))
	if len(pp) < len(rp) {
		return false
	}
	for i := range rp {
		if NameKey(rp[i]) != NameKey(pp[i]) {
			return false
		}
	}
	return true
}

func splitPath(p string) []string {
	vol := filepath.VolumeName(p)
	parts := []string{vol}
	for _, s := range strings.Split(p[len(vol):], string(filepath.Separator)) {
		if s != "" {
			parts = append(parts, s)
		}
	}
	return parts
}

// Roots are the checked, symlink-resolved source and destination folders.
type Roots struct {
	Source string
	Dest   string
}

// ErrOverlap is returned when the source and destination are the same folder
// or one is inside the other.
var ErrOverlap = errors.New("source and destination overlap")

// CheckRoots validates the source and destination folders. The source must be
// an existing folder. The destination may not exist yet. They must not be the
// same folder or nested inside each other, after resolving symlinks.
func CheckRoots(source, dest string) (Roots, error) {
	if source == "" || dest == "" {
		return Roots{}, errors.New("source and destination are both required")
	}
	src, err := ResolveExisting(source)
	if err != nil {
		return Roots{}, fmt.Errorf("source: %w", err)
	}
	srcInfo, err := os.Stat(src)
	if err != nil {
		return Roots{}, fmt.Errorf("source: %w", err)
	}
	if !srcInfo.IsDir() {
		return Roots{}, fmt.Errorf("source %s is not a folder", src)
	}
	dst, err := ResolveExisting(dest)
	if err != nil {
		return Roots{}, fmt.Errorf("destination: %w", err)
	}
	dstInfo, dstErr := os.Stat(dst)
	if dstErr == nil && !dstInfo.IsDir() {
		return Roots{}, fmt.Errorf("destination %s is not a folder", dst)
	}
	overlap := func() error {
		return fmt.Errorf("%w: %s and %s", ErrOverlap, src, dst)
	}
	if withinOrSameFold(src, dst) || withinOrSameFold(dst, src) {
		return Roots{}, overlap()
	}
	// Identity checks catch aliases the string check cannot see, such as
	// bind mounts or differently spelled paths to the same folder.
	for anc := dst; ; {
		if fi, err := os.Stat(anc); err == nil && os.SameFile(fi, srcInfo) {
			return Roots{}, overlap()
		}
		parent := filepath.Dir(anc)
		if parent == anc {
			break
		}
		anc = parent
	}
	if dstErr == nil {
		for anc := src; ; {
			if fi, err := os.Stat(anc); err == nil && os.SameFile(fi, dstInfo) {
				return Roots{}, overlap()
			}
			parent := filepath.Dir(anc)
			if parent == anc {
				break
			}
			anc = parent
		}
	}
	return Roots{Source: src, Dest: dst}, nil
}
