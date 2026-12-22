// Package harness describes the coding-agent harnesses Quipu integrates
// with (Claude Code, Codex CLI, Gemini CLI, Antigravity; Cursor is MCP
// only): their hook event names and
// input JSON, the injection output format they understand, and their
// transcript files. It is shared by the server (internal/api/hooks) and the
// hook client (internal/hook), so it must stay free of server dependencies.
//
// See docs/research/harnesses.md for the measured behaviour this is based on.
package harness

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Name identifies a harness.
type Name string

// Supported harnesses.
const (
	ClaudeCode Name = "claude-code"
	Codex      Name = "codex"
	GeminiCLI  Name = "gemini-cli"
	// Antigravity has only SessionStart, PreInvocation, PostInvocation,
	// PreToolUse, PostToolUse and Stop hooks, with camelCase input fields
	// (see NormalizeInput) and injectSteps output. Quipu uses SessionStart
	// (injection) and Stop (reporting); sessions end by the server's idle
	// timeout. Configuration format from the documentation only, not run
	// against a real Antigravity install.
	Antigravity Name = "antigravity"
	// Cursor is integrated through MCP and a rules file only: its
	// sessionStart additional_context is dropped (confirmed bug) and
	// beforeSubmitPrompt cannot inject.
	Cursor Name = "cursor"
)

// All lists the harnesses with hook integrations.
var All = []Name{ClaudeCode, Codex, GeminiCLI, Antigravity}

// Parse validates a harness name (accepting a few aliases).
func Parse(s string) (Name, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "claude-code", "claude", "claudecode":
		return ClaudeCode, nil
	case "codex", "codex-cli":
		return Codex, nil
	case "gemini-cli", "gemini":
		return GeminiCLI, nil
	case "antigravity", "antigravity-cli", "agy":
		return Antigravity, nil
	case "cursor":
		return Cursor, nil
	}
	return "", fmt.Errorf("unknown harness %q: want claude-code, codex, gemini-cli, antigravity or cursor", s)
}

// Kind is Quipu's harness-neutral event (design §11).
type Kind string

// Internal events.
const (
	SessionStart Kind = "session-start" // inject pinned + context-ranked auto memories
	Prompt       Kind = "prompt"        // inject memories relevant to the prompt
	TurnEnd      Kind = "turn-end"      // report the new transcript fragment
	PreCompact   Kind = "pre-compact"   // report and extract before context is lost
	SessionEnd   Kind = "session-end"   // report, close the session and extract
)

// Injects reports whether the event can carry injected context.
func (k Kind) Injects() bool { return k == SessionStart || k == Prompt }

// Reports reports whether the event uploads transcript fragments.
func (k Kind) Reports() bool { return k == TurnEnd || k == PreCompact || k == SessionEnd }

// KindOf maps a harness hook_event_name (or an internal event name) to an
// internal event. ok is false for events Quipu does not handle.
//
// Gemini CLI's PreCompress fires after every headless turn whether or not
// it compresses, so it is treated as a turn end (extraction is still
// triggered by volume), not as a compaction.
func KindOf(h Name, event string) (Kind, bool) {
	switch Kind(event) {
	case SessionStart, Prompt, TurnEnd, PreCompact, SessionEnd:
		return Kind(event), true
	}
	switch h {
	case Cursor:
		return "", false // MCP only, no hooks
	case Antigravity:
		// No prompt, pre-compact or session-end events. PreInvocation fires
		// before every model call, not once per prompt, so it is not used.
		switch event {
		case "SessionStart":
			return SessionStart, true
		case "Stop":
			return TurnEnd, true
		}
	case GeminiCLI:
		switch event {
		case "SessionStart":
			return SessionStart, true
		case "BeforeAgent":
			return Prompt, true
		case "AfterAgent", "PreCompress":
			return TurnEnd, true
		case "SessionEnd":
			return SessionEnd, true
		}
	default: // Claude Code and Codex share event names
		switch event {
		case "SessionStart":
			return SessionStart, true
		case "UserPromptSubmit":
			return Prompt, true
		case "Stop":
			return TurnEnd, true
		case "PreCompact":
			return PreCompact, true
		case "SessionEnd":
			return SessionEnd, true
		}
	}
	return "", false
}

// HookEventName returns the harness's own name for an internal event, as
// used in the hookSpecificOutput.hookEventName field and in hook configs.
func HookEventName(h Name, k Kind) string {
	switch h {
	case Cursor:
		return ""
	case Antigravity:
		switch k {
		case SessionStart:
			return "SessionStart"
		case TurnEnd:
			return "Stop"
		}
		return ""
	}
	if h == GeminiCLI {
		switch k {
		case SessionStart:
			return "SessionStart"
		case Prompt:
			return "BeforeAgent"
		case TurnEnd:
			return "AfterAgent"
		case PreCompact:
			return "PreCompress"
		case SessionEnd:
			return "SessionEnd"
		}
		return ""
	}
	switch k {
	case SessionStart:
		return "SessionStart"
	case Prompt:
		return "UserPromptSubmit"
	case TurnEnd:
		return "Stop"
	case PreCompact:
		return "PreCompact"
	case SessionEnd:
		return "SessionEnd"
	}
	return ""
}

