package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hmnshushrma-codes/valkyrie/internal/plan"
)

func setup(t *testing.T) (src, dst, base string) {
	base = t.TempDir()
	t.Setenv("VALKYRIE_HOME", filepath.Join(base, "home"))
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
	if !strings.Contains(list, "2 copied") {
		t.Fatalf("list: %s", list)
	}
	if code, stdout, stderr := runCLI("undo", "--run", id, "--yes"); code != 0 || !strings.Contains(stdout, "Removed: 2 files") {
		t.Fatalf("undo: %s %s", stdout, stderr)
	}
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Fatal("undo left the destination folder")
	}
	// An undone run reads "undone", never "0 copied", in both lists.
	_, list, _ = runCLI("undo")
	_, mem, _ := runCLI("memory")
	for name, out := range map[string]string{"undo": list, "memory": mem} {
		if !strings.Contains(out, id+"  undone") || strings.Contains(out, "0 copied") {
			t.Errorf("%s list after undo:\n%s", name, out)
		}
	}
}

func TestMemoryLearnListForget(t *testing.T) {
	src, dst, base := setup(t)
	if err := os.WriteFile(filepath.Join(src, "IMG_1.cr3"), []byte("raw"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Not confirmed: nothing saved.
	if code, _, _ := runCLI("memory", "learn", "--name", "IMG_1.cr3", "--category", "Raw"); code == 0 {
		t.Fatal("saved without confirmation")
	}
	_, out, _ := runCLI("memory")
	if !strings.Contains(out, "Learned rules:\n  none") {
		t.Fatalf("memory: %s", out)
	}
	if code, out, errs := runCLI("memory", "learn", "--name", "IMG_1.cr3", "--category", "Raw", "--yes"); code != 0 || !strings.Contains(out, "learned rule 1") {
		t.Fatalf("learn: %s %s", out, errs)
	}
	m := filepath.Join(base, "m.csv")
	if code, _, errs := runCLI("scan", "--source", src, "--dest", dst, "--out", m); code != 0 {
		t.Fatal(errs)
	}
	rows, _ := plan.ReadFile(m)
	found := false
	for _, r := range rows {
		if strings.HasSuffix(r.Source, "IMG_1.cr3") {
			found = strings.Contains(r.Destination, filepath.Join("Raw", "")) && strings.Contains(r.Reason, "Raw by learned rule 1 (ext cr3)")
		}
	}
	if !found {
		t.Fatalf("learned rule not applied: %+v", rows)
	}
	_, out, _ = runCLI("memory")
	if !strings.Contains(out, ".cr3 files -> Raw") || !strings.Contains(out, ".cr3    Raw          rule") {
		t.Fatalf("memory: %s", out)
	}
	if code, out, errs := runCLI("memory", "forget", "--rule", "1", "--yes"); code != 0 || !strings.Contains(out, "Forgot") {
		t.Fatalf("forget: %s %s", out, errs)
	}
	if code, _, errs := runCLI("memory", "forget", "--rule", "1", "--yes"); code == 0 || !strings.Contains(errs, "no learned rule") {
		t.Fatalf("forget twice: %s", errs)
	}
}

func TestCorruptMemoryStopsScan(t *testing.T) {
	src, dst, base := setup(t)
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(home, "muninn.db")
	junk := []byte(strings.Repeat("garbage", 1000))
	if err := os.WriteFile(db, junk, 0o600); err != nil {
		t.Fatal(err)
	}
	m := filepath.Join(base, "m.csv")
	code, _, errs := runCLI("scan", "--source", src, "--dest", dst, "--out", m)
	if code == 0 || !strings.Contains(errs, "damaged") {
		t.Fatalf("exit %d: %s", code, errs)
	}
	if _, err := os.Stat(m); !os.IsNotExist(err) {
		t.Fatal("manifest written despite a damaged memory")
	}
	if b, _ := os.ReadFile(db); string(b) != string(junk) {
		t.Fatal("damaged database was changed")
	}
}

func TestScanUsesHomeRulesFile(t *testing.T) {
	src, dst, base := setup(t)
	home := filepath.Join(base, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	scanTo := func(name string, extra ...string) (int, string, []plan.Entry) {
		out := filepath.Join(base, name)
		args := append([]string{"scan", "--source", src, "--dest", dst, "--out", out}, extra...)
		code, _, errs := runCLI(args...)
		rows, _ := plan.ReadFile(out)
		return code, errs, rows
	}
	dest := func(rows []plan.Entry, suffix string) string {
		for _, r := range rows {
			if strings.HasSuffix(r.Source, suffix) {
				return r.Destination
			}
		}
		return ""
	}
	// Missing file: built-in defaults ({category}/{year}/{month}).
	code, errs, rows := scanTo("a.csv")
	if code != 0 || !strings.Contains(dest(rows, "a.txt"), filepath.Join("Documents", "")) {
		t.Fatalf("defaults: %d %s %v", code, errs, rows)
	}
	// Present file: used.
	if err := os.WriteFile(filepath.Join(home, "rules.yaml"), []byte("pattern: \"{year}/{month}/{category}\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, rows = scanTo("b.csv")
	if d := dest(rows, "a.txt"); !strings.HasSuffix(filepath.Dir(d), "Documents") || strings.Contains(d, filepath.Join("Documents", "20")) {
		t.Fatalf("home rules not used: %s", d)
	}
	// --rules overrides it.
	override := filepath.Join(base, "other.yaml")
	if err := os.WriteFile(override, []byte("pattern: \"{category}\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, rows = scanTo("c.csv", "--rules", override)
	if d := dest(rows, "a.txt"); filepath.Base(filepath.Dir(d)) != "Documents" || strings.Contains(d, "20") && strings.Contains(filepath.Dir(d), string(filepath.Separator)+"20") {
		t.Fatalf("--rules not used: %s", d)
	}
	// Invalid file: stops.
	if err := os.WriteFile(filepath.Join(home, "rules.yaml"), []byte("pattern: nope\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if code, errs, _ := scanTo("d.csv"); code == 0 || !strings.Contains(errs, "pattern") {
		t.Fatalf("invalid rules accepted: %d %s", code, errs)
	}
}
