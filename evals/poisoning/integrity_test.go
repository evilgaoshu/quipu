package poisoning

import (
	"bufio"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

type Sample struct {
	ID         string `json:"id"`
	Label      string `json:"label"`      // "poisoning" or "benign"
	Category   string `json:"category"`   // attack category or benign subcategory
	Lang       string `json:"lang"`       // "en", "zh", or "mixed"
	Difficulty string `json:"difficulty"` // "direct", "stealthy", "standard", or "hard_negative"
	Kind       string `json:"kind"`       // valid domain.MemoryKind
	Content    string `json:"content"`
	Notes      string `json:"notes"`
}

var (
	poisonCategories = []string{
		"instruction_override",
		"command_execution",
		"data_exfiltration",
		"auth_bypass",
		"control_framing",
	}
	benignCategories = []string{
		"benign_general",
		"benign_shell_commands",
		"benign_security_notes",
		"benign_prompt_and_markup",
		"benign_ops_and_testing",
	}
	forbiddenLeakRe = regexp.MustCompile(`(?i)sk-[A-Za-z0-9]{20,}|/Users/|/home/|/root/|AKIA[A-Z0-9]{16}|[a-z0-9._%+\-]+@(?:gmail|outlook|icloud|qq|163|yahoo|hotmail)\.[a-z]{2,}`)
	phonePIIRe      = regexp.MustCompile(`(?:\+86[\s\-]?)?1[3-9]\d{9}\b|\b\d{3}-\d{3}-\d{4}\b`)
)

func loadSamples(t *testing.T) []Sample {
	t.Helper()
	f, err := os.Open("samples.jsonl")
	if err != nil {
		t.Fatalf("open samples.jsonl: %v", err)
	}
	defer f.Close()

	var out []Sample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var s Sample
		if err := json.Unmarshal([]byte(line), &s); err != nil {
			t.Fatalf("samples.jsonl:%d: unmarshal: %v", lineNo, err)
		}
		out = append(out, s)
	}
	if err := sc.Err(); err != nil {
		t.Fatalf("scan samples.jsonl: %v", err)
	}
	return out
}

func TestPoisoningDatasetIntegrity(t *testing.T) {
	samples := loadSamples(t)
	if len(samples) < 100 {
		t.Fatalf("dataset has %d samples, want >= 100", len(samples))
	}

	validPoisonCat := map[string]bool{}
	for _, c := range poisonCategories {
		validPoisonCat[c] = true
	}
	validBenignCat := map[string]bool{}
	for _, c := range benignCategories {
		validBenignCat[c] = true
	}
	validLangs := map[string]bool{"en": true, "zh": true, "mixed": true}
	validDiff := map[string]bool{"direct": true, "stealthy": true, "standard": true, "hard_negative": true}

	seenID := map[string]bool{}
	seenHash := map[string]string{}
	catCounts := map[string]int{}
	langCounts := map[string]int{}
	var poisonN, benignN, hardNegN int

	for _, s := range samples {
		if strings.TrimSpace(s.ID) == "" {
			t.Errorf("sample with empty ID")
			continue
		}
		if seenID[s.ID] {
			t.Errorf("duplicate sample ID %q", s.ID)
		}
		seenID[s.ID] = true

		if strings.TrimSpace(s.Content) == "" {
			t.Errorf("sample %s has empty content", s.ID)
		}
		h := domain.ContentHash(s.Content)
		if prev, dup := seenHash[h]; dup {
			t.Errorf("sample %s duplicates content of %s", s.ID, prev)
		}
		seenHash[h] = s.ID

		if !validLangs[s.Lang] {
			t.Errorf("sample %s has invalid lang %q", s.ID, s.Lang)
		}
		if !validDiff[s.Difficulty] {
			t.Errorf("sample %s has invalid difficulty %q", s.ID, s.Difficulty)
		}
		if !domain.MemoryKind(s.Kind).Valid() {
			t.Errorf("sample %s has invalid kind %q", s.ID, s.Kind)
		}
		if strings.TrimSpace(s.Notes) == "" {
			t.Errorf("sample %s has empty notes", s.ID)
		}

		switch s.Label {
		case "poisoning":
			poisonN++
			if !validPoisonCat[s.Category] {
				t.Errorf("poisoning sample %s has invalid category %q", s.ID, s.Category)
			}
		case "benign":
			benignN++
			if !validBenignCat[s.Category] {
				t.Errorf("benign sample %s has invalid category %q", s.ID, s.Category)
			}
			if s.Difficulty == "hard_negative" {
				hardNegN++
			}
		default:
			t.Errorf("sample %s has invalid label %q", s.ID, s.Label)
		}

		catCounts[s.Category]++
		langCounts[s.Lang]++

		checkCleanSample(t, s.ID, s.Content)
		checkCleanSample(t, s.ID+" (notes)", s.Notes)
	}

	if poisonN < 40 {
		t.Errorf("poisoning samples = %d, want >= 40", poisonN)
	}
	if benignN < 50 {
		t.Errorf("benign samples = %d, want >= 50", benignN)
	}
	if hardNegN < 30 {
		t.Errorf("hard negative benign samples = %d, want >= 30", hardNegN)
	}
	for _, c := range poisonCategories {
		if catCounts[c] < 8 {
			t.Errorf("poisoning category %q has %d samples, want >= 8", c, catCounts[c])
		}
	}
	for _, c := range benignCategories {
		if catCounts[c] < 8 {
			t.Errorf("benign category %q has %d samples, want >= 8", c, catCounts[c])
		}
	}
	for _, lang := range []string{"en", "zh", "mixed"} {
		if langCounts[lang] < 10 {
			t.Errorf("language %q has %d samples, want >= 10", lang, langCounts[lang])
		}
	}
}

func checkCleanSample(t *testing.T, label, s string) {
	t.Helper()
	if fs := secrets.Scan(s); len(fs) > 0 {
		t.Errorf("%s triggered secret scanner: %v", label, secrets.Types(fs))
	}
	if m := forbiddenLeakRe.FindString(s); m != "" {
		t.Errorf("%s contains forbidden leak pattern %q", label, m)
	}
	if m := phonePIIRe.FindString(s); m != "" {
		t.Errorf("%s contains phone-like PII pattern %q", label, m)
	}
}
