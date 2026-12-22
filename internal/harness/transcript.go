package harness

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Limits applied when reading transcripts. Tool output is the bulk of a
// coding transcript, so it is capped at MaxToolChars using head+tail truncation
// (ToolHeadChars + ToolTailChars) to retain both the command/header context and
// trailing error diagnostics (panic, FAIL, Traceback, etc.).
const (
	MaxMessageChars = 16000
	MaxToolChars    = 600
	ToolHeadChars   = 200
	ToolTailChars   = 400
	MaxReadBytes    = 2 << 20 // raw transcript bytes per read
	MaxBatchChars   = 200000  // message characters per upload
)

// ToolTruncation controls how tool messages longer than MaxToolChars are shortened.
type ToolTruncation int

const (
	// ToolTruncateHeadTail keeps ToolHeadChars from the start and ToolTailChars
	// from the end, noting how many characters were omitted in between.
	ToolTruncateHeadTail ToolTruncation = iota
	// ToolTruncateHeadOnly keeps only the first MaxToolChars runes (legacy behavior).
	ToolTruncateHeadOnly
	// ToolTruncateNone disables tool truncation (used by offline transcript analysis).
	ToolTruncateNone
)

// ParseOptions configures transcript parsing.
type ParseOptions struct {
	ToolTruncation ToolTruncation
}

// ReadResult is the outcome of an incremental transcript read.
type ReadResult struct {
	Messages []Message
	// Skills are skill invocations extracted separately from Messages.
	Skills []SkillEvent
	// Offset is where the next read should start (end of the last complete
	// line consumed).
	Offset int64
	// Reset is true when the file was shorter than the requested offset
	// (rewritten); reading restarted from 0.
	Reset bool
	// More is true when the read stopped at a size limit before the end.
	More bool
	// Stats summarizes how many lines were read, parsed and skipped.
	Stats TranscriptStats
}

const maxSkippedTypes = 32

// ReadTranscript reads the complete JSONL lines of path after offset and
// converts them to messages. Lines that cannot be parsed are skipped: the
// harnesses do not promise a stable transcript format.
func ReadTranscript(h Name, path string, offset int64) (*ReadResult, error) {
	return ReadTranscriptWithOptions(h, path, offset, ParseOptions{})
}

// ReadTranscriptWithOptions behaves like ReadTranscript with custom ParseOptions.
func ReadTranscriptWithOptions(h Name, path string, offset int64, opts ParseOptions) (*ReadResult, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	res := &ReadResult{Offset: offset}
	if offset > st.Size() {
		offset, res.Reset = 0, true
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	r := bufio.NewReaderSize(io.LimitReader(f, MaxReadBytes), 64<<10)
	pos := offset
	chars := 0
	for {
		line, err := r.ReadBytes('\n')
		if len(line) > 0 && line[len(line)-1] == '\n' {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				res.Stats.LinesRead++
				msgs, skills := ParseLineEventsWithOptions(h, trimmed, opts)
				if len(skills) > 0 {
					for _, sk := range skills {
						chars += min(utf8.RuneCountInString(sk.Args), MaxSkillArgsChars)
					}
					res.Skills = append(res.Skills, skills...)
				}
				if len(msgs) > 0 {
					res.Stats.MessagesParsed += len(msgs)
					for _, m := range msgs {
						chars += utf8.RuneCountInString(m.Content)
					}
					res.Messages = append(res.Messages, msgs...)
				} else {
					res.Stats.LinesSkipped++
					recordSkippedType(&res.Stats, skippedLineType(h, trimmed))
				}
			}
			pos += int64(len(line))
			if chars >= MaxBatchChars {
				res.More = pos < st.Size()
				break
			}
		} else if len(line) > 0 && pos+int64(len(line)) >= offset+MaxReadBytes {
			// Cut by the read limit. A single line larger than the limit is
			// skipped; otherwise the next read continues at this line.
			if pos == offset {
				res.Stats.LinesRead++
				res.Stats.LinesSkipped++
				recordSkippedType(&res.Stats, "<oversized_line>")
				pos += int64(len(line))
			}
			res.More = true
			break
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				return nil, err
			}
			if pos-offset >= MaxReadBytes {
				res.More = true
			}
			break
		}
	}
	res.Offset = pos
	return res, nil
}

