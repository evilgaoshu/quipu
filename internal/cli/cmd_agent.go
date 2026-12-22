package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { addCommand(newAgentCmd) }

// defaultAgentPerms are granted by `agent create` unless --perms is given.
// delete is left out on purpose: deletion should be a deliberate grant.
const defaultAgentPerms = "read,inject,write,update"

func newAgentCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "agent",
		Short: "Manage agents, their API keys and grants",
	}
	cmd.AddCommand(newAgentCreateCmd(g), newAgentListCmd(g), newAgentGrantCmd(g), newAgentKeyCmd(g))
	return cmd
}

func withApp(g *globalFlags, cmd *cobra.Command, fn func(ctx context.Context, a *app.App) error) error {
	a, err := g.openApp(cmd.Context(), io.Discard)
	if err != nil {
		return err
	}
	defer a.Close()
	return fn(cmd.Context(), a)
}

func newAgentCreateCmd(g *globalFlags) *cobra.Command {
	var (
		harness, desc, perms, userRef string
		projects                      []string
		noKey, asJSON                 bool
	)
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create an agent, grant it projects and print a new API key (shown once)",
		Long: `Create an agent owned by the admin user (or --user), grant it permissions on
projects (default: all of the user's personal projects) and print an API key.

The key is printed exactly once; only its SHA-256 hash is stored.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			perm, err := domain.ParsePermList(perms)
			if err != nil {
				return err
			}
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				p, err := defaultUser(ctx, a, userRef)
				if err != nil {
					return err
				}
				var targets []*domain.Project
				if len(projects) == 0 {
					list, err := a.Projects.List(ctx, p)
					if err != nil {
						return err
					}
					for _, pa := range list {
						if pa.Project.Kind == domain.ProjectPersonal && !pa.Project.Archived() {
							targets = append(targets, pa.Project)
						}
					}
				} else {
					for _, ref := range projects {
						pa, err := a.Projects.Find(ctx, p, ref)
						if err != nil {
							return err
						}
						targets = append(targets, pa.Project)
					}
				}
				ag, err := a.Agents.Create(ctx, p, service.CreateAgentInput{Name: args[0], Harness: harness, Description: desc})
				if err != nil {
					return err
				}
				type grantOut struct {
					Project string   `json:"project"`
					ID      string   `json:"project_id"`
					Perms   []string `json:"perms"`
				}
				var grants []grantOut
				if perm != domain.PermNone {
					for _, proj := range targets {
						if _, err := a.Grants.Put(ctx, p, ag.ID, proj.ID, perm); err != nil {
							return err
						}
						grants = append(grants, grantOut{Project: proj.Name, ID: proj.ID, Perms: perm.Strings()})
					}
				}
				var key *domain.APIKey
				var plaintext string
				if !noKey {
					if key, plaintext, err = a.Agents.CreateKey(ctx, p, ag.ID, service.CreateKeyInput{Name: "default"}); err != nil {
						return err
					}
				}
				out := cmd.OutOrStdout()
				if asJSON {
					enc := json.NewEncoder(out)
					enc.SetIndent("", "  ")
					return enc.Encode(map[string]any{"agent": ag, "grants": grants, "key": key, "api_key": plaintext})
				}
				fmt.Fprintf(out, "Created agent %q (%s) for user %s\n", ag.Name, ag.ID, p.Username)
				if len(grants) == 0 {
					fmt.Fprintln(out, "Grants: none (use `quipu agent grant`)")
				}
				for _, gr := range grants {
					fmt.Fprintf(out, "Grant:  %s -> %s\n", gr.Project, strings.Join(gr.Perms, ","))
				}
				if plaintext != "" {
					fmt.Fprintln(out)
					fmt.Fprintln(out, "API key (shown only once; store it now):")
					fmt.Fprintln(out, "  "+plaintext)
					fmt.Fprintln(out)
					fmt.Fprintln(out, "Try it:")
					fmt.Fprintf(out, "  curl -H \"Authorization: Bearer <key>\" %s/v1/auth/me\n", a.Config.ServerURL())
				}
				return nil
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&harness, "harness", "", "harness this agent runs in (claude-code, codex, gemini-cli, ...)")
	f.StringVar(&desc, "description", "", "free-form description")
	f.StringVar(&perms, "perms", defaultAgentPerms, "permissions to grant: read,inject,write,update,delete,sessions or all (all excludes sessions; '' for none)")
	f.StringSliceVar(&projects, "project", nil, "project id or name to grant (repeatable; default: all personal projects)")
	f.StringVar(&userRef, "user", "", "owning user (default: the admin user)")
	f.BoolVar(&noKey, "no-key", false, "do not create an API key")
	f.BoolVar(&asJSON, "json", false, "print JSON (includes the plaintext key)")
	return cmd
}

func newAgentListCmd(g *globalFlags) *cobra.Command {
	var (
		userRef string
		asJSON  bool
	)
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List agents with their keys and grants",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				p, err := defaultUser(ctx, a, userRef)
				if err != nil {
					return err
				}
				agents, err := a.Agents.List(ctx, p)
				if err != nil {
					return err
				}
				type row struct {
					Agent  *domain.Agent       `json:"agent"`
					Keys   []*domain.APIKey    `json:"keys"`
					Grants []service.GrantView `json:"grants"`
				}
				rows := make([]row, 0, len(agents))
				names := map[string]string{}
				for _, ag := range agents {
					keys, err := a.Agents.ListKeys(ctx, p, ag.ID)
					if err != nil {
						return err
					}
					grants, err := a.Grants.List(ctx, p, ag.ID)
					if err != nil {
						return err
					}
					for _, gr := range grants {
						if _, ok := names[gr.ProjectID]; !ok {
							if pa, err := a.Projects.Get(ctx, p, gr.ProjectID); err == nil {
								names[gr.ProjectID] = pa.Project.Name
							} else {
								names[gr.ProjectID] = gr.ProjectID
							}
						}
					}
					rows = append(rows, row{Agent: ag, Keys: keys, Grants: grants})
				}
				out := cmd.OutOrStdout()
				if asJSON {
					enc := json.NewEncoder(out)
					enc.SetIndent("", "  ")
					return enc.Encode(rows)
				}
				if len(rows) == 0 {
					fmt.Fprintln(out, "No agents. Create one with `quipu agent create <name>`.")
					return nil
				}
				tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "NAME\tID\tHARNESS\tSTATUS\tKEYS\tGRANTS (effective)")
				now := domain.Now()
				for _, r := range rows {
					status := "active"
					if r.Agent.DisabledAt != nil {
						status = "disabled"
					}
					var keys []string
					for _, k := range r.Keys {
						if k.Active(now) {
							keys = append(keys, k.Prefix+"...")
						}
					}
					var grants []string
					for _, gr := range r.Grants {
						grants = append(grants, names[gr.ProjectID]+":"+gr.Effective.String())
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", r.Agent.Name, r.Agent.ID, dash(r.Agent.Harness), status,
						dash(strings.Join(keys, " ")), dash(strings.Join(grants, " ")))
				}
				return tw.Flush()
			})
		},
	}
	cmd.Flags().StringVar(&userRef, "user", "", "owning user (default: the admin user)")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func newAgentGrantCmd(g *globalFlags) *cobra.Command {
	var userRef string
	cmd := &cobra.Command{
		Use:   "grant <agent> <project> <perms>",
		Short: "Set an agent's permissions on a project (perms: read,inject,write,update,delete,sessions | all | none; all excludes sessions)",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				p, err := defaultUser(ctx, a, userRef)
				if err != nil {
					return err
				}
				ag, err := a.Agents.Find(ctx, p, args[0])
				if err != nil {
					return err
				}
				pa, err := a.Projects.Find(ctx, p, args[1])
				if err != nil {
					return err
				}
				if strings.EqualFold(args[2], "none") {
					if err := a.Grants.Delete(ctx, p, ag.ID, pa.Project.ID); err != nil {
						return err
					}
					fmt.Fprintf(cmd.OutOrStdout(), "Revoked %s on %s\n", ag.Name, pa.Project.Name)
					return nil
				}
				perm, err := domain.ParsePermList(args[2])
				if err != nil {
					return err
				}
				if _, err := a.Grants.Put(ctx, p, ag.ID, pa.Project.ID, perm); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Granted %s on %s: %s\n", ag.Name, pa.Project.Name, perm)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&userRef, "user", "", "acting user (default: the admin user)")
	return cmd
}

func newAgentKeyCmd(g *globalFlags) *cobra.Command {
	var userRef string
	key := &cobra.Command{Use: "key", Short: "Create or revoke API keys"}
	create := &cobra.Command{
		Use:   "create <agent>",
		Short: "Create another API key for an agent (shown once)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				p, err := defaultUser(ctx, a, userRef)
				if err != nil {
					return err
				}
				ag, err := a.Agents.Find(ctx, p, args[0])
				if err != nil {
					return err
				}
				k, plaintext, err := a.Agents.CreateKey(ctx, p, ag.ID, service.CreateKeyInput{})
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Key %s for %s (shown only once):\n  %s\n", k.ID, ag.Name, plaintext)
				return nil
			})
		},
	}
	revoke := &cobra.Command{
		Use:   "revoke <key-id>",
		Short: "Revoke an API key immediately",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				p, err := defaultUser(ctx, a, userRef)
				if err != nil {
					return err
				}
				if err := a.Agents.RevokeKey(ctx, p, args[0]); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Revoked key %s\n", args[0])
				return nil
			})
		},
	}
	key.PersistentFlags().StringVar(&userRef, "user", "", "acting user (default: the admin user)")
	key.AddCommand(create, revoke)
	return key
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
