// Package demo serves GET /v1/demo: public demo mode status, localized banner
// copy, optional display credentials, and seeded Guided Tour resource IDs for
// the Web UI.
package demo

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("demo", Register) }

// Banner holds localized demo banner messages.
type Banner struct {
	EN string `json:"en"`
	ZH string `json:"zh"`
}

// Credentials holds optional public demo login credentials shown in the Web UI.
type Credentials struct {
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
}

// Tour holds real seeded resource IDs from the demo dataset so the Web UI's
// 3-step Guided Tour can link directly to live records.
type Tour struct {
	InjectionSessionID string `json:"injection_session_id,omitempty"`
	ReviewID           string `json:"review_id,omitempty"`
	MemoryID           string `json:"memory_id,omitempty"`
}

// StatusResponse is the body of GET /v1/demo.
type StatusResponse struct {
	Enabled     bool         `json:"enabled"`
	Banner      *Banner      `json:"banner,omitempty"`
	Credentials *Credentials `json:"credentials,omitempty"`
	Tour        *Tour        `json:"tour,omitempty"`
}

// Register mounts GET /v1/demo.
func Register(r *api.Router, a *app.App) {
	r.Handle("GET /v1/demo", func(w http.ResponseWriter, req *http.Request) error {
		w.Header().Set("Cache-Control", "no-store")
		d := a.Config.Demo
		if !d.Enabled {
			api.WriteJSON(w, http.StatusOK, StatusResponse{Enabled: false})
			return nil
		}
		en := strings.TrimSpace(d.BannerEN)
		if en == "" {
			en = config.DefaultDemoBannerEN
		}
		zh := strings.TrimSpace(d.BannerZH)
		if zh == "" {
			zh = config.DefaultDemoBannerZH
		}
		resp := StatusResponse{
			Enabled: true,
			Banner:  &Banner{EN: en, ZH: zh},
		}
		if u := strings.TrimSpace(d.Username); u != "" {
			resp.Credentials = &Credentials{
				Username: u,
				Password: d.Password,
			}
			resp.Tour = resolveTour(req.Context(), a, u)
		}
		api.WriteJSON(w, http.StatusOK, resp)
		return nil
	}, api.Public())
}

// resolveTour returns seeded demo resource IDs accessible to the configured
// public demo user, omitting missing fields (or the entire object when none
// exist). Errors are logged and ignored so GET /v1/demo stays available.
func resolveTour(ctx context.Context, a *app.App, username string) *Tour {
	u, err := a.Store.GetUserByUsername(ctx, username)
	if err != nil {
		if !errors.Is(err, domain.ErrNotFound) {
			a.Logger.Warn("demo tour user lookup failed", "err", err)
		}
		return nil
	}
	if u.DisabledAt != nil || u.IsAdmin {
		return nil
	}
	p := service.PrincipalFor(u)
	accessible, err := a.Authz.Accessible(ctx, p, domain.PermNone)
	if err != nil {
		a.Logger.Warn("demo tour accessible projects lookup failed", "err", err)
		return nil
	}
	readIDs := make([]string, 0, len(accessible))
	revIDs := make([]string, 0, len(accessible))
	for _, pa := range accessible {
		if pa.Perms.Has(domain.PermRead) {
			readIDs = append(readIDs, pa.Project.ID)
		}
		if pa.CanManage {
			revIDs = append(revIDs, pa.Project.ID)
		}
	}
	ids, err := a.Store.DemoTourResources(ctx, u.ID, readIDs, revIDs)
	if err != nil {
		a.Logger.Warn("demo tour resource lookup failed", "err", err)
		return nil
	}
	if ids.InjectionSessionID == "" && ids.ReviewID == "" && ids.MemoryID == "" {
		return nil
	}
	return &Tour{
		InjectionSessionID: ids.InjectionSessionID,
		ReviewID:           ids.ReviewID,
		MemoryID:           ids.MemoryID,
	}
}