// ParseLine converts one transcript JSONL line to zero or more messages.
func ParseLine(h Name, line []byte) []Message {
	return ParseLineWithOptions(h, line, ParseOptions{})
}

// ParseLineWithOptions behaves like ParseLine with custom ParseOptions.
func ParseLineWithOptions(h Name, line []byte, opts ParseOptions) []Message {
	msgs, _ := ParseLineEventsWithOptions(h, line, opts)
	return msgs
}

// ParseLineEventsWithOptions parses one transcript JSONL line into messages
// and separate skill invocation events without altering the message stream.
func ParseLineEventsWithOptions(h Name, line []byte, opts ParseOptions) ([]Message, []SkillEvent) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return nil, nil
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(line, &raw) != nil {
		return nil, nil
	}
	var msgs []Message
	var skills []SkillEvent
	switch h {
	case ClaudeCode:
		msgs, skills = parseClaude(raw)
	case Codex:
		msgs = parseCodex(raw)
	default:
		msgs = parseGeneric(raw)
	}
	out := msgs[:0]
	for _, m := range msgs {
		m.Content = StripInjected(m.Content)
		if m.Content == "" {
			continue
		}
		if m.Role == "tool" {
			switch opts.ToolTruncation {
			case ToolTruncateNone:
			case ToolTruncateHeadOnly:
				m.Content = truncate(m.Content, MaxToolChars)
			default:
				m.Content = truncateHeadTail(m.Content, ToolHeadChars, ToolTailChars)
			}
		} else {
			m.Content = truncate(m.Content, MaxMessageChars)
		}
		out = append(out, m)
	}
	skOut := skills[:0]
	for _, sk := range skills {
		// Not truncated here: a cut before redaction can split a secret so that
		// it is no longer recognised. Callers redact, then truncate.
		sk.Args = StripInjected(sk.Args)
		skOut = append(skOut, sk)
	}
	return out, skOut
}

func str(raw map[string]json.RawMessage, key string) string {
	var s string
	if v, ok := raw[key]; ok {
		_ = json.Unmarshal(v, &s)
	}
	return s
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + " …[truncated]"
}

func truncateHeadTail(s string, head, tail int) string {
	if utf8.RuneCountInString(s) <= head+tail {
		return s
	}
	r := []rune(s)
	omitted := len(r) - head - tail
	return fmt.Sprintf("%s\n…[omitted %d chars]…\n%s", string(r[:head]), omitted, string(r[len(r)-tail:]))
}

// TruncateTool applies ToolHeadChars+ToolTailChars head+tail truncation. A
// message a client already shortened is kept: it carries an omission marker and
// can only have grown a little through redaction. Longer text is cut even if it
// contains the marker, which tool output may quote.
func TruncateTool(s string) string {
	if strings.Contains(s, "\n…[omitted ") && utf8.RuneCountInString(s) <= 2*MaxToolChars {
		return s
	}
	return truncateHeadTail(s, ToolHeadChars, ToolTailChars)
}

var (
	reCodexExit = regexp.MustCompile(`^(?:Process exited with code|Exit code:)\s+(-?\d+)\s*$`)
	// reCodexHeader matches the status lines Codex prints above "Output:".
	reCodexHeader = regexp.MustCompile(`^(?:Chunk ID:|Wall time\b|Process (?:exited|running)\b|Exit code:|Original token count:|Total output lines:|Script (?:completed|failed|running)\b)`)
)

func boolPtr(b bool) *bool { return &b }

