package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Job states.
const (
	jobRunning   = "running"
	jobSucceeded = "succeeded"
	jobFailed    = "failed"
	jobCancelled = "cancelled"
)

type progress struct {
	Done       int    `json:"done"`
	Total      int    `json:"total"`
	BytesDone  int64  `json:"bytes_done"`
	BytesTotal int64  `json:"bytes_total"`
	Current    string `json:"current"`

	// Apply only: the file being copied, and how fast the run is going.
	Phase       string `json:"phase,omitempty"` // start, copying or verifying
	FileBytes   int64  `json:"file_bytes,omitempty"`
	FileSize    int64  `json:"file_size,omitempty"`
	BytesPerSec int64  `json:"bytes_per_sec,omitempty"` // 0 until there is enough to measure
	ETASeconds  int64  `json:"eta_seconds,omitempty"`   // 0 if unknown
}

// speedMeter measures bytes per second over the last few seconds, so the
// figure follows real changes (a slow drive, a run of small files) without
// jumping on every update.
type speedMeter struct {
	samples []speedSample
}

type speedSample struct {
	at    time.Time
	bytes int64
}

const (
	speedWindow = 5 * time.Second
	speedMin    = 500 * time.Millisecond // shortest span worth a figure
)

func (m *speedMeter) add(now time.Time, bytes int64) int64 {
	if n := len(m.samples); n == 0 || now.Sub(m.samples[n-1].at) >= 100*time.Millisecond {
		m.samples = append(m.samples, speedSample{now, bytes})
	}
	for len(m.samples) > 2 && now.Sub(m.samples[1].at) >= speedWindow {
		m.samples = m.samples[1:]
	}
	first := m.samples[0]
	span := now.Sub(first.at)
	if span < speedMin || bytes <= first.bytes {
		return 0
	}
	return int64(float64(bytes-first.bytes) / span.Seconds())
}

type jobResult struct {
	Copied            int      `json:"copied,omitempty"`
	AlreadyDone       int      `json:"already_done,omitempty"`
	Failed            int      `json:"failed,omitempty"`
	Skipped           int      `json:"skipped,omitempty"`
	Removed           int      `json:"removed,omitempty"`
	Kept              []string `json:"kept,omitempty"`
	Warnings          []string `json:"warnings,omitempty"`
	CarriedExclusions int      `json:"carried_exclusions,omitempty"`
	DroppedExclusions []string `json:"dropped_exclusions,omitempty"`
}

// jobView is the JSON form of a job.
type jobView struct {
	ID       string     `json:"id"`
	Kind     string     `json:"kind"`
	Status   string     `json:"status"`
	Progress progress   `json:"progress"`
	PlanID   string     `json:"plan_id,omitempty"`
	RunID    string     `json:"run_id,omitempty"`
	Error    *apiError  `json:"error,omitempty"`
	Result   *jobResult `json:"result,omitempty"`
}

type job struct {
	mu      sync.Mutex
	view    jobView
	seq     int
	changed chan struct{} // closed and replaced on every update
	cancel  context.CancelFunc
	done    chan struct{}
	last    time.Time
}

func newJob(kind string) *job {
	return &job{
		view:    jobView{ID: randomHex(8), Kind: kind, Status: jobRunning},
		changed: make(chan struct{}),
		done:    make(chan struct{}),
	}
}

func (j *job) snapshot() (jobView, int, <-chan struct{}) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.view, j.seq, j.changed
}

// update changes the job and wakes event streams. Progress updates are
// rate-limited; final updates always go out.
func (j *job) update(force bool, f func(v *jobView)) {
	j.mu.Lock()
	defer j.mu.Unlock()
	f(&j.view)
	if !force && time.Since(j.last) < 100*time.Millisecond {
		return
	}
	j.last = time.Now()
	j.seq++
	close(j.changed)
	j.changed = make(chan struct{})
}

func (j *job) finish(err error, result *jobResult) {
	j.update(true, func(v *jobView) {
		v.Result = result
		switch {
		case err == nil:
			v.Status = jobSucceeded
		case errors.Is(err, context.Canceled):
			v.Status = jobCancelled
			v.Error = errf(http.StatusConflict, "bad_request", "cancelled")
		default:
			v.Status = jobFailed
			v.Error = toAPIError(err)
		}
	})
	close(j.done)
}

// jobs tracks the one job that may run at a time, and recent finished ones.
type jobs struct {
	mu      sync.Mutex
	current *job
	all     map[string]*job
	order   []string
}

// start registers a job, refusing if another is running.
func (js *jobs) start(j *job) error {
	js.mu.Lock()
	defer js.mu.Unlock()
	if js.current != nil {
		v, _, _ := js.current.snapshot()
		if v.Status == jobRunning {
			return errf(http.StatusConflict, "conflict_job_running", "a %s is already running", v.Kind).with("job_id", v.ID)
		}
	}
	js.current = j
	js.all[j.view.ID] = j
	js.order = append(js.order, j.view.ID)
	if len(js.order) > 50 {
		delete(js.all, js.order[0])
		js.order = js.order[1:]
	}
	return nil
}

func (js *jobs) get(id string) *job {
	js.mu.Lock()
	defer js.mu.Unlock()
	return js.all[id]
}

func (js *jobs) running() *job {
	js.mu.Lock()
	defer js.mu.Unlock()
	if js.current == nil {
		return nil
	}
	if v, _, _ := js.current.snapshot(); v.Status != jobRunning {
		return nil
	}
	return js.current
}

// run starts work in the background with its own context.
func (s *Server) runJob(j *job, work func(ctx context.Context, j *job) (*jobResult, error)) error {
	if err := s.jobs.start(j); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(s.ctx)
	j.cancel = cancel
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer cancel()
		res, err := work(ctx, j)
		j.finish(err, res)
	}()
	return nil
}

func (s *Server) handleCurrentJob(w http.ResponseWriter, r *http.Request) {
	j := s.jobs.running()
	if j == nil {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	v, _, _ := j.snapshot()
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) jobFromPath(r *http.Request) (*job, error) {
	j := s.jobs.get(r.PathValue("id"))
	if j == nil {
		return nil, errf(http.StatusNotFound, "not_found", "no such job")
	}
	return j, nil
}

func (s *Server) handleJob(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobFromPath(r)
	if err != nil {
		writeError(w, err)
		return
	}
	v, _, _ := j.snapshot()
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) handleCancel(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobFromPath(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if j.cancel != nil {
		j.cancel()
	}
	select {
	case <-j.done:
	case <-time.After(10 * time.Second):
	}
	v, _, _ := j.snapshot()
	writeJSON(w, http.StatusOK, v)
}

// handleEvents streams the job as Server-Sent Events. Each event carries the
// whole job, so a client that reconnects only needs the latest one.
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	j, err := s.jobFromPath(r)
	if err != nil {
		writeError(w, err)
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, errf(http.StatusInternalServerError, "internal", "streaming not supported"))
		return
	}
	lastSent := -1
	if id, err := strconv.Atoi(r.Header.Get("Last-Event-ID")); err == nil {
		lastSent = id
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		v, seq, changed := j.snapshot()
		if seq != lastSent {
			b, _ := json.Marshal(v)
			fmt.Fprintf(w, "id: %d\nevent: job\ndata: %s\n\n", seq, b)
			flusher.Flush()
			lastSent = seq
		}
		if v.Status != jobRunning {
			return
		}
		select {
		case <-changed:
		case <-heartbeat.C:
			fmt.Fprint(w, ": keep-alive\n\n")
			flusher.Flush()
		case <-r.Context().Done():
			return
		}
	}
}
