package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// User management from the local CLI acts as the system principal: whoever
// can run the CLI against the database is the instance operator.

func newUserAddCmd(g *globalFlags) *cobra.Command {
	var (
		displayName, email        string
		admin, pwStdin, temporary bool
	)
	cmd := &cobra.Command{
		Use:   "add <username>",
		Short: "Create a user with a personal project (optionally with a password)",
		Long: `Create a user and their default personal project. Give the password with
--password-stdin (first line of standard input), or set it later with
` + "`quipu user passwd <username>`" + `. Users without a password cannot log in
to the Web UI but can still own agents. A password given here is temporary by
default: the user chooses their own at the first Web sign-in
(--temporary-password=false to keep it).`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			pw := ""
			if pwStdin {
				var err error
				if pw, err = readPassword(cmd, true, "", false); err != nil {
					return err
				}
			}
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				u, err := a.Users.CreateWithProject(ctx, domain.SystemPrincipal(), service.AdminCreateUserInput{
					Username: args[0], DisplayName: displayName, Email: email, IsAdmin: admin, Password: pw,
					MustChangePassword: &temporary,
				})
				if err != nil {
					return err
				}
				state := "no password (run `quipu user passwd " + u.Username + "`)"
				if u.HasPassword {
					state = "password set"
					if u.MustChangePassword {
						state += " (must be changed at the first sign-in)"
					}
				}
				role := "user"
				if u.IsAdmin {
					role = "administrator"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Created %s %s (%s); %s\n", role, u.Username, u.ID, state)
				return nil
			})
		},
	}
	f := cmd.Flags()
	f.StringVar(&displayName, "display-name", "", "display name (default: the username)")
	f.StringVar(&email, "email", "", "e-mail address")
	f.BoolVar(&admin, "admin", false, "make the user an instance administrator")
	f.BoolVar(&pwStdin, "password-stdin", false, "read the Web login password from the first line of standard input")
	f.BoolVar(&temporary, "temporary-password", true, "require the user to change the password at their first Web sign-in")
	return cmd
}

func newUserListCmd(g *globalFlags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List users",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				users, err := a.Users.List(ctx, domain.SystemPrincipal(), service.ListUsersInput{IncludeDisabled: true})
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if asJSON {
					enc := json.NewEncoder(out)
					enc.SetIndent("", "  ")
					return enc.Encode(users)
				}
				tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
				fmt.Fprintln(tw, "USERNAME\tID\tADMIN\tPASSWORD\t2FA\tSTATUS\tDISPLAY NAME")
				for _, u := range users {
					status := "active"
					if u.DisabledAt != nil {
						status = "disabled"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", u.Username, u.ID, yesNo(u.IsAdmin), yesNo(u.HasPassword),
						yesNo(u.TOTPEnabled), status, u.DisplayName)
				}
				return tw.Flush()
			})
		},
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	return cmd
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}

func newUserDisableCmd(g *globalFlags, disable bool) *cobra.Command {
	use, short := "disable <username>", "Disable a user: signs out their Web sessions and stops all their agents"
	if !disable {
		use, short = "enable <username>", "Re-enable a disabled user"
	}
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				u, err := a.Users.Get(ctx, args[0])
				if err != nil {
					return err
				}
				d := disable
				u, err = a.Users.Update(ctx, domain.SystemPrincipal(), u.ID, service.UpdateUserInput{Disabled: &d})
				if err != nil {
					return err
				}
				state := "enabled"
				if u.DisabledAt != nil {
					state = "disabled"
				}
				fmt.Fprintf(cmd.OutOrStdout(), "User %s is %s.\n", u.Username, state)
				return nil
			})
		},
	}
}
