package store

import (
	"context"
	"database/sql"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

const teamCols = `id, name, description, created_at, updated_at, archived_at`

func scanTeam(sc interface{ Scan(...any) error }) (*domain.Team, error) {
	var (
		t                domain.Team
		created, updated string
		archived         sql.NullString
	)
	if err := sc.Scan(&t.ID, &t.Name, &t.Description, &created, &updated, &archived); err != nil {
		return nil, err
	}
	t.CreatedAt, t.UpdatedAt, t.ArchivedAt = parseTS(created), parseTS(updated), parseNullTS(archived)
	return &t, nil
}

// ListTeams returns teams ordered by name. ids restricts the result (nil:
// every team).
func (q *Q) ListTeams(ctx context.Context, ids []string, includeArchived bool) ([]*domain.Team, error) {
	var (
		where []string
		args  []any
	)
	if ids != nil {
		if len(ids) == 0 {
			return nil, nil
		}
		where = append(where, "id IN ("+placeholders(len(ids))+")")
		args = append(args, anySlice(ids)...)
	}
	if !includeArchived {
		where = append(where, "archived_at IS NULL")
	}
	query := `SELECT ` + teamCols + ` FROM teams`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	rows, err := q.db.QueryContext(ctx, query+" ORDER BY name COLLATE NOCASE, id", args...)
	if err != nil {
		return nil, mapErr(err, "team")
	}
	defer rows.Close()
	var out []*domain.Team
	for rows.Next() {
		t, err := scanTeam(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpdateTeam saves name, description and archival.
func (q *Q) UpdateTeam(ctx context.Context, t *domain.Team) error {
	res, err := q.db.ExecContext(ctx, `UPDATE teams SET name = ?, description = ?, updated_at = ?, archived_at = ? WHERE id = ?`,
		t.Name, t.Description, ts(t.UpdatedAt), tsPtr(t.ArchivedAt), t.ID)
	return mustAffect(res, err, "team")
}

// DeleteTeam deletes a team (members and invitations cascade). Teams that
// still own projects cannot be deleted (foreign key RESTRICT).
func (q *Q) DeleteTeam(ctx context.Context, id string) error {
	res, err := q.db.ExecContext(ctx, `DELETE FROM teams WHERE id = ?`, id)
	return mustAffect(res, err, "team")
}

// CountTeamProjects counts the team's projects, archived included.
func (q *Q) CountTeamProjects(ctx context.Context, teamID string) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM projects WHERE team_id = ?`, teamID).Scan(&n)
	return n, mapErr(err, "project")
}

// TeamMemberRole returns the user's role in a team even if the team is
// archived (for managing archived teams). ok is false for non-members.
func (q *Q) TeamMemberRole(ctx context.Context, teamID, userID string) (domain.Role, bool, error) {
	var r string
	err := q.db.QueryRowContext(ctx, `SELECT role FROM team_members WHERE team_id = ? AND user_id = ?`, teamID, userID).Scan(&r)
	if err == sql.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, mapErr(err, "team member")
	}
	return domain.Role(r), true, nil
}

// UserTeamRolesAll is UserTeamRoles including archived teams.
func (q *Q) UserTeamRolesAll(ctx context.Context, userID string) (map[string]domain.Role, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT team_id, role FROM team_members WHERE user_id = ?`, userID)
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

// MemberRow is a team membership with the member's user.
type MemberRow struct {
	domain.TeamMember
	User *domain.User
}

// ListTeamMembers returns the members of a team ordered by role then username.
func (q *Q) ListTeamMembers(ctx context.Context, teamID string) ([]MemberRow, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT tm.team_id, tm.role, tm.created_at, tm.updated_at,
		u.id, u.username, u.display_name, COALESCE(u.email, ''), u.password_hash IS NOT NULL, u.is_admin,
		u.created_at, u.updated_at, u.disabled_at
		FROM team_members tm JOIN users u ON u.id = tm.user_id WHERE tm.team_id = ?
		ORDER BY CASE tm.role WHEN 'owner' THEN 0 WHEN 'admin' THEN 1 WHEN 'member' THEN 2 ELSE 3 END,
		         u.username COLLATE NOCASE`, teamID)
	if err != nil {
		return nil, mapErr(err, "team member")
	}
	defer rows.Close()
	var out []MemberRow
	for rows.Next() {
		var (
			m                        MemberRow
			role, mcreated, mupdated string
			u                        domain.User
			ucreated, uupdated       string
			disabled                 sql.NullString
		)
		if err := rows.Scan(&m.TeamID, &role, &mcreated, &mupdated, &u.ID, &u.Username, &u.DisplayName, &u.Email,
			&u.HasPassword, &u.IsAdmin, &ucreated, &uupdated, &disabled); err != nil {
			return nil, err
		}
		m.UserID, m.Role = u.ID, domain.Role(role)
		m.CreatedAt, m.UpdatedAt = parseTS(mcreated), parseTS(mupdated)
		u.CreatedAt, u.UpdatedAt, u.DisabledAt = parseTS(ucreated), parseTS(uupdated), parseNullTS(disabled)
		m.User = &u
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetTeamMember returns one membership.
func (q *Q) GetTeamMember(ctx context.Context, teamID, userID string) (*domain.TeamMember, error) {
	var (
		m                domain.TeamMember
		role             string
		created, updated string
	)
	err := q.db.QueryRowContext(ctx, `SELECT team_id, user_id, role, created_at, updated_at FROM team_members
		WHERE team_id = ? AND user_id = ?`, teamID, userID).Scan(&m.TeamID, &m.UserID, &role, &created, &updated)
	if err != nil {
		return nil, mapErr(err, "team member")
	}
	m.Role, m.CreatedAt, m.UpdatedAt = domain.Role(role), parseTS(created), parseTS(updated)
	return &m, nil
}

// CountTeamRole counts members with a role.
func (q *Q) CountTeamRole(ctx context.Context, teamID string, role domain.Role) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM team_members WHERE team_id = ? AND role = ?`, teamID, string(role)).Scan(&n)
	return n, mapErr(err, "team member")
}

// CountTeamMembers returns team_id -> member count.
func (q *Q) CountTeamMembers(ctx context.Context, teamIDs []string) (map[string]int, error) {
	out := map[string]int{}
	if len(teamIDs) == 0 {
		return out, nil
	}
	rows, err := q.db.QueryContext(ctx, `SELECT team_id, count(*) FROM team_members WHERE team_id IN (`+
		placeholders(len(teamIDs))+`) GROUP BY team_id`, anySlice(teamIDs)...)
	if err != nil {
		return nil, mapErr(err, "team member")
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id string
			n  int
		)
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// TeamsSharedWith returns the ids of users who share at least one
// (unarchived) team with userID, userID included.
func (q *Q) TeamsSharedWith(ctx context.Context, userID string) (map[string]bool, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT DISTINCT o.user_id FROM team_members me
		JOIN team_members o ON o.team_id = me.team_id JOIN teams t ON t.id = me.team_id
		WHERE me.user_id = ? AND t.archived_at IS NULL`, userID)
	if err != nil {
		return nil, mapErr(err, "team member")
	}
	defer rows.Close()
	out := map[string]bool{userID: true}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// DeleteAgentGrantsInTeam removes the grants that agents of userID hold on
// the team's projects (used when the user leaves the team).
func (q *Q) DeleteAgentGrantsInTeam(ctx context.Context, teamID, userID string) (int64, error) {
	res, err := q.db.ExecContext(ctx, `DELETE FROM grants
		WHERE agent_id IN (SELECT id FROM agents WHERE user_id = ?)
		  AND project_id IN (SELECT id FROM projects WHERE team_id = ?)`, userID, teamID)
	if err != nil {
		return 0, mapErr(err, "grant")
	}
	return res.RowsAffected()
}

// ---- invitations ----

const inviteCols = `id, team_id, prefix, role, note, COALESCE(created_by, ''), created_at, expires_at,
	COALESCE(accepted_by, ''), accepted_at, revoked_at`

func scanInvite(sc interface{ Scan(...any) error }) (*domain.TeamInvite, error) {
	var (
		i                      domain.TeamInvite
		role, created, expires string
		accepted, revoked      sql.NullString
	)
	if err := sc.Scan(&i.ID, &i.TeamID, &i.Prefix, &role, &i.Note, &i.CreatedBy, &created, &expires,
		&i.AcceptedBy, &accepted, &revoked); err != nil {
		return nil, err
	}
	i.Role, i.CreatedAt, i.ExpiresAt = domain.Role(role), parseTS(created), parseTS(expires)
	i.AcceptedAt, i.RevokedAt = parseNullTS(accepted), parseNullTS(revoked)
	return &i, nil
}

// CreateInvite stores an invitation with the hash of its code.
func (q *Q) CreateInvite(ctx context.Context, i *domain.TeamInvite, codeHash string) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO team_invites
		(id, team_id, code_hash, prefix, role, note, created_by, created_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, i.ID, i.TeamID, codeHash, i.Prefix, string(i.Role), i.Note,
		nullStr(i.CreatedBy), ts(i.CreatedAt), ts(i.ExpiresAt))
	return mapErr(err, "invitation")
}

// GetInvite returns an invitation by id.
func (q *Q) GetInvite(ctx context.Context, id string) (*domain.TeamInvite, error) {
	i, err := scanInvite(q.db.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM team_invites WHERE id = ?`, id))
	return i, mapErr(err, "invitation")
}

// GetInviteByHash returns an invitation by the hash of its code.
func (q *Q) GetInviteByHash(ctx context.Context, codeHash string) (*domain.TeamInvite, error) {
	i, err := scanInvite(q.db.QueryRowContext(ctx, `SELECT `+inviteCols+` FROM team_invites WHERE code_hash = ?`, codeHash))
	return i, mapErr(err, "invitation")
}

// ListInvites returns a team's invitations, newest first.
func (q *Q) ListInvites(ctx context.Context, teamID string) ([]*domain.TeamInvite, error) {
	rows, err := q.db.QueryContext(ctx, `SELECT `+inviteCols+` FROM team_invites WHERE team_id = ?
		ORDER BY created_at DESC, id DESC`, teamID)
	if err != nil {
		return nil, mapErr(err, "invitation")
	}
	defer rows.Close()
	var out []*domain.TeamInvite
	for rows.Next() {
		i, err := scanInvite(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// AcceptInvite marks a pending invitation accepted. It fails with
// ErrConflict if the invitation was already used, revoked or has expired.
func (q *Q) AcceptInvite(ctx context.Context, id, userID string, at time.Time) error {
	res, err := q.db.ExecContext(ctx, `UPDATE team_invites SET accepted_by = ?, accepted_at = ?
		WHERE id = ? AND accepted_at IS NULL AND revoked_at IS NULL AND expires_at > ?`, userID, ts(at), id, ts(at))
	if err != nil {
		return mapErr(err, "invitation")
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return domain.Conflictf("invitation is no longer valid")
	}
	return nil
}

// RevokeInvite revokes a pending invitation (idempotent for revoked ones).
func (q *Q) RevokeInvite(ctx context.Context, teamID, id string, at time.Time) error {
	res, err := q.db.ExecContext(ctx, `UPDATE team_invites SET revoked_at = COALESCE(revoked_at, ?)
		WHERE id = ? AND team_id = ? AND accepted_at IS NULL`, ts(at), id, teamID)
	return mustAffect(res, err, "invitation")
}
