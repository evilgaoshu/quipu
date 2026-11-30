package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSlug(t *testing.T) {
	cases := map[string]string{
		"Quickstart":                   "quickstart",
		"`[server]`":                   "server",
		"Backups and upgrades":         "backups-and-upgrades",
		"1. Set up and sign in":        "1-set-up-and-sign-in",
		"`quipu init` options":         "quipu-init-options",
		"With and without Quipu":       "with-and-without-quipu",
		"Reverse proxy and TLS":        "reverse-proxy-and-tls",
		"What `[REDACTED]` means, too": "what-redacted-means-too",
	}
	for in, want := range cases {
		if got := slug(plainMarkdown(in)); got != want {
			t.Errorf("slug(%q) = %q, want %q", in, got, want)
		}
	}
	s := newSlugger()
	if a, b := s.next("Setup"), s.next("Setup"); a != "setup" || b != "setup-1" {
		t.Errorf("duplicates: %s %s", a, b)
	}
}

func TestResolver(t *testing.T) {
	r := newResolver(map[string]string{"harness-support": "/docs/", "quickstart": "/docs/quickstart/#"})
	cases := []struct{ source, dest, want string }{
		{"docs/deploy.md", "configuration.md#capture", "/docs/configuration/#capture"},
		{"docs/deploy.md", "../README.md#quickstart", "/docs/quickstart/"},
		{"README.md", "docs/harness-setup.md", "/docs/harness-setup/"},
		{"README.md", "#harness-support", "/docs/#harness-support"},
		{"README.md", "#roadmap", githubURL + "#roadmap"},
		{"README.md", "docs/design.md", blobURL + "docs/design.md"},
		{"README.md", "LICENSE", blobURL + "LICENSE"},
		{"docs/compatibility.md", "openapi.yaml", "/docs/openapi.yaml"},
		{"docs/compatibility.md", "api.md", "/docs/api/"},
		{"docs/deploy.md", "#the-image", "#the-image"},
		{"docs/x.md", "https://example.com/a", "https://example.com/a"},
		{"docs/openapi.yaml", blobURL + "docs/compatibility.md", "/docs/compatibility/"},
		{"docs/openapi.yaml", blobURL + "CONTRIBUTING.md", blobURL + "CONTRIBUTING.md"},
	}
	for _, c := range cases {
		if got := r(c.source, c.dest); got != c.want {
			t.Errorf("%s -> %s = %q, want %q", c.source, c.dest, got, c.want)
		}
	}
}

func TestCheckDir(t *testing.T) {
	dir := t.TempDir()
	write := func(p, s string) {
		full := filepath.Join(dir, filepath.FromSlash(p))
		os.MkdirAll(filepath.Dir(full), 0o755)
		if err := os.WriteFile(full, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", `<a href="/docs/">d</a><a href="/docs/a/#x">ok</a><a href="/docs/a/#nope">bad anchor</a><a href="/missing">gone</a><a href="https://example.com/x">ext</a><link href="/assets/s.css?v=1">`)
	write("docs/index.html", `<a href="a/">rel</a><a href="#top">self</a><h1 id="top">t</h1>`)
	write("docs/a/index.html", `<h2 id="x">x</h2><a href="../">up</a><a href="https://quipumem.com/docs/a/">abs</a>`)
	write("assets/s.css", `body{}`)
	n, broken, err := CheckDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if n != 3 || len(broken) != 2 || !strings.Contains(broken[0], "#nope") || !strings.Contains(broken[1], "/missing") {
		t.Errorf("pages %d, broken %v", n, broken)
	}
}

// TestBuildRepository builds the real documentation and requires every
// internal link to resolve.
func TestBuildRepository(t *testing.T) {
	out := t.TempDir()
	if err := Build("../..", out, "test"); err != nil {
		t.Fatal(err)
	}
	n, broken, err := CheckDir(out)
	if err != nil {
		t.Fatal(err)
	}
	if len(broken) > 0 {
		t.Errorf("%d broken links:\n%s", len(broken), strings.Join(broken, "\n"))
	}
	if n < len(pages) {
		t.Errorf("checked %d pages", n)
	}
	for _, p := range pages {
		b, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(strings.TrimPrefix(p.URL(), "/")), "index.html"))
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		if !strings.Contains(s, "<h1>"+p.Title+"</h1>") || strings.Contains(s, "?v=dev") {
			t.Errorf("%s: unexpected page", p.URL())
		}
		// No inline scripts (the CSP forbids them) and no third-party assets.
		for _, bad := range []string{"<script>", "<style", "fonts.googleapis", "unpkg.com", "jsdelivr", "cdnjs"} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q", p.URL(), bad)
			}
		}
	}
	api, _ := os.ReadFile(filepath.Join(out, "docs", "api", "index.html"))
	for _, want := range []string{`id="op-createMemory"`, `id="schema-Memory"`, `<span class="api-method api-post">POST</span> <code>/v1/search</code>`} {
		if !strings.Contains(string(api), want) {
			t.Errorf("API page lacks %s", want)
		}
	}
	if _, err := os.Stat(filepath.Join(out, "docs", "search-index.json")); err != nil {
		t.Error(err)
	}
}
