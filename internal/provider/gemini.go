package provider

import (
	"context"
	"net/url"
	"strings"
)

func geminiModelPath(model string) string {
	return "/v1beta/models/" + url.PathEscape(strings.TrimPrefix(model, "models/"))
}

// ---- chat ----

type geminiLLM struct {
	s Settings
	t *transport
}

func (l *geminiLLM) Name() string { return Gemini + "/" + l.s.Model }

type gemPart struct {
	Text    string `json:"text,omitempty"`
	Thought bool   `json:"thought,omitempty"`
}

type gemContent struct {
	Role  string    `json:"role,omitempty"`
	Parts []gemPart `json:"parts"`
}

type gemGenerationConfig struct {
	MaxOutputTokens  int            `json:"maxOutputTokens,omitempty"`
	Temperature      *float64       `json:"temperature,omitempty"`
	ResponseMimeType string         `json:"responseMimeType,omitempty"`
	ResponseSchema   map[string]any `json:"responseSchema,omitempty"`
}

type gemGenerateRequest struct {
	SystemInstruction *gemContent         `json:"systemInstruction,omitempty"`
	Contents          []gemContent        `json:"contents"`
	GenerationConfig  gemGenerationConfig `json:"generationConfig"`
}

type gemGenerateResponse struct {
	Candidates []struct {
		Content      gemContent `json:"content"`
		FinishReason string     `json:"finishReason"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
	ModelVersion string `json:"modelVersion"`
}

func (l *geminiLLM) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	sys, turns := systemAndTurns(req)
	body := gemGenerateRequest{GenerationConfig: gemGenerationConfig{MaxOutputTokens: req.MaxTokens, Temperature: req.Temperature}}
	if body.GenerationConfig.MaxOutputTokens <= 0 {
		body.GenerationConfig.MaxOutputTokens = l.s.MaxTokens
	}
	if sys != "" {
		body.SystemInstruction = &gemContent{Parts: []gemPart{{Text: sys}}}
	}
	for _, m := range turns {
		role := "user"
		if m.Role == "assistant" || m.Role == "model" {
			role = "model"
		}
		body.Contents = append(body.Contents, gemContent{Role: role, Parts: []gemPart{{Text: m.Content}}})
	}
	if req.JSON || req.JSONSchema != nil {
		body.GenerationConfig.ResponseMimeType = "application/json"
		body.GenerationConfig.ResponseSchema = req.JSONSchema
	}
	var out gemGenerateResponse
	u := joinURL(l.s.BaseURL, geminiModelPath(l.s.Model)+":generateContent")
	if err := l.t.postJSON(ctx, u, body, &out, req.Timeout); err != nil {
		return nil, err
	}
	if len(out.Candidates) == 0 {
		if out.PromptFeedback != nil && out.PromptFeedback.BlockReason != "" {
			return nil, &Error{Kind: ErrBadRequest, Provider: Gemini, Message: "prompt blocked: " + out.PromptFeedback.BlockReason}
		}
		return nil, invalid(Gemini, "response has no candidates")
	}
	c := out.Candidates[0]
	var sb strings.Builder
	for _, p := range c.Content.Parts {
		if !p.Thought {
			sb.WriteString(p.Text)
		}
	}
	resp := &ChatResponse{
		Content: sb.String(), Model: out.ModelVersion, FinishReason: c.FinishReason,
		InputTokens:  out.UsageMetadata.PromptTokenCount,
		OutputTokens: out.UsageMetadata.CandidatesTokenCount + out.UsageMetadata.ThoughtsTokenCount,
	}
	if resp.Model == "" {
		resp.Model = l.s.Model
	}
	if strings.TrimSpace(resp.Content) == "" {
		switch c.FinishReason {
		case "MAX_TOKENS":
			return nil, &Error{Kind: ErrTruncated, Provider: Gemini, Message: "output hit maxOutputTokens before any content (thinking models need >= 4096)"}
		case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
			return nil, &Error{Kind: ErrBadRequest, Provider: Gemini, Message: "response blocked: " + c.FinishReason}
		}
	}
	return resp, nil
}

// ---- embeddings ----

type geminiEmbedder struct {
	s Settings
	t *transport
}

func (e *geminiEmbedder) Model() EmbeddingModel {
	return EmbeddingModel{Provider: Gemini, Model: e.s.Model, Dim: e.s.Dim}
}

type gemEmbedRequest struct {
	Model                string     `json:"model"`
	Content              gemContent `json:"content"`
	OutputDimensionality int        `json:"outputDimensionality,omitempty"`
}

type gemBatchEmbedResponse struct {
	Embeddings []struct {
		Values []float64 `json:"values"`
	} `json:"embeddings"`
}

// geminiMaxBatch is the API's limit on requests per batchEmbedContents call.
const geminiMaxBatch = 100

func (e *geminiEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	out := make([][]float32, 0, len(texts))
	model := "models/" + strings.TrimPrefix(e.s.Model, "models/")
	u := joinURL(e.s.BaseURL, geminiModelPath(e.s.Model)+":batchEmbedContents")
	for _, b := range batches(len(texts), min(e.s.BatchSize, geminiMaxBatch)) {
		reqs := make([]gemEmbedRequest, 0, b[1]-b[0])
		for _, t := range texts[b[0]:b[1]] {
			reqs = append(reqs, gemEmbedRequest{Model: model, Content: gemContent{Parts: []gemPart{{Text: t}}}, OutputDimensionality: e.s.Dim})
		}
		var resp gemBatchEmbedResponse
		if err := e.t.postJSON(ctx, u, map[string]any{"requests": reqs}, &resp, 0); err != nil {
			return nil, err
		}
		if len(resp.Embeddings) != len(reqs) {
			return nil, invalid(Gemini, "got %d embeddings for %d inputs", len(resp.Embeddings), len(reqs))
		}
		for _, emb := range resp.Embeddings {
			v, err := fitDim(Gemini, e.s.Model, emb.Values, e.s.Dim)
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
	}
	return out, nil
}
