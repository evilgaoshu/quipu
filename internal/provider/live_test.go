//go:build live

// Live tests against the model gateway in ~/.config/quipu/dev.env:
//
//	go test -tags live -run Live -v ./internal/provider/
package provider_test

import (
	"context"
	"encoding/json"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/provider"
)

func liveEnv(t *testing.T) provider.TestEnv {
	t.Helper()
	env, ok := provider.LoadTestEnv()
	if !ok {
		t.Skip("QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY not set (see ~/.config/quipu/dev.env)")
	}
	return env
}

func TestLiveEmbeddings(t *testing.T) {
	env := liveEnv(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	texts := []string{
		"Run `make gen` after editing SQL queries: it runs sqlc generate before go generate.",
		"数据库被锁住了怎么办",
		"SQLite returns 'database is locked' when two connections write concurrently.",
	}
	vecs := map[string][][]float32{}
	for _, p := range []string{provider.OpenAI, provider.Gemini} {
		emb, err := provider.NewEmbedder(provider.Settings{Provider: p, BaseURL: env.BaseURL, APIKey: env.APIKey, Model: env.EmbedModel, Dim: 768})
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		vs, err := emb.Embed(ctx, texts)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		t.Logf("%s embed %d texts: %v, model %s", p, len(texts), time.Since(start).Round(time.Millisecond), emb.Model())
		for i, v := range vs {
			if len(v) != 768 || math.Abs(norm(v)-1) > 1e-4 {
				t.Errorf("%s text %d: dim %d norm %v", p, i, len(v), norm(v))
			}
		}
		vecs[p] = vs
	}
	// The OpenAI-compatible endpoint returns 3072 dims (dimensions is
	// ignored); truncated and re-normalised it equals Gemini's native 768.
	for i := range texts {
		c := cos(vecs[provider.OpenAI][i], vecs[provider.Gemini][i])
		t.Logf("text %d: openai-truncated vs gemini-768 cosine %.6f", i, c)
		if c < 0.999 {
			t.Errorf("text %d: cosine %.6f, want ~1", i, c)
		}
	}
	// Cross-lingual sanity: the Chinese "database locked" question is
	// closer to the SQLite memory than to the sqlc one.
	g := vecs[provider.Gemini]
	if cos(g[1], g[2]) <= cos(g[1], g[0]) {
		t.Errorf("cross-lingual: locked %.3f vs sqlc %.3f", cos(g[1], g[2]), cos(g[1], g[0]))
	}
}

func TestLiveChatJSON(t *testing.T) {
	env := liveEnv(t)
	for _, p := range []string{provider.OpenAI, provider.Gemini} {
		t.Run(p, func(t *testing.T) {
			llm, err := provider.NewLLM(provider.Settings{Provider: p, BaseURL: env.BaseURL, APIKey: env.APIKey, Model: env.LLMModel})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			temp := 0.2
			start := time.Now()
			resp, err := llm.Chat(ctx, provider.ChatRequest{
				System:      "You extract facts. Answer with JSON only.",
				Messages:    []provider.Message{{Role: "user", Content: `Return {"language": "<the language of: 'Bonjour tout le monde'>", "words": <number of words>}`}},
				JSON:        true,
				Temperature: &temp,
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("%s: %v, %d in / %d out tokens, finish %s, model %s", llm.Name(), time.Since(start).Round(time.Millisecond),
				resp.InputTokens, resp.OutputTokens, resp.FinishReason, resp.Model)
			var out struct {
				Language string `json:"language"`
				Words    int    `json:"words"`
			}
			if err := json.Unmarshal([]byte(strings.TrimSpace(resp.Content)), &out); err != nil {
				t.Fatalf("not JSON: %v: %q", err, resp.Content)
			}
			if !strings.Contains(strings.ToLower(out.Language), "fr") || out.Words != 4 {
				t.Errorf("answer = %+v", out)
			}
		})
	}
}

func TestLiveNativeAndAuthErrors(t *testing.T) {
	env := liveEnv(t)
	for _, kind := range []string{provider.KindEmbedding, provider.KindLLM} {
		var (
			s   = provider.Settings{Provider: provider.Gemini, BaseURL: env.BaseURL, APIKey: env.APIKey}
			err error
		)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		if kind == provider.KindLLM {
			s.Model = env.LLMModel
			var l provider.LLM
			l, err = provider.NewLLM(s)
			if err == nil {
				_, err = l.Chat(ctx, provider.ChatRequest{Messages: []provider.Message{{Role: "user", Content: "Say OK."}}})
			}
		} else {
			s.Model = env.EmbedModel
			var e provider.Embedder
			e, err = provider.NewEmbedder(s)
			if err == nil {
				_, err = e.Embed(ctx, []string{"ping"})
			}
		}
		cancel()
		if err != nil {
			t.Errorf("%s: %v", kind, err)
		}
	}
	// A wrong key is classified as an auth error and not retried forever.
	emb, _ := provider.NewEmbedder(provider.Settings{Provider: provider.Gemini, BaseURL: env.BaseURL, APIKey: "invalid-key", Model: env.EmbedModel})
	_, err := emb.Embed(context.Background(), []string{"ping"})
	t.Logf("wrong key: kind=%s", provider.KindOf(err))
	if err == nil || provider.KindOf(err) == provider.ErrServer {
		t.Errorf("wrong key: %v", err)
	}
}
