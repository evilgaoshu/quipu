package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Web session defaults (see config.AuthConfig).
const (
	DefaultSessionIdle   = 7 * 24 * time.Hour
	DefaultSessionMaxAge = 30 * 24 * time.Hour
	DefaultReauthWindow  = 10 * time.Minute
	// sessionTouchInterval limits how often a session's expiry is extended,
	// keeping the authentication hot path mostly read-only.
	sessionTouchInterval = time.Minute
	// SessionTokenPrefix marks Quipu session tokens (cookie values).
	SessionTokenPrefix = "qs_"
)

// SessionService manages Web UI login sessions: password login, cookie
// token authentication with sliding expiry, CSRF tokens, logout, session
// listing/revocation, and step-up re-authentication.
type SessionService struct {
	base
	users *UserService
	mfa   *MFAService

	mu           sync.RWMutex
	idle         time.Duration
	maxAge       time.Duration
	reauthWindow time.Duration
	now          func() time.Time

	// Sign-ins waiting for their second factor, by token hash.
	chMu       sync.Mutex
	challenges map[string]*pendingLogin
}

// Second-factor challenge limits: how long the password step stays valid,
// how many codes may be tried against one challenge, and how many
// challenges are kept in memory at most.
const (
	MFAChallengeTTL       = 5 * time.Minute
	mfaChallengeAttempts  = 5
	maxPendingChallenges  = 10000
	mfaChallengeTokenPref = "qm_"
)

type pendingLogin struct {
	userID   string
	expires  time.Time
	attempts int
}

// Required actions of a session: until they are done, the session can only
// reach the endpoints that complete them (see the auth API).
const (
	ActionChangePassword = "change_password"
	ActionEnroll2FA      = "enroll_2fa"
)

// ErrMFAChallengeExpired means the second-factor step can no longer be
// completed (expired, unknown or too many wrong codes): sign in again.
var ErrMFAChallengeExpired = domain.Unauthenticatedf("the sign-in expired or had too many wrong codes; enter your password again")

// Configure sets the idle timeout and absolute lifetime of new and renewed
// sessions. Zero values keep the defaults.
func (s *SessionService) Configure(idle, maxAge time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if idle > 0 {
		s.idle = idle
	}
	if maxAge > 0 {
		s.maxAge = maxAge
	}
}

// ConfigureReauth sets the step-up re-authentication window. Zero keeps the default.
func (s *SessionService) ConfigureReauth(window time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if window > 0 {
		s.reauthWindow = window
	}
}

// SetClock replaces the clock used for session expiry and step-up checks (tests).
func (s *SessionService) SetClock(now func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.now = now
}

// Clock returns the current time from the service clock.
func (s *SessionService) Clock() time.Time {
	s.mu.RLock()
	fn := s.now
	s.mu.RUnlock()
	if fn != nil {
		return fn().UTC().Truncate(time.Millisecond)
	}
	return domain.Now()
}

// Lifetimes returns the idle timeout and absolute lifetime.
func (s *SessionService) Lifetimes() (idle, maxAge time.Duration) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	idle, maxAge = s.idle, s.maxAge
	if idle <= 0 {
		idle = DefaultSessionIdle
	}
	if maxAge <= 0 {
		maxAge = DefaultSessionMaxAge
	}
	if maxAge < idle {
		maxAge = idle
	}
	return idle, maxAge
}

// ReauthWindow returns how long a login or step-up re-authentication unlocks
// sensitive operations.
func (s *SessionService) ReauthWindow() time.Duration {
	s.mu.RLock()
	w := s.reauthWindow
	s.mu.RUnlock()
	if w <= 0 {
		return DefaultReauthWindow
	}
	return w
}

