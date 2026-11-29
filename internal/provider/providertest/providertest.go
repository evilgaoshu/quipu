// Package providertest is a fake LLM / embedding server speaking both the
// OpenAI-compatible and the Gemini native wire formats, for tests.
//
// Embeddings are deterministic bags of hashed tokens (CJK as bigrams), so
// texts sharing words are similar. Like the real gateway, the OpenAI
// endpoint ignores `dimensions` and always returns FullDim values, while the
// Gemini endpoint honours outputDimensionality; token weights live in the
// first 256 dimensions, so truncation preserves similarity.
package providertest

import (
	"encoding/json"
	"hash/fnv"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"unicode"
)

// FullDim is the dimension returned when none is requested.
const FullDim = 3072

// Server is the fake provider.
type Server struct {
	*httptest.Server
	// Key is the expected API key (Bearer or x-goog-api-key).
	Key string

	mu sync.Mutex
	// failNext makes the next n requests fail with failStatus.
	failNext   int
	failStatus int
	// rejectText makes embedding requests containing it fail with 400.
	rejectText string
	// ChatReply is the content returned by chat endpoints.
	ChatReply string

	Requests      atomic.Int64
	EmbedRequests atomic.Int64
	EmbedTexts    atomic.Int64
	// LastBody is the last request body.
	LastBody atomic.Value
	// LastPath is the last request path.
	LastPath atomic.Value
}

// New starts a fake server.
func New(key string) *Server {
	s := &Server{Key: key, ChatReply: `{"ok": true}`}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/embeddings", s.openAIEmbed)
	mux.HandleFunc("POST /v1/chat/completions", s.openAIChat)
	mux.HandleFunc("POST /v1beta/models/{rest}", s.gemini)
	s.Server = httptest.NewServer(s.wrap(mux))
	return s
}

// FailNext makes the next n requests fail with status.
func (s *Server) FailNext(n, status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failNext, s.failStatus = n, status
}

// RejectText makes embedding requests containing text fail with 400.
func (s *Server) RejectText(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rejectText = text
}

func (s *Server) wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.Requests.Add(1)
		s.LastPath.Store(r.URL.Path)
		key := r.Header.Get("x-goog-api-key")
		if key == "" {
			key = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		}
		if s.Key != "" && key != s.Key {
			writeErr(w, http.StatusUnauthorized, "invalid api key")
			return
		}
		s.mu.Lock()
		fail := s.failNext > 0
		status := s.failStatus
		if fail {
			s.failNext--
		}
		s.mu.Unlock()
		if fail {
			writeErr(w, status, "injected failure")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "code": status}})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) rejected(texts []string) bool {
	s.mu.Lock()
	rt := s.rejectText
	s.mu.Unlock()
	if rt == "" {
		return false
	}
	for _, t := range texts {
		if strings.Contains(t, rt) {
			return true
		}
	}
	return false
}

func (s *Server) openAIEmbed(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, err.Error())
		return
	}
	s.EmbedRequests.Add(1)
	s.EmbedTexts.Add(int64(len(req.Input)))
	if s.rejected(req.Input) {
		writeErr(w, 400, "content rejected")
		return
	}
	data := make([]map[string]any, len(req.Input))
	for i, t := range req.Input {
		data[i] = map[string]any{"object": "embedding", "index": i, "embedding": Vector(t, FullDim)}
	}
	writeJSON(w, map[string]any{"object": "list", "data": data, "model": req.Model})
}

func (s *Server) openAIChat(w http.ResponseWriter, r *http.Request) {
	var raw map[string]any
	_ = json.NewDecoder(r.Body).Decode(&raw)
	b, _ := json.Marshal(raw)
	s.LastBody.Store(string(b))
	s.mu.Lock()
	reply := s.ChatReply
	s.mu.Unlock()
	writeJSON(w, map[string]any{
		"model":   raw["model"],
		"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": reply}, "finish_reason": "stop"}},
		"usage":   map[string]any{"prompt_tokens": 11, "completion_tokens": 7},
	})
}

func (s *Server) gemini(w http.ResponseWriter, r *http.Request) {
	rest := r.PathValue("rest")
	switch {
	case strings.HasSuffix(rest, ":batchEmbedContents"):
		var req struct {
			Requests []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
				OutputDimensionality int `json:"outputDimensionality"`
			} `json:"requests"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, 400, err.Error())
			return
		}
		s.EmbedRequests.Add(1)
		s.EmbedTexts.Add(int64(len(req.Requests)))
		var texts []string
		for _, rq := range req.Requests {
			var sb strings.Builder
			for _, p := range rq.Content.Parts {
				sb.WriteString(p.Text)
			}
			texts = append(texts, sb.String())
		}
		if s.rejected(texts) {
			writeErr(w, 400, "content rejected")
			return
		}
		embs := make([]any, len(texts))
		for i, t := range texts {
			dim := req.Requests[i].OutputDimensionality
			if dim <= 0 {
				dim = FullDim
			}
			full := Vector(t, FullDim)
			embs[i] = map[string]any{"values": normalize(full[:dim])}
		}
		writeJSON(w, map[string]any{"embeddings": embs})
	case strings.HasSuffix(rest, ":generateContent"):
		var raw map[string]any
		_ = json.NewDecoder(r.Body).Decode(&raw)
		b, _ := json.Marshal(raw)
		s.LastBody.Store(string(b))
		s.mu.Lock()
		reply := s.ChatReply
		s.mu.Unlock()
		writeJSON(w, map[string]any{
			"candidates": []any{map[string]any{
				"content": map[string]any{"role": "model", "parts": []any{
					map[string]any{"text": "thinking...", "thought": true},
					map[string]any{"text": reply},
				}},
				"finishReason": "STOP",
			}},
			"usageMetadata": map[string]any{"promptTokenCount": 11, "candidatesTokenCount": 7, "thoughtsTokenCount": 30},
			"modelVersion":  strings.TrimSuffix(rest, ":generateContent"),
		})
	default:
		writeErr(w, 404, "unknown method")
	}
}

// Tokens splits text into lowercase words and CJK bigrams.
func Tokens(text string) []string {
	var (
		out  []string
		word []rune
		cjk  []rune
	)
	flushWord := func() {
		if len(word) > 0 {
			out = append(out, strings.ToLower(string(word)))
			word = word[:0]
		}
	}
	flushCJK := func() {
		if len(cjk) == 1 {
			out = append(out, string(cjk))
		}
		for i := 0; i+1 < len(cjk); i++ {
			out = append(out, string(cjk[i:i+2]))
		}
		cjk = cjk[:0]
	}
	for _, r := range text {
		switch {
		case unicode.Is(unicode.Han, r):
			flushWord()
			cjk = append(cjk, r)
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			flushCJK()
			word = append(word, r)
		default:
			flushWord()
			flushCJK()
		}
	}
	flushWord()
	flushCJK()
	return out
}

// Vector is the deterministic fake embedding of text (unit length).
func Vector(text string, dim int) []float64 {
	v := make([]float64, dim)
	for _, tok := range Tokens(text) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(tok))
		v[int(h.Sum32()%256)] += 1
	}
	// Small constant tail so truncation changes the norm.
	for i := 256; i < dim; i++ {
		v[i] = 0.01
	}
	return normalize(v)
}

func normalize(v []float64) []float64 {
	var s float64
	for _, x := range v {
		s += x * x
	}
	if s == 0 {
		return v
	}
	inv := 1 / math.Sqrt(s)
	out := make([]float64, len(v))
	for i, x := range v {
		out[i] = x * inv
	}
	return out
}
