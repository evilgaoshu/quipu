package service

import (
	"errors"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/totp"
)

func (c *fakeClock) advanceDuration(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func sessionEnv(t *testing.T) (*env, *fakeClock) {
	t.Helper()
	e, clk := mfaEnv(t)
	e.svc.Sessions.SetClock(clk.now)
	return e, clk
}

func TestSessionTrackingThrottledTouchAndTimeouts(t *testing.T) {
	e, clk := sessionEnv(t)
	e.svc.Sessions.Configure(2*time.Hour, 6*time.Hour)
	e.svc.Sessions.ConfigureReauth(10 * time.Minute)

	res, err := e.svc.Sessions.Login(e.ctx, "alice", testPW, LoginMeta{IP: "203.0.113.10", UserAgent: "QuipuBrowser/1.0"})
	e.must(err)
	if res.Session.IP != "203.0.113.10" || res.Session.UserAgent != "QuipuBrowser/1.0" || res.Session.MFAUsed {
		t.Fatalf("unexpected login session: %+v", res.Session)
	}
	if res.Session.ReauthenticatedAt == nil || e.svc.Sessions.NeedsReauth(res.Session) {
		t.Fatalf("fresh login should satisfy reauth: %+v", res.Session)
	}

	// Within sessionTouchInterval (<1m): Authenticate does NOT write last_seen_at or ip.
	clk.advanceDuration(30 * time.Second)
	ctxWithNewIP := store.WithRequestMeta(e.ctx, store.RequestMeta{IP: "198.51.100.22"})
	_, sess1, err := e.svc.Sessions.Authenticate(ctxWithNewIP, res.Token)
	e.must(err)
	if !sess1.LastUsedAt.Equal(res.Session.CreatedAt) || sess1.IP != "203.0.113.10" {
		t.Errorf("should not touch within 1m: got last_used=%v ip=%q", sess1.LastUsedAt, sess1.IP)
	}

	// After >=1m: Authenticate updates last_used_at, slides expires_at, and refreshes IP.
	clk.advanceDuration(time.Minute)
	_, sess2, err := e.svc.Sessions.Authenticate(ctxWithNewIP, res.Token)
	e.must(err)
	if !sess2.LastUsedAt.Equal(clk.now()) || sess2.IP != "198.51.100.22" {
		t.Errorf("expected touch update: got last_used=%v ip=%q", sess2.LastUsedAt, sess2.IP)
	}
	if !sess2.ExpiresAt.Equal(clk.now().Add(2 * time.Hour)) {
		t.Errorf("expected sliding expiry +2h, got %v", sess2.ExpiresAt)
	}

	// Shortening session_idle immediately expires idle sessions on Authenticate.
	clk.advanceDuration(45 * time.Minute)
	e.svc.Sessions.Configure(30*time.Minute, 6*time.Hour)
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, res.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("shortened idle timeout should reject session, got %v", err)
	}

	// Absolute lifetime caps renewal and expires active sessions.
	e.svc.Sessions.Configure(2*time.Hour, 3*time.Hour)
	res2, err := e.svc.Sessions.Login(e.ctx, "alice", testPW, LoginMeta{IP: "10.0.0.1", UserAgent: "UA2"})
	e.must(err)
	clk.advanceDuration(2 * time.Hour) // within 3h maxAge, but idle hit -> wait, touch at 1h50 first
	// Reset: login again and touch at 1h30, then advance 1h40 (total 3h10 > 3h maxAge).
	res3, err := e.svc.Sessions.Login(e.ctx, "alice", testPW, LoginMeta{IP: "10.0.0.2", UserAgent: "UA3"})
	e.must(err)
	clk.advanceDuration(90 * time.Minute)
	_, sess3, err := e.svc.Sessions.Authenticate(e.ctx, res3.Token)
	e.must(err)
	if !sess3.ExpiresAt.Equal(res3.Session.CreatedAt.Add(3 * time.Hour)) {
		t.Errorf("expiry should be capped by hard max age: got %v, want %v", sess3.ExpiresAt, res3.Session.CreatedAt.Add(3*time.Hour))
	}
	clk.advanceDuration(95 * time.Minute) // total 3h05 > 3h
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, res3.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("absolute lifetime should expire session, got %v", err)
	}
	// res2 also expired; PurgeExpired cleans it up.
	_, err = e.svc.Sessions.PurgeExpired(e.ctx)
	e.must(err)
	list, err := e.svc.Sessions.ListOwn(e.ctx, e.alice, "")
	e.must(err)
	if len(list) != 0 {
		t.Errorf("expected 0 active sessions after purge, got %d", len(list))
	}
	_ = res2
}