// WebSession is an authenticated Web UI login session. Never exposes the
// session token hash or CSRF token in JSON.
type WebSession struct {
	ID                string     `json:"id"`
	UserID            string     `json:"user_id"`
	CSRFToken         string     `json:"-"`
	IP                string     `json:"ip"`
	UserAgent         string     `json:"user_agent"`
	MFAUsed           bool       `json:"mfa_used"`
	CreatedAt         time.Time  `json:"created_at"`
	LastUsedAt        time.Time  `json:"last_used_at"`
	ExpiresAt         time.Time  `json:"expires_at"`
	HardExpiresAt     time.Time  `json:"hard_expires_at"`
	ReauthenticatedAt *time.Time `json:"reauthenticated_at,omitempty"`
	Current           bool       `json:"current"`
	// RequiredActions lists what the user must do before using the session
	// for anything else (ActionChangePassword, ActionEnroll2FA).
	RequiredActions []string `json:"-"`
}

// ReauthResult is returned by POST /v1/auth/reauth.
type ReauthResult struct {
	ReauthenticatedAt time.Time `json:"reauthenticated_at"`
	ExpiresAt         time.Time `json:"expires_at"`
	Method            string    `json:"method"`
}

// LoginMeta is recorded with a new session.
type LoginMeta struct {
	IP        string
	UserAgent string
}

// LoginResult is returned by Login. Token is the cookie value; it is shown
// only here and only its hash is stored. When the user has two-factor
// authentication, Login returns only Challenge (no session yet): complete
// the sign-in with CompleteLogin.
type LoginResult struct {
	User      *domain.User
	Session   *WebSession
	Token     string
	Challenge *MFAChallenge
}

// MFAChallenge is a password sign-in waiting for its second factor.
type MFAChallenge struct {
	// Token identifies the challenge in CompleteLogin (shown only here).
	Token     string
	ExpiresAt time.Time
}

var errBadLogin = domain.Unauthenticatedf("invalid username or password")

// Login checks a username and password and opens a session. Every failure
// (unknown user, no password set, wrong password, disabled user) returns
// the same unauthenticated error.
func (s *SessionService) Login(ctx context.Context, username, password string, meta LoginMeta) (*LoginResult, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, errBadLogin
	}
	if password == "" || len(password) > 4*MaxPasswordLen {
		reason := "empty_password"
		if password != "" {
			reason = "password_too_long"
		}
		_ = s.st.InsertAudit(ctx, &store.AuditEntry{
			Actor:      domain.Actor{Type: domain.ActorUser},
			Action:     "auth.login_failed",
			TargetType: "user",
			Meta:       map[string]any{"ip": meta.IP, "username": domain.TruncateRunes(username, 64), "reason": reason},
		})
		return nil, errBadLogin
	}
	u, err := s.st.GetUserByUsername(ctx, username)
	if errors.Is(err, domain.ErrNotFound) {
		VerifyPassword(dummyHash(), password)
		_ = s.st.InsertAudit(ctx, &store.AuditEntry{Actor: domain.Actor{Type: domain.ActorUser},
			Action: "auth.login_failed", TargetType: "user",
			Meta: map[string]any{"ip": meta.IP, "username": domain.TruncateRunes(username, 64), "reason": "unknown_user"}})
		return nil, errBadLogin
	}
	if err != nil {
		return nil, err
	}
	hash, err := s.st.GetPasswordHash(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	if hash == "" {
		VerifyPassword(dummyHash(), password)
		_ = s.st.InsertAudit(ctx, &store.AuditEntry{Actor: domain.Actor{Type: domain.ActorUser, ID: u.ID},
			Action: "auth.login_failed", TargetType: "user", TargetID: u.ID, Meta: map[string]any{"ip": meta.IP, "reason": "no_password"}})
		return nil, errBadLogin
	}
	if !VerifyPassword(hash, password) || u.DisabledAt != nil {
		_ = s.st.InsertAudit(ctx, &store.AuditEntry{Actor: domain.Actor{Type: domain.ActorUser, ID: u.ID},
			Action: "auth.login_failed", TargetType: "user", TargetID: u.ID, Meta: map[string]any{"ip": meta.IP}})
		return nil, errBadLogin
	}
	if u.TOTPEnabled {
		ch, err := s.newChallenge(u.ID)
		if err != nil {
			return nil, err
		}
		_ = s.st.InsertAudit(ctx, &store.AuditEntry{Actor: domain.Actor{Type: domain.ActorUser, ID: u.ID},
			Action: "auth.2fa_challenge", TargetType: "user", TargetID: u.ID, Meta: map[string]any{"ip": meta.IP}})
		return &LoginResult{User: u, Challenge: ch}, nil
	}
	return s.openSession(ctx, u, meta, false, nil)
}

