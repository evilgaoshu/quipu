// Package provider defines the LLM and embedding provider interfaces.
//
// Owned by the retrieval milestone (M2): implementations for "openai"
// (OpenAI-compatible /v1/chat/completions, /v1/embeddings) and "gemini"
// (native generateContent / batchEmbedContents) go in subpackages, built from
// config.ProviderConfig / config.EmbeddingConfig. These interfaces are a
// starting point and may be changed by that milestone.
package provider

import "context"

// Message is a chat message.
type Message struct {
	Role    string `json:"role"` // system | user | assistant
	Content string `json:"content"`
}

// ChatRequest is a provider-neutral chat completion request.
type ChatRequest struct {
	Messages  []Message
	MaxTokens int
	// JSONSchema, when set, asks for structured output matching the schema.
	JSONSchema map[string]any
}

// ChatResponse is the completion result.
type ChatResponse struct {
	Content      string
	InputTokens  int
	OutputTokens int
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

// Embedder turns texts into vectors.
type Embedder interface {
	Model() EmbeddingModel
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}
