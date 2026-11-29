package mcpserver

import (
	"context"
	"errors"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
)

func init() { RegisterTools("project_list", registerProjectList) }

// ProjectListInput optionally describes where the agent is working, so the
// result can say which project memory_add would use.
type ProjectListInput struct {
	Repo string `json:"repo,omitempty" jsonschema:"git remote of the current repository, to report the default project for memory_add"`
	Cwd  string `json:"cwd,omitempty" jsonschema:"absolute path of the current working directory, to report the default project for memory_add"`
}

// ProjectListOutput lists accessible projects.
type ProjectListOutput struct {
	Projects []ProjectView `json:"projects"`
	// DefaultWriteProject is where memory_add without "project" would write.
	DefaultWriteProject *projectRef `json:"default_write_project,omitempty"`
	// DefaultWriteError explains why there is no default (pass project explicitly).
	DefaultWriteError string `json:"default_write_error,omitempty"`
}

func registerProjectList(s *mcp.Server, a *app.App) {
	AddTool(s, a, &mcp.Tool{
		Name:  "project_list",
		Title: "List memory projects",
		Description: `List the Quipu projects this agent can access, with its effective permissions on each (read, inject, write, update, delete) and the repositories/paths each project is bound to (none = global).

Pass "repo" and/or "cwd" to also learn which project memory_add would choose when called without "project" (default_write_project), or why it cannot choose (default_write_error).`,
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, p *domain.Principal, in ProjectListInput) (ProjectListOutput, error) {
		list, err := a.Projects.List(ctx, p)
		if err != nil {
			return ProjectListOutput{}, err
		}
		out := ProjectListOutput{Projects: make([]ProjectView, 0, len(list))}
		for _, pa := range list {
			out.Projects = append(out.Projects, projectView(pa.Project, pa.Perms))
		}
		wc, _ := workContext(ctx, a, p, WorkArgs{Repo: in.Repo, Cwd: in.Cwd})
		if t, err := a.Projects.ResolveWriteTarget(ctx, p, wc); err == nil {
			out.DefaultWriteProject = &projectRef{ID: t.Access.Project.ID, Name: t.Access.Project.Name, Reason: t.Reason}
		} else if de := (*domain.Error)(nil); errors.As(err, &de) {
			out.DefaultWriteError = de.Msg
		} else {
			return ProjectListOutput{}, err
		}
		return out, nil
	})
}
