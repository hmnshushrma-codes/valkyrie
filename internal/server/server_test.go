package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/hmnshushrma-codes/valkyrie/internal/apply"
	"github.com/hmnshushrma-codes/valkyrie/internal/rules"
)

// env is a running server with a temporary VALKYRIE_HOME, source,
// destination and drives root. Nothing outside t.TempDir() is touched.
type env struct {
	t        *testing.T
	s        *Server
	home     string
	src, dst string
	base     string
	cfg      Config
}

func newEnv(t *testing.T) *env {
	t.Helper()
	base := t.TempDir()
	e := &env{t: t, base: base, home: filepath.Join(base, "home"), src: filepath.Join(base, "src"), dst: filepath.Join(base, "dst")}
	for _, d := range []string{e.src, e.dst, filepath.Join(base, "drives", "USB")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.cfg = Config{
		Home:       e.home,
		DrivesRoot: filepath.Join(base, "drives"),
		UI:         fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>Valkyrie</title>")}},
	}
	e.start()
	return e
}

func (e *env) start() {
	e.t.Helper()
	s, err := New(e.cfg)
	if err != nil {
		e.t.Fatal(err)
	}
	e.s = s
	go s.Serve()
	e.t.Cleanup(func() { e.stop() })
}

func (e *env) stop() {
	if e.s != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		e.s.Shutdown(ctx)
	}
}

func (e *env) file(rel, content string) {
	e.t.Helper()
	p := filepath.Join(e.src, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

type req struct {
	method, path string
	body         any
	token        *string // nil means the real token
	header       map[string]string
}

func (e *env) do(r req) (*http.Response, []byte) {
	e.t.Helper()
	var body io.Reader
	if r.body != nil {
		switch b := r.body.(type) {
		case string:
			body = strings.NewReader(b)
		default:
			j, _ := json.Marshal(b)
			body = bytes.NewReader(j)
		}
	}
	hr, _ := http.NewRequest(r.method, e.s.URL()+r.path, body)
	if r.body != nil {
		hr.Header.Set("Content-Type", "application/json")
	}
	tok := e.s.Token()
	if r.token != nil {
		tok = *r.token
	}
	if tok != "" {
		hr.Header.Set("Authorization", "Bearer "+tok)
	}
	for k, v := range r.header {
		if k == "Host" {
			hr.Host = v
		} else {
			hr.Header.Set(k, v)
		}
	}
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp, b
}

// call does a request and decodes JSON, failing unless the status matches.
func (e *env) call(method, path string, body any, want int, out any) {
	e.t.Helper()
	resp, b := e.do(req{method: method, path: "/api/v1" + path, body: body})
	if resp.StatusCode != want {
		e.t.Fatalf("%s %s: status %d, want %d: %s", method, path, resp.StatusCode, want, b)
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			e.t.Fatalf("%s %s: %v: %s", method, path, err, b)
		}
	}
}

// fails checks a request fails with the given status and error code.
func (e *env) fails(r req, status int, code string) map[string]any {
	e.t.Helper()
	resp, b := e.do(r)
	var ae map[string]any
	json.Unmarshal(b, &ae)
	if resp.StatusCode != status || ae["code"] != code {
		e.t.Fatalf("%s %s: got %d %s, want %d %s", r.method, r.path, resp.StatusCode, b, status, code)
	}
	if _, ok := ae["message"].(string); !ok {
		e.t.Fatalf("error without message: %s", b)
	}
	if _, ok := ae["details"].(map[string]any); !ok {
		e.t.Fatalf("error without details object: %s", b)
	}
	return ae
}

func (e *env) wait(jobID string) jobView {
	e.t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		var v jobView
		e.call("GET", "/jobs/"+jobID, nil, 200, &v)
		if v.Status != jobRunning {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
	e.t.Fatal("job did not finish")
	return jobView{}
}

func (e *env) scan() string {
	e.t.Helper()
	var j jobView
	e.call("POST", "/scans", map[string]string{"source": e.src, "dest": e.dst}, 202, &j)
	v := e.wait(j.ID)
	if v.Status != jobSucceeded || v.PlanID == "" {
		e.t.Fatalf("scan: %+v %+v", v, v.Error)
	}
	return v.PlanID
}

func (e *env) plan(id string) planView {
	var p planView
	e.call("GET", "/plans/"+id, nil, 200, &p)
	return p
}

type rowsPage struct {
	Rows  []rowView `json:"rows"`
	Total int       `json:"total"`
}

func (e *env) rows(id, query string) rowsPage {
	var p rowsPage
	e.call("GET", "/plans/"+id+"/rows?limit=500&"+query, nil, 200, &p)
	return p
}

func (e *env) rowFor(id, suffix string) rowView {
	e.t.Helper()
	for _, r := range e.rows(id, "").Rows {
		if strings.HasSuffix(filepath.ToSlash(r.Source), suffix) {
			return r
		}
	}
	e.t.Fatalf("no row for %s", suffix)
	return rowView{}
}

func (e *env) apply(id string) jobView {
	e.t.Helper()
	p := e.plan(id)
	var j jobView
	e.call("POST", "/plans/"+id+"/apply", map[string]any{"confirm": map[string]any{"files": p.Counts.Copy, "bytes": p.CopyBytes}}, 202, &j)
	return e.wait(j.ID)
}

func str(s string) *string { return &s }

// ---- security

func TestTokenRequired(t *testing.T) {
	e := newEnv(t)
	e.fails(req{method: "GET", path: "/api/v1/health", token: str("")}, 401, "unauthorized")
	e.fails(req{method: "GET", path: "/api/v1/health", token: str("wrong")}, 401, "unauthorized")
	e.fails(req{method: "GET", path: "/api/v1/health", token: str(e.s.Token() + "x")}, 401, "unauthorized")
	// The token is not accepted in the query string or a cookie.
	e.fails(req{method: "GET", path: "/api/v1/health?token=" + e.s.Token(), token: str("")}, 401, "unauthorized")
	e.call("GET", "/health", nil, 200, nil)
}

func TestHostAndOriginChecks(t *testing.T) {
	e := newEnv(t)
	port := e.s.Port()
	for _, host := range []string{"evil.example", fmt.Sprintf("evil.example:%d", port), "127.0.0.1:1", fmt.Sprintf("0.0.0.0:%d", port), fmt.Sprintf("[::1]:%d", port), "127.0.0.1"} {
		e.fails(req{method: "GET", path: "/api/v1/health", header: map[string]string{"Host": host}}, 403, "forbidden_host")
		// The page itself is refused too (DNS rebinding).
		e.fails(req{method: "GET", path: "/", header: map[string]string{"Host": host}}, 403, "forbidden_host")
	}
	for _, origin := range []string{"http://evil.example", fmt.Sprintf("http://127.0.0.1:%d.evil.example", port), fmt.Sprintf("https://127.0.0.1:%d", port), "null", fmt.Sprintf("http://127.0.0.1:%d", port+1)} {
		e.fails(req{method: "POST", path: "/api/v1/scans", body: map[string]string{"source": e.src, "dest": e.dst}, header: map[string]string{"Origin": origin}}, 403, "forbidden_origin")
	}
	e.fails(req{method: "GET", path: "/api/v1/health", header: map[string]string{"Sec-Fetch-Site": "cross-site"}}, 403, "forbidden_origin")
	resp, _ := e.do(req{method: "GET", path: "/api/v1/health", header: map[string]string{"Origin": fmt.Sprintf("http://localhost:%d", port), "Host": fmt.Sprintf("localhost:%d", port)}})
	if resp.StatusCode != 200 {
		t.Fatalf("own origin refused: %d", resp.StatusCode)
	}
	// No CORS, ever.
	resp, _ = e.do(req{method: "OPTIONS", path: "/api/v1/scans", header: map[string]string{"Origin": "http://evil.example", "Access-Control-Request-Method": "POST"}})
	for k := range resp.Header {
		if strings.HasPrefix(k, "Access-Control-") {
			t.Fatalf("CORS header %s sent", k)
		}
	}
	resp, _ = e.do(req{method: "GET", path: "/"})
	if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "default-src 'self'") || resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("security headers missing: %v", resp.Header)
	}
}