// Events lists the hook events Quipu installs for a harness.
func Events(h Name) []Kind {
	switch h {
	case Antigravity:
		return []Kind{SessionStart, TurnEnd}
	case Cursor:
		return nil
	}
	if h == GeminiCLI {
		// PreCompress maps to TurnEnd; installing both would report twice.
		return []Kind{SessionStart, Prompt, TurnEnd, SessionEnd}
	}
	return []Kind{SessionStart, Prompt, TurnEnd, PreCompact, SessionEnd}
}

// Input is the hook input JSON. The three harnesses share these fields
// (Codex adds turn_id and model, Gemini CLI uses prompt_response for the
// final reply). Unknown fields are ignored.
type Input struct {
	SessionID      string  `json:"session_id"`
	TranscriptPath *string `json:"transcript_path"`
	Cwd            string  `json:"cwd"`
	HookEventName  string  `json:"hook_event_name"`
	// SessionStart: startup | resume | clear | compact.
	Source string `json:"source,omitempty"`
	// UserPromptSubmit / BeforeAgent.
	Prompt string `json:"prompt,omitempty"`
	// Stop (Claude Code, Codex).
	LastAssistantMessage string `json:"last_assistant_message,omitempty"`
	// AfterAgent (Gemini CLI).
	PromptResponse string `json:"prompt_response,omitempty"`
	StopHookActive bool   `json:"stop_hook_active,omitempty"`
	// SessionEnd.
	Reason string `json:"reason,omitempty"`
	// PreCompact.
	Trigger string `json:"trigger,omitempty"`
	// Codex.
	TurnID string `json:"turn_id,omitempty"`
	Model  string `json:"model,omitempty"`

	// Quipu is added by `quipu hook`: local context the server cannot see.
	Quipu *ClientInfo `json:"quipu,omitempty"`
}

// Transcript returns the transcript path ("" when null or absent).
func (in *Input) Transcript() string {
	if in.TranscriptPath == nil {
		return ""
	}
	return *in.TranscriptPath
}

// FinalReply returns the last assistant message of a turn-end event.
func (in *Input) FinalReply() string {
	if in.LastAssistantMessage != "" {
		return in.LastAssistantMessage
	}
	return in.PromptResponse
}

// ClientInfo is what the local hook client adds to the event.
type ClientInfo struct {
	// Client identifies the sender ("quipu-hook/<version>").
	Client string `json:"client,omitempty"`
	// Repo is the git remote (origin) of the working directory.
	Repo string `json:"repo,omitempty"`
	// Branch is the current git branch.
	Branch string `json:"branch,omitempty"`
	// Commit is the current git HEAD commit SHA.
	Commit string `json:"commit,omitempty"`
	// Root is the repository root directory.
	Root string `json:"root,omitempty"`
	// Messages are new transcript messages since OffsetFrom, already
	// redacted locally.
	Messages []Message `json:"messages,omitempty"`
	// OffsetFrom and OffsetTo are byte offsets into the transcript file
	// covered by Messages.
	OffsetFrom int64 `json:"offset_from,omitempty"`
	OffsetTo   int64 `json:"offset_to,omitempty"`
	// Transcript is true when Messages came from the transcript file (so
	// the server must not also record the prompt / final reply fields).
	Transcript bool `json:"transcript,omitempty"`
	// Redactions are the secret types the client removed.
	Redactions []string `json:"redactions,omitempty"`
	// RuleMemoryIDs are memory IDs already present in managed blocks of
	// repository rule files (CLAUDE.md, AGENTS.md, etc.), so the server
	// excludes them from injection to avoid duplication.
	RuleMemoryIDs []string `json:"rule_memory_ids,omitempty"`
	// TranscriptStats summarizes the incremental transcript read (lines read,
	// messages parsed, skipped lines and their JSON types) so the server can
	// detect silent format drift. Experimental (may change in 1.x).
	TranscriptStats *TranscriptStats `json:"transcript_stats,omitempty"`
	// Skills are skill invocations extracted from the transcript increment
	// since OffsetFrom, with args redacted locally and snapshot_hash populated
	// when the local skill/command file is found. Experimental (may change in 1.x).
	Skills []SkillEvent `json:"skills,omitempty"`
	// ContextSnapshots are redacted rule file snapshots captured at Stop time
	// (unchanged files are omitted), sent in a request of their own after the
	// messages. Experimental (may change in 1.x).
	ContextSnapshots []ContextSnapshot `json:"context_snapshots,omitempty"`
}

