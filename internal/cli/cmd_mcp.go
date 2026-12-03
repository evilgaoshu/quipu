package cli

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/mcpproxy"
)

func init() { addCommand(newMCPCmd) }

func newMCPCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mcp",
		Short: "MCP helper commands (Experimental)",
		Long: `Experimental (may change in 1.x).

Helpers for connecting MCP clients to a Quipu server without placing API keys
in harness configuration files or shell environment variables.`,
	}
	cmd.AddCommand(newMCPStdioCmd(g))
	return cmd
}

type mcpStdioFlags struct {
	harness string
	server  string
	profile string
	timeout time.Duration
}

func newMCPStdioCmd(g *globalFlags) *cobra.Command {
	var f mcpStdioFlags
	cmd := &cobra.Command{
		Use:   "stdio",
		Short: "Proxy MCP over stdio to the Quipu server's /mcp endpoint (Experimental)",
		Long: `Experimental (may change in 1.x).

Run a lightweight stdio <-> Streamable HTTP proxy for MCP clients (such as
Claude Code and Codex CLI). Reads newline-delimited JSON-RPC messages from
stdin, forwards them to <server>/mcp using the server URL and API key stored
in <home>/client.toml (or the active ` + "`quipu login`" + ` profile), and writes
responses to stdout.

No API key needs to appear in harness configuration files or shell environment
variables. Environment overrides (QUIPU_URL, QUIPU_API_KEY, QUIPU_PROFILE) still
take precedence when set.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runMCPStdio(cmd, g, f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.harness, "harness", "", "harness name whose key in client.toml [keys] is preferred (e.g. claude-code, codex)")
	fl.StringVar(&f.server, "server", "", "Quipu server URL (overrides client.toml, profile and QUIPU_URL)")
	fl.StringVar(&f.profile, "profile", "", "client.toml profile to use (overrides QUIPU_PROFILE)")
	fl.DurationVar(&f.timeout, "timeout", mcpproxy.DefaultTimeout, "HTTP timeout per MCP request")
	return cmd
}

func resolveMCPStdioCreds(g *globalFlags, f mcpStdioFlags, getenv func(string) string) (mcpproxy.Credentials, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	wrappedEnv := getenv
	if prof := strings.TrimSpace(f.profile); prof != "" {
		wrappedEnv = func(k string) string {
			if k == hook.ProfileEnv {
				return prof
			}
			return getenv(k)
		}
	}
	var hn harness.Name
	if raw := strings.TrimSpace(f.harness); raw != "" {
		parsed, err := harness.Parse(raw)
		if err != nil {
			return mcpproxy.Credentials{}, err
		}
		hn = parsed
	}
	home := hook.ResolveHome(g.home, wrappedEnv)
	st, err := hook.LoadSettingsFor(home, wrappedEnv, hn)
	if err != nil {
		return mcpproxy.Credentials{}, err
	}
	if st.Key == "" {
		if cc, cerr := hook.LoadClientConfig(home); cerr == nil {
			_, prof, _ := cc.ActiveProfile(wrappedEnv)
			keys := cc.Keys
			if prof != nil {
				keys = prof.Keys
			}
			st.Key = firstHarnessKey(keys)
		}
	}
	// If client.toml and env did not specify a custom URL, fall back to
	// config.toml's server URL (e.g. a custom local listen port).
	if st.URL == hook.DefaultURL && strings.TrimSpace(wrappedEnv("QUIPU_URL")) == "" && strings.TrimSpace(wrappedEnv("QUIPU_SERVER_URL")) == "" {
		if cfg, cerr := g.loadConfig(); cerr == nil {
			if u := strings.TrimSpace(cfg.ServerURL()); u != "" {
				st.URL = strings.TrimRight(u, "/")
			}
		}
	}
	if u := strings.TrimSpace(f.server); u != "" {
		st.URL = strings.TrimRight(u, "/")
	}
	return mcpproxy.Credentials{
		ServerURL: st.URL,
		APIKey:    st.Key,
		Profile:   st.Profile,
	}, nil
}

func runMCPStdio(cmd *cobra.Command, g *globalFlags, f mcpStdioFlags) error {
	if f.timeout <= 0 {
		return fmt.Errorf("--timeout must be positive")
	}
	creds, err := resolveMCPStdioCreds(g, f, os.Getenv)
	if err != nil {
		return err
	}
	return mcpproxy.Run(cmd.Context(), mcpproxy.Options{
		Credentials: creds,
		Resolve: func() (mcpproxy.Credentials, error) {
			return resolveMCPStdioCreds(g, f, os.Getenv)
		},
		Stdin:      cmd.InOrStdin(),
		Stdout:     cmd.OutOrStdout(),
		Stderr:     cmd.ErrOrStderr(),
		HTTPClient: &http.Client{Timeout: f.timeout},
	})
}
