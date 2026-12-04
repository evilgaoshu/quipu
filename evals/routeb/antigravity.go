package routeb

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/harness"
)

// SessionFile describes one real Antigravity transcript file to replay.
type SessionFile struct {
	Path       string    `json:"path"`
	SessionKey string    `json:"session_key"`
	Project    string    `json:"project"`
	Source     string    `json:"source"` // antigravity-cli | antigravity
	IsSubagent bool      `json:"is_subagent"`
	StartedAt  time.Time `json:"started_at"`
	EndedAt    time.Time `json:"ended_at"`
	DayLocal   string    `json:"day_local"` // YYYY-MM-DD in configured timezone (UTC+8)
	SizeBytes  int64     `json:"size_bytes"`
}

type agyLine struct {
	StepIndex int             `json:"step_index"`
	Source    string          `json:"source"`
	Type      string          `json:"type"`
	Status    string          `json:"status"`
	CreatedAt string          `json:"created_at"`
	Content   string          `json:"content"`
	ToolCalls []agyToolCall   `json:"tool_calls"`
	Raw       json.RawMessage `json:"-"`
}

type agyToolCall struct {
	Name string         `json:"name"`
	Args map[string]any `json:"args"`
}

// DiscoverAntigravity scans dir for Antigravity JSONL transcript files,
// extracts their start/end timestamps, assigns each session to the local
// calendar day (loc, e.g. Asia/Shanghai) on which it ended, and sorts them
// chronologically.
func DiscoverAntigravity(dir, project string, loc *time.Location) ([]SessionFile, error) {
	if loc == nil {
		loc = time.FixedZone("UTC+8", 8*3600)
	}
	if project == "" {
		project = "quipu"
	}
	var out []SessionFile
	err := filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() == 0 {
			return nil
		}
		sf, ok, err := inspectAntigravityFile(path, info.Size(), project, loc)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", path, err)
		}
		if ok {
			out = append(out, sf)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].DayLocal != out[j].DayLocal {
			return out[i].DayLocal < out[j].DayLocal
		}
		if !out[i].EndedAt.Equal(out[j].EndedAt) {
			return out[i].EndedAt.Before(out[j].EndedAt)
		}
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].SessionKey < out[j].SessionKey
	})
	return out, nil
}

func inspectAntigravityFile(path string, size int64, project string, loc *time.Location) (SessionFile, bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return SessionFile{}, false, err
	}
	defer f.Close()

	base := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	source := "antigravity"
	sessionKey := base
	if src, id, ok := strings.Cut(base, "__"); ok && id != "" {
		source = src
		sessionKey = id
	}

	var (
		startedAt time.Time
		endedAt   time.Time
		hasUser   bool
		hasAny    bool
	)
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		line, err := r.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			var al agyLine
			if json.Unmarshal(trimmed, &al) == nil {
				if al.CreatedAt != "" {
					if ts, terr := time.Parse(time.RFC3339Nano, al.CreatedAt); terr == nil {
						if startedAt.IsZero() || ts.Before(startedAt) {
							startedAt = ts
						}
						if endedAt.IsZero() || ts.After(endedAt) {
							endedAt = ts
						}
					}
				}
				switch al.Type {
				case "USER_INPUT":
					hasUser = true
					hasAny = true
				case "PLANNER_RESPONSE", "GENERIC", "SYSTEM_MESSAGE":
					hasAny = true
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return SessionFile{}, false, err
		}
	}
	if !hasAny || startedAt.IsZero() {
		return SessionFile{}, false, nil
	}
	if endedAt.IsZero() {
		endedAt = startedAt
	}
	return SessionFile{
		Path:       path,
		SessionKey: sessionKey,
		Project:    project,
		Source:     source,
		IsSubagent: !hasUser,
		StartedAt:  startedAt.UTC(),
		EndedAt:    endedAt.UTC(),
		DayLocal:   endedAt.In(loc).Format("2006-01-02"),
		SizeBytes:  size,
	}, true, nil
}

