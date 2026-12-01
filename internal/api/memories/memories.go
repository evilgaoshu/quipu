// Package memories serves memory CRUD under /v1/projects/{id}/memories and
// /v1/memories/{id}: listing with filters and keyset pagination, create,
// update (with optimistic concurrency), archive, soft and hard delete,
// versions, restore and confirm.
//
// Changes that the trust rules turn into review items (an agent editing a
// trust=human memory, or a write under agent_write_review) answer
// 202 Accepted with {"memory": <unchanged or pending>, "review": {...}}.
package memories

import (
	"net/http"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("memories", Register) }

// SourceRequest is caller-supplied provenance.
type SourceRequest struct {
	Harness string `json:"harness,omitempty"`
	Repo    string `json:"repo,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Commit  string `json:"commit,omitempty"`
	Cwd     string `json:"cwd,omitempty"`
	Excerpt string `json:"excerpt,omitempty"`
}

// CreateRequest is the body of POST /v1/projects/{id}/memories.
type CreateRequest struct {
	Content   string            `json:"content"`
	Kind      domain.MemoryKind `json:"kind"`
	Mode      domain.MemoryMode `json:"mode,omitempty"`
	Scope     domain.Scope      `json:"scope"`
	Source    SourceRequest     `json:"source"`
	ExpiresAt *time.Time        `json:"expires_at,omitempty"`
	Reason    string            `json:"reason,omitempty"`
	// Supersedes lists memories the new one replaces (relation supersedes).
	Supersedes []string `json:"supersedes,omitempty"`
}

// UpdateRequest is the body of PATCH /v1/memories/{id}.
type UpdateRequest struct {
	Content         *string            `json:"content,omitempty"`
	Kind            *domain.MemoryKind `json:"kind,omitempty"`
	Mode            *domain.MemoryMode `json:"mode,omitempty"`
	Scope           *domain.Scope      `json:"scope,omitempty"`
	Reason          string             `json:"reason,omitempty"`
	ExpectedVersion int                `json:"expected_version,omitempty"`
}

// ReasonRequest is the body of archive, delete and confirm.
type ReasonRequest struct {
	Reason string `json:"reason,omitempty"`
}

// RestoreRequest is the body of POST /v1/memories/{id}/restore.
type RestoreRequest struct {
	Version int    `json:"version"`
	Reason  string `json:"reason,omitempty"`
}

// VersionView is a version with the actor's display name.
type VersionView struct {
	*domain.MemoryVersion
	// ActorName is the username or agent name of the actor, when known.
	ActorName string `json:"actor_name,omitempty"`
}

// VersionsResponse is the body of GET /v1/memories/{id}/versions.
type VersionsResponse struct {
	Items []VersionView `json:"items"`
}

// reason returns the reason from the body, falling back to ?reason=.
func reason(req *http.Request, body string) string {
	if strings.TrimSpace(body) != "" {
		return body
	}
	return req.URL.Query().Get("reason")
}

// QueuedResponse is the 202 body when a change went to review.
type QueuedResponse struct {
	Memory *domain.Memory `json:"memory"`
	Review *domain.Review `json:"review"`
}

func writeResult(w http.ResponseWriter, ok int, res *service.MutationResult) {
	if len(res.Redacted) > 0 {
		// The stored memory carries "redactions"; the header makes the
		// event visible to clients that only check status codes.
		w.Header().Set("X-Quipu-Redacted", strings.Join(res.Redacted, ","))
	}
	if len(res.PoisonFlags) > 0 {
		w.Header().Set("X-Quipu-Poison-Flags", strings.Join(res.PoisonFlags, ","))
	}
	if res.Queued() {
		api.WriteJSON(w, http.StatusAccepted, QueuedResponse{Memory: res.Memory, Review: res.Review})
		return
	}
	api.WriteJSON(w, ok, res.Memory)
}

// listInput parses the list query: kind, mode, trust, status (default
// active; "all" for every status), q, limit, cursor. projectIDs empty means
// every readable project.
func listInput(req *http.Request, projectIDs ...string) (service.ListMemoriesInput, error) {
	in := service.ListMemoriesInput{
		ProjectIDs: projectIDs,
		Trust:      domain.Trust(req.URL.Query().Get("trust")),
		Query:      req.URL.Query().Get("q"),
		Cursor:     req.URL.Query().Get("cursor"),
	}
	for _, k := range api.QueryList(req, "kind") {
		in.Kinds = append(in.Kinds, domain.MemoryKind(k))
	}
	for _, m := range api.QueryList(req, "mode") {
		in.Modes = append(in.Modes, domain.MemoryMode(m))
	}
	for _, s := range api.QueryList(req, "status") {
		if s == "all" {
			in.Statuses = []domain.MemoryStatus{domain.StatusActive, domain.StatusPending, domain.StatusArchived, domain.StatusDeleted}
			break
		}
		in.Statuses = append(in.Statuses, domain.MemoryStatus(s))
	}
	switch v := strings.TrimSpace(req.URL.Query().Get("stale")); v {
	case "":
	case "true", "1":
		t := true
		in.Stale = &t
	case "false", "0":
		f := false
		in.Stale = &f
	default:
		return in, domain.InvalidFieldf("stale", "stale must be true or false")
	}
	in.IDs = api.QueryList(req, "ids")
	if len(in.IDs) > 0 && len(in.Statuses) == 0 {
		// A batch lookup by id returns the memories whatever their status
		// (agents never see deleted ones).
		in.Statuses = []domain.MemoryStatus{domain.StatusActive, domain.StatusPending, domain.StatusArchived, domain.StatusDeleted}
	}
	limit, err := api.QueryInt(req, "limit", 0)
	if err != nil {
		return in, err
	}
	in.Limit = limit
	if len(in.IDs) > 0 && in.Limit == 0 {
		in.Limit = len(in.IDs)
	}
	return in, nil
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	principal := func(req *http.Request) *domain.Principal { return api.PrincipalFrom(req.Context()) }

	r.Handle("GET /v1/projects/{id}/memories", func(w http.ResponseWriter, req *http.Request) error {
		pid := req.PathValue("id")
		// Resolve the project first so unknown ids are a clean 404.
		if _, err := a.Projects.Get(req.Context(), principal(req), pid); err != nil {
			return err
		}
		in, err := listInput(req, pid)
		if err != nil {
			return err
		}
		page, err := a.Memories.ListPage(req.Context(), principal(req), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, page)
		return nil
	})

	// Memories across projects: ?project_id=a,b (default: every readable
	// project) with the same filters and pagination as the per-project list.
	r.Handle("GET /v1/memories", func(w http.ResponseWriter, req *http.Request) error {
		in, err := listInput(req, api.QueryList(req, "project_id")...)
		if err != nil {
			return err
		}
		page, err := a.Memories.ListPage(req.Context(), principal(req), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, page)
		return nil
	})

	r.Handle("POST /v1/projects/{id}/memories", func(w http.ResponseWriter, req *http.Request) error {
		var in CreateRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Memories.Create(req.Context(), principal(req), service.CreateMemoryInput{
			ProjectID: req.PathValue("id"), Content: in.Content, Kind: in.Kind, Mode: in.Mode, Scope: in.Scope,
			Source: domain.Source{Harness: strings.TrimSpace(in.Source.Harness), Repo: in.Source.Repo,
				Branch: in.Source.Branch, Commit: in.Source.Commit, Cwd: in.Source.Cwd, Excerpt: in.Source.Excerpt},
			ExpiresAt: in.ExpiresAt, Reason: in.Reason, Supersedes: in.Supersedes,
		})
		if err != nil {
			return err
		}
		writeResult(w, http.StatusCreated, res)
		return nil
	})

	r.Handle("GET /v1/memories/{id}", func(w http.ResponseWriter, req *http.Request) error {
		m, err := a.Memories.Get(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, m)
		return nil
	})

	r.Handle("PATCH /v1/memories/{id}", func(w http.ResponseWriter, req *http.Request) error {
		var in UpdateRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Memories.Update(req.Context(), principal(req), req.PathValue("id"), service.UpdateMemoryInput{
			Content: in.Content, Kind: in.Kind, Mode: in.Mode, Scope: in.Scope,
			ExpectedVersion: in.ExpectedVersion, Reason: in.Reason,
		})
		if err != nil {
			return err
		}
		writeResult(w, http.StatusOK, res)
		return nil
	})

	r.Handle("POST /v1/memories/{id}/archive", func(w http.ResponseWriter, req *http.Request) error {
		var in ReasonRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Memories.Archive(req.Context(), principal(req), req.PathValue("id"), reason(req, in.Reason))
		if err != nil {
			return err
		}
		writeResult(w, http.StatusOK, res)
		return nil
	})

	// Soft delete (delete permission); undo with restore {"version": 0}.
	r.Handle("POST /v1/memories/{id}/delete", func(w http.ResponseWriter, req *http.Request) error {
		var in ReasonRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Memories.Delete(req.Context(), principal(req), req.PathValue("id"), reason(req, in.Reason))
		if err != nil {
			return err
		}
		writeResult(w, http.StatusOK, res)
		return nil
	})

	// Hard delete: users only; removes versions and reviews too. The reason
	// goes in the body like everywhere else ({"reason"}); ?reason= is kept
	// for compatibility.
	r.Handle("DELETE /v1/memories/{id}", func(w http.ResponseWriter, req *http.Request) error {
		var in ReasonRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		if err := a.Memories.Purge(req.Context(), principal(req), req.PathValue("id"), reason(req, in.Reason)); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	r.Handle("GET /v1/memories/{id}/versions", func(w http.ResponseWriter, req *http.Request) error {
		vs, err := a.Memories.Versions(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		actors := make([]domain.Actor, 0, len(vs))
		for _, v := range vs {
			actors = append(actors, v.Actor)
		}
		names, err := a.Users.ActorNames(req.Context(), actors)
		if err != nil {
			return err
		}
		out := make([]VersionView, 0, len(vs))
		for i := len(vs) - 1; i >= 0; i-- {
			out = append(out, VersionView{MemoryVersion: vs[i], ActorName: names[vs[i].Actor]})
		}
		api.WriteJSON(w, http.StatusOK, VersionsResponse{Items: out})
		return nil
	})

	r.Handle("POST /v1/memories/{id}/restore", func(w http.ResponseWriter, req *http.Request) error {
		var in RestoreRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if in.Version < 0 {
			return domain.Invalidf("version must be >= 0")
		}
		res, err := a.Memories.Restore(req.Context(), principal(req), req.PathValue("id"), in.Version, in.Reason)
		if err != nil {
			return err
		}
		writeResult(w, http.StatusOK, res)
		return nil
	})

	// Undo an archive (restore {"version":0} only undoes soft deletes).
	r.Handle("POST /v1/memories/{id}/unarchive", func(w http.ResponseWriter, req *http.Request) error {
		var in ReasonRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Memories.Unarchive(req.Context(), principal(req), req.PathValue("id"), reason(req, in.Reason))
		if err != nil {
			return err
		}
		writeResult(w, http.StatusOK, res)
		return nil
	})

	// Copy a memory into a team project (users only; agents propose with
	// memory_add instead).
	r.Handle("POST /v1/memories/{id}/promote", func(w http.ResponseWriter, req *http.Request) error {
		var in service.PromoteInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Memories.Promote(req.Context(), principal(req), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusCreated, res)
		return nil
	})

	r.Handle("POST /v1/memories/{id}/confirm", func(w http.ResponseWriter, req *http.Request) error {
		var in ReasonRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		m, err := a.Memories.Confirm(req.Context(), principal(req), req.PathValue("id"), in.Reason)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, m)
		return nil
	})
}
