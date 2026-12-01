package service

import (
	"crypto/rand"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/totp"
)

const testPW = "s3cure-enough-pw"

// fakeClock is a settable clock for TOTP steps.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) step() int64    { return totp.Step(c.now()) }
func (c *fakeClock) advance(steps int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(time.Duration(steps) * totp.Period * time.Second)
}

// mfaEnv is a service env with a secret box, a fixed clock and alice's
// password set.
func mfaEnv(t *testing.T) (*env, *fakeClock) {
	e := newEnv(t)
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	box, err := provider.NewSecretBox(key)
	e.must(err)
	e.svc.MFA.Configure("Quipu (test)", func() (Sealer, error) { return box, nil })
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	e.svc.MFA.SetClock(clk.now)
	e.must(e.svc.Users.SetPassword(e.ctx, domain.SystemPrincipal(), e.alice.UserID, testPW))
	return e, clk
}

// enrol sets up and confirms TOTP for p and returns the secret and codes.
func enrol(e *env, clk *fakeClock, p *domain.Principal) ([]byte, []string) {
	e.t.Helper()
	setup, err := e.svc.MFA.BeginSetup(e.ctx, p, testPW)
	e.must(err)
	secret, err := totp.DecodeSecret(setup.Secret)
	e.must(err)
	codes, err := e.svc.MFA.Confirm(e.ctx, p, totp.Code(secret, clk.step()))
	e.must(err)
	return secret, codes
}

func TestMFAEnrolment(t *testing.T) {
	e, clk := mfaEnv(t)
	if _, err := e.svc.MFA.BeginSetup(e.ctx, e.alice, "wrong-password"); domain.FieldOf(err) != "password" {
		t.Fatalf("wrong password: %v", err)
	}
	setup, err := e.svc.MFA.BeginSetup(e.ctx, e.alice, testPW)
	e.must(err)
	if setup.Account != "alice" || setup.Digits != 6 || setup.Period != 30 || setup.Issuer != "Quipu (test)" {
		t.Errorf("setup = %+v", setup)
	}
	secret, _ := totp.DecodeSecret(setup.Secret)
	// The secret is stored encrypted, never in clear.
	row, err := e.st.GetUserTOTP(e.ctx, e.alice.UserID)
	e.must(err)
	if row.ConfirmedAt != nil || row.SecretEnc == setup.Secret || len(row.SecretEnc) < 40 {
		t.Errorf("stored row = %+v", row)
	}
	st, _ := e.svc.MFA.Status(e.ctx, e.alice)
	if st.Enabled || !st.Pending {
		t.Errorf("status before confirm = %+v", st)
	}
	if _, err := e.svc.MFA.Confirm(e.ctx, e.alice, "000000"); domain.FieldOf(err) != "code" {
		t.Fatalf("bad code: %v", err)
	}
	codes, err := e.svc.MFA.Confirm(e.ctx, e.alice, totp.Code(secret, clk.step()))
	e.must(err)
	if len(codes) != RecoveryCodeCount || len(codes[0]) != 19 {
		t.Fatalf("codes = %v", codes)
	}
	st, _ = e.svc.MFA.Status(e.ctx, e.alice)
	if !st.Enabled || st.RecoveryCodesRemaining != 10 {
		t.Errorf("status = %+v", st)
	}
	u, _ := e.svc.Users.Get(e.ctx, e.alice.UserID)
	if !u.TOTPEnabled {
		t.Error("user.totp_enabled not set")
	}
	if _, err := e.svc.MFA.BeginSetup(e.ctx, e.alice, testPW); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("second setup: %v", err)
	}
	// Agents cannot manage two-factor authentication.
	ag := e.agent(e.alice, "bot", domain.PermRead, e.proj)
	if _, err := e.svc.MFA.Status(e.ctx, ag); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent: %v", err)
	}
}

func TestMFALoginReplayAndRecovery(t *testing.T) {
	e, clk := mfaEnv(t)
	secret, codes := enrol(e, clk, e.alice)
	meta := LoginMeta{IP: "127.0.0.1"}

	res, err := e.svc.Sessions.Login(e.ctx, "alice", testPW, meta)
	e.must(err)
	if res.Challenge == nil || res.Session != nil || res.Token != "" {
		t.Fatalf("login with 2FA opened a session: %+v", res)
	}
	// The code that confirmed the enrolment (same step) is a replay.
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, totp.Code(secret, clk.step()), meta); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("replayed code: %v", err)
	}
	clk.advance(1)
	code := totp.Code(secret, clk.step())
	done, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, code, meta)
	e.must(err)
	if done.Session == nil || done.Token == "" {
		t.Fatal("no session")
	}
	// The challenge is used up, and the code cannot be used again.
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, code, meta); !errors.Is(err, ErrMFAChallengeExpired) {
		t.Errorf("reused challenge: %v", err)
	}
	res, _ = e.svc.Sessions.Login(e.ctx, "alice", testPW, meta)
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, code, meta); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("same code twice: %v", err)
	}
	// An older step inside the window is refused too once a later one was used.
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, totp.Code(secret, clk.step()-1), meta); err == nil {
		t.Error("older step accepted")
	}

	// Recovery codes: accepted once, case and dashes do not matter.
	res, _ = e.svc.Sessions.Login(e.ctx, "alice", testPW, meta)
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, " "+upper(codes[0])+" ", meta); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	res, _ = e.svc.Sessions.Login(e.ctx, "alice", testPW, meta)
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, codes[0], meta); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("used recovery code: %v", err)
	}
	st, _ := e.svc.MFA.Status(e.ctx, e.alice)
	if st.RecoveryCodesRemaining != 9 {
		t.Errorf("remaining = %d", st.RecoveryCodesRemaining)
	}
	// Audit trail.
	for _, action := range []string{"auth.2fa_setup", "auth.2fa_enable", "auth.2fa_challenge", "auth.2fa_failed", "auth.2fa_recovery_code_used"} {
		if n := countAudit(e, action); n == 0 {
			t.Errorf("no %s audit entry", action)
		}
	}
}

