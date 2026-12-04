package bootstrap

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
)

// RemoteBackend implements Backend against a Quipu HTTP server using an API key
// from client.toml, QUIPU_API_KEY, or CLI flags.
type RemoteBackend struct {
	BaseURL    string
	APIKey     string
	Profile    string
	HTTPClient *http.Client
}

// Name identifies this backend in reports.
func (b *RemoteBackend) Name() string { return "remote" }

func (b *RemoteBackend) httpClient() *http.Client {
	if b.HTTPClient != nil {
		return b.HTTPClient
	}
	return &http.Client{Timeout: 20 * time.Second}
}

func (b *RemoteBackend) doJSON(ctx context.Context, method, reqPath string, reqBody any) (int, http.Header, []byte, error) {
	base := strings.TrimRight(strings.TrimSpace(b.BaseURL), "/")
	if base == "" {
		return 0, nil, nil, errors.New("no server URL configured")
	}
	var body io.Reader
	if reqBody != nil {
		raw, err := json.Marshal(reqBody)
		if err != nil {
			return 0, nil, nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+reqPath, body)
	if err != nil {
		return 0, nil, nil, err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.APIKey)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "quipu-cli/"+buildinfo.Get().Version)
	resp, err := b.httpClient().Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return resp.StatusCode, resp.Header, nil, err
	}
	if resp.StatusCode >= 400 {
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
		err := fmt.Errorf("%s %s: %s: %s", method, reqPath, resp.Status, domain.TruncateRunes(msg, 300))
		if resp.StatusCode == http.StatusUnauthorized && b.Profile != "" {
			err = fmt.Errorf("%w (profile %q: run `quipu login %s --profile %s` again)", err, b.Profile, base, b.Profile)
		}
		return resp.StatusCode, resp.Header, data, err
	}
	return resp.StatusCode, resp.Header, data, nil
}