func TestBindsLoopbackOnly(t *testing.T) {
	e := newEnv(t)
	if addr := e.s.ln.Addr().String(); !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("listening on %s", addr)
	}
}

func TestSessionCode(t *testing.T) {
	e := newEnv(t)
	link := e.s.NewLink()
	code := link[strings.Index(link, "#code=")+6:]
	var sess map[string]string
	resp, b := e.do(req{method: "POST", path: "/api/v1/session", body: map[string]string{"code": code}, token: str("")})
	json.Unmarshal(b, &sess)
	if resp.StatusCode != 200 || sess["token"] != e.s.Token() {
		t.Fatalf("exchange: %d %s", resp.StatusCode, b)
	}
	// Single use.
	e.fails(req{method: "POST", path: "/api/v1/session", body: map[string]string{"code": code}, token: str("")}, 401, "code_used")
	e.fails(req{method: "POST", path: "/api/v1/session", body: map[string]string{"code": "guess"}, token: str("")}, 401, "unauthorized")
	// Expired.
	now := time.Now()
	e.s.codes.now = func() time.Time { return now }
	link = e.s.NewLink()
	e.s.codes.now = func() time.Time { return now.Add(codeTTL + time.Second) }
	e.fails(req{method: "POST", path: "/api/v1/session", body: map[string]string{"code": link[strings.Index(link, "#code=")+6:]}, token: str("")}, 401, "code_used")
	// Guessing is rate-limited.
	for i := 0; i < maxFailedExchanges; i++ {
		e.do(req{method: "POST", path: "/api/v1/session", body: map[string]string{"code": "x"}, token: str("")})
	}
	link = e.s.NewLink()
	e.fails(req{method: "POST", path: "/api/v1/session", body: map[string]string{"code": link[strings.Index(link, "#code=")+6:]}, token: str("")}, 429, "unauthorized")
	// The session endpoint still checks Host and Origin.
	e.fails(req{method: "POST", path: "/api/v1/session", body: map[string]string{"code": "x"}, token: str(""), header: map[string]string{"Origin": "http://evil.example"}}, 403, "forbidden_origin")
}

