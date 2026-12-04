package service

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// LocalTicketTTL is the maximum lifetime of a one-time loopback login ticket
// issued by `quipu open`.
const LocalTicketTTL = 60 * time.Second

var errBadLocalTicket = domain.Unauthenticatedf("invalid or expired local login ticket")

// LoginDemo opens a Web session directly for the configured public demo
// account (only called by POST /v1/auth/demo when [demo] enabled = true).
// Refuses administrator accounts and accounts with two-factor authentication.
func (s *SessionService) LoginDemo(ctx context.Context, username string, meta LoginMeta) (*LoginResult, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		return nil, domain.NotFoundf("demo account is not configured")
	}
	u, err := s.st.GetUserByUsername(ctx, username)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, domain.NotFoundf("demo account not found")
	}
	if err != nil {
		return nil, err
	}
	if u.DisabledAt != nil {
		return nil, domain.Unauthenticatedf("demo account is disabled")
	}
	if u.IsAdmin {
		return nil, domain.Forbiddenf("demo instant login cannot sign in as an administrator")
	}
	if u.TOTPEnabled {
		return nil, domain.Forbiddenf("demo instant login is unavailable for accounts with two-factor authentication")
	}
	return s.openSession(ctx, u, meta, false, map[string]any{"method": "demo"})
}

// IssueLocalLoginTicket generates a 32-byte crypto-random base64url one-time
// ticket for userID and stores its SHA-256 hash in local_login_tickets with a
// LocalTicketTTL (60s) expiry. Only called by local CLI (`quipu open`) with
// direct database access.
func (s *SessionService) IssueLocalLoginTicket(ctx context.Context, userID string) (string, time.Time, error) {
	u, err := s.st.GetUser(ctx, userID)
	if err != nil {
		return "", time.Time{}, err
	}
	if u.DisabledAt != nil {
		return "", time.Time{}, domain.Forbiddenf("user %s is disabled", u.Username)
	}
	raw, err := randomToken("")
	if err != nil {
		return "", time.Time{}, err
	}
	now := s.Clock()
	exp := now.Add(LocalTicketTTL)
	row := &store.LocalLoginTicket{
		TokenHash: hashToken(raw),
		UserID:    u.ID,
		CreatedAt: now,
		ExpiresAt: exp,
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		return q.CreateLocalLoginTicket(ctx, row)
	})
	if err != nil {
		return "", time.Time{}, err
	}
	return raw, exp, nil
}

// LoginWithLocalTicket atomically consumes a one-time local login ticket
// (validating existence, expiry <= LocalTicketTTL, and single-use) and opens
// a standard Web session for the ticket's user, recording an
// auth.local_ticket_login audit event. Works for local admins who skipped
// setting a password during `quipu init`.
func (s *SessionService) LoginWithLocalTicket(ctx context.Context, rawTicket string, meta LoginMeta) (*LoginResult, error) {
	auditFail := func(userID, reason string) {
		actor := domain.Actor{Type: domain.ActorUser, ID: userID}
		_ = s.st.InsertAudit(ctx, &store.AuditEntry{
			Actor:      actor,
			Action:     "auth.local_ticket_failed",
			TargetType: "user",
			TargetID:   userID,
			Meta:       map[string]any{"ip": meta.IP, "reason": reason},
		})
	}
	if rawTicket == "" || len(rawTicket) > 256 || strings.TrimSpace(rawTicket) != rawTicket {
		auditFail("", "malformed_ticket")
		return nil, errBadLocalTicket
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
	now := s.Clock()
	reauthAt := now
	ticketHash := hashToken(rawTicket)

	var (
		u          *domain.User
		row        *store.WebSession
		failUserID string
		failReason string
	)
	err = s.st.InTx(ctx, func(q *store.Q) error {
		userID, err := q.ConsumeLocalLoginTicket(ctx, ticketHash, now, LocalTicketTTL)
		if errors.Is(err, domain.ErrNotFound) {
			failReason = "invalid_or_expired"
			return errBadLocalTicket
		}
		if err != nil {
			return err
		}
		u, err = q.GetUser(ctx, userID)
		if errors.Is(err, domain.ErrNotFound) || (err == nil && u.DisabledAt != nil) {
			failUserID = userID
			failReason = "user_disabled"
			return errBadLocalTicket
		}
		if err != nil {
			return err
		}
		row = &store.WebSession{
			ID:                domain.NewID(),
			UserID:            u.ID,
			TokenHash:         hashToken(token),
			CSRFToken:         csrf,
			UserAgent:         domain.TruncateRunes(meta.UserAgent, 256),
			IP:                domain.TruncateRunes(meta.IP, 64),
			CreatedAt:         now,
			LastSeenAt:        now,
			ExpiresAt:         now.Add(idle),
			MFAUsed:           false,
			ReauthenticatedAt: &reauthAt,
		}
		if err := q.CreateWebSession(ctx, row); err != nil {
			return err
		}
		return s.audit(ctx, q, PrincipalFor(u), "auth.local_ticket_login", "user", u.ID, "", map[string]any{
			"ip":         meta.IP,
			"session_id": row.ID,
		})
	})
	if err != nil {
		if failReason != "" {
			auditFail(failUserID, failReason)
		}
		return nil, err
	}
	view := sessionView(row, idle, maxAge, row.ID)
	view.RequiredActions = s.requiredActions(ctx, u)
	return &LoginResult{User: u, Session: view, Token: token}, nil
}
