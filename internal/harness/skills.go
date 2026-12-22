package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

const (
	// MaxSkillArgsChars bounds skill invocation arguments retained from
	// transcripts. Apply it after secret redaction, never before.
	MaxSkillArgsChars = 2000
	// MaxSkillEvents bounds the skill events accepted from one hook call.
	MaxSkillEvents = 500
	// maxSkillFileBytes caps the local skill/command file read when hashing.
	maxSkillFileBytes = 1 << 20
	// maxSkillNameLen bounds normalized skill names.
	maxSkillNameLen = 128
)

var (
	reCommandName = regexp.MustCompile(`(?s)<command-name>(.*?)</command-name>`)
	reCommandArgs = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
)

// NormalizeSkillName trims whitespace and a single leading slash from a skill
// or slash-command name.
func NormalizeSkillName(name string) string {
	s := strings.TrimSpace(name)
	return strings.TrimPrefix(s, "/")
}

// ValidateSkillName reports whether name is a safe skill identifier that cannot
// escape a skills or commands directory during local file lookup. It accepts
// names like "review", "my-skill", "frontend/deploy" and "plugin:skill".
func ValidateSkillName(name string) bool {
	if name == "" || len(name) > maxSkillNameLen {
		return false
	}
	if strings.Contains(name, "..") {
		return false
	}
	if name[0] == '/' || name[0] == ':' || name[0] == '.' {
		return false
	}
	last := name[len(name)-1]
	if last == '/' || last == ':' || last == '.' {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '-' || c == '_' || c == '.' || c == '/' || c == ':'
		if !ok {
			return false
		}
	}
	for _, seg := range strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == ':' }) {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	// FieldsFunc drops empty segments, so reject adjacent separators explicitly.
	if strings.Contains(name, "//") || strings.Contains(name, "::") ||
		strings.Contains(name, "/:") || strings.Contains(name, ":/") {
		return false
	}
	return true
}

// IsSHA256Hex reports whether s is a lowercase 64-character hex SHA-256 digest.
func IsSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func parseCommandEchoSkill(s, at string) (SkillEvent, bool) {
	// Command output (<local-command-stdout>) may quote the tags; only the
	// invocation record itself starts with them.
	if t := strings.TrimSpace(s); !strings.HasPrefix(t, "<command-name>") && !strings.HasPrefix(t, "<command-message>") {
		return SkillEvent{}, false
	}
	m := reCommandName.FindStringSubmatch(s)
	if len(m) < 2 {
		return SkillEvent{}, false
	}
	name := NormalizeSkillName(m[1])
	if !ValidateSkillName(name) {
		return SkillEvent{}, false
	}
	var args string
	if am := reCommandArgs.FindStringSubmatch(s); len(am) >= 2 {
		args = strings.TrimSpace(am[1])
	}
	return SkillEvent{Name: name, Trigger: "user", Args: args, At: at}, true
}

func parseAgentSkillCall(toolName string, input json.RawMessage, at string) (SkillEvent, bool) {
	if toolName != "Skill" {
		return SkillEvent{}, false
	}
	var in struct {
		Skill string `json:"skill"`
		Args  string `json:"args"`
	}
	if json.Unmarshal(input, &in) != nil {
		return SkillEvent{}, false
	}
	name := NormalizeSkillName(in.Skill)
	if !ValidateSkillName(name) {
		return SkillEvent{}, false
	}
	return SkillEvent{Name: name, Trigger: "agent", Args: strings.TrimSpace(in.Args), At: at}, true
}

// LookupSkillFile searches local skill and command directories for name and
// returns its SHA-256 hex digest when found. It currently supports Claude Code
// (.claude/skills/<name>/SKILL.md and .claude/commands/<name>.md under the
// project root, cwd, and user home). If a matching file exceeds
// maxSkillFileBytes, found is true and hash is empty. Invalid names return
// (false, "") without touching the filesystem.
//
// Codex CLI does not emit a dedicated Skill tool call or structured user
// invocation marker in rollout JSONL transcripts (host_skills.instructions only
// lists available metadata, and SKILL.md is read via ordinary shell/exec calls),
// so Codex skill lookup is not performed here.
func LookupSkillFile(h Name, repoRoot, cwd, homeDir, name string) (hash string, found bool) {
	if h != ClaudeCode {
		return "", false
	}
	name = NormalizeSkillName(name)
	if !ValidateSkillName(name) {
		return "", false
	}
	cmdRel := filepath.FromSlash(strings.ReplaceAll(name, ":", "/")) + ".md"
	skillRel := filepath.Join(filepath.FromSlash(name), "SKILL.md")

	var roots []string
	seen := map[string]bool{}
	for _, d := range []string{repoRoot, cwd, homeDir} {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		abs, err := filepath.Abs(d)
		if err != nil {
			continue
		}
		if seen[abs] {
			continue
		}
		seen[abs] = true
		roots = append(roots, abs)
	}

	for _, root := range roots {
		candidates := []struct {
			base string
			rel  string
		}{
			{filepath.Join(root, ".claude", "skills"), skillRel},
			{filepath.Join(root, ".claude", "commands"), cmdRel},
		}
		for _, c := range candidates {
			p, ok := safeJoin(c.base, c.rel)
			if !ok {
				continue
			}
			st, err := os.Stat(p)
			if err != nil || !st.Mode().IsRegular() { // opening a FIFO would block the hook
				continue
			}
			if st.Size() > maxSkillFileBytes {
				return "", true
			}
			f, err := os.Open(p)
			if err != nil {
				continue
			}
			data, err := io.ReadAll(io.LimitReader(f, maxSkillFileBytes+1))
			_ = f.Close()
			if err != nil {
				continue
			}
			if len(data) > maxSkillFileBytes {
				return "", true
			}
			sum := sha256.Sum256(data)
			return hex.EncodeToString(sum[:]), true
		}
	}
	return "", false
}

// safeJoin joins base and rel and verifies the cleaned path stays strictly
// inside base.
func safeJoin(base, rel string) (string, bool) {
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", false
	}
	target := filepath.Clean(filepath.Join(baseAbs, rel))
	r, err := filepath.Rel(baseAbs, target)
	if err != nil || r == "." || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) || filepath.IsAbs(r) {
		return "", false
	}
	return target, true
}

// maxSkillArgsRedact bounds the text handed to the redactor, whose cost grows
// quadratically with the number of secrets found.
const maxSkillArgsRedact = 64 << 10

// skillArgsEdge is the distance kept between stored text and the point where
// oversized arguments were cut; it exceeds any single-line secret.
const skillArgsEdge = 8 << 10

// CleanSkillArgs removes secrets from skill arguments with redact and then caps
// them at MaxSkillArgsChars. The order matters: a cut before redaction can
// split a secret so that it is no longer recognised.
func CleanSkillArgs(args string, redact func(string) (string, []string)) (string, []string) {
	cut := len(args) > maxSkillArgsRedact
	if cut {
		args = strings.ToValidUTF8(args[:maxSkillArgsRedact], "")
	}
	out, types := redact(args)
	n := utf8.RuneCountInString(out)
	if cut && n < MaxSkillArgsChars+skillArgsEdge {
		// Redaction shrank the text so much that the cut edge, which may hold
		// part of a secret, could be kept.
		return "", types
	}
	if n > MaxSkillArgsChars {
		out = string([]rune(out)[:MaxSkillArgsChars])
	}
	return out, types
}
