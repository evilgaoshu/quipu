package harness

import (
	"encoding/json"
	"testing"
)

func TestAntigravityAndCursor(t *testing.T) {
	for ev, want := range map[string]Kind{"SessionStart": SessionStart, "Stop": TurnEnd} {
		if k, ok := KindOf(Antigravity, ev); !ok || k != want {
			t.Errorf("KindOf(antigravity, %s) = %s %v", ev, k, ok)
		}
	}
	for _, ev := range []string{"PreInvocation", "PostInvocation", "PreToolUse", "UserPromptSubmit", "SessionEnd"} {
		if _, ok := KindOf(Antigravity, ev); ok {
			t.Errorf("antigravity %s should not be handled", ev)
		}
	}
	if _, ok := KindOf(Cursor, "sessionStart"); ok || len(Events(Cursor)) != 0 {
		t.Error("cursor is MCP only")
	}
	for _, s := range []string{"antigravity", "agy", "cursor"} {
		if _, err := Parse(s); err != nil {
			t.Error(err)
		}
	}
	var out struct {
		InjectSteps []struct {
			SystemMessage struct {
				SystemMessage string `json:"systemMessage"`
			} `json:"systemMessage"`
		} `json:"injectSteps"`
	}
	if err := json.Unmarshal(InjectOutput(Antigravity, "SessionStart", "ctx"), &out); err != nil || len(out.InjectSteps) != 1 ||
		out.InjectSteps[0].SystemMessage.SystemMessage != "ctx" {
		t.Fatalf("%+v %v", out, err)
	}
	fields := map[string]json.RawMessage{"conversationId": json.RawMessage(`"c1"`), "workspacePaths": json.RawMessage(`["/w","/x"]`),
		"transcriptPath": json.RawMessage(`"/t.jsonl"`), "lastUserInput": json.RawMessage(`"hi"`)}
	NormalizeInput(Antigravity, fields)
	b, _ := json.Marshal(fields)
	in, _ := ParseInput(b)
	if in.SessionID != "c1" || in.Cwd != "/w" || in.Transcript() != "/t.jsonl" || in.Prompt != "hi" {
		t.Fatalf("%+v", in)
	}
	other := map[string]json.RawMessage{"conversationId": json.RawMessage(`"c1"`)}
	NormalizeInput(ClaudeCode, other)
	if _, ok := other["session_id"]; ok {
		t.Fatal("only antigravity input is rewritten")
	}
}
