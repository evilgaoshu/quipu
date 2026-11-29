package provider_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/provider/providertest"
)

var fastRetry = provider.RetryPolicy{MaxAttempts: 3, BaseDelay: time.Millisecond, MaxDelay: 5 * time.Millisecond}

func norm(v []float32) float64 {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	return math.Sqrt(s)
}

func cos(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s / norm(a) / norm(b)
}

func TestEmbeddersTruncateAndAgree(t *testing.T) {
	srv := providertest.New("k1")
	defer srv.Close()
	ctx := context.Background()
	oai, err := provider.NewEmbedder(provider.Settings{Provider: "openai", BaseURL: srv.URL, APIKey: "k1", Model: "gemini-embedding-2", Dim: 768})
	if err != nil {
		t.Fatal(err)
	}
	gem, err := provider.NewEmbedder(provider.Settings{Provider: "gemini", BaseURL: srv.URL + "/", APIKey: "k1", Model: "gemini-embedding-2"})
	if err != nil {
		t.Fatal(err)
	}
	if m := gem.Model(); m.Dim != 768 || m.Provider != "gemini" {
		t.Errorf("gemini default dim: %+v", m)
	}
	texts := []string{"run make gen after editing SQL", "数据库被锁住了", "x"}
	a, err := oai.Embed(ctx, texts)
	if err != nil {
		t.Fatal(err)
	}
	b, err := gem.Embed(ctx, texts)
	if err != nil {
		t.Fatal(err)
	}
	for i := range texts {
		if len(a[i]) != 768 || len(b[i]) != 768 {
			t.Fatalf("dims %d %d", len(a[i]), len(b[i]))
		}
		if math.Abs(norm(a[i])-1) > 1e-5 || math.Abs(norm(b[i])-1) > 1e-5 {
			t.Errorf("not normalised: %v %v", norm(a[i]), norm(b[i]))
		}
		// OpenAI format: 3072 truncated client-side; Gemini: server-side.
		if c := cos(a[i], b[i]); c < 0.99999 {
			t.Errorf("text %d: openai vs gemini cosine %v", i, c)
		}
	}
	if c := cos(a[0], a[1]); c > 0.9 {
		t.Errorf("different texts too similar: %v", c)
	}
}

func TestEmbedderBatching(t *testing.T) {
	srv := providertest.New("")
	defer srv.Close()
	gem, _ := provider.NewEmbedder(provider.Settings{Provider: "gemini", BaseURL: srv.URL, APIKey: "k", Model: "gemini-embedding-2", BatchSize: 500})
	texts := make([]string, 250)
	for i := range texts {
		texts[i] = strings.Repeat("w", i+1)
	}
	vs, err := gem.Embed(context.Background(), texts)
	if err != nil || len(vs) != 250 {
		t.Fatalf("%v %d", err, len(vs))
	}
	// Gemini caps requests per call at 100.
	if n := srv.EmbedRequests.Load(); n != 3 {
		t.Errorf("requests = %d, want 3", n)
	}
	oai, _ := provider.NewEmbedder(provider.Settings{Provider: "openai", BaseURL: srv.URL, APIKey: "k", Model: "text-embedding-3-small", BatchSize: 64})
	if m := oai.Model(); m.Dim != 1536 {
		t.Errorf("default dim %d", m.Dim)
	}
	vs, err = oai.Embed(context.Background(), texts[:130])
	if err != nil || len(vs) != 130 || len(vs[129]) != 1536 {
		t.Fatalf("%v %d", err, len(vs))
	}
}

func TestEmbedderDimensionMismatch(t *testing.T) {
	srv := providertest.New("")
	defer srv.Close()
	// Not a Matryoshka model: 3072 returned, 768 configured -> config error.
	e, err := provider.NewEmbedder(provider.Settings{Provider: "openai", BaseURL: srv.URL, APIKey: "k", Model: "custom-embed", Dim: 768})
	if err != nil {
		t.Fatal(err)
	}
	_, err = e.Embed(context.Background(), []string{"hello"})
	if provider.KindOf(err) != provider.ErrConfig || provider.IsRetryable(err) {
		t.Errorf("err = %v", err)
	}
	// Unknown model without dim cannot be built.
	if _, err := provider.NewEmbedder(provider.Settings{Provider: "openai", BaseURL: srv.URL, APIKey: "k", Model: "custom-embed"}); provider.KindOf(err) != provider.ErrConfig {
		t.Errorf("no dim: %v", err)
	}
}