// CompleteLogin finishes a sign-in that needs a second factor: token is the
// challenge from Login and code a TOTP or recovery code. Wrong codes are
// unauthenticated errors; after mfaChallengeAttempts of them, or once the
// challenge expired, ErrMFAChallengeExpired. Too many failures for the user
// across challenges are domain.ErrRateLimited.
func (s *SessionService) CompleteLogin(ctx context.Context, token, code string, meta LoginMeta) (*LoginResult, error) {
	if !strings.HasPrefix(token, mfaChallengeTokenPref) || len(token) > 128 {
		return nil, ErrMFAChallengeExpired
	}
	key := hashToken(token)
	s.chMu.Lock()
	pl, ok := s.challenges[key]
	if ok && !s.Clock().Before(pl.expires) {
		delete(s.challenges, key)
		ok = false
	}
	s.chMu.Unlock()
	if !ok {
		return nil, ErrMFAChallengeExpired
	}
	method, err := s.mfa.Verify(ctx, pl.userID, code)
	if err != nil {
		if errors.Is(err, domain.ErrUnauthenticated) {
			s.chMu.Lock()
			pl.attempts++
			if pl.attempts >= mfaChallengeAttempts {
				delete(s.challenges, key)
			}
			s.chMu.Unlock()
		}
		return nil, err
	}
	s.chMu.Lock()
	_, still := s.challenges[key]
	delete(s.challenges, key)
	s.chMu.Unlock()
	if !still {
		// Completed concurrently by another request.
		return nil, ErrMFAChallengeExpired
	}
	u, err := s.st.GetUser(ctx, pl.userID)
	if err != nil {
		return nil, err
	}
	if u.DisabledAt != nil {
		return nil, errBadLogin
	}
	return s.openSession(ctx, u, meta, true, map[string]any{"mfa": method})
}

func (s *SessionService) newChallenge(userID string) (*MFAChallenge, error) {
	token, err := randomToken(mfaChallengeTokenPref)
	if err != nil {
		return nil, err
	}
	now := s.Clock()
	s.chMu.Lock()
	defer s.chMu.Unlock()
	if s.challenges == nil {
		s.challenges = map[string]*pendingLogin{}
	}
	if len(s.challenges) >= maxPendingChallenges {
		for k, pl := range s.challenges {
			if !now.Before(pl.expires) {
				delete(s.challenges, k)
			}
		}
		if len(s.challenges) >= maxPendingChallenges {
			return nil, domain.RateLimited(time.Minute, "too many sign-ins in progress; try again in a minute")
		}
	}
	exp := now.Add(MFAChallengeTTL)
	s.challenges[hashToken(token)] = &pendingLogin{userID: userID, expires: exp}
	return &MFAChallenge{Token: token, ExpiresAt: exp}, nil
}

// openSession creates a Web session for an authenticated user.
func (s *SessionService) openSession(ctx context.Context, u *domain.User, meta LoginMeta, mfaUsed bool, extra map[string]any) (*LoginResult, error) {
	token, err := randomToken(SessionTokenPrefix)
	if err != nil {
		return nil, err
	}
	csrf, err := randomToken("")
	if err != nil {
		return nil, err
	}
	idle, maxAge := s.Lifetimes()
	now := s.Clock()
	reauthAt := now
	row := &store.WebSession{
		ID:                domain.NewID(),
		UserID:            u.ID,
		TokenHash:         hashToken(token),
		CSRFToken:         csrf,
		UserAgent:         domain.TruncateRunes(meta.UserAgent, 256),
		IP:                domain.TruncateRunes(meta.IP, 64),
		CreatedAt:         now,
		LastSeenAt:        now,
		ExpiresAt:         now.Add(idle),
		MFAUsed:           mfaUsed,
		ReauthenticatedAt: &reauthAt,
	}
	auditMeta := map[string]any{"ip": meta.IP, "session_id": row.ID}
	for k, v := range extra {
		auditMeta[k] = v
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.CreateWebSession(ctx, row); err != nil {
			return err
		}
		return s.audit(ctx, q, PrincipalFor(u), "auth.login", "user", u.ID, "", auditMeta)
	})
	if err != nil {
		return nil, err
	}
	view := sessionView(row, idle, maxAge, row.ID)
	view.RequiredActions = s.requiredActions(ctx, u)
	return &LoginResult{User: u, Session: view, Token: token}, nil
}

