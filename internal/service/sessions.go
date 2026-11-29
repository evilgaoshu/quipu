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
	// sessionTouchInterval limits how often a session's expiry is extended,
	// keeping the authentication hot path mostly read-only.
	sessionTouchInterval = time.Minute
	// SessionTokenPrefix marks Quipu session tokens (cookie values).
	SessionTokenPrefix = "qs_"
)

// SessionService manages Web UI login sessions: password login, cookie
// token authentication with sliding expiry, CSRF tokens and logout.
type SessionService struct {
	base
	users *UserService

	mu     sync.RWMutex
	idle   time.Duration
	maxAge time.Duration
}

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

// WebSession is an authenticated login session.
type WebSession struct {
	ID        string    `json:"id"`
	UserID    string    `json:"user_id"`
	CSRFToken string    `json:"-"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
	// HardExpiresAt is the absolute end of the session (cookie Max-Age).
	HardExpiresAt time.Time `json:"hard_expires_at"`
}

// LoginMeta is recorded with a new session.
type LoginMeta struct {
	IP        string
	UserAgent string
}

// LoginResult is returned by Login. Token is the cookie value; it is shown
// only here and only its hash is stored.
type LoginResult struct {
	User    *domain.User
	Session *WebSession
	Token   string
}

var errBadLogin = domain.Unauthenticatedf("invalid username or password")

// Login checks a username and password and opens a session. Every failure
// (unknown user, no password set, wrong password, disabled user) returns
// the same unauthenticated error.
func (s *SessionService) Login(ctx context.Context, username, password string, meta LoginMeta) (*LoginResult, error) {
	username = strings.TrimSpace(username)
	if username == "" || password == "" || len(password) > 4*MaxPasswordLen {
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
	token, err := randomToken(SessionTokenPrefix)
	if err != nil {
		return nil, err
	}
	csrf, err := randomToken("")
	if err != nil {
		return nil, err
	}
	idle, maxAge := s.Lifetimes()
	now := domain.Now()
	row := &store.WebSession{
		ID:         domain.NewID(),
		UserID:     u.ID,
		TokenHash:  hashToken(token),
		CSRFToken:  csrf,
		UserAgent:  domain.TruncateRunes(meta.UserAgent, 256),
		IP:         domain.TruncateRunes(meta.IP, 64),
		CreatedAt:  now,
		LastSeenAt: now,
		ExpiresAt:  now.Add(idle),
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		if err := q.CreateWebSession(ctx, row); err != nil {
			return err
		}
		return s.audit(ctx, q, PrincipalFor(u), "auth.login", "user", u.ID, "", map[string]any{"ip": meta.IP, "session_id": row.ID})
	})
	if err != nil {
		return nil, err
	}
	return &LoginResult{User: u, Session: sessionView(row, maxAge), Token: token}, nil
}

// Authenticate resolves a session token (cookie value) to a user principal
// and its session, extending the idle expiry. All failures return
// domain.ErrUnauthenticated.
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
	now := domain.Now()
	hard := row.CreatedAt.Add(maxAge)
	if !now.Before(row.ExpiresAt) || !now.Before(hard) {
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
		if err := s.st.TouchWebSession(ctx, row.ID, now, exp); err != nil {
			s.log.Warn("extend web session", "session_id", row.ID, "err", err)
		} else {
			row.LastSeenAt, row.ExpiresAt = now, exp
		}
	}
	return PrincipalFor(u), sessionView(row, maxAge), nil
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

// PurgeExpired deletes expired sessions and returns how many were removed.
func (s *SessionService) PurgeExpired(ctx context.Context) (int64, error) {
	return s.st.DeleteExpiredWebSessions(ctx, domain.Now())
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
	return s.users.setPassword(ctx, p, p.UserID, newPassword, keepSessionID)
}

func sessionView(row *store.WebSession, maxAge time.Duration) *WebSession {
	return &WebSession{
		ID: row.ID, UserID: row.UserID, CSRFToken: row.CSRFToken,
		CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, HardExpiresAt: row.CreatedAt.Add(maxAge),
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