// ParseAntigravityTranscript converts an Antigravity transcript.jsonl into
// normalized harness.Message items matching Quipu's transcript truncation rules.
func ParseAntigravityTranscript(path string, opts harness.ParseOptions) ([]harness.Message, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	var (
		lines   []agyLine
		hasUser bool
	)
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		raw, err := r.ReadBytes('\n')
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && trimmed[0] == '{' {
			var al agyLine
			if json.Unmarshal(trimmed, &al) == nil {
				if al.Type == "USER_INPUT" {
					hasUser = true
				}
				lines = append(lines, al)
			}
		}
		if err != nil {
			if err == io.EOF {
				break
			}
			return nil, err
		}
	}

	var out []harness.Message
	usedBriefAsUser := false
	for _, al := range lines {
		switch al.Type {
		case "USER_INPUT":
			text := cleanUserInput(al.Content)
			if text != "" {
				out = appendMessage(out, "user", text, al.CreatedAt, opts)
			}
		case "SYSTEM_MESSAGE":
			// Subagent / swarm worker sessions receive their initial assignment
			// via SYSTEM_MESSAGE with no USER_INPUT. Promote the first meaningful
			// assignment message to role=user so Quipu's unmodified extractor
			// processes the session instead of skipping it for "no user messages".
			if !hasUser && !usedBriefAsUser {
				if brief := cleanSystemBrief(al.Content); brief != "" {
					out = appendMessage(out, "user", brief, al.CreatedAt, opts)
					usedBriefAsUser = true
				}
			}
		case "PLANNER_RESPONSE":
			if text := strings.TrimSpace(al.Content); text != "" {
				out = appendMessage(out, "assistant", text, al.CreatedAt, opts)
			}
			for _, tc := range al.ToolCalls {
				out = appendMessage(out, "tool", formatAgyToolCall(tc), al.CreatedAt, opts)
			}
		case "GENERIC":
			if text := strings.TrimSpace(al.Content); text != "" {
				out = appendMessage(out, "tool", "[tool result] "+text, al.CreatedAt, opts)
			}
		}
	}
	return out, nil
}

func appendMessage(out []harness.Message, role, content, at string, opts harness.ParseOptions) []harness.Message {
	content = strings.TrimSpace(harness.StripInjected(content))
	if content == "" {
		return out
	}
	if role == "tool" {
		switch opts.ToolTruncation {
		case harness.ToolTruncateNone:
		case harness.ToolTruncateHeadOnly:
			content = truncateRunes(content, harness.MaxToolChars)
		default:
			content = truncateHeadTail(content, harness.ToolHeadChars, harness.ToolTailChars)
		}
	} else {
		content = truncateRunes(content, harness.MaxMessageChars)
	}
	return append(out, harness.Message{Role: role, Content: content, At: at})
}

func cleanUserInput(raw string) string {
	s := strings.TrimSpace(raw)
	if start := strings.Index(s, "<USER_REQUEST>"); start >= 0 {
		rest := s[start+len("<USER_REQUEST>"):]
		if end := strings.Index(rest, "</USER_REQUEST>"); end >= 0 {
			return strings.TrimSpace(rest[:end])
		}
		s = strings.TrimSpace(rest)
	}
	for _, tag := range []string{"<ADDITIONAL_METADATA>", "<USER_SETTINGS_CHANGE>"} {
		if idx := strings.Index(s, tag); idx >= 0 {
			s = strings.TrimSpace(s[:idx])
		}
	}
	return s
}

func cleanSystemBrief(raw string) string {
	s := strings.TrimSpace(raw)
	if start := strings.Index(s, "<SYSTEM_MESSAGE>"); start >= 0 {
		rest := s[start+len("<SYSTEM_MESSAGE>"):]
		if end := strings.Index(rest, "</SYSTEM_MESSAGE>"); end >= 0 {
			s = strings.TrimSpace(rest[:end])
		} else {
			s = strings.TrimSpace(rest)
		}
	}
	// Skip pure lifecycle boilerplate like "sender=system" notices if they have no task content.
	if strings.Contains(s, "sender=system") && strings.Contains(s, "Swarm started") && len(s) < 300 {
		return ""
	}
	if idx := strings.Index(s, "content="); idx >= 0 {
		s = strings.TrimSpace(s[idx+len("content="):])
	}
	return s
}

func formatAgyToolCall(tc agyToolCall) string {
	name := strings.TrimSpace(tc.Name)
	if name == "" {
		name = "tool"
	}
	if len(tc.Args) == 0 {
		return "[tool " + name + "]"
	}
	for _, k := range []string{"CommandLine", "Path", "Target", "query", "Prompt", "toolSummary"} {
		if v, ok := tc.Args[k]; ok {
			s := strings.TrimSpace(strings.Trim(fmt.Sprint(v), `"`))
			if s != "" {
				return "[tool " + name + "] " + s
			}
		}
	}
	b, _ := json.Marshal(tc.Args)
	return "[tool " + name + "] " + string(b)
}

func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + " …[truncated]"
}

func truncateHeadTail(s string, head, tail int) string {
	if utf8.RuneCountInString(s) <= head+tail {
		return s
	}
	r := []rune(s)
	omitted := len(r) - head - tail
	return fmt.Sprintf("%s\n…[omitted %d chars]…\n%s", string(r[:head]), omitted, string(r[len(r)-tail:]))
}
