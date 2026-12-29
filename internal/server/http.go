package server

import (
	"bytes"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	"github.com/hmnshushrma-codes/valkyrie/internal/webui"
)

// apiError is the one error shape the API returns.
type apiError struct {
	Status  int            `json:"-"`
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Details map[string]any `json:"details"`
}

func (e *apiError) Error() string { return e.Code + ": " + e.Message }

func errf(status int, code, format string, args ...any) *apiError {
	return &apiError{Status: status, Code: code, Message: fmt.Sprintf(format, args...), Details: map[string]any{}}
}

func (e *apiError) with(k string, v any) *apiError {
	e.Details[k] = v
	return e
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, err error) {
	var ae *apiError
	if !errors.As(err, &ae) {
		ae = errf(http.StatusInternalServerError, "internal", "%v", err)
	}
	if ae.Details == nil {
		ae.Details = map[string]any{}
	}
	writeJSON(w, ae.Status, ae)
}

// decode reads a JSON body strictly: size-limited, no unknown fields, one value.
func decode(r *http.Request, limit int64, v any) error {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		return errf(http.StatusUnsupportedMediaType, "bad_request", "send JSON with Content-Type: application/json")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return errf(http.StatusBadRequest, "bad_request", "could not read the request body")
	}
	if int64(len(body)) > limit {
		return errf(http.StatusRequestEntityTooLarge, "too_large", "the request body is larger than %d bytes", limit)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errf(http.StatusBadRequest, "bad_request", "invalid JSON: %v", err)
	}
	if dec.More() {
		return errf(http.StatusBadRequest, "bad_request", "only one JSON value is allowed")
	}
	return nil
}

// guard enforces the rules for every request: the Host must be this
// server, a cross-site browser request is refused, any Origin must be this
// server, and API calls need the session token (except the code exchange).
func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		webui.SecurityHeaders(w.Header())
		if !s.allowedHost(r.Host) {
			writeError(w, errf(http.StatusForbidden, "forbidden_host", "this server only answers to 127.0.0.1:%d", s.port))
			return
		}
		if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
			writeError(w, errf(http.StatusForbidden, "forbidden_origin", "cross-site requests are refused"))
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && !s.allowedOrigin(origin) {
			writeError(w, errf(http.StatusForbidden, "forbidden_origin", "requests from %q are refused", origin))
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && !(r.Method == http.MethodPost && r.URL.Path == "/api/v1/session") {
			if !s.validToken(r.Header.Get("Authorization")) {
				writeError(w, errf(http.StatusUnauthorized, "unauthorized", "missing or wrong session token"))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) allowedHost(host string) bool {
	h, port, err := net.SplitHostPort(host)
	if err != nil || port != fmt.Sprint(s.port) {
		return false
	}
	return h == "127.0.0.1" || h == "localhost"
}

func (s *Server) allowedOrigin(origin string) bool {
	return origin == fmt.Sprintf("http://127.0.0.1:%d", s.port) || origin == fmt.Sprintf("http://localhost:%d", s.port)
}

func (s *Server) validToken(header string) bool {
	const prefix = "Bearer "
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	got := []byte(strings.TrimPrefix(header, prefix))
	return subtle.ConstantTimeCompare(got, []byte(s.token)) == 1
}