// requiredActions lists what the user must do before using a session.
func (s *SessionService) requiredActions(ctx context.Context, u *domain.User) []string {
	var out []string
	if u.MustChangePassword {
		out = append(out, ActionChangePassword)
	}
	if !u.TOTPEnabled && s.mfa.Required(ctx) {
		out = append(out, ActionEnroll2FA)
	}
	return out
}

func sessionExpired(row *store.WebSession, now time.Time, idle, maxAge time.Duration) bool {
	return !now.Before(row.ExpiresAt) || !now.Before(row.LastSeenAt.Add(idle)) || !now.Before(row.CreatedAt.Add(maxAge))
}

// Authenticate resolves a session token (cookie value) to a user principal
// and its session, extending the idle expiry (throttled to at most once per
// sessionTouchInterval). All failures return domain.ErrUnauthenticated.
func (s *SessionService) Authenticate(ctx context.Context, token string) (*domain.Principal, *WebSession, error) {
	if !strings.HasPrefix(token, SessionTokenPrefix) || len(token) > 128 {
		return nil, nil, domain.Unauthenticatedf("invalid session")
	}
	row, err := s.st.GetWebSessionByHash(ctx, hashToken(token))
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil, domain.Unauthenticatedf("session expired or signed out; log in again")
	}
	if err != nil {
		return nil, nil, err
	}
	idle, maxAge := s.Lifetimes()
	now := s.Clock()
	hard := row.CreatedAt.Add(maxAge)
	if sessionExpired(row, now, idle, maxAge) {
		_ = s.st.DeleteWebSession(ctx, row.ID)
		return nil, nil, domain.Unauthenticatedf("session expired; log in again")
	}
	u, err := s.st.GetUser(ctx, row.UserID)
	if err != nil {
		return nil, nil, err
	}
	if u.DisabledAt != nil {
		return nil, nil, domain.Unauthenticatedf("user is disabled")
	}
	if now.Sub(row.LastSeenAt) >= sessionTouchInterval {
		exp := now.Add(idle)
		if exp.After(hard) {
			exp = hard
		}
		ip := ""
		if rm, ok := store.RequestMetaFrom(ctx); ok && rm.IP != "" {
			ip = domain.TruncateRunes(rm.IP, 64)
		}
		if err := s.st.TouchWebSession(ctx, row.ID, now, exp, ip); err != nil {
			s.log.Warn("extend web session", "session_id", row.ID, "err", err)
		} else {
			row.LastSeenAt, row.ExpiresAt = now, exp
			if ip != "" {
				row.IP = ip
			}
		}
	}
	view := sessionView(row, idle, maxAge, row.ID)
	view.RequiredActions = s.requiredActions(ctx, u)
	return PrincipalFor(u), view, nil
}

// NeedsReauth reports whether sess must complete step-up re-authentication
// before performing a sensitive operation.
func (s *SessionService) NeedsReauth(sess *WebSession) bool {
	if sess == nil || sess.ReauthenticatedAt == nil {
		return true
	}
	return !s.Clock().Before(sess.ReauthenticatedAt.Add(s.ReauthWindow()))
}

// ReauthExpiresAt returns when the current step-up window ends, or nil when
// re-authentication is already required.
func (s *SessionService) ReauthExpiresAt(sess *WebSession) *time.Time {
	if sess == nil || sess.ReauthenticatedAt == nil {
		return nil
	}
	exp := sess.ReauthenticatedAt.Add(s.ReauthWindow())
	if !s.Clock().Before(exp) {
		return nil
	}
	return &exp
}

