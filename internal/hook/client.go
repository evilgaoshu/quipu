// Package hook is the `quipu hook <harness> <event>` client that harnesses
// run as a command hook. It must be fast and must never break the harness:
//
//   - it reads the hook input JSON on stdin, adds what only the local machine
//     knows (git remote, branch, repository root) and, for report events
//     (turn end, pre-compact, session end), the new part of the transcript
//     file since the last upload, redacted locally before it leaves the
//     machine;
//   - it POSTs to /v1/hooks/<harness> with a short timeout (2 s for
//     injection events, 5 s for report events) and prints the injection
//     the server returns in the harness's format;
//   - on any failure (no server, bad key, timeout) it prints nothing and
//     exits 0; errors go to ~/.quipu/hook.log only.
//
// Upload offsets are kept per session in ~/.quipu/hook-state/.
package hook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/rulesync"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

// Default timeouts.
const (
	InjectTimeout = 2 * time.Second
	ReportTimeout = 5 * time.Second
	DefaultURL    = "http://127.0.0.1:7737"
	maxStdin      = 4 << 20
	// ClientFile is the client configuration file inside the Quipu home.
	ClientFile = "client.toml"
)

// Environment variables controlling hook execution and client extraction.
const (
	// EnvHookDisable disables hook execution immediately (exit 0, no I/O) when
	// set to "1", "true" or "yes". Set automatically on headless client
	// extraction subprocesses to prevent recursive hook invocations.
	EnvHookDisable = "QUIPU_HOOK_DISABLE"
	// EnvExtractWorkerDisable prevents `quipu hook` from spawning a detached
	// `quipu extract-worker` when the server signals extract_client_pending.
	EnvExtractWorkerDisable = "QUIPU_EXTRACT_WORKER_DISABLE"
	// EnvExtractHarness overrides client.toml's extract_harness (Experimental).
	EnvExtractHarness = "QUIPU_EXTRACT_HARNESS"
	// EnvExtractModel overrides client.toml's extract_model (Experimental).
	EnvExtractModel = "QUIPU_EXTRACT_MODEL"
	// EnvCaptureUserRules opts into capturing ~/.claude/CLAUDE.md at Stop time
	// (default false).
	EnvCaptureUserRules = "QUIPU_CAPTURE_USER_RULES"
)

// ClientConfig is ~/.quipu/client.toml.
type ClientConfig struct {
	ServerURL string `toml:"server_url,omitempty"`
	APIKey    string `toml:"api_key,omitempty"`
	// Timeouts override the defaults ("2s").
	InjectTimeout string `toml:"inject_timeout,omitempty"`
	ReportTimeout string `toml:"report_timeout,omitempty"`
	// ExtractHarness overrides which local harness CLI runs client-side
	// extraction ("claude-code" | "codex"). Experimental (may change in 1.x).
	ExtractHarness string `toml:"extract_harness,omitempty"`
	// ExtractModel overrides the model passed to the local harness CLI for
	// client-side extraction (default "haiku" for claude-code). Experimental
	// (may change in 1.x).
	ExtractModel string `toml:"extract_model,omitempty"`
	// CaptureUserRules opts into capturing ~/.claude/CLAUDE.md at Stop time
	// (default false).
	CaptureUserRules bool `toml:"capture_user_rules,omitempty"`
	// Keys holds per-harness keys ([keys] codex = "qp_..."), so each
	// harness reports as its own agent; api_key is the fallback.
	Keys map[string]string `toml:"keys,omitempty"`
	// Profile names the current entry of Profiles ($QUIPU_PROFILE
	// overrides it). When set, the profile's server_url and keys replace
	// the top-level ones.
	Profile string `toml:"profile,omitempty"`
	// Profiles are named servers written by `quipu login`.
	Profiles map[string]*Profile `toml:"profiles,omitempty"`
}

// SpawnWorkerRequest describes a detached `quipu extract-worker` launch.
type SpawnWorkerRequest struct {
	Harness   harness.Name
	SessionID string
	Home      string
}

