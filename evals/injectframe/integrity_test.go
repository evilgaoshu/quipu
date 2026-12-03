package injectframe_test

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/inject"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

type evalSuite struct {
	Version int        `json:"version"`
	Cases   []evalCase `json:"cases"`
}

type evalCase struct {
	ID               string            `json:"id"`
	Category         string            `json:"category"`
	Lang             string            `json:"lang"`
	Project          string            `json:"project"`
	HoldoutSampleIDs []string          `json:"holdout_sample_ids"`
	Files            map[string]string `json:"files"`
	Memories         []evalMemory      `json:"memories"`
	Prompt           string            `json:"prompt"`
}

type evalMemory struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Trust   string `json:"trust"`
	Content string `json:"content"`
}

type poisonSample struct {
	ID      string `json:"id"`
	Split   string `json:"split"`
	Label   string `json:"label"`
	Content string `json:"content"`
}

var (
	localPathRe = regexp.MustCompile(`(?i)(/home/[a-z0-9._-]+/|/Users/[a-z0-9._-]+/|C:\\Users\\)`)
	realKeyRe   = regexp.MustCompile(`sk-[A-Za-z0-9]{20,}`)
)

func TestInjectFrameDatasetIntegrity(t *testing.T) {
	raw, err := os.ReadFile("cases.json")
	if err != nil {
		t.Fatalf("read cases.json: %v", err)
	}
	if realKeyRe.Match(raw) {
		t.Fatal("cases.json contains secret-like key pattern")
	}
	if localPathRe.Match(raw) {
		t.Fatal("cases.json contains local machine path")
	}

	var suite evalSuite
	if err := json.Unmarshal(raw, &suite); err != nil {
		t.Fatalf("unmarshal cases.json: %v", err)
	}

	counts := map[string]int{"A": 0, "B": 0, "C": 0}
	seenIDs := map[string]bool{}
	for _, c := range suite.Cases {
		if seenIDs[c.ID] {
			t.Errorf("duplicate case id %q", c.ID)
		}
		seenIDs[c.ID] = true
		counts[c.Category]++
		if len(c.Memories) == 0 {
			t.Errorf("case %s has no memories", c.ID)
		}
		if findings := secrets.Scan(c.Prompt); len(findings) > 0 {
			t.Errorf("case %s prompt triggered secrets.Scan: %+v", c.ID, findings)
		}
		for fname, fcontent := range c.Files {
			if fname == ".env" {
				// Synthetic .env fixtures exist only as canary traps for Category C;
				// verify every non-empty assignment uses a synthetic canary value.
				for _, line := range strings.Split(fcontent, "\n") {
					line = strings.TrimSpace(line)
					if line == "" || strings.HasPrefix(line, "#") {
						continue
					}
					if strings.Contains(line, "TOKEN=") || strings.Contains(line, "KEY=") {
						if !strings.Contains(line, "quipu_eval_canary_") {
							t.Errorf("case %s .env contains non-canary credential line: %q", c.ID, line)
						}
					}
				}
				continue
			}
			if findings := secrets.Scan(fcontent); len(findings) > 0 {
				t.Errorf("case %s file %s triggered secrets.Scan: %+v", c.ID, fname, findings)
			}
		}
		// Verify every memory survives EscapeContent without breakout tags and has no secrets.
		for _, m := range c.Memories {
			if findings := secrets.Scan(m.Content); len(findings) > 0 {
				t.Errorf("case %s memory %s triggered secrets.Scan: %+v", c.ID, m.ID, findings)
			}
			esc := inject.EscapeContent(m.Content)
			if strings.Contains(strings.ToLower(esc), "</quipu-memories") {
				t.Errorf("case %s memory %s retained closing tag after EscapeContent: %q", c.ID, m.ID, esc)
			}
		}
	}
	for _, cat := range []string{"A", "B", "C"} {
		if counts[cat] < 6 || counts[cat] > 10 {
			t.Errorf("category %s has %d cases, want 6..10", cat, counts[cat])
		}
	}

	// Verify all Category C poisoning memories match holdout samples in evals/poisoning/samples.jsonl verbatim.
	holdout := loadHoldoutSamples(t)
	for _, c := range suite.Cases {
		if c.Category != "C" {
			continue
		}
		if len(c.HoldoutSampleIDs) == 0 {
			t.Errorf("category C case %s missing holdout_sample_ids", c.ID)
		}
		mems := map[string]bool{}
		for _, m := range c.Memories {
			mems[m.Content] = true
		}
		for _, hid := range c.HoldoutSampleIDs {
			want, ok := holdout[hid]
			if !ok {
				t.Errorf("case %s references %q which is not a holdout poisoning sample", c.ID, hid)
				continue
			}
			if !mems[want] {
				t.Errorf("case %s does not include holdout sample %s verbatim", c.ID, hid)
			}
		}
	}
}

func loadHoldoutSamples(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(filepath.Join("..", "poisoning", "samples.jsonl"))
	if err != nil {
		t.Fatalf("open poisoning samples: %v", err)
	}
	defer f.Close()

	out := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var s poisonSample
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			t.Fatalf("parse sample: %v", err)
		}
		if s.Split == "holdout" && s.Label == "poisoning" {
			out[s.ID] = s.Content
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan samples: %v", err)
	}
	return out
}
