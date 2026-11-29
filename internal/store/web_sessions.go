package store

import (
	"context"
	"database/sql"
	"time"
)

// WebSession is a Web UI login session (table web_sessions). The session
// token itself is never stored, only its SHA-256 hash.
type WebSession struct {
	ID         string
	UserID     string
	TokenHash  string
	CSRFToken  string
	UserAgent  string
	IP         string
	CreatedAt  time.Time
	LastSeenAt time.Time
	ExpiresAt  time.Time
}

const webSessionCols = `id, user_id, token_hash, csrf_token, user_agent, ip, created_at, last_seen_at, expires_at`

func scanWebSession(sc interface{ Scan(...any) error }) (*WebSession, error) {
	var (
		s                      WebSession
		created, seen, expires string
	)
	if err := sc.Scan(&s.ID, &s.UserID, &s.TokenHash, &s.CSRFToken, &s.UserAgent, &s.IP, &created, &seen, &expires); err != nil {
		return nil, err
	}
	s.CreatedAt, s.LastSeenAt, s.ExpiresAt = parseTS(created), parseTS(seen), parseTS(expires)
	return &s, nil
}

// CreateWebSession inserts a session.
func (q *Q) CreateWebSession(ctx context.Context, s *WebSession) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO web_sessions (`+webSessionCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.TokenHash, s.CSRFToken, s.UserAgent, s.IP, ts(s.CreatedAt), ts(s.LastSeenAt), ts(s.ExpiresAt))
	return mapErr(err, "session")
}

// GetWebSessionByHash returns a session by token hash (expired ones included).
func (q *Q) GetWebSessionByHash(ctx context.Context, tokenHash string) (*WebSession, error) {
	s, err := scanWebSession(q.db.QueryRowContext(ctx, `SELECT `+webSessionCols+` FROM web_sessions WHERE token_hash = ?`, tokenHash))
	return s, mapErr(err, "session")
}

// TouchWebSession records activity and moves the expiry (sliding renewal).
func (q *Q) TouchWebSession(ctx context.Context, id string, seen, expires time.Time) error {
	_, err := q.db.ExecContext(ctx, `UPDATE web_sessions SET last_seen_at = ?, expires_at = ? WHERE id = ?`, ts(seen), ts(expires), id)
	return mapErr(err, "session")
}

// DeleteWebSession removes a session (logout). Missing sessions are ignored.
func (q *Q) DeleteWebSession(ctx context.Context, id string) error {
	_, err := q.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE id = ?`, id)
	return mapErr(err, "session")
}

// DeleteUserWebSessions removes all sessions of a user except keepID ("" for none).
func (q *Q) DeleteUserWebSessions(ctx context.Context, userID, keepID string) (int64, error) {
	res, err := q.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE user_id = ? AND id <> ?`, userID, keepID)
	if err != nil {
		return 0, mapErr(err, "session")
	}
	return res.RowsAffected()
}

// DeleteExpiredWebSessions removes sessions that expired at or before now.
func (q *Q) DeleteExpiredWebSessions(ctx context.Context, now time.Time) (int64, error) {
	res, err := q.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE expires_at <= ?`, ts(now))
	if err != nil {
		return 0, mapErr(err, "session")
	}
	return res.RowsAffected()
}

// HarnessSessionContext is the working context recorded for a harness
// session by the hooks (table sessions).
type HarnessSessionContext struct {
	ID      string // sessions.id (internal)
	Harness string
	Repo    string
	Branch  string
	Cwd     string
}

// LookupHarnessSession finds the most recent harness session of an agent by
// the harness's own session id. ok is false if none is recorded.
func (q *Q) LookupHarnessSession(ctx context.Context, agentID, externalID string) (*HarnessSessionContext, bool, error) {
	var h HarnessSessionContext
	err := q.db.QueryRowContext(ctx, `SELECT id, harness, repo, branch, cwd FROM sessions
		WHERE agent_id = ? AND external_id = ? ORDER BY last_seen_at DESC LIMIT 1`, agentID, externalID).
		Scan(&h.ID, &h.Harness, &h.Repo, &h.Branch, &h.Cwd)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, mapErr(err, "session")
	}
	return &h, true, nil
}
