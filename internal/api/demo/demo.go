// Package demo serves GET /v1/demo: public demo mode status, localized banner
// copy and optional display credentials for the Web UI.
package demo

import (
	"net/http"
	"strings"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/config"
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

// StatusResponse is the body of GET /v1/demo.
type StatusResponse struct {
	Enabled     bool         `json:"enabled"`
	Banner      *Banner      `json:"banner,omitempty"`
	Credentials *Credentials `json:"credentials,omitempty"`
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
		}
		api.WriteJSON(w, http.StatusOK, resp)
		return nil
	}, api.Public())
}
