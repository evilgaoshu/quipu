package store

import (
	"context"
	"database/sql"
	"time"
)

// WebSession is a Web UI login session (table web_sessions joined with
// web_session_security). The session token itself is never stored, only its
// SHA-256 hash.
type WebSession struct {
	ID                string
	UserID            string
	TokenHash         string
	CSRFToken         string
	UserAgent         string
	IP                string
	CreatedAt         time.Time
	LastSeenAt        time.Time
	ExpiresAt         time.Time
	MFAUsed           bool
	ReauthenticatedAt *time.Time
}

const webSessionCols = `id, user_id, token_hash, csrf_token, user_agent, ip, created_at, last_seen_at, expires_at`

const webSessionSelect = `SELECT ws.id, ws.user_id, ws.token_hash, ws.csrf_token, ws.user_agent, ws.ip,
	ws.created_at, ws.last_seen_at, ws.expires_at,
	COALESCE(wss.mfa_used, 0), wss.reauth_at
	FROM web_sessions ws
	LEFT JOIN web_session_security wss ON wss.session_id = ws.id`

func scanWebSession(sc interface{ Scan(...any) error }) (*WebSession, error) {
	var (
		s                      WebSession
		created, seen, expires string
		mfaUsed                int
		reauth                 sql.NullString
	)
	if err := sc.Scan(&s.ID, &s.UserID, &s.TokenHash, &s.CSRFToken, &s.UserAgent, &s.IP,
		&created, &seen, &expires, &mfaUsed, &reauth); err != nil {
		return nil, err
	}
	s.CreatedAt, s.LastSeenAt, s.ExpiresAt = parseTS(created), parseTS(seen), parseTS(expires)
	s.MFAUsed = mfaUsed != 0
	s.ReauthenticatedAt = parseNullTS(reauth)
	return &s, nil
}

// CreateWebSession inserts a session and its security metadata. Call inside a
// transaction so both tables stay consistent.
func (q *Q) CreateWebSession(ctx context.Context, s *WebSession) error {
	if _, err := q.db.ExecContext(ctx, `INSERT INTO web_sessions (`+webSessionCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.UserID, s.TokenHash, s.CSRFToken, s.UserAgent, s.IP, ts(s.CreatedAt), ts(s.LastSeenAt), ts(s.ExpiresAt)); err != nil {
		return mapErr(err, "session")
	}
	_, err := q.db.ExecContext(ctx, `INSERT INTO web_session_security (session_id, user_id, mfa_used, reauth_at) VALUES (?, ?, ?, ?)`,
		s.ID, s.UserID, boolInt(s.MFAUsed), tsPtr(s.ReauthenticatedAt))
	return mapErr(err, "session")
}

// GetWebSessionByHash returns a session by token hash (expired ones included).
func (q *Q) GetWebSessionByHash(ctx context.Context, tokenHash string) (*WebSession, error) {
	s, err := scanWebSession(q.db.QueryRowContext(ctx, webSessionSelect+` WHERE ws.token_hash = ?`, tokenHash))
	return s, mapErr(err, "session")
}

// GetWebSessionByID returns a session by id (expired ones included).
func (q *Q) GetWebSessionByID(ctx context.Context, id string) (*WebSession, error) {
	s, err := scanWebSession(q.db.QueryRowContext(ctx, webSessionSelect+` WHERE ws.id = ?`, id))
	return s, mapErr(err, "session")
}

// ListWebSessionsByUser returns all sessions of a user, most recently used first.
func (q *Q) ListWebSessionsByUser(ctx context.Context, userID string) ([]*WebSession, error) {
	rows, err := q.db.QueryContext(ctx, webSessionSelect+` WHERE ws.user_id = ? ORDER BY ws.last_seen_at DESC, ws.created_at DESC`, userID)
	if err != nil {
		return nil, mapErr(err, "session")
	}
	defer rows.Close()
	var out []*WebSession
	for rows.Next() {
		s, err := scanWebSession(rows)
		if err != nil {
			return nil, mapErr(err, "session")
		}
		out = append(out, s)
	}
	return out, mapErr(rows.Err(), "session")
}

