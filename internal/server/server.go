// Package server is Valkyrie's local HTTP API and the host for the web UI.
//
// It listens on 127.0.0.1 only, requires a per-session token, checks the
// Host and Origin of every request, sends no CORS headers, and only ever
// applies manifests it generated itself.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/muninn"
	"github.com/hmnshushrma-codes/valkyrie/internal/webui"
)

// Config sets up a server.
type Config struct {
	Home       string // VALKYRIE_HOME
	Port       int    // 0 picks a free port
	UI         fs.FS  // built web UI; nil serves the embedded one
	DrivesRoot string // replaceable in tests; empty lists real drives
	TokenFile  string // optional; must end in .valkyrie-token
	// FileDelay slows apply between files. Only e2e builds set it.
	FileDelay time.Duration
}

// Server is a running Valkyrie API.
type Server struct {
	cfg      Config
	ln       net.Listener
	port     int
	token    string
	codes    *codes
	mem      *muninn.DB
	memErr   error
	plans    *planStore
	jobs     *jobs
	sugg     suggestions
	startMu  sync.Mutex // makes "reuse the running apply, or start one" atomic
	http     *http.Server
	ctx      context.Context
	stop     context.CancelFunc
	wg       sync.WaitGroup
	Warnings []string
}

func randomHex(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// New binds to 127.0.0.1 and prepares the server. A damaged Muninn
// database does not stop the server: health reports it and the endpoints
// that need it refuse with memory_damaged.
func New(cfg Config) (*Server, error) {
	if cfg.Home == "" {
		return nil, errors.New("no data folder")
	}
	if err := os.MkdirAll(cfg.Home, 0o700); err != nil {
		return nil, err
	}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", cfg.Port))
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	s := &Server{
		cfg:   cfg,
		ln:    ln,
		port:  ln.Addr().(*net.TCPAddr).Port,
		token: randomToken(32),
		codes: &codes{live: map[string]time.Time{}, used: map[string]bool{}, now: time.Now},
		plans: &planStore{dir: filepath.Join(cfg.Home, "plans"), plans: map[string]*storedPlan{}},
		jobs:  &jobs{all: map[string]*job{}},
		sugg:  suggestions{m: map[string]muninn.Suggestion{}},
		ctx:   ctx,
		stop:  stop,
	}
	if s.cfg.UI == nil {
		s.cfg.UI = webui.Files()
	}
	s.mem, s.memErr = muninn.Open(filepath.Join(cfg.Home, muninn.FileName))
	if cfg.TokenFile != "" {
		warn, err := writeTokenFile(cfg.TokenFile, s.token)
		if err != nil {
			ln.Close()
			if s.mem != nil {
				s.mem.Close()
			}
			return nil, fmt.Errorf("token file: %w", err)
		}
		if warn != "" {
			s.Warnings = append(s.Warnings, warn)
		}
	}
	s.http = &http.Server{
		Handler:           s.guard(s.routes()),
		ReadHeaderTimeout: 10 * time.Second,
		MaxHeaderBytes:    64 << 10,
	}
	return s, nil
}

// Port is the bound port.
func (s *Server) Port() int { return s.port }

// Token is the session token. Only tests and the token file use it directly.
func (s *Server) Token() string { return s.token }

// URL is the server's base address.
func (s *Server) URL() string { return fmt.Sprintf("http://127.0.0.1:%d", s.port) }

// Serve answers requests until Shutdown.
func (s *Server) Serve() error {
	err := s.http.Serve(s.ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Shutdown cancels any running job (an apply cleans up its current file
// first), stops the server and removes the token file.
func (s *Server) Shutdown(ctx context.Context) error {
	s.stop()
	err := s.http.Shutdown(ctx)
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
	if s.mem != nil {
		s.mem.Close()
	}
	if s.cfg.TokenFile != "" {
		if rerr := os.Remove(s.cfg.TokenFile); rerr != nil && !errors.Is(rerr, fs.ErrNotExist) && err == nil {
			err = rerr
		}
	}
	return err
}

func (s *Server) runsDir() string { return filepath.Join(s.cfg.Home, "runs") }

// memory returns Muninn, or a memory_damaged error.
func (s *Server) memory() (*muninn.DB, error) {
	if s.memErr != nil {
		return nil, errf(http.StatusServiceUnavailable, "memory_damaged", "%v", s.memErr)
	}
	return s.mem, nil
}

type route struct {
	Method  string
	Path    string // under /api/v1, in OpenAPI form
	handler http.HandlerFunc
}

// Routes lists the API, for the contract test against the OpenAPI file
// and the Bruno collection.
func (s *Server) Routes() []route {
	return []route{
		{"POST", "/session", s.handleSession},
		{"GET", "/health", s.handleHealth},
		{"GET", "/drives", s.handleDrives},
		{"GET", "/file-types", s.handleFileTypes},
		{"GET", "/folders", s.handleFolders},
		{"GET", "/rules", s.handleGetRules},
		{"PUT", "/rules", s.handlePutRules},
		{"POST", "/rules/validate", s.handleValidateRules},
		{"POST", "/scans", s.handleScan},
		{"GET", "/jobs/current", s.handleCurrentJob},
		{"GET", "/jobs/{id}", s.handleJob},
		{"GET", "/jobs/{id}/events", s.handleEvents},
		{"POST", "/jobs/{id}/cancel", s.handleCancel},
		{"GET", "/plans/{id}", s.handlePlan},
		{"GET", "/plans/{id}/rows", s.handleRows},
		{"PATCH", "/plans/{id}/rows", s.handlePatchRows},
		{"GET", "/plans/{id}/manifest", s.handleManifest},
		{"POST", "/plans/{id}/rescan", s.handleRescan},
		{"POST", "/plans/{id}/apply", s.handleApply},
		{"GET", "/runs", s.handleRuns},
		{"POST", "/runs/{id}/resume", s.handleResume},
		{"POST", "/runs/{id}/undo", s.handleUndo},
		{"GET", "/memory", s.handleMemory},
		{"POST", "/memory/suggestions", s.handleLearn},
		{"POST", "/memory/rules", s.handleConfirm},
		{"DELETE", "/memory/rules/{id}", s.handleForget},
	}
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	methods := map[string]bool{}
	for _, r := range s.Routes() {
		mux.HandleFunc(r.Method+" /api/v1"+r.Path, r.handler)
		methods[r.Method] = true
	}
	// Unknown endpoints and wrong methods get the API's error shape.
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		for m := range methods {
			probe := r.Clone(r.Context())
			probe.Method = m
			if _, pattern := mux.Handler(probe); pattern != "" && pattern != "/api/" {
				writeError(w, errf(http.StatusMethodNotAllowed, "bad_request", "%s is not allowed here", r.Method))
				return
			}
		}
		writeError(w, errf(http.StatusNotFound, "not_found", "no such endpoint"))
	})
	mux.Handle("/", webui.Handler(s.cfg.UI))
	return mux
}
