package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/totp"
)

// Two-factor authentication (TOTP, RFC 6238) for Web sign-in: enrolment,
// verification with replay protection and rate limiting, one-time recovery
// codes, administrator reset, and the instance setting that requires it.
// Agents (API keys, OAuth access tokens) are not affected: they are not
// people signing in. Issuing an agent key with `quipu login` goes through
// the OAuth sign-in page and therefore through the second factor.

// Sealer encrypts secrets at rest (provider.SecretBox: AES-256-GCM under the
// instance master key, secret.key).
type Sealer interface {
	Seal(plaintext, aad []byte) ([]byte, error)
	Open(sealed, aad []byte) ([]byte, error)
}

// RecoveryCodeCount is how many recovery codes are issued at a time.
const RecoveryCodeCount = 10

// MFA verification limits per user: failed codes allowed in a burst, and
// how fast the allowance recovers. Shared by the Web login, the OAuth
// sign-in page and the enrolment/disable checks, so that switching entry
// points does not buy an attacker more guesses.
var (
	mfaBurst = 5
	mfaEvery = time.Minute
)

// settingSecurity is the instance_settings key of SecuritySettings.
const settingSecurity = "security"

// SecuritySettings are instance-wide security settings changed by
// administrators.
type SecuritySettings struct {
	// Require2FA makes every user with a password set up two-factor
	// authentication: after signing in, users without it can only enrol.
	Require2FA bool `json:"require_2fa"`
}

// MFAStatus is a user's two-factor state.
type MFAStatus struct {
	Enabled   bool       `json:"enabled"`
	EnabledAt *time.Time `json:"enabled_at,omitempty"`
	// Pending is true between setup and confirmation.
	Pending bool `json:"pending,omitempty"`
	// RecoveryCodesRemaining counts unused recovery codes.
	RecoveryCodesRemaining int `json:"recovery_codes_remaining"`
	// Required is true when the instance requires two-factor authentication.
	Required bool `json:"required"`
}

// MFASetup is returned when enrolment starts: the secret to scan or type
// into an authenticator app.
type MFASetup struct {
	// Secret is the base32 key, for typing in by hand.
	Secret string `json:"secret"`
	// URI is the otpauth:// key URI encoded in the QR code.
	URI       string `json:"otpauth_uri"`
	Issuer    string `json:"issuer"`
	Account   string `json:"account"`
	Algorithm string `json:"algorithm"`
	Digits    int    `json:"digits"`
	Period    int    `json:"period"`
}

var errBadCode = domain.Unauthenticatedf("invalid authentication code")

// MFAService manages two-factor authentication.
type MFAService struct {
	base
	mu     sync.Mutex
	sealer func() (Sealer, error)
	issuer string
	now    func() time.Time
	lim    *failLimiter
}

func newMFAService(b base) *MFAService {
	return &MFAService{base: b, issuer: "Quipu", now: domain.Now, lim: newFailLimiter(mfaBurst, mfaEvery)}
}

