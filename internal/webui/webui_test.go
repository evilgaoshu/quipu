package webui

import (
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func TestPlaceholderWhenNotBuilt(t *testing.T) {
	h := Handler(fstest.MapFS{".gitkeep": {}})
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

func TestEmbeddedFSLoads(t *testing.T) {
	_ = FS() // must not panic, even with only .gitkeep
}
