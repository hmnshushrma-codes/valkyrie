package server

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// codeTTL is how long a single-use link code stays valid.
const codeTTL = 2 * time.Minute

// maxFailedExchanges per minute, to stop anyone guessing codes.
const maxFailedExchanges = 20

type codes struct {
	mu       sync.Mutex
	live     map[string]time.Time
	used     map[string]bool
	failures []time.Time
	now      func() time.Time
}

func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func (c *codes) issue() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	code := randomToken(24)
	c.live[code] = c.now().Add(codeTTL)
	return code
}

// redeem uses a code once. It reports why it failed: unknown, used or expired.
func (c *codes) redeem(code string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	recent := c.failures[:0]
	for _, t := range c.failures {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	c.failures = recent
	if len(c.failures) >= maxFailedExchanges {
		return errf(http.StatusTooManyRequests, "unauthorized", "too many wrong codes; wait a minute")
	}
	fail := func(e *apiError) error {
		c.failures = append(c.failures, now)
		return e
	}
	if c.used[code] {
		return fail(errf(http.StatusUnauthorized, "code_used", "this link was already used. Press Enter in the Valkyrie terminal for a new one"))
	}
	exp, ok := c.live[code]
	if !ok {
		return fail(errf(http.StatusUnauthorized, "unauthorized", "unknown link code"))
	}
	delete(c.live, code)
	c.used[code] = true
	if now.After(exp) {
		return fail(errf(http.StatusUnauthorized, "code_used", "this link has expired. Press Enter in the Valkyrie terminal for a new one"))
	}
	return nil
}

// NewLink returns a fresh single-use link to the UI.
func (s *Server) NewLink() string {
	return fmt.Sprintf("http://127.0.0.1:%d/#code=%s", s.port, s.codes.issue())
}

type sessionRequest struct {
	Code string `json:"code"`
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	var req sessionRequest
	if err := decode(r, 4<<10, &req); err != nil {
		writeError(w, err)
		return
	}
	if err := s.codes.redeem(req.Code); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"token": s.token})
}