func upper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
	}
	return string(b)
}

func countAudit(e *env, action string) int {
	var n int
	e.must(e.st.DB().QueryRowContext(e.ctx, `SELECT count(*) FROM audit_log WHERE action = ?`, action).Scan(&n))
	return n
}

func TestMFARateLimitAndChallengeAttempts(t *testing.T) {
	e, clk := mfaEnv(t)
	secret, _ := enrol(e, clk, e.alice)
	clk.advance(1)
	meta := LoginMeta{}
	res, _ := e.svc.Sessions.Login(e.ctx, "alice", testPW, meta)
	for i := range mfaChallengeAttempts {
		_, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, "999999", meta)
		if !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// The challenge is gone after mfaChallengeAttempts wrong codes.
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, totp.Code(secret, clk.step()), meta); !errors.Is(err, ErrMFAChallengeExpired) {
		t.Fatalf("exhausted challenge: %v", err)
	}
	// The per-user allowance (burst mfaBurst = 5) is used up as well, so a
	// fresh challenge is rate limited even with the right code.
	res, _ = e.svc.Sessions.Login(e.ctx, "alice", testPW, meta)
	_, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, totp.Code(secret, clk.step()), meta)
	var rl *domain.RateLimitError
	if !errors.As(err, &rl) || rl.Wait <= 0 {
		t.Fatalf("rate limit: %v", err)
	}
	// After the allowance recovers, the right code works.
	e.svc.MFA.lim.now = func() time.Time { return time.Now().Add(2 * mfaEvery) }
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, totp.Code(secret, clk.step()), meta); err != nil {
		t.Fatalf("after recovery: %v", err)
	}
}

func TestMFAChallengeExpires(t *testing.T) {
	e, clk := mfaEnv(t)
	enrol(e, clk, e.alice)
	res, _ := e.svc.Sessions.Login(e.ctx, "alice", testPW, LoginMeta{})
	e.svc.Sessions.chMu.Lock()
	for _, pl := range e.svc.Sessions.challenges {
		pl.expires = time.Now().Add(-time.Second)
	}
	e.svc.Sessions.chMu.Unlock()
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, res.Challenge.Token, "123456", LoginMeta{}); !errors.Is(err, ErrMFAChallengeExpired) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := e.svc.Sessions.CompleteLogin(e.ctx, "qm_unknown", "123456", LoginMeta{}); !errors.Is(err, ErrMFAChallengeExpired) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestMFADisableRegenerateReset(t *testing.T) {
	e, clk := mfaEnv(t)
	secret, _ := enrol(e, clk, e.alice)
	clk.advance(1)
	if err := e.svc.MFA.Disable(e.ctx, e.alice, "nope-nope-nope", totp.Code(secret, clk.step())); domain.FieldOf(err) != "password" {
		t.Fatalf("disable with wrong password: %v", err)
	}
	codes, err := e.svc.MFA.RegenerateRecoveryCodes(e.ctx, e.alice, testPW, totp.Code(secret, clk.step()))
	e.must(err)
	clk.advance(1)
	e.must(e.svc.MFA.Disable(e.ctx, e.alice, testPW, codes[3]))
	if on, _ := e.svc.MFA.Enabled(e.ctx, e.alice.UserID); on {
		t.Fatal("still enabled")
	}

	// Reset: another admin or the system; not yourself.
	enrol(e, clk, e.alice)
	bob := e.user("bob")
	if err := e.svc.MFA.Reset(e.ctx, bob, e.alice.UserID); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("non-admin reset: %v", err)
	}
	if err := e.svc.MFA.Reset(e.ctx, e.alice, e.alice.UserID); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("self reset: %v", err)
	}
	e.must(e.svc.MFA.Reset(e.ctx, domain.SystemPrincipal(), e.alice.UserID))
	if on, _ := e.svc.MFA.Enabled(e.ctx, e.alice.UserID); on {
		t.Fatal("reset did not remove it")
	}
	if n := countAudit(e, "user.2fa_reset"); n != 1 {
		t.Errorf("reset audit entries: %d", n)
	}
	if n := countAudit(e, "auth.2fa_disable"); n != 1 {
		t.Errorf("disable audit entries: %d", n)
	}
}

