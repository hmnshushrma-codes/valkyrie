package storage

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// MoveFileEx without MOVEFILE_REPLACE_EXISTING fails if the target exists.
// The check is made by the file-system driver, so it holds on NTFS, FAT32
// and exFAT alike. (os.Rename on Windows does replace, so it is not used.)
func renameNoReplace(oldpath, newpath string) error {
	from, err := windows.UTF16PtrFromString(oldpath)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(newpath)
	if err != nil {
		return err
	}
	err = windows.MoveFileEx(from, to, 0)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, windows.ERROR_ALREADY_EXISTS), errors.Is(err, windows.ERROR_FILE_EXISTS):
		return fmt.Errorf("%s: %w", newpath, ErrExist)
	case errors.Is(err, windows.ERROR_NOT_SUPPORTED), errors.Is(err, windows.ERROR_INVALID_FUNCTION):
		return fmt.Errorf("%s: %w", newpath, ErrUnsupported)
	}
	return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
}

func volume(p string) (Volume, error) {
	p16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return Volume{}, err
	}
	var v Volume
	var avail, total, free uint64
	if err := windows.GetDiskFreeSpaceEx(p16, &avail, &total, &free); err != nil {
		return Volume{}, &os.PathError{Op: "GetDiskFreeSpaceEx", Path: p, Err: err}
	}
	v.Free = avail
	root := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(p16, &root[0], uint32(len(root))); err != nil {
		return v, nil
	}
	name := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumeInformation(&root[0], nil, 0, nil, nil, nil, &name[0], uint32(len(name))); err != nil {
		return v, nil
	}
	v.FSType = windows.UTF16ToString(name)
	if v.FSType == "FAT32" || v.FSType == "FAT" {
		v.FSType = "fat"
	}
	return v, nil
}

// Windows cannot flush a folder handle; renames are journaled by NTFS.
func syncDir(string) error { return nil }