// Reauth verifies the caller's credentials (TOTP or recovery code when 2FA is
// enabled; password otherwise) and refreshes the session's step-up window.
// Failures are rate-limited (sharing MFAService's per-user failure bucket)
// and audited.
func (s *SessionService) Reauth(ctx context.Context, p *domain.Principal, sess *WebSession, password, code, ip string) (*ReauthResult, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if p.Type != domain.ActorUser || sess == nil || sess.UserID != p.UserID {
		return nil, domain.Forbiddenf("only a signed-in Web user can re-authenticate")
	}
	u, err := s.st.GetUser(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	if u.DisabledAt != nil {
		return nil, domain.Unauthenticatedf("user is disabled")
	}
	var method string
	if u.TOTPEnabled {
		code = strings.TrimSpace(code)
		if code == "" {
			return nil, domain.InvalidFieldf("code", "two-factor authentication is enabled; enter an authentication code")
		}
		m, err := s.mfa.Verify(ctx, u.ID, code)
		if err != nil {
			if errors.Is(err, domain.ErrUnauthenticated) {
				_ = s.st.InsertAudit(ctx, &store.AuditEntry{
					Actor: p.Actor(), Action: "auth.reauth_failed", TargetType: "user", TargetID: u.ID,
					Meta: map[string]any{"session_id": sess.ID, "method": "totp", "ip": ip},
				})
				return nil, domain.InvalidFieldf("code", "invalid authentication code")
			}
			return nil, err
		}
		method = m
	} else {
		if password == "" {
			return nil, domain.InvalidFieldf("password", "password is required")
		}
		if err := s.mfa.checkPassword(ctx, u.ID, password); err != nil {
			if errors.Is(err, domain.ErrInvalid) {
				_ = s.st.InsertAudit(ctx, &store.AuditEntry{
					Actor: p.Actor(), Action: "auth.reauth_failed", TargetType: "user", TargetID: u.ID,
					Meta: map[string]any{"session_id": sess.ID, "method": "password", "ip": ip},
				})
			}
			return nil, err
		}
		s.mfa.lim.reset(u.ID)
		method = "password"
	}
	now := s.Clock()
	exp := now.Add(s.ReauthWindow())
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.TouchWebSessionReauth(ctx, sess.ID, u.ID, now); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "auth.reauth", "user", u.ID, "", map[string]any{
			"session_id": sess.ID, "method": method, "expires_at": exp, "ip": ip,
		})
	})
	if err != nil {
		return nil, err
	}
	sess.ReauthenticatedAt = &now
	return &ReauthResult{ReauthenticatedAt: now, ExpiresAt: exp, Method: method}, nil
}

// ListOwn returns all active (non-expired) Web sessions of the calling user.
func (s *SessionService) ListOwn(ctx context.Context, p *domain.Principal, currentSessionID string) ([]*WebSession, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if p.Type != domain.ActorUser {
		return nil, domain.Forbiddenf("only a signed-in user can list their sessions")
	}
	return s.listActive(ctx, p.UserID, currentSessionID)
}

// RevokeOwn revokes one of the calling user's own sessions. Returns
// revokedCurrent=true if the revoked session is the current one.
func (s *SessionService) RevokeOwn(ctx context.Context, p *domain.Principal, sessionID, currentSessionID string) (bool, error) {
	if err := requireUser(p); err != nil {
		return false, err
	}
	if p.Type != domain.ActorUser {
		return false, domain.Forbiddenf("only a signed-in user can revoke their sessions")
	}
	var isCurrent bool
	err := s.st.InTx(ctx, func(q *store.Q) error {
		row, err := q.GetWebSessionByID(ctx, sessionID)
		if errors.Is(err, domain.ErrNotFound) || (err == nil && row.UserID != p.UserID) {
			return domain.NotFoundf("session not found")
		}
		if err != nil {
			return err
		}
		isCurrent = currentSessionID != "" && row.ID == currentSessionID
		if err := q.DeleteWebSession(ctx, row.ID); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "auth.session_revoke", "user", p.UserID, "", map[string]any{
			"session_id": row.ID, "current": isCurrent,
		})
	})
	return isCurrent, err
}

