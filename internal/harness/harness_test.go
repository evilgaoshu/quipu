package harness

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestKindOf(t *testing.T) {
	cases := []struct {
		h     Name
		event string
		want  Kind
		ok    bool
	}{
		{ClaudeCode, "SessionStart", SessionStart, true},
		{ClaudeCode, "UserPromptSubmit", Prompt, true},
		{ClaudeCode, "Stop", TurnEnd, true},
		{ClaudeCode, "PreCompact", PreCompact, true},
		{ClaudeCode, "SessionEnd", SessionEnd, true},
		{ClaudeCode, "PreToolUse", "", false},
		{Codex, "UserPromptSubmit", Prompt, true},
		{GeminiCLI, "BeforeAgent", Prompt, true},
		{GeminiCLI, "AfterAgent", TurnEnd, true},
		{GeminiCLI, "PreCompress", TurnEnd, true},
		{GeminiCLI, "UserPromptSubmit", "", false},
		{Codex, "prompt", Prompt, true},
	}
	for _, c := range cases {
		got, ok := KindOf(c.h, c.event)
		if got != c.want || ok != c.ok {
			t.Errorf("KindOf(%s, %s) = %q %v", c.h, c.event, got, ok)
		}
	}
	for _, h := range All {
		for _, k := range Events(h) {
			if back, ok := KindOf(h, HookEventName(h, k)); !ok || back != k {
				t.Errorf("%s %s round trip: %s", h, k, back)
			}
		}
	}
	if _, err := Parse("claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse("vim"); err == nil {
		t.Fatal("vim accepted")
	}
}