func TestStrictBodies(t *testing.T) {
	e := newEnv(t)
	e.fails(req{method: "POST", path: "/api/v1/scans", body: `{"source":"/a","dest":"/b","extra":1}`}, 400, "bad_request")
	e.fails(req{method: "POST", path: "/api/v1/scans", body: `{"source":"/a"}{"x":1}`}, 400, "bad_request")
	e.fails(req{method: "POST", path: "/api/v1/scans", body: `not json`}, 400, "bad_request")
	big := `{"source":"` + strings.Repeat("a", 20<<10) + `","dest":"/b"}`
	e.fails(req{method: "POST", path: "/api/v1/scans", body: big}, 413, "too_large")
	e.fails(req{method: "GET", path: "/api/v1/nope"}, 404, "not_found")
	e.fails(req{method: "DELETE", path: "/api/v1/health"}, 405, "bad_request")
}

// ---- folders and drives

func TestFoldersListDirectoriesOnly(t *testing.T) {
	e := newEnv(t)
	e.file("Photos/a.jpg", "secret contents")
	e.file("notes.txt", "secret contents")
	os.Mkdir(filepath.Join(e.src, ".hidden"), 0o755)
	var l struct {
		Path    string        `json:"path"`
		Parent  *string       `json:"parent"`
		Entries []folderEntry `json:"entries"`
	}
	e.call("GET", "/folders?path="+urlq(e.src), nil, 200, &l)
	if len(l.Entries) != 1 || l.Entries[0].Name != "Photos" || l.Parent == nil {
		t.Fatalf("listing: %+v", l)
	}
	resp, b := e.do(req{method: "GET", path: "/api/v1/folders?path=" + urlq(e.src)})
	if resp.StatusCode != 200 || bytes.Contains(b, []byte("secret")) || bytes.Contains(b, []byte("notes.txt")) {
		t.Fatalf("files leaked: %s", b)
	}
}

func urlq(s string) string { return url.QueryEscape(s) }

func TestFoldersHostilePaths(t *testing.T) {
	e := newEnv(t)
	e.file("f.txt", "x")
	link := filepath.Join(e.base, "link")
	os.Symlink(e.src, link)
	for _, p := range []string{"", "relative/path", e.src + "/../src", e.src + "/./x", e.src + "/", "/a\x00b"} {
		e.fails(req{method: "GET", path: "/api/v1/folders?path=" + urlq(p)}, 400, "invalid_path")
	}
	e.fails(req{method: "GET", path: "/api/v1/folders?path=" + urlq(filepath.Join(e.src, "missing"))}, 404, "not_found")
	e.fails(req{method: "GET", path: "/api/v1/folders?path=" + urlq(filepath.Join(e.src, "f.txt"))}, 400, "invalid_path")
	if runtime.GOOS != "windows" {
		e.fails(req{method: "GET", path: "/api/v1/folders?path=" + urlq(link)}, 400, "invalid_path")
	}
}

func TestDrivesUseTestRoot(t *testing.T) {
	e := newEnv(t)
	var ds []map[string]any
	e.call("GET", "/drives", nil, 200, &ds)
	if len(ds) != 1 || ds[0]["name"] != "USB" {
		t.Fatalf("drives: %v", ds)
	}
}

// ---- health

func TestHealth(t *testing.T) {
	e := newEnv(t)
	var h struct {
		OK     bool `json:"ok"`
		Checks []struct {
			ID string `json:"id"`
			OK bool   `json:"ok"`
		} `json:"checks"`
	}
	e.call("GET", "/health", nil, 200, &h)
	if !h.OK || len(h.Checks) != 5 {
		t.Fatalf("health: %+v", h)
	}
}

func TestDamagedMemoryIsReportedNotRecreated(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	os.MkdirAll(home, 0o700)
	junk := []byte("this is not a database, keep me")
	os.WriteFile(filepath.Join(home, "muninn.db"), junk, 0o600)
	s, err := New(Config{Home: home, DrivesRoot: base})
	if err != nil {
		t.Fatal(err)
	}
	e := &env{t: t, s: s, home: home, base: base}
	go s.Serve()
	t.Cleanup(e.stop)
	var h struct {
		OK     bool `json:"ok"`
		Checks []struct {
			ID string `json:"id"`
			OK bool   `json:"ok"`
		} `json:"checks"`
	}
	e.call("GET", "/health", nil, 200, &h)
	if h.OK {
		t.Fatal("health ok with a damaged database")
	}
	e.fails(req{method: "GET", path: "/api/v1/memory"}, 503, "memory_damaged")
	e.fails(req{method: "POST", path: "/api/v1/scans", body: map[string]string{"source": base, "dest": home}}, 503, "memory_damaged")
	if b, _ := os.ReadFile(filepath.Join(home, "muninn.db")); !bytes.Equal(b, junk) {
		t.Fatal("database was changed")
	}
}

// ---- rules

