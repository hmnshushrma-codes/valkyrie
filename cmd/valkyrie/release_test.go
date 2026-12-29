//go:build !e2e

package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/server"
)

// A release build keeps serving when stdin closes (for example
// `valkyrie serve < /dev/null &`). Only e2e builds stop on EOF.
func TestReleaseServeIgnoresStdinEOF(t *testing.T) {
	if serveHooks.stopOnStdinEOF {
		t.Fatal("stopOnStdinEOF is set in a release build")
	}
	_, _, base := setup(t)
	serveHooks.openBrowser = func(string) error { return nil }
	serveHooks.configure = func(c *server.Config) { c.DrivesRoot = base }
	t.Cleanup(func() { serveHooks.openBrowser, serveHooks.configure = openBrowser, nil })
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	var out syncBuf
	go func() { done <- run(ctx, []string{"serve", "--no-open"}, strings.NewReader(""), &out, &out) }()
	select {
	case code := <-done:
		t.Fatalf("serve stopped when stdin closed (exit %d):\n%s", code, out.String())
	case <-time.After(700 * time.Millisecond):
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not stop")
	}
}

// The built release binary contains none of the e2e-only settings, and
// the e2e binary does (so the check can fail).
func TestReleaseBinaryHasNoE2ESwitches(t *testing.T) {
	if testing.Short() {
		t.Skip("builds two binaries")
	}
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("go not in PATH")
	}
	dir := t.TempDir()
	build := func(name string, tags ...string) []byte {
		out := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			out += ".exe"
		}
		args := append([]string{"build", "-trimpath", "-o", out}, tags...)
		cmd := exec.Command(goBin, append(args, ".")...)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build %v: %v\n%s", tags, err, b)
		}
		b, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	markers := []string{"VALKYRIE_E2E_DRIVES", "VALKYRIE_E2E_FILE_DELAY"}
	release := build("release")
	for _, m := range markers {
		if bytes.Contains(release, []byte(m)) {
			t.Errorf("release binary contains %s", m)
		}
	}
	e2e := build("e2e", "-tags", "e2e")
	for _, m := range markers {
		if !bytes.Contains(e2e, []byte(m)) {
			t.Errorf("e2e binary lacks %s; this check would not catch a leak", m)
		}
	}
}

func TestVersion(t *testing.T) {
	code, out, _ := runCLI("--version")
	if code != 0 || !strings.HasPrefix(out, "valkyrie dev (") {
		t.Fatalf("%d %q", code, out)
	}
}
