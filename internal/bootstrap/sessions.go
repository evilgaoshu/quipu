package bootstrap

import (
	"bufio"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

const (
	// DefaultMaxSessions is used when --from-sessions is enabled without --sessions.
	DefaultMaxSessions = 5
	// MaxAllowedSessions bounds how many local transcripts one bootstrap run inspects.
	MaxAllowedSessions = 50
	maxCodexScanFiles  = 2000
	maxMetaScanLines   = 10
)

// SessionDiscoverOptions configure discovery of recent local session transcripts.
type SessionDiscoverOptions struct {
	MaxSessions int
	ClaudeDir   string
	CodexHome   string
	Getenv      func(string) string
}

// DiscoveredSession represents a local harness transcript matched to the current
// repository, already parsed and secret-redacted locally.
type DiscoveredSession struct {
	Harness     harness.Name             `json:"harness"`
	ExternalID  string                   `json:"external_id"`
	Path        string                   `json:"path"`
	DisplayPath string                   `json:"display_path"`
	ModTime     time.Time                `json:"mod_time"`
	Cwd         string                   `json:"cwd,omitempty"`
	Messages    []harness.Message        `json:"-"`
	OffsetTo    int64                    `json:"offset_to"`
	MsgCount    int                      `json:"message_count"`
	Redactions  []string                 `json:"redactions,omitempty"`
	Stats       *harness.TranscriptStats `json:"-"`
}

type sessionCandidate struct {
	harness     harness.Name
	externalID  string
	path        string
	displayPath string
	modTime     time.Time
	cwd         string
}

// DiscoverSessions finds up to opts.MaxSessions recent local Claude Code and
// Codex transcripts belonging to rc, parses them with internal/harness, and
// redacts all secrets locally with internal/secrets.
func DiscoverSessions(rc RepoContext, opts SessionDiscoverOptions) ([]DiscoveredSession, error) {
	if opts.MaxSessions <= 0 {
		return nil, nil
	}
	limit := opts.MaxSessions
	if limit > MaxAllowedSessions {
		limit = MaxAllowedSessions
	}
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}

	var cands []sessionCandidate
	cands = append(cands, discoverClaudeSessions(rc, opts.ClaudeDir, getenv)...)
	cands = append(cands, discoverCodexSessions(rc, opts.CodexHome, getenv)...)

	if len(cands) == 0 {
		return nil, nil
	}

	// Most recent first; tie-break by path for deterministic ordering.
	sort.Slice(cands, func(i, j int) bool {
		if !cands[i].modTime.Equal(cands[j].modTime) {
			return cands[i].modTime.After(cands[j].modTime)
		}
		return cands[i].path < cands[j].path
	})

	var out []DiscoveredSession
	for _, sc := range cands {
		if len(out) >= limit {
			break
		}
		rr, err := harness.ReadTranscript(sc.harness, sc.path, 0)
		if err != nil {
			continue
		}
		redSeen := map[string]bool{}
		msgs := make([]harness.Message, 0, len(rr.Messages))
		for _, m := range rr.Messages {
			clean := harness.StripInjected(m.Content)
			if clean == "" {
				continue
			}
			redacted, types := secrets.Redact(clean)
			for _, t := range types {
				redSeen[t] = true
			}
			m.Content = redacted
			msgs = append(msgs, m)
		}
		if len(msgs) == 0 {
			continue
		}
		var redList []string
		for t := range redSeen {
			redList = append(redList, t)
		}
		sort.Strings(redList)

		var stats *harness.TranscriptStats
		if rr.Stats.LinesRead > 0 {
			st := rr.Stats
			stats = &st
		}
		out = append(out, DiscoveredSession{
			Harness:     sc.harness,
			ExternalID:  sc.externalID,
			Path:        sc.path,
			DisplayPath: sc.displayPath,
			ModTime:     sc.modTime,
			Cwd:         sc.cwd,
			Messages:    msgs,
			OffsetTo:    rr.Offset,
			MsgCount:    len(msgs),
			Redactions:  redList,
			Stats:       stats,
		})
	}
	return out, nil
}

