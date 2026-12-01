package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() { addCommand(newUserCmd) }

func newUserCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "user",
		Short: "Manage users (accounts and Web login passwords)",
	}
	cmd.AddCommand(newUserPasswdCmd(g), newUserAddCmd(g), newUserListCmd(g), newUserDisableCmd(g, true), newUserDisableCmd(g, false),
		newUserReset2FACmd(g))
	return cmd
}

func newUserPasswdCmd(g *globalFlags) *cobra.Command {
	var fromStdin, temporary bool
	cmd := &cobra.Command{
		Use:   "passwd [username]",
		Short: "Set a user's Web login password (default: the admin user)",
		Long: `Set the password used to log in to the Web UI. Existing Web sessions of the
user are signed out. The password is read from the terminal (asked twice), or
as the first line of standard input with --password-stdin:

  printf '%s\n' "$PASSWORD" | quipu user passwd --password-stdin

With --temporary-password the user must choose a new password at their next
Web sign-in (use it when you reset someone else's password).`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			ref := ""
			if len(args) == 1 {
				ref = args[0]
			}
			return withApp(g, cmd, func(ctx context.Context, a *app.App) error {
				p, err := defaultUser(ctx, a, ref)
				if err != nil {
					return err
				}
				pw, err := readPassword(cmd, fromStdin, fmt.Sprintf("New password for %s: ", p.Username), false)
				if err != nil {
					return err
				}
				if err := a.Users.SetPasswordWith(ctx, domain.SystemPrincipal(), p.UserID, pw, temporary); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "Password set for %s; existing Web sessions were signed out.\n", p.Username)
				if temporary {
					fmt.Fprintln(cmd.OutOrStdout(), "They must change it at their next sign-in.")
				}
				return nil
			})
		},
	}
	cmd.Flags().BoolVar(&fromStdin, "password-stdin", false, "read the password from the first line of standard input")
	cmd.Flags().BoolVar(&temporary, "temporary-password", false, "require the user to change the password at their next Web sign-in")
	return cmd
}

// errNoPassword means the user chose not to set a password (empty input).
var errNoPassword = errors.New("no password entered")

// readPassword reads a password from stdin (fromStdin) or interactively from
// the terminal, asking twice. With optional, an empty interactive answer
// returns errNoPassword.
func readPassword(cmd *cobra.Command, fromStdin bool, prompt string, optional bool) (string, error) {
	if fromStdin {
		line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read password from stdin: %w", err)
		}
		pw := strings.TrimRight(line, "\r\n")
		if pw == "" {
			return "", errors.New("--password-stdin: standard input is empty")
		}
		return pw, service.ValidatePassword(pw)
	}
	fd, ok := terminalFD(cmd)
	if !ok {
		return "", errors.New("standard input is not a terminal; use --password-stdin")
	}
	errOut := cmd.ErrOrStderr()
	for attempt := 0; attempt < 3; attempt++ {
		fmt.Fprint(errOut, prompt)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(errOut)
		if err != nil {
			return "", err
		}
		pw := string(b)
		if pw == "" && optional {
			return "", errNoPassword
		}
		if err := service.ValidatePassword(pw); err != nil {
			fmt.Fprintln(errOut, err)
			continue
		}
		fmt.Fprint(errOut, "Repeat password: ")
		again, err := term.ReadPassword(fd)
		fmt.Fprintln(errOut)
		if err != nil {
			return "", err
		}
		if string(again) != pw {
			fmt.Fprintln(errOut, "Passwords do not match.")
			continue
		}
		return pw, nil
	}
	return "", errors.New("no valid password entered")
}

// terminalFD returns stdin's descriptor if the command reads from an
// interactive terminal.
func terminalFD(cmd *cobra.Command) (int, bool) {
	f, ok := cmd.InOrStdin().(*os.File)
	if !ok {
		return 0, false
	}
	fd := int(f.Fd())
	return fd, term.IsTerminal(fd)
}