func TestRulesSaveKeepsBackup(t *testing.T) {
	e := newEnv(t)
	var got struct {
		Config rulesJSON `json:"config"`
		Source string    `json:"source"`
	}
	e.call("GET", "/rules", nil, 200, &got)
	if got.Source != "default" {
		t.Fatalf("source %s", got.Source)
	}
	cfg := got.Config
	cfg.Pattern = "{category}"
	cfg.Rules = []userRuleJSON{{Ext: []string{"cr3"}, Category: "Raw"}}
	e.call("PUT", "/rules", cfg, 200, &got)
	if got.Source != "file" || got.Config.Rules[0].Category != "Raw" {
		t.Fatalf("saved: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(e.home, "rules.yaml.bak")); err == nil {
		t.Fatal("backup made with no previous file")
	}
	first, _ := os.ReadFile(filepath.Join(e.home, "rules.yaml"))
	cfg.Pattern = "{year}/{month}/{category}"
	e.call("PUT", "/rules", cfg, 200, nil)
	if bak, _ := os.ReadFile(filepath.Join(e.home, "rules.yaml.bak")); !bytes.Equal(bak, first) {
		t.Fatalf("backup is not the previous file: %s", bak)
	}
	// Invalid rules are refused and nothing changes.
	now, _ := os.ReadFile(filepath.Join(e.home, "rules.yaml"))
	bad := cfg
	bad.Rules = []userRuleJSON{{Glob: "a/b", Category: "../x"}}
	e.fails(req{method: "PUT", path: "/api/v1/rules", body: bad}, 400, "invalid_rules")
	if after, _ := os.ReadFile(filepath.Join(e.home, "rules.yaml")); !bytes.Equal(after, now) {
		t.Fatal("invalid rules changed the file")
	}
	var v struct {
		OK     bool     `json:"ok"`
		Errors []string `json:"errors"`
	}
	e.call("POST", "/rules/validate", bad, 200, &v)
	if v.OK || len(v.Errors) == 0 {
		t.Fatalf("validate: %+v", v)
	}
	// No temp files left behind.
	entries, _ := os.ReadDir(e.home)
	for _, en := range entries {
		if strings.HasPrefix(en.Name(), ".rules-") {
			t.Fatalf("temp file left: %s", en.Name())
		}
	}
}

// ---- scan, review, apply, undo

func TestScanRefusesOverlap(t *testing.T) {
	e := newEnv(t)
	e.fails(req{method: "POST", path: "/api/v1/scans", body: map[string]string{"source": e.src, "dest": filepath.Join(e.src, "out")}}, 400, "invalid_path")
	e.fails(req{method: "POST", path: "/api/v1/scans", body: map[string]string{"source": e.src, "dest": e.src}}, 400, "invalid_path")
	e.fails(req{method: "POST", path: "/api/v1/scans", body: map[string]string{"source": "rel", "dest": e.dst}}, 400, "invalid_path")
	e.fails(req{method: "POST", path: "/api/v1/scans", body: map[string]string{"source": e.src + "/..", "dest": e.dst}}, 400, "invalid_path")
}

func djiSource(e *env) {
	e.file("DCIM/DJI_0001.MP4", "video one")
	e.file("DCIM/DJI_0001.SRT", "subs one")
	e.file("DCIM/DJI_0001.LRF", "proxy one")
	e.file("backup/DJI_0001.MP4", "video one") // duplicate, no sidecars
	e.file("doc.txt", "hello")
}

func TestReviewGroupsAndKeeperWarning(t *testing.T) {
	e := newEnv(t)
	djiSource(e)
	id := e.scan()
	p := e.plan(id)
	if p.Counts.Copy != 4 || p.Counts.Skip != 1 {
		t.Fatalf("counts %+v", p.Counts)
	}
	video := e.rowFor(id, "DCIM/DJI_0001.MP4")
	srt := e.rowFor(id, "DCIM/DJI_0001.SRT")
	dup := e.rowFor(id, "backup/DJI_0001.MP4")
	if srt.Group == nil || *srt.Group != video.ID || video.KeptDuplicates != 1 || dup.Toggleable {
		t.Fatalf("rows: video %+v srt %+v dup %+v", video, srt, dup)
	}
	// Excluding the SRT excludes the whole group, with the keeper warning.
	var res struct {
		Plan     planView `json:"plan"`
		Changed  []int    `json:"changed"`
		Warnings []string `json:"warnings"`
	}
	e.call("PATCH", "/plans/"+id+"/rows", map[string]any{"skip": []int{srt.ID}}, 200, &res)
	if len(res.Changed) != 3 || res.Plan.Counts.Excluded != 3 || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "none of them will be copied") {
		t.Fatalf("patch: %+v", res)
	}
	if e.rows(id, "action=excluded").Total != 3 {
		t.Fatal("excluded filter")
	}
	// Including the video brings the group back.
	e.call("PATCH", "/plans/"+id+"/rows", map[string]any{"include": []int{video.ID}}, 200, &res)
	if res.Plan.Counts.Excluded != 0 {
		t.Fatalf("include: %+v", res.Plan.Counts)
	}
	// Skipped rows cannot be forced in; unknown ids are refused.
	e.fails(req{method: "PATCH", path: "/api/v1/plans/" + id + "/rows", body: map[string]any{"include": []int{dup.ID}}}, 400, "bad_request")
	e.fails(req{method: "PATCH", path: "/api/v1/plans/" + id + "/rows", body: map[string]any{"skip": []int{-1}}}, 400, "bad_request")
	e.fails(req{method: "PATCH", path: "/api/v1/plans/" + id + "/rows", body: map[string]any{"skip": []int{999}}}, 400, "bad_request")
	// The client may never send paths.
	e.fails(req{method: "PATCH", path: "/api/v1/plans/" + id + "/rows", body: map[string]any{"rows": []map[string]string{{"source": "/etc/passwd", "destination": "/tmp/x"}}}}, 400, "bad_request")
	e.fails(req{method: "POST", path: "/api/v1/plans/" + id + "/apply", body: map[string]any{"confirm": map[string]int{"files": 1, "bytes": 1}, "manifest": "source,destination\n/etc/passwd,/tmp/x"}}, 400, "bad_request")
	// Search and paging.
	if r := e.rows(id, "q=dji_0001.srt"); r.Total != 1 {
		t.Fatalf("search: %d", r.Total)
	}
	var page rowsPage
	e.call("GET", "/plans/"+id+"/rows?offset=2&limit=2", nil, 200, &page)
	if page.Total != 5 || len(page.Rows) != 2 || page.Rows[0].ID != 2 {
		t.Fatalf("page: %+v", page)
	}
	e.fails(req{method: "GET", path: "/api/v1/plans/" + id + "/rows?limit=501"}, 400, "bad_request")
	e.fails(req{method: "GET", path: "/api/v1/plans/" + id + "/rows?action=bogus"}, 400, "bad_request")
	e.fails(req{method: "GET", path: "/api/v1/plans/../../etc"}, 404, "not_found")
	e.fails(req{method: "GET", path: "/api/v1/plans/0123456789abcdef"}, 404, "not_found")
}