// SkillEvent is a skill or slash-command invocation parsed from a transcript.
// Experimental (may change in 1.x).
type SkillEvent struct {
	Name         string `json:"name"`
	Trigger      string `json:"trigger"` // user | agent
	Args         string `json:"args,omitempty"`
	SnapshotHash string `json:"snapshot_hash,omitempty"`
	At           string `json:"at,omitempty"`
}

// TranscriptStats summarizes one incremental transcript read by the hook
// client. Experimental (may change in 1.x).
type TranscriptStats struct {
	// LinesRead is the number of non-empty complete JSONL lines scanned.
	LinesRead int `json:"lines_read"`
	// MessagesParsed is the number of messages extracted from those lines.
	MessagesParsed int `json:"messages_parsed"`
	// LinesSkipped is the number of scanned lines that produced zero messages.
	LinesSkipped int `json:"lines_skipped"`
	// SkippedTypes maps skipped line types to their counts (bounded in size).
	SkippedTypes map[string]int `json:"skipped_types,omitempty"`
}

// Message is one transcript message.
type Message struct {
	Role    string `json:"role"` // user | assistant | tool
	Content string `json:"content"`
	// At is the message time as given by the transcript (optional).
	At string `json:"at,omitempty"`
	// ToolKind distinguishes tool invocations ("call") from tool results
	// ("result") when known. Experimental (may change in 1.x).
	ToolKind string `json:"tool_kind,omitempty"`
	// ToolError reports whether a tool result failed (true), succeeded
	// (false), or is unknown (nil). Experimental (may change in 1.x).
	ToolError *bool `json:"tool_error,omitempty"`
}

// antigravityFields maps Antigravity's camelCase hook input fields to the
// snake_case fields the other harnesses use.
var antigravityFields = [][2]string{
	{"conversationId", "session_id"},
	{"transcriptPath", "transcript_path"},
	{"modelName", "model"},
	{"lastUserInput", "prompt"},
	{"hookEventName", "hook_event_name"},
	{"terminationReason", "reason"},
}

// NormalizeInput rewrites a harness's hook input fields in place to the
// shared snake_case shape of Input. Only Antigravity needs it: it sends
// conversationId, transcriptPath, workspacePaths (the first one is used as
// cwd), modelName and lastUserInput. Fields already present are kept.
func NormalizeInput(h Name, fields map[string]json.RawMessage) {
	if h != Antigravity || fields == nil {
		return
	}
	for _, m := range antigravityFields {
		if v, ok := fields[m[0]]; ok {
			if _, dup := fields[m[1]]; !dup {
				fields[m[1]] = v
			}
		}
	}
	if _, ok := fields["cwd"]; !ok {
		var paths []string
		if json.Unmarshal(fields["workspacePaths"], &paths) == nil && len(paths) > 0 {
			fields["cwd"], _ = json.Marshal(paths[0])
		}
	}
}

// ParseInput decodes a hook input.
func ParseInput(b []byte) (*Input, error) {
	var in Input
	if err := json.Unmarshal(b, &in); err != nil {
		return nil, fmt.Errorf("hook input is not valid JSON: %w", err)
	}
	return &in, nil
}

// InjectOutput is the JSON a harness accepts to add context from a
// SessionStart or prompt hook. Claude Code, Codex and Gemini CLI read
// hookSpecificOutput.additionalContext (measured, docs/research/harnesses.md
// §1.2); event is the harness's hook_event_name. Antigravity reads
// {"injectSteps": [{"systemMessage": {"systemMessage": ...}}]} (documented).
func InjectOutput(h Name, event, text string) []byte {
	if h == Antigravity {
		b, _ := json.Marshal(map[string]any{
			"injectSteps": []any{map[string]any{"systemMessage": map[string]any{"systemMessage": text}}},
		})
		return b
	}
	out := map[string]any{
		"hookSpecificOutput": map[string]any{
			"hookEventName":     event,
			"additionalContext": text,
		},
	}
	b, _ := json.Marshal(out)
	return b
}

// ---- injected-context hygiene ----

var (
	ownBlock      = regexp.MustCompile(`(?is)<quipu-memories\b.*?</quipu-memories\s*>`)
	escapedBlock  = regexp.MustCompile(`(?is)&lt;quipu-memories\b.*?&lt;/quipu-memories\s*&gt;`)
	systemReminds = regexp.MustCompile(`(?s)<system-reminder>.*?</system-reminder>`)
)

// StripInjected removes Quipu's own injected blocks and harness system
// reminders from transcript text, so injected memories are never fed back
// into extraction.
func StripInjected(s string) string {
	s = ownBlock.ReplaceAllString(s, "")
	s = escapedBlock.ReplaceAllString(s, "")
	s = systemReminds.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}
