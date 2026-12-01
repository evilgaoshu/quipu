// Package agents serves /v1/agents: agents, their API keys and grants.
// Every change requires a user; an agent key can only read its own agent.
package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("agents", Register) }

// ListResponse is the body of GET /v1/agents.
type ListResponse struct {
	Items []*domain.Agent `json:"items"`
}

// CreateRequest is the body of POST /v1/agents.
type CreateRequest struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Harness     string `json:"harness,omitempty"`
}

// KeysResponse is the body of GET /v1/agents/{id}/keys.
type KeysResponse struct {
	Items []*domain.APIKey `json:"items"`
}

// CreateKeyRequest is the body of POST /v1/agents/{id}/keys.
type CreateKeyRequest struct {
	Name      string     `json:"name,omitempty"`
	ExpiresAt *time.Time `json:"expires_at,omitempty"`
}

// CreateKeyResponse carries the plaintext key, returned only once.
type CreateKeyResponse struct {
	Key string `json:"key"`
	*domain.APIKey
}

// GrantsResponse is the body of GET and PUT /v1/agents/{id}/grants.
type GrantsResponse struct {
	Items []service.GrantView `json:"items"`
}

// PutGrantsRequest is the body of PUT /v1/agents/{id}/grants. A bare JSON
// array of grants is accepted too.
type PutGrantsRequest struct {
	Grants []service.GrantInput `json:"grants"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	principal := func(req *http.Request) *domain.Principal { return api.PrincipalFrom(req.Context()) }

	r.Handle("GET /v1/agents", func(w http.ResponseWriter, req *http.Request) error {
		list, err := a.Agents.List(req.Context(), principal(req))
		if err != nil {
			return err
		}
		if list == nil {
			list = []*domain.Agent{}
		}
		api.WriteJSON(w, http.StatusOK, ListResponse{Items: list})
		return nil
	})

	r.Handle("POST /v1/agents", func(w http.ResponseWriter, req *http.Request) error {
		var in CreateRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		ag, err := a.Agents.Create(req.Context(), principal(req), service.CreateAgentInput{
			Name: in.Name, Description: in.Description, Harness: in.Harness})
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusCreated, ag)
		return nil
	})

	r.Handle("GET /v1/agents/{id}", func(w http.ResponseWriter, req *http.Request) error {
		ag, err := a.Agents.Get(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, ag)
		return nil
	})

	r.Handle("PATCH /v1/agents/{id}", func(w http.ResponseWriter, req *http.Request) error {
		var in service.UpdateAgentInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		ag, err := a.Agents.Update(req.Context(), principal(req), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, ag)
		return nil
	})

	r.Handle("DELETE /v1/agents/{id}", func(w http.ResponseWriter, req *http.Request) error {
		if err := a.Agents.Delete(req.Context(), principal(req), req.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	r.Handle("GET /v1/agents/{id}/keys", func(w http.ResponseWriter, req *http.Request) error {
		keys, err := a.Agents.ListKeys(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		if keys == nil {
			keys = []*domain.APIKey{}
		}
		api.WriteJSON(w, http.StatusOK, KeysResponse{Items: keys})
		return nil
	})

	r.Handle("POST /v1/agents/{id}/keys", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("creating API keys")
		}
		p := principal(req)
		if _, err := a.Agents.Owned(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		var in CreateKeyRequest
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		k, plaintext, err := a.Agents.CreateKey(req.Context(), p, req.PathValue("id"),
			service.CreateKeyInput{Name: in.Name, ExpiresAt: in.ExpiresAt})
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusCreated, CreateKeyResponse{Key: plaintext, APIKey: k})
		return nil
	})

	r.Handle("DELETE /v1/agents/{id}/keys/{key_id}", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("managing API keys")
		}
		if err := a.Agents.RevokeAgentKey(req.Context(), principal(req), req.PathValue("id"), req.PathValue("key_id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	grants := func(w http.ResponseWriter, list []service.GrantView) {
		if list == nil {
			list = []service.GrantView{}
		}
		api.WriteJSON(w, http.StatusOK, GrantsResponse{Items: list})
	}

	r.Handle("GET /v1/agents/{id}/grants", func(w http.ResponseWriter, req *http.Request) error {
		list, err := a.Grants.List(req.Context(), principal(req), req.PathValue("id"))
		if err != nil {
			return err
		}
		grants(w, list)
		return nil
	})

	r.Handle("PUT /v1/agents/{id}/grants", func(w http.ResponseWriter, req *http.Request) error {
		var raw json.RawMessage
		if err := api.DecodeJSON(w, req, &raw); err != nil {
			return err
		}
		var in PutGrantsRequest
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.DisallowUnknownFields()
		target := any(&in)
		if t := bytes.TrimSpace(raw); len(t) > 0 && t[0] == '[' {
			target = &in.Grants
		}
		if err := dec.Decode(target); err != nil && !errors.Is(err, io.EOF) {
			if errors.Is(err, domain.ErrInvalid) {
				return err
			}
			return api.Errorf(http.StatusBadRequest, api.CodeInvalidJSON, "invalid grants: %v", err)
		}
		list, err := a.Grants.Replace(req.Context(), principal(req), req.PathValue("id"), in.Grants)
		if err != nil {
			return err
		}
		grants(w, list)
		return nil
	})
}
