package extract

import (
	"os"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/store"
)

func TestPromptMatchesEval(t *testing.T) {
	eval, err := os.ReadFile("../../evals/extraction/prompt.md")
	if err != nil {
		t.Skip("eval prompt not available:", err)
	}
	// The embedded copy is the eval prompt plus a provenance comment.
	if !strings.HasSuffix(promptDoc, string(eval)) {
		t.Fatal("internal/extract/prompt.md differs from evals/extraction/prompt.md")
	}
	sys, tpl := Prompt()
	if !strings.Contains(sys, "memory curator") || !strings.Contains(tpl, "{{transcript}}") || !strings.Contains(tpl, "{{existing}}") || !strings.Contains(tpl, "{{current_summary}}") {
		t.Fatalf("prompt blocks: %q / %q", sys[:40], tpl)
	}
	u := renderUser(tpl, "repo: x", "(none)", "(none)", "[user] {{context}} literal")
	if !strings.Contains(u, "[user] {{context}} literal") || !strings.Contains(u, "repo: x") || !strings.Contains(u, "<current_summary>") {
		t.Fatalf("render: %s", u)
	}
}

func TestParseProposals(t *testing.T) {
	ok := []struct {
		in string
		n  int
	}{
		{`{"memories": []}`, 0},
		{"```json\n{\"memories\":[{\"op\":\"add\",\"content\":\"x\"}]}\n```", 1},
		{"Here you go:\n{\"memories\":[{\"op\":\"add\",\"content\":\"x\"},{\"op\":\"archive\",\"target_id\":\"m1\"}]}\nThanks", 2},
	}
	for _, c := range ok {
		ps, err := ParseProposals(c.in)
		if err != nil || len(ps) != c.n {
			t.Errorf("ParseProposals(%q) = %v, %v", c.in, ps, err)
		}
	}
	for _, bad := range []string{"", "no json here", `{"items": []}`, `{"memories": [}`} {
		if _, err := ParseProposals(bad); err == nil {
			t.Errorf("ParseProposals(%q) accepted", bad)
		}
	}
}

func TestChunkEvents(t *testing.T) {
	evs := []store.SessionEvent{{Seq: 1, Tokens: 5}, {Seq: 2, Tokens: 5}, {Seq: 3, Tokens: 20}, {Seq: 4, Tokens: 1}}
	chunks := chunkEvents(evs, 10)
	if len(chunks) != 3 || len(chunks[0]) != 2 || chunks[1][0].Seq != 3 || chunks[2][0].Seq != 4 {
		t.Fatalf("%+v", chunks)
	}
	if r := renderEvents([]store.SessionEvent{{Role: "user", Content: "hi"}, {Role: "tool", Content: "[tool Bash] ls"}}); r != "[user] hi\n[tool] [tool Bash] ls" {
		t.Fatalf("%q", r)
	}
}

func TestJaccard(t *testing.T) {
	a, b := termSet("run make lint before pushing"), termSet("Run make lint before pushing.")
	if jaccard(a, b) != 1 {
		t.Fatal(jaccard(a, b))
	}
	if j := jaccard(a, termSet("deploy with helm")); j != 0 {
		t.Fatal(j)
	}
}
