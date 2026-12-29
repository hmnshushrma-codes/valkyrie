// Command release cross-compiles Valkyrie and packs reproducible archives.
// It publishes nothing.
//
//	go run ./tools/release build -version v0.1.0 -out dist-release
//	go run ./tools/release smoke  -bin dist-release/valkyrie_v0.1.0_linux_amd64/valkyrie
//
// build expects the web UI to be built already (make ui). Archives have
// fixed timestamps, owners and order, so the same commit, Go version and
// UI build give byte-identical files.
package main

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
)

var targets = []struct{ OS, Arch string }{
	{"linux", "amd64"}, {"linux", "arm64"},
	{"darwin", "amd64"}, {"darwin", "arm64"},
	{"windows", "amd64"}, {"windows", "arm64"},
}

// Fixed time for archive entries: 2000-01-01, so archives don't depend on
// when they were built.
var epoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: release build|smoke [flags]")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "build":
		err = build(os.Args[2:])
	case "smoke":
		err = smoke(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "release:", err)
		os.Exit(1)
	}
}

var versionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]{0,63}$`)

func build(args []string) error {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	version := fs.String("version", "", "version to stamp, for example v0.1.0")
	out := fs.String("out", "dist-release", "output folder (must not exist)")
	fs.Parse(args)
	if !versionRE.MatchString(*version) {
		return fmt.Errorf("-version %q: use letters, digits, '.', '_', '+' or '-'", *version)
	}
	if _, err := os.Stat("internal/webui/dist/index.html"); err != nil {
		return errors.New("the web UI is not built; run `make ui` first")
	}
	if _, err := os.Stat(*out); err == nil {
		return fmt.Errorf("%s already exists", *out)
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return err
	}
	var sums []string
	for _, t := range targets {
		name := fmt.Sprintf("valkyrie_%s_%s_%s", *version, t.OS, t.Arch)
		dir := filepath.Join(*out, name)
		exe := "valkyrie"
		if t.OS == "windows" {
			exe += ".exe"
		}
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false",
			"-ldflags", "-s -w -buildid= -X main.version="+*version,
			"-o", filepath.Join(dir, exe), "./cmd/valkyrie")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS="+t.OS, "GOARCH="+t.Arch, "GOFLAGS=")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s/%s: %w", t.OS, t.Arch, err)
		}
		files := map[string]string{exe: filepath.Join(dir, exe)}
		for _, doc := range []string{"README.md", "LICENSE", "SECURITY.md"} {
			if _, err := os.Stat(doc); err == nil {
				files[doc] = doc
			}
		}
		archive := filepath.Join(*out, name+".tar.gz")
		var err error
		if t.OS == "windows" {
			archive = filepath.Join(*out, name+".zip")
			err = writeZip(archive, name, files)
		} else {
			err = writeTarGz(archive, name, files)
		}
		if err != nil {
			return err
		}
		sum, err := fileSHA256(archive)
		if err != nil {
			return err
		}
		sums = append(sums, sum+"  "+filepath.Base(archive))
		fmt.Printf("%s  %s\n", sum, filepath.Base(archive))
	}
	sort.Strings(sums)
	return os.WriteFile(filepath.Join(*out, "SHA256SUMS"), []byte(strings.Join(sums, "\n")+"\n"), 0o644)
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func writeTarGz(path, prefix string, files map[string]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, _ := gzip.NewWriterLevel(f, gzip.BestCompression)
	gz.ModTime = epoch
	tw := tar.NewWriter(gz)
	for _, name := range sortedKeys(files) {
		b, err := os.ReadFile(files[name])
		if err != nil {
			return err
		}
		mode := int64(0o644)
		if name == "valkyrie" {
			mode = 0o755
		}
		hdr := &tar.Header{Name: prefix + "/" + name, Mode: mode, Size: int64(len(b)), ModTime: epoch, Typeflag: tar.TypeReg, Format: tar.FormatPAX, Uname: "root", Gname: "root"}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if _, err := tw.Write(b); err != nil {
			return err
		}
	}
	if err := tw.Close(); err != nil {
		return err
	}
	if err := gz.Close(); err != nil {
		return err
	}
	return f.Close()
}

func writeZip(path, prefix string, files map[string]string) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for _, name := range sortedKeys(files) {
		b, err := os.ReadFile(files[name])
		if err != nil {
			return err
		}
		w, err := zw.CreateHeader(&zip.FileHeader{Name: prefix + "/" + name, Method: zip.Deflate, Modified: epoch})
		if err != nil {
			return err
		}
		if _, err := w.Write(b); err != nil {
			return err
		}
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return f.Close()
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// smoke runs a native release binary: --version, then serve once in a temp
// VALKYRIE_HOME, checking the UI, the token, and the Host check.
func smoke(args []string) error {
	fs := flag.NewFlagSet("smoke", flag.ExitOnError)
	bin := fs.String("bin", "", "path to the valkyrie binary for this OS")
	want := fs.String("version", "", "expected version")
	fs.Parse(args)
	if *bin == "" {
		return errors.New("-bin is required")
	}
	abs, err := filepath.Abs(*bin)
	if err != nil {
		return err
	}
	out, err := exec.Command(abs, "--version").CombinedOutput()
	if err != nil {
		return fmt.Errorf("--version: %v\n%s", err, out)
	}
	wantPrefix := fmt.Sprintf("valkyrie %s (%s/%s,", *want, runtime.GOOS, runtime.GOARCH)
	if *want != "" && !strings.HasPrefix(string(out), wantPrefix) {
		return fmt.Errorf("--version printed %q, want prefix %q", out, wantPrefix)
	}
	fmt.Print("--version: ", string(out))

	tmp, err := os.MkdirTemp("", "valkyrie-smoke-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	tokenFile := filepath.Join(tmp, "smoke.valkyrie-token")
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, abs, "serve", "--port", "0", "--no-open", "--token-file", tokenFile)
	cmd.Env = append(os.Environ(), "VALKYRIE_HOME="+filepath.Join(tmp, "home"))
	cmd.Dir = tmp
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stdin, err := cmd.StdinPipe() // kept open: release builds ignore EOF, but don't rely on it
	if err != nil {
		return err
	}
	defer stdin.Close()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		cmd.Process.Kill()
		cmd.Wait()
	}()
	urlRE := regexp.MustCompile(`running at (http://127\.0\.0\.1:\d+)`)
	sc := bufio.NewScanner(stdout)
	var base string
	for base == "" && sc.Scan() {
		if m := urlRE.FindStringSubmatch(sc.Text()); m != nil {
			base = m[1]
		}
	}
	if base == "" {
		return errors.New("serve did not print its address")
	}
	go io.Copy(io.Discard, stdout)
	var token []byte
	for i := 0; i < 100; i++ {
		if token, err = os.ReadFile(tokenFile); err == nil && len(token) > 0 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(token) == 0 {
		return errors.New("token file was not written")
	}
	check := func(path, host, auth string, want int, body string) error {
		req, _ := http.NewRequest("GET", base+path, nil)
		if host != "" {
			req.Host = host
		}
		if auth != "" {
			req.Header.Set("Authorization", "Bearer "+auth)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != want || !bytes.Contains(b, []byte(body)) {
			return fmt.Errorf("GET %s (host %q): %d %.200q, want %d containing %q", path, host, resp.StatusCode, b, want, body)
		}
		fmt.Printf("GET %-16s host=%-20q -> %d\n", path, host, resp.StatusCode)
		return nil
	}
	tok := strings.TrimSpace(string(token))
	for _, c := range []struct {
		path, host, auth string
		code             int
		body             string
	}{
		{"/", "", "", 200, "<div id=\"root\">"},
		{"/api/v1/health", "", "", 401, "unauthorized"},
		{"/api/v1/health", "", tok, 200, "\"config_writable\""},
		{"/api/v1/health", "evil.example:80", tok, 403, "forbidden_host"},
	} {
		if err := check(c.path, c.host, c.auth, c.code, c.body); err != nil {
			return err
		}
	}
	fmt.Println("smoke test passed")
	return nil
}
