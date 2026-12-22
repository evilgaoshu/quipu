// Package hooks serves the harness hook endpoint and the session views:
//
//	POST /v1/hooks/{harness}     hook events (claude-code | codex | gemini-cli)
//	GET  /v1/sessions            harness sessions of the caller's agents
//	GET  /v1/sessions/{id}       one session: event counts, injections, extraction runs
//	GET  /v1/injections          injection log (?session_id=)
//
// The hook endpoint accepts the harness's own hook input JSON unchanged, so
// Claude Code can POST to it directly with a `type: http` hook, and the
// same JSON enriched by `quipu hook` (field "quipu": git remote, branch and
// the redacted transcript increment). Dispatch is by hook_event_name.
package hooks

import (
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/capture"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/inject"
	"github.com/evilgaoshu/quipu/internal/rulesync"
	"github.com/evilgaoshu/quipu/internal/store"
)

func init() { api.RegisterModule("hooks", Register) }

// MaxHookBody bounds a hook request (transcript increments included).
const MaxHookBody = 4 << 20

// ClientResponse is the reply to `quipu hook` (requests carrying the
// "quipu" field or ?client=1). Output is the JSON to print for the harness
// (null: print nothing).
type ClientResponse struct {
	Output          json.RawMessage `json:"output"`
	SessionID       string          `json:"session_id"`
	LastEventOffset int64           `json:"last_event_offset"`
	Appended        int             `json:"appended"`
	ExtractQueued   bool            `json:"extract_queued"`
	// ExtractClientPending is true when the server expects the client's local
	// harness to run extraction for this session (Experimental, may change in 1.x).
	ExtractClientPending bool `json:"extract_client_pending,omitempty"`
	// ContextStored is true when the request's rule file snapshots were stored
	// (Experimental, may change in 1.x).
	ContextStored bool  `json:"context_stored,omitempty"`
	Injected      int   `json:"injected"`
	ServerMS      int64 `json:"server_ms"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	r.Handle("POST /v1/hooks/{harness}", func(w http.ResponseWriter, req *http.Request) error {
		return handleHook(a, w, req)
	})
	registerSessions(r, a)
	registerExtract(r, a)
}

func handleHook(a *app.App, w http.ResponseWriter, req *http.Request) error {
	start := time.Now()
	ctx := req.Context()
	h, err := harness.Parse(req.PathValue("harness"))
	if err != nil {
		return domain.Invalidf("%v", err)
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, req.Body, MaxHookBody))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return api.Errorf(http.StatusRequestEntityTooLarge, api.CodePayloadTooLarge, "hook body exceeds %d bytes", MaxHookBody)
		}
		if api.IsReadTimeout(err) {
			return err // 408 request_timeout
		}
		return api.Errorf(http.StatusBadRequest, api.CodeInvalidJSON, "read body: %v", err)
	}
	in, err := harness.ParseInput(body)
	if err != nil {
		return api.Errorf(http.StatusBadRequest, api.CodeInvalidJSON, "%v", err)
	}
	clientMode := in.Quipu != nil || req.URL.Query().Get("client") != ""
	contextStored := false
	reply := func(output []byte, sess *store.HarnessSession, appended int, queued, clientPending bool, injected int) error {
		if clientMode {
			resp := ClientResponse{Output: json.RawMessage("null"), Appended: appended, ExtractQueued: queued,
				ExtractClientPending: clientPending, Injected: injected, ContextStored: contextStored, ServerMS: time.Since(start).Milliseconds()}
			if len(output) > 0 {
				resp.Output = output
			}
			if sess != nil {
				resp.SessionID, resp.LastEventOffset = sess.ID, sess.LastEventOffset
			}
			api.WriteJSON(w, http.StatusOK, resp)
			return nil
		}
		if len(output) == 0 {
			output = []byte("{}")
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(output)
		return nil
	}
	kind, ok := harness.KindOf(h, in.HookEventName)
	if !ok {
		return reply(nil, nil, 0, false, false, 0) // an event Quipu does not use
	}
	p := api.PrincipalFrom(ctx)
	log := api.LoggerFrom(ctx)

	ti := capture.TouchInput{Harness: h, ExternalID: in.SessionID, Cwd: in.Cwd, Model: in.Model}
	if in.Quipu != nil {
		ti.Repo, ti.Branch, ti.Commit, ti.Root = in.Quipu.Repo, in.Quipu.Branch, in.Quipu.Commit, in.Quipu.Root
	}
	if ti.Repo == "" && in.Cwd != "" && fromLoopback(req) {
		// A local server can read the repository itself (http hooks carry
		// only cwd).
		if gi, ok := harness.ReadGit(in.Cwd); ok {
			ti.Repo, ti.Root = gi.Remote, gi.Root
			if ti.Branch == "" {
				ti.Branch = gi.Branch
			}
			if ti.Commit == "" {
				ti.Commit = gi.Commit
			}
		}
	}
	sess, err := a.Capture.Touch(ctx, p, ti)
	if err != nil {
		return err
	}
	event := in.HookEventName
	if _, internal := harness.KindOf("", event); internal && harness.Kind(event) == kind {
		event = harness.HookEventName(h, kind)
	}
	var ruleIDs []string
	if in.Quipu != nil {
		ruleIDs = in.Quipu.RuleMemoryIDs
	} else if kind.Injects() && in.Cwd != "" && fromLoopback(req) {
		// Local http hooks do not run the hook client; read repo rule files
		// directly on loopback only.
		ruleIDs = rulesync.ReadRepoRuleMemoryIDs(ti.Root, in.Cwd)
	}
	switch kind {
	case harness.SessionStart:
		res, err := a.Inject.SessionStart(ctx, p, sess, inject.WithRuleMemoryIDs(ruleIDs))
		if err != nil {
			// Fail open: never break the harness because injection failed.
			log.Error("hooks: session-start injection failed", "err", err)
			return reply(nil, sess, 0, false, false, 0)
		}
		if res.Text == "" {
			return reply(nil, sess, 0, false, false, 0)
		}
		return reply(harness.InjectOutput(h, event, res.Text), sess, 0, false, false, len(res.Items))
	case harness.Prompt:
		if err := a.Capture.RememberPrompt(ctx, sess, in.Prompt); err != nil {
			log.Warn("hooks: remember prompt", "err", err)
		}
		res, err := a.Inject.Prompt(ctx, p, sess, in.Prompt, inject.WithRuleMemoryIDs(ruleIDs))
		if err != nil {
			log.Error("hooks: prompt injection failed", "err", err)
			return reply(nil, sess, 0, false, false, 0)
		}
		if res.Text == "" {
			return reply(nil, sess, 0, false, false, 0)
		}
		return reply(harness.InjectOutput(h, event, res.Text), sess, 0, false, false, len(res.Items))
	default: // turn-end, pre-compact, session-end
		if q := in.Quipu; kind == harness.TurnEnd && q != nil && len(q.ContextSnapshots) > 0 {
			contextStored, err = a.Capture.RecordContext(ctx, p.UserID, sess, q.ContextSnapshots)
			if err != nil {
				log.Warn("hooks: record context snapshots", "err", err)
			}
			if q.Transcript && len(q.Messages) == 0 && len(q.Skills) == 0 && q.OffsetTo == 0 {
				// The client's separate snapshot upload, not another turn.
				return reply(nil, sess, 0, false, false, 0)
			}
		}
		frag := a.Capture.TurnFragment(ctx, sess, in)
		n, err := a.Capture.Append(ctx, sess, frag)
		if err != nil {
			return err
		}
		if kind == harness.SessionEnd {
			if err := a.Capture.End(ctx, sess); err != nil {
				return err
			}
		}
		queued, clientPending, err := a.Capture.MaybeExtractMode(ctx, sess, kind)
		if err != nil {
			log.Warn("hooks: queue extraction", "err", err)
		}
		return reply(nil, sess, n, queued, clientPending, 0)
	}
}

// fromLoopback reports whether the request comes from a process on the
// server's own machine. Requests relayed by a reverse proxy on the same host
// also arrive from loopback, so any forwarding header disqualifies them:
// otherwise a remote client could make the server read .git directories of
// arbitrary paths on the host.
func fromLoopback(r *http.Request) bool {
	for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Forwarded-Host", "X-Forwarded-Proto", "X-Real-Ip"} {
		if r.Header.Get(h) != "" {
			return false
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
