package storage

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// renamex_np with RENAME_EXCL is atomic on APFS and HFS+. File systems that
// cannot honour it return ENOTSUP, reported as ErrUnsupported.
func renameNoReplace(oldpath, newpath string) error {
	err := unix.RenamexNp(oldpath, newpath, unix.RENAME_EXCL)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.EEXIST):
		return fmt.Errorf("%s: %w", newpath, ErrExist)
	case errors.Is(err, unix.ENOTSUP), errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS):
		return fmt.Errorf("%s: %w", newpath, ErrUnsupported)
	}
	return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
}

func volume(p string) (Volume, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(p, &st); err != nil {
		return Volume{}, &os.PathError{Op: "statfs", Path: p, Err: err}
	}
	name := string(bytes.TrimRight(st.Fstypename[:], "\x00"))
	if name == "msdos" {
		name = "fat"
	}
	return Volume{FSType: name, Free: st.Bavail * uint64(st.Bsize)}, nil
}
