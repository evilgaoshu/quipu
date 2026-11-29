// Package whoami serves GET /v1/auth/me: who the caller is. Hooks and
// `quipu doctor` use it to verify an API key.
package whoami

import (
	"net/http"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
)

func init() { api.RegisterModule("whoami", Register) }

// Response is the body of GET /v1/auth/me.
type Response struct {
	Principal *domain.Principal `json:"principal"`
	Agent     *domain.Agent     `json:"agent,omitempty"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	r.Handle("GET /v1/auth/me", func(w http.ResponseWriter, req *http.Request) error {
		p := api.PrincipalFrom(req.Context())
		resp := Response{Principal: p}
		if p.IsAgent() {
			ag, err := a.Agents.Get(req.Context(), p, p.AgentID)
			if err != nil {
				return err
			}
			resp.Agent = ag
		}
		api.WriteJSON(w, http.StatusOK, resp)
		return nil
	})
}