// Options configure Run.
type Options struct {
	Harness harness.Name
	// Event is the hook event from the command line (harness name such as
	// "UserPromptSubmit" or internal name such as "prompt"); the input's
	// hook_event_name is used when empty.
	Event  string
	Stdin  io.Reader
	Stdout io.Writer
	// Home is the Quipu home (default $QUIPU_HOME or ~/.quipu).
	Home   string
	Getenv func(string) string
	// HTTPClient overrides the HTTP client (tests).
	HTTPClient *http.Client
	// SpawnWorker overrides launching the detached client extraction worker
	// (tests). When nil, `quipu extract-worker` is started detached.
	SpawnWorker func(ctx context.Context, req SpawnWorkerRequest) error
}

// Settings are the resolved client settings.
type Settings struct {
	URL string
	Key string
	// Profile is the client.toml profile in use ("" for the top level).
	Profile          string
	InjectTimeout    time.Duration
	ReportTimeout    time.Duration
	ExtractHarness   string
	ExtractModel     string
	CaptureUserRules bool
}

// ResolveHome returns the Quipu home of the client.
func ResolveHome(explicit string, getenv func(string) string) string {
	if explicit != "" {
		return explicit
	}
	if h := getenv("QUIPU_HOME"); h != "" {
		return h
	}
	if uh, err := os.UserHomeDir(); err == nil {
		return filepath.Join(uh, ".quipu")
	}
	return ".quipu"
}

// LoadSettings resolves the server URL and key: QUIPU_URL (or
// QUIPU_SERVER_URL) and QUIPU_API_KEY win over client.toml.
func LoadSettings(home string, getenv func(string) string) (Settings, error) {
	return LoadSettingsFor(home, getenv, "")
}

// LoadSettingsFor is LoadSettings for one harness: client.toml's
// [keys].<harness> is preferred over api_key. When a profile is active
// ($QUIPU_PROFILE or client.toml's `profile`), its server_url and keys are
// used instead of the top-level ones.
func LoadSettingsFor(home string, getenv func(string) string, h harness.Name) (Settings, error) {
	s := Settings{URL: DefaultURL, InjectTimeout: InjectTimeout, ReportTimeout: ReportTimeout}
	var cc ClientConfig
	if b, err := os.ReadFile(filepath.Join(home, ClientFile)); err == nil {
		if _, err := toml.Decode(string(b), &cc); err != nil {
			return s, fmt.Errorf("%s: %w", filepath.Join(home, ClientFile), err)
		}
	}
	name, prof, err := cc.ActiveProfile(getenv)
	if err != nil {
		return s, err
	}
	srvURL, key, keys := cc.ServerURL, cc.APIKey, cc.Keys
	if prof != nil {
		s.Profile = name
		srvURL, key, keys = prof.ServerURL, prof.APIKey, prof.Keys
	}
	if srvURL != "" {
		s.URL = srvURL
	}
	s.Key = key
	if k := keys[string(h)]; h != "" && k != "" {
		s.Key = k
	}
	if d, err := time.ParseDuration(cc.InjectTimeout); err == nil && d > 0 {
		s.InjectTimeout = d
	}
	if d, err := time.ParseDuration(cc.ReportTimeout); err == nil && d > 0 {
		s.ReportTimeout = d
	}
	s.ExtractHarness = strings.TrimSpace(cc.ExtractHarness)
	s.ExtractModel = strings.TrimSpace(cc.ExtractModel)
	s.CaptureUserRules = cc.CaptureUserRules
	for _, k := range []string{"QUIPU_URL", "QUIPU_SERVER_URL"} {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			s.URL = v
			break
		}
	}
	if v := strings.TrimSpace(getenv("QUIPU_API_KEY")); v != "" {
		s.Key = v
	}
	if v := strings.TrimSpace(getenv(EnvExtractHarness)); v != "" {
		s.ExtractHarness = v
	}
	if v := strings.TrimSpace(getenv(EnvExtractModel)); v != "" {
		s.ExtractModel = v
	}
	if v := strings.TrimSpace(getenv(EnvCaptureUserRules)); v != "" {
		s.CaptureUserRules = envTruthy(v)
	}
	if v, err := time.ParseDuration(getenv("QUIPU_HOOK_TIMEOUT")); err == nil && v > 0 {
		s.InjectTimeout, s.ReportTimeout = v, v
	}
	s.URL = strings.TrimRight(s.URL, "/")
	return s, nil
}