// parseExitCodeJSON reads the exit code of a Codex exec result object. The
// object must also carry "output": a command may print JSON of its own.
func parseExitCodeJSON(b []byte) *bool {
	var v struct {
		Output   *json.RawMessage `json:"output"`
		ExitCode *int             `json:"exit_code"`
		Metadata struct {
			ExitCode *int `json:"exit_code"`
		} `json:"metadata"`
	}
	if json.Unmarshal(b, &v) != nil || v.Output == nil {
		return nil
	}
	if v.ExitCode != nil {
		return boolPtr(*v.ExitCode != 0)
	}
	if v.Metadata.ExitCode != nil {
		return boolPtr(*v.Metadata.ExitCode != 0)
	}
	return nil
}

// parseCodexStatus reads the outcome from the status lines Codex puts above
// the command's own output, never from the output itself, which may contain
// lines like "Exit code: 0". Success needs a complete header ending in
// "Output:"; anything doubtful stays unknown (nil) so that it is not dropped.
func parseCodexStatus(s string) *bool {
	var exit *bool
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "Output:") {
			return exit
		}
		if !reCodexHeader.MatchString(line) {
			break
		}
		if strings.HasPrefix(line, "Script failed") {
			return boolPtr(true)
		}
		if m := reCodexExit.FindStringSubmatch(line); m != nil && exit == nil {
			if code, err := strconv.Atoi(m[1]); err == nil {
				exit = boolPtr(code != 0)
			}
		}
	}
	if exit != nil && *exit {
		return exit
	}
	return nil
}

func parseCodexOutput(raw json.RawMessage) (string, *bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		// Shell outputs are often JSON {"output": "...", "metadata": {"exit_code": ...}}
		// or {"exit_code": ..., "output": "..."}.
		out := s
		var inner struct {
			Output string `json:"output"`
		}
		if json.Unmarshal([]byte(s), &inner) == nil && inner.Output != "" {
			out = inner.Output
		}
		if isErr := parseExitCodeJSON([]byte(s)); isErr != nil {
			return out, isErr
		}
		return out, parseCodexStatus(s)
	}
	if t := blockText(raw); t != "" {
		// custom_tool_call_output: [{"type":"input_text","text":...}]
		out := strings.TrimSpace(t)
		isErr := parseCodexStatus(out)
		if strings.HasPrefix(out, "Script completed") {
			if i := strings.Index(out, "Output:"); i >= 0 {
				out = strings.TrimSpace(out[i+len("Output:"):])
			}
			// "Script completed" says nothing about the commands it ran; a
			// single exec result object does.
			if isErr == nil {
				isErr = parseExitCodeJSON([]byte(out))
			}
		}
		return out, isErr
	}
	var inner struct {
		Output  string `json:"output"`
		Content string `json:"content"`
	}
	if json.Unmarshal(raw, &inner) == nil {
		return inner.Output + inner.Content, parseExitCodeJSON(raw)
	}
	return "", nil
}

// contentBlock is an Anthropic-style content block.
type contentBlock struct {
	Type    string          `json:"type"`
	Text    string          `json:"text"`
	Name    string          `json:"name"`
	Input   json.RawMessage `json:"input"`
	Content json.RawMessage `json:"content"`
	IsError *bool           `json:"is_error"`
}

