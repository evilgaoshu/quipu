package provider

import (
	"context"
	"strings"
)

// ---- chat ----

type openAILLM struct {
	s Settings
	t *transport
}

func (l *openAILLM) Name() string { return OpenAI + "/" + l.s.Model }

type oaiMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type oaiChatRequest struct {
	Model          string         `json:"model"`
	Messages       []oaiMessage   `json:"messages"`
	MaxTokens      int            `json:"max_tokens,omitempty"`
	Temperature    *float64       `json:"temperature,omitempty"`
	ResponseFormat map[string]any `json:"response_format,omitempty"`
}

type oaiChatResponse struct {
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content *string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
}

func (l *openAILLM) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	sys, turns := systemAndTurns(req)
	body := oaiChatRequest{Model: l.s.Model, MaxTokens: req.MaxTokens, Temperature: req.Temperature}
	if body.MaxTokens <= 0 {
		body.MaxTokens = l.s.MaxTokens
	}
	if sys != "" {
		body.Messages = append(body.Messages, oaiMessage{Role: "system", Content: sys})
	}
	for _, m := range turns {
		body.Messages = append(body.Messages, oaiMessage{Role: m.Role, Content: m.Content})
	}
	switch {
	case req.JSONSchema != nil:
		body.ResponseFormat = map[string]any{"type": "json_schema", "json_schema": map[string]any{
			"name": "output", "schema": req.JSONSchema,
		}}
	case req.JSON:
		body.ResponseFormat = map[string]any{"type": "json_object"}
	}
	var out oaiChatResponse
	if err := l.t.postJSON(ctx, joinURL(l.s.BaseURL, "/v1/chat/completions"), body, &out, req.Timeout); err != nil {
		return nil, err
	}
	if len(out.Choices) == 0 {
		return nil, invalid(OpenAI, "response has no choices")
	}
	c := out.Choices[0]
	content := ""
	if c.Message.Content != nil {
		content = *c.Message.Content
	}
	resp := &ChatResponse{
		Content: content, Model: out.Model, FinishReason: c.FinishReason,
		InputTokens: out.Usage.PromptTokens, OutputTokens: out.Usage.CompletionTokens,
	}
	if resp.Model == "" {
		resp.Model = l.s.Model
	}
	if strings.TrimSpace(content) == "" && c.FinishReason == "length" {
		return nil, &Error{Kind: ErrTruncated, Provider: OpenAI, Message: "output hit max_tokens before any content; raise max_tokens"}
	}
	return resp, nil
}

// ---- embeddings ----

type openAIEmbedder struct {
	s Settings
	t *transport
}

func (e *openAIEmbedder) Model() EmbeddingModel {
	return EmbeddingModel{Provider: OpenAI, Model: e.s.Model, Dim: e.s.Dim}
}

type oaiEmbedRequest struct {
	Model      string   `json:"model"`
	Input      []string `json:"input"`
	Dimensions int      `json:"dimensions,omitempty"`
	// EncodingFormat is always float (base64 is not universally supported).
	EncodingFormat string `json:"encoding_format"`
}

type oaiEmbedResponse struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
}

func (e *openAIEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, len(texts))
	for _, b := range batches(len(texts), e.s.BatchSize) {
		req := oaiEmbedRequest{Model: e.s.Model, Input: texts[b[0]:b[1]], EncodingFormat: "float"}
		// Only Matryoshka models accept `dimensions` (OpenAI rejects it for
		// ada-002). Gateways may ignore it; fitDim truncates either way.
		if Matryoshka(e.s.Model) {
			req.Dimensions = e.s.Dim
		}
		var resp oaiEmbedResponse
		if err := e.t.postJSON(ctx, joinURL(e.s.BaseURL, "/v1/embeddings"), req, &resp, 0); err != nil {
			return nil, err
		}
		n := b[1] - b[0]
		if len(resp.Data) != n {
			return nil, invalid(OpenAI, "got %d embeddings for %d inputs", len(resp.Data), n)
		}
		for i, d := range resp.Data {
			idx := d.Index
			if idx < 0 || idx >= n {
				idx = i
			}
			v, err := fitDim(OpenAI, e.s.Model, d.Embedding, e.s.Dim)
			if err != nil {
				return nil, err
			}
			out[b[0]+idx] = v
		}
		for i := b[0]; i < b[1]; i++ {
			if out[i] == nil {
				return nil, invalid(OpenAI, "missing embedding for input %d", i)
			}
		}
	}
	return out, nil
}