// RevokeOtherOwn revokes all sessions of the calling user except currentSessionID.
func (s *SessionService) RevokeOtherOwn(ctx context.Context, p *domain.Principal, currentSessionID string) (int64, error) {
	if err := requireUser(p); err != nil {
		return 0, err
	}
	if p.Type != domain.ActorUser || currentSessionID == "" {
		return 0, domain.Forbiddenf("only a signed-in Web user can revoke other sessions")
	}
	var revoked int64
	err := s.st.InTx(ctx, func(q *store.Q) error {
		n, err := q.DeleteUserWebSessions(ctx, p.UserID, currentSessionID)
		if err != nil {
			return err
		}
		revoked = n
		return s.audit(ctx, q, p, "auth.session_revoke_others", "user", p.UserID, "", map[string]any{
			"kept_session_id": currentSessionID, "revoked": n,
		})
	})
	return revoked, err
}

// ListForUser returns all active Web sessions of targetUserID (administrators only).
func (s *SessionService) ListForUser(ctx context.Context, p *domain.Principal, targetUserID, currentSessionID string) ([]*WebSession, error) {
	if err := requireAdmin(p); err != nil {
		return nil, err
	}
	u, err := s.st.GetUser(ctx, targetUserID)
	if err != nil {
		return nil, err
	}
	cur := ""
	if p.Type == domain.ActorUser && p.UserID == u.ID {
		cur = currentSessionID
	}
	return s.listActive(ctx, u.ID, cur)
}

// RevokeForUser revokes a specific Web session of targetUserID (administrators only).
func (s *SessionService) RevokeForUser(ctx context.Context, p *domain.Principal, targetUserID, sessionID, currentSessionID string) (bool, error) {
	if err := requireAdmin(p); err != nil {
		return false, err
	}
	var isCurrent bool
	err := s.st.InTx(ctx, func(q *store.Q) error {
		u, err := q.GetUser(ctx, targetUserID)
		if err != nil {
			return err
		}
		row, err := q.GetWebSessionByID(ctx, sessionID)
		if errors.Is(err, domain.ErrNotFound) || (err == nil && row.UserID != u.ID) {
			return domain.NotFoundf("session not found")
		}
		if err != nil {
			return err
		}
		isCurrent = p.Type == domain.ActorUser && p.UserID == u.ID && currentSessionID != "" && row.ID == currentSessionID
		if err := q.DeleteWebSession(ctx, row.ID); err != nil {
			return err
		}
		return s.audit(ctx, q, p, "user.session_revoke", "user", u.ID, "", map[string]any{
			"session_id": row.ID, "username": u.Username,
		})
	})
	return isCurrent, err
}

// RevokeAllForUser revokes all Web sessions of targetUserID (administrators only).
// When targetUserID is the calling administrator, their current session is kept
// to prevent accidental self-lockout.
func (s *SessionService) RevokeAllForUser(ctx context.Context, p *domain.Principal, targetUserID, currentSessionID string) (int64, error) {
	if err := requireAdmin(p); err != nil {
		return 0, err
	}
	var revoked int64
	err := s.st.InTx(ctx, func(q *store.Q) error {
		u, err := q.GetUser(ctx, targetUserID)
		if err != nil {
			return err
		}
		keepID := ""
		if p.Type == domain.ActorUser && p.UserID == u.ID {
			keepID = currentSessionID
		}
		n, err := q.DeleteUserWebSessions(ctx, u.ID, keepID)
		if err != nil {
			return err
		}
		revoked = n
		meta := map[string]any{"username": u.Username, "revoked": n}
		if keepID != "" {
			meta["kept_session_id"] = keepID
		}
		return s.audit(ctx, q, p, "user.session_revoke_all", "user", u.ID, "", meta)
	})
	return revoked, err
}

