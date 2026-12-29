package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/server"
)

type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitFor(t *testing.T, b *syncBuf, re *regexp.Regexp, n int) []string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if m := re.FindAllString(b.String(), -1); len(m) >= n {
			return m
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("output did not show %d of %s:\n%s", n, re, b.String())
	return nil
}

// serve opens one link, prints a fresh one per Enter (never opening it),
// writes the token file and removes it on Ctrl-C.
func TestServeLinksAndTokenFile(t *testing.T) {
	_, _, base := setup(t)
	opened := make(chan string, 4)
	serveHooks.openBrowser = func(u string) error { opened <- u; return nil }
	serveHooks.configure = func(c *server.Config) { c.DrivesRoot = base }
	var srv *server.Server
	ready := make(chan struct{})
	serveHooks.started = func(s *server.Server) { srv = s; close(ready) }
	t.Cleanup(func() { serveHooks.openBrowser, serveHooks.configure, serveHooks.started = openBrowser, nil, nil })

	tokenFile := filepath.Join(base, "dev"+server.TokenFileSuffix)
	stdinR, stdinW := io.Pipe()
	var out, errb syncBuf
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int)
	go func() { done <- run(ctx, []string{"serve", "--token-file", tokenFile}, stdinR, &out, &errb) }()
	<-ready

	link := regexp.MustCompile(`http://127\.0\.0\.1:\d+/#code=[\w-]+`)
	first := <-opened
	if !link.MatchString(first) {
		t.Fatalf("opened %q", first)
	}
	b, err := os.ReadFile(tokenFile)
	if err != nil || strings.TrimSpace(string(b)) != srv.Token() {
		t.Fatalf("token file: %v %q", err, b)
	}
	stdinW.Write([]byte("\n"))
	stdinW.Write([]byte("\n"))
	links := waitFor(t, &out, regexp.MustCompile(`New link[^\n]*\n\s+http://\S+`), 2)
	if links[0] == links[1] {
		t.Fatal("Enter printed the same link twice")
	}
	select {
	case u := <-opened:
		t.Fatalf("a printed link was opened: %s", u)
	default:
	}
	cancel() // Ctrl-C
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d: %s", code, errb.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("serve did not stop")
	}
	stdinW.Close()
	if _, err := os.Stat(tokenFile); !os.IsNotExist(err) {
		t.Fatal("token file left after Ctrl-C")
	}
}

func TestServeRejectsBadTokenFileName(t *testing.T) {
	_, _, base := setup(t)
	serveHooks.openBrowser = func(string) error { return nil }
	t.Cleanup(func() { serveHooks.openBrowser = openBrowser })
	code, _, errs := runCLI("serve", "--no-open", "--token-file", filepath.Join(base, "token.txt"))
	if code == 0 || !strings.Contains(errs, server.TokenFileSuffix) {
		t.Fatalf("exit %d: %s", code, errs)
	}
}
