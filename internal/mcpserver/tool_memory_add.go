package mcpserver

import (
	"context"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { RegisterTools("memory_add", registerMemoryAdd) }

// MemoryAddInput describes a new memory.
type MemoryAddInput struct {
	Content    string      `json:"content" jsonschema:"one short, self-contained statement that is still useful in future sessions (max 4000 characters, ideally under 1000); for decisions include the reason"`
	Kind       string      `json:"kind" jsonschema:"fact | preference | decision | procedure | note"`
	Mode       string      `json:"mode,omitempty" jsonschema:"pinned (injected at every session start), auto (injected when relevant; default) or manual (only found by search)"`
	Project    string      `json:"project,omitempty" jsonschema:"project id or name from project_list; omit to choose automatically from the repository/directory bindings"`
	Scope      *ScopeInput `json:"scope,omitempty"`
	Repo       string      `json:"repo,omitempty" jsonschema:"git remote of the current repository (e.g. the output of: git remote get-url origin); used to choose the project and recorded as provenance"`
	Cwd        string      `json:"cwd,omitempty" jsonschema:"absolute path of the current working directory; used to choose the project"`
	Branch     string      `json:"branch,omitempty" jsonschema:"current git branch, recorded as provenance"`
	Commit     string      `json:"commit,omitempty" jsonschema:"current git commit SHA, recorded as provenance"`
	SessionID  string      `json:"session_id,omitempty" jsonschema:"the harness session id, if known; links the memory to the session reported by Quipu hooks"`
	Reason     string      `json:"reason,omitempty" jsonschema:"why this is worth remembering (shown in the version history)"`
	Supersedes []string    `json:"supersedes,omitempty" jsonschema:"ids of existing memories this one replaces (they stop being injected once this memory is active); replacing a human-confirmed memory always goes to review"`
}

func registerMemoryAdd(s *mcp.Server, a *app.App) {
	AddTool(s, a, &mcp.Tool{
		Name:  "memory_add",
		Title: "Add a memory",
		Description: `Save one durable piece of knowledge for future sessions: a project fact, a user preference, a decision with its reason, or a procedure.

Write a single self-contained statement ("Migrations must be verified on MySQL 8 because production runs 8.0"). Do not store temporary task state, code snippets, or secrets.

Project choice when "project" is omitted: a writable project bound to the current repository (pass "repo") or directory (pass "cwd"); otherwise your only writable project; otherwise your only writable project without bindings. If that is ambiguous the call fails and lists the candidates; call again with "project".

If an identical memory already exists, nothing is written and status is "duplicate"; use memory_update to change it. When the new memory replaces outdated ones, pass their ids in "supersedes": they are no longer injected once it is active. Projects may require review of agent writes, in which case status is "pending_review". Requires write permission.`,
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptrFalse(), IdempotentHint: false},
	}, func(ctx context.Context, p *domain.Principal, in MemoryAddInput) (MemoryWriteOutput, error) {
		if strings.TrimSpace(in.Content) == "" {
			return MemoryWriteOutput{}, domain.Invalidf("content is required")
		}
		kind := domain.MemoryKind(strings.ToLower(strings.TrimSpace(in.Kind)))
		if !kind.Valid() {
			return MemoryWriteOutput{}, domain.Invalidf("kind %q: want fact, preference, decision, procedure or note", in.Kind)
		}
		wc, src := workContext(ctx, a, p, WorkArgs{Repo: in.Repo, Cwd: in.Cwd, Branch: in.Branch, Commit: in.Commit, SessionID: in.SessionID})
		ref := &projectRef{}
		if strings.TrimSpace(in.Project) != "" {
			pa, err := a.Projects.Find(ctx, p, strings.TrimSpace(in.Project))
			if err != nil {
				return MemoryWriteOutput{}, err
			}
			ref.ID, ref.Name = pa.Project.ID, pa.Project.Name
		} else {
			t, err := a.Projects.ResolveWriteTarget(ctx, p, wc)
			if err != nil {
				return MemoryWriteOutput{}, err
			}
			ref.ID, ref.Name, ref.Reason = t.Access.Project.ID, t.Access.Project.Name, t.Reason
		}
		if dup, err := a.Memories.FindDuplicate(ctx, p, ref.ID, in.Content); err != nil {
			return MemoryWriteOutput{}, err
		} else if dup != nil {
			return MemoryWriteOutput{Status: statusDuplicate, Memory: memoryView(dup), Project: ref,
				Message: "An identical memory already exists (id " + dup.ID + "); nothing was written. Use memory_update to change it."}, nil
		}
		var scope domain.Scope
		if sc := in.Scope.domain(); sc != nil {
			scope = *sc
		}
		res, err := a.Memories.Create(ctx, p, service.CreateMemoryInput{
			ProjectID: ref.ID, Content: in.Content, Kind: kind,
			Mode: domain.MemoryMode(strings.ToLower(strings.TrimSpace(in.Mode))), Scope: scope, Source: src, Reason: in.Reason,
			Supersedes: in.Supersedes,
		})
		if err != nil {
			return MemoryWriteOutput{}, err
		}
		out := writeOutput(res, statusCreated, "Memory "+res.Memory.ID+" saved in project "+ref.Name+".")
		if res.Queued() {
			out.Message = "Memory " + res.Memory.ID + " was saved as pending: project " + ref.Name +
				" requires a person to approve agent writes (review " + res.Review.ID + ")."
			if len(res.PoisonFlags) > 0 {
				out.Message = "Memory " + res.Memory.ID + " was saved as pending human review (review " + res.Review.ID +
					") due to suspected poisoning patterns."
			} else if len(in.Supersedes) > 0 {
				out.Message = "Memory " + res.Memory.ID + " was saved as pending (review " + res.Review.ID +
					"); the memories it supersedes stay in use until a person approves it."
			}
			out.Redacted = nil
			out.PoisonFlags = nil
			out = withPoisonNote(withRedactionNote(out, res), res)
		}
		out.Project = ref
		return out, nil
	})
}

func ptrFalse() *bool { b := false; return &b }