func TestRequire2FAAndForcedPasswordChange(t *testing.T) {
	e, clk := mfaEnv(t)
	// Requiring 2FA needs the admin's own 2FA first.
	if _, err := e.svc.MFA.UpdateSettings(e.ctx, e.alice, SecuritySettings{Require2FA: true}); !errors.Is(err, domain.ErrConflict) {
		t.Fatalf("require without own 2FA: %v", err)
	}
	enrol(e, clk, e.alice)
	_, err := e.svc.MFA.UpdateSettings(e.ctx, e.alice, SecuritySettings{Require2FA: true})
	e.must(err)

	// An admin-created user with a password must change it, then enrol.
	u, err := e.svc.Users.CreateWithProject(e.ctx, e.alice, AdminCreateUserInput{Username: "carol", Password: "initial-pass-1"})
	e.must(err)
	if !u.MustChangePassword {
		t.Fatal("created user must change the password")
	}
	res, err := e.svc.Sessions.Login(e.ctx, "carol", "initial-pass-1", LoginMeta{})
	e.must(err)
	if got := res.Session.RequiredActions; len(got) != 2 || got[0] != ActionChangePassword || got[1] != ActionEnroll2FA {
		t.Fatalf("required actions = %v", got)
	}
	p := PrincipalFor(u)
	if err := e.svc.Sessions.ChangePassword(e.ctx, p, "initial-pass-1", "initial-pass-1", res.Session.ID); domain.FieldOf(err) != "new_password" {
		t.Errorf("same password: %v", err)
	}
	if err := e.svc.Sessions.ChangePassword(e.ctx, p, "initial-pass-1", "carol", res.Session.ID); domain.FieldOf(err) != "new_password" {
		t.Errorf("username as password: %v", err)
	}
	e.must(e.svc.Sessions.ChangePassword(e.ctx, p, "initial-pass-1", "carols-own-pass", res.Session.ID))
	_, sess, err := e.svc.Sessions.Authenticate(e.ctx, res.Token)
	e.must(err)
	if got := sess.RequiredActions; len(got) != 1 || got[0] != ActionEnroll2FA {
		t.Fatalf("after password change = %v", got)
	}
	// Disabling while required is refused.
	if err := e.svc.MFA.Disable(e.ctx, e.alice, testPW, "123456"); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("disable while required: %v", err)
	}
	// Explicitly not temporary; existing users are unaffected.
	no := false
	u2, err := e.svc.Users.CreateWithProject(e.ctx, e.alice, AdminCreateUserInput{Username: "dave", Password: "daves-pass-1", MustChangePassword: &no})
	e.must(err)
	if u2.MustChangePassword {
		t.Error("must_change_password=false ignored")
	}
	// An administrator resetting someone's password makes it temporary;
	// your own never is.
	e.must(e.svc.Users.SetPasswordWith(e.ctx, e.alice, u2.ID, "reset-by-admin-1", true))
	u2, _ = e.svc.Users.Get(e.ctx, u2.ID)
	if !u2.MustChangePassword {
		t.Error("admin reset not temporary")
	}
	e.must(e.svc.Users.SetPasswordWith(e.ctx, PrincipalFor(u2), u2.ID, "daves-new-pass-2", true))
	u2, _ = e.svc.Users.Get(e.ctx, u2.ID)
	if u2.MustChangePassword {
		t.Error("own password marked temporary")
	}
}

func TestPasswordPolicy(t *testing.T) {
	for _, tc := range []struct {
		user, pw string
		ok       bool
	}{
		{"alice", "short", false},
		{"alice", "password123", false},
		{"alice", "PassWord123", false},
		{"alice", "change me now", false},
		{"alexander", "Alexander", false},
		{"alexander", "rednaxela", false},
		{"alice", "alice-in-wonderland", true},
		{"alice", "correct horse battery", true},
	} {
		err := ValidatePasswordFor(tc.user, tc.pw)
		if (err == nil) != tc.ok {
			t.Errorf("%s/%q: %v", tc.user, tc.pw, err)
		}
	}
}

// Users created before the migration keep working without any flag.
func TestUserSecurityColumnsDefault(t *testing.T) {
	e := newEnv(t)
	var must int
	e.must(e.st.DB().QueryRowContext(e.ctx, `SELECT must_change_password FROM users WHERE id = ?`, e.alice.UserID).Scan(&must))
	u, err := e.svc.Users.Get(e.ctx, e.alice.UserID)
	e.must(err)
	if must != 0 || u.MustChangePassword || u.TOTPEnabled {
		t.Errorf("defaults: %d %+v", must, u)
	}
}
