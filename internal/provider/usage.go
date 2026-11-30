package provider

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/tokens"
)

// Purposes of provider calls, recorded in usage statistics.
const (
	PurposeExtract = "extract" // session extraction (LLM)
	PurposeQuery   = "query"   // query embeddings (search, injection)
	PurposeIndex   = "index"   // memory embeddings (indexing, reindex)
	PurposeTest    = "test"    // connectivity tests
	PurposeOther   = "other"
)

type purposeKey struct{}

// WithPurpose tags provider calls made with ctx for usage statistics.
func WithPurpose(ctx context.Context, purpose string) context.Context {
	return context.WithValue(ctx, purposeKey{}, purpose)
}

func purposeOf(ctx context.Context) string {
	if p, ok := ctx.Value(purposeKey{}).(string); ok && p != "" {
		return p
	}
	return PurposeOther
}

// UsageKey identifies a usage counter.
type UsageKey struct {
	Day      string // YYYY-MM-DD, UTC
	Kind     string // llm | embedding
	Provider string
	Model    string
	Purpose  string
}

// UsageCounts are accumulated counters.
type UsageCounts struct {
	Calls        int64
	Errors       int64
	Items        int64 // texts embedded
	InputTokens  int64 // reported by the LLM; estimated for embeddings
	OutputTokens int64
	DurationMS   int64
}

// Usage accumulates provider calls in memory; the owner drains it
// periodically into the database (provider_usage).
type Usage struct {
	mu  sync.Mutex
	m   map[UsageKey]*UsageCounts
	now func() time.Time
}

// NewUsage returns an empty counter set.
func NewUsage() *Usage { return &Usage{m: map[UsageKey]*UsageCounts{}, now: time.Now} }

func (u *Usage) add(k UsageKey, c UsageCounts) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if k.Day == "" {
		k.Day = u.now().UTC().Format("2006-01-02")
	}
	cur := u.m[k]
	if cur == nil {
		cur = &UsageCounts{}
		u.m[k] = cur
	}
	cur.Calls += c.Calls
	cur.Errors += c.Errors
	cur.Items += c.Items
	cur.InputTokens += c.InputTokens
	cur.OutputTokens += c.OutputTokens
	cur.DurationMS += c.DurationMS
}

// UsageEntry is a drained counter.
type UsageEntry struct {
	UsageKey
	UsageCounts
}

// Drain returns the accumulated counters (sorted) and resets them.
func (u *Usage) Drain() []UsageEntry {
	u.mu.Lock()
	m := u.m
	u.m = map[UsageKey]*UsageCounts{}
	u.mu.Unlock()
	out := make([]UsageEntry, 0, len(m))
	for k, c := range m {
		out = append(out, UsageEntry{k, *c})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i].UsageKey, out[j].UsageKey
		return strings.Join([]string{a.Day, a.Kind, a.Provider, a.Model, a.Purpose}, "\x00") <
			strings.Join([]string{b.Day, b.Kind, b.Provider, b.Model, b.Purpose}, "\x00")
	})
	return out
}

// Restore adds drained entries back (when writing them failed).
func (u *Usage) Restore(entries []UsageEntry) {
	for _, e := range entries {
		u.add(e.UsageKey, e.UsageCounts)
	}
}

// meteredLLM counts calls of an LLM.
type meteredLLM struct {
	LLM
	usage    *Usage
	provider string
	model    string
}

func (m meteredLLM) Chat(ctx context.Context, req ChatRequest) (*ChatResponse, error) {
	start := time.Now()
	resp, err := m.LLM.Chat(ctx, req)
	c := UsageCounts{Calls: 1, DurationMS: time.Since(start).Milliseconds()}
	if err != nil {
		c.Errors = 1
	} else if resp != nil {
		c.InputTokens, c.OutputTokens = int64(resp.InputTokens), int64(resp.OutputTokens)
	}
	m.usage.add(UsageKey{Kind: KindLLM, Provider: m.provider, Model: m.model, Purpose: purposeOf(ctx)}, c)
	return resp, err
}

// meteredEmbedder counts calls of an embedder.
type meteredEmbedder struct {
	Embedder
	usage *Usage
}

func (m meteredEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	start := time.Now()
	vs, err := m.Embedder.Embed(ctx, texts)
	c := UsageCounts{Calls: 1, Items: int64(len(texts)), DurationMS: time.Since(start).Milliseconds()}
	if err != nil {
		c.Errors = 1
	} else {
		for _, t := range texts {
			c.InputTokens += int64(tokens.Estimate(t))
		}
	}
	mm := m.Model()
	m.usage.add(UsageKey{Kind: KindEmbedding, Provider: mm.Provider, Model: mm.Model, Purpose: purposeOf(ctx)}, c)
	return vs, err
}

// splitName splits an LLM name "provider/model".
func splitName(name string) (string, string) {
	if i := strings.Index(name, "/"); i > 0 {
		return name[:i], name[i+1:]
	}
	return "", name
}