func TestApplyAndUndo(t *testing.T) {
	e := newEnv(t)
	djiSource(e)
	id := e.scan()
	doc := e.rowFor(id, "doc.txt")
	e.call("PATCH", "/plans/"+id+"/rows", map[string]any{"skip": []int{doc.ID}}, 200, nil)
	p := e.plan(id)
	// A confirmation that does not match the plan is refused.
	e.fails(req{method: "POST", path: "/api/v1/plans/" + id + "/apply", body: map[string]any{"confirm": map[string]any{"files": p.Counts.Copy + 1, "bytes": p.CopyBytes}}}, 409, "stale_confirmation")
	e.fails(req{method: "POST", path: "/api/v1/plans/" + id + "/apply", body: map[string]any{}}, 400, "bad_request")
	j := e.apply(id)
	if j.Status != jobSucceeded || j.Result.Copied != 3 || j.RunID == "" {
		t.Fatalf("apply: %+v %+v", j, j.Error)
	}
	if _, err := os.Stat(filepath.Join(e.dst, "Documents")); err == nil {
		t.Fatal("excluded doc was copied")
	}
	// The source is untouched.
	if b, _ := os.ReadFile(filepath.Join(e.src, "doc.txt")); string(b) != "hello" {
		t.Fatal("source changed")
	}
	// Applying again is refused, and so is editing.
	e.fails(req{method: "POST", path: "/api/v1/plans/" + id + "/apply", body: map[string]any{"confirm": map[string]any{"files": 3, "bytes": p.CopyBytes}}}, 409, "plan_already_applied")
	e.fails(req{method: "PATCH", path: "/api/v1/plans/" + id + "/rows", body: map[string]any{"include": []int{doc.ID}}}, 409, "plan_already_applied")
	var runs []runView
	e.call("GET", "/runs", nil, 200, &runs)
	if len(runs) != 1 || runs[0].Status != "finished" || runs[0].Copied != 3 {
		t.Fatalf("runs: %+v", runs)
	}
	e.fails(req{method: "POST", path: "/api/v1/runs/" + j.RunID + "/undo", body: map[string]any{"confirm": map[string]int{"files": 2}}}, 409, "stale_confirmation")
	e.fails(req{method: "POST", path: "/api/v1/runs/../../x/undo", body: map[string]any{"confirm": map[string]int{"files": 2}}}, 404, "not_found")
	var u jobView
	e.call("POST", "/runs/"+j.RunID+"/undo", map[string]any{"confirm": map[string]int{"files": 3}}, 202, &u)
	u = e.wait(u.ID)
	if u.Status != jobSucceeded || u.Result.Removed != 3 {
		t.Fatalf("undo: %+v", u)
	}
	if entries, _ := os.ReadDir(e.dst); len(entries) != 0 {
		t.Fatalf("destination not empty after undo: %v", entries)
	}
	e.call("GET", "/runs", nil, 200, &runs)
	if runs[0].Status != "undone" {
		t.Fatalf("run status %s", runs[0].Status)
	}
}