// TouchWebSession records activity, moves the expiry (sliding renewal), and
// refreshes ip when non-empty.
func (q *Q) TouchWebSession(ctx context.Context, id string, seen, expires time.Time, ip string) error {
	var err error
	if ip != "" {
		_, err = q.db.ExecContext(ctx, `UPDATE web_sessions SET last_seen_at = ?, expires_at = ?, ip = ? WHERE id = ?`,
			ts(seen), ts(expires), ip, id)
	} else {
		_, err = q.db.ExecContext(ctx, `UPDATE web_sessions SET last_seen_at = ?, expires_at = ? WHERE id = ?`,
			ts(seen), ts(expires), id)
	}
	return mapErr(err, "session")
}

// TouchWebSessionReauth records the latest step-up re-authentication time for
// a session, creating the side-table row if the session predates migration 0081.
func (q *Q) TouchWebSessionReauth(ctx context.Context, id, userID string, at time.Time) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO web_session_security (session_id, user_id, mfa_used, reauth_at)
		VALUES (?, ?, 0, ?)
		ON CONFLICT(session_id) DO UPDATE SET reauth_at = excluded.reauth_at`,
		id, userID, ts(at))
	return mapErr(err, "session")
}

// DeleteWebSession removes a session (logout/revocation). Missing sessions are ignored.
func (q *Q) DeleteWebSession(ctx context.Context, id string) error {
	if _, err := q.db.ExecContext(ctx, `DELETE FROM web_session_security WHERE session_id = ?`, id); err != nil {
		return mapErr(err, "session")
	}
	_, err := q.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE id = ?`, id)
	return mapErr(err, "session")
}

// DeleteUserWebSessions removes all sessions of a user except keepID ("" for none).
func (q *Q) DeleteUserWebSessions(ctx context.Context, userID, keepID string) (int64, error) {
	if _, err := q.db.ExecContext(ctx, `DELETE FROM web_session_security WHERE user_id = ? AND session_id <> ?`, userID, keepID); err != nil {
		return 0, mapErr(err, "session")
	}
	res, err := q.db.ExecContext(ctx, `DELETE FROM web_sessions WHERE user_id = ? AND id <> ?`, userID, keepID)
	if err != nil {
		return 0, mapErr(err, "session")
	}
	return res.RowsAffected()
}

// DeleteExpiredWebSessions removes sessions that expired at or before now
// (either by stored expires_at, or under the current idle / absolute lifetime
// cutoffs) and cleans up any orphaned web_session_security rows.
func (q *Q) DeleteExpiredWebSessions(ctx context.Context, now, idleCutoff, maxAgeCutoff time.Time) (int64, error) {
	res, err := q.db.ExecContext(ctx,
		`DELETE FROM web_sessions WHERE expires_at <= ? OR last_seen_at <= ? OR created_at <= ?`,
		ts(now), ts(idleCutoff), ts(maxAgeCutoff))
	if err != nil {
		return 0, mapErr(err, "session")
	}
	if _, err := q.db.ExecContext(ctx, `DELETE FROM web_session_security WHERE session_id NOT IN (SELECT id FROM web_sessions)`); err != nil {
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
	Commit  string
	Cwd     string
}

// LookupHarnessSession finds the most recent harness session of an agent by
// the harness's own session id. ok is false if none is recorded.
func (q *Q) LookupHarnessSession(ctx context.Context, agentID, externalID string) (*HarnessSessionContext, bool, error) {
	var h HarnessSessionContext
	err := q.db.QueryRowContext(ctx, `SELECT id, harness, repo, branch, commit_sha, cwd FROM sessions
		WHERE agent_id = ? AND external_id = ? ORDER BY last_seen_at DESC LIMIT 1`, agentID, externalID).
		Scan(&h.ID, &h.Harness, &h.Repo, &h.Branch, &h.Commit, &h.Cwd)
	if err == sql.ErrNoRows {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, mapErr(err, "session")
	}
	return &h, true, nil
}
