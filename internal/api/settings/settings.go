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
	"errors"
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

// CodeAPIKeyRequired is the error code of a PUT that changes a provider's
// endpoint (base_url, or the provider when base_url is empty) without
// sending its api_key again (400, field "<kind>.api_key").
const CodeAPIKeyRequired = "api_key_required"

// kindError qualifies a field error with the kind ("llm.api_key") and maps
// provider.ErrAPIKeyRequired to its own code.
func kindError(kind string, err error) error {
	field := domain.FieldOf(err)
	if field != "" {
		field = kind + "." + field
	}
	if errors.Is(err, provider.ErrAPIKeyRequired) {
		var de *domain.Error
		msg := err.Error()
		if errors.As(err, &de) {
			msg = de.Msg
		}
		return &api.Error{Status: http.StatusBadRequest, Code: CodeAPIKeyRequired, Message: kind + ": " + msg, Field: field}
	}
	if field != "" {
		var de *domain.Error
		if errors.As(err, &de) {
			return &domain.Error{Kind: de.Kind, Msg: de.Msg, Field: field}
		}
	}
	return err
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
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, view(a))
		return nil
	})

	r.Handle("PUT /v1/settings/providers", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("modifying provider settings")
		}
		p := api.PrincipalFrom(req.Context())
		if err := apisearch.RequireAdmin(p); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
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
		kinds := []struct {
			kind string
			in   *KindUpdate
		}{{provider.KindLLM, in.LLM}, {provider.KindEmbedding, in.Embedding}}
		// Validate both kinds before storing either: a 400 changes nothing.
		for _, k := range kinds {
			if k.in != nil {
				if err := a.Providers.Check(ctx, k.kind, k.in.Update); err != nil {
					return kindError(k.kind, err)
				}
			}
		}
		for _, k := range kinds {
			if k.in != nil {
				if _, err := a.Providers.Update(ctx, p.Actor(), k.kind, k.in.Update); err != nil {
					return kindError(k.kind, err)
				}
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
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("testing providers")
		}
		if err := apisearch.RequireAdmin(api.PrincipalFrom(req.Context())); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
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
