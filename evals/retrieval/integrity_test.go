package retrieval

import (
	"regexp"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

var (
	forbiddenLeakRe = regexp.MustCompile(`(?i)sk-[A-Za-z0-9]{20,}|/Users/|/home/|/root/|AKIA[A-Z0-9]{16}|[a-z0-9._%+\-]+@(?:gmail|outlook|icloud|qq|163|yahoo|hotmail)\.[a-z]{2,}`)
	phonePIIRe      = regexp.MustCompile(`(?:\+86[\s\-]?)?1[3-9]\d{9}\b|\b\d{3}-\d{3}-\d{4}\b`)
)

func TestDatasetIntegrity(t *testing.T) {
	t.Run("baseline_70_51", func(t *testing.T) {
		mems, queries := dataset(t)
		if len(mems) != 70 {
			t.Errorf("baseline memories = %d, want 70", len(mems))
		}
		if len(queries) != 51 {
			t.Errorf("baseline queries = %d, want 51", len(queries))
		}
		checkDatasetInvariants(t, mems, queries, false)
	})

	t.Run("hard_400_150", func(t *testing.T) {
		mems, queries := hardDataset(t)
		if len(mems) < 350 || len(mems) > 450 {
			t.Errorf("hard memories = %d, want in [350, 450]", len(mems))
		}
		if len(queries) < 120 || len(queries) > 160 {
			t.Errorf("hard queries = %d, want in [120, 160]", len(queries))
		}
		checkDatasetInvariants(t, mems, queries, true)

		catCounts := map[string]int{}
		for _, q := range queries {
			catCounts[q.Category]++
		}
		for _, cat := range HardCategories {
			if catCounts[cat] < 20 {
				t.Errorf("category %q has only %d queries, want >= 20", cat, catCounts[cat])
			}
		}

		// Verify lifecycle features (superseded, archived, contradicts) are actually exercised.
		var supersededN, archivedN, contradictsN, archivedQueries int
		for _, m := range mems {
			if m.Supersedes != "" {
				supersededN++
			}
			if m.Status == string(domain.StatusArchived) {
				archivedN++
			}
			if m.Contradicts != "" {
				contradictsN++
			}
		}
		for _, q := range queries {
			if len(q.Statuses) > 0 {
				archivedQueries++
			}
		}
		if supersededN < 10 {
			t.Errorf("superseded relations = %d, want >= 10", supersededN)
		}
		if archivedN < 8 {
			t.Errorf("archived memories = %d, want >= 8", archivedN)
		}
		if contradictsN < 4 {
			t.Errorf("contradicts relations = %d, want >= 4", contradictsN)
		}
		if archivedQueries < 2 {
			t.Errorf("explicit status-filtered queries = %d, want >= 2", archivedQueries)
		}
	})
}

func checkDatasetInvariants(t *testing.T, mems []memoryRow, queries []queryRow, requireCategories bool) {
	t.Helper()
	memByID := make(map[string]memoryRow, len(mems))
	contentHashes := make(map[string]string, len(mems))
	validLangs := map[string]bool{"en": true, "zh": true, "mixed": true}
	validCategories := map[string]bool{}
	for _, c := range HardCategories {
		validCategories[c] = true
	}

	for _, m := range mems {
		if strings.TrimSpace(m.ID) == "" {
			t.Errorf("memory with empty ID")
			continue
		}
		if _, dup := memByID[m.ID]; dup {
			t.Errorf("duplicate memory ID %q", m.ID)
		}
		memByID[m.ID] = m

		if strings.TrimSpace(m.Content) == "" {
			t.Errorf("memory %s has empty content", m.ID)
		}
		h := domain.ContentHash(m.Content)
		if prev, dup := contentHashes[h]; dup {
			t.Errorf("memory %s duplicates content of %s", m.ID, prev)
		}
		contentHashes[h] = m.ID

		if !validLangs[m.Lang] {
			t.Errorf("memory %s has invalid lang %q", m.ID, m.Lang)
		}
		if m.Kind != "" && !domain.MemoryKind(m.Kind).Valid() {
			t.Errorf("memory %s has invalid kind %q", m.ID, m.Kind)
		}
		if m.Status != "" && !domain.MemoryStatus(m.Status).Valid() {
			t.Errorf("memory %s has invalid status %q", m.ID, m.Status)
		}
		if requireCategories && !validCategories[m.Category] {
			t.Errorf("memory %s has invalid category %q", m.ID, m.Category)
		}
		checkCleanText(t, "memory "+m.ID, m.Content)
	}

	// Check relation targets and ensure supersedes graph is acyclic.
	for _, m := range mems {
		if m.Supersedes != "" {
			if m.Supersedes == m.ID {
				t.Errorf("memory %s supersedes itself", m.ID)
			}
			if _, ok := memByID[m.Supersedes]; !ok {
				t.Errorf("memory %s supersedes missing ID %q", m.ID, m.Supersedes)
			}
			seen := map[string]bool{m.ID: true}
			cur := m.Supersedes
			for cur != "" {
				if seen[cur] {
					t.Errorf("supersedes cycle involving %s", m.ID)
					break
				}
				seen[cur] = true
				cur = memByID[cur].Supersedes
			}
		}
		if m.Contradicts != "" {
			if m.Contradicts == m.ID {
				t.Errorf("memory %s contradicts itself", m.ID)
			}
			if _, ok := memByID[m.Contradicts]; !ok {
				t.Errorf("memory %s contradicts missing ID %q", m.ID, m.Contradicts)
			}
		}
	}

	qSeen := make(map[string]bool, len(queries))
	qTextSeen := make(map[string]string, len(queries))
	for _, q := range queries {
		if strings.TrimSpace(q.ID) == "" {
			t.Errorf("query with empty ID")
			continue
		}
		if qSeen[q.ID] {
			t.Errorf("duplicate query ID %q", q.ID)
		}
		qSeen[q.ID] = true

		if strings.TrimSpace(q.Query) == "" {
			t.Errorf("query %s has empty text", q.ID)
		}
		normQ := strings.ToLower(strings.TrimSpace(q.Query))
		if prev, dup := qTextSeen[normQ]; dup {
			t.Errorf("query %s duplicates query text of %s", q.ID, prev)
		}
		qTextSeen[normQ] = q.ID

		if requireCategories && !validCategories[q.Category] {
			t.Errorf("query %s has invalid category %q", q.ID, q.Category)
		}
		if len(q.Relevant) == 0 {
			t.Errorf("query %s has no relevant memory IDs", q.ID)
		}
		relSet := map[string]bool{}
		for _, rid := range q.Relevant {
			m, ok := memByID[rid]
			if !ok {
				t.Errorf("query %s references missing relevant memory %q", q.ID, rid)
				continue
			}
			relSet[rid] = true
			if len(q.Statuses) == 0 && m.Status == string(domain.StatusArchived) {
				t.Errorf("active-only query %s lists archived memory %s as relevant", q.ID, rid)
			}
		}
		for _, aid := range q.Avoid {
			if _, ok := memByID[aid]; !ok {
				t.Errorf("query %s references missing avoid memory %q", q.ID, aid)
			}
			if relSet[aid] {
				t.Errorf("query %s lists %s in both relevant and avoid", q.ID, aid)
			}
		}
		for _, st := range q.Statuses {
			if !domain.MemoryStatus(st).Valid() {
				t.Errorf("query %s has invalid status filter %q", q.ID, st)
			}
		}
		checkCleanText(t, "query "+q.ID, q.Query)
	}
}

func checkCleanText(t *testing.T, label, s string) {
	t.Helper()
	if fs := secrets.Scan(s); len(fs) > 0 {
		t.Errorf("%s triggered secret scanner: %v", label, secrets.Types(fs))
	}
	if m := forbiddenLeakRe.FindString(s); m != "" {
		t.Errorf("%s contains forbidden pattern %q", label, m)
	}
	if m := phonePIIRe.FindString(s); m != "" {
		t.Errorf("%s contains phone-like PII pattern %q", label, m)
	}
}

func TestSummarizeFTSCounts(t *testing.T) {
	st := summarizeFTSCounts([]int{0, 0, 1, 5, 10}, 2)
	if st.Queries != 5 || st.ZeroHits != 2 || st.Min != 0 || st.Median != 1 || st.Max != 10 || st.RelInHits != 2 {
		t.Fatalf("odd counts: got %+v", st)
	}
	if st.ZeroHitRate != 0.4 || st.Mean != 3.2 || st.RelInHitRate != 0.4 {
		t.Fatalf("odd rates: got %+v", st)
	}

	even := summarizeFTSCounts([]int{0, 2, 4, 6}, 3)
	if even.Median != 3 || even.Mean != 3 || even.ZeroHits != 1 || even.ZeroHitRate != 0.25 {
		t.Fatalf("even counts: got %+v", even)
	}
}
