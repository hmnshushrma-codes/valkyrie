package repo_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The author's own pages, the only other sites the page links to.
var creatorLinks = map[string]bool{
	"https://www.instagram.com/oye.nino/": true,
	"https://www.youtube.com/@oye_nino":   true,
	"https://oyenino.com/":                true,
}

// The project page makes the same promises as the app: nothing loaded from
// other sites, no scripts, no trackers, and every local link works.
func TestSitePage(t *testing.T) {
	page, err := os.ReadFile("site/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(page)
	for _, banned := range []string{"<script", "<iframe", "@import", "fonts.googleapis", "google-analytics", "googletagmanager", "gtag(", "plausible.io", "http://"} {
		if strings.Contains(strings.ToLower(html), banned) {
			t.Errorf("page contains %q", banned)
		}
	}
	if !strings.Contains(html, `Content-Security-Policy" content="default-src 'none'`) {
		t.Error("page needs its strict CSP")
	}
	css, _ := os.ReadFile("site/style.css")
	if strings.Contains(string(css), "url(") || strings.Contains(string(css), "@import") {
		t.Error("stylesheet must not load anything")
	}

	// src and href: local files must exist; remote links only to the project.
	ids := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bid="([^"]+)"`).FindAllStringSubmatch(html, -1) {
		ids[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`\b(src|href)="([^"]*)"`).FindAllStringSubmatch(html, -1) {
		attr, link := m[1], m[2]
		switch {
		case strings.HasPrefix(link, "#"):
			if !ids[link[1:]] {
				t.Errorf("broken anchor %s", link)
			}
		case strings.HasPrefix(link, "https://"):
			if attr == "src" {
				t.Errorf("remote resource %s", link)
			}
			if !strings.HasPrefix(link, "https://github.com/hmnshushrma-codes/valkyrie") && !creatorLinks[link] {
				t.Errorf("unexpected external link %s", link)
			}
		case link == "./":
		default:
			if _, err := os.Stat(filepath.Join("site", link)); err != nil {
				t.Errorf("missing %s", link)
			}
		}
	}
	// Every image has alt text.
	for _, img := range regexp.MustCompile(`<img\b[^>]*>`).FindAllString(html, -1) {
		if !strings.Contains(img, "alt=") {
			t.Errorf("image without alt: %s", img)
		}
	}
	// Files linked on GitHub exist in the repo.
	for _, m := range regexp.MustCompile(`valkyrie/blob/main/([\w./-]+)`).FindAllStringSubmatch(html, -1) {
		if _, err := os.Stat(m[1]); err != nil {
			t.Errorf("page links to %s, which is not in the repo", m[1])
		}
	}
	// Keep the page light.
	var total int64
	filepath.Walk("site", func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	if total > 3<<20 {
		t.Errorf("site is %d bytes; keep it under 3 MiB", total)
	}
}
