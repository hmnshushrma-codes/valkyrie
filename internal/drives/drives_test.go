package drives

import (
	"os"
	"path/filepath"
	"testing"
)

// Only a temporary root is listed; the real drives are never read.
func TestListWithRoot(t *testing.T) {
	root := t.TempDir()
	for _, n := range []string{"USB", "Camera"} {
		if err := os.Mkdir(filepath.Join(root, n), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "file.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := List(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Name != "Camera" || got[1].Name != "USB" || got[0].Free == 0 {
		t.Fatalf("got %+v", got)
	}
	if _, err := List(filepath.Join(root, "missing")); err == nil {
		t.Fatal("missing root accepted")
	}
}
