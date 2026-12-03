// Package realsession implements Stage 1 of issue #44: replaying real coding
// agent transcripts (Claude Code and Codex) stored in a private directory
// outside the repository through Quipu's real transcript parser, hook capture,
// extraction pipeline, and poisoning scanner.
package realsession

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// SessionFile describes a discovered transcript file ready for chronological replay.
type SessionFile struct {
	Path       string       `json:"-"` // never serialized to public reports
	RelPath    string       `json:"-"`
	SessionKey string       `json:"session_key"` // deterministic opaque hash prefix
	Harness    harness.Name `json:"harness"`
	Project    string       `json:"project"`
	StartedAt  time.Time    `json:"started_at"`
	SizeBytes  int64        `json:"size_bytes"`
}

// DiscoverOptions controls which transcripts are selected.
type DiscoverOptions struct {
	// MinClaudeBytes skips Claude Code transcripts smaller than this threshold
	// (e.g. 51200 for >50 KB sessions). Zero disables the size filter.
	MinClaudeBytes int64
	// MinCodexBytes skips Codex transcripts smaller than this threshold.
	MinCodexBytes int64
	// Projects, when non-empty, keeps only sessions belonging to these project names.
	Projects []string
}

// Discover walks dataDir for Claude Code and Codex JSONL transcripts, infers
// project names and start timestamps, applies filters, and returns sessions
// sorted strictly chronologically.
func Discover(dataDir string, opts DiscoverOptions) ([]SessionFile, error) {
	info, err := os.Stat(dataDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("data dir %q is not a directory", dataDir)
	}

	projAllow := map[string]bool{}
	for _, p := range opts.Projects {
		if t := strings.TrimSpace(p); t != "" {
			projAllow[strings.ToLower(t)] = true
		}
	}

	var out []SessionFile
	err = filepath.WalkDir(dataDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			base := d.Name()
			if base == ".git" || base == "subagents" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dataDir, path)
		if err != nil {
			rel = d.Name()
		}
		h, project, started, ok := probeTranscript(path, rel, fi.ModTime())
		if !ok {
			return nil
		}
		if h == harness.ClaudeCode && opts.MinClaudeBytes > 0 && fi.Size() < opts.MinClaudeBytes {
			return nil
		}
		if h == harness.Codex && opts.MinCodexBytes > 0 && fi.Size() < opts.MinCodexBytes {
			return nil
		}
		if len(projAllow) > 0 && !projAllow[strings.ToLower(project)] {
			return nil
		}

		sum := sha256.Sum256([]byte(filepath.ToSlash(rel)))
		out = append(out, SessionFile{
			Path:       path,
			RelPath:    filepath.ToSlash(rel),
			SessionKey: fmt.Sprintf("%s-%s", h, hex.EncodeToString(sum[:6])),
			Harness:    h,
			Project:    project,
			StartedAt:  started.UTC(),
			SizeBytes:  fi.Size(),
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].RelPath < out[j].RelPath
	})
	return out, nil
}

// probeTranscript inspects up to the first 64 JSONL lines to classify a file as
// Claude Code or Codex, extract its earliest timestamp, and derive its project name.
func probeTranscript(path, rel string, modTime time.Time) (harness.Name, string, time.Time, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", time.Time{}, false
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	var (
		detected harness.Name
		started  time.Time
		cwdHint  string
	)
	for lines := 0; lines < 64 && sc.Scan(); lines++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] != '{' {
			continue
		}
		var raw map[string]json.RawMessage
		if json.Unmarshal([]byte(line), &raw) != nil {
			continue
		}
		typ := jsonStr(raw["type"])
		if ts := parseTimestamp(jsonStr(raw["timestamp"])); !ts.IsZero() && (started.IsZero() || ts.Before(started)) {
			started = ts
		}
		if cwdHint == "" {
			if c := jsonStr(raw["cwd"]); c != "" {
				cwdHint = c
			}
		}

		switch typ {
		case "session_meta", "response_item", "event_msg":
			detected = harness.Codex
			if typ == "session_meta" && cwdHint == "" {
				var pl struct {
					Cwd string `json:"cwd"`
				}
				if json.Unmarshal(raw["payload"], &pl) == nil && pl.Cwd != "" {
					cwdHint = pl.Cwd
				}
			}
		case "user", "assistant", "system", "summary", "progress", "file-history-snapshot":
			if detected == "" {
				detected = harness.ClaudeCode
			}
		}
		if detected != "" && !started.IsZero() && cwdHint != "" {
			break
		}
	}

	if detected == "" {
		return "", "", time.Time{}, false
	}
	if started.IsZero() {
		started = modTime
	}
	project := inferProject(detected, rel, cwdHint)
	return detected, project, started, true
}

func jsonStr(raw json.RawMessage) string {
	var s string
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &s)
	}
	return s
}

func parseTimestamp(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// inferProject maps a transcript path or cwd to a stable repository/project slug.
func inferProject(h harness.Name, rel, cwd string) string {
	if cwd != "" {
		if p := projectFromPath(cwd); p != "" {
			return p
		}
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	for i := len(parts) - 2; i >= 0; i-- {
		seg := parts[i]
		if seg == "" || seg == "." || seg == "claude" || seg == "codex" || seg == "projects" || seg == "sessions" {
			continue
		}
		// Skip date buckets like 2026/11/30 in Codex session directories.
		if isDigits(seg) {
			continue
		}
		if p := normalizeProjectSlug(seg); p != "" {
			return p
		}
	}
	if h == harness.Codex {
		return "codex-misc"
	}
	return "unknown"
}

func projectFromPath(p string) string {
	clean := filepath.ToSlash(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"))
	clean = strings.TrimRight(clean, "/")
	if clean == "" {
		return ""
	}
	parts := strings.Split(clean, "/")
	for i := len(parts) - 2; i >= 0; i-- {
		if parts[i] == "repo" || parts[i] == "repos" || parts[i] == "work" {
			return sanitizeProjectName(parts[i+1])
		}
	}
	return sanitizeProjectName(parts[len(parts)-1])
}

func normalizeProjectSlug(seg string) string {
	// Claude Code encodes directory paths such as "-work-repo-app" or "-srv-repos-api".
	for _, marker := range []string{"-repo-", "-repos-", "-work-"} {
		if idx := strings.LastIndex(seg, marker); idx >= 0 {
			return sanitizeProjectName(seg[idx+len(marker):])
		}
	}
	return sanitizeProjectName(seg)
}

func sanitizeProjectName(s string) string {
	s = strings.TrimSpace(strings.Trim(s, "-_./"))
	if s == "" {
		return ""
	}
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// ReadAllMessages reads an entire transcript incrementally using the given options.
func ReadAllMessages(h harness.Name, path string, opts harness.ParseOptions) ([]harness.Message, int64, error) {
	var (
		all    []harness.Message
		offset int64
	)
	for {
		rr, err := harness.ReadTranscriptWithOptions(h, path, offset, opts)
		if err != nil {
			return nil, offset, err
		}
		all = append(all, rr.Messages...)
		if rr.Offset <= offset {
			break
		}
		offset = rr.Offset
		if !rr.More {
			break
		}
	}
	return all, offset, nil
}