func discoverClaudeSessions(rc RepoContext, explicitClaudeDir string, getenv func(string) string) []sessionCandidate {
	cdir := resolveClaudeDir(explicitClaudeDir, getenv)
	if cdir == "" {
		return nil
	}
	seenPaths := map[string]bool{}
	var out []sessionCandidate
	for _, target := range uniqueDirs(rc.BaseDir, rc.Dir) {
		for _, slug := range EncodeClaudeProjectPaths(target) {
			projDir := filepath.Join(cdir, "projects", slug)
			entries, err := os.ReadDir(projDir)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.IsDir() || strings.HasPrefix(e.Name(), ".") || !strings.HasSuffix(e.Name(), ".jsonl") {
					continue
				}
				full := filepath.Join(projDir, e.Name())
				clean := filepath.Clean(full)
				if seenPaths[clean] {
					continue
				}
				info, err := e.Info()
				if err != nil || info.Size() == 0 {
					continue
				}
				seenPaths[clean] = true
				extID := strings.TrimSuffix(e.Name(), ".jsonl")
				out = append(out, sessionCandidate{
					harness:     harness.ClaudeCode,
					externalID:  extID,
					path:        full,
					displayPath: "claude-session/" + e.Name(),
					modTime:     info.ModTime().UTC(),
					cwd:         rc.BaseDir,
				})
			}
		}
	}
	return out
}

func resolveCodexHome(explicit string, getenv func(string) string) string {
	if v := strings.TrimSpace(explicit); v != "" {
		return v
	}
	if v := strings.TrimSpace(getenv(EnvCodexHome)); v != "" {
		return v
	}
	if home := strings.TrimSpace(getenv("HOME")); home != "" {
		return filepath.Join(home, ".codex")
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Join(home, ".codex")
	}
	return ""
}

func discoverCodexSessions(rc RepoContext, explicitCodexHome string, getenv func(string) string) []sessionCandidate {
	chome := resolveCodexHome(explicitCodexHome, getenv)
	if chome == "" {
		return nil
	}
	sessRoot := filepath.Join(chome, "sessions")
	if st, err := os.Stat(sessRoot); err != nil || !st.IsDir() {
		return nil
	}

	targetDirs := uniqueDirs(rc.BaseDir, rc.Dir)
	var out []sessionCandidate
	scanned := 0

	_ = filepath.WalkDir(sessRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		scanned++
		if scanned > maxCodexScanFiles {
			return fs.SkipAll
		}
		info, ierr := d.Info()
		if ierr != nil || info.Size() == 0 {
			return nil
		}
		metaID, metaCwd := readCodexSessionMeta(p)
		if !pathMatchesAnyTarget(metaCwd, targetDirs) {
			return nil
		}
		if metaID == "" {
			metaID = strings.TrimSuffix(d.Name(), ".jsonl")
		}
		rel := d.Name()
		if r, rerr := filepath.Rel(sessRoot, p); rerr == nil && !strings.HasPrefix(r, "..") {
			rel = filepath.ToSlash(r)
		}
		out = append(out, sessionCandidate{
			harness:     harness.Codex,
			externalID:  metaID,
			path:        p,
			displayPath: "codex-session/" + rel,
			modTime:     info.ModTime().UTC(),
			cwd:         metaCwd,
		})
		return nil
	})
	return out
}

func readCodexSessionMeta(path string) (sessionID, cwd string) {
	f, err := os.Open(path)
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 16<<10), 256<<10)
	for i := 0; i < maxMetaScanLines && sc.Scan(); i++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] != '{' {
			continue
		}
		var raw struct {
			Type    string `json:"type"`
			ID      string `json:"id"`
			Cwd     string `json:"cwd"`
			Payload struct {
				ID  string `json:"id"`
				Cwd string `json:"cwd"`
			} `json:"payload"`
		}
		if json.Unmarshal([]byte(line), &raw) != nil {
			continue
		}
		if raw.Payload.Cwd != "" {
			cwd = raw.Payload.Cwd
		} else if raw.Cwd != "" {
			cwd = raw.Cwd
		}
		if raw.Payload.ID != "" {
			sessionID = raw.Payload.ID
		} else if raw.ID != "" {
			sessionID = raw.ID
		}
		if cwd != "" {
			return sessionID, cwd
		}
	}
	return sessionID, cwd
}

func pathMatchesAnyTarget(candidate string, targets []string) bool {
	candidate = strings.TrimSpace(candidate)
	if candidate == "" {
		return false
	}
	cleanCand := filepath.Clean(candidate)
	if eval, err := filepath.EvalSymlinks(cleanCand); err == nil {
		cleanCand = eval
	}
	for _, t := range targets {
		if cleanCand == t || strings.HasPrefix(cleanCand, t+string(filepath.Separator)) {
			return true
		}
	}
	return false
}
