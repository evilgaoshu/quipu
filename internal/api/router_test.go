package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestRouterRoutesAndHeaders(t *testing.T) {
	mux := http.NewServeMux()
	r := &Router{mux: mux, auth: func(h http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
		})
	}}
	ok := func(w http.ResponseWriter, _ *http.Request) error { w.WriteHeader(http.StatusNoContent); return nil }
	sunset := time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC)
	r.Handle("POST /v1/b", ok)
	r.Handle("GET /v1/a/{id}", ok, Public())
	r.Handle("GET /v1/old", ok, Public(), Deprecated(Deprecation{Since: time.Unix(1700000000, 0), Sunset: sunset, Link: "/v1/a/{id}"}))
	r.Handle("GET /healthz", ok, Public())

	got := r.Routes()
	want := []Route{
		{Method: "GET", Path: "/healthz", Public: true},
		{Method: "GET", Path: "/v1/a/{id}", Public: true},
		{Method: "POST", Path: "/v1/b"},
		{Method: "GET", Path: "/v1/old", Public: true, Deprecated: true},
	}
	if len(got) != len(want) {
		t.Fatalf("routes = %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("route %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	do := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	// Unauthenticated responses carry the version header too.
	if rec := do("POST", "/v1/b"); rec.Code != 401 || rec.Header().Get(APIVersionHeader) != APIVersion {
		t.Errorf("POST /v1/b: %d %v", rec.Code, rec.Header())
	}
	if rec := do("GET", "/v1/a/1"); rec.Header().Get(APIVersionHeader) != "1" || rec.Header().Get("Deprecation") != "" {
		t.Errorf("GET /v1/a/1: %v", rec.Header())
	}
	if rec := do("GET", "/healthz"); rec.Header().Get(APIVersionHeader) != "" {
		t.Errorf("healthz is not versioned: %v", rec.Header())
	}
	rec := do("GET", "/v1/old")
	if rec.Header().Get("Deprecation") != "@1700000000" || rec.Header().Get("Sunset") != "Tue, 01 Jun 2027 00:00:00 GMT" ||
		rec.Header().Get("Link") != `</v1/a/{id}>; rel="deprecation"` {
		t.Errorf("deprecation headers: %v", rec.Header())
	}
}

func TestSplitPattern(t *testing.T) {
	cases := map[string][2]string{
		"GET /v1/x":             {"GET", "/v1/x"},
		"/v1/":                  {"", "/v1/"},
		"POST example.com/v1/y": {"POST", "/v1/y"},
	}
	for in, want := range cases {
		m, p := splitPattern(in)
		if m != want[0] || p != want[1] {
			t.Errorf("%q -> %q %q", in, m, p)
		}
	}
}
