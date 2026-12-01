// Package importexport serves POST /v1/import and GET /v1/export (users
// only; agents get 403). See internal/importexport for the formats.
package importexport

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	ie "github.com/evilgaoshu/quipu/internal/importexport"
)

func init() { api.RegisterModule("importexport", Register) }

func requireUser(p *domain.Principal) error {
	if p == nil || p.Type == "" {
		return domain.Unauthenticatedf("authentication required")
	}
	if !p.IsUser() {
		return domain.Forbiddenf("import and export require a signed-in user, not an agent API key")
	}
	return nil
}

func parseBool(name, v string) (bool, error) {
	if strings.TrimSpace(v) == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, domain.InvalidFieldf(name, "%s must be true or false", name)
	}
	return b, nil
}

// lazyWriter sets the response headers on the first write, so that errors
// raised before any output are still sent as JSON errors.
type lazyWriter struct {
	w       http.ResponseWriter
	headers func(http.Header)
	started bool
}

func (l *lazyWriter) Write(b []byte) (int, error) {
	if !l.started {
		l.started = true
		l.headers(l.w.Header())
		l.w.WriteHeader(http.StatusOK)
	}
	return l.w.Write(b)
}

type bufFile struct {
	*bytes.Buffer
}

func (bufFile) Close() error { return nil }

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	// POST /v1/import: multipart/form-data with a "file" part and optional
	// fields format, project_id, dry_run, project_by; or the raw file as the
	// body with the same options as query parameters.
	r.Handle("POST /v1/import", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("data import")
		}
		p := api.PrincipalFrom(req.Context())
		if err := requireUser(p); err != nil {
			return err
		}
		req.Body = http.MaxBytesReader(w, req.Body, ie.MaxImportBytes+1<<20)
		opt := func(name string) string { return req.URL.Query().Get(name) }
		var (
			body io.Reader
			name string
		)
		mt, _, _ := mime.ParseMediaType(req.Header.Get("Content-Type"))
		if mt == "multipart/form-data" {
			if err := req.ParseMultipartForm(8 << 20); err != nil {
				var mbe *http.MaxBytesError
				if errors.As(err, &mbe) {
					return api.Errorf(http.StatusRequestEntityTooLarge, api.CodePayloadTooLarge, "import file exceeds %d MiB", ie.MaxImportBytes>>20)
				}
				return domain.Invalidf("invalid multipart form: %v", err)
			}
			defer req.MultipartForm.RemoveAll()
			f, hdr, err := req.FormFile("file")
			if err != nil {
				return domain.InvalidFieldf("file", "multipart form needs a \"file\" part")
			}
			defer f.Close()
			body, name = f, hdr.Filename
			opt = func(n string) string {
				if v := req.FormValue(n); v != "" {
					return v
				}
				return req.URL.Query().Get(n)
			}
		} else {
			body, name = req.Body, req.URL.Query().Get("filename")
		}
		dry, err := parseBool("dry_run", opt("dry_run"))
		if err != nil {
			return err
		}
		format := opt("format")
		if format == "" {
			switch mt {
			case "text/markdown":
				format = ie.FormatMarkdown
			case "application/x-ndjson", "application/jsonl":
				// Could be quipu-jsonl or OpenMemory JSONL: detect.
			}
		}
		rep, err := a.ImportExport.Import(req.Context(), p, body, ie.ImportOptions{
			Format: format, ProjectID: opt("project_id"), DryRun: dry, ProjectBy: opt("project_by"), Name: name,
		})
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return api.Errorf(http.StatusRequestEntityTooLarge, api.CodePayloadTooLarge, "import file exceeds %d MiB", ie.MaxImportBytes>>20)
			}
			return err
		}
		api.WriteJSON(w, http.StatusOK, rep)
		return nil
	}, api.ReadTimeout(a.Config.Server.ImportReadTimeout.D()))

	// GET /v1/export?project_id=a,b&format=quipu-jsonl|markdown&status=...
	r.Handle("GET /v1/export", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("data export")
		}
		p := api.PrincipalFrom(req.Context())
		if err := requireUser(p); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		var statuses []domain.MemoryStatus
		for _, s := range api.QueryList(req, "status") {
			if s == "all" {
				statuses = nil
				break
			}
			statuses = append(statuses, domain.MemoryStatus(s))
		}
		format := strings.ToLower(req.URL.Query().Get("format"))
		if format == "" {
			format = ie.FormatJSONL
		}
		opts := ie.ExportOptions{Format: format, ProjectIDs: api.QueryList(req, "project_id"), Statuses: statuses}
		stamp := time.Now().UTC().Format("20060102-150405")
		switch format {
		case ie.FormatJSONL, "jsonl":
			lw := &lazyWriter{w: w, headers: func(h http.Header) {
				h.Set("Content-Type", "application/x-ndjson; charset=utf-8")
				h.Set("Content-Disposition", `attachment; filename="quipu-export-`+stamp+`.jsonl"`)
				h.Set("Cache-Control", "no-store")
			}}
			if err := a.ImportExport.Export(req.Context(), p, opts, lw, nil); err != nil {
				if lw.started {
					api.LoggerFrom(req.Context()).Error("export failed mid-stream", "err", err)
					return nil
				}
				return err
			}
			if !lw.started {
				_, _ = lw.Write(nil)
			}
			return nil
		case ie.FormatMarkdown, "md":
			files := map[string]*bytes.Buffer{}
			err := a.ImportExport.Export(req.Context(), p, opts, nil, func(name string) (io.WriteCloser, error) {
				b := &bytes.Buffer{}
				files[name] = b
				return bufFile{b}, nil
			})
			if err != nil {
				return err
			}
			w.Header().Set("Cache-Control", "no-store")
			if len(files) == 1 {
				for name, b := range files {
					w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
					w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(b.Bytes())
				}
				return nil
			}
			names := make([]string, 0, len(files))
			for n := range files {
				names = append(names, n)
			}
			sort.Strings(names)
			var zb bytes.Buffer
			zw := zip.NewWriter(&zb)
			for _, n := range names {
				f, err := zw.Create(n)
				if err != nil {
					return err
				}
				if _, err := f.Write(files[n].Bytes()); err != nil {
					return err
				}
			}
			if err := zw.Close(); err != nil {
				return err
			}
			w.Header().Set("Content-Type", "application/zip")
			w.Header().Set("Content-Disposition", `attachment; filename="quipu-export-`+stamp+`.zip"`)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zb.Bytes())
			return nil
		default:
			return domain.InvalidFieldf("format", "format %q: want quipu-jsonl|markdown", format)
		}
	})
}
