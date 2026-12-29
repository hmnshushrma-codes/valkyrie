//go:build !windows

package server

import (
	"fmt"
	"os"
	"syscall"
)

// createOwnerOnly creates the file readable by the current user only,
// checks that the file system really keeps those permissions (FAT and
// exFAT do not), and only then writes the token.
func createOwnerOnly(path string, data []byte) (err error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(path)
		}
	}()
	// The umask can only remove bits, but set the mode explicitly anyway.
	if err := f.Chmod(0o600); err != nil {
		return err
	}
	if err := checkOwnerOnly(f); err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		return err
	}
	return f.Close()
}

func checkOwnerOnly(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		return fmt.Errorf("%w: the file has mode %o, not 600 (FAT and exFAT drives keep no permissions)", ErrNotOwnerOnly, perm)
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Geteuid() {
		return fmt.Errorf("%w: the file is owned by user %d, not you", ErrNotOwnerOnly, st.Uid)
	}
	return nil
}
