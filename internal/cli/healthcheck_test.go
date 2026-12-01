package cli

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveHealthcheckURL(t *testing.T) {
	cases := []struct {
		name        string
		configTOML  string
		env         map[string]string
		explicitURL string
		usePublic   bool
		want        string
		wantErr     string
	}{
		{
			name: "default listen when nothing configured",
			want: "http://127.0.0.1:7737",
		},
		{
			name:       "config listen empty host wildcard",
			configTOML: "[server]\nlisten = \":8080\"\npublic_url = \"https://memory.example.com\"\n",
			want:       "http://127.0.0.1:8080",
		},
		{
			name:       "config listen ipv4 wildcard",
			configTOML: "[server]\nlisten = \"0.0.0.0:8080\"\npublic_url = \"https://memory.example.com\"\n",
			want:       "http://127.0.0.1:8080",
		},
		{
			name:       "config listen ipv6 wildcard",
			configTOML: "[server]\nlisten = \"[::]:8080\"\npublic_url = \"https://memory.example.com\"\n",
			want:       "http://[::1]:8080",
		},
		{
			name:       "config listen explicit ipv4 loopback",
			configTOML: "[server]\nlisten = \"127.0.0.1:9090\"\n",
			want:       "http://127.0.0.1:9090",
		},
		{
			name:       "config listen explicit ipv6 loopback",
			configTOML: "[server]\nlisten = \"[::1]:9090\"\n",
			want:       "http://[::1]:9090",
		},
		{
			name:       "config listen explicit host",
			configTOML: "[server]\nlisten = \"10.0.0.2:8080\"\n",
			want:       "http://10.0.0.2:8080",
		},
		{
			name:       "QUIPU_LISTEN overrides config and ignores QUIPU_PUBLIC_URL and QUIPU_SERVER_URL",
			configTOML: "[server]\nlisten = \"127.0.0.1:7737\"\n",
			env: map[string]string{
				"QUIPU_LISTEN":     "0.0.0.0:8181",
				"QUIPU_PUBLIC_URL": "https://example.invalid",
				"QUIPU_SERVER_URL": "https://client.invalid",
			},
			want: "http://127.0.0.1:8181",
		},
		{
			name:       "QUIPU_LISTEN ipv6 wildcard overrides config",
			configTOML: "[server]\nlisten = \"127.0.0.1:7737\"\n",
			env: map[string]string{
				"QUIPU_LISTEN":     "[::]:8282",
				"QUIPU_PUBLIC_URL": "https://example.invalid",
			},
			want: "http://[::1]:8282",
		},
		{
			name:       "public flag uses config server.public_url",
			configTOML: "[server]\nlisten = \"0.0.0.0:7737\"\npublic_url = \"https://memory.example.com/\"\n",
			usePublic:  true,
			want:       "https://memory.example.com",
		},
		{
			name:       "public flag prefers QUIPU_PUBLIC_URL env",
			configTOML: "[server]\nlisten = \"0.0.0.0:7737\"\npublic_url = \"https://from-file.example.com\"\n",
			env: map[string]string{
				"QUIPU_PUBLIC_URL": "https://from-env.example.com/",
			},
			usePublic: true,
			want:      "https://from-env.example.com",
		},
		{
			name:      "public flag fails when public_url is unset",
			usePublic: true,
			wantErr:   "server.public_url",
		},
		{
			name:       "explicit --url overrides config and env",
			configTOML: "[server]\nlisten = \"0.0.0.0:7737\"\n",
			env: map[string]string{
				"QUIPU_LISTEN":     "127.0.0.1:1",
				"QUIPU_PUBLIC_URL": "https://example.invalid",
			},
			explicitURL: "http://127.0.0.1:9999/",
			want:        "http://127.0.0.1:9999",
		},
		{
			name:        "cannot combine --url and --public",
			explicitURL: "http://127.0.0.1:9999",
			usePublic:   true,
			wantErr:     "cannot use --url and --public together",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			if tc.configTOML != "" {
				if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(tc.configTOML), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			// Clear env vars that might exist in the outer environment.
			for _, k := range []string{"QUIPU_LISTEN", "QUIPU_PUBLIC_URL", "QUIPU_SERVER_URL"} {
				t.Setenv(k, "")
			}
			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			got, err := resolveHealthcheckURL(&globalFlags{home: home}, tc.explicitURL, tc.usePublic)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want substring %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func newHealthzTestServer(t *testing.T, status int) (*httptest.Server, *int) {
	t.Helper()
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		hits++
		w.WriteHeader(status)
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func TestHealthcheckCommandLocalListenDefault(t *testing.T) {
	srv, hits := newHealthzTestServer(t, http.StatusOK)
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}

	// Ensure unreachable public/client URLs are ignored by default.
	t.Setenv("QUIPU_PUBLIC_URL", "https://example.invalid")
	t.Setenv("QUIPU_SERVER_URL", "https://example.invalid")

	t.Run("config server.listen", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("QUIPU_LISTEN", "")
		cfg := "[server]\nlisten = \"127.0.0.1:" + port + "\"\npublic_url = \"https://example.invalid\"\n"
		if err := os.WriteFile(filepath.Join(home, "config.toml"), []byte(cfg), 0o600); err != nil {
			t.Fatal(err)
		}
		before := *hits
		code, out, errOut := run(t, "--home", home, "healthcheck")
		if code != 0 || strings.TrimSpace(out) != "ok" || errOut != "" {
			t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
		}
		if *hits != before+1 {
			t.Fatalf("hits = %d, want %d", *hits, before+1)
		}
	})

	for _, listen := range []string{":" + port, "0.0.0.0:" + port, "127.0.0.1:" + port} {
		t.Run("QUIPU_LISTEN="+listen, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("QUIPU_LISTEN", listen)
			before := *hits
			code, out, errOut := run(t, "--home", home, "healthcheck")
			if code != 0 || strings.TrimSpace(out) != "ok" || errOut != "" {
				t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
			}
			if *hits != before+1 {
				t.Fatalf("hits = %d, want %d", *hits, before+1)
			}
		})
	}
}

func TestHealthcheckCommandIPv6Listen(t *testing.T) {
	ln, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	hits := 0
	srv := &httptest.Server{
		Listener: ln,
		Config: &http.Server{
			Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/healthz" {
					hits++
					w.WriteHeader(http.StatusOK)
					return
				}
				http.NotFound(w, r)
			}),
		},
	}
	srv.Start()
	defer srv.Close()

	_, port, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("QUIPU_PUBLIC_URL", "https://example.invalid")

	for _, listen := range []string{"[::]:" + port, "[::1]:" + port} {
		t.Run("QUIPU_LISTEN="+listen, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("QUIPU_LISTEN", listen)
			before := hits
			code, out, errOut := run(t, "--home", home, "healthcheck")
			if code != 0 || strings.TrimSpace(out) != "ok" || errOut != "" {
				t.Fatalf("code=%d out=%q err=%q", code, out, errOut)
			}
			if hits != before+1 {
				t.Fatalf("hits = %d, want %d", hits, before+1)
			}
		})
	}
}

