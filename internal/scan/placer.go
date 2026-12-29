package scan

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/hmnshushrma-codes/valkyrie/internal/pathsafe"
)

const maxVariants = 10000

// variant returns name, or "name (n).ext" for n > 1.
func variant(stem, ext string, n int) string {
	if n <= 1 {
		return stem + ext
	}
	return fmt.Sprintf("%s (%d)%s", stem, n, ext)
}

// placer tracks which destination names are taken, on disk or by this plan.
// Names are compared case-insensitively, as on macOS and Windows.
type placer struct {
	dest    string
	listing map[string]map[string]string // folder key -> name key -> name on disk
	claimed map[string]map[string]bool   // folder key -> name key
	hashes  map[string]string            // path -> hash, for destination files we read
}

func newPlacer(dest string) *placer {
	return &placer{
		dest:    dest,
		listing: make(map[string]map[string]string),
		claimed: make(map[string]map[string]bool),
		hashes:  make(map[string]string),
	}
}

func dirKey(dir string) string {
	parts := strings.Split(dir, "/")
	for i, p := range parts {
		parts[i] = pathsafe.NameKey(p)
	}
	return strings.Join(parts, "/")
}

func (p *placer) abs(dir string) string { return filepath.Join(p.dest, filepath.FromSlash(dir)) }

// list returns the names already in a destination folder. Only the folder
// listing is read.
func (p *placer) list(dir string) map[string]string {
	k := dirKey(dir)
	if l, ok := p.listing[k]; ok {
		return l
	}
	l := make(map[string]string)
	if entries, err := os.ReadDir(p.abs(dir)); err == nil {
		for _, e := range entries {
			l[pathsafe.NameKey(e.Name())] = e.Name()
		}
	}
	p.listing[k] = l
	return l
}

func (p *placer) free(dir, name string) bool {
	nk := pathsafe.NameKey(name)
	if p.claimed[dirKey(dir)][nk] {
		return false
	}
	_, onDisk := p.list(dir)[nk]
	return !onDisk
}

func (p *placer) claim(dir, name string) {
	k := dirKey(dir)
	if p.claimed[k] == nil {
		p.claimed[k] = make(map[string]bool)
	}
	p.claimed[k][pathsafe.NameKey(name)] = true
}

// identical looks for a file with the same content as f at stem+ext or a
// numbered variant of it in dir. Sizes are compared before hashes.
func (p *placer) identical(dir, stem, ext string, f *file) (string, bool) {
	sk, ek := pathsafe.NameKey(stem), pathsafe.NameKey(ext)
	for key, name := range p.list(dir) {
		if !isVariant(key, sk, ek) {
			continue
		}
		if p.matches(filepath.Join(p.abs(dir), name), f) {
			return name, true
		}
	}
	return "", false
}

// isVariant reports whether key is stem+ext or "stem (n)"+ext, all as name keys.
func isVariant(key, stem, ext string) bool {
	if !strings.HasPrefix(key, stem) || !strings.HasSuffix(key, ext) || len(key) < len(stem)+len(ext) {
		return false
	}
	mid := key[len(stem) : len(key)-len(ext)]
	if mid == "" {
		return true
	}
	if len(mid) < 4 || !strings.HasPrefix(mid, " (") || !strings.HasSuffix(mid, ")") {
		return false
	}
	digits := mid[2 : len(mid)-1]
	for _, c := range digits {
		if c < '0' || c > '9' {
			return false
		}
	}
	return digits[0] != '0'
}

// matches reports whether the regular file at path has f's size and hash.
func (p *placer) matches(path string, f *file) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() != f.size {
		return false
	}
	h, ok := p.hashes[path]
	if !ok {
		h, err = hashFile(context.Background(), path)
		if err != nil {
			return false
		}
		p.hashes[path] = h
	}
	return h == f.hash
}
