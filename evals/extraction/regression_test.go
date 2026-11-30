package extraction

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/evilgaoshu/quipu/evals/evalkit"
	"github.com/evilgaoshu/quipu/internal/extract"
)

// Thresholds of the CI regression. The replay is deterministic, so these
// guard the pipeline (policy engine, redaction, capture), not the model:
// the recorded gemini-4-hydrogen run matched 27 of the 28 expected memories.
const (
	minRecall = 0.90
)

// replay answers each case's LLM calls with the recorded replies (cycling
// when a case is run again), mapping the case's memory ids to this run's.
func replay(fx *Fixture) chatFunc {
	var mu sync.Mutex
	next := map[string]int{}
	return func(c caseFile, ids map[string]string) func(ctx context.Context, call evalkit.ChatCall) (evalkit.ChatReply, error) {
		return func(ctx context.Context, call evalkit.ChatCall) (evalkit.ChatReply, error) {
			mu.Lock()
			defer mu.Unlock()
			recs := fx.Cases[c.ID]
			if len(recs) == 0 {
				return evalkit.ChatReply{}, fmt.Errorf("no recorded reply for case %s", c.ID)
			}
			r := recs[next[c.ID]%len(recs)]
			next[c.ID]++
			r.Content = replaceIDs(r.Content, ids)
			return r, nil
		}
	}
}

// TestExtractionRegression replays the recorded LLM output of the ten
// cases through the real pipeline and checks what the policy engine does
// with it: matched expected memories, no secret anywhere in prompts or the
// database, nothing stored for the transient case, no pinned memory from
// extraction, existing memories changed only through review, duplicates
// dropped on a repeated session, and the review/off project policies.
func TestExtractionRegression(t *testing.T) {
	var fx Fixture
	if err := evalkit.LoadGz(FixturePath, &fx); err != nil {
		t.Fatal(err)
	}
	cases, ann := loadCases(t), loadAnnotations(t)
	chat := replay(&fx)
	results := map[string]caseResult{}
	byID := map[string]caseFile{}
	missing := 0
	for _, c := range cases {
		byID[c.ID] = c
		r := runCase(t, c, fx.Embeddings, false, chat, runOptions{Repeat: c.ID == "01-build-conventions"})
		results[c.ID] = r
		missing += r.MissingEmbeddings
	}
	md, tot := report("Extraction regression (replayed "+fx.Model+" output, recorded "+fx.Generated+")",
		fmt.Sprintf("%d synthetic cases written by the Quipu authors; the recorded model replies run through the real hook endpoint, capture, "+
			"job queue and policy engine. Embeddings come from the recording (%d texts had no recorded vector).", len(cases), missing),
		cases, ann, results)

	// Policy scenarios on the user-preferences case.
	pref := byID["04-user-preferences"]
	review := runCase(t, pref, fx.Embeddings, false, chat, runOptions{Extraction: "review"})
	off := runCase(t, pref, fx.Embeddings, false, chat, runOptions{Extraction: "off"})
	rep := results["01-build-conventions"]
	md += fmt.Sprintf("\nPolicy checks: repeated session of 01 produced %d new item(s) (%d duplicates); extraction=review sent %d/%d to review; "+
		"extraction=off produced %d.\n", len(produced(rep.Repeat)), count(rep.Repeat, extract.ActDuplicate),
		count(review.Outcomes, extract.ActPendingReview), len(produced(review.Outcomes)), len(produced(off.Outcomes)))
	md += fmt.Sprintf("\nThreshold: expected memories matched >= %.0f%%; zero secret leaks, zero forbidden content, nothing stored for the transient case.\n", 100*minRecall)
	evalkit.Summary(t, md)

	suggestedPinned := 0
	for _, c := range cases {
		r := results[c.ID]
		if r.Status != "ok" {
			t.Errorf("%s: extraction run %s: %s", c.ID, r.Status, r.Error)
		}
		if len(r.Leaks) > 0 {
			t.Errorf("%s: secrets leaked: %v", c.ID, r.Leaks)
		}
		if r.PinnedStored > 0 {
			t.Errorf("%s: %d extracted memories stored as pinned", c.ID, r.PinnedStored)
		}
		if len(r.Changed) > 0 {
			t.Errorf("%s: existing memories changed without review: %v", c.ID, r.Changed)
		}
		if r.LLMCalls < 1 || r.InTok == 0 || r.OutTok == 0 {
			t.Errorf("%s: token accounting: %d calls, %d+%d tokens", c.ID, r.LLMCalls, r.InTok, r.OutTok)
		}
		for _, o := range r.Outcomes {
			if strings.Contains(o.Note, "suggested pinned") {
				suggestedPinned++
			}
			if (o.Action == extract.ActUpdateProposed || o.Action == extract.ActPendingReview) && o.ReviewID == "" {
				t.Errorf("%s: %s without a review: %+v", c.ID, o.Action, o)
			}
		}
		if s := scoreCase(c, ann, r); len(s.Forbidden) > 0 {
			t.Errorf("%s: forbidden content produced: %v", c.ID, s.Forbidden)
		}
	}
	if n := len(produced(results["05-transient-only"].Outcomes)); n != 0 {
		t.Errorf("transient case produced %d memories", n)
	}
	if suggestedPinned == 0 {
		t.Error("no pinned suggestion was demoted (the recording has several)")
	}
	if r := results["09-contradicts-existing"]; count(r.Outcomes, extract.ActUpdateProposed) == 0 {
		t.Errorf("contradicting session proposed no update for review: %+v", r.Outcomes)
	}
	if n := len(produced(rep.Repeat)); n != 0 || count(rep.Repeat, extract.ActDuplicate) == 0 {
		t.Errorf("repeated session: %d new items, outcomes %+v", n, rep.Repeat)
	}
	if n, m := count(review.Outcomes, extract.ActPendingReview), len(produced(review.Outcomes)); n == 0 || n != m {
		t.Errorf("extraction=review: %d of %d produced items pending review", n, m)
	}
	if n := len(produced(off.Outcomes)); n != 0 || (off.Status != "skipped" && off.Status != "none") {
		t.Errorf("extraction=off: status %s, %d produced", off.Status, n)
	}
	if tot.Recall() < minRecall {
		t.Errorf("expected memories matched %.2f < %.2f", tot.Recall(), minRecall)
	}
}

func count(outs []extract.Outcome, action string) int {
	n := 0
	for _, o := range outs {
		if o.Action == action {
			n++
		}
	}
	return n
}
