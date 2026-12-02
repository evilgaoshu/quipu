package hooks

import (
	"net/http"

	"github.com/evilgaoshu/quipu/internal/api"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/extract"
)

// ExtractClaimResponse is POST /v1/extract/claim (Experimental, may change in 1.x).
type ExtractClaimResponse struct {
	Work *extract.ClaimResult `json:"work"`
}

func registerExtract(r *api.Router, a *app.App) {
	// POST /v1/extract/claim leases the next pending extraction chunk for the
	// calling agent and returns the server-rendered prompt v2 (Experimental).
	r.Handle("POST /v1/extract/claim", func(w http.ResponseWriter, req *http.Request) error {
		var in extract.ClaimInput
		if err := api.DecodeOptionalJSON(w, req, &in); err != nil {
			return err
		}
		work, err := a.Extract.ClaimClient(req.Context(), api.PrincipalFrom(req.Context()), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, ExtractClaimResponse{Work: work})
		return nil
	})

	// POST /v1/extract/leases/{id}/submit submits raw client extraction output
	// for server-side parsing, policy checks and persistence (Experimental).
	r.Handle("POST /v1/extract/leases/{id}/submit", func(w http.ResponseWriter, req *http.Request) error {
		var in extract.SubmitInput
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Extract.SubmitClient(req.Context(), api.PrincipalFrom(req.Context()), req.PathValue("id"), in)
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, res)
		return nil
	})
}