// Configure sets the issuer shown in authenticator apps and how to obtain
// the sealer for TOTP secrets (loaded lazily; most commands never need it).
func (s *MFAService) Configure(issuer string, sealer func() (Sealer, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if issuer = strings.TrimSpace(issuer); issuer != "" {
		s.issuer = issuer
	}
	s.sealer = sealer
}

// SetClock replaces the clock used for TOTP time steps (tests).
func (s *MFAService) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

func (s *MFAService) clock() time.Time {
	s.mu.Lock()
	f := s.now
	s.mu.Unlock()
	return f()
}

func (s *MFAService) box() (Sealer, error) {
	s.mu.Lock()
	f := s.sealer
	s.mu.Unlock()
	if f == nil {
		return nil, errors.New("two-factor authentication: no secret key configured")
	}
	return f()
}

func totpAAD(userID string) []byte { return []byte("totp:" + userID) }

// Settings returns the instance security settings.
func (s *MFAService) Settings(ctx context.Context) (*SecuritySettings, error) {
	var out SecuritySettings
	if _, err := s.st.GetInstanceSetting(ctx, settingSecurity, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Required reports whether the instance requires two-factor authentication.
// Errors count as "not required" here (logged) so that a broken settings row
// cannot lock everybody out; the setting itself is validated on write.
func (s *MFAService) Required(ctx context.Context) bool {
	st, err := s.Settings(ctx)
	if err != nil {
		s.log.Warn("read security settings", "err", err)
		return false
	}
	return st.Require2FA
}

// UpdateSettings changes the security settings (administrators only). An
// administrator can require two-factor authentication only after enabling
// it themself, so that the change cannot lock them out of the Web UI.
func (s *MFAService) UpdateSettings(ctx context.Context, p *domain.Principal, in SecuritySettings) (*SecuritySettings, error) {
	if err := requireAdmin(p); err != nil {
		return nil, err
	}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		var cur SecuritySettings
		if _, err := q.GetInstanceSetting(ctx, settingSecurity, &cur); err != nil {
			return err
		}
		if in.Require2FA && !cur.Require2FA && p.Type == domain.ActorUser {
			t, err := q.GetUserTOTP(ctx, p.UserID)
			if errors.Is(err, domain.ErrNotFound) || (err == nil && t.ConfirmedAt == nil) {
				return domain.Conflictf("enable two-factor authentication for your own account before requiring it for everyone")
			}
			if err != nil {
				return err
			}
		}
		if err := q.PutInstanceSetting(ctx, settingSecurity, in); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "settings.security", "settings", settingSecurity, "",
			map[string]any{"require_2fa": []bool{cur.Require2FA, in.Require2FA}})
	})
	if err != nil {
		return nil, err
	}
	return &in, nil
}