func (s *SessionService) listActive(ctx context.Context, userID, currentSessionID string) ([]*WebSession, error) {
	rows, err := s.st.ListWebSessionsByUser(ctx, userID)
	if err != nil {
		return nil, err
	}
	idle, maxAge := s.Lifetimes()
	now := s.Clock()
	out := make([]*WebSession, 0, len(rows))
	for _, row := range rows {
		if sessionExpired(row, now, idle, maxAge) {
			continue
		}
		out = append(out, sessionView(row, idle, maxAge, currentSessionID))
	}
	return out, nil
}

// Logout ends the session identified by token. Unknown tokens are ignored.
func (s *SessionService) Logout(ctx context.Context, token string) error {
	if !strings.HasPrefix(token, SessionTokenPrefix) {
		return nil
	}
	row, err := s.st.GetWebSessionByHash(ctx, hashToken(token))
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.DeleteWebSession(ctx, row.ID); err != nil {
			return err
		}
		return q.InsertAudit(ctx, &store.AuditEntry{Actor: domain.Actor{Type: domain.ActorUser, ID: row.UserID},
			Action: "auth.logout", TargetType: "user", TargetID: row.UserID, Meta: map[string]any{"session_id": row.ID}})
	})
}

// PurgeExpired deletes expired sessions (under current idle/absolute cutoffs)
// plus any orphaned web_session_security rows, and returns how many sessions
// were removed.
func (s *SessionService) PurgeExpired(ctx context.Context) (int64, error) {
	idle, maxAge := s.Lifetimes()
	now := s.Clock()
	var n int64
	err := s.st.InTx(ctx, func(q *store.Q) error {
		var err error
		n, err = q.DeleteExpiredWebSessions(ctx, now, now.Add(-idle), now.Add(-maxAge))
		return err
	})
	return n, err
}

// ChangePassword changes the calling user's password after checking the old
// one, and signs out every other session of the user (keepSessionID stays).
func (s *SessionService) ChangePassword(ctx context.Context, p *domain.Principal, oldPassword, newPassword, keepSessionID string) error {
	if err := requireUser(p); err != nil {
		return err
	}
	if p.Type != domain.ActorUser {
		return domain.Forbiddenf("only a signed-in user can change their password")
	}
	hash, err := s.st.GetPasswordHash(ctx, p.UserID)
	if err != nil {
		return err
	}
	if hash != "" && !VerifyPassword(hash, oldPassword) {
		return domain.Forbiddenf("old password is incorrect")
	}
	if hash != "" && newPassword == oldPassword {
		return domain.InvalidFieldf("new_password", "the new password must differ from the current one")
	}
	err = s.users.setPassword(ctx, p, p.UserID, newPassword, keepSessionID, false)
	if domain.FieldOf(err) == "password" {
		var de *domain.Error
		errors.As(err, &de)
		err = domain.InvalidFieldf("new_password", "%s", de.Msg)
	}
	return err
}

func sessionView(row *store.WebSession, idle, maxAge time.Duration, currentID string) *WebSession {
	hard := row.CreatedAt.Add(maxAge)
	exp := row.ExpiresAt
	if idleExp := row.LastSeenAt.Add(idle); idleExp.Before(exp) {
		exp = idleExp
	}
	if hard.Before(exp) {
		exp = hard
	}
	return &WebSession{
		ID:                row.ID,
		UserID:            row.UserID,
		CSRFToken:         row.CSRFToken,
		IP:                row.IP,
		UserAgent:         row.UserAgent,
		MFAUsed:           row.MFAUsed,
		CreatedAt:         row.CreatedAt,
		LastUsedAt:        row.LastSeenAt,
		ExpiresAt:         exp,
		HardExpiresAt:     hard,
		ReauthenticatedAt: row.ReauthenticatedAt,
		Current:           currentID != "" && row.ID == currentID,
	}
}

// randomToken returns prefix + 32 random bytes in unpadded base64url.
func randomToken(prefix string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return prefix + base64.RawURLEncoding.EncodeToString(b), nil
}

// hashToken returns the lowercase hex SHA-256 of a high-entropy token.
func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}
