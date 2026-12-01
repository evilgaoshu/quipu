package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/config"
)

func init() { addCommand(newHealthcheckCmd) }

// newHealthcheckCmd probes GET /healthz of a running server. It exists for
// container health checks: distroless images have no curl or shell.
func newHealthcheckCmd(g *globalFlags) *cobra.Command {
	var (
		url       string
		usePublic bool
		timeout   time.Duration
	)
	cmd := &cobra.Command{
		Use:   "healthcheck",
		Short: "Exit 0 if the server answers GET /healthz with 200 (for container health checks)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			target, err := resolveHealthcheckURL(g, url, usePublic)
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), timeout)
			defer cancel()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(target, "/")+"/healthz", nil)
			if err != nil {
				return err
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return &exitError{code: 1, msg: "unhealthy: " + err.Error()}
			}
			resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return &exitError{code: 1, msg: fmt.Sprintf("unhealthy: HTTP %d", resp.StatusCode)}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "ok")
			return nil
		},
	}
	cmd.Flags().StringVar(&url, "url", "", "server base URL (default: local server.listen / QUIPU_LISTEN, e.g. http://127.0.0.1:7737)")
	cmd.Flags().BoolVar(&usePublic, "public", false, "probe server.public_url / QUIPU_PUBLIC_URL instead of the local listen address")
	cmd.Flags().DurationVar(&timeout, "timeout", 3*time.Second, "request timeout")
	return cmd
}

func resolveHealthcheckURL(g *globalFlags, explicitURL string, usePublic bool) (string, error) {
	explicitURL = strings.TrimSpace(explicitURL)
	if explicitURL != "" && usePublic {
		return "", errors.New("cannot use --url and --public together")
	}
	if explicitURL != "" {
		return strings.TrimRight(explicitURL, "/"), nil
	}
	cfg, err := g.loadConfig()
	if err != nil {
		return "", err
	}
	return healthcheckTargetURL(cfg, usePublic)
}

func healthcheckTargetURL(cfg *config.Config, usePublic bool) (string, error) {
	if usePublic {
		pub := strings.TrimSpace(cfg.Server.PublicURL)
		if pub == "" {
			return "", errors.New("server.public_url (QUIPU_PUBLIC_URL) is not set")
		}
		return strings.TrimRight(pub, "/"), nil
	}
	return cfg.LocalURL(), nil
}
