// Package provider implements the LLM and embedding providers.
//
// Two wire formats are supported, both with a configurable base URL:
//
//   - "openai": OpenAI-compatible /v1/chat/completions and /v1/embeddings
//     (OpenAI, DeepSeek, Ollama, vLLM, OpenRouter, gateways ...).
//   - "gemini": Gemini native /v1beta/models/{m}:generateContent and
//     :batchEmbedContents with the x-goog-api-key header.
//
// Clients retry 429 and 5xx responses with capped exponential backoff and
// classify failures (see Error). Embeddings are always L2-normalised and
// truncated to the configured dimension when the model returns more
// (Matryoshka models only), so a model produces identical vectors through
// either wire format.
//
// Registry builds the active providers from config.toml / QUIPU_* variables
// and the provider_configs table (Web UI settings, which take precedence),
// and swaps them at runtime when settings change. A nil LLM or Embedder means
// "not configured": callers must degrade gracefully (no extraction, keyword
// search only).
package provider

import (
	"context"
	"strconv"
	"time"
)

// Kinds of provider.
const (
	KindLLM       = "llm"
	KindEmbedding = "embedding"
)

// Wire formats.
const (
	OpenAI = "openai"
	Gemini = "gemini"
)

// Message is a chat message.
type Message struct {
	Role    string `json:"role"` // system | user | assistant
	Content string `json:"content"`
}

// ChatRequest is a provider-neutral chat completion request.
type ChatRequest struct {
	// System is the system prompt (optional). Messages with role "system"
	// are appended to it.
	System   string
	Messages []Message
	// MaxTokens bounds the output, including the hidden reasoning of
	// thinking models. 0 uses the provider default (>= 4096).
	MaxTokens int
	// Temperature, when non-nil, overrides the model default.
	Temperature *float64
	// JSON asks for a JSON object response.
	JSON bool
	// JSONSchema, when set, asks for structured output matching the schema
	// (implies JSON).
	JSONSchema map[string]any
	// Timeout overrides the provider's per-attempt timeout.
	Timeout time.Duration
}

// ChatResponse is the completion result.
type ChatResponse struct {
	Content      string
	Model        string
	InputTokens  int
	OutputTokens int // includes reasoning tokens when the provider reports them
	FinishReason string
}

// LLM generates text.
type LLM interface {
	Name() string // provider/model, for logs and stats
	Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error)
}

// EmbeddingModel identifies the model that produced a vector. Every stored
// embedding records it so that a model change triggers re-indexing.
type EmbeddingModel struct {
	Provider string `json:"provider"`
	Model    string `json:"model"`
	Dim      int    `json:"dim"`
}

// String formats the model as provider/model@dim.
func (m EmbeddingModel) String() string {
	return m.Provider + "/" + m.Model + "@" + strconv.Itoa(m.Dim)
}

// Embedder turns texts into L2-normalised vectors of Model().Dim dimensions.
type Embedder interface {
	Model() EmbeddingModel
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}