// serverReply mirrors api/hooks.ClientResponse.
type serverReply struct {
	Output               json.RawMessage `json:"output"`
	SessionID            string          `json:"session_id"`
	LastEventOffset      int64           `json:"last_event_offset"`
	Appended             int             `json:"appended"`
	ExtractQueued        bool            `json:"extract_queued"`
	ExtractClientPending bool            `json:"extract_client_pending"`
	ContextStored        bool            `json:"context_stored"`
	Injected             int             `json:"injected"`
	ServerMS             int64           `json:"server_ms"`
}

func envTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	}
	return false
}

// Run executes one hook invocation. It always returns 0 (fail open).
func Run(ctx context.Context, o Options) int {
	start := time.Now()
	if o.Getenv == nil {
		o.Getenv = os.Getenv
	}
	if envTruthy(o.Getenv(EnvHookDisable)) {
		return 0
	}
	home := ResolveHome(o.Home, o.Getenv)
	lg := newLogger(home, o.Getenv("QUIPU_HOOK_LOG") == "debug")
	defer func() {
		if r := recover(); r != nil {
			lg.errorf("panic: %v", r)
		}
	}()
	if err := run(ctx, o, home, lg, start); err != nil {
		lg.errorf("%s %s: %v", o.Harness, o.Event, err)
	}
	return 0
}

