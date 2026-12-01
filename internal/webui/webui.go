// Package webui serves the embedded Web UI at /.
//
// The React app in web/ is built with `make web`, which copies its output to
// internal/webui/dist before `go build` embeds it. Without a build, dist only
// holds .keep and a placeholder page is served.
//
// Unknown paths without a file extension fall back to index.html so client
// side routing works. Paths under the API (/v1) and MCP (/mcp) prefixes never
// fall back: a typo in an API URL must yield 404, not the HTML app.
package webui

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"time"
)

//go:embed all:dist
var distFS embed.FS

// FS returns the embedded dist directory.
func FS() fs.FS {
	sub, err := fs.Sub(distFS, "dist")
	if err != nil {
		panic(err)
	}
	return sub
}

// Built reports whether a real UI build is embedded.
func Built(fsys fs.FS) bool {
	_, err := fs.Stat(fsys, "index.html")
	return err == nil
}

// Handler serves fsys (an SPA build) or the placeholder page.
func Handler(fsys fs.FS) http.Handler {
	built := Built(fsys)
	files := http.FileServerFS(fsys)
	var index []byte
	if built {
		index, _ = fs.ReadFile(fsys, "index.html")
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if reserved(r.URL.Path) {
			http.NotFound(w, r)
			return
		}
		if !built {
			w.Header().Set("Content-Security-Policy", placeholderCSP)
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			if r.URL.Path != "/" {
				w.WriteHeader(http.StatusNotFound)
			}
			_, _ = w.Write([]byte(placeholder))
			return
		}
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(fsys, p); err != nil {
			if path.Ext(p) != "" {
				http.NotFound(w, r)
				return
			}
			p = "index.html" // SPA route
		}
		if p == "index.html" {
			serveIndex(w, r, index)
			return
		}
		if strings.HasPrefix(p, "assets/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

// CSP returns the Content-Security-Policy of the app page. Scripts and
// stylesheets only come from the server itself; nonce admits the style
// elements the app inserts at run time (Radix dialogs lock scrolling with
// one), which read it from the csp-nonce meta tag.
func CSP(nonce string) string {
	return "default-src 'self'; script-src 'self'; style-src 'self' 'nonce-" + nonce + "'; " +
		"img-src 'self' data:; font-src 'self'; connect-src 'self'; manifest-src 'self'; worker-src 'self'; " +
		"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
}

// serveIndex serves the app page with a fresh CSP nonce.
func serveIndex(w http.ResponseWriter, r *http.Request, index []byte) {
	b := make([]byte, 18)
	_, _ = rand.Read(b)
	nonce := base64.StdEncoding.EncodeToString(b)
	meta := []byte(`<meta name="csp-nonce" content="` + nonce + `">`)
	page := make([]byte, 0, len(index)+len(meta))
	if i := bytes.Index(bytes.ToLower(index), []byte("<head>")); i >= 0 {
		i += len("<head>")
		page = append(append(append(page, index[:i]...), meta...), index[i:]...)
	} else {
		page = append(append(page, meta...), index...)
	}
	h := w.Header()
	h.Set("Content-Security-Policy", CSP(nonce))
	h.Set("Cache-Control", "no-cache")
	h.Set("Content-Type", "text/html; charset=utf-8")
	http.ServeContent(w, r, "index.html", time.Time{}, bytes.NewReader(page))
}

// placeholderCSP admits exactly the placeholder page's inline stylesheet.
var placeholderCSP = func() string {
	css := placeholder[strings.Index(placeholder, "<style>")+len("<style>") : strings.Index(placeholder, "</style>")]
	sum := sha256.Sum256([]byte(css))
	return "default-src 'none'; style-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; " +
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
}()

// reservedPrefixes are owned by other handlers and must never be answered
// with the SPA.
var reservedPrefixes = []string{"/v1", "/mcp", "/healthz"}

func reserved(p string) bool {
	p = path.Clean("/" + p)
	for _, pre := range reservedPrefixes {
		if p == pre || strings.HasPrefix(p, pre+"/") {
			return true
		}
	}
	return false
}

// Mount registers the UI as the catch-all route on mux.
func Mount(mux *http.ServeMux) {
	mux.Handle("/", Handler(FS()))
}

const placeholder = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Quipu</title>
<style>
body{font-family:system-ui,sans-serif;max-width:40rem;margin:4rem auto;padding:0 1rem;line-height:1.5;color:#222}
code{background:#f3f3f3;padding:.1rem .3rem;border-radius:3px}
</style>
</head>
<body>
<h1>Quipu</h1>
<p>The server is running, but this binary was built without the Web UI.</p>
<p>Build it with <code>make web</code> and rebuild, or use the API at <code>/v1</code> and MCP at <code>/mcp</code>.
Health: <a href="/healthz"><code>/healthz</code></a>.</p>
</body>
</html>
`
