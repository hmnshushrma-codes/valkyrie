//go:build e2e

package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/server"
)

// e2e builds stop when stdin closes, which is how the Playwright harness
// stops the server on Windows.
func TestE2EServeStopsOnStdinEOF(t *testing.T) {
	_, _, base := setup(t)
	serveHooks.configure = func(c *server.Config) { c.DrivesRoot = base }
	done := make(chan int, 1)
	var out syncBuf
	go func() {
		done <- run(context.Background(), []string{"serve", "--no-open"}, strings.NewReader(""), &out, &out)
	}()
	select {
	case code := <-done:
		if code != 0 {
			t.Fatalf("exit %d:\n%s", code, out.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("serve kept running after stdin closed")
	}
}
