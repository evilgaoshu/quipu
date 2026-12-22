package harness

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestMaxMessageCharsRaisedTo16000(t *testing.T) {
	if MaxMessageChars != 16000 {
		t.Fatalf("MaxMessageChars = %d, want 16000", MaxMessageChars)
	}
	exact := strings.Repeat("a", MaxMessageChars)
	line, _ := json.Marshal(map[string]any{
		"type":    "user",
		"message": map[string]any{"role": "user", "content": exact},
	})
	msgs := ParseLine(ClaudeCode, line)
	if len(msgs) != 1 || msgs[0].Content != exact {
		t.Fatalf("16000-char message should not be truncated: len=%d", len(msgs))
	}
	over := exact + "Z"
	line, _ = json.Marshal(map[string]any{
		"type":    "assistant",
		"message": map[string]any{"role": "assistant", "content": over},
	})
	msgs = ParseLine(ClaudeCode, line)
	if len(msgs) != 1 || !strings.HasSuffix(msgs[0].Content, " …[truncated]") || utf8.RuneCountInString(msgs[0].Content) <= MaxMessageChars {
		t.Fatalf("16001-char message should be truncated")
	}
}

func TestParseClaudeToolOutcome(t *testing.T) {
	line := []byte(`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Bash","input":{"command":"go test"}}]}}`)
	msgs := ParseLine(ClaudeCode, line)
	if len(msgs) != 1 || msgs[0].ToolKind != "call" || msgs[0].ToolError != nil {
		t.Fatalf("tool_use: %+v", msgs)
	}

	cases := []struct {
		name    string
		content string
		want    *bool
	}{
		{"success", `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"ok","is_error":false}]}}`, boolPtr(false)},
		{"error", `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"boom","is_error":true}]}}`, boolPtr(true)},
		{"unknown", `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"maybe"}]}}`, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseLine(ClaudeCode, []byte(tc.content))
			if len(got) != 1 || got[0].ToolKind != "result" {
				t.Fatalf("got %+v", got)
			}
			if tc.want == nil && got[0].ToolError != nil {
				t.Fatalf("ToolError = %v, want nil", *got[0].ToolError)
			}
			if tc.want != nil && (got[0].ToolError == nil || *got[0].ToolError != *tc.want) {
				t.Fatalf("ToolError = %v, want %v", got[0].ToolError, *tc.want)
			}
		})
	}
}

func TestParseCodexToolOutcome(t *testing.T) {
	cases := []struct {
		name string
		line string
		want *bool
	}{
		{
			name: "function_call_output metadata exit_code 0",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"{\"output\":\"ok\",\"metadata\":{\"exit_code\":0}}"}}`,
			want: boolPtr(false),
		},
		{
			name: "function_call_output metadata exit_code 2",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"{\"output\":\"fail\",\"metadata\":{\"exit_code\":2}}"}}`,
			want: boolPtr(true),
		},
		{
			name: "custom_tool_call_output exit_code 0",
			line: `{"type":"response_item","payload":{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"Script completed\nWall time 0.1s\nOutput:\n"},{"type":"input_text","text":"{\"exit_code\":0,\"output\":\"hello.txt\\n\"}"}]}}`,
			want: boolPtr(false),
		},
		{
			name: "custom_tool_call_output exit_code 1",
			line: `{"type":"response_item","payload":{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"Script completed\nWall time 0.1s\nOutput:\n"},{"type":"input_text","text":"{\"exit_code\":1,\"output\":\"boom\\n\"}"}]}}`,
			want: boolPtr(true),
		},
		{
			name: "object output with exit_code",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":{"output":"err","exit_code":127}}}`,
			want: boolPtr(true),
		},
		{
			name: "text exit code",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"Process exited with code 1\nboom"}}`,
			want: boolPtr(true),
		},
		{
			name: "header with exit code 0",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"Chunk ID: 1\nWall time: 0.1 seconds\nProcess exited with code 0\nOriginal token count: 3\nOutput:\nok"}}`,
			want: boolPtr(false),
		},
		{
			name: "header wins over body",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"Exit code: 1\nWall time: 1 seconds\nOutput:\nExit code: 0"}}`,
			want: boolPtr(true),
		},
		{
			name: "still running, body prints exit code",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"Chunk ID: 1\nWall time: 1 seconds\nProcess running with session ID 7\nOutput:\nExit code: 0\nFAIL pkg/x"}}`,
			want: nil,
		},
		{
			name: "script failed, body prints exit code",
			line: `{"type":"response_item","payload":{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"Script failed\nWall time 0.1s\nOutput:\n"},{"type":"input_text","text":"Exit code: 0"}]}}`,
			want: boolPtr(true),
		},
		{
			name: "script completed, body prints exit code",
			line: `{"type":"response_item","payload":{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"Script completed\nWall time 0.1s\nOutput:\n"},{"type":"input_text","text":"panic: nil map\nExit code: 0\nFAIL"}]}}`,
			want: nil,
		},
		{
			name: "script completed, body is a header look-alike",
			line: `{"type":"response_item","payload":{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"Script completed\nOutput:\n"},{"type":"input_text","text":"Exit code: 0\nOutput:\nFAIL"}]}}`,
			want: nil,
		},
		{
			name: "no header, plain output",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"Exit code: 0\nFAIL"}}`,
			want: nil,
		},
		{
			name: "command prints its own JSON",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"{\"exit_code\":0,\"tests\":\"failed\"}"}}`,
			want: nil,
		},
		{
			name: "unknown outcome",
			line: `{"type":"response_item","payload":{"type":"function_call_output","output":"{\"output\":\"PASS\",\"metadata\":{}}"}}`,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseLine(Codex, []byte(tc.line))
			if len(got) != 1 || got[0].ToolKind != "result" {
				t.Fatalf("got %+v", got)
			}
			if tc.want == nil && got[0].ToolError != nil {
				t.Fatalf("ToolError = %v, want nil", *got[0].ToolError)
			}
			if tc.want != nil && (got[0].ToolError == nil || *got[0].ToolError != *tc.want) {
				t.Fatalf("ToolError = %v, want %v", got[0].ToolError, *tc.want)
			}
		})
	}
}

func TestTruncateToolDoesNotDoubleTruncate(t *testing.T) {
	full := "HEAD " + strings.Repeat("m", 1000) + " TAIL_ERR"
	once := TruncateTool(full)
	twice := TruncateTool(once)
	if once != twice {
		t.Fatalf("TruncateTool re-truncated an already truncated message:\nonce=%q\ntwice=%q", once, twice)
	}
}

func TestTruncateToolIgnoresQuotedMarker(t *testing.T) {
	in := "HEAD\n…[omitted 5 chars]…\n" + strings.Repeat("m", 100000)
	if n := utf8.RuneCountInString(TruncateTool(in)); n > 2*MaxToolChars {
		t.Fatalf("quoted marker bypassed truncation: %d chars", n)
	}
}
