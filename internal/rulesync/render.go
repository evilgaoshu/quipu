package rulesync

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

// KindOrder is the fixed section order shared with internal/importexport/markdown.go.
var KindOrder = []domain.MemoryKind{
	domain.KindFact,
	domain.KindPreference,
	domain.KindDecision,
	domain.KindProcedure,
	domain.KindNote,
}

// KindTitles maps each memory kind to its Markdown section heading.
var KindTitles = map[domain.MemoryKind]string{
	domain.KindFact:       "Facts",
	domain.KindPreference: "Preferences",
	domain.KindDecision:   "Decisions",
	domain.KindProcedure:  "Procedures",
	domain.KindNote:       "Notes",
}

// DefaultInclude is the default for `quipu sync rules --include`: active
// memories that are either human-confirmed (trust=human) or pinned
// (mode=pinned). Without an explicit --include, team projects with
// inject_trust=human are narrowed to the human-confirmed ones.
const DefaultInclude = "human,pinned"

// IncludeFilter controls which active memories are selected for rule syncing.
type IncludeFilter struct {
	Human  bool
	Pinned bool
	Agent  bool
}

// ParseInclude parses a comma-separated --include specification.
// Supported tokens: human (alias confirmed), pinned, agent, all.
// Empty string uses DefaultInclude (human,pinned).
func ParseInclude(spec string) (IncludeFilter, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		spec = DefaultInclude
	}
	var f IncludeFilter
	for _, raw := range strings.Split(spec, ",") {
		tok := strings.ToLower(strings.TrimSpace(raw))
		if tok == "" {
			continue
		}
		switch tok {
		case "human", "confirmed":
			f.Human = true
		case "pinned":
			f.Pinned = true
		case "agent":
			f.Agent = true
		case "all":
			f.Human, f.Pinned, f.Agent = true, true, true
		default:
			return IncludeFilter{}, fmt.Errorf("invalid --include token %q: want human, pinned, agent, or all", tok)
		}
	}
	if !f.Human && !f.Pinned && !f.Agent {
		return IncludeFilter{}, fmt.Errorf("empty --include filter: want human, pinned, agent, or all")
	}
	return f, nil
}

// Match reports whether m satisfies the include filter.
func (f IncludeFilter) Match(m *domain.Memory) bool {
	if f.Human && m.Trust == domain.TrustHuman {
		return true
	}
	if f.Pinned && m.Mode == domain.ModePinned {
		return true
	}
	if f.Agent && m.Trust == domain.TrustAgent {
		return true
	}
	return false
}

