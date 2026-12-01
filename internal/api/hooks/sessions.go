package hooks

import (
	"context"
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// SessionView is a harness session in API responses.
type SessionView struct {
	*store.HarnessSession
	AgentName string `json:"agent_name"`
	// Events summarises the stored (redacted) fragments.
	Events store.SessionEventStats `json:"events"`
	// Injections is the number of injections logged for the session.
	Injections int `json:"injections"`
	// LastExtraction is the latest extraction run (any status, including
	// failed), without its results.
	LastExtraction *store.LastExtraction `json:"last_extraction,omitempty"`
}

// SessionDetail is GET /v1/sessions/{id}.
type SessionDetail struct {
	SessionView
	InjectionLog   []InjectionView        `json:"injection_log"`
	ExtractionRuns []*store.ExtractionRun `json:"extraction_runs"`
	// Fragments are the stored events (only with ?events=true).
	Fragments []store.SessionEvent `json:"fragments,omitempty"`
}

// visibleAgents returns the agents whose sessions the principal may see:
// a user's own agents, or the calling agent itself.
func visibleAgents(ctx context.Context, a *app.App, p *domain.Principal) (map[string]string, error) {
	out := map[string]string{}
	if p.IsAgent() {
		out[p.AgentID] = p.AgentName
		return out, nil
	}
	if p.Type != domain.ActorUser {
		return nil, domain.Forbiddenf("sessions are visible to users and agents only")
	}
	agents, err := a.Agents.List(ctx, p)
	if err != nil {
		return nil, err
	}
	for _, ag := range agents {
		out[ag.ID] = ag.Name
	}
	return out, nil
}

func keys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func sessionView(ctx context.Context, st *store.Store, s *store.HarnessSession, name string) (SessionView, error) {
	v := SessionView{HarnessSession: s, AgentName: name}
	var err error
	if v.Events, err = st.SessionEventStats(ctx, s.ID, s.ExtractedSeq); err != nil {
		return v, err
	}
	if v.Injections, err = st.CountInjections(ctx, s.ID); err != nil {
		return v, err
	}
	if v.LastExtraction, err = st.LastExtractionRun(ctx, s.ID); err != nil {
		return v, err
	}
	// Internal bookkeeping is not part of the view.
	delete(s.Meta, "pending_prompt")
	return v, nil
}

func registerSessions(r *api.Router, a *app.App) {
	r.Handle("GET /v1/sessions", func(w http.ResponseWriter, req *http.Request) error {
		ctx := req.Context()
		p := api.PrincipalFrom(ctx)
		agents, err := visibleAgents(ctx, a, p)
		if err != nil {
			return err
		}
		page := struct {
			Items      []SessionView `json:"items"`
			NextCursor string        `json:"next_cursor,omitempty"`
		}{Items: []SessionView{}}
		ids := keys(agents)
		if want := req.URL.Query().Get("agent_id"); want != "" {
			if _, ok := agents[want]; !ok {
				return domain.NotFoundf("agent not found")
			}
			ids = []string{want}
		}
		if len(ids) == 0 {
			api.WriteJSON(w, http.StatusOK, page)
			return nil
		}
		limit, err := api.QueryInt(req, "limit", 50)
		if err != nil {
			return err
		}
		if limit <= 0 || limit > 200 {
			limit = 50
		}
		f := store.SessionFilter{AgentIDs: ids, Limit: limit + 1}
		if c := req.URL.Query().Get("cursor"); c != "" {
			t, id, err := decodeCursor(c)
			if err != nil {
				return err
			}
			f.BeforeSeen, f.BeforeID = t, id
		}
		rows, err := a.Store.ListHarnessSessions(ctx, f)
		if err != nil {
			return err
		}
		if len(rows) > limit {
			last := rows[limit-1]
			page.NextCursor = encodeCursor(last.LastSeenAt, last.ID)
			rows = rows[:limit]
		}
		for _, s := range rows {
			v, err := sessionView(ctx, a.Store, s, agents[s.AgentID])
			if err != nil {
				return err
			}
			page.Items = append(page.Items, v)
		}
		api.WriteJSON(w, http.StatusOK, page)
		return nil
	})

	r.Handle("GET /v1/sessions/{id}", func(w http.ResponseWriter, req *http.Request) error {
		ctx := req.Context()
		p := api.PrincipalFrom(ctx)
		s, name, err := visibleSession(ctx, a, p, req.PathValue("id"))
		if err != nil {
			return err
		}
		v, err := sessionView(ctx, a.Store, s, name)
		if err != nil {
			return err
		}
		d := SessionDetail{SessionView: v}
		injs, err := a.Store.ListInjections(ctx, store.InjectionFilter{SessionID: s.ID, Limit: 500})
		if err != nil {
			return err
		}
		if d.InjectionLog, err = injectionViews(ctx, a, p, injs); err != nil {
			return err
		}
		if d.ExtractionRuns, err = a.Store.ListExtractionRuns(ctx, s.ID, 100); err != nil {
			return err
		}

		if d.ExtractionRuns == nil {
			d.ExtractionRuns = []*store.ExtractionRun{}
		}
		if strings.EqualFold(req.URL.Query().Get("events"), "true") {
			if d.Fragments, err = a.Store.ListSessionEvents(ctx, s.ID, 0, 2000); err != nil {
				return err
			}
		}
		api.WriteJSON(w, http.StatusOK, d)
		return nil
	})

	r.Handle("GET /v1/injections", func(w http.ResponseWriter, req *http.Request) error {
		ctx := req.Context()
		p := api.PrincipalFrom(ctx)
		agents, err := visibleAgents(ctx, a, p)
		if err != nil {
			return err
		}
		limit, err := api.QueryInt(req, "limit", 100)
		if err != nil {
			return err
		}
		f := store.InjectionFilter{AgentIDs: keys(agents), Limit: limit}
		if mid := req.URL.Query().Get("memory_id"); mid != "" {
			// Injection history of one memory (the caller's own sessions).
			m, err := a.Memories.Get(ctx, p, strings.TrimPrefix(mid, "m:"))
			if err != nil {
				return err
			}
			f.MemoryID = m.ID
		}
		if sid := req.URL.Query().Get("session_id"); sid != "" {
			if _, _, err := visibleSession(ctx, a, p, sid); err != nil {
				return err
			}
			f.SessionID, f.AgentIDs = sid, nil
		} else if len(f.AgentIDs) == 0 {
			api.WriteJSON(w, http.StatusOK, map[string]any{"items": []any{}})
			return nil
		}
		rows, err := a.Store.ListInjections(ctx, f)
		if err != nil {
			return err
		}
		items, err := injectionViews(ctx, a, p, rows)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return nil
	})
}

// visibleSession loads a session the principal may see (404 otherwise),
// delegating the authorization decision to a.Authz.CanReadSession.
func visibleSession(ctx context.Context, a *app.App, p *domain.Principal, id string) (*store.HarnessSession, string, error) {
	if p == nil || (p.Type != domain.ActorUser && !p.IsAgent()) {
		return nil, "", domain.Forbiddenf("sessions are visible to users and agents only")
	}
	ok, err := a.Authz.CanReadSession(ctx, p, id)
	if err != nil {
		return nil, "", err
	}
	if !ok {
		return nil, "", domain.NotFoundf("session not found")
	}
	s, err := a.Store.GetHarnessSession(ctx, id)
	if err != nil {
		return nil, "", err
	}
	name := p.AgentName
	if !p.IsAgent() {
		if names, err := a.Store.AgentNames(ctx, []string{s.AgentID}); err == nil {
			name = names[s.AgentID][0]
		}
	}
	return s, name, nil
}

func encodeCursor(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(store.FormatTime(t) + "|" + id))
}

func decodeCursor(c string) (time.Time, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, "", domain.Invalidf("invalid cursor")
	}
	ts, id, ok := strings.Cut(string(b), "|")
	if !ok {
		return time.Time{}, "", domain.Invalidf("invalid cursor")
	}
	t, err := store.ParseTime(ts)
	if err != nil {
		return time.Time{}, "", domain.Invalidf("invalid cursor")
	}
	return t, id, nil
}
