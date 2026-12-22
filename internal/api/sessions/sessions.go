// Package sessions serves Experimental session summary search, summary
// retrieval/management, and raw transcript search under /v1/sessions/...:
//
//	POST   /v1/sessions/search             multi-query FTS5 search over summaries
//	GET    /v1/sessions/{id}/summary       full session summary + skills
//	PATCH  /v1/sessions/{id}/summary       owner-only edit (marks edited_at, audited)
//	DELETE /v1/sessions/{id}/summary       owner-only delete (audited)
//	POST   /v1/sessions/{id}/summary/confirm owner-only poison confirmation (audited)
//	GET    /v1/sessions/{id}/transcript    owner/producer raw transcript search
//
// Existing GET /v1/sessions and GET /v1/sessions/{id} remain in internal/api/hooks.
package sessions

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	sess "github.com/evilgaoshu/quipu/internal/sessions"
)

func init() { api.RegisterModule("sessions", Register) }

// SearchRequest is the body of POST /v1/sessions/search.
type SearchRequest struct {
	Queries []string `json:"queries"`
	Repo    string   `json:"repo,omitempty"`
	Since   string   `json:"since,omitempty"`
	Until   string   `json:"until,omitempty"`
	Limit   int      `json:"limit,omitempty"`
}

// ReasonRequest is the optional body of DELETE /v1/sessions/{id}/summary and
// POST /v1/sessions/{id}/summary/confirm.
type ReasonRequest struct {
	Reason string `json:"reason,omitempty"`
}

// Register mounts the session search, summary, and transcript routes.
func Register(r *api.Router, a *app.App) {
	principal := func(req *http.Request) *domain.Principal { return api.PrincipalFrom(req.Context()) }

	r.Handle("POST /v1/sessions/search", func(w http.ResponseWriter, req *http.Request) error {
		var in SearchRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		since, err := parseTimeBound(in.Since, "since", false)
		if err != nil {
			return err
		}
		until, err := parseTimeBound(in.Until, "until", true)
		if err != nil {
			return err
		}
		res, err := a.SessionSummaries.Search(req.Context(), principal(req), sess.SearchInput{
			Queries: in.Queries,
			Repo:    in.Repo,
			Since:   since,
			Until:   until,
			Limit:   in.Limit,
		})
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, res)
		return nil
	})

	r.Handle("GET /v1/sessions/{id}/summary", func(w http.ResponseWriter, req *http.Request) error {
		sum, err := a.SessionSummaries.GetSummary(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, sum)
		return nil
	})

	r.Handle("PATCH /v1/sessions/{id}/summary", func(w http.ResponseWriter, req *http.Request) error {
		var in sess.UpdateSummaryInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		sum, err := a.SessionSummaries.UpdateSummary(req.Context(), principal(req), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, sum)
		return nil
	})

	r.Handle("DELETE /v1/sessions/{id}/summary", func(w http.ResponseWriter, req *http.Request) error {
		var in ReasonRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		if err := a.SessionSummaries.DeleteSummary(req.Context(), principal(req), req.PathValue("id"), reason(req, in.Reason)); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	r.Handle("POST /v1/sessions/{id}/summary/confirm", func(w http.ResponseWriter, req *http.Request) error {
		var in ReasonRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		sum, err := a.SessionSummaries.ConfirmSummary(req.Context(), principal(req), req.PathValue("id"), reason(req, in.Reason))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, sum)
		return nil
	})

	r.Handle("GET /v1/sessions/{id}/transcript", func(w http.ResponseWriter, req *http.Request) error {
		page, err := parsePositivePage(req)
		if err != nil {
			return err
		}
		res, err := a.SessionSummaries.SearchTranscript(req.Context(), principal(req), sess.TranscriptSearchInput{
			SessionID: req.PathValue("id"),
			Query:     req.URL.Query().Get("query"),
			Page:      page,
		})
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, res)
		return nil
	})
}

func reason(req *http.Request, body string) string {
	if strings.TrimSpace(body) != "" {
		return body
	}
	return req.URL.Query().Get("reason")
}

// parseTimeBound parses an optional RFC 3339 timestamp or YYYY-MM-DD UTC date.
// When endOfDay is true, a date-only value expands to 23:59:59.999Z so the
// whole UTC day is included.
func parseTimeBound(raw, field string, endOfDay bool) (*time.Time, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, nil
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		u := t.UTC()
		return &u, nil
	}
	if d, err := time.Parse("2006-01-02", s); err == nil {
		u := d.UTC()
		if endOfDay {
			u = u.Add(24*time.Hour - time.Millisecond)
		}
		return &u, nil
	}
	return nil, domain.InvalidFieldf(field, "%s must be RFC 3339 or YYYY-MM-DD", field)
}

func parsePositivePage(req *http.Request) (int, error) {
	raw := strings.TrimSpace(req.URL.Query().Get("page"))
	if raw == "" {
		return 1, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 0, domain.InvalidFieldf("page", "page must be a positive integer")
	}
	return n, nil
}