func TestHealthcheckCommandFlagsAndErrors(t *testing.T) {
	pubSrv, pubHits := newHealthzTestServer(t, http.StatusOK)
	unhealthySrv, _ := newHealthzTestServer(t, http.StatusServiceUnavailable)

	home := t.TempDir()
	// Point local listen to a closed port so default healthcheck fails while --public succeeds.
	t.Setenv("QUIPU_LISTEN", "127.0.0.1:1")
	t.Setenv("QUIPU_PUBLIC_URL", pubSrv.URL+"/")

	code, _, errOut := run(t, "--home", home, "healthcheck", "--timeout", "500ms")
	if code != 1 || !strings.Contains(errOut, "unhealthy:") {
		t.Fatalf("default against closed local port: code=%d err=%q", code, errOut)
	}
	if *pubHits != 0 {
		t.Fatalf("default healthcheck unexpectedly probed public URL (%d hits)", *pubHits)
	}

	code, out, errOut := run(t, "--home", home, "healthcheck", "--public")
	if code != 0 || strings.TrimSpace(out) != "ok" || errOut != "" {
		t.Fatalf("--public: code=%d out=%q err=%q", code, out, errOut)
	}
	if *pubHits != 1 {
		t.Fatalf("--public hits = %d, want 1", *pubHits)
	}

	code, out, errOut = run(t, "--home", home, "healthcheck", "--url", pubSrv.URL)
	if code != 0 || strings.TrimSpace(out) != "ok" || errOut != "" {
		t.Fatalf("--url: code=%d out=%q err=%q", code, out, errOut)
	}

	code, _, errOut = run(t, "--home", home, "healthcheck", "--url", pubSrv.URL, "--public")
	if code != 1 || !strings.Contains(errOut, "cannot use --url and --public together") {
		t.Fatalf("--url + --public: code=%d err=%q", code, errOut)
	}

	code, _, errOut = run(t, "--home", home, "healthcheck", "--url", unhealthySrv.URL)
	if code != 1 || !strings.Contains(errOut, "unhealthy: HTTP 503") {
		t.Fatalf("unhealthy status: code=%d err=%q", code, errOut)
	}

	t.Setenv("QUIPU_PUBLIC_URL", "")
	code, _, errOut = run(t, "--home", home, "healthcheck", "--public")
	if code != 1 || !strings.Contains(errOut, "server.public_url") {
		t.Fatalf("--public unset: code=%d err=%q", code, errOut)
	}
}