func TestConcurrentApply(t *testing.T) {
	e := newEnv(t)
	e.s.cfg.FileDelay = 300 * time.Millisecond
	for i := 0; i < 5; i++ {
		e.file(fmt.Sprintf("f%d.txt", i), fmt.Sprintf("content %d", i))
	}
	id := e.scan()
	e.file("../src2/x.txt", "x")
	var j2 jobView
	e.call("POST", "/scans", map[string]string{"source": filepath.Join(e.base, "src2"), "dest": filepath.Join(e.base, "dst2")}, 202, &j2)
	id2 := e.wait(j2.ID).PlanID
	p := e.plan(id)
	body := map[string]any{"confirm": map[string]any{"files": p.Counts.Copy, "bytes": p.CopyBytes}}
	// Many clicks at once start one job.
	var wg sync.WaitGroup
	ids := make([]string, 8)
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, b := e.do(req{method: "POST", path: "/api/v1/plans/" + id + "/apply", body: body})
			var v jobView
			json.Unmarshal(b, &v)
			if resp.StatusCode == 202 {
				ids[i] = v.ID
			}
		}(i)
	}
	wg.Wait()
	for _, x := range ids {
		if x == "" || x != ids[0] {
			t.Fatalf("clicks started different jobs: %v", ids)
		}
	}
	// While it runs: another plan's apply, a scan and an undo are refused.
	p2 := e.plan(id2)
	e.fails(req{method: "POST", path: "/api/v1/plans/" + id2 + "/apply", body: map[string]any{"confirm": map[string]any{"files": p2.Counts.Copy, "bytes": p2.CopyBytes}}}, 409, "conflict_job_running")
	e.fails(req{method: "POST", path: "/api/v1/scans", body: map[string]string{"source": e.src, "dest": e.dst}}, 409, "conflict_job_running")
	var cur jobView
	e.call("GET", "/jobs/current", nil, 200, &cur)
	if cur.ID != ids[0] {
		t.Fatalf("current job %s", cur.ID)
	}
	if v := e.wait(ids[0]); v.Status != jobSucceeded || v.Result.Copied != 5 {
		t.Fatalf("apply: %+v", v)
	}
	resp, b := e.do(req{method: "GET", path: "/api/v1/jobs/current"})
	if resp.StatusCode != 200 || strings.TrimSpace(string(b)) != "null" {
		t.Fatalf("no current job expected: %s", b)
	}
}

func TestEventsStream(t *testing.T) {
	e := newEnv(t)
	e.s.cfg.FileDelay = 100 * time.Millisecond
	for i := 0; i < 4; i++ {
		e.file(fmt.Sprintf("f%d.txt", i), fmt.Sprint(i))
	}
	id := e.scan()
	p := e.plan(id)
	var j jobView
	e.call("POST", "/plans/"+id+"/apply", map[string]any{"confirm": map[string]any{"files": p.Counts.Copy, "bytes": p.CopyBytes}}, 202, &j)
	hr, _ := http.NewRequest("GET", e.s.URL()+"/api/v1/jobs/"+j.ID+"/events", nil)
	hr.Header.Set("Authorization", "Bearer "+e.s.Token())
	resp, err := http.DefaultClient.Do(hr)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %s", ct)
	}
	var last jobView
	n, lastID := 0, ""
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "id: ") {
			lastID = strings.TrimPrefix(line, "id: ")
		}
		if strings.HasPrefix(line, "data: ") {
			json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &last)
			n++
		}
	}
	if n < 2 || last.Status != jobSucceeded || last.Progress.Done != 4 {
		t.Fatalf("events: %d, last %+v", n, last)
	}
	// Reconnecting with the last id gets nothing new and the stream ends.
	hr, _ = http.NewRequest("GET", e.s.URL()+"/api/v1/jobs/"+j.ID+"/events", nil)
	hr.Header.Set("Authorization", "Bearer "+e.s.Token())
	hr.Header.Set("Last-Event-ID", lastID)
	resp2, _ := http.DefaultClient.Do(hr)
	b, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if strings.Contains(string(b), "data:") {
		t.Fatalf("replayed events after Last-Event-ID: %s", b)
	}
}

// A server killed in the middle of apply: a new server lists the run as
// resumable and finishes it without copying anything twice.
func TestResumeAfterServerStops(t *testing.T) {
	e := newEnv(t)
	e.s.cfg.FileDelay = 200 * time.Millisecond
	for i := 0; i < 6; i++ {
		e.file(fmt.Sprintf("f%d.txt", i), fmt.Sprintf("content %d", i))
	}
	id := e.scan()
	p := e.plan(id)
	var j jobView
	e.call("POST", "/plans/"+id+"/apply", map[string]any{"confirm": map[string]any{"files": p.Counts.Copy, "bytes": p.CopyBytes}}, 202, &j)
	// Stop once two files are done, however fast or slow the machine is.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		var cur jobView
		e.call("GET", "/jobs/"+j.ID, nil, 200, &cur)
		if cur.Progress.Done >= 2 {
			break
		}
		if time.Now().After(deadline) || cur.Status != jobRunning {
			t.Fatalf("job never got going: %+v", cur)
		}
	}
	e.stop() // cancels the job; the journal stays
	e.s = nil
	e.cfg.FileDelay = 0
	e.start()
	var runs []runView
	e.call("GET", "/runs", nil, 200, &runs)
	if len(runs) != 1 || runs[0].Status != "interrupted" || !runs[0].Resumable || runs[0].Copied == 0 || runs[0].Copied == 6 {
		t.Fatalf("runs after restart: %+v", runs)
	}
	var r jobView
	e.call("POST", "/runs/"+runs[0].ID+"/resume", nil, 202, &r)
	r = e.wait(r.ID)
	if r.Status != jobSucceeded || r.RunID != runs[0].ID || r.Result.Copied+r.Result.AlreadyDone != 6 || r.Result.AlreadyDone == 0 {
		t.Fatalf("resume: %+v %+v", r, r.Result)
	}
	files, _ := filepath.Glob(filepath.Join(e.dst, "Documents", "*", "*", "*"))
	if len(files) != 6 {
		t.Fatalf("copied %d files: %v", len(files), files)
	}
	e.fails(req{method: "POST", path: "/api/v1/runs/" + runs[0].ID + "/resume"}, 409, "not_resumable")
}

