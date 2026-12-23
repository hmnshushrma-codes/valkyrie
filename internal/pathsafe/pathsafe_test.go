package pathsafe

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func mkdir(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCheckRootsOK(t *testing.T) {
	base := t.TempDir()
	src := mkdir(t, filepath.Join(base, "src"))
	r, err := CheckRoots(src, filepath.Join(base, "dst", "not", "yet"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(r.Dest, filepath.Join("dst", "not", "yet")) {
		t.Fatalf("unexpected dest %s", r.Dest)
	}
}

func TestCheckRootsOverlap(t *testing.T) {
	base := t.TempDir()
	src := mkdir(t, filepath.Join(base, "src"))
	other := mkdir(t, filepath.Join(base, "other"))
	cases := map[string][2]string{
		"same":           {src, src},
		"dest in source": {src, filepath.Join(src, "sorted")},
		"source in dest": {src, base},
		"dot-dot path":   {src, filepath.Join(other, "..", "src", "x")},
		"different case": {src, filepath.Join(base, "SRC", "x")},
		"trailing slash": {src + string(filepath.Separator), src},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := CheckRoots(c[0], c[1]); !errors.Is(err, ErrOverlap) {
				t.Fatalf("expected overlap error, got %v", err)
			}
		})
	}
}

func TestCheckRootsSymlinkAlias(t *testing.T) {
	base := t.TempDir()
	src := mkdir(t, filepath.Join(base, "src"))
	link := filepath.Join(base, "alias")
	if err := os.Symlink(src, link); err != nil {
		t.Skip("symlinks not available:", err)
	}
	if _, err := CheckRoots(src, filepath.Join(link, "out")); !errors.Is(err, ErrOverlap) {
		t.Fatalf("dest through symlink into source: got %v", err)
	}
	if _, err := CheckRoots(link, filepath.Join(src, "out")); !errors.Is(err, ErrOverlap) {
		t.Fatalf("source through symlink: got %v", err)
	}
}

func TestCheckRootsBadInput(t *testing.T) {
	base := t.TempDir()
	file := filepath.Join(base, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CheckRoots(filepath.Join(base, "missing"), filepath.Join(base, "d")); err == nil {
		t.Fatal("missing source accepted")
	}
	if _, err := CheckRoots(file, filepath.Join(base, "d")); err == nil {
		t.Fatal("file as source accepted")
	}
	if _, err := CheckRoots(mkdir(t, filepath.Join(base, "s")), file); err == nil {
		t.Fatal("file as destination accepted")
	}
}

func TestWithin(t *testing.T) {
	root := filepath.Join(t.TempDir(), "root")
	yes := []string{filepath.Join(root, "a"), filepath.Join(root, "a", "b")}
	no := []string{root, filepath.Join(root, "..", "x"), root + "x", "relative", filepath.Join(root, "a", "..", "..", "b")}
	for _, p := range yes {
		if !Within(root, p) {
			t.Errorf("%s should be within %s", p, root)
		}
	}
	for _, p := range no {
		if Within(root, p) {
			t.Errorf("%s should not be within %s", p, root)
		}
	}
	if runtime.GOOS == "windows" && Within(`C:\root`, `D:\root\a`) {
		t.Error("different volume accepted")
	}
}

func TestNameKey(t *testing.T) {
	pairs := [][2]string{
		{"Photo.JPG", "photo.jpg"},
		{"caf\u00e9.txt", "cafe\u0301.TXT"}, // NFC vs NFD
		{"STRASSE", "strasse"},
	}
	for _, p := range pairs {
		if !SameName(p[0], p[1]) {
			t.Errorf("%q and %q should clash", p[0], p[1])
		}
	}
	if SameName("a.txt", "b.txt") {
		t.Error("different names clash")
	}
}