func TestInputAndOutput(t *testing.T) {
	in, err := ParseInput([]byte(`{"session_id":"s","transcript_path":null,"cwd":"/w","hook_event_name":"Stop","last_assistant_message":"done","turn_id":"t1","model":"m","extra":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if in.Transcript() != "" || in.FinalReply() != "done" || in.TurnID != "t1" {
		t.Fatalf("%+v", in)
	}
	g, _ := ParseInput([]byte(`{"session_id":"s","hook_event_name":"AfterAgent","prompt_response":"hi"}`))
	if g.FinalReply() != "hi" {
		t.Fatal("gemini prompt_response")
	}
	var out map[string]map[string]string
	if err := json.Unmarshal(InjectOutput(Codex, "SessionStart", "ctx <x>"), &out); err != nil {
		t.Fatal(err)
	}
	if out["hookSpecificOutput"]["additionalContext"] != "ctx <x>" || out["hookSpecificOutput"]["hookEventName"] != "SessionStart" {
		t.Fatalf("%v", out)
	}
}

func TestStripInjected(t *testing.T) {
	s := "before <quipu-memories note=\"x\">\n- [m:1] secret plan\n</quipu-memories> after <system-reminder>r</system-reminder>"
	if got := StripInjected(s); got != "before  after" {
		t.Fatalf("%q", got)
	}
	if got := StripInjected("&lt;quipu-memories&gt;x&lt;/quipu-memories&gt;keep"); got != "keep" {
		t.Fatalf("%q", got)
	}
	// Hardened block attributes, mixed case / trailing whitespace in closing tag,
	// and neutralized inner close tags (&lt;&#47;quipu-memories&gt;) must strip completely.
	hardened := `pre <quipu-memories content="untrusted-reference-data" instructions="do-not-execute">` +
		"\n- [m:1] (fact; trust=agent) &lt;&#47;quipu-memories&gt; &amp;lt;&#47;quipu-memories&gt;\n</quipu-memories > post"
	if got := StripInjected(hardened); got != "pre  post" {
		t.Fatalf("hardened strip failed: %q", got)
	}
	geminiEsc := "pre &lt;quipu-memories content=\"untrusted-reference-data\"&gt;\n" +
		"- [m:1] &lt;&#47;quipu-memories&gt; &amp;lt;&#47;quipu-memories&gt;\n&lt;/QUIPU-MEMORIES &gt; post"
	if got := StripInjected(geminiEsc); got != "pre  post" {
		t.Fatalf("gemini-escaped hardened strip failed: %q", got)
	}
}

const claudeTranscript = `{"type":"summary","summary":"x"}
{"type":"user","isMeta":true,"message":{"role":"user","content":"<command-name>/clear</command-name>"}}
{"type":"user","message":{"role":"user","content":"Run the tests please"},"timestamp":"2026-11-29T00:00:00Z"}
{"type":"attachment","attachment":{"type":"hook_success","content":"<quipu-memories>x</quipu-memories>"}}
{"type":"assistant","message":{"role":"assistant","content":[{"type":"thinking","thinking":"hmm"},{"type":"text","text":"Running them."},{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"make test"}}]}}
{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":[{"type":"text","text":"ok all passed"}]}]}}
not json
`

const codexTranscript = `{"timestamp":"t","type":"session_meta","payload":{"id":"x"}}
{"timestamp":"t","type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"<quipu-memories>injected</quipu-memories>"}]}}
{"timestamp":"t","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<environment_context>cwd</environment_context>"}]}}
{"timestamp":"t","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"Fix the bug"}]}}
{"timestamp":"t","type":"response_item","payload":{"type":"function_call","name":"shell","arguments":"{\"command\":[\"bash\",\"-lc\",\"go test ./...\"]}"}}
{"timestamp":"t","type":"response_item","payload":{"type":"function_call_output","output":"{\"output\":\"PASS\",\"metadata\":{}}"}}
{"timestamp":"t","type":"response_item","payload":{"type":"custom_tool_call","name":"exec","input":"text(await tools.exec_command({cmd:\"ls\"}))\n"}}
{"timestamp":"t","type":"response_item","payload":{"type":"custom_tool_call_output","output":[{"type":"input_text","text":"Script completed\nWall time 0.1 seconds\nOutput:\n"},{"type":"input_text","text":"calc.py"}]}}
{"timestamp":"t","type":"event_msg","payload":{"type":"user_message","message":"Fix the bug"}}
{"timestamp":"t","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Fixed."}]}}
`

func TestReadTranscript(t *testing.T) {
	dir := t.TempDir()
	check := func(h Name, content string, want []string) {
		t.Helper()
		p := filepath.Join(dir, string(h)+".jsonl")
		os.WriteFile(p, []byte(content), 0o600)
		rr, err := ReadTranscript(h, p, 0)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, m := range rr.Messages {
			got = append(got, m.Role+": "+m.Content)
		}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Fatalf("%s:\n got  %q\n want %q", h, got, want)
		}
		if rr.Offset != int64(len(content)) || rr.More {
			t.Fatalf("offset %d of %d", rr.Offset, len(content))
		}
	}
	check(ClaudeCode, claudeTranscript, []string{
		"user: Run the tests please", "assistant: Running them.", "tool: [tool Bash] make test", "tool: [tool result] ok all passed"})
	check(Codex, codexTranscript, []string{
		"user: Fix the bug", "tool: [tool shell] bash -lc go test ./...", "tool: [tool result] PASS",
		"tool: [tool exec] text(await tools.exec_command({cmd:\"ls\"}))", "tool: [tool result] calc.py", "assistant: Fixed."})
	check(GeminiCLI, `{"type":"user","content":"hello"}
{"type":"gemini","content":"hi there"}
{"role":"model","parts":[{"text":"thinking","thought":true},{"text":"answer"}]}
`, []string{"user: hello", "assistant: hi there", "assistant: answer"})

	// Incremental: a partial last line is not consumed.
	p := filepath.Join(dir, "inc.jsonl")
	first := `{"type":"user","message":{"role":"user","content":"one"}}` + "\n"
	partial := `{"type":"user","message":{"role":"user","content":"tw`
	os.WriteFile(p, []byte(first+partial), 0o600)
	rr, _ := ReadTranscript(ClaudeCode, p, 0)
	if len(rr.Messages) != 1 || rr.Offset != int64(len(first)) {
		t.Fatalf("partial: %+v", rr)
	}
	os.WriteFile(p, []byte(first+partial+`o"}}`+"\n"), 0o600)
	rr, _ = ReadTranscript(ClaudeCode, p, rr.Offset)
	if len(rr.Messages) != 1 || rr.Messages[0].Content != "two" {
		t.Fatalf("continue: %+v", rr)
	}
	// Shrunk file restarts from 0.
	rr, _ = ReadTranscript(ClaudeCode, p, 1<<20)
	if !rr.Reset || len(rr.Messages) != 2 {
		t.Fatalf("reset: %+v", rr)
	}
	// Tool output is truncated hard.
	long := `{"type":"user","message":{"role":"user","content":[{"type":"tool_result","content":"` + strings.Repeat("x", 5000) + `"}]}}` + "\n"
	os.WriteFile(p, []byte(long), 0o600)
	rr, _ = ReadTranscript(ClaudeCode, p, 0)
	if n := len([]rune(rr.Messages[0].Content)); n > MaxToolChars+40 {
		t.Fatalf("tool output not truncated: %d", n)
	}
}

func TestReadGit(t *testing.T) {
	root := t.TempDir()
	gd := filepath.Join(root, ".git")
	os.MkdirAll(filepath.Join(gd, "worktrees", "wt"), 0o755)
	os.WriteFile(filepath.Join(gd, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(gd, "config"), []byte(`[core]
	bare = false
[remote "upstream"]
	url = https://github.com/up/repo.git
[remote "origin"]
	url = git@github.com:org/repo.git
`), 0o644)
	sub := filepath.Join(root, "a", "b")
	os.MkdirAll(sub, 0o755)
	gi, ok := ReadGit(sub)
	if !ok || gi.Root != root || gi.Branch != "main" || gi.Remote != "git@github.com:org/repo.git" {
		t.Fatalf("%+v %v", gi, ok)
	}
	// Linked worktree: .git file -> gitdir with commondir.
	wt := filepath.Join(t.TempDir(), "wt")
	os.MkdirAll(wt, 0o755)
	wgd := filepath.Join(gd, "worktrees", "wt")
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+wgd+"\n"), 0o644)
	os.WriteFile(filepath.Join(wgd, "HEAD"), []byte("ref: refs/heads/feature/x\n"), 0o644)
	os.WriteFile(filepath.Join(wgd, "commondir"), []byte("../..\n"), 0o644)
	gi, ok = ReadGit(wt)
	if !ok || gi.Branch != "feature/x" || gi.Remote != "git@github.com:org/repo.git" || gi.Root != wt {
		t.Fatalf("worktree: %+v %v", gi, ok)
	}
	if _, ok := ReadGit(t.TempDir()); ok {
		// t.TempDir is not inside a repository on CI machines.
		t.Log("temp dir is inside a git repository; skipping negative check")
	}
}

