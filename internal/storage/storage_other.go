//go:build unix && !linux && !darwin

package storage

import "fmt"

// Other Unix systems get no atomic no-replace rename. Callers fall back to
// creating the destination with O_EXCL, which is atomic on local disks.
func renameNoReplace(oldpath, newpath string) error {
	return fmt.Errorf("%s: %w", newpath, ErrUnsupported)
}

func volume(p string) (Volume, error) {
	return Volume{FSType: "unknown", Free: ^uint64(0)}, nil
}
