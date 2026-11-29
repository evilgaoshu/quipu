package store

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// UpdateUser saves display name, email, admin flag and disabled_at.
func (q *Q) UpdateUser(ctx context.Context, u *domain.User) error {
	res, err := q.db.ExecContext(ctx, `UPDATE users SET display_name = ?, email = ?, is_admin = ?, disabled_at = ?,
		updated_at = ? WHERE id = ?`, u.DisplayName, nullStr(u.Email), boolInt(u.IsAdmin), tsPtr(u.DisabledAt),
		ts(u.UpdatedAt), u.ID)
	return mustAffect(res, err, "user")
}

// CountActiveAdmins counts enabled administrators.
func (q *Q) CountActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := q.db.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE is_admin = 1 AND disabled_at IS NULL`).Scan(&n)
	return n, mapErr(err, "user")
}

// GetUsers returns the users with the given ids (missing ids are skipped).
func (q *Q) GetUsers(ctx context.Context, ids []string) ([]*domain.User, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := q.db.QueryContext(ctx, `SELECT `+userCols+` FROM users WHERE id IN (`+placeholders(len(ids))+`)
		ORDER BY username COLLATE NOCASE`, anySlice(ids)...)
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

// AgentNames returns agent id -> (name, owner user id) for the given ids.
func (q *Q) AgentNames(ctx context.Context, ids []string) (map[string][2]string, error) {
	out := map[string][2]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := q.db.QueryContext(ctx, `SELECT id, name, user_id FROM agents WHERE id IN (`+placeholders(len(ids))+`)`,
		anySlice(ids)...)
	if err != nil {
		return nil, mapErr(err, "agent")
	}
	defer rows.Close()
	for rows.Next() {
		var id, name, owner string
		if err := rows.Scan(&id, &name, &owner); err != nil {
			return nil, err
		}
		out[id] = [2]string{name, owner}
	}
	return out, rows.Err()
}
