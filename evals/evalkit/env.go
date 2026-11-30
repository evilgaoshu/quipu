package evalkit

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/server"
	"github.com/evilgaoshu/quipu/internal/service"
)

// Env is an in-process Quipu server on a temporary SQLite database, with
// a bootstrapped user "eval" and her personal project. It works with
// tests and benchmarks.
type Env struct {
	TB      testing.TB
	Ctx     context.Context
	Config  *config.Config
	App     *app.App
	Server  *httptest.Server
	User    *domain.Principal
	Project *domain.Project

	closeOnce sync.Once
}

// NewEnv starts an Env; mutate can adjust the configuration first.
func NewEnv(tb testing.TB, mutate ...func(*config.Config)) *Env {
	tb.Helper()
	ctx := context.Background()
	cfg := config.Default(tb.TempDir())
	for _, m := range mutate {
		m(cfg)
	}
	a, err := app.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		tb.Fatal(err)
	}
	if err := a.Search.Start(ctx); err != nil {
		a.Close()
		tb.Fatal(err)
	}
	res, err := a.Users.Bootstrap(ctx, "eval")
	if err != nil {
		a.Close()
		tb.Fatal(err)
	}
	e := &Env{TB: tb, Ctx: ctx, Config: cfg, App: a, User: service.PrincipalFor(res.User), Project: res.Project}
	e.Server = httptest.NewServer(server.Handler(a))
	tb.Cleanup(e.Close)
	return e
}

// WithProvider points the LLM (OpenAI format) and the embeddings (Gemini
// native, dim) at a fake provider. llm or embed may be false to leave that
// provider unconfigured.
func WithProvider(p *Provider, llm, embed bool) func(*config.Config) {
	return func(c *config.Config) {
		if llm {
			c.LLM = config.ProviderConfig{Provider: provider.OpenAI, BaseURL: p.URL, APIKey: FakeKey, Model: "replay", MaxTokens: 8192,
				Timeout: config.Duration(60 * time.Second)}
		}
		if embed {
			c.Embedding = config.EmbeddingConfig{Provider: provider.Gemini, BaseURL: p.URL, APIKey: FakeKey,
				Model: p.Embeddings.Model, Dim: p.Embeddings.Dim, Timeout: config.Duration(60 * time.Second)}
		}
	}
}

// Close stops the server and closes the database (idempotent), so the
// database file can be inspected.
func (e *Env) Close() {
	e.closeOnce.Do(func() {
		e.Server.Close()
		e.App.Close()
	})
}

// Must fails on error.
func (e *Env) Must(err error) {
	e.TB.Helper()
	if err != nil {
		e.TB.Fatal(err)
	}
}

// Agent creates an agent with perms on the user's project and returns its
// id, principal and API key.
func (e *Env) Agent(name, harness string, perms domain.Perm) (string, *domain.Principal, string) {
	e.TB.Helper()
	ag, err := e.App.Agents.Create(e.Ctx, e.User, service.CreateAgentInput{Name: name, Harness: harness})
	e.Must(err)
	_, err = e.App.Grants.Put(e.Ctx, e.User, ag.ID, e.Project.ID, perms)
	e.Must(err)
	_, key, err := e.App.Agents.CreateKey(e.Ctx, e.User, ag.ID, service.CreateKeyInput{})
	e.Must(err)
	p := &domain.Principal{Type: domain.ActorAgent, UserID: e.User.UserID, Username: e.User.Username, IsAdmin: e.User.IsAdmin,
		AgentID: ag.ID, AgentName: ag.Name}
	return ag.ID, p, key
}

// Post sends a JSON request with a Bearer key and decodes the reply into
// out (if non-nil). It returns the raw body.
func (e *Env) Post(key, path string, body, out any) []byte {
	e.TB.Helper()
	b, err := json.Marshal(body)
	e.Must(err)
	req, err := http.NewRequestWithContext(e.Ctx, http.MethodPost, e.Server.URL+path, bytes.NewReader(b))
	e.Must(err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err := http.DefaultClient.Do(req)
	e.Must(err)
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		e.TB.Fatalf("POST %s: %s %s", path, resp.Status, data)
	}
	if out != nil {
		e.Must(json.Unmarshal(data, out))
	}
	return data
}

// Drain runs queued jobs (indexing, extraction) until none is left.
func (e *Env) Drain() {
	e.TB.Helper()
	for i := 0; i < 1000; i++ {
		n, err := e.App.Jobs.RunOnce(e.Ctx)
		if err != nil {
			e.TB.Fatal(err)
		}
		if n == 0 {
			return
		}
	}
	e.TB.Fatal("jobs did not drain")
}

// DatabaseBytes returns the raw SQLite files (database and WAL) after
// closing the Env, for leak checks over everything that was stored.
func (e *Env) DatabaseBytes() []byte {
	e.TB.Helper()
	e.Close()
	var all []byte
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if b, err := os.ReadFile(e.Config.DBPath() + suffix); err == nil {
			all = append(all, b...)
		}
	}
	return all
}

// Summary appends markdown to the GitHub Actions job summary
// ($GITHUB_STEP_SUMMARY) when it is set, and logs it otherwise.
func Summary(tb testing.TB, markdown string) {
	tb.Helper()
	path := os.Getenv("GITHUB_STEP_SUMMARY")
	if path == "" {
		tb.Log("\n" + markdown)
		return
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		tb.Logf("job summary: %v", err)
		return
	}
	defer f.Close()
	if !strings.HasSuffix(markdown, "\n") {
		markdown += "\n"
	}
	fmt.Fprintln(f, markdown)
	tb.Log("\n" + markdown)
}