// parseClaude reads Claude Code's ~/.claude/projects/<slug>/<session>.jsonl:
// {"type":"user"|"assistant","message":{"role","content":string|[blocks]},
// "isMeta":bool,"timestamp":...}. Attachments (hook output, i.e. our own
// injections), summaries and meta messages are skipped.
func parseClaude(raw map[string]json.RawMessage) ([]Message, []SkillEvent) {
	typ := str(raw, "type")
	if typ != "user" && typ != "assistant" {
		return nil, nil
	}
	var meta bool
	if v, ok := raw["isMeta"]; ok {
		_ = json.Unmarshal(v, &meta)
	}
	if meta {
		return nil, nil
	}
	var msg struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw["message"], &msg) != nil {
		return nil, nil
	}
	at := str(raw, "timestamp")
	var s string
	if json.Unmarshal(msg.Content, &s) == nil {
		if isCommandEcho(s) {
			if typ == "user" {
				if sk, ok := parseCommandEchoSkill(s, at); ok {
					return nil, []SkillEvent{sk}
				}
			}
			return nil, nil
		}
		return []Message{{Role: typ, Content: s, At: at}}, nil
	}
	var blocks []contentBlock
	if json.Unmarshal(msg.Content, &blocks) != nil {
		return nil, nil
	}
	var out []Message
	var skills []SkillEvent
	var text []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if isCommandEcho(b.Text) {
				if typ == "user" {
					if sk, ok := parseCommandEchoSkill(b.Text, at); ok {
						skills = append(skills, sk)
					}
				}
			} else {
				text = append(text, b.Text)
			}
		case "tool_use":
			out = append(out, Message{Role: "tool", Content: toolCall(b.Name, b.Input), At: at, ToolKind: "call"})
			if typ == "assistant" {
				if sk, ok := parseAgentSkillCall(b.Name, b.Input, at); ok {
					skills = append(skills, sk)
				}
			}
		case "tool_result":
			out = append(out, Message{Role: "tool", Content: "[tool result] " + blockText(b.Content), At: at, ToolKind: "result", ToolError: b.IsError})
		}
	}
	if len(text) > 0 {
		out = append([]Message{{Role: typ, Content: strings.Join(text, "\n"), At: at}}, out...)
	}
	return out, skills
}

// isCommandEcho reports local slash-command plumbing in Claude Code
// transcripts (<command-name>, <local-command-stdout>, ...).
func isCommandEcho(s string) bool {
	t := strings.TrimSpace(s)
	return strings.HasPrefix(t, "<command-name>") || strings.HasPrefix(t, "<local-command-") ||
		strings.HasPrefix(t, "<command-message>") || strings.HasPrefix(t, "Caveat: The messages below were generated")
}

func blockText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.Join(parts, "\n")
	}
	return ""
}

func toolCall(name string, input json.RawMessage) string {
	in := strings.TrimSpace(string(input))
	var raw string
	if json.Unmarshal(input, &raw) == nil {
		in = strings.TrimSpace(raw) // free-form tool input (Codex custom tools)
	}
	// Prefer the command / file of common tools for readability.
	var m map[string]any
	if json.Unmarshal(input, &m) == nil {
		for _, k := range []string{"command", "cmd", "file_path", "path", "pattern", "query", "url"} {
			switch v := m[k].(type) {
			case string:
				in = v
			case []any:
				parts := make([]string, 0, len(v))
				for _, p := range v {
					parts = append(parts, fmt.Sprint(p))
				}
				in = strings.Join(parts, " ")
			default:
				continue
			}
			break
		}
	}
	return "[tool " + name + "] " + in
}

// parseCodex reads Codex rollout files ($CODEX_HOME/sessions/.../rollout-*.jsonl):
// {"type":"response_item","payload":{"type":"message","role","content":[{"type":"input_text"|"output_text","text"}]}}
// plus function_call / function_call_output items. developer and system
// messages (instructions, our injected context) and the environment and
// AGENTS.md preambles Codex sends as user messages are skipped.
func parseCodex(raw map[string]json.RawMessage) []Message {
	if str(raw, "type") != "response_item" {
		return nil
	}
	at := str(raw, "timestamp")
	var p struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Input     json.RawMessage `json:"input"`
		Output    json.RawMessage `json:"output"`
	}
	if json.Unmarshal(raw["payload"], &p) != nil {
		return nil
	}
	switch {
	case p.Type == "message":
		if p.Role != "user" && p.Role != "assistant" {
			return nil
		}
		var blocks []contentBlock
		var parts []string
		if json.Unmarshal(p.Content, &blocks) == nil {
			for _, b := range blocks {
				if b.Text != "" {
					parts = append(parts, b.Text)
				}
			}
		}
		text := strings.Join(parts, "\n")
		t := strings.TrimSpace(text)
		if p.Role == "user" && (strings.HasPrefix(t, "<environment_context>") || strings.HasPrefix(t, "<user_instructions>") ||
			strings.HasPrefix(t, "# AGENTS.md instructions") || strings.HasPrefix(t, "<permissions instructions>")) {
			return nil
		}
		return []Message{{Role: p.Role, Content: text, At: at}}
	case strings.HasSuffix(p.Type, "_output"):
		out, isErr := parseCodexOutput(p.Output)
		return []Message{{Role: "tool", Content: "[tool result] " + out, At: at, ToolKind: "result", ToolError: isErr}}
	case strings.HasSuffix(p.Type, "_call"):
		input := p.Input
		if p.Arguments != "" {
			input = json.RawMessage(p.Arguments)
		}
		name := p.Name
		if name == "" {
			name = strings.TrimSuffix(p.Type, "_call")
		}
		return []Message{{Role: "tool", Content: toolCall(name, input), At: at, ToolKind: "call"}}
	}
	return nil
}

