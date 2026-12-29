// Package repo_test checks the repository itself.
package repo_test

import (
	"bytes"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// No file that git would commit may contain the home folder of whoever runs
// the tests. Generated paths (temp folders, test output) must stay out.
func TestNoHomePathInRepo(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || len(home) < 6 {
		t.Skip("no usable home folder")
	}
	out, err := exec.Command("git", "ls-files", "--cached", "--others", "--exclude-standard", "-z").Output()
	if err != nil {
		t.Skip("not a git checkout")
	}
	needles := [][]byte{[]byte(home), []byte(strings.ReplaceAll(home, `\`, `\\`))}
	for _, name := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		if name == "" || name == "handoff.txt" { // the owner's private notes, never committed
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			continue // deleted in the working tree
		}
		for _, n := range needles {
			if bytes.Contains(data, n) {
				t.Errorf("%s contains the home folder path", name)
				break
			}
		}
	}
}

// Nothing inside a source folder may be git-ignored, except the built UI.
// A too-broad ignore rule once kept part of the API collection out of git,
// so CI saw files the developer's machine had.
func TestNoIgnoredSources(t *testing.T) {
	out, err := exec.Command("git", "ls-files", "--others", "--ignored", "--exclude-standard",
		"--", "api", "cmd", "internal", "tools", "site", "web/src", "web/e2e", "web/public").Output()
	if err != nil {
		t.Skip("not a git checkout")
	}
	for _, f := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if f != "" && !strings.HasPrefix(f, "internal/webui/dist/") {
			t.Errorf("ignored by .gitignore but inside the sources: %s", f)
		}
	}
}
