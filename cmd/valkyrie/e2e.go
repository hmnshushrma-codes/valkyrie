//go:build e2e

package main

import (
	"os"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/server"
)

// e2e builds read two test-only settings. Normal builds ignore them.
func init() {
	serveHooks.configure = func(c *server.Config) {
		c.DrivesRoot = os.Getenv("VALKYRIE_E2E_DRIVES")
		if d, err := time.ParseDuration(os.Getenv("VALKYRIE_E2E_FILE_DELAY")); err == nil {
			c.FileDelay = d
		}
	}
	serveHooks.openBrowser = func(string) error { return nil }
	serveHooks.stopOnStdinEOF = true
}
