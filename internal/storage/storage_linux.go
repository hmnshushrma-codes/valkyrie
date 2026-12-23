package storage

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// renameat2 with RENAME_NOREPLACE is atomic in the kernel. ext4, xfs, btrfs,
// tmpfs, vfat (FAT32), exfat and ntfs3 support it. Some FUSE and network file
// systems return EINVAL; that is reported as ErrUnsupported.
func renameNoReplace(oldpath, newpath string) error {
	err := unix.Renameat2(unix.AT_FDCWD, oldpath, unix.AT_FDCWD, newpath, unix.RENAME_NOREPLACE)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, unix.EEXIST):
		return fmt.Errorf("%s: %w", newpath, ErrExist)
	case errors.Is(err, unix.EINVAL), errors.Is(err, unix.ENOSYS), errors.Is(err, unix.EOPNOTSUPP):
		return fmt.Errorf("%s: %w", newpath, ErrUnsupported)
	}
	return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: err}
}

var linuxFS = map[int64]string{
	0x4d44:     "fat",
	0x2011bab0: "exfat",
	0xef53:     "ext4",
	0x9123683e: "btrfs",
	0x58465342: "xfs",
	0x01021994: "tmpfs",
	0x65735546: "fuse",
	0x5346544e: "ntfs",
	0x7366746e: "ntfs",
	0x6969:     "nfs",
	0xff534d42: "cifs",
	0xfe534d42: "smb2",
	0x794c7630: "overlayfs",
	0x2fc12fc1: "zfs",
	0xf2f52010: "f2fs",
}

func volume(p string) (Volume, error) {
	var st unix.Statfs_t
	if err := unix.Statfs(p, &st); err != nil {
		return Volume{}, &os.PathError{Op: "statfs", Path: p, Err: err}
	}
	name, ok := linuxFS[int64(st.Type)]
	if !ok {
		name = fmt.Sprintf("0x%x", st.Type)
	}
	return Volume{FSType: name, Free: st.Bavail * uint64(st.Bsize)}, nil
}
