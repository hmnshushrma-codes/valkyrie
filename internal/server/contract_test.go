package server

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// The route table, api/openapi.yaml and the Bruno collection in api/bruno
// must list exactly the same endpoints.

const apiDir = "../../api"

func routeSet(t *testing.T) map[string]bool {
	s := &Server{}
	out := map[string]bool{}
	for _, r := range s.Routes() {
		out[r.Method+" "+r.Path] = true
	}
	return out
}

type openAPI struct {
	Paths map[string]map[string]struct {
		OperationID string         `yaml:"operationId"`
		Security    *[]any         `yaml:"security"`
		Responses   map[string]any `yaml:"responses"`
	} `yaml:"paths"`
	Components struct {
		Schemas map[string]struct {
			Properties map[string]struct {
				Enum []string `yaml:"enum"`
			} `yaml:"properties"`
		} `yaml:"schemas"`
	} `yaml:"components"`
}

func loadOpenAPI(t *testing.T) openAPI {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(apiDir, "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var doc openAPI
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	return doc
}

func openAPISet(t *testing.T) map[string]bool {
	out := map[string]bool{}
	for path, ops := range loadOpenAPI(t).Paths {
		for method, op := range ops {
			if method == "parameters" {
				continue
			}
			if op.OperationID == "" {
				t.Errorf("%s %s has no operationId", method, path)
			}
			if _, ok := op.Responses["default"]; !ok {
				t.Errorf("%s %s has no default error response", method, path)
			}
			out[strings.ToUpper(method)+" "+path] = true
		}
	}
	return out
}

var (
	bruMethod = regexp.MustCompile(`(?m)^(get|post|put|patch|delete) \{\s*\n\s*url: \{\{baseUrl\}\}(\S*)`)
	bruVar    = regexp.MustCompile(`\{\{[A-Za-z]+\}\}`)
)

func brunoSet(t *testing.T) map[string]bool {
	out := map[string]bool{}
	err := filepath.WalkDir(filepath.Join(apiDir, "bruno"), func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".bru") || strings.Contains(p, "environments") || filepath.Base(p) == "collection.bru" {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		m := bruMethod.FindStringSubmatch(string(b))
		if m == nil {
			t.Errorf("%s: no request line", p)
			return nil
		}
		if !strings.Contains(string(b), "\ndocs {") {
			t.Errorf("%s: no notes", p)
		}
		path, _, _ := strings.Cut(m[2], "?")
		path = bruVar.ReplaceAllString(path, "{id}")
		key := strings.ToUpper(m[1]) + " " + path
		if out[key] {
			t.Errorf("%s: %s is in the collection twice", p, key)
		}
		out[key] = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func diff(a, b map[string]bool) []string {
	var out []string
	for k := range a {
		if !b[k] {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

func TestContractRoutesOpenAPIBruno(t *testing.T) {
	routes, spec, bru := routeSet(t), openAPISet(t), brunoSet(t)
	if d := diff(routes, spec); len(d) > 0 {
		t.Errorf("routes missing from openapi.yaml: %v", d)
	}
	if d := diff(spec, routes); len(d) > 0 {
		t.Errorf("openapi.yaml lists routes the server does not have: %v", d)
	}
	if d := diff(routes, bru); len(d) > 0 {
		t.Errorf("routes missing from the Bruno collection: %v", d)
	}
	if d := diff(bru, routes); len(d) > 0 {
		t.Errorf("Bruno requests for routes the server does not have: %v", d)
	}
}

// Only POST /session works without the token, in the spec and the server.
func TestContractAuth(t *testing.T) {
	for path, ops := range loadOpenAPI(t).Paths {
		for method, op := range ops {
			open := op.Security != nil && len(*op.Security) == 0
			if open != (path == "/session") {
				t.Errorf("%s %s: security does not match the server", method, path)
			}
		}
	}
}

// Every error code the server uses is in the spec's enum.
func TestContractErrorCodes(t *testing.T) {
	enum := map[string]bool{}
	for _, c := range loadOpenAPI(t).Components.Schemas["Error"].Properties["code"].Enum {
		enum[c] = true
	}
	re := regexp.MustCompile(`errf\(http\.Status\w+, "([a-z_]+)"`)
	files, _ := filepath.Glob("*.go")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, _ := os.ReadFile(f)
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			if !enum[m[1]] {
				t.Errorf("%s uses error code %q, which openapi.yaml does not list", f, m[1])
			}
		}
	}
}

// The committed example environment holds no token or personal paths.
func TestExampleEnvironmentIsClean(t *testing.T) {
	b, err := os.ReadFile(filepath.Join(apiDir, "bruno", "environments", "example.bru"))
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, bad := range []string{"/Users/", "/home/", `C:\`, "/private/", "/var/folders"} {
		if strings.Contains(s, bad) {
			t.Errorf("example environment contains a personal path (%s)", bad)
		}
	}
	tok := regexp.MustCompile(`(?m)^\s*token:\s*(\S+)`).FindStringSubmatch(s)
	if tok == nil || !strings.HasPrefix(tok[1], "paste-") {
		t.Errorf("example token must be a placeholder, got %v", tok)
	}
	entries, _ := os.ReadDir(filepath.Join(apiDir, "bruno", "environments"))
	for _, e := range entries {
		if e.Name() != "example.bru" {
			t.Logf("note: %s is git-ignored and will not be committed", e.Name())
		}
	}
}
