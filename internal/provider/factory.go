package provider

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Default base URLs.
const (
	DefaultOpenAIBaseURL = "https://api.openai.com"
	DefaultGeminiBaseURL = "https://generativelanguage.googleapis.com"
)

// Defaults.
const (
	// DefaultMaxTokens is the default output budget. Thinking models spend
	// output tokens on reasoning, so it must stay well above the visible
	// answer size.
	DefaultMaxTokens    = 4096
	DefaultLLMTimeout   = 120 * time.Second
	DefaultEmbedTimeout = 30 * time.Second
	// DefaultEmbedBatch is the number of texts per embedding request.
	DefaultEmbedBatch = 64
)

// Settings fully describe one provider instance.
type Settings struct {
	Kind     string `json:"kind"`     // llm | embedding
	Provider string `json:"provider"` // openai | gemini | "" (disabled)
	BaseURL  string `json:"base_url"`
	APIKey   string `json:"-"`
	Model    string `json:"model"`
	// Dim is the embedding dimension (embedding only). 0 picks the model
	// default (DefaultDim).
	Dim int `json:"dim,omitempty"`
	// MaxTokens is the default output budget (llm only).
	MaxTokens int `json:"max_tokens,omitempty"`
	// Timeout is the per-attempt HTTP timeout.
	Timeout time.Duration `json:"-"`
	// Retry overrides DefaultRetry.
	Retry RetryPolicy `json:"-"`
	// BatchSize bounds texts per embedding request (embedding only).
	BatchSize int `json:"-"`
	// HTTPClient overrides the HTTP client (tests).
	HTTPClient *http.Client `json:"-"`
}

// Enabled reports whether a provider is configured.
func (s Settings) Enabled() bool { return s.Provider != "" }

// withDefaults fills defaults and validates.
func (s Settings) withDefaults() (Settings, error) {
	s.Provider = strings.ToLower(strings.TrimSpace(s.Provider))
	s.Model = strings.TrimSpace(s.Model)
	s.BaseURL = strings.TrimRight(strings.TrimSpace(s.BaseURL), "/")
	switch s.Provider {
	case OpenAI:
		if s.BaseURL == "" {
			s.BaseURL = DefaultOpenAIBaseURL
		}
	case Gemini:
		if s.BaseURL == "" {
			s.BaseURL = DefaultGeminiBaseURL
		}
	default:
		return s, &Error{Kind: ErrConfig, Provider: s.Provider, Message: fmt.Sprintf("unknown provider %q (want openai or gemini)", s.Provider)}
	}
	if err := ValidateBaseURL(s.BaseURL); err != nil {
		return s, &Error{Kind: ErrConfig, Provider: s.Provider, Message: err.Error()}
	}
	if s.Model == "" {
		return s, &Error{Kind: ErrConfig, Provider: s.Provider, Message: s.Kind + " model is not set"}
	}
	if s.APIKey == "" && !isLocal(s.BaseURL) {
		return s, &Error{Kind: ErrConfig, Provider: s.Provider, Message: s.Kind + " api_key is not set"}
	}
	if s.Kind == KindEmbedding {
		if s.Dim == 0 {
			s.Dim = DefaultDim(s.Model)
		}
		if s.Dim <= 0 {
			return s, &Error{Kind: ErrConfig, Provider: s.Provider, Message: fmt.Sprintf("embedding.dim must be set for model %q", s.Model)}
		}
		if s.Timeout <= 0 {
			s.Timeout = DefaultEmbedTimeout
		}
		if s.BatchSize <= 0 {
			s.BatchSize = DefaultEmbedBatch
		}
	} else {
		if s.MaxTokens <= 0 {
			s.MaxTokens = DefaultMaxTokens
		}
		if s.Timeout <= 0 {
			s.Timeout = DefaultLLMTimeout
		}
	}
	if s.HTTPClient == nil {
		s.HTTPClient = newHTTPClient()
	}
	return s, nil
}

// ValidateBaseURL checks that u is an absolute http(s) URL without
// credentials or query.
func ValidateBaseURL(u string) error {
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return fmt.Errorf("base_url %q must be an absolute http(s) URL", u)
	}
	if pu.User != nil || pu.RawQuery != "" || pu.Fragment != "" {
		return fmt.Errorf("base_url must not contain credentials, a query or a fragment")
	}
	return nil
}

// isLocal reports whether the base URL points at the local machine, where
// servers such as Ollama need no API key.
func isLocal(u string) bool {
	pu, err := url.Parse(u)
	if err != nil {
		return false
	}
	h := pu.Hostname()
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func (s Settings) transport() *transport {
	t := &transport{provider: s.Provider, client: s.HTTPClient, timeout: s.Timeout, retry: s.Retry}
	key := s.APIKey
	switch s.Provider {
	case OpenAI:
		t.headers = func(h http.Header) {
			if key != "" {
				h.Set("Authorization", "Bearer "+key)
			}
		}
	case Gemini:
		t.headers = func(h http.Header) {
			if key != "" {
				h.Set("x-goog-api-key", key)
			}
		}
	}
	return t
}

// NewLLM builds an LLM client from settings.
func NewLLM(s Settings) (LLM, error) {
	s.Kind = KindLLM
	s, err := s.withDefaults()
	if err != nil {
		return nil, err
	}
	switch s.Provider {
	case OpenAI:
		return &openAILLM{s: s, t: s.transport()}, nil
	default:
		return &geminiLLM{s: s, t: s.transport()}, nil
	}
}

// NewEmbedder builds an embedding client from settings.
func NewEmbedder(s Settings) (Embedder, error) {
	s.Kind = KindEmbedding
	s, err := s.withDefaults()
	if err != nil {
		return nil, err
	}
	switch s.Provider {
	case OpenAI:
		return &openAIEmbedder{s: s, t: s.transport()}, nil
	default:
		return &geminiEmbedder{s: s, t: s.transport()}, nil
	}
}

// systemAndTurns merges the system prompt and system-role messages and
// returns the remaining turns.
func systemAndTurns(req ChatRequest) (string, []Message) {
	sys := strings.TrimSpace(req.System)
	var turns []Message
	for _, m := range req.Messages {
		if m.Role == "system" {
			if sys != "" {
				sys += "\n\n"
			}
			sys += m.Content
			continue
		}
		turns = append(turns, m)
	}
	return sys, turns
}

func batches(n, size int) [][2]int {
	var out [][2]int
	for i := 0; i < n; i += size {
		out = append(out, [2]int{i, min(i+size, n)})
	}
	return out
}
