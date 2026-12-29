// Package storage wraps the file-system operations whose safety depends on
// the platform: renaming without replacing, free space and file-system type.
// Only a local implementation exists in v1.
package storage

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

var (
	// ErrExist means the target of a no-replace rename already exists.
	// Nothing was changed.
	ErrExist = errors.New("target already exists")
	// ErrUnsupported means the file system cannot rename without replacing.
	// Nothing was changed. Callers must use another safe method.
	ErrUnsupported = errors.New("file system cannot rename without replacing")
)

// Volume describes the file system holding a path.
type Volume struct {
	FSType string // lower case, for example "apfs", "ext4", "ntfs", "fat", "exfat"
	Free   uint64 // bytes available to this user
}

// normalizeFSType turns a Windows file system name ("NTFS", "FAT32",
// "exFAT") into the lower-case names used on every platform.
func normalizeFSType(name string) string {
	n := strings.ToLower(name)
	if n == "fat32" || n == "fat" || n == "fat16" || n == "fat12" {
		return "fat"
	}
	return n
}

// HasNoPermissions reports whether the file system stores no owner or
// permissions (FAT and exFAT). Modes seen there come from mount options.
func (v Volume) HasNoPermissions() bool { return v.IsFAT() || v.FSType == "exfat" }

// IsFAT reports whether files are limited to 4 GiB - 1 byte.
func (v Volume) IsFAT() bool {
	switch v.FSType {
	case "fat", "fat32", "fat16", "fat12", "msdos", "vfat":
		return true
	}
	return false
}

// FATMaxFile is the largest file FAT32 can store.
const FATMaxFile = 1<<32 - 1

// Storage is the set of file-system operations Valkyrie relies on.
type Storage interface {
	// RenameNoReplace renames oldpath to newpath only if newpath does not
	// exist, atomically. It returns ErrExist or ErrUnsupported (wrapped)
	// without changing anything when it cannot.
	RenameNoReplace(oldpath, newpath string) error
	// Volume reports on the file system holding path, or its nearest
	// existing parent.
	Volume(path string) (Volume, error)
	// SyncDir makes a folder's entries durable, where the platform allows.
	SyncDir(dir string) error
}

// Local is the Storage for local disks and attached drives.
type Local struct{}

// RenameNoReplace implements Storage.
func (Local) RenameNoReplace(oldpath, newpath string) error {
	return renameNoReplace(oldpath, newpath)
}

// Volume implements Storage.
func (Local) Volume(path string) (Volume, error) {
	p, err := existingAncestor(path)
	if err != nil {
		return Volume{}, err
	}
	v, err := volume(p)
	v.FSType = strings.ToLower(v.FSType)
	return v, err
}

// SyncDir implements Storage.
func (Local) SyncDir(dir string) error { return syncDir(dir) }

func existingAncestor(p string) (string, error) {
	p, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", os.ErrNotExist
		}
		p = parent
	}
}