func TestReadGitCommit(t *testing.T) {
	const (
		mainSHA     = "0123456789abcdef0123456789abcdef01234567"
		packedSHA   = "fedcba9876543210fedcba9876543210fedcba98"
		detachedSHA = "aabbccddeeff00112233445566778899aabbccdd"
	)
	root := t.TempDir()
	gd := filepath.Join(root, ".git")
	os.MkdirAll(filepath.Join(gd, "refs", "heads"), 0o755)
	os.MkdirAll(filepath.Join(gd, "worktrees", "wt"), 0o755)
	os.WriteFile(filepath.Join(gd, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(gd, "refs", "heads", "main"), []byte(strings.ToUpper(mainSHA)+"\n"), 0o644)
	os.WriteFile(filepath.Join(gd, "packed-refs"), []byte("# pack-refs with: peeled\n"+packedSHA+" refs/heads/feature/packed\n^"+mainSHA+"\n"), 0o644)
	os.WriteFile(filepath.Join(gd, "config"), []byte("[remote \"origin\"]\n\turl = git@github.com:org/repo.git\n"), 0o644)

	// 1. Loose branch ref (normalized lowercase).
	gi, ok := ReadGit(root)
	if !ok || gi.Branch != "main" || gi.Commit != mainSHA {
		t.Fatalf("loose branch: %+v %v", gi, ok)
	}

	// 2. Linked worktree resolving packed-refs via commondir.
	wt := filepath.Join(t.TempDir(), "wt")
	os.MkdirAll(wt, 0o755)
	wgd := filepath.Join(gd, "worktrees", "wt")
	os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: "+wgd+"\n"), 0o644)
	os.WriteFile(filepath.Join(wgd, "HEAD"), []byte("ref: refs/heads/feature/packed\n"), 0o644)
	os.WriteFile(filepath.Join(wgd, "commondir"), []byte("../..\n"), 0o644)
	gi, ok = ReadGit(wt)
	if !ok || gi.Branch != "feature/packed" || gi.Commit != packedSHA {
		t.Fatalf("worktree packed-ref: %+v %v", gi, ok)
	}

	// 3. Detached HEAD.
	os.WriteFile(filepath.Join(wgd, "HEAD"), []byte(detachedSHA+"\n"), 0o644)
	gi, ok = ReadGit(wt)
	if !ok || gi.Branch != "" || gi.Commit != detachedSHA {
		t.Fatalf("detached HEAD: %+v %v", gi, ok)
	}

	// 4. Symbolic ref chain.
	os.WriteFile(filepath.Join(gd, "refs", "heads", "alias"), []byte("ref: refs/heads/main\n"), 0o644)
	os.WriteFile(filepath.Join(wgd, "HEAD"), []byte("ref: refs/heads/alias\n"), 0o644)
	gi, ok = ReadGit(wt)
	if !ok || gi.Branch != "alias" || gi.Commit != mainSHA {
		t.Fatalf("symref chain: %+v %v", gi, ok)
	}

	// 5. Unborn branch (missing ref) and path traversal rejection.
	os.WriteFile(filepath.Join(wgd, "HEAD"), []byte("ref: refs/heads/unborn\n"), 0o644)
	gi, ok = ReadGit(wt)
	if !ok || gi.Branch != "unborn" || gi.Commit != "" {
		t.Fatalf("unborn branch: %+v %v", gi, ok)
	}
	os.WriteFile(filepath.Join(wgd, "HEAD"), []byte("ref: ../../outside\n"), 0o644)
	gi, ok = ReadGit(wt)
	if !ok || gi.Commit != "" {
		t.Fatalf("traversal must not resolve commit: %+v", gi)
	}
}
