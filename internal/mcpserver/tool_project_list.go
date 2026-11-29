package mcpserver

import (
	"context"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
)

func init() { RegisterTools("project_list", registerProjectList) }

// ProjectListInput has no parameters.
type ProjectListInput struct{}

// ProjectListOutput lists accessible projects.
type ProjectListOutput struct {
	Projects []ProjectView `json:"projects"`
}

func registerProjectList(s *mcp.Server, a *app.App) {
	AddTool(s, a, &mcp.Tool{
		Name:        "project_list",
		Title:       "List memory projects",
		Description: "List the Quipu projects this agent can access, with its effective permissions on each.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, func(ctx context.Context, p *domain.Principal, _ ProjectListInput) (ProjectListOutput, error) {
		list, err := a.Projects.List(ctx, p)
		if err != nil {
			return ProjectListOutput{}, err
		}
		out := ProjectListOutput{Projects: make([]ProjectView, 0, len(list))}
		for _, pa := range list {
			out.Projects = append(out.Projects, projectView(pa.Project, pa.Perms))
		}
		return out, nil
	})
}
