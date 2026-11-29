// Package settings serves the provider settings endpoints (administrators
// only; agent API keys are rejected):
//
//	GET  /v1/settings/providers        current LLM and embedding settings (never the API key)
//	PUT  /v1/settings/providers        change them (stored in provider_configs, key encrypted)
//	POST /v1/settings/providers/test   call a provider once
package settings

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	apisearch "github.com/evilgaoshu/quipu/internal/api/search"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
)

func init() { api.RegisterModule("settings", Register) }

// ProvidersView is the body of GET (and the response of PUT).
type ProvidersView struct {
	LLM       provider.View `json:"llm"`
	Embedding provider.View `json:"embedding"`
	// ReindexJobID is set in a PUT response when the change of embedding
	// model queued a background rebuild (poll GET /v1/index/status).
	ReindexJobID int64 `json:"reindex_job_id,omitempty"`
}

func embeddingKey(v provider.View) string {
	b, _ := json.Marshal(struct {
		P, U, M string
		D       int
		E       string
	}{v.Provider, v.BaseURL, v.Model, v.Dim, v.Error})
	return string(b)
}

// KindUpdate is one kind in a PUT body. Read-only fields of the GET shape
// are accepted and ignored so that clients can send back what they read.
type KindUpdate struct {
	provider.Update
	APIKeySet *bool  `json:"api_key_set,omitempty"`
	Source    string `json:"source,omitempty"`
	Error     string `json:"error,omitempty"`
}

// PutRequest is the body of PUT. Omitted kinds are unchanged.
type PutRequest struct {
	LLM       *KindUpdate `json:"llm,omitempty"`
	Embedding *KindUpdate `json:"embedding,omitempty"`
}

// TestRequest is the body of POST .../test.
type TestRequest struct {
	Kind string `json:"kind"`
}

func view(a *app.App) ProvidersView {
	return ProvidersView{
		LLM:       a.Providers.Current(provider.KindLLM).View(),
		Embedding: a.Providers.Current(provider.KindEmbedding).View(),
	}
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	r.Handle("GET /v1/settings/providers", func(w http.ResponseWriter, req *http.Request) error {
		if err := apisearch.RequireAdmin(api.PrincipalFrom(req.Context())); err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, view(a))
		return nil
	})

	r.Handle("PUT /v1/settings/providers", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		if err := apisearch.RequireAdmin(p); err != nil {
			return err
		}
		var in PutRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if in.LLM == nil && in.Embedding == nil {
			return domain.Invalidf("nothing to update: send llm and/or embedding")
		}
		before := embeddingKey(a.Providers.Current(provider.KindEmbedding).View())
		// The change outlives the request: a client disconnect must not
		// leave one kind updated and the other not.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(req.Context()), 30*time.Second)
		defer cancel()
		if in.LLM != nil {
			if _, err := a.Providers.Update(ctx, p.Actor(), provider.KindLLM, in.LLM.Update); err != nil {
				return err
			}
		}
		if in.Embedding != nil {
			if _, err := a.Providers.Update(ctx, p.Actor(), provider.KindEmbedding, in.Embedding.Update); err != nil {
				return err
			}
		}
		out := view(a)
		if embeddingKey(out.Embedding) != before && a.Search != nil {
			if id, err := a.Search.ActiveRebuildJob(ctx); err == nil {
				out.ReindexJobID = id
			}
		}
		api.WriteJSON(w, http.StatusOK, out)
		return nil
	})

	r.Handle("POST /v1/settings/providers/test", func(w http.ResponseWriter, req *http.Request) error {
		if err := apisearch.RequireAdmin(api.PrincipalFrom(req.Context())); err != nil {
			return err
		}
		var in TestRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if in.Kind != provider.KindLLM && in.Kind != provider.KindEmbedding {
			return domain.Invalidf("kind must be llm or embedding")
		}
		ctx, cancel := context.WithTimeout(req.Context(), 2*time.Minute)
		defer cancel()
		api.WriteJSON(w, http.StatusOK, a.Providers.Test(ctx, in.Kind))
		return nil
	})
}
