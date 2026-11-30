package evalkit

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/provider/providertest"
)

// FakeKey is the API key the fake provider expects. It is not a secret.
const FakeKey = "evalkit-fake-key"

// ChatCall is one chat request as the fake provider received it.
type ChatCall struct {
	System      string
	Messages    []provider.Message
	MaxTokens   int
	Temperature *float64
	JSON        bool
}

// Text is the whole prompt (system + messages), for leak checks.
func (c ChatCall) Text() string {
	var b strings.Builder
	b.WriteString(c.System)
	for _, m := range c.Messages {
		b.WriteString("\n")
		b.WriteString(m.Content)
	}
	return b.String()
}

// ChatReply is what the fake provider answers.
type ChatReply struct {
	Content      string `json:"content"`
	InputTokens  int    `json:"input_tokens"`
	OutputTokens int    `json:"output_tokens"`
}

// Provider is a fake model provider for Quipu: the Gemini native
// batchEmbedContents endpoint answers from an embedding fixture, and the
// OpenAI-compatible chat endpoint answers through Chat. Point Quipu at it
// with embedding provider "gemini" and LLM provider "openai", base URL
// Provider.URL and key FakeKey.
//
// With Upstream set, texts missing from the fixture are embedded by the
// real provider and added to the fixture (recording). Otherwise missing
// texts fail with HTTP 400 when Strict, or get a deterministic bag-of-words
// vector (providertest.Vector) and are counted in Missing.
type Provider struct {
	*httptest.Server
	Embeddings *Embeddings
	Strict     bool
	Upstream   provider.Embedder
	// Chat answers chat requests (nil: HTTP 500).
	Chat func(ctx context.Context, c ChatCall) (ChatReply, error)

	mu      sync.Mutex
	missing []string
	calls   []ChatCall
	embeds  int
}

// NewProvider starts a fake provider serving emb.
func NewProvider(emb *Embeddings) *Provider {
	p := &Provider{Embeddings: emb}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1beta/models/{rest}", p.embed)
	mux.HandleFunc("POST /v1/chat/completions", p.chat)
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("x-goog-api-key")
		if key == "" {
			key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if key != FakeKey {
			fail(w, http.StatusUnauthorized, "bad key")
			return
		}
		mux.ServeHTTP(w, r)
	}))
	return p
}

// Missing returns the texts that were not in the fixture.
func (p *Provider) Missing() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.missing...)
}

// Calls returns the chat requests received so far.
func (p *Provider) Calls() []ChatCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]ChatCall(nil), p.calls...)
}

// EmbedTexts is the number of texts embedded so far.
func (p *Provider) EmbedTexts() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.embeds
}

func fail(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": status, "message": msg}})
}

func (p *Provider) embed(w http.ResponseWriter, r *http.Request) {
	if !strings.HasSuffix(r.PathValue("rest"), ":batchEmbedContents") {
		fail(w, http.StatusNotFound, "only batchEmbedContents is faked")
		return
	}
	var req struct {
		Requests []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"requests"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	texts := make([]string, len(req.Requests))
	for i, rq := range req.Requests {
		var parts []string
		for _, pt := range rq.Content.Parts {
			parts = append(parts, pt.Text)
		}
		texts[i] = strings.Join(parts, "")
	}
	p.mu.Lock()
	p.embeds += len(texts)
	var todo []string
	for _, t := range texts {
		if _, ok := p.Embeddings.Get(t); !ok {
			todo = append(todo, t)
		}
	}
	p.mu.Unlock()
	if len(todo) > 0 {
		switch {
		case p.Upstream != nil:
			vs, err := p.Upstream.Embed(r.Context(), todo)
			if err != nil {
				fail(w, http.StatusBadGateway, "upstream: "+err.Error())
				return
			}
			p.mu.Lock()
			for i, t := range todo {
				p.Embeddings.Put(t, vs[i])
			}
			p.mu.Unlock()
		case p.Strict:
			p.mu.Lock()
			p.missing = append(p.missing, todo...)
			p.mu.Unlock()
			fail(w, http.StatusBadRequest, fmt.Sprintf("%d text(s) not in the fixture, e.g. %q", len(todo), trunc(todo[0], 80)))
			return
		default:
			p.mu.Lock()
			p.missing = append(p.missing, todo...)
			p.mu.Unlock()
		}
	}
	type values struct {
		Values []float64 `json:"values"`
	}
	out := make([]values, len(texts))
	p.mu.Lock()
	for i, t := range texts {
		if v, ok := p.Embeddings.Get(t); ok {
			f := make([]float64, len(v))
			for j, x := range v {
				f[j] = float64(x)
			}
			out[i].Values = f
		} else {
			out[i].Values = providertest.Vector(t, p.Embeddings.Dim)
		}
	}
	p.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"embeddings": out})
}

func (p *Provider) chat(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model          string             `json:"model"`
		Messages       []provider.Message `json:"messages"`
		MaxTokens      int                `json:"max_tokens"`
		Temperature    *float64           `json:"temperature"`
		ResponseFormat map[string]any     `json:"response_format"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		fail(w, http.StatusBadRequest, err.Error())
		return
	}
	c := ChatCall{MaxTokens: req.MaxTokens, Temperature: req.Temperature, JSON: req.ResponseFormat != nil}
	for _, m := range req.Messages {
		if m.Role == "system" {
			c.System += m.Content
			continue
		}
		c.Messages = append(c.Messages, m)
	}
	p.mu.Lock()
	p.calls = append(p.calls, c)
	p.mu.Unlock()
	if p.Chat == nil {
		fail(w, http.StatusInternalServerError, "no chat handler")
		return
	}
	rep, err := p.Chat(r.Context(), c)
	if err != nil {
		fail(w, http.StatusBadGateway, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id": "evalkit", "object": "chat.completion", "model": req.Model,
		"choices": []any{map[string]any{"index": 0, "finish_reason": "stop",
			"message": map[string]any{"role": "assistant", "content": rep.Content}}},
		"usage": map[string]any{"prompt_tokens": rep.InputTokens, "completion_tokens": rep.OutputTokens},
	})
}

// UpstreamChat forwards chat calls to a real LLM (recording).
func UpstreamChat(llm provider.LLM) func(ctx context.Context, c ChatCall) (ChatReply, error) {
	return func(ctx context.Context, c ChatCall) (ChatReply, error) {
		resp, err := llm.Chat(ctx, provider.ChatRequest{System: c.System, Messages: c.Messages, MaxTokens: c.MaxTokens,
			Temperature: c.Temperature, JSON: c.JSON})
		if err != nil {
			return ChatReply{}, err
		}
		return ChatReply{Content: resp.Content, InputTokens: resp.InputTokens, OutputTokens: resp.OutputTokens}, nil
	}
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "..."
}