// SelectMemories filters mems for syncing into a repository's rule files and
// returns them in deterministic order (pinned first, then ID ascending).
// Superseded, expired, non-active, and out-of-repo-scope memories are excluded.
func SelectMemories(mems []*domain.Memory, inc IncludeFilter, repo string, now time.Time) []*domain.Memory {
	normRepo := ""
	if repo != "" {
		normRepo = domain.NormalizeGitRemote(repo)
	}
	var out []*domain.Memory
	for _, m := range mems {
		if m == nil || m.Status != domain.StatusActive {
			continue
		}
		if len(m.SupersededBy) > 0 {
			continue
		}
		if m.ExpiresAt != nil && !m.ExpiresAt.After(now) {
			continue
		}
		if !repoScopeMatches(m.Scope.Repos, normRepo) {
			continue
		}
		if !inc.Match(m) {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		pi := out[i].Mode == domain.ModePinned
		pj := out[j].Mode == domain.ModePinned
		if pi != pj {
			return pi
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func repoScopeMatches(scopeRepos []string, normRepo string) bool {
	if len(scopeRepos) == 0 {
		return true
	}
	if normRepo == "" {
		return false
	}
	for _, r := range scopeRepos {
		if strings.EqualFold(domain.NormalizeGitRemote(r), normRepo) {
			return true
		}
	}
	return false
}

// WriteMemoriesMarkdown writes mems grouped by kind in the Quipu Markdown
// layout (reused by internal/importexport/markdown.go and `quipu sync rules`).
// Each entry carries a trailing `<!-- quipu:id=... mode=... trust=... -->`
// comment so future imports can correlate entries back to their Quipu IDs.
func WriteMemoriesMarkdown(w io.Writer, mems []*domain.Memory) error {
	bw := bufio.NewWriter(w)
	byKind := map[domain.MemoryKind][]*domain.Memory{}
	for _, m := range mems {
		k := m.Kind
		if _, ok := KindTitles[k]; !ok {
			k = domain.KindNote
		}
		byKind[k] = append(byKind[k], m)
	}
	for _, k := range KindOrder {
		list := byKind[k]
		if len(list) == 0 {
			continue
		}
		fmt.Fprintf(bw, "\n## %s\n\n", KindTitles[k])
		for _, m := range list {
			lines := strings.Split(strings.ReplaceAll(m.Content, "\r\n", "\n"), "\n")
			for i, l := range lines {
				l = strings.TrimRight(l, " \t")
				switch {
				case i == 0:
					bw.WriteString("- " + l)
				case l == "":
					bw.WriteString("\n")
					continue
				default:
					bw.WriteString("  " + l)
				}
				if i < len(lines)-1 {
					bw.WriteString("\n")
				}
			}
			fmt.Fprintf(bw, " <!-- quipu:id=%s mode=%s trust=%s", m.ID, m.Mode, m.Trust)
			if m.Status != domain.StatusActive {
				fmt.Fprintf(bw, " status=%s", m.Status)
			}
			bw.WriteString(" -->\n")
		}
	}
	return bw.Flush()
}

// reEmbeddedMarker matches quipu:begin / quipu:end markers inside memory
// content so rendering can neutralize them without affecting normal text.
var reEmbeddedMarker = regexp.MustCompile(`(?i)<!--(\s*quipu:(?:begin|end)\b)`)

func sanitizeForBlock(m *domain.Memory) *domain.Memory {
	if !reEmbeddedMarker.MatchString(m.Content) {
		return m
	}
	cp := *m
	cp.Content = reEmbeddedMarker.ReplaceAllString(m.Content, "&lt;!--$1")
	return &cp
}

// RenderBlock renders the complete managed block (from BeginMarker through
// EndMarker, without a trailing newline). The output is deterministic and
// contains no timestamps.
func RenderBlock(projectID string, mems []*domain.Memory) (string, error) {
	begin := BeginMarker(projectID)
	if len(mems) == 0 {
		return begin + "\n" + EndMarker, nil
	}
	safe := make([]*domain.Memory, len(mems))
	for i, m := range mems {
		safe[i] = sanitizeForBlock(m)
	}
	var body bytes.Buffer
	if err := WriteMemoriesMarkdown(&body, safe); err != nil {
		return "", err
	}
	return begin + "\n" + body.String() + "\n" + EndMarker, nil
}

// SecretHit reports detected secret types for one memory (or the rendered
// block when MemoryID is empty). Raw secret values are never included.
type SecretHit struct {
	MemoryID string   `json:"memory_id,omitempty"`
	Types    []string `json:"types"`
}

// CheckSecrets scans each memory's content and the rendered managed block with
// internal/secrets. Any hit must refuse writing to repository files.
func CheckSecrets(mems []*domain.Memory, rendered string) []SecretHit {
	var hits []SecretHit
	for _, m := range mems {
		if fs := secrets.Scan(m.Content); len(fs) > 0 {
			hits = append(hits, SecretHit{MemoryID: m.ID, Types: secrets.Types(fs)})
		}
	}
	if len(hits) == 0 {
		if fs := secrets.Scan(rendered); len(fs) > 0 {
			hits = append(hits, SecretHit{Types: secrets.Types(fs)})
		}
	}
	return hits
}