func TestSessionListRevokeAndAutoRevocation(t *testing.T) {
	e, clk := sessionEnv(t)
	bob := e.user("bob")
	e.must(e.svc.Users.SetPassword(e.ctx, domain.SystemPrincipal(), bob.UserID, testPW))

	// Bob enables 2FA and logs in twice (confirming MFAUsed=true).
	bobSec, _ := enrol(e, clk, bob)
	loginBob := func(ua string) *LoginResult {
		t.Helper()
		clk.advance(1)
		ch, err := e.svc.Sessions.Login(e.ctx, "bob", testPW, LoginMeta{IP: "198.51.100.1", UserAgent: ua})
		e.must(err)
		if ch.Challenge == nil {
			t.Fatal("expected 2FA challenge")
		}
		res, err := e.svc.Sessions.CompleteLogin(e.ctx, ch.Challenge.Token, totp.Code(bobSec, clk.step()),
			LoginMeta{IP: "198.51.100.1", UserAgent: ua})
		e.must(err)
		return res
	}
	b1 := loginBob("Laptop")
	b2 := loginBob("Phone")
	b3 := loginBob("Tablet")
	if !b1.Session.MFAUsed {
		t.Error("expected MFAUsed=true for 2FA session")
	}

	// Self list marks current session.
	own, err := e.svc.Sessions.ListOwn(e.ctx, bob, b1.Session.ID)
	e.must(err)
	if len(own) != 3 {
		t.Fatalf("want 3 sessions, got %d", len(own))
	}
	curCount := 0
	for _, s := range own {
		if s.Current {
			curCount++
			if s.ID != b1.Session.ID {
				t.Errorf("wrong current session: %s", s.ID)
			}
		}
	}
	if curCount != 1 {
		t.Errorf("current count = %d", curCount)
	}

	// Self revoke single non-current session.
	revCur, err := e.svc.Sessions.RevokeOwn(e.ctx, bob, b3.Session.ID, b1.Session.ID)
	e.must(err)
	if revCur {
		t.Error("b3 is not current")
	}
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, b3.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("revoked b3 still valid: %v", err)
	}

	// Self revoke others keeps b1, drops b2.
	n, err := e.svc.Sessions.RevokeOtherOwn(e.ctx, bob, b1.Session.ID)
	e.must(err)
	if n != 1 {
		t.Errorf("revoked others = %d, want 1", n)
	}
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, b2.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("revoked b2 still valid: %v", err)
	}
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, b1.Token); err != nil {
		t.Errorf("current b1 should remain valid: %v", err)
	}

	// Admin resetting Bob's 2FA revokes ALL of Bob's sessions and audits sessions_revoked.
	b4 := loginBob("Desktop")
	e.must(e.svc.MFA.Reset(e.ctx, e.alice, bob.UserID))
	for _, tok := range []string{b1.Token, b4.Token} {
		if _, _, err := e.svc.Sessions.Authenticate(e.ctx, tok); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Errorf("session should be revoked by admin 2FA reset: %v", err)
		}
	}
	// Verify audit entry user.2fa_reset recorded sessions_revoked=2.
	var meta string
	e.must(e.st.DB().QueryRow(`SELECT meta FROM audit_log WHERE action = 'user.2fa_reset' ORDER BY id DESC LIMIT 1`).Scan(&meta))
	if meta == "" || !containsSubstr(meta, `"sessions_revoked":2`) {
		t.Errorf("user.2fa_reset audit meta = %s", meta)
	}

	// Self password change (including forced password change) revokes OTHER sessions, keeps current.
	e.must(e.svc.Users.SetPasswordWith(e.ctx, e.alice, bob.UserID, "temp-pass-999", true))
	bp1, err := e.svc.Sessions.Login(e.ctx, "bob", "temp-pass-999", LoginMeta{IP: "10.0.0.1"})
	e.must(err)
	bp2, err := e.svc.Sessions.Login(e.ctx, "bob", "temp-pass-999", LoginMeta{IP: "10.0.0.2"})
	e.must(err)
	e.must(e.svc.Sessions.ChangePassword(e.ctx, bob, "temp-pass-999", "bobs-fresh-pw-1", bp1.Session.ID))
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, bp1.Token); err != nil {
		t.Errorf("current session should survive password change: %v", err)
	}
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, bp2.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("other session should be revoked on password change: %v", err)
	}

	// Non-admin cannot list/revoke another user's sessions.
	if _, err := e.svc.Sessions.ListForUser(e.ctx, bob, e.alice.UserID, ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("non-admin ListForUser = %v", err)
	}
	// Admin can list and revoke all of Bob's sessions.
	bobList, err := e.svc.Sessions.ListForUser(e.ctx, e.alice, bob.UserID, "")
	e.must(err)
	if len(bobList) != 1 || bobList[0].ID != bp1.Session.ID {
		t.Fatalf("admin ListForUser = %+v", bobList)
	}
	n, err = e.svc.Sessions.RevokeAllForUser(e.ctx, e.alice, bob.UserID, "")
	e.must(err)
	if n != 1 {
		t.Errorf("admin RevokeAllForUser = %d, want 1", n)
	}
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, bp1.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("bp1 should be revoked by admin: %v", err)
	}
}