// ListProjects fetches GET /v1/projects.
func (b *RemoteBackend) ListProjects(ctx context.Context) ([]ProjectAccess, error) {
	_, _, data, err := b.doJSON(ctx, http.MethodGet, "/v1/projects", nil)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Items []ProjectAccess `json:"items"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("decode /v1/projects: %w", err)
	}
	return resp.Items, nil
}

// ExistingHashes pages GET /v1/projects/{id}/memories for non-deleted statuses.
func (b *RemoteBackend) ExistingHashes(ctx context.Context, projectID string) (map[string]string, error) {
	hashes := map[string]string{}
	cursor := ""
	for page := 0; page < 1000; page++ {
		q := url.Values{}
		q.Set("status", strings.Join([]string{
			string(domain.StatusActive),
			string(domain.StatusPending),
			string(domain.StatusArchived),
		}, ","))
		q.Set("limit", "200")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		_, _, data, err := b.doJSON(ctx, http.MethodGet, "/v1/projects/"+url.PathEscape(projectID)+"/memories?"+q.Encode(), nil)
		if err != nil {
			return nil, err
		}
		var resp struct {
			Items      []*domain.Memory `json:"items"`
			NextCursor string           `json:"next_cursor"`
		}
		if err := json.Unmarshal(data, &resp); err != nil {
			return nil, fmt.Errorf("decode memories list: %w", err)
		}
		for _, m := range resp.Items {
			h := m.ContentHash
			if h == "" {
				h = domain.ContentHash(m.Content)
			}
			if _, exists := hashes[h]; !exists {
				hashes[h] = m.ID
			}
		}
		if resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return hashes, nil
}

// CreateMemory sends POST /v1/projects/{id}/memories.
func (b *RemoteBackend) CreateMemory(ctx context.Context, projectID string, cand Candidate) (CreateResult, error) {
	body := map[string]any{
		"content": cand.Content,
		"kind":    cand.Kind,
		"mode":    cand.Mode,
		"scope":   cand.Scope,
		"source": map[string]any{
			"harness": cand.Source.Harness,
			"repo":    cand.Source.Repo,
			"branch":  cand.Source.Branch,
			"commit":  cand.Source.Commit,
			"cwd":     cand.Source.Cwd,
			"excerpt": cand.Source.Excerpt,
		},
		"reason": "bootstrapped from " + cand.File,
	}
	code, hdr, data, err := b.doJSON(ctx, http.MethodPost, "/v1/projects/"+url.PathEscape(projectID)+"/memories", body)
	if err != nil {
		return CreateResult{}, err
	}
	var out CreateResult
	if red := strings.TrimSpace(hdr.Get("X-Quipu-Redacted")); red != "" {
		for _, part := range strings.Split(red, ",") {
			if p := strings.TrimSpace(part); p != "" {
				out.Redactions = append(out.Redactions, p)
			}
		}
	}
	if code == http.StatusAccepted {
		var queued struct {
			Memory *domain.Memory `json:"memory"`
			Review *domain.Review `json:"review"`
		}
		if err := json.Unmarshal(data, &queued); err != nil {
			return CreateResult{}, fmt.Errorf("decode review response: %w", err)
		}
		out.QueuedReview = true
		if queued.Memory != nil {
			out.MemoryID = queued.Memory.ID
		}
		if queued.Review != nil {
			out.ReviewID = queued.Review.ID
		}
		return out, nil
	}
	var created domain.Memory
	if err := json.Unmarshal(data, &created); err != nil {
		return CreateResult{}, fmt.Errorf("decode created memory: %w", err)
	}
	out.MemoryID = created.ID
	if len(created.Redactions) > 0 {
		out.Redactions = mergeRedactions(out.Redactions, created.Redactions)
	}
	return out, nil
}

// CaptureSession submits a sanitized SessionEnd hook payload to
// POST /v1/hooks/{harness}?client=1 so the server handles binding, capture,
// and extraction queueing safely.
func (b *RemoteBackend) CaptureSession(ctx context.Context, rc RepoContext, sess DiscoveredSession) (SessionResult, error) {
	res := SessionResult{
		Harness:    string(sess.Harness),
		ExternalID: sess.ExternalID,
		File:       sess.DisplayPath,
		Messages:   sess.MsgCount,
		Redactions: sess.Redactions,
	}
	cwd := sess.Cwd
	if cwd == "" {
		cwd = rc.BaseDir
	}
	payload := map[string]any{
		"session_id":      sess.ExternalID,
		"cwd":             cwd,
		"hook_event_name": harness.HookEventName(sess.Harness, harness.SessionEnd),
		"reason":          "bootstrap",
		"quipu": harness.ClientInfo{
			Client:          "quipu-bootstrap/" + buildinfo.Get().Version,
			Repo:            rc.Repo,
			Branch:          rc.Branch,
			Commit:          rc.Commit,
			Root:            rc.BaseDir,
			Messages:        sess.Messages,
			OffsetFrom:      0,
			OffsetTo:        sess.OffsetTo,
			Transcript:      true,
			Redactions:      sess.Redactions,
			TranscriptStats: sess.Stats,
		},
	}
	_, _, data, err := b.doJSON(ctx, http.MethodPost, "/v1/hooks/"+url.PathEscape(string(sess.Harness))+"?client=1", payload)
	if err != nil {
		return res, err
	}
	var reply struct {
		SessionID            string `json:"session_id"`
		Appended             int    `json:"appended"`
		ExtractQueued        bool   `json:"extract_queued"`
		ExtractClientPending bool   `json:"extract_client_pending"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return res, fmt.Errorf("decode hook reply: %w", err)
	}
	res.SessionID = reply.SessionID
	res.Appended = reply.Appended
	switch {
	case reply.ExtractQueued:
		res.Status = SessionQueued
		res.Detail = "queued for server extraction"
	case reply.ExtractClientPending:
		res.Status = SessionClientPending
		res.Detail = "queued for client extraction"
	case reply.Appended > 0:
		res.Status = SessionCaptured
		res.Detail = "captured (no extractor enabled)"
	default:
		res.Status = SessionSkipped
		res.Detail = "already captured or auto-capture disabled"
	}
	return res, nil
}
