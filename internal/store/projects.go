package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
)

const projectCols = `id, kind, COALESCE(owner_user_id, ''), COALESCE(team_id, ''), name, description,
	settings, created_at, updated_at, archived_at`

func scanProject(sc interface{ Scan(...any) error }) (*domain.Project, error) {
	var (
		p                domain.Project
		kind, settings   string
		created, updated string
		archived         sql.NullString
	)
	if err := sc.Scan(&p.ID, &kind, &p.OwnerUserID, &p.TeamID, &p.Name, &p.Description,
		&settings, &created, &updated, &archived); err != nil {
		return nil, err
	}
	p.Kind = domain.ProjectKind(kind)
	if err := json.Unmarshal([]byte(settings), &p.Settings); err != nil {
		return nil, err
	}
	p.CreatedAt, p.UpdatedAt, p.ArchivedAt = parseTS(created), parseTS(updated), parseNullTS(archived)
	p.Bindings = []domain.Binding{}
	return &p, nil
}

// CreateProject inserts a project and its bindings.
func (q *Q) CreateProject(ctx context.Context, p *domain.Project) error {
	settings, err := toJSON(p.Settings)
	if err != nil {
		return err
	}
	_, err = q.db.ExecContext(ctx, `INSERT INTO projects
		(id, kind, owner_user_id, team_id, name, description, settings, created_at, updated_at, archived_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		p.ID, string(p.Kind), nullStr(p.OwnerUserID), nullStr(p.TeamID), p.Name, p.Description, settings,
		ts(p.CreatedAt), ts(p.UpdatedAt), tsPtr(p.ArchivedAt))
	if err != nil {
		return mapErr(err, "project")
	}
	for i := range p.Bindings {
		b := &p.Bindings[i]
		b.ProjectID = p.ID
		if err := q.AddBinding(ctx, b); err != nil {
			return err
		}
	}
	return nil
}

// GetProject returns a project (with bindings) by id.
func (q *Q) GetProject(ctx context.Context, id string) (*domain.Project, error) {
	p, err := scanProject(q.db.QueryRowContext(ctx, `SELECT `+projectCols+` FROM projects WHERE id = ?`, id))
	if err != nil {
		return nil, mapErr(err, "project")
	}
	if err := q.attachBindings(ctx, []*domain.Project{p}); err != nil {
		return nil, err
	}
	return p, nil
}

// ProjectFilter selects projects. Empty filter returns every project.
type ProjectFilter struct {
	// OwnerUserID and TeamIDs are OR-ed: personal projects of the owner plus
	// projects of any of the teams.
	OwnerUserID     string
	TeamIDs         []string
	IDs             []string
	Name            string // exact, case-insensitive
	IncludeArchived bool
}

// ListProjects returns projects matching f, ordered by kind then name.
func (q *Q) ListProjects(ctx context.Context, f ProjectFilter) ([]*domain.Project, error) {
	var (
		where []string
		args  []any
	)
	var owner []string
	if f.OwnerUserID != "" {
		owner = append(owner, "(kind = 'personal' AND owner_user_id = ?)")
		args = append(args, f.OwnerUserID)
	}
	if len(f.TeamIDs) > 0 {
		owner = append(owner, "(kind = 'team' AND team_id IN ("+placeholders(len(f.TeamIDs))+"))")
		args = append(args, anySlice(f.TeamIDs)...)
	}
	if len(owner) > 0 {
		where = append(where, "("+strings.Join(owner, " OR ")+")")
	}
	if len(f.IDs) > 0 {
		where = append(where, "id IN ("+placeholders(len(f.IDs))+")")
		args = append(args, anySlice(f.IDs)...)
	}
	if f.Name != "" {
		where = append(where, "name = ? COLLATE NOCASE")
		args = append(args, f.Name)
	}
	if !f.IncludeArchived {
		where = append(where, "archived_at IS NULL")
	}
	query := `SELECT ` + projectCols + ` FROM projects`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += " ORDER BY kind, name COLLATE NOCASE, id"
	rows, err := q.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err, "project")
	}
	defer rows.Close()
	var out []*domain.Project
	for rows.Next() {
		p, err := scanProject(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := q.attachBindings(ctx, out); err != nil {
		return nil, err
	}
	return out, nil
}

// UpdateProject saves name, description and settings.
func (q *Q) UpdateProject(ctx context.Context, p *domain.Project) error {
	settings, err := toJSON(p.Settings)
	if err != nil {
		return err
	}
	res, err := q.db.ExecContext(ctx, `UPDATE projects SET name = ?, description = ?, settings = ?, updated_at = ?,
		archived_at = ? WHERE id = ?`, p.Name, p.Description, settings, ts(p.UpdatedAt), tsPtr(p.ArchivedAt), p.ID)
	return mustAffect(res, err, "project")
}

// AddBinding inserts a binding.
func (q *Q) AddBinding(ctx context.Context, b *domain.Binding) error {
	_, err := q.db.ExecContext(ctx, `INSERT INTO project_bindings (id, project_id, type, pattern, created_at)
		VALUES (?, ?, ?, ?, ?)`, b.ID, b.ProjectID, string(b.Type), b.Pattern, ts(b.CreatedAt))
	return mapErr(err, "binding")
}

// RemoveBinding deletes a binding of a project.
func (q *Q) RemoveBinding(ctx context.Context, projectID, bindingID string) error {
	res, err := q.db.ExecContext(ctx, `DELETE FROM project_bindings WHERE id = ? AND project_id = ?`, bindingID, projectID)
	return mustAffect(res, err, "binding")
}

func (q *Q) attachBindings(ctx context.Context, ps []*domain.Project) error {
	if len(ps) == 0 {
		return nil
	}
	byID := make(map[string]*domain.Project, len(ps))
	ids := make([]any, 0, len(ps))
	for _, p := range ps {
		byID[p.ID] = p
		ids = append(ids, p.ID)
	}
	rows, err := q.db.QueryContext(ctx, `SELECT id, project_id, type, pattern, created_at FROM project_bindings
		WHERE project_id IN (`+placeholders(len(ids))+`) ORDER BY created_at, id`, ids...)
	if err != nil {
		return mapErr(err, "binding")
	}
	defer rows.Close()
	for rows.Next() {
		var (
			b       domain.Binding
			typ, at string
		)
		if err := rows.Scan(&b.ID, &b.ProjectID, &typ, &b.Pattern, &at); err != nil {
			return err
		}
		b.Type, b.CreatedAt = domain.BindingType(typ), parseTS(at)
		if p := byID[b.ProjectID]; p != nil {
			p.Bindings = append(p.Bindings, b)
		}
	}
	return rows.Err()
}
