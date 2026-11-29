package cli

import (
	"context"
	"fmt"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { addCommand(newTeamCmd) }

// teamFlags: team commands act as a user (default: the first admin), with
// that user's rights (administrators may manage any team).
type teamFlags struct {
	*globalFlags
	user string
}

func newTeamCmd(g *globalFlags) *cobra.Command {
	tf := &teamFlags{globalFlags: g}
	cmd := &cobra.Command{
		Use:   "team",
		Short: "Manage teams, members, invitations and team projects",
	}
	cmd.PersistentFlags().StringVar(&tf.user, "user", "", "act as this user (default: the admin user)")
	cmd.AddCommand(newTeamCreateCmd(tf), newTeamListCmd(tf), newTeamMembersCmd(tf), newTeamAddCmd(tf),
		newTeamRoleCmd(tf), newTeamRemoveCmd(tf), newTeamInviteCmd(tf), newTeamProjectCmd(tf))
	return cmd
}

func (tf *teamFlags) run(cmd *cobra.Command, fn func(ctx context.Context, a *app.App, p *domain.Principal) error) error {
	return withApp(tf.globalFlags, cmd, func(ctx context.Context, a *app.App) error {
		p, err := defaultUser(ctx, a, tf.user)
		if err != nil {
			return err
		}
		return fn(ctx, a, p)
	})
}

// findTeam resolves a team by id or (case-insensitive) name.
func findTeam(ctx context.Context, a *app.App, p *domain.Principal, ref string) (*service.TeamView, error) {
	if t, err := a.Teams.Get(ctx, p, ref); err == nil {
		return t, nil
	}
	list, err := a.Teams.List(ctx, p, true)
	if err != nil {
		return nil, err
	}
	for _, t := range list {
		if strings.EqualFold(t.Name, ref) {
			return t, nil
		}
	}
	return nil, domain.NotFoundf("team %q not found", ref)
}

func newTeamCreateCmd(tf *teamFlags) *cobra.Command {
	var desc string
	cmd := &cobra.Command{
		Use:   "create <name>",
		Short: "Create a team (the acting user becomes its owner)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return tf.run(cmd, func(ctx context.Context, a *app.App, p *domain.Principal) error {
				t, err := a.Teams.Create(ctx, p, service.CreateTeamInput{Name: args[0], Description: desc})
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Created team %s (%s); owner %s\n", t.Name, t.ID, p.Username)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&desc, "description", "", "description")
	return cmd
}

func newTeamListCmd(tf *teamFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List teams",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return tf.run(cmd, func(ctx context.Context, a *app.App, p *domain.Principal) error {
				list, err := a.Teams.List(ctx, p, true)
				if err != nil {
					return err
				}
				tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "NAME\tID\tMEMBERS\tYOUR ROLE\tSTATUS")
				for _, t := range list {
					status := "active"
					if t.ArchivedAt != nil {
						status = "archived"
					}
					role := string(t.Role)
					if role == "" {
						role = "-"
					}
					fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", t.Name, t.ID, t.MemberCount, role, status)
				}
				return tw.Flush()
			})
		},
	}
}

func newTeamMembersCmd(tf *teamFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "members <team>",
		Short: "List a team's members",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return tf.run(cmd, func(ctx context.Context, a *app.App, p *domain.Principal) error {
				t, err := findTeam(ctx, a, p, args[0])
				if err != nil {
					return err
				}
				ms, err := a.Teams.Members(ctx, p, t.ID)
				if err != nil {
					return err
				}
				tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "USERNAME\tROLE\tUSER ID")
				for _, m := range ms {
					name := m.Username
					if m.Disabled {
						name += " (disabled)"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\n", name, m.Role, m.UserID)
				}
				return tw.Flush()
			})
		},
	}
}

