package provider

import (
	"fmt"
	"math"
	"strings"
)

// Normalize scales v to unit L2 length in place and returns it. A zero
// vector is returned unchanged.
func Normalize(v []float32) []float32 {
	var sum float64
	for _, x := range v {
		sum += float64(x) * float64(x)
	}
	if sum == 0 {
		return v
	}
	inv := float32(1 / math.Sqrt(sum))
	for i := range v {
		v[i] *= inv
	}
	return v
}

// Matryoshka reports whether the model's embeddings are nested
// (Matryoshka representation learning), so that a prefix of the vector,
// re-normalised, is a valid lower-dimensional embedding. The evaluation in
// docs/research/embedding.md verified this for gemini-embedding-*.
func Matryoshka(model string) bool {
	m := strings.ToLower(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	return strings.HasPrefix(m, "gemini-embedding") || strings.HasPrefix(m, "text-embedding-3") ||
		strings.HasPrefix(m, "text-embedding-004") || strings.HasPrefix(m, "text-embedding-005")
}

// DefaultDim returns the dimension used when none is configured, or 0 if
// the model is unknown.
func DefaultDim(model string) int {
	m := strings.ToLower(model)
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	switch {
	case strings.HasPrefix(m, "gemini-embedding"), strings.HasPrefix(m, "text-embedding-00"):
		return 768
	case strings.HasPrefix(m, "text-embedding-3-small"), m == "text-embedding-ada-002":
		return 1536
	case strings.HasPrefix(m, "text-embedding-3-large"):
		return 3072
	}
	return 0
}

// fitDim converts a raw provider vector to dim dimensions: truncated (for
// Matryoshka models) and L2-normalised. Gateways' OpenAI-compatible
// endpoints ignore `dimensions` and always return the full vector, so
// truncation happens client-side.
func fitDim(provider, model string, raw []float64, dim int) ([]float32, error) {
	n := len(raw)
	switch {
	case n == 0:
		return nil, invalid(provider, "empty embedding")
	case dim > 0 && n < dim:
		return nil, &Error{Kind: ErrConfig, Provider: provider,
			Message: fmt.Sprintf("model %s returned %d dimensions, fewer than the configured %d", model, n, dim)}
	case dim > 0 && n > dim && !Matryoshka(model):
		return nil, &Error{Kind: ErrConfig, Provider: provider,
			Message: fmt.Sprintf("model %s returned %d dimensions but %d are configured, and it is not known to support truncation; set embedding.dim = %d", model, n, dim, n)}
	}
	if dim > 0 && n > dim {
		raw = raw[:dim]
	}
	out := make([]float32, len(raw))
	for i, x := range raw {
		out[i] = float32(x)
	}
	return Normalize(out), nil
}