func TestCancel(t *testing.T) {
	e := newEnv(t)
	e.s.cfg.FileDelay = 200 * time.Millisecond
	for i := 0; i < 5; i++ {
		e.file(fmt.Sprintf("f%d.txt", i), fmt.Sprint(i))
	}
	id := e.scan()
	p := e.plan(id)
	var j jobView
	e.call("POST", "/plans/"+id+"/apply", map[string]any{"confirm": map[string]any{"files": p.Counts.Copy, "bytes": p.CopyBytes}}, 202, &j)
	time.Sleep(250 * time.Millisecond)
	var c jobView
	e.call("POST", "/jobs/"+j.ID+"/cancel", nil, 200, &c)
	if c.Status != jobCancelled {
		t.Fatalf("cancel: %+v", c)
	}
	var runs []runView
	e.call("GET", "/runs", nil, 200, &runs)
	if runs[0].Status != "interrupted" || !runs[0].Resumable {
		t.Fatalf("run %+v", runs[0])
	}
	// No temp files left in the destination.
	filepath.Walk(e.dst, func(p string, info os.FileInfo, err error) error {
		if strings.HasPrefix(filepath.Base(p), ".valkyrie-tmp-") {
			t.Errorf("temp file left: %s", p)
		}
		return nil
	})
}

// ---- memory: learn, confirm, forget, outdated plans and rescan

func TestLearnConfirmForgetAndRescan(t *testing.T) {
	e := newEnv(t)
	e.file("shots/a.fff", "raw a") // a type Valkyrie doesn't know
	e.file("shots/b.fff", "raw b")
	e.file("notes.txt", "n")
	id := e.scan()
	a := e.rowFor(id, "a.fff")
	b := e.rowFor(id, "b.fff")
	if a.Category != "Others" {
		t.Fatalf("category %s", a.Category)
	}
	e.call("PATCH", "/plans/"+id+"/rows", map[string]any{"skip": []int{b.ID}}, 200, nil)
	var sg map[string]any
	e.call("POST", "/memory/suggestions", map[string]any{"plan_id": id, "row_id": a.ID, "category": "Raw"}, 200, &sg)
	if sg["kind"] != "ext" || sg["pattern"] != "fff" {
		t.Fatalf("suggestion %v", sg)
	}
	// A suggestion saves nothing.
	var mem struct {
		Rules []map[string]any `json:"rules"`
		Runs  []runView        `json:"runs"`
	}
	e.call("GET", "/memory", nil, 200, &mem)
	if len(mem.Rules) != 0 || e.plan(id).Outdated {
		t.Fatal("suggestion was saved or changed the plan")
	}
	e.fails(req{method: "POST", path: "/api/v1/memory/suggestions", body: map[string]any{"plan_id": id, "row_id": a.ID, "category": "../etc"}}, 400, "bad_request")
	e.fails(req{method: "POST", path: "/api/v1/memory/rules", body: map[string]any{"suggestion_id": "nope"}}, 404, "not_found")
	var conf struct {
		Rule     map[string]any `json:"rule"`
		Outdated []string       `json:"outdated_plans"`
	}
	e.call("POST", "/memory/rules", map[string]any{"suggestion_id": sg["id"]}, 200, &conf)
	if len(conf.Outdated) != 1 || conf.Outdated[0] != id || !e.plan(id).Outdated {
		t.Fatalf("confirm: %+v", conf)
	}
	// A suggestion is used once.
	e.fails(req{method: "POST", path: "/api/v1/memory/rules", body: map[string]any{"suggestion_id": sg["id"]}}, 404, "not_found")
	// Rescan uses the rule and keeps the exclusion.
	var j jobView
	e.call("POST", "/plans/"+id+"/rescan", nil, 202, &j)
	j = e.wait(j.ID)
	if j.Result == nil || j.Result.CarriedExclusions != 1 {
		t.Fatalf("rescan: %+v", j.Result)
	}
	nid := j.PlanID
	if e.plan(nid).Outdated {
		t.Fatal("new plan outdated")
	}
	if r := e.rowFor(nid, "a.fff"); r.Category != "Raw" || !strings.Contains(r.Reason, "learned rule") {
		t.Fatalf("row %+v", r)
	}
	if r := e.rowFor(nid, "b.fff"); !r.Excluded {
		t.Fatal("exclusion lost on rescan")
	}
	// A changed file loses its exclusion and is reported.
	os.WriteFile(filepath.Join(e.src, "shots", "b.fff"), []byte("raw b, edited"), 0o644)
	e.call("POST", "/plans/"+nid+"/rescan", nil, 202, &j)
	j = e.wait(j.ID)
	if len(j.Result.DroppedExclusions) != 1 || !strings.HasSuffix(j.Result.DroppedExclusions[0], "b.fff") {
		t.Fatalf("dropped: %+v", j.Result)
	}
	// Forget.
	ruleID := int(conf.Rule["id"].(float64))
	e.call("DELETE", fmt.Sprintf("/memory/rules/%d", ruleID), nil, 204, nil)
	e.fails(req{method: "DELETE", path: fmt.Sprintf("/api/v1/memory/rules/%d", ruleID)}, 404, "not_found")
	e.fails(req{method: "DELETE", path: "/api/v1/memory/rules/abc"}, 400, "bad_request")
	e.call("GET", "/memory", nil, 200, &mem)
	if len(mem.Rules) != 0 {
		t.Fatal("rule not forgotten")
	}
	// An outdated plan may still be applied.
	if v := e.apply(id); v.Status != jobSucceeded {
		t.Fatalf("outdated apply: %+v", v.Error)
	}
}

