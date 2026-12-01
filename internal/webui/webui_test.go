package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPlaceholderWhenNotBuilt(t *testing.T) {
	h := Handler(fstest.MapFS{".keep": {}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "built without the Web UI") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestSPAFallback(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":      {Data: []byte("<html>app</html>")},
		"assets/app-1.js": {Data: []byte("console.log(1)")},
		"favicon.svg":     {Data: []byte("<svg/>")},
	}
	h := Handler(fsys)
	cases := []struct {
		path   string
		status int
		body   string
	}{
		{"/", 200, "app"},
		{"/memories/123", 200, "app"},
		{"/assets/app-1.js", 200, "console.log"},
		{"/favicon.svg", 200, "svg"},
		{"/missing.js", 404, ""},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", c.path, nil))
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), c.body) {
			t.Errorf("%s: %d %q", c.path, rec.Code, rec.Body)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/assets/app-1.js", nil))
	if !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Errorf("assets should be cached: %q", rec.Header().Get("Cache-Control"))
	}
}

func TestReservedPrefixesDoNotFallBack(t *testing.T) {
	built := Handler(fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}})
	placeholderOnly := Handler(fstest.MapFS{".keep": {}})
	for _, h := range []http.Handler{built, placeholderOnly} {
		for _, p := range []string{"/v1", "/v1/", "/v1/nope", "/mcp", "/mcp/x", "/healthz", "/healthz/x", "/v1/../v1/x"} {
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
			if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "app") || strings.Contains(rec.Body.String(), "Web UI") {
				t.Errorf("%s: %d %q", p, rec.Code, rec.Body)
			}
		}
	}
	// Look-alike prefixes are ordinary SPA routes.
	for _, p := range []string{"/v1beta", "/mcpx", "/memories/v1"} {
		rec := httptest.NewRecorder()
		built.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "app") {
			t.Errorf("%s: %d %q", p, rec.Code, rec.Body)
		}
	}
}

func TestNonGETRejected(t *testing.T) {
	h := Handler(fstest.MapFS{"index.html": {Data: []byte("<html>app</html>")}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/memories", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", rec.Code)
	}
}

func TestContentSecurityPolicy(t *testing.T) {
	h := Handler(fstest.MapFS{"index.html": {Data: []byte(`<!doctype html><html><head><title>Q</title></head><body></body></html>`)}})
	nonces := map[string]bool{}
	for _, p := range []string{"/", "/memories/1", "/index.html"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		csp := rec.Header().Get("Content-Security-Policy")
		for _, want := range []string{"default-src 'self'", "script-src 'self';", "frame-ancestors 'none'", "object-src 'none'", "base-uri 'none'"} {
			if !strings.Contains(csp, want) {
				t.Errorf("%s: CSP %q lacks %q", p, csp, want)
			}
		}
		if strings.Contains(csp, "unsafe-") {
			t.Errorf("%s: CSP %q allows unsafe sources", p, csp)
		}
		i := strings.Index(csp, "'nonce-")
		if i < 0 {
			t.Fatalf("%s: no nonce in %q", p, csp)
		}
		nonce := csp[i+len("'nonce-"):]
		nonce = nonce[:strings.Index(nonce, "'")]
		if !strings.Contains(rec.Body.String(), `<head><meta name="csp-nonce" content="`+nonce+`">`) {
			t.Errorf("%s: page lacks the nonce meta: %s", p, rec.Body)
		}
		nonces[nonce] = true
	}
	if len(nonces) != 3 {
		t.Errorf("nonces are reused: %v", nonces)
	}
	// The placeholder page admits its own stylesheet by hash only.
	rec := httptest.NewRecorder()
	Handler(fstest.MapFS{".keep": {}}).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "style-src 'sha256-") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Errorf("placeholder CSP %q", csp)
	}
}

func TestEmbeddedFSLoads(t *testing.T) {
	_ = FS() // must not panic, even with only .keep
}
