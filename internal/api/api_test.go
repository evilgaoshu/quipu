package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		err    error
		status int
		code   string
	}{
		{domain.Invalidf("bad"), 400, CodeInvalidArgument},
		{domain.Unauthenticatedf("who"), 401, CodeUnauthenticated},
		{domain.Forbiddenf("no"), 403, CodeForbidden},
		{domain.NotFoundf("gone"), 404, CodeNotFound},
		{fmt.Errorf("wrapped: %w", domain.Conflictf("dup")), 409, CodeConflict},
		{Errorf(418, "teapot", "short and stout"), 418, "teapot"},
		{errors.New("db exploded: secret detail"), 500, CodeInternal},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		WriteError(rec, httptest.NewRequest("GET", "/", nil), c.err)
		if rec.Code != c.status || !strings.Contains(rec.Body.String(), `"code":"`+c.code+`"`) {
			t.Errorf("%v: %d %s", c.err, rec.Code, rec.Body)
		}
		if c.status == 500 && strings.Contains(rec.Body.String(), "secret detail") {
			t.Error("internal error details leaked")
		}
		if !strings.HasPrefix(rec.Body.String(), `{"error":{"code":`) {
			t.Errorf("envelope: %s", rec.Body)
		}
	}
	// Domain messages are passed through unwrapped.
	rec := httptest.NewRecorder()
	WriteError(rec, httptest.NewRequest("GET", "/", nil), fmt.Errorf("ctx: %w", domain.NotFoundf("memory not found")))
	if !strings.Contains(rec.Body.String(), `"message":"memory not found"`) {
		t.Errorf("message: %s", rec.Body)
	}
}

func TestDecodeJSON(t *testing.T) {
	type in struct {
		Name string `json:"name"`
	}
	cases := map[string]struct {
		body, ctype string
		status      int
	}{
		"ok":            {`{"name":"x"}`, "application/json", 0},
		"empty":         {``, "application/json", 400},
		"unknown field": {`{"nam":"x"}`, "application/json", 400},
		"trailing":      {`{"name":"x"} {}`, "application/json", 400},
		"wrong type":    {`{"name":"x"}`, "text/plain", 415},
		"too large":     {`{"name":"` + strings.Repeat("a", MaxBodyBytes) + `"}`, "", 413},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/", strings.NewReader(c.body))
			if c.ctype != "" {
				req.Header.Set("Content-Type", c.ctype)
			}
			var v in
			err := DecodeJSON(httptest.NewRecorder(), req, &v)
			if c.status == 0 {
				if err != nil || v.Name != "x" {
					t.Errorf("err=%v v=%+v", err, v)
				}
				return
			}
			var ae *Error
			if !errors.As(err, &ae) || ae.Status != c.status {
				t.Errorf("err = %v, want status %d", err, c.status)
			}
		})
	}
}

func TestRequestIDPropagation(t *testing.T) {
	h := Chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(RequestID(r.Context())))
	}), RequestLogger(testLogger()), Recoverer)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-ID", "abc-123")
	h.ServeHTTP(rec, req)
	if rec.Body.String() != "abc-123" || rec.Header().Get("X-Request-ID") != "abc-123" {
		t.Errorf("got %q", rec.Body.String())
	}
	rec = httptest.NewRecorder()
	req = httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-ID", "bad id with spaces\n")
	h.ServeHTTP(rec, req)
	if id := rec.Body.String(); id == "" || strings.Contains(id, " ") {
		t.Errorf("invalid incoming id should be replaced, got %q", id)
	}
}