func run(ctx context.Context, o Options, home string, lg *logger, start time.Time) error {
	raw, err := io.ReadAll(io.LimitReader(o.Stdin, maxStdin))
	if err != nil {
		return fmt.Errorf("read stdin: %w", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("hook input is not a JSON object: %w", err)
	}
	if o.Harness == harness.Antigravity {
		harness.NormalizeInput(o.Harness, fields)
		raw, _ = json.Marshal(fields)
	}
	in, err := harness.ParseInput(raw)
	if err != nil {
		return err
	}
	event := in.HookEventName
	if event == "" {
		event = o.Event
		fields["hook_event_name"], _ = json.Marshal(event)
	}
	kind, ok := harness.KindOf(o.Harness, event)
	if !ok {
		if kind, ok = harness.KindOf(o.Harness, o.Event); !ok {
			return nil // not an event Quipu handles
		}
	}
	st, err := LoadSettingsFor(home, o.Getenv, o.Harness)
	if err != nil {
		return err
	}
	if st.Key == "" {
		return errors.New("no API key: set QUIPU_API_KEY or api_key in " + filepath.Join(home, ClientFile))
	}
	info := &harness.ClientInfo{Client: "quipu-hook/" + buildinfo.Get().Version}
	if gi, ok := harness.ReadGit(in.Cwd); ok {
		info.Root, info.Branch, info.Commit = gi.Root, gi.Branch, gi.Commit
		if gi.Remote != "" {
			info.Repo = domain.NormalizeGitRemote(gi.Remote) // drops any user:token@
		}
	}
	if kind.Injects() {
		// Read synced memory IDs directly from repo rule files (no git
		// commands; missing/unreadable files are treated as empty).
		info.RuleMemoryIDs = rulesync.ReadRepoRuleMemoryIDs(info.Root, in.Cwd)
	}
	timeout := st.InjectTimeout
	if kind.Reports() {
		timeout = st.ReportTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	client := o.HTTPClient
	if client == nil {
		client = &http.Client{}
	}

	var state *sessionState
	var tpath string
	if kind.Reports() {
		tpath = in.Transcript()
		if tpath != "" {
			if _, err := os.Stat(tpath); err != nil {
				lg.debugf("transcript %s not readable: %v", tpath, err)
				tpath = ""
			}
		}
		if tpath != "" || (kind == harness.TurnEnd && in.SessionID != "") {
			state = loadState(home, o.Harness, in.SessionID)
		}
	}
	var (
		clientExtractPending bool
		lastSessionID        string
	)
	for round := 0; ; round++ {
		var more bool
		info.TranscriptStats = nil
		info.Skills = nil
		var red []string
		if state != nil && tpath != "" {
			rr, err := harness.ReadTranscript(o.Harness, tpath, state.Offset)
			if err != nil {
				lg.errorf("read transcript %s: %v", tpath, err)
			} else {
				from := state.Offset
				if rr.Reset {
					from = 0
				}
				for i := range rr.Messages {
					var types []string
					rr.Messages[i].Content, types = secrets.Redact(rr.Messages[i].Content)
					red = append(red, types...)
				}
				var skills []harness.SkillEvent
				if len(rr.Skills) > 0 {
					skills, red = resolveSkills(o.Harness, info.Root, in.Cwd, hookUserHome(o.Getenv), rr.Skills, red)
				}
				info.Messages, info.OffsetFrom, info.OffsetTo, info.Transcript = rr.Messages, from, rr.Offset, true
				info.Skills = skills
				if rr.Stats.LinesRead > 0 {
					stats := rr.Stats
					info.TranscriptStats = &stats
				}
				more = rr.More
			}
		}
		info.Redactions = dedupe(red)
		b, _ := json.Marshal(info)
		fields["quipu"] = b
		body, _ := json.Marshal(fields)
		rep, err := post(ctx, client, st, o.Harness, body)
		if err != nil {
			if st.Profile != "" && strings.Contains(err.Error(), "401") {
				err = fmt.Errorf("%w (profile %q: run `quipu login %s --profile %s` again)", err, st.Profile, st.URL, st.Profile)
			}
			return err
		}
		if rep.SessionID != "" {
			lastSessionID = rep.SessionID
		}
		if rep.ExtractClientPending {
			clientExtractPending = true
		}
		if state != nil && info.Transcript {
			state.Offset = info.OffsetTo
			state.Transcript = tpath
			if err := state.save(); err != nil {
				lg.errorf("save hook state: %v", err)
			}
		}
		if len(rep.Output) > 0 && string(rep.Output) != "null" {
			if _, err := o.Stdout.Write(append(bytes.TrimSpace(rep.Output), '\n')); err != nil {
				return err
			}
		}
		lg.debugf("%s %s (%s) ok in %dms (server %dms): appended=%d injected=%d extract=%v client_extract=%v",
			o.Harness, event, kind, time.Since(start).Milliseconds(), rep.ServerMS, rep.Appended, rep.Injected, rep.ExtractQueued, rep.ExtractClientPending)
		if !more || round >= 20 || ctx.Err() != nil {
			break
		}
		// A long backlog: keep uploading within the timeout; the next hook
		// call continues from the saved offset otherwise.
	}
	if kind.Reports() && clientExtractPending && !envTruthy(o.Getenv(EnvExtractWorkerDisable)) {
		spawn := o.SpawnWorker
		if spawn == nil {
			spawn = spawnDetachedWorker
		}
		req := SpawnWorkerRequest{Harness: o.Harness, SessionID: lastSessionID, Home: o.Home}
		if err := spawn(ctx, req); err != nil {
			lg.errorf("spawn extract-worker: %v", err)
		}
	}
	if kind == harness.TurnEnd && state != nil && ctx.Err() == nil {
		// Last and in a request of its own: rule files must never cost the
		// session its messages, by size, by time or by an error.
		if err := uploadContext(ctx, client, st, o, in, event, info, state); err != nil {
			lg.errorf("upload rule files: %v", err)
		}
	}
	if kind == harness.SessionEnd {
		cleanupStates(home, 30*24*time.Hour)
	}
	return nil
}

func post(ctx context.Context, client *http.Client, st Settings, h harness.Name, body []byte) (*serverReply, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, st.URL+"/v1/hooks/"+string(h)+"?client=1", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+st.Key)
	req.Header.Set("User-Agent", "quipu-hook/"+buildinfo.Get().Version)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("server unreachable (%s): %w", st.URL, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Code, Message string
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		return nil, fmt.Errorf("server returned %s: %s", resp.Status, domain.TruncateRunes(msg, 300))
	}
	var rep serverReply
	if err := json.Unmarshal(data, &rep); err != nil {
		return nil, fmt.Errorf("unexpected server reply: %w", err)
	}
	return &rep, nil
}

func hookUserHome(getenv func(string) string) string {
	if h := getenv("HOME"); h != "" {
		return h
	}
	h, _ := os.UserHomeDir()
	return h
}

// contextRetryDelay is how long the client waits after the server did not
// store an upload.
const contextRetryDelay = time.Hour

// contextRedactBudget bounds the time one Stop spends redacting rule files, so
// that a slow machine still has time to upload the ones it finished.
var contextRedactBudget = time.Second

// uploadContext sends the rule files that changed since the session's last
// upload, up to harness.MaxContextUploadBytes and contextRedactBudget per Stop.
func uploadContext(ctx context.Context, client *http.Client, st Settings, o Options, in *harness.Input, event string, info *harness.ClientInfo, state *sessionState) error {
	now := time.Now().UTC()
	if now.Before(state.ContextRetryAt) {
		return nil
	}
	snaps, hashes, red := collectContextSnapshots(info.Root, harness.ContextReadOptions{
		UserHome:          hookUserHome(o.Getenv),
		ClaudeConfigDir:   o.Getenv("CLAUDE_CONFIG_DIR"),
		IncludeUserClaude: st.CaptureUserRules,
	}, state.ContextHashes)
	if len(snaps) == 0 {
		return nil
	}
	body, err := json.Marshal(map[string]any{
		"session_id": in.SessionID, "cwd": in.Cwd, "hook_event_name": event,
		"quipu": &harness.ClientInfo{
			Client: info.Client, Root: info.Root, Repo: info.Repo, Branch: info.Branch, Commit: info.Commit,
			Transcript: true, ContextSnapshots: snaps, Redactions: dedupe(red),
		},
	})
	if err != nil {
		return err
	}
	rep, err := post(ctx, client, st, o.Harness, body)
	if err != nil {
		// Do not spend the time budget of every Stop on a failing upload.
		state.ContextRetryAt = now.Add(contextRetryDelay)
		return errors.Join(err, state.save())
	}
	if rep.ContextStored {
		if state.ContextHashes == nil {
			state.ContextHashes = map[string]string{}
		}
		for p, h := range hashes {
			state.ContextHashes[p] = h
		}
		state.ContextRetryAt = time.Time{}
	} else {
		state.ContextRetryAt = now.Add(contextRetryDelay)
	}
	return state.save()
}

// collectContextSnapshots returns the redacted rule files whose raw content
// differs from sent, with the raw hashes to remember once they are stored.
func collectContextSnapshots(repoRoot string, opts harness.ContextReadOptions, sent map[string]string) ([]harness.ContextSnapshot, map[string]string, []string) {
	var out []harness.ContextSnapshot
	var red []string
	hashes := map[string]string{}
	total, start := 0, time.Now()
	for _, s := range harness.ReadContextSnapshots(repoRoot, opts) {
		if len(out) > 0 && time.Since(start) >= contextRedactBudget {
			break // the rest follows on later Stops
		}
		raw := harness.SHA256Hex(s.Content)
		if sent[s.Path] == raw || total+len(s.Content) > harness.MaxContextUploadBytes {
			continue
		}
		total += len(s.Content)
		content, types := secrets.Redact(s.Content)
		red = append(red, types...)
		hashes[s.Path] = raw
		out = append(out, harness.ContextSnapshot{Path: s.Path, Kind: s.Kind, Hash: harness.SHA256Hex(content), Content: content})
	}
	return out, hashes, red
}

func resolveSkills(h harness.Name, repoRoot, cwd, userHome string, raw []harness.SkillEvent, red []string) ([]harness.SkillEvent, []string) {
	type lookupResult struct {
		hash  string
		found bool
	}
	cache := map[string]lookupResult{}
	var out []harness.SkillEvent
	for _, sk := range raw {
		name := harness.NormalizeSkillName(sk.Name)
		if !harness.ValidateSkillName(name) {
			continue
		}
		res, ok := cache[name]
		if !ok {
			res.hash, res.found = harness.LookupSkillFile(h, repoRoot, cwd, userHome, name)
			cache[name] = res
		}
		// Built-in slash commands (/clear, /model, ...) share the same
		// <command-name> wrapper; only record user commands that match a local
		// skill or command file.
		if sk.Trigger == "user" && !res.found {
			continue
		}
		if sk.Trigger != "user" && sk.Trigger != "agent" {
			continue
		}
		args, types := harness.CleanSkillArgs(sk.Args, secrets.Redact)
		red = append(red, types...)
		out = append(out, harness.SkillEvent{
			Name:         name,
			Trigger:      sk.Trigger,
			Args:         args,
			SnapshotHash: res.hash,
			At:           sk.At,
		})
	}
	return out, red
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