// Status returns the caller's two-factor state.
func (s *MFAService) Status(ctx context.Context, p *domain.Principal) (*MFAStatus, error) {
	if err := requireSignedInUser(p); err != nil {
		return nil, err
	}
	out := &MFAStatus{Required: s.Required(ctx)}
	t, err := s.st.GetUserTOTP(ctx, p.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	out.Enabled, out.EnabledAt, out.Pending = t.ConfirmedAt != nil, t.ConfirmedAt, t.ConfirmedAt == nil
	if out.Enabled {
		if out.RecoveryCodesRemaining, err = s.st.CountRecoveryCodes(ctx, p.UserID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func requireSignedInUser(p *domain.Principal) error {
	if err := requireUser(p); err != nil {
		return err
	}
	if p.Type != domain.ActorUser {
		return domain.Forbiddenf("only a signed-in user can manage their two-factor authentication")
	}
	return nil
}

// checkPassword verifies the caller's password for a sensitive change.
// Failures count against the same per-user allowance as codes.
func (s *MFAService) checkPassword(ctx context.Context, userID, password string) error {
	if err := s.lim.check(userID); err != nil {
		return err
	}
	hash, err := s.st.GetPasswordHash(ctx, userID)
	if err != nil {
		return err
	}
	if hash == "" || password == "" || len(password) > 4*MaxPasswordLen || !VerifyPassword(hash, password) {
		s.lim.fail(userID)
		return domain.InvalidFieldf("password", "password is incorrect")
	}
	return nil
}

// BeginSetup starts enrolment after checking the caller's password: it
// stores a new pending secret (replacing an unconfirmed one) and returns it.
// Two-factor authentication is enabled by Confirm.
func (s *MFAService) BeginSetup(ctx context.Context, p *domain.Principal, password string) (*MFASetup, error) {
	if err := requireSignedInUser(p); err != nil {
		return nil, err
	}
	if err := s.checkPassword(ctx, p.UserID, password); err != nil {
		return nil, err
	}
	box, err := s.box()
	if err != nil {
		return nil, err
	}
	secret, err := totp.NewSecret()
	if err != nil {
		return nil, err
	}
	sealed, err := box.Seal(secret, totpAAD(p.UserID))
	if err != nil {
		return nil, err
	}
	u, err := s.st.GetUser(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.PutPendingTOTP(ctx, p.UserID, base64.StdEncoding.EncodeToString(sealed), s.clock()); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "auth.2fa_setup", "user", p.UserID, "", nil)
	})
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	issuer := s.issuer
	s.mu.Unlock()
	return &MFASetup{
		Secret: totp.EncodeSecret(secret), URI: totp.URI(issuer, u.Username, secret),
		Issuer: issuer, Account: u.Username, Algorithm: "SHA1", Digits: totp.Digits, Period: totp.Period,
	}, nil
}

// Confirm completes enrolment with a code from the authenticator app and
// returns RecoveryCodeCount new one-time recovery codes (shown only now).
func (s *MFAService) Confirm(ctx context.Context, p *domain.Principal, code string) ([]string, error) {
	if err := requireSignedInUser(p); err != nil {
		return nil, err
	}
	if err := s.lim.check(p.UserID); err != nil {
		return nil, err
	}
	t, err := s.st.GetUserTOTP(ctx, p.UserID)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, domain.Conflictf("start the setup first (POST /v1/auth/2fa/setup)")
	}
	if err != nil {
		return nil, err
	}
	if t.ConfirmedAt != nil {
		return nil, domain.Conflictf("two-factor authentication is already enabled")
	}
	secret, err := s.openSecret(t)
	if err != nil {
		return nil, err
	}
	step, ok := totp.Match(secret, code, s.clock(), t.LastStep)
	if !ok {
		s.lim.fail(p.UserID)
		_ = s.st.InsertAudit(ctx, &store.AuditEntry{Actor: p.Actor(), Action: "auth.2fa_failed", TargetType: "user",
			TargetID: p.UserID, Meta: map[string]any{"during": "setup"}})
		return nil, domain.InvalidFieldf("code", "invalid code; check the time on your device and try the current code")
	}
	codes, hashes, err := newRecoveryCodes(p.UserID)
	if err != nil {
		return nil, err
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		now := s.clock()
		if err := q.ConfirmTOTP(ctx, p.UserID, step, now); err != nil {
			return err
		}
		if err := q.ReplaceRecoveryCodes(ctx, p.UserID, hashes, now); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "auth.2fa_enable", "user", p.UserID, "", nil)
	})
	if err != nil {
		return nil, err
	}
	s.lim.reset(p.UserID)
	return codes, nil
}

// Disable turns two-factor authentication off for the caller after checking
// their password and a current code (or a recovery code). Not allowed while
// the instance requires it.
func (s *MFAService) Disable(ctx context.Context, p *domain.Principal, password, code string) error {
	if err := requireSignedInUser(p); err != nil {
		return err
	}
	if s.Required(ctx) {
		return domain.Conflictf("two-factor authentication is required on this server; ask an administrator to reset it if you lost your device")
	}
	if err := s.checkPassword(ctx, p.UserID, password); err != nil {
		return err
	}
	method, err := s.Verify(ctx, p.UserID, code)
	if err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		if _, err := q.DeleteUserTOTP(ctx, p.UserID); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "auth.2fa_disable", "user", p.UserID, "", map[string]any{"method": method})
	})
}

