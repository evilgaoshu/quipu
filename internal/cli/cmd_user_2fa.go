package cli

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
)

// envAdminPasswordTemporary controls whether an admin password taken from
// the environment or standard input must be changed at the first sign-in.
const envAdminPasswordTemporary = "QUIPU_ADMIN_PASSWORD_TEMPORARY"

// adminPasswordTemporaryDefault is the default of init's
// --temporary-password: true unless $QUIPU_ADMIN_PASSWORD_TEMPORARY is a
// false value.
func adminPasswordTemporaryDefault() bool {
	v := strings.TrimSpace(os.Getenv(envAdminPasswordTemporary))
	if v == "" {
		return true
	}
	b, err := strconv.ParseBool(v)
	return err != nil || b
}

func newUserReset2FACmd(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "reset-2fa <username>",
		Short: "Remove a user's two-factor authentication (lost device)",
		Long: `Remove the user's authenticator and recovery codes, so they can sign in to the
Web UI with their password alone. If the server requires two-factor
authentication they set it up again right after signing in. Works on the
local database, so it also recovers the last administrator. The reset is
recorded in the audit log.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				u, err := a.Users.Get(ctx, args[0])
				if err != nil {
					return err
				}
				if err := a.MFA.Reset(ctx, domain.SystemPrincipal(), u.ID); err != nil {
					return err
				}
				if u.TOTPEnabled {
					fmt.Fprintf(cmd.OutOrStdout(), "Two-factor authentication of %s was reset.\n", u.Username)
				} else {
					fmt.Fprintf(cmd.OutOrStdout(), "%s had no two-factor authentication; nothing to reset.\n", u.Username)
				}
				return nil
			})
		},
	}
}
