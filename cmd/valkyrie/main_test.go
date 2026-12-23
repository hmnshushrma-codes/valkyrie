package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/valkyrie-sorter/valkyrie/internal/plan"
)

func setup(t *testing.T) (src, dst, base string) {
	base = t.TempDir()
	src = filepath.Join(base, "src")
	dst = filepath.Join(base, "dst")
	if err := os.MkdirAll(filepath.Join(src, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"a.txt": "a", "sub/b.jpg": "b", "sub/a copy.txt": "a"} {
		if err := os.WriteFile(filepath.Join(src, filepath.FromSlash(name)), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return src, dst, base
}

func runCLI(args ...string) (int, string, string) {
	var out, errb bytes.Buffer
	code := run(context.Background(), args, strings.NewReader(""), &out, &errb)
	return code, out.String(), errb.String()
}

func TestScanWritesManifest(t *testing.T) {
	src, dst, base := setup(t)
	out := filepath.Join(base, "m.csv")
	code, stdout, stderr := runCLI("scan", "--source", src, "--dest", dst, "--out", out)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "To copy:     2 files") || !strings.Contains(stdout, "To skip:     1") {
		t.Fatalf("unexpected summary:\n%s", stdout)
	}
	rows, err := plan.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("got %d rows", len(rows))
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("scan created the destination folder")
	}
	// A second scan must not replace the manifest.
	if code, _, stderr := runCLI("scan", "--source", src, "--dest", dst, "--out", out); code == 0 || !strings.Contains(stderr, "already exists") {
		t.Fatalf("manifest overwritten: exit %d %s", code, stderr)
	}
}

func TestScanRefusesManifestInSource(t *testing.T) {
	src, dst, _ := setup(t)
	out := filepath.Join(src, "m.csv")
	if code, _, stderr := runCLI("scan", "--source", src, "--dest", dst, "--out", out); code == 0 || !strings.Contains(stderr, "inside the source") {
		t.Fatalf("exit %d %s", code, stderr)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("manifest written into source")
	}
}

func TestScanRefusesOverlap(t *testing.T) {
	src, _, base := setup(t)
	if code, _, stderr := runCLI("scan", "--source", src, "--dest", filepath.Join(src, "out"), "--out", filepath.Join(base, "m.csv")); code == 0 || !strings.Contains(stderr, "overlap") {
		t.Fatalf("exit %d %s", code, stderr)
	}
}

func TestScanBadRules(t *testing.T) {
	src, dst, base := setup(t)
	rf := filepath.Join(base, "r.yaml")
	if err := os.WriteFile(rf, []byte("pattern: nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := runCLI("scan", "--source", src, "--dest", dst, "--rules", rf, "--out", filepath.Join(base, "m.csv")); code == 0 || !strings.Contains(stderr, "pattern") {
		t.Fatalf("exit %d %s", code, stderr)
	}
}

func TestUsage(t *testing.T) {
	if code, _, _ := runCLI(); code != 2 {
		t.Fatal("no args should exit 2")
	}
	if code, _, _ := runCLI("frobnicate"); code != 2 {
		t.Fatal("unknown command should exit 2")
	}
}

func TestApplyAndUndoCLI(t *testing.T) {
	src, dst, base := setup(t)
	t.Setenv("VALKYRIE_HOME", filepath.Join(base, "home"))
	out := filepath.Join(base, "m.csv")
	if code, _, stderr := runCLI("scan", "--source", src, "--dest", dst, "--out", out); code != 0 {
		t.Fatal(stderr)
	}
	// Without --yes and no "yes" typed, nothing happens.
	if code, _, _ := runCLI("apply", "--manifest", out, "--source", src, "--dest", dst); code == 0 {
		t.Fatal("applied without confirmation")
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("destination created without confirmation")
	}
	code, stdout, stderr := runCLI("apply", "--manifest", out, "--source", src, "--dest", dst, "--yes")
	if code != 0 {
		t.Fatalf("apply: %s %s", stdout, stderr)
	}
	if !strings.Contains(stdout, "Copied:  2") {
		t.Fatalf("summary: %s", stdout)
	}
	_, list, _ := runCLI("undo")
	id := strings.Fields(list)[0]
	if !strings.Contains(list, "finished") {
		t.Fatalf("list: %s", list)
	}
	if code, stdout, stderr := runCLI("undo", "--run", id, "--yes"); code != 0 || !strings.Contains(stdout, "Removed: 2 files") {
		t.Fatalf("undo: %s %s", stdout, stderr)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("undo left the destination folder")
	}
}