// ---- token file

func TestTokenFile(t *testing.T) {
	base := t.TempDir()
	cfg := Config{Home: filepath.Join(base, "home"), DrivesRoot: base}
	cfg.TokenFile = filepath.Join(base, "session.txt")
	if _, err := New(cfg); err == nil || !strings.Contains(err.Error(), TokenFileSuffix) {
		t.Fatalf("wrong suffix accepted: %v", err)
	}
	cfg.TokenFile = filepath.Join(base, "dev"+TokenFileSuffix)
	os.WriteFile(cfg.TokenFile, []byte("stale\n"), 0o644)
	s, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Warnings) != 1 {
		t.Fatalf("no warning for stale file: %v", s.Warnings)
	}
	b, _ := os.ReadFile(cfg.TokenFile)
	if strings.TrimSpace(string(b)) != s.Token() {
		t.Fatal("token file content")
	}
	assertOwnerOnly(t, cfg.TokenFile)
	go s.Serve()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.TokenFile); !os.IsNotExist(err) {
		t.Fatal("token file not removed on shutdown")
	}
	// A directory or link in the way is not removed.
	os.Mkdir(cfg.TokenFile, 0o700)
	if _, err := New(cfg); err == nil {
		t.Fatal("directory replaced")
	}
}

func TestFileTypes(t *testing.T) {
	e := newEnv(t)
	var got []fileTypeGroup
	e.call("GET", "/file-types", nil, 200, &got)
	if len(got) != len(rules.Categories) || got[0].Category != rules.Images || got[len(got)-1].Category != rules.Others {
		t.Fatalf("%+v", got)
	}
	total := 0
	for _, g := range got {
		total += len(g.Extensions)
		if g.Category == rules.Archives && !slices.Contains(g.Extensions, "zip") {
			t.Errorf("archives %v", g.Extensions)
		}
		if g.Category == rules.Others && len(g.Extensions) != 0 {
			t.Errorf("others %v", g.Extensions)
		}
	}
	if total != len(rules.BuiltinExtensions()) {
		t.Errorf("%d extensions, want %d", total, len(rules.BuiltinExtensions()))
	}
}

func TestSpeedMeter(t *testing.T) {
	var m speedMeter
	t0 := time.Unix(1000, 0)
	if got := m.add(t0, 0); got != 0 {
		t.Fatalf("first sample %d", got)
	}
	if got := m.add(t0.Add(200*time.Millisecond), 10<<20); got != 0 {
		t.Fatalf("too soon to measure: %d", got)
	}
	// 10 MB/s steady.
	for i := 1; i <= 100; i++ {
		got := m.add(t0.Add(time.Duration(i)*100*time.Millisecond), int64(i)*1<<20)
		if i == 100 && (got < 10<<20-1 || got > 10<<20+1) {
			t.Fatalf("steady speed %d", got)
		}
	}
	if len(m.samples) > 60 {
		t.Errorf("kept %d samples", len(m.samples))
	}
	// The drive slows to 1 MB/s: within one window the figure follows.
	b := int64(100 << 20)
	var got int64
	for i := 1; i <= 60; i++ {
		b += 1 << 20 / 10
		got = m.add(t0.Add(10*time.Second+time.Duration(i)*100*time.Millisecond), b)
	}
	if got < 900_000 || got > 1_200_000 {
		t.Errorf("after slowing: %d", got)
	}
	// A stall (checking a big file) reads as no speed, never negative.
	if got := (&speedMeter{samples: []speedSample{{t0, 5}}}).add(t0.Add(time.Second), 5); got != 0 {
		t.Errorf("stalled %d", got)
	}
}

func TestApplyTracker(t *testing.T) {
	tr := newApplyTracker(map[int]int64{2: 100, 5: 300})
	t0 := time.Unix(1000, 0)
	step := func(sec float64, row int, phase string, b, size int64) progress {
		return tr.update(t0.Add(time.Duration(sec*float64(time.Second))), apply.Progress{Row: row, Total: 6, Path: "p", Phase: phase, Bytes: b, Size: size})
	}
	check := func(got progress, done int, bytes int64, phase string, fb int64) {
		t.Helper()
		if got.Done != done || got.BytesDone != bytes || got.Phase != phase || got.FileBytes != fb || got.Total != 2 || got.BytesTotal != 400 {
			t.Fatalf("%+v", got)
		}
	}
	check(step(0, 2, apply.PhaseStart, 0, 100), 0, 0, "start", 0)
	check(step(0.5, 2, apply.PhaseCopy, 50, 100), 0, 50, "copying", 50)
	check(step(1, 2, apply.PhaseVerify, 30, 100), 0, 100, "verifying", 30)
	got := step(1, 5, apply.PhaseStart, 0, 300)
	check(got, 1, 100, "start", 0)
	got = step(2, 5, apply.PhaseCopy, 100, 300)
	check(got, 1, 200, "copying", 100)
	// 200 bytes in 2 s; 200 left.
	if got.BytesPerSec != 100 || got.ETASeconds != 2 || got.FileSize != 300 {
		t.Fatalf("speed %+v", got)
	}
}
