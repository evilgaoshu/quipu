package api

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// handlers that read the whole body, then take longer than the deadline.
func slowHandler(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		for i := 0; i < 4; i++ {
			time.Sleep(100 * time.Millisecond)
			if r.Context().Err() != nil {
				t.Errorf("%s: request context cancelled after the body was read", r.URL.Path)
				return
			}
			fmt.Fprintf(w, "chunk %d (%d bytes)\n", i, len(b))
			w.(http.Flusher).Flush()
		}
	})
}

func TestBodyReadTimeoutSpareResponses(t *testing.T) {
	srv := httptest.NewServer(Chain(slowHandler(t), BodyReadTimeout(150*time.Millisecond), RequestLogger(testLogger())))
	defer srv.Close()
	for _, method := range []string{"GET", "POST"} {
		var body io.Reader
		if method == "POST" {
			body = strings.NewReader(`{"x":1}`)
		}
		req, _ := http.NewRequest(method, srv.URL+"/stream", body)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || !strings.Contains(string(b), "chunk 3") {
			t.Errorf("%s: %d %q %v", method, resp.StatusCode, b, err)
		}
	}
}

// stall sends headers and part of a body, then waits for the response.
func stall(t *testing.T, srv *httptest.Server, path string, patience time.Duration) (int, string, time.Duration) {
	t.Helper()
	conn, err := net.Dial("tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	start := time.Now()
	fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: x\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"a\":", path)
	_ = conn.SetReadDeadline(time.Now().Add(patience))
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		return 0, err.Error(), time.Since(start)
	}
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b), time.Since(start)
}

func TestBodyReadTimeoutAndRouteOverride(t *testing.T) {
	mux := http.NewServeMux()
	r := &Router{mux: mux, auth: func(h http.Handler) http.Handler { return h }}
	decode := func(w http.ResponseWriter, req *http.Request) error {
		var v map[string]any
		if err := DecodeJSON(w, req, &v); err != nil {
			return err
		}
		WriteJSON(w, 200, v)
		return nil
	}
	r.Handle("POST /short", decode, Public())
	r.Handle("POST /long", decode, Public(), ReadTimeout(time.Hour))
	srv := httptest.NewServer(Chain(mux, BodyReadTimeout(200*time.Millisecond), RequestLogger(testLogger())))
	defer srv.Close()

	code, body, took := stall(t, srv, "/short", 3*time.Second)
	if code != http.StatusRequestTimeout || !strings.Contains(body, CodeRequestTimeout) || took > 2*time.Second {
		t.Errorf("/short: %d %q after %s", code, body, took)
	}
	// The route's own, longer limit applies: no answer within the client's
	// 1s patience.
	if code, body, _ := stall(t, srv, "/long", time.Second); code != 0 {
		t.Errorf("/long answered early: %d %q", code, body)
	}
}