// RegenerateRecoveryCodes replaces the caller's recovery codes after
// checking their password and a current code.
func (s *MFAService) RegenerateRecoveryCodes(ctx context.Context, p *domain.Principal, password, code string) ([]string, error) {
	if err := requireSignedInUser(p); err != nil {
		return nil, err
	}
	if err := s.checkPassword(ctx, p.UserID, password); err != nil {
		return nil, err
	}
	if _, err := s.Verify(ctx, p.UserID, code); err != nil {
		return nil, err
	}
	codes, hashes, err := newRecoveryCodes(p.UserID)
	if err != nil {
		return nil, err
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.ReplaceRecoveryCodes(ctx, p.UserID, hashes, s.clock()); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "auth.2fa_recovery_codes", "user", p.UserID, "", nil)
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

// Reset removes a user's two-factor authentication (lost device) and
// revokes all of the user's Web sessions. Allowed for another administrator
// and for the local CLI (system principal); users turn off their own with
// Disable. If the instance requires two-factor authentication the user
// enrols again at their next sign-in.
func (s *MFAService) Reset(ctx context.Context, p *domain.Principal, userID string) error {
	if err := requireAdmin(p); err != nil {
		return err
	}
	if p.Type == domain.ActorUser && p.UserID == userID {
		return domain.Conflictf("administrators cannot reset their own two-factor authentication; turn it off in your account settings, or ask another administrator")
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		u, err := q.GetUser(ctx, userID)
		if err != nil {
			return err
		}
		had, err := q.DeleteUserTOTP(ctx, u.ID)
		if err != nil {
			return err
		}
		revoked, err := q.DeleteUserWebSessions(ctx, u.ID, "")
		if err != nil {
			return err
		}
		return s.audit(ctx, q, p, "user.2fa_reset", "user", u.ID, "", map[string]any{
			"username": u.Username, "was_enabled": had, "sessions_revoked": revoked,
		})
	})
}

