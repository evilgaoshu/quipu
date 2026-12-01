package contract

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	_ "github.com/evilgaoshu/quipu/internal/server" // links every REST module and MCP tool
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata/ (additive changes only)")

const specPath = "../../docs/openapi.yaml"

func newApp(t *testing.T) *app.App {
	t.Helper()
	a, err := app.New(context.Background(), config.Default(t.TempDir()), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close() })
	return a
}

// ---- OpenAPI ----

type spec struct {
	OpenAPI string `yaml:"openapi"`
	Info    struct {
		Version string `yaml:"version"`
	} `yaml:"info"`
	Security   []map[string][]string           `yaml:"security"`
	Paths      map[string]map[string]yaml.Node `yaml:"paths"`
	Components struct {
		Schemas    map[string]schema    `yaml:"schemas"`
		Parameters map[string]parameter `yaml:"parameters"`
	} `yaml:"components"`
}

type schema struct {
	Type       any               `yaml:"type"`
	Properties map[string]schema `yaml:"properties"`
	Ref        string            `yaml:"$ref"`
}

type operation struct {
	OperationID string                 `yaml:"operationId"`
	Summary     string                 `yaml:"summary"`
	Tags        []string               `yaml:"tags"`
	Security    *[]map[string][]string `yaml:"security"`
	Parameters  []parameter            `yaml:"parameters"`
	Responses   map[string]yaml.Node   `yaml:"responses"`
	Deprecated  bool                   `yaml:"deprecated"`
}

type parameter struct {
	Ref  string `yaml:"$ref"`
	Name string `yaml:"name"`
	In   string `yaml:"in"`
}

var httpMethods = map[string]bool{"get": true, "put": true, "post": true, "delete": true, "options": true, "head": true, "patch": true, "trace": true}

func loadSpec(t *testing.T) *spec {
	t.Helper()
	b, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	var s spec
	if err := yaml.Unmarshal(b, &s); err != nil {
		t.Fatalf("%s: %v", specPath, err)
	}
	if !strings.HasPrefix(s.OpenAPI, "3.1") {
		t.Fatalf("%s: openapi %q, want 3.1.x", specPath, s.OpenAPI)
	}
	return &s
}

type specOp struct {
	operation
	Method, Path string
	Public       bool
	PathParams   []string
}

func (s *spec) operations(t *testing.T) []specOp {
	t.Helper()
	var out []specOp
	for path, item := range s.Paths {
		var shared []parameter
		if n, ok := item["parameters"]; ok {
			if err := n.Decode(&shared); err != nil {
				t.Fatalf("%s parameters: %v", path, err)
			}
		}
		for key, n := range item {
			if !httpMethods[key] {
				continue
			}
			var op operation
			if err := n.Decode(&op); err != nil {
				t.Fatalf("%s %s: %v", key, path, err)
			}
			so := specOp{operation: op, Method: strings.ToUpper(key), Path: path}
			sec := s.Security
			if op.Security != nil {
				sec = *op.Security
			}
			so.Public = len(sec) == 0
			for _, p := range append(append([]parameter(nil), shared...), op.Parameters...) {
				if p.Ref != "" {
					ref, ok := s.Components.Parameters[strings.TrimPrefix(p.Ref, "#/components/parameters/")]
					if !ok {
						t.Errorf("%s %s: unresolved parameter %s", so.Method, path, p.Ref)
					}
					p = ref
				}
				if p.In == "path" {
					so.PathParams = append(so.PathParams, p.Name)
				}
			}
			out = append(out, so)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].Method < out[j].Method
	})
	return out
}

var pathParam = regexp.MustCompile(`\{([^}]+)\}`)

// documented reports whether a route belongs to the frozen interface:
// /healthz, the REST API under /v1, and the OAuth authorization server
// (/oauth/..., /.well-known/...), except server-rendered pages and assets
// marked api.Internal().
func documented(r api.Route) bool {
	if r.Internal {
		return false
	}
	return r.Path == "/healthz" || strings.HasPrefix(r.Path, "/v1/") ||
		strings.HasPrefix(r.Path, "/oauth/") || strings.HasPrefix(r.Path, "/.well-known/")
}

