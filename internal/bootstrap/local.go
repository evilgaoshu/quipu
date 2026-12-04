package bootstrap

import (
	"context"
	"errors"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/capture"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// LocalBackend implements Backend directly against the local Quipu database
// (*app.App), acting as Principal (typically the local admin user).
type LocalBackend struct {
	App       *app.App
	Principal *domain.Principal
}

// Name identifies this backend in reports.
func (b *LocalBackend) Name() string { return "local" }

// ListProjects lists the projects accessible to Principal.
func (b *LocalBackend) ListProjects(ctx context.Context) ([]ProjectAccess, error) {
	list, err := b.App.Projects.List(ctx, b.Principal)
	if err != nil {
		return nil, err
	}
	out := make([]ProjectAccess, 0, len(list))
	for _, pa := range list {
		out = append(out, ProjectAccess{
			Project:   pa.Project,
			Perms:     pa.Perms,
			CanManage: pa.CanManage,
		})
	}
	return out, nil
}

// ExistingHashes scans non-deleted memories in projectID to build the content
// hash deduplication map.
func (b *LocalBackend) ExistingHashes(ctx context.Context, projectID string) (map[string]string, error) {
	hashes := map[string]string{}
	f := store.MemoryFilter{
		ProjectIDs: []string{projectID},
		Statuses:   []domain.MemoryStatus{domain.StatusActive, domain.StatusPending, domain.StatusArchived},
		Limit:      500,
	}
	for {
		rows, err := b.App.Store.ListMemories(ctx, f)
		if err != nil {
			return nil, err
		}
		for _, m := range rows {
			h := m.ContentHash
			if h == "" {
				h = domain.ContentHash(m.Content)
			}
			if _, exists := hashes[h]; !exists {
				hashes[h] = m.ID
			}
		}
		if len(rows) < f.Limit {
			break
		}
		last := rows[len(rows)-1]
		f.UpdatedBefore, f.BeforeID = last.UpdatedAt, last.ID
	}
	return hashes, nil
}

// CreateMemory writes one candidate memory through MemoryService (which enforces
// permissions, secret redaction, versioning, audit logging, and index hooks).
func (b *LocalBackend) CreateMemory(ctx context.Context, projectID string, cand Candidate) (CreateResult, error) {
	res, err := b.App.Memories.Create(ctx, b.Principal, service.CreateMemoryInput{
		ProjectID: projectID,
		Content:   cand.Content,
		Kind:      cand.Kind,
		Mode:      cand.Mode,
		Scope:     cand.Scope,
		Source:    cand.Source,
		Reason:    "bootstrapped from " + cand.File,
	})
	if err != nil {
		return CreateResult{}, err
	}
	out := CreateResult{
		QueuedReview: res.Queued(),
		Redactions:   res.Redacted,
	}
	if res.Memory != nil {
		out.MemoryID = res.Memory.ID
	}
	if res.Review != nil {
		out.ReviewID = res.Review.ID
	}
	return out, nil
}

// CaptureSession stores a redacted local session transcript via the local
// capture service if an active harness agent exists; fails clean otherwise.
func (b *LocalBackend) CaptureSession(ctx context.Context, rc RepoContext, sess DiscoveredSession) (SessionResult, error) {
	res := SessionResult{
		Harness:    string(sess.Harness),
		ExternalID: sess.ExternalID,
		File:       sess.DisplayPath,
		Messages:   sess.MsgCount,
		Redactions: sess.Redactions,
	}
	if b.App.Capture == nil {
		res.Status = SessionSkipped
		res.Detail = "capture service unavailable"
		return res, nil
	}
	agentP, err := b.findAgentPrincipal(ctx, sess.Harness)
	if err != nil {
		res.Status = SessionSkipped
		res.Detail = err.Error()
		return res, nil
	}
	cwd := sess.Cwd
	if cwd == "" {
		cwd = rc.BaseDir
	}
	hs, err := b.App.Capture.Touch(ctx, agentP, capture.TouchInput{
		Harness:    sess.Harness,
		ExternalID: sess.ExternalID,
		Repo:       rc.Repo,
		Branch:     rc.Branch,
		Commit:     rc.Commit,
		Cwd:        cwd,
		Root:       rc.BaseDir,
	})
	if err != nil {
		return res, err
	}
	res.SessionID = hs.ID
	appended, err := b.App.Capture.Append(ctx, hs, capture.Fragment{
		Messages:        sess.Messages,
		OffsetFrom:      0,
		OffsetTo:        sess.OffsetTo,
		TranscriptStats: sess.Stats,
	})
	if err != nil {
		return res, err
	}
	res.Appended = appended
	if err := b.App.Capture.End(ctx, hs); err != nil {
		return res, err
	}
	queued, clientPending, err := b.App.Capture.MaybeExtractMode(ctx, hs, harness.SessionEnd)
	if err != nil {
		return res, err
	}
	switch {
	case queued:
		res.Status = SessionQueued
		res.Detail = "queued for server extraction"
	case clientPending:
		res.Status = SessionClientPending
		res.Detail = "queued for client extraction"
	case appended > 0:
		res.Status = SessionCaptured
		res.Detail = "captured (no extractor enabled)"
	default:
		res.Status = SessionSkipped
		res.Detail = "already captured or auto-capture disabled"
	}
	return res, nil
}

func (b *LocalBackend) findAgentPrincipal(ctx context.Context, h harness.Name) (*domain.Principal, error) {
	agents, err := b.App.Agents.List(ctx, b.Principal)
	if err != nil {
		return nil, err
	}
	var fallback *domain.Agent
	for _, ag := range agents {
		if ag.DisabledAt != nil {
			continue
		}
		if ag.Harness == string(h) {
			return &domain.Principal{
				Type:      domain.ActorAgent,
				UserID:    ag.UserID,
				AgentID:   ag.ID,
				AgentName: ag.Name,
			}, nil
		}
		if fallback == nil {
			fallback = ag
		}
	}
	if fallback != nil {
		return &domain.Principal{
			Type:      domain.ActorAgent,
			UserID:    fallback.UserID,
			AgentID:   fallback.ID,
			AgentName: fallback.Name,
		}, nil
	}
	return nil, errors.New("no agent registered yet; run `quipu install <harness>` first to enable session capture")
}
