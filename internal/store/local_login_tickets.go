package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// LocalLoginTicket is a one-time loopback login ticket stored in
// local_login_tickets. Only the SHA-256 hash of the raw ticket is stored.
type LocalLoginTicket struct {
	TokenHash string
	UserID    string
	CreatedAt time.Time
	ExpiresAt time.Time
	UsedAt    *time.Time
}

// CreateLocalLoginTicket inserts a one-time local login ticket and prunes
// expired or previously used tickets.
func (q *Q) CreateLocalLoginTicket(ctx context.Context, t *LocalLoginTicket) error {
	now := t.CreatedAt
	if now.IsZero() {
		now = domain.Now()
	}
	if _, err := q.db.ExecContext(ctx,
		`DELETE FROM local_login_tickets WHERE expires_at <= ? OR used_at IS NOT NULL`,
		ts(now)); err != nil {
		return mapErr(err, "local login ticket")
	}
	_, err := q.db.ExecContext(ctx,
		`INSERT INTO local_login_tickets (token_hash, user_id, created_at, expires_at, used_at)
		 VALUES (?, ?, ?, ?, ?)`,
		t.TokenHash, t.UserID, ts(t.CreatedAt), ts(t.ExpiresAt), tsPtr(t.UsedAt))
	return mapErr(err, "local login ticket")
}

// ConsumeLocalLoginTicket atomically verifies that tokenHash exists, is unused
// and unexpired at now, has a lifetime no longer than maxTTL, and marks
// used_at = now. Returns domain.ErrNotFound if the ticket is unknown, expired,
// already used, or exceeds maxTTL. Call inside Store.InTx.
func (q *Q) ConsumeLocalLoginTicket(ctx context.Context, tokenHash string, now time.Time, maxTTL time.Duration) (string, error) {
	var userID, createdStr, expiresStr string
	err := q.db.QueryRowContext(ctx,
		`UPDATE local_login_tickets
		 SET used_at = ?
		 WHERE token_hash = ?
		   AND used_at IS NULL
		   AND expires_at > ?
		 RETURNING user_id, created_at, expires_at`,
		ts(now), tokenHash, ts(now)).Scan(&userID, &createdStr, &expiresStr)
	if err == sql.ErrNoRows {
		return "", domain.NotFoundf("local login ticket not found")
	}
	if err != nil {
		return "", mapErr(err, "local login ticket")
	}
	createdAt := parseTS(createdStr)
	expiresAt := parseTS(expiresStr)
	if maxTTL > 0 && expiresAt.Sub(createdAt) > maxTTL {
		return "", domain.NotFoundf("local login ticket ttl exceeds maximum")
	}
	return userID, nil
}