// TestRESTRoutesMatchOpenAPI fails when a route is registered in code but
// missing from docs/openapi.yaml or the other way round, or when they
// disagree about authentication.
func TestRESTRoutesMatchOpenAPI(t *testing.T) {
	s := loadSpec(t)
	if s.Info.Version != api.APIVersion {
		t.Errorf("openapi info.version %q, api.APIVersion %q", s.Info.Version, api.APIVersion)
	}
	routes := api.Mount(http.NewServeMux(), newApp(t)).Routes()

	key := func(m, p string) string { return m + " " + p }
	code := map[string]api.Route{}
	for _, r := range routes {
		if documented(r) {
			code[key(r.Method, r.Path)] = r
		}
	}
	ops := s.operations(t)
	inSpec := map[string]specOp{}
	ids := map[string]string{}
	for _, op := range ops {
		k := key(op.Method, op.Path)
		inSpec[k] = op
		if op.OperationID == "" {
			t.Errorf("%s: no operationId", k)
		} else if prev, dup := ids[op.OperationID]; dup {
			t.Errorf("operationId %s used by %s and %s", op.OperationID, prev, k)
		}
		ids[op.OperationID] = k
		if op.Summary == "" || len(op.Tags) == 0 || len(op.Responses) == 0 {
			t.Errorf("%s: needs a summary, a tag and responses", k)
		}
		var want []string
		for _, m := range pathParam.FindAllStringSubmatch(op.Path, -1) {
			want = append(want, m[1])
		}
		got := append([]string(nil), op.PathParams...)
		sort.Strings(want)
		sort.Strings(got)
		if strings.Join(want, ",") != strings.Join(got, ",") {
			t.Errorf("%s: path parameters declared %v, template has %v", k, got, want)
		}
	}

	var missingSpec, missingCode, auth []string
	for k, r := range code {
		op, ok := inSpec[k]
		if !ok {
			missingSpec = append(missingSpec, k)
			continue
		}
		if op.Public != r.Public {
			auth = append(auth, fmt.Sprintf("%s: public in code=%v, in spec=%v (security: [] marks public operations)", k, r.Public, op.Public))
		}
		if op.Deprecated != r.Deprecated {
			auth = append(auth, fmt.Sprintf("%s: deprecated in code=%v, in spec=%v", k, r.Deprecated, op.Deprecated))
		}
	}
	for k := range inSpec {
		if _, ok := code[k]; !ok {
			missingCode = append(missingCode, k)
		}
	}
	report := func(what string, list []string) {
		if len(list) > 0 {
			sort.Strings(list)
			t.Errorf("%s:\n  %s", what, strings.Join(list, "\n  "))
		}
	}
	report("routes registered in code but missing from docs/openapi.yaml (document them)", missingSpec)
	report("operations in docs/openapi.yaml without a registered route (removing a 1.x route is a breaking change)", missingCode)
	report("authentication or deprecation mismatch", auth)
}

// TestRESTRoutesGolden records the route list so that removing a route from
// both the code and the specification is still caught.
func TestRESTRoutesGolden(t *testing.T) {
	var lines []string
	for _, r := range api.Mount(http.NewServeMux(), newApp(t)).Routes() {
		if !documented(r) {
			continue
		}
		l := r.Method + " " + r.Path
		if r.Public {
			l += " (public)"
		}
		lines = append(lines, l)
	}
	golden(t, "rest-routes.golden.json", lines, func(old []byte) []string {
		var prev []string
		_ = json.Unmarshal(old, &prev)
		cur := map[string]bool{}
		for _, l := range lines {
			cur[strings.TrimSuffix(l, " (public)")] = true
		}
		var br []string
		for _, l := range prev {
			if !cur[strings.TrimSuffix(l, " (public)")] {
				br = append(br, "route removed: "+l)
			}
		}
		return br
	})
}

// ---- golden files ----

// golden compares v (as indented JSON) with testdata/name. breaking lists
// the incompatible differences from the recorded version; they fail the test
// even with -update unless QUIPU_ALLOW_BREAKING=1.
func golden(t *testing.T, name string, v any, breaking func(old []byte) []string) {
	t.Helper()
	cur, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	cur = append(cur, '\n')
	path := filepath.Join("testdata", name)
	old, err := os.ReadFile(path)
	if err == nil && bytes.Equal(old, cur) {
		return
	}
	if err == nil {
		if br := breaking(old); len(br) > 0 && os.Getenv("QUIPU_ALLOW_BREAKING") != "1" {
			t.Errorf("%s: breaking changes to a frozen 1.x interface (docs/compatibility.md; deprecate instead):\n  %s",
				path, strings.Join(br, "\n  "))
			return
		}
	}
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, cur, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("updated %s", path)
		return
	}
	if err != nil {
		t.Fatalf("%s: %v (run `go test ./internal/contract -update`)", path, err)
	}
	t.Errorf("%s is out of date: the interface changed (first difference: %s).\n"+
		"If the change is intended and additive, run `go test ./internal/contract -update` and commit the golden file.",
		path, firstDiff(old, cur))
}

func firstDiff(a, b []byte) string {
	al, bl := strings.Split(string(a), "\n"), strings.Split(string(b), "\n")
	for i := 0; i < len(al) || i < len(bl); i++ {
		var x, y string
		if i < len(al) {
			x = al[i]
		}
		if i < len(bl) {
			y = bl[i]
		}
		if x != y {
			return fmt.Sprintf("line %d: recorded %q, now %q", i+1, strings.TrimSpace(x), strings.TrimSpace(y))
		}
	}
	return "none"
}

// TestOpenAPIRefsResolve checks that every $ref points at a component.
func TestOpenAPIRefsResolve(t *testing.T) {
	b, err := os.ReadFile(specPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				if strings.Contains(k, " ") && !strings.HasPrefix(path, "/paths") {
					// {description: a, b} parses as two keys: quote such text.
					t.Errorf("%s: key %q looks like an unquoted description containing \", \"", path, k)
				}
				if k == "$ref" {
					if ref, _ := c.(string); !resolves(doc, ref) {
						t.Errorf("%s: unresolved $ref %q", path, ref)
					}
					continue
				}
				walk(path+"/"+k, c)
			}
		case []any:
			for i, c := range x {
				walk(fmt.Sprintf("%s/%d", path, i), c)
			}
		}
	}
	walk("", doc)
}

func resolves(doc map[string]any, ref string) bool {
	if !strings.HasPrefix(ref, "#/") {
		return false
	}
	var cur any = doc
	for _, part := range strings.Split(strings.TrimPrefix(ref, "#/"), "/") {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		if cur, ok = m[part]; !ok {
			return false
		}
	}
	return true
}