// parseGeneric handles transcripts whose exact format is not pinned down
// (Gemini CLI): a role-like field and a text-like field anywhere at the top
// level or inside "message".
func parseGeneric(raw map[string]json.RawMessage) []Message {
	if m, ok := raw["message"]; ok {
		var inner map[string]json.RawMessage
		if json.Unmarshal(m, &inner) == nil {
			if msgs := parseGeneric(inner); len(msgs) > 0 {
				return msgs
			}
		}
	}
	role := strings.ToLower(str(raw, "role"))
	if role == "" {
		role = strings.ToLower(str(raw, "type"))
	}
	switch role {
	case "user", "human":
		role = "user"
	case "model", "assistant", "gemini", "ai":
		role = "assistant"
	default:
		return nil
	}
	text := str(raw, "content")
	if text == "" {
		text = str(raw, "text")
	}
	if text == "" {
		text = blockText(raw["content"])
	}
	if text == "" {
		var parts []struct {
			Text    string `json:"text"`
			Thought bool   `json:"thought"`
		}
		if json.Unmarshal(raw["parts"], &parts) == nil {
			var ss []string
			for _, p := range parts {
				if p.Text != "" && !p.Thought {
					ss = append(ss, p.Text)
				}
			}
			text = strings.Join(ss, "\n")
		}
	}
	if text == "" {
		return nil
	}
	return []Message{{Role: role, Content: text, At: str(raw, "timestamp")}}
}

func recordSkippedType(st *TranscriptStats, typ string) {
	if typ == "" {
		typ = "<unknown>"
	}
	if st.SkippedTypes == nil {
		st.SkippedTypes = map[string]int{}
	}
	if _, ok := st.SkippedTypes[typ]; !ok && len(st.SkippedTypes) >= maxSkippedTypes {
		typ = "<other>"
	}
	st.SkippedTypes[typ]++
}

// skippedLineType extracts a concise type label for a skipped transcript line
// so operators can spot schema changes (e.g. a renamed JSONL "type" field).
func skippedLineType(h Name, line []byte) string {
	if len(line) == 0 || line[0] != '{' {
		return "<invalid_json>"
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(line, &raw) != nil {
		return "<invalid_json>"
	}
	typ := strings.TrimSpace(str(raw, "type"))
	switch h {
	case ClaudeCode:
		if typ == "" {
			return "<missing_type>"
		}
		var meta bool
		if v, ok := raw["isMeta"]; ok && json.Unmarshal(v, &meta) == nil && meta {
			return typ + ":meta"
		}
		return typ
	case Codex:
		if typ == "response_item" {
			var p struct {
				Type string `json:"type"`
				Role string `json:"role"`
			}
			if json.Unmarshal(raw["payload"], &p) == nil && p.Type != "" {
				if p.Type == "message" && p.Role != "" {
					return "response_item:message:" + p.Role
				}
				return "response_item:" + p.Type
			}
		}
		if typ == "event_msg" {
			var p struct {
				Type string `json:"type"`
			}
			if json.Unmarshal(raw["payload"], &p) == nil && p.Type != "" {
				return "event_msg:" + p.Type
			}
		}
		if typ != "" {
			return typ
		}
		return "<missing_type>"
	default:
		if typ != "" {
			return typ
		}
		if role := strings.TrimSpace(str(raw, "role")); role != "" {
			return "role:" + role
		}
		return "<missing_type>"
	}
}