func TestSettingsValidation(t *testing.T) {
	cases := []provider.Settings{
		{Provider: "azure", Model: "m", APIKey: "k"},
		{Provider: "openai", APIKey: "k"},
		{Provider: "openai", Model: "m"},
		{Provider: "openai", Model: "m", APIKey: "k", BaseURL: "ftp://x"},
		{Provider: "openai", Model: "m", APIKey: "k", BaseURL: "https://u:p@x"},
	}
	for _, s := range cases {
		if _, err := provider.NewLLM(s); err == nil {
			t.Errorf("%+v: no error", s)
		}
	}
	// Local servers (Ollama) need no key.
	if _, err := provider.NewLLM(provider.Settings{Provider: "openai", Model: "llama", BaseURL: "http://localhost:11434"}); err != nil {
		t.Errorf("local: %v", err)
	}
}

func TestOpenAIChat(t *testing.T) {
	srv := providertest.New("k1")
	defer srv.Close()
	llm, err := provider.NewLLM(provider.Settings{Provider: "openai", BaseURL: srv.URL, APIKey: "k1", Model: "gemini-4-hydrogen"})
	if err != nil {
		t.Fatal(err)
	}
	temp := 0.2
	resp, err := llm.Chat(context.Background(), provider.ChatRequest{
		System:      "be brief",
		Messages:    []provider.Message{{Role: "system", Content: "json only"}, {Role: "user", Content: "hi"}},
		JSON:        true,
		Temperature: &temp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != `{"ok": true}` || resp.InputTokens != 11 || resp.OutputTokens != 7 || llm.Name() != "openai/gemini-4-hydrogen" {
		t.Errorf("resp = %+v", resp)
	}
	var body map[string]any
	_ = json.Unmarshal([]byte(srv.LastBody.Load().(string)), &body)
	msgs := body["messages"].([]any)
	if len(msgs) != 2 || msgs[0].(map[string]any)["content"] != "be brief\n\njson only" {
		t.Errorf("messages = %v", msgs)
	}
	if body["max_tokens"].(float64) != 4096 || body["temperature"].(float64) != 0.2 ||
		body["response_format"].(map[string]any)["type"] != "json_object" {
		t.Errorf("body = %v", body)
	}
}

func TestGeminiChat(t *testing.T) {
	srv := providertest.New("k1")
	defer srv.Close()
	srv.ChatReply = "hello"
	llm, _ := provider.NewLLM(provider.Settings{Provider: "gemini", BaseURL: srv.URL, APIKey: "k1", Model: "gemini-4-hydrogen", MaxTokens: 8192})
	resp, err := llm.Chat(context.Background(), provider.ChatRequest{
		System: "sys", Messages: []provider.Message{{Role: "user", Content: "a"}, {Role: "assistant", Content: "b"}, {Role: "user", Content: "c"}},
		JSONSchema: map[string]any{"type": "object"},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Thought parts are dropped; thinking tokens count as output.
	if resp.Content != "hello" || resp.OutputTokens != 37 || resp.Model != "gemini-4-hydrogen" {
		t.Errorf("resp = %+v", resp)
	}
	if p := srv.LastPath.Load().(string); p != "/v1beta/models/gemini-4-hydrogen:generateContent" {
		t.Errorf("path %s", p)
	}
	var body struct {
		SystemInstruction struct {
			Parts []struct{ Text string } `json:"parts"`
		} `json:"systemInstruction"`
		Contents []struct {
			Role string `json:"role"`
		} `json:"contents"`
		GenerationConfig map[string]any `json:"generationConfig"`
	}
	_ = json.Unmarshal([]byte(srv.LastBody.Load().(string)), &body)
	if body.SystemInstruction.Parts[0].Text != "sys" || len(body.Contents) != 3 || body.Contents[1].Role != "model" {
		t.Errorf("body = %+v", body)
	}
	gc := body.GenerationConfig
	if gc["maxOutputTokens"].(float64) != 8192 || gc["responseMimeType"] != "application/json" || gc["responseSchema"] == nil {
		t.Errorf("generationConfig = %v", gc)
	}
}

func TestRetryAndClassification(t *testing.T) {
	srv := providertest.New("k1")
	defer srv.Close()
	ctx := context.Background()
	emb, _ := provider.NewEmbedder(provider.Settings{Provider: "gemini", BaseURL: srv.URL, APIKey: "k1", Model: "gemini-embedding-2", Retry: fastRetry})

	srv.FailNext(2, 503)
	before := srv.Requests.Load()
	if _, err := emb.Embed(ctx, []string{"x"}); err != nil {
		t.Fatalf("should succeed after retries: %v", err)
	}
	if n := srv.Requests.Load() - before; n != 3 {
		t.Errorf("attempts = %d", n)
	}

	srv.FailNext(5, 429)
	_, err := emb.Embed(ctx, []string{"x"})
	var pe *provider.Error
	if !errors.As(err, &pe) || pe.Kind != provider.ErrRateLimited || pe.Attempts != 3 || !pe.Retryable() {
		t.Errorf("429: %v", err)
	}
	srv.FailNext(0, 0)

	srv.FailNext(1, 400)
	before = srv.Requests.Load()
	_, err = emb.Embed(ctx, []string{"x"})
	if provider.KindOf(err) != provider.ErrBadRequest || srv.Requests.Load()-before != 1 {
		t.Errorf("400 must not be retried: %v", err)
	}

	bad, _ := provider.NewEmbedder(provider.Settings{Provider: "gemini", BaseURL: srv.URL, APIKey: "wrong", Model: "gemini-embedding-2", Retry: fastRetry})
	_, err = bad.Embed(ctx, []string{"x"})
	if provider.KindOf(err) != provider.ErrAuth || strings.Contains(err.Error(), "wrong") {
		t.Errorf("auth: %v", err)
	}
}

func TestRetryAfterAndTimeout(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		switch calls.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(429)
		case 2:
			time.Sleep(200 * time.Millisecond) // exceeds the per-attempt timeout
		default:
			w.Write([]byte(`{"data":[{"index":0,"embedding":[1,0,0]}]}`))
		}
	}))
	defer srv.Close()
	emb, _ := provider.NewEmbedder(provider.Settings{Provider: "openai", BaseURL: srv.URL, APIKey: "k", Model: "m", Dim: 3,
		Timeout: 50 * time.Millisecond, Retry: fastRetry})
	v, err := emb.Embed(context.Background(), []string{"x"})
	if err != nil || len(v[0]) != 3 || calls.Load() != 3 {
		t.Fatalf("%v %v calls=%d", err, v, calls.Load())
	}

	calls.Store(1) // next call times out every time
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(200 * time.Millisecond) }))
	defer slow.Close()
	emb, _ = provider.NewEmbedder(provider.Settings{Provider: "openai", BaseURL: slow.URL, APIKey: "k", Model: "m", Dim: 3,
		Timeout: 20 * time.Millisecond, Retry: provider.RetryPolicy{MaxAttempts: 2, BaseDelay: time.Millisecond}})
	_, err = emb.Embed(context.Background(), []string{"x"})
	if provider.KindOf(err) != provider.ErrTimeout {
		t.Errorf("timeout: %v", err)
	}
	// A cancelled caller stops retrying immediately.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	start := time.Now()
	_, err = emb.Embed(ctx, []string{"x"})
	if err == nil || time.Since(start) > 100*time.Millisecond {
		t.Errorf("cancelled: %v after %v", err, time.Since(start))
	}
}

func TestTruncatedOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "generateContent") {
			w.Write([]byte(`{"candidates":[{"content":{"parts":[{"text":"...","thought":true}]},"finishReason":"MAX_TOKENS"}]}`))
			return
		}
		w.Write([]byte(`{"choices":[{"message":{"content":""},"finish_reason":"length"}]}`))
	}))
	defer srv.Close()
	for _, p := range []string{"openai", "gemini"} {
		llm, _ := provider.NewLLM(provider.Settings{Provider: p, BaseURL: srv.URL, APIKey: "k", Model: "m"})
		_, err := llm.Chat(context.Background(), provider.ChatRequest{Messages: []provider.Message{{Role: "user", Content: "x"}}})
		if provider.KindOf(err) != provider.ErrTruncated {
			t.Errorf("%s: %v", p, err)
		}
	}
}

func TestMatryoshka(t *testing.T) {
	for m, want := range map[string]bool{"gemini-embedding-2": true, "models/gemini-embedding-001": true,
		"text-embedding-3-large": true, "text-embedding-ada-002": false, "nomic-embed-text": false} {
		if provider.Matryoshka(m) != want {
			t.Errorf("%s", m)
		}
	}
}
