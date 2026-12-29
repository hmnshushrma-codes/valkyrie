package storage

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestRenameNoReplace(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a")
	b := filepath.Join(dir, "b")
	if err := os.WriteFile(a, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(b, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := Local{}.RenameNoReplace(a, b)
	if errors.Is(err, ErrUnsupported) {
		t.Skip("this file system has no no-replace rename; the exclusive-create path is tested in apply")
	}
	if !errors.Is(err, ErrExist) {
		t.Fatalf("expected ErrExist, got %v", err)
	}
	if got, _ := os.ReadFile(b); string(got) != "existing" {
		t.Fatal("existing file was replaced")
	}
	if got, _ := os.ReadFile(a); string(got) != "new" {
		t.Fatal("source of the rename changed")
	}
	c := filepath.Join(dir, "c")
	if err := (Local{}).RenameNoReplace(a, c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(a); !os.IsNotExist(err) {
		t.Fatal("old name still exists")
	}
	if got, _ := os.ReadFile(c); string(got) != "new" {
		t.Fatal("content lost")
	}
}

func TestVolume(t *testing.T) {
	v, err := Local{}.Volume(filepath.Join(t.TempDir(), "not", "yet"))
	if err != nil {
		t.Fatal(err)
	}
	if v.Free == 0 {
		t.Fatal("no free space reported")
	}
	if v.FSType == "" {
		t.Fatal("no file-system type")
	}
	t.Logf("temp folder is on %s with %d bytes free", v.FSType, v.Free)
}

func TestNormalizeFSType(t *testing.T) {
	for in, want := range map[string]string{"NTFS": "ntfs", "FAT32": "fat", "FAT": "fat", "exFAT": "exfat", "ReFS": "refs"} {
		if got := normalizeFSType(in); got != want {
			t.Errorf("%s: got %s, want %s", in, got, want)
		}
	}
	if !(Volume{FSType: normalizeFSType("exFAT")}).HasNoPermissions() || !(Volume{FSType: "fat"}).HasNoPermissions() || (Volume{FSType: "ntfs"}).HasNoPermissions() {
		t.Error("HasNoPermissions")
	}
}

func TestIsFAT(t *testing.T) {
	for _, n := range []string{"fat", "msdos", "vfat", "fat32"} {
		if !(Volume{FSType: n}).IsFAT() {
			t.Errorf("%s should be FAT", n)
		}
	}
	for _, n := range []string{"exfat", "apfs", "ntfs", ""} {
		if (Volume{FSType: n}).IsFAT() {
			t.Errorf("%s should not be FAT", n)
		}
	}
}