// Enabled reports whether the user has confirmed two-factor authentication.
func (s *MFAService) Enabled(ctx context.Context, userID string) (bool, error) {
	t, err := s.st.GetUserTOTP(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return t.ConfirmedAt != nil, nil
}

// Verify checks a second-factor code of a user with confirmed two-factor
// authentication: a current TOTP code (each time step is accepted once) or
// an unused recovery code (used up). It returns the method ("totp" or
// "recovery_code"). Failures are rate limited per user
// (domain.ErrRateLimited) and audited.
func (s *MFAService) Verify(ctx context.Context, userID, code string) (string, error) {
	if err := s.lim.check(userID); err != nil {
		return "", err
	}
	method, ok, err := s.verify(ctx, userID, code)
	if err != nil {
		return "", err
	}
	if !ok {
		s.lim.fail(userID)
		_ = s.st.InsertAudit(ctx, &store.AuditEntry{Actor: domain.Actor{Type: domain.ActorUser, ID: userID},
			Action: "auth.2fa_failed", TargetType: "user", TargetID: userID, Meta: map[string]any{"method": method}})
		return "", errBadCode
	}
	s.lim.reset(userID)
	return method, nil
}

func (s *MFAService) verify(ctx context.Context, userID, code string) (string, bool, error) {
	t, err := s.st.GetUserTOTP(ctx, userID)
	if errors.Is(err, domain.ErrNotFound) {
		return "totp", false, nil
	}
	if err != nil {
		return "", false, err
	}
	if t.ConfirmedAt == nil {
		return "totp", false, nil
	}
	now := s.clock()
	if totp.LooksLikeCode(code) {
		secret, err := s.openSecret(t)
		if err != nil {
			return "", false, err
		}
		step, ok := totp.Match(secret, code, now, t.LastStep)
		if !ok {
			return "totp", false, nil
		}
		ok, err = s.st.UseTOTPStep(ctx, userID, step, now)
		return "totp", ok, err
	}
	norm, ok := normalizeRecoveryCode(code)
	if !ok {
		return "recovery_code", false, nil
	}
	used, err := s.st.UseRecoveryCode(ctx, userID, recoveryHash(userID, norm), now)
	if err != nil || !used {
		return "recovery_code", false, err
	}
	left, err := s.st.CountRecoveryCodes(ctx, userID)
	if err != nil {
		return "", false, err
	}
	_ = s.st.InsertAudit(ctx, &store.AuditEntry{Actor: domain.Actor{Type: domain.ActorUser, ID: userID},
		Action: "auth.2fa_recovery_code_used", TargetType: "user", TargetID: userID, Meta: map[string]any{"remaining": left}})
	return "recovery_code", true, nil
}

func (s *MFAService) openSecret(t *store.UserTOTP) ([]byte, error) {
	box, err := s.box()
	if err != nil {
		return nil, err
	}
	sealed, err := base64.StdEncoding.DecodeString(t.SecretEnc)
	if err != nil {
		return nil, fmt.Errorf("two-factor secret of user %s: %w", t.UserID, err)
	}
	secret, err := box.Open(sealed, totpAAD(t.UserID))
	if err != nil {
		return nil, fmt.Errorf("two-factor secret of user %s: %w", t.UserID, err)
	}
	return secret, nil
}

// ---- recovery codes ----

var recoveryEnc = base32.StdEncoding.WithPadding(base32.NoPadding)

// newRecoveryCodes returns RecoveryCodeCount codes (80 random bits each,
// shown as xxxx-xxxx-xxxx-xxxx in lowercase base32) and their hashes.
func newRecoveryCodes(userID string) (codes, hashes []string, err error) {
	for range RecoveryCodeCount {
		b := make([]byte, 10)
		if _, err := rand.Read(b); err != nil {
			return nil, nil, err
		}
		s := strings.ToLower(recoveryEnc.EncodeToString(b)) // 16 characters
		codes = append(codes, s[0:4]+"-"+s[4:8]+"-"+s[8:12]+"-"+s[12:16])
		hashes = append(hashes, recoveryHash(userID, s))
	}
	return codes, hashes, nil
}

// normalizeRecoveryCode lowercases a typed recovery code and removes
// separators; ok is false when it cannot be one.
func normalizeRecoveryCode(code string) (string, bool) {
	s := strings.ToLower(totp.Normalize(code))
	if len(s) != 16 {
		return "", false
	}
	if _, err := recoveryEnc.DecodeString(strings.ToUpper(s)); err != nil {
		return "", false
	}
	return s, true
}

// recoveryHash is the stored form of a recovery code. The codes carry 80
// random bits, so a fast hash is enough; the user id is mixed in so equal
// hashes cannot be correlated across users.
func recoveryHash(userID, norm string) string {
	sum := sha256.Sum256([]byte("quipu-recovery:" + userID + ":" + norm))
	return hex.EncodeToString(sum[:])
}

// ---- rate limiting ----

// failLimiter is an in-memory token bucket per key consumed by failures.
type failLimiter struct {
	mu       sync.Mutex
	capacity float64
	every    time.Duration
	buckets  map[string]*failBucket
	now      func() time.Time
}

type failBucket struct {
	tokens float64
	last   time.Time
}

func newFailLimiter(capacity int, every time.Duration) *failLimiter {
	return &failLimiter{capacity: float64(capacity), every: every, buckets: map[string]*failBucket{}, now: time.Now}
}

func (l *failLimiter) refill(key string) *failBucket {
	now := l.now()
	b, ok := l.buckets[key]
	if !ok {
		if len(l.buckets) >= 10000 {
			for k, ob := range l.buckets {
				if ob.tokens+float64(now.Sub(ob.last))/float64(l.every) >= l.capacity {
					delete(l.buckets, k)
				}
			}
		}
		b = &failBucket{tokens: l.capacity, last: now}
		l.buckets[key] = b
		return b
	}
	b.tokens = math.Min(l.capacity, b.tokens+float64(now.Sub(b.last))/float64(l.every))
	b.last = now
	return b
}

func (l *failLimiter) check(key string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	if b.tokens >= 1 {
		return nil
	}
	wait := time.Duration((1 - b.tokens) * float64(l.every))
	return domain.RateLimited(wait, "too many failed attempts; retry in %s", wait.Round(time.Second))
}

func (l *failLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.refill(key)
	b.tokens = math.Max(0, b.tokens-1)
}

func (l *failLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.buckets, key)
}
