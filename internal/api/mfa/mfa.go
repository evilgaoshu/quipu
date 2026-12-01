// Package mfa serves two-factor authentication (TOTP, RFC 6238) for Web
// sign-in, and the security settings:
//
//	POST   /v1/auth/login/2fa             complete a login that answered 202 (TOTP or recovery code)
//	GET    /v1/auth/2fa                   the caller's two-factor state
//	POST   /v1/auth/2fa/setup             start enrolment (password) -> secret + otpauth URI
//	POST   /v1/auth/2fa/confirm           finish enrolment (code) -> 10 recovery codes
//	POST   /v1/auth/2fa/disable           turn it off (password + code)
//	POST   /v1/auth/2fa/recovery-codes    new recovery codes (password + code)
//	DELETE /v1/users/{id}/2fa             administrators: reset another user's two-factor authentication
//	GET    /v1/settings/security          administrators: security settings
//	PUT    /v1/settings/security          administrators: require two-factor authentication for everyone
//
// Only users signed in to the Web UI manage their own two-factor
// authentication; agents (API keys, OAuth tokens) are unaffected by it.
package mfa

import (
	"errors"
	"net/http"

	"github.com/evilgaoshu/quipu/internal/api"
	authapi "github.com/evilgaoshu/quipu/internal/api/auth"
	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/clientip"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { api.RegisterModule("mfa", Register) }

// CodeMFAChallengeExpired is the error code of POST /v1/auth/login/2fa when
// the sign-in has to start again with the password.
const CodeMFAChallengeExpired = "mfa_challenge_expired"

// LoginRequest is the body of POST /v1/auth/login/2fa.
type LoginRequest struct {
	// MFAToken is the mfa_token of the 202 login response.
	MFAToken string `json:"mfa_token"`
	// Code is a current 6-digit TOTP code or an unused recovery code.
	Code string `json:"code"`
}

// SetupRequest is the body of POST /v1/auth/2fa/setup.
type SetupRequest struct {
	Password string `json:"password"`
}

// ConfirmRequest is the body of POST /v1/auth/2fa/confirm.
type ConfirmRequest struct {
	Code string `json:"code"`
}

// VerifyRequest is the body of POST /v1/auth/2fa/disable and
// /v1/auth/2fa/recovery-codes.
type VerifyRequest struct {
	Password string `json:"password"`
	// Code is a current TOTP code or an unused recovery code.
	Code string `json:"code"`
}

// RecoveryCodesResponse carries newly issued one-time recovery codes. They
// are shown only once.
type RecoveryCodesResponse struct {
	RecoveryCodes []string `json:"recovery_codes"`
}

// SecurityUpdate is the body of PUT /v1/settings/security.
type SecurityUpdate struct {
	Require2FA *bool `json:"require_2fa"`
}

// Register mounts the routes.
func Register(r *api.Router, a *app.App) {
	principal := func(req *http.Request) *domain.Principal { return api.PrincipalFrom(req.Context()) }

	r.Handle("POST /v1/auth/login/2fa", func(w http.ResponseWriter, req *http.Request) error {
		if err := api.RequireJSONSameOrigin(req, a.Config.Server.PublicURL); err != nil {
			return err
		}
		var in LoginRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		res, err := a.Sessions.CompleteLogin(req.Context(), in.MFAToken, in.Code,
			service.LoginMeta{IP: clientip.FromRequest(req), UserAgent: req.UserAgent()})
		if errors.Is(err, service.ErrMFAChallengeExpired) {
			return api.Errorf(http.StatusUnauthorized, CodeMFAChallengeExpired, "%s", err.Error())
		}
		if err != nil {
			return err
		}
		authapi.SetSessionCookie(w, req, a, res.Token, res.Session.HardExpiresAt)
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, authapi.NewLoginResponse(res))
		return nil
	}, api.Public())

	r.Handle("GET /v1/auth/2fa", func(w http.ResponseWriter, req *http.Request) error {
		st, err := a.MFA.Status(req.Context(), principal(req))
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, st)
		return nil
	})

	r.Handle("POST /v1/auth/2fa/setup", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("two-factor authentication setup")
		}
		var in SetupRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		out, err := a.MFA.BeginSetup(req.Context(), principal(req), in.Password)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, out)
		return nil
	})

	r.Handle("POST /v1/auth/2fa/confirm", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("two-factor authentication setup")
		}
		var in ConfirmRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		codes, err := a.MFA.Confirm(req.Context(), principal(req), in.Code)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, RecoveryCodesResponse{RecoveryCodes: codes})
		return nil
	})

	r.Handle("POST /v1/auth/2fa/disable", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("modifying two-factor authentication")
		}
		var in VerifyRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if err := a.MFA.Disable(req.Context(), principal(req), in.Password, in.Code); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	r.Handle("POST /v1/auth/2fa/recovery-codes", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("managing recovery codes")
		}
		var in VerifyRequest
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		codes, err := a.MFA.RegenerateRecoveryCodes(req.Context(), principal(req), in.Password, in.Code)
		if err != nil {
			return err
		}
		w.Header().Set("Cache-Control", "no-store")
		api.WriteJSON(w, http.StatusOK, RecoveryCodesResponse{RecoveryCodes: codes})
		return nil
	})

	r.Handle("DELETE /v1/users/{id}/2fa", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("modifying two-factor authentication")
		}
		p := principal(req)
		if !p.IsUser() || !p.IsAdmin {
			return domain.Forbiddenf("only an administrator can reset another user's two-factor authentication")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		if err := a.MFA.Reset(req.Context(), p, req.PathValue("id")); err != nil {
			return err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil
	})

	r.Handle("GET /v1/settings/security", func(w http.ResponseWriter, req *http.Request) error {
		p := principal(req)
		if !p.IsUser() || !p.IsAdmin {
			return domain.Forbiddenf("only an administrator can read the security settings")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		st, err := a.MFA.Settings(req.Context())
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, st)
		return nil
	})

	r.Handle("PUT /v1/settings/security", func(w http.ResponseWriter, req *http.Request) error {
		if a.Config.Demo.Enabled {
			return api.DemoRestricted("modifying security settings")
		}
		p := principal(req)
		if !p.IsUser() || !p.IsAdmin {
			return domain.Forbiddenf("only an administrator can change the security settings")
		}
		if err := api.RequireReauth(req, a); err != nil {
			return err
		}
		var in SecurityUpdate
		if err := api.DecodeJSON(w, req, &in); err != nil {
			return err
		}
		if in.Require2FA == nil {
			return domain.InvalidFieldf("require_2fa", "require_2fa is required")
		}
		st, err := a.MFA.UpdateSettings(req.Context(), p, service.SecuritySettings{Require2FA: *in.Require2FA})
		if err != nil {
			return err
		}
		api.WriteJSON(w, http.StatusOK, st)
		return nil
	})
}
