// Package drives lists the places a user may want to sort from or to:
// their home folder and mounted drives. It only reads folder names.
package drives

import (
	"os"
	"path/filepath"
	"sort"

	"github.com/hmnshushrma-codes/valkyrie/internal/storage"
)

// Drive is one entry in the list.
type Drive struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	FSType string `json:"fs_type,omitempty"`
	Free   uint64 `json:"free_bytes,omitempty"`
}

// List returns the home folder and mounted drives. If root is set, only its
// sub-folders are listed instead of the real drives; tests use this so they
// never touch real drives.
func List(root string) ([]Drive, error) {
	var out []Drive
	if root != "" {
		entries, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.IsDir() {
				out = append(out, describe(e.Name(), filepath.Join(root, e.Name())))
			}
		}
		return out, nil
	}
	if home, err := os.UserHomeDir(); err == nil {
		out = append(out, describe("Home", home))
	}
	for _, p := range mounts() {
		out = append(out, describe(filepath.Base(p), p))
	}
	sort.SliceStable(out[min(1, len(out)):], func(i, j int) bool {
		rest := out[min(1, len(out)):]
		return rest[i].Name < rest[j].Name
	})
	return out, nil
}

func describe(name, p string) Drive {
	d := Drive{Name: name, Path: p}
	if v, err := (storage.Local{}).Volume(p); err == nil {
		d.FSType, d.Free = v.FSType, v.Free
	}
	return d
}

// dirsIn lists the folders directly inside each parent, skipping symlinks
// (such as the /Volumes entry that points back at the startup disk).
func dirsIn(parents ...string) []string {
	var out []string
	for _, parent := range parents {
		entries, err := os.ReadDir(parent)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && e.Type()&os.ModeSymlink == 0 {
				out = append(out, filepath.Join(parent, e.Name()))
			}
		}
	}
	return out
}
