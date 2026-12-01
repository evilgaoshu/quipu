package store

import (
	"context"
	"database/sql"

	"github.com/evilgaoshu/quipu/internal/domain"
)

const userCols = `id, username, display_name, COALESCE(email, ''), password_hash IS NOT NULL,
	is_admin, created_at, updated_at, disabled_at, must_change_password,
	EXISTS (SELECT 1 FROM user_totp t WHERE t.user_id = users.id AND t.confirmed_at IS NOT NULL)`

func scanUser(sc interface{ Scan(...any) error }) (*domain.User, error) {
	var (
		u                  domain.User
		created, updated   string
		disabled           sql.NullString
		isAdmin, hasPasswd bool
	)
	if err := sc.Scan(&u.ID, &u.Username, &u.DisplayName, &u.Email, &hasPasswd, &isAdmin, &created, &updated, &disabled,
		&u.MustChangePassword, &u.TOTPEnabled); err != nil {
		return nil, err
	}
	u.IsAdmin, u.HasPassword = isAdmin, hasPasswd
	u.CreatedAt, u.UpdatedAt, u.DisabledAt = parseTS(created), parseTS(updated), parseNullTS(disabled)
	return &u, nil
}

// CreateUser inserts a user. passwordHash may be empty (no Web login yet).
func (q *Q) CreateUser(ctx context.Context, u *domain.User, passwordHash string) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO users
		(id, username, display_name, email, password_hash, is_admin, created_at, updated_at, disabled_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		u.ID, u.Username, u.DisplayName, nullStr(u.Email), nullStr(passwordHash), boolInt(u.IsAdmin),
		ts(u.CreatedAt), ts(u.UpdatedAt), tsPtr(u.DisabledAt))
	return mapErr(err, "user")
}

// GetUser returns a user by id.
func (q *Q) GetUser(ctx context.Context, id string) (*domain.User, error) {
	u, err := scanUser(q.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id = ?`, id))
	return u, mapErr(err, "user")
}

// GetUserByUsername returns a user by (case-insensitive) username.
func (q *Q) GetUserByUsername(ctx context.Context, username string) (*domain.User, error) {
	u, err := scanUser(q.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE username = ?`, username))
	return u, mapErr(err, "user")
}

// ListUsers returns all users ordered by creation.
func (q *Q) ListUsers(ctx context.Context) ([]*domain.User, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+userCols+` FROM users ORDER BY created_at, id`)
	if err != nil {
		return nil, mapErr(err, "user")
	}
	defer rows.Close()
	var out []*domain.User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// GetPasswordHash returns the stored password hash ("" if none).
func (q *Q) GetPasswordHash(ctx context.Context, userID string) (string, error) {
	var h sql.NullString
	err := q.db.QueryRowContext(ctx, `SELECT password_hash FROM users WHERE id = ?`, userID).Scan(&h)
	return h.String, mapErr(err, "user")
}

// SetPasswordHash sets (or clears, with "") the password hash.
func (q *Q) SetPasswordHash(ctx context.Context, userID, hash string) error {
	res, err := q.db.ExecContext(ctx, `UPDATE users SET password_hash = ?, updated_at = ? WHERE id = ?`,
		nullStr(hash), ts(domain.Now()), userID)
	return mustAffect(res, err, "user")
}

// SetUserDisabled disables (or re-enables) a user.
func (q *Q) SetUserDisabled(ctx context.Context, userID string, disabled bool) error {
	now := domain.Now()
	var at *string
	if disabled {
		s := ts(now)
		at = &s
	}
	res, err := q.db.ExecContext(ctx, `UPDATE users SET disabled_at = ?, updated_at = ? WHERE id = ?`, at, ts(now), userID)
	return mustAffect(res, err, "user")
}

func mustAffect(res sql.Result, err error, what string) error {
	if err != nil {
		return mapErr(err, what)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.NotFoundf("%s not found", what)
	}
	return nil
}

// ---- teams ----

// CreateTeam inserts a team.
func (q *Q) CreateTeam(ctx context.Context, t *domain.Team) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO teams (id, name, description, created_at, updated_at, archived_at)
		VALUES (?, ?, ?, ?, ?, ?)`, t.ID, t.Name, t.Description, ts(t.CreatedAt), ts(t.UpdatedAt), tsPtr(t.ArchivedAt))
	return mapErr(err, "team")
}

// GetTeam returns a team by id.
func (q *Q) GetTeam(ctx context.Context, id string) (*domain.Team, error) {
	var (
		t                domain.Team
		created, updated string
		archived         sql.NullString
	)
	err := q.db.QueryRowContext(ctx, `SELECT id, name, description, created_at, updated_at, archived_at FROM teams WHERE id = ?`, id).
		Scan(&t.ID, &t.Name, &t.Description, &created, &updated, &archived)
	if err != nil {
		return nil, mapErr(err, "team")
	}
	t.CreatedAt, t.UpdatedAt, t.ArchivedAt = parseTS(created), parseTS(updated), parseNullTS(archived)
	return &t, nil
}

// PutTeamMember adds a member or changes their role.
func (q *Q) PutTeamMember(ctx context.Context, m *domain.TeamMember) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO team_members (team_id, user_id, role, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (team_id, user_id) DO UPDATE SET role = excluded.role, updated_at = excluded.updated_at`,
		m.TeamID, m.UserID, string(m.Role), ts(m.CreatedAt), ts(m.UpdatedAt))
	return mapErr(err, "team member")
}

// RemoveTeamMember removes a membership.
func (q *Q) RemoveTeamMember(ctx context.Context, teamID, userID string) error {
	res, err := q.db.ExecContext(ctx, `DELETE FROM team_members WHERE team_id = ? AND user_id = ?`, teamID, userID)
	return mustAffect(res, err, "team member")
}

// TeamRole returns the user's role in a team; ok is false if the user is not
// a member or the team is archived.
func (q *Q) TeamRole(ctx context.Context, teamID, userID string) (role domain.Role, ok bool, err error) {
	var r string
	err = q.db.QueryRowContext(ctx, `SELECT tm.role FROM team_members tm JOIN teams t ON t.id = tm.team_id
		WHERE tm.team_id = ? AND tm.user_id = ? AND t.archived_at IS NULL`, teamID, userID).Scan(&r)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, mapErr(err, "team member")
	}
	return domain.Role(r), true, nil
}

// UserTeamRoles returns team_id -> role for every team the user belongs to.
func (q *Q) UserTeamRoles(ctx context.Context, userID string) (map[string]domain.Role, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT tm.team_id, tm.role FROM team_members tm
		JOIN teams t ON t.id = tm.team_id WHERE tm.user_id = ? AND t.archived_at IS NULL`, userID)
	if err != nil {
		return nil, mapErr(err, "team member")
	}
	defer rows.Close()
	out := map[string]domain.Role{}
	for rows.Next() {
		var id, r string
		if err := rows.Scan(&id, &r); err != nil {
			return nil, err
		}
		out[id] = domain.Role(r)
	}
	return out, rows.Err()
}
