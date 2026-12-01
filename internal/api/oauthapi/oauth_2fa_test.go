package oauthapi_test

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/totp"
)

// signInForm walks from the authorization URL to a filled sign-in form.
func signInForm(t *testing.T, b *browser, target, username, password string) url.Values {
	t.Helper()
	resp := b.do("GET", target, "", "", nil)
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if resp.StatusCode != 302 || !strings.HasPrefix(loc, "/oauth/login?return=") {
		t.Fatalf("authorize without session: %d %s", resp.StatusCode, loc)
	}
	form := hidden(readBody(t, b.do("GET", loc, "", "", nil)))
	form.Set("username", username)
	form.Set("password", password)
	return form
}

// The OAuth sign-in page (and therefore `quipu login`) asks for the second
// factor of users with two-factor authentication.
func TestOAuthSignInWithTwoFactor(t *testing.T) {
	e := apitest.New(t)
	now := time.Unix(1_800_000_000, 0)
	e.App.MFA.SetClock(func() time.Time { return now })
	setup, err := e.App.MFA.BeginSetup(e.Ctx, e.Alice, apitest.Password)
	e.Must(err)
	secret, _ := totp.DecodeSecret(setup.Secret)
	_, err = e.App.MFA.Confirm(e.Ctx, e.Alice, totp.Code(secret, totp.Step(now)))
	e.Must(err)
	now = now.Add(time.Minute)

	redirect := "http://127.0.0.1:50001/callback"
	cid := registerClient(t, e, redirect)
	_, challenge := pkce()
	target := authURL(e, cid, redirect, challenge, nil)
	b := newBrowser(t, e, false)
	ct := "application/x-www-form-urlencoded"

	resp := b.do("POST", "/oauth/login", ct, signInForm(t, b, target, "alice", apitest.Password).Encode(), nil)
	page := readBody(t, resp)
	if resp.StatusCode != 200 || !strings.Contains(page, "Two-factor authentication") || strings.Contains(page, "<script") ||
		resp.Header.Get("X-Frame-Options") != "DENY" {
		t.Fatalf("second-factor page: %d %s", resp.StatusCode, page)
	}
	for _, c := range resp.Cookies() {
		if c.Name == "quipu_session" && c.Value != "" {
			t.Fatal("session cookie set before the second factor")
		}
	}
	form := hidden(page)
	if form.Get("mfa_token") == "" || form.Get("return") != target {
		t.Fatalf("hidden fields: %v", form)
	}
	// A wrong code shows the form again.
	form.Set("code", "000000")
	resp = b.do("POST", "/oauth/login/2fa", ct, form.Encode(), nil)
	page = readBody(t, resp)
	if resp.StatusCode != 401 || !strings.Contains(page, "Invalid code") {
		t.Fatalf("wrong code: %d", resp.StatusCode)
	}
	// Cross-site posts are refused.
	form = hidden(page)
	form.Set("code", totp.Code(secret, totp.Step(now)))
	if r := b.do("POST", "/oauth/login/2fa", ct, form.Encode(), map[string][]string{"Sec-Fetch-Site": {"cross-site"}}); r.StatusCode != 403 {
		t.Errorf("cross-site second factor: %d", r.StatusCode)
	}
	// A fresh sign-in with the right code continues to the consent page.
	resp = b.do("POST", "/oauth/login", ct, signInForm(t, b, target, "alice", apitest.Password).Encode(), nil)
	form = hidden(readBody(t, resp))
	form.Set("code", totp.Code(secret, totp.Step(now)))
	resp = b.do("POST", "/oauth/login/2fa", ct, form.Encode(), nil)
	resp.Body.Close()
	if resp.StatusCode != 303 || resp.Header.Get("Location") != target {
		t.Fatalf("second factor: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	if r := b.do("GET", target, "", "", nil); r.StatusCode != 200 {
		t.Fatalf("consent after sign-in: %d", r.StatusCode)
	}
	if auditCount(t, e, "auth.2fa_failed") == 0 {
		t.Error("failed code not audited")
	}
}

// Users who must change their password (or enrol) are sent to the Web UI
// instead of the consent page.
func TestOAuthSignInRequiresAccountSetup(t *testing.T) {
	e := apitest.New(t)
	_, err := e.App.Users.CreateWithProject(e.Ctx, domain.SystemPrincipal(), service.AdminCreateUserInput{
		Username: "bob", Password: "initial-pass-7"})
	e.Must(err)
	redirect := "http://127.0.0.1:50001/callback"
	cid := registerClient(t, e, redirect)
	_, challenge := pkce()
	target := authURL(e, cid, redirect, challenge, nil)
	b := newBrowser(t, e, false)
	resp := b.do("POST", "/oauth/login", "application/x-www-form-urlencoded",
		signInForm(t, b, target, "bob", "initial-pass-7").Encode(), nil)
	page := readBody(t, resp)
	if resp.StatusCode != 403 || !strings.Contains(page, "Finish setting up your account") || !strings.Contains(page, "change your password") {
		t.Fatalf("setup page: %d %s", resp.StatusCode, page)
	}
	resp = b.do("GET", target, "", "", nil)
	if page := readBody(t, resp); resp.StatusCode != 403 || !strings.Contains(page, "Finish setting up") {
		t.Fatalf("authorize with restricted session: %d", resp.StatusCode)
	}
}