func TestStepUpReauthPasswordAnd2FA(t *testing.T) {
	e, clk := sessionEnv(t)
	e.svc.Sessions.ConfigureReauth(10 * time.Minute)

	// Non-2FA user: login satisfies window; expires after 10m; password refreshes it.
	res, err := e.svc.Sessions.Login(e.ctx, "alice", testPW, LoginMeta{IP: "203.0.113.5"})
	e.must(err)
	if e.svc.Sessions.NeedsReauth(res.Session) {
		t.Fatal("fresh login should not need reauth")
	}
	clk.advanceDuration(10 * time.Minute)
	if !e.svc.Sessions.NeedsReauth(res.Session) {
		t.Fatal("should need reauth after 10m")
	}
	// Empty / wrong password fails with field="password".
	if _, err := e.svc.Sessions.Reauth(e.ctx, e.alice, res.Session, "", "", "203.0.113.5"); domain.FieldOf(err) != "password" {
		t.Errorf("empty password err = %v", err)
	}
	if _, err := e.svc.Sessions.Reauth(e.ctx, e.alice, res.Session, "wrong-pass", "", "203.0.113.5"); domain.FieldOf(err) != "password" {
		t.Errorf("wrong password err = %v", err)
	}
	// Correct password refreshes window.
	out, err := e.svc.Sessions.Reauth(e.ctx, e.alice, res.Session, testPW, "", "203.0.113.5")
	e.must(err)
	if out.Method != "password" || !out.ExpiresAt.Equal(clk.now().Add(10*time.Minute)) {
		t.Fatalf("reauth out = %+v", out)
	}
	if e.svc.Sessions.NeedsReauth(res.Session) {
		t.Fatal("should not need reauth right after reauth")
	}

	// Pre-0081 session (missing web_session_security row) needs reauth, and Reauth upserts row.
	_, err = e.st.DB().Exec(`DELETE FROM web_session_security WHERE session_id = ?`, res.Session.ID)
	e.must(err)
	_, legacySess, err := e.svc.Sessions.Authenticate(e.ctx, res.Token)
	e.must(err)
	if !e.svc.Sessions.NeedsReauth(legacySess) {
		t.Fatal("pre-0081 session with NULL reauth_at must require reauth")
	}
	_, err = e.svc.Sessions.Reauth(e.ctx, e.alice, legacySess, testPW, "", "203.0.113.5")
	e.must(err)
	_, afterLegacy, err := e.svc.Sessions.Authenticate(e.ctx, res.Token)
	e.must(err)
	if e.svc.Sessions.NeedsReauth(afterLegacy) {
		t.Fatal("reauth should upsert web_session_security row")
	}

	// Enable 2FA for Alice: cannot downgrade to password-only; must use TOTP or recovery code.
	sec, codes := enrol(e, clk, e.alice)
	clk.advanceDuration(11 * time.Minute)
	if _, err := e.svc.Sessions.Reauth(e.ctx, e.alice, afterLegacy, testPW, "", "203.0.113.5"); domain.FieldOf(err) != "code" {
		t.Errorf("2FA user must not downgrade to password-only, got %v", err)
	}
	// Wrong code returns field="code" (NOT ErrUnauthenticated) and writes auth.reauth_failed.
	if _, err := e.svc.Sessions.Reauth(e.ctx, e.alice, afterLegacy, "", "000000", "203.0.113.5"); domain.FieldOf(err) != "code" || errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("wrong TOTP code should be invalid field=code, got %v", err)
	}
	// Valid TOTP succeeds; replay of same step fails.
	clk.advance(1)
	code := totp.Code(sec, clk.step())
	out, err = e.svc.Sessions.Reauth(e.ctx, e.alice, afterLegacy, "", code, "203.0.113.5")
	e.must(err)
	if out.Method != "totp" {
		t.Errorf("method = %q, want totp", out.Method)
	}
	if _, err := e.svc.Sessions.Reauth(e.ctx, e.alice, afterLegacy, "", code, "203.0.113.5"); domain.FieldOf(err) != "code" {
		t.Errorf("replayed TOTP should fail, got %v", err)
	}
	// Recovery code succeeds once.
	out, err = e.svc.Sessions.Reauth(e.ctx, e.alice, afterLegacy, "", codes[0], "203.0.113.5")
	e.must(err)
	if out.Method != "recovery_code" {
		t.Errorf("method = %q, want recovery_code", out.Method)
	}
	if _, err := e.svc.Sessions.Reauth(e.ctx, e.alice, afterLegacy, "", codes[0], "203.0.113.5"); domain.FieldOf(err) != "code" {
		t.Errorf("reused recovery code should fail, got %v", err)
	}

	// Verify audit entries include auth.reauth and auth.reauth_failed with ip.
	var okCnt, failCnt int
	e.must(e.st.DB().QueryRow(`SELECT count(*) FROM audit_log WHERE action = 'auth.reauth' AND meta LIKE '%"ip":"203.0.113.5"%'`).Scan(&okCnt))
	e.must(e.st.DB().QueryRow(`SELECT count(*) FROM audit_log WHERE action = 'auth.reauth_failed' AND meta LIKE '%"ip":"203.0.113.5"%'`).Scan(&failCnt))
	if okCnt < 4 || failCnt < 2 {
		t.Errorf("expected reauth audit entries, got ok=%d fail=%d", okCnt, failCnt)
	}
}

func containsSubstr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
