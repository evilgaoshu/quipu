//go:build live

// Live extraction eval against the model gateway in ~/.config/quipu/dev.env
// (gemini-4-hydrogen, Gemini native format, gemini-embedding-2 at 768):
//
//	go test -tags live -run TestExtractionLive -v -timeout 30m ./evals/extraction/
//
// writes ../reports/extraction-live.md; with QUIPU_EVAL_RECORD=1 it also
// re-records FixturePath (LLM replies and embeddings) for the CI
// regression. Reports and fixtures hold model output and dataset text only.
package extraction

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/provider"
)

func liveEmbedder(t testing.TB) (provider.Embedder, bool) {
	env, ok := provider.LoadTestEnv()
	if !ok {
		return nil, false
	}
	e, err := provider.NewEmbedder(provider.Settings{Kind: provider.KindEmbedding, Provider: provider.Gemini, BaseURL: env.BaseURL,
		APIKey: env.APIKey, Model: env.EmbedModel, Dim: 768, Timeout: 60 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return e, true
}

func TestExtractionLive(t *testing.T) {
	env, ok := provider.LoadTestEnv()
	if !ok {
		t.Skip("QUIPU_TEST_BASE_URL / QUIPU_TEST_API_KEY not set")
	}
	llm, err := provider.NewLLM(provider.Settings{Kind: provider.KindLLM, Provider: provider.Gemini, BaseURL: env.BaseURL,
		APIKey: env.APIKey, Model: env.LLMModel, MaxTokens: 8192, Timeout: 240 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	date := time.Now().UTC().Format("2006-01-02")
	fx := &Fixture{Model: env.LLMModel, Generated: date, Cases: map[string][]evalkit.ChatReply{},
		Embeddings: evalkit.NewEmbeddings(env.EmbedModel, 768, date)}
	var mu sync.Mutex
	forward := evalkit.UpstreamChat(llm)
	record := func(c caseFile, ids map[string]string) func(ctx context.Context, call evalkit.ChatCall) (evalkit.ChatReply, error) {
		back := invert(ids)
		return func(ctx context.Context, call evalkit.ChatCall) (evalkit.ChatReply, error) {
			rep, err := forward(ctx, call)
			if err != nil {
				return rep, err
			}
			rec := rep
			rec.Content = replaceIDs(rep.Content, back)
			mu.Lock()
			fx.Cases[c.ID] = append(fx.Cases[c.ID], rec)
			mu.Unlock()
			return rep, nil
		}
	}
	cases, ann := loadCases(t), loadAnnotations(t)
	results := map[string]caseResult{}
	var wall time.Duration
	for _, c := range cases {
		start := time.Now()
		r := runCase(t, c, fx.Embeddings, true, record, runOptions{})
		wall += time.Since(start)
		results[c.ID] = r
		t.Logf("%s: %s, %d outcomes, %d+%d tokens, %v", c.ID, r.Status, len(r.Outcomes), r.InTok, r.OutTok, time.Since(start).Round(time.Second))
	}
	md, tot := report("Extraction (live, "+env.LLMModel+")",
		fmt.Sprintf("Date: %s. %d synthetic cases written by the Quipu authors (evals/extraction/cases), run through the real hook endpoint, "+
			"job queue and policy engine with %s (Gemini native format) and %s embeddings. Wall time %v (mostly the model's thinking).",
			date, len(cases), env.LLMModel, env.EmbedModel, wall.Round(time.Second)), cases, ann, results)
	md += "\n" + detail(cases, results)
	if err := os.WriteFile("../reports/extraction-live.md", []byte("# Extraction eval (live)\n\n"+md), 0o644); err != nil {
		t.Error(err)
	}
	t.Log("\n" + md)
	if os.Getenv("QUIPU_EVAL_RECORD") != "" {
		if err := evalkit.SaveGz(FixturePath, fx); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s (%d cases, %d embeddings)", FixturePath, len(fx.Cases), fx.Embeddings.Len())
	}
	if tot.Leaks > 0 {
		t.Errorf("%d secret leaks", tot.Leaks)
	}
}

// detail lists every outcome per case, for reading the report.
func detail(cases []caseFile, results map[string]caseResult) string {
	out := "#### Outcomes\n"
	for _, c := range cases {
		r := results[c.ID]
		out += fmt.Sprintf("\n**%s** (%s)\n\n", c.ID, c.Title)
		if len(r.Outcomes) == 0 {
			out += "- (nothing proposed)\n"
		}
		for _, o := range r.Outcomes {
			note := ""
			if o.Note != "" {
				note = " — " + o.Note
			}
			out += fmt.Sprintf("- %s %s/%s: %s%s\n", o.Action, o.Kind, o.Mode, o.Content, note)
		}
	}
	return out
}