func newTeamAddCmd(tf *teamFlags) *cobra.Command {
	var role string
	cmd := &cobra.Command{
		Use:   "add <team> <username>",
		Short: "Add an existing user to a team",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := domain.ParseRole(role)
			if err != nil {
				return err
			}
			return tf.run(cmd, func(ctx context.Context, a *app.App, p *domain.Principal) error {
				t, err := findTeam(ctx, a, p, args[0])
				if err != nil {
					return err
				}
				m, err := a.Teams.AddMember(ctx, p, t.ID, args[1], r)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Added %s to %s as %s\n", m.Username, t.Name, m.Role)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&role, "role", string(domain.RoleMember), "role: owner|admin|member|viewer")
	return cmd
}

func newTeamRoleCmd(tf *teamFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "role <team> <username> <owner|admin|member|viewer>",
		Short: "Change a member's role",
		Args:  cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := domain.ParseRole(args[2])
			if err != nil {
				return err
			}
			return tf.run(cmd, func(ctx context.Context, a *app.App, p *domain.Principal) error {
				t, err := findTeam(ctx, a, p, args[0])
				if err != nil {
					return err
				}
				u, err := a.Users.Get(ctx, args[1])
				if err != nil {
					return err
				}
				m, err := a.Teams.SetRole(ctx, p, t.ID, u.ID, r)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "%s is now %s of %s\n", m.Username, m.Role, t.Name)
				return nil
			})
		},
	}
}

func newTeamRemoveCmd(tf *teamFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <team> <username>",
		Short: "Remove a member (their agents lose access to the team's projects immediately)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return tf.run(cmd, func(ctx context.Context, a *app.App, p *domain.Principal) error {
				t, err := findTeam(ctx, a, p, args[0])
				if err != nil {
					return err
				}
				u, err := a.Users.Get(ctx, args[1])
				if err != nil {
					return err
				}
				if err := a.Teams.RemoveMember(ctx, p, t.ID, u.ID); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Removed %s from %s\n", u.Username, t.Name)
				return nil
			})
		},
	}
}

func newTeamInviteCmd(tf *teamFlags) *cobra.Command {
	var (
		role    string
		expires time.Duration
		note    string
	)
	cmd := &cobra.Command{
		Use:   "invite <team>",
		Short: "Create a one-time invitation code (shown once)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			r, err := domain.ParseRole(role)
			if err != nil {
				return err
			}
			return tf.run(cmd, func(ctx context.Context, a *app.App, p *domain.Principal) error {
				t, err := findTeam(ctx, a, p, args[0])
				if err != nil {
					return err
				}
				inv, err := a.Teams.CreateInvite(ctx, p, t.ID, service.CreateInviteInput{Role: r, ExpiresIn: expires, Note: note})
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				fmt.Fprintf(out, "Invitation to %s as %s, valid until %s (shown only once):\n", t.Name, inv.Role, inv.ExpiresAt.Format(time.RFC3339))
				fmt.Fprintf(out, "  code: %s\n", inv.Code)
				fmt.Fprintf(out, "  link: %s/invite/%s\n", a.Config.ServerURL(), inv.Code)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&role, "role", string(domain.RoleMember), "role: owner|admin|member|viewer")
	cmd.Flags().DurationVar(&expires, "expires", service.DefaultInviteTTL, "lifetime (at most 720h)")
	cmd.Flags().StringVar(&note, "note", "", "note shown to team admins")
	return cmd
}

func newTeamProjectCmd(tf *teamFlags) *cobra.Command {
	var (
		desc  string
		repos []string
	)
	cmd := &cobra.Command{
		Use:   "project <team> <project name>",
		Short: "Create a team project (agent writes go to review; only human-confirmed memories are injected)",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return tf.run(cmd, func(ctx context.Context, a *app.App, p *domain.Principal) error {
				t, err := findTeam(ctx, a, p, args[0])
				if err != nil {
					return err
				}
				in := service.CreateProjectInput{Kind: domain.ProjectTeam, TeamID: t.ID, Name: args[1], Description: desc}
				for _, r := range repos {
					in.Bindings = append(in.Bindings, service.BindingInput{Type: domain.BindingGitRemote, Pattern: r})
				}
				proj, err := a.Projects.Create(ctx, p, in)
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Created team project %s (%s) in %s\n", proj.Name, proj.ID, t.Name)
				return nil
			})
		},
	}
	cmd.Flags().StringVar(&desc, "description", "", "description")
	cmd.Flags().StringSliceVar(&repos, "repo", nil, "bind to a git remote (repeatable)")
	return cmd
}
