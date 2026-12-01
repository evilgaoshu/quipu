package mcpserver

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

type callMetaKey struct{}

func withCallMeta(ctx context.Context, meta map[string]any) context.Context {
	if len(meta) == 0 {
		return ctx
	}
	return context.WithValue(ctx, callMetaKey{}, meta)
}

// CallMeta returns the _meta object of the current tools/call request.
func CallMeta(ctx context.Context) map[string]any {
	m, _ := ctx.Value(callMetaKey{}).(map[string]any)
	return m
}

// metaString looks up a string under any of keys, also inside nested
// objects such as Codex's "x-codex-turn-metadata" (which may arrive as an
// object or as a JSON-encoded string).
func metaString(meta map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := meta[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	for _, nested := range []string{"x-codex-turn-metadata", "quipu"} {
		var inner map[string]any
		switch v := meta[nested].(type) {
		case map[string]any:
			inner = v
		case string:
			_ = json.Unmarshal([]byte(v), &inner)
		}
		if inner != nil {
			if s := metaString(inner, keys...); s != "" {
				return s
			}
		}
	}
	return ""
}

// WorkArgs are the optional tool arguments that describe where the agent is
// working.
type WorkArgs struct {
	Repo      string
	Cwd       string
	Branch    string
	Commit    string
	SessionID string
}

// workContext combines tool arguments, the call's _meta and the harness
// session recorded by the hooks into a work context and provenance.
// Explicit arguments win over _meta, which wins over the recorded session.
func workContext(ctx context.Context, a *app.App, p *domain.Principal, args WorkArgs) (service.WorkContext, domain.Source) {
	meta := CallMeta(ctx)
	pick := func(arg string, keys ...string) string {
		if s := strings.TrimSpace(arg); s != "" {
			return s
		}
		return metaString(meta, keys...)
	}
	src := domain.Source{
		Repo:   pick(args.Repo, "quipu/repo", "repo"),
		Cwd:    pick(args.Cwd, "quipu/cwd", "cwd"),
		Branch: pick(args.Branch, "quipu/branch", "branch"),
		Commit: pick(args.Commit, "quipu/commit", "commit"),
	}
	ext := pick(args.SessionID, "quipu/session_id", "session_id", "sessionId")
	if ext != "" && p.IsAgent() {
		if h, err := a.Agents.SessionContext(ctx, p, ext); err == nil && h != nil {
			src.SessionID, src.Harness = h.ID, h.Harness
			if src.Repo == "" {
				src.Repo = h.Repo
			}
			if src.Cwd == "" {
				src.Cwd = h.Cwd
			}
			if src.Branch == "" {
				src.Branch = h.Branch
			}
			if src.Commit == "" {
				src.Commit = h.Commit
			}
		}
	}
	return service.WorkContext{Repo: src.Repo, Cwd: src.Cwd}, src
}

// projectRef is how a tool names a project.
type projectRef struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason,omitempty" jsonschema:"why this project was chosen when none was given"`
}
