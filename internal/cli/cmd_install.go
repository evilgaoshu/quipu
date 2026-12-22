package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/app"
	"github.com/evilgaoshu/quipu/internal/bootstrap"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/install"
	"github.com/evilgaoshu/quipu/internal/service"
)

func init() {
	addCommand(func(g *globalFlags) *cobra.Command { return newInstallCmd(g, false) })
	addCommand(func(g *globalFlags) *cobra.Command { return newInstallCmd(g, true) })
}

type installFlags struct {
	scope, server, hookMode, keyEnv, apiKey, agentName, mcpAuth string
	codexHome, projectDir, bin                                  string
	dryRun, approveWrites, noTrust, createAgent, print          bool
	grantSessions, grantSessionsSet                             bool
}

// resolveServer picks the server URL for installers: --server, then
// client.toml's server_url, then the server configuration.
func resolveServer(g *globalFlags, quipuHome, flag string) string {
	if flag != "" {
		return flag
	}
	if st, err := hook.LoadSettings(quipuHome, os.Getenv); err == nil && st.URL != hook.DefaultURL {
		return st.URL
	}
	if cfg, err := g.loadConfig(); err == nil {
		return cfg.ServerURL()
	}
	return ""
}

// runInstallMCP prints the generic MCP snippet; with --create-agent the
// snippet carries the new key.
func runInstallMCP(ctx context.Context, g *globalFlags, out io.Writer, f installFlags, pr prompter) error {
	quipuHome := hook.ResolveHome(g.home, os.Getenv)
	server := resolveServer(g, quipuHome, f.server)
	if server == "" {
		server = hook.DefaultURL
	}
	key := f.apiKey
	if f.createAgent {
		name := f.agentName
		if name == "" {
			host, _ := os.Hostname()
			if host == "" {
				host = "local"
			}
			name = "mcp@" + host
		}
		k, err := createHarnessAgent(ctx, g, harness.Name("mcp"), name, f.grantSessions, pr, out)
		if err != nil {
			return err
		}
		key = k
		fmt.Fprintln(out, "API key (shown once) is in the snippet below.")
	}
	fmt.Fprint(out, install.MCPSnippet(server, f.keyEnv, key))
	return nil
}

func newInstallCmd(g *globalFlags, uninstall bool) *cobra.Command {
	var f installFlags
	use, short := "install <harness>", "Install Quipu hooks and the MCP server into a harness (claude-code, codex, gemini-cli, antigravity, cursor, mcp)"
	long := `Write Quipu's hooks and MCP server entry into a harness's configuration.

  claude-code  ~/.claude/settings.json (hooks, tool permissions) and ~/.claude.json (MCP);
               --scope project: .claude/settings.json and .mcp.json
  codex        $CODEX_HOME/hooks.json and config.toml (MCP, hook trust hashes)
  gemini-cli   ~/.gemini/settings.json (hooks and MCP)
  antigravity  ~/.gemini/config/hooks.json (SessionStart, Stop) and mcp_config.json;
               --scope project: .agents/hooks.json and .agents/mcp_config.json
               (from the documentation, not tested against a real install)
  cursor       ~/.cursor/mcp.json (or .cursor/mcp.json with --scope project) and the
               project rule .cursor/rules/quipu.mdc; MCP only, no hooks
  mcp          --print: a generic Streamable HTTP MCP snippet (URL + Bearer key)
               for other clients (VS Code, Zed, Devin Desktop/Windsurf, ...)

Existing configuration is merged, not replaced; each changed file is backed up
next to itself (*.quipu-backup-<time>). Running it again updates Quipu's entries
in place. --dry-run prints the diff without writing anything.

--create-agent creates an agent and API key for this harness (needs the local
Quipu database, i.e. run it where the server runs) and stores the key in
<home>/client.toml. For local setups where the database exists and no key for
this harness is saved yet, "quipu install" creates the agent automatically. On
another machine, run "quipu login <server-url>" first: install then uses the
current profile's server and key.

For local claude-code and codex installs, --mcp-auth defaults to auto (which
configures ` + "`quipu mcp stdio`" + `, Experimental) and hooks run in command mode, so
neither API keys nor QUIPU_API_KEY environment variables are needed in harness
configs. Use --mcp-auth key and/or --hook-mode http for team/remote setups or
explicit environment-variable authentication, or --mcp-auth oauth for OAuth.`
	if uninstall {
		use, short = "uninstall <harness>", "Remove Quipu's hooks and MCP server from a harness"
		long = `Remove only what "quipu install" added: hooks that run "quipu hook" or post to
/v1/hooks, the pre-approved Quipu tools, and the "quipu" MCP server if Quipu created
it. Changed files are backed up first; --dry-run prints the diff.`
	}
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			f.grantSessionsSet = cmd.Flags().Changed("grant-sessions")
			var pr prompter
			if !uninstall && !f.dryRun && !f.grantSessionsSet {
				if _, isTTY := terminalFD(cmd); isTTY {
					pr = newTermPrompter(cmd)
				}
			}
			if strings.EqualFold(args[0], "mcp") {
				if uninstall {
					return errors.New("quipu install mcp only prints a snippet; remove it from your client's configuration by hand")
				}
				return runInstallMCP(cmd.Context(), g, cmd.OutOrStdout(), f, pr)
			}
			h, err := harness.Parse(args[0])
			if err != nil {
				return err
			}
			return runInstall(cmd.Context(), g, cmd.OutOrStdout(), h, f, pr, uninstall)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.scope, "scope", "user", "user (home directory) or project (current directory)")
	fl.StringVar(&f.projectDir, "project-dir", "", "project directory for --scope project (default: current directory)")
	fl.StringVar(&f.server, "server", "", "Quipu server URL (default: client.server_url, server.public_url or the listen address)")
	fl.BoolVar(&f.dryRun, "dry-run", false, "print the changes as a diff without writing")
	fl.StringVar(&f.keyEnv, "key-env", "QUIPU_API_KEY", "environment variable that holds the API key")
	fl.StringVar(&f.codexHome, "codex-home", "", "Codex home (default $CODEX_HOME or ~/.codex)")
	fl.StringVar(&f.bin, "quipu-bin", "", "path of the quipu binary used by command hooks (default: this executable)")
	if !uninstall {
		fl.StringVar(&f.hookMode, "hook-mode", "auto", "claude-code: auto (command hooks reading client.toml), command, or http (UserPromptSubmit posts directly using --key-env)")
		fl.BoolVar(&f.approveWrites, "approve-writes", false, "also pre-approve memory_add, memory_update and memory_archive")
		fl.BoolVar(&f.noTrust, "no-trust-hooks", false, "codex: do not write hook trust hashes (approve the hooks in the TUI with /hooks)")
		fl.BoolVar(&f.createAgent, "create-agent", false, "create an agent and API key for this harness and save the key to <home>/client.toml")
		fl.StringVar(&f.agentName, "agent-name", "", "name of the agent created by --create-agent (default <harness>@<hostname>)")
		fl.StringVar(&f.apiKey, "api-key", "", "save this API key to <home>/client.toml for the hook client")
		fl.BoolVar(&f.print, "print", false, "mcp: print the generic MCP configuration snippet")
		fl.StringVar(&f.mcpAuth, "mcp-auth", "auto", "how the harness authenticates to /mcp: auto (stdio proxy for local claude-code/codex, key otherwise), stdio (Experimental), key (Bearer from --key-env), or oauth")
		fl.BoolVar(&f.grantSessions, "grant-sessions", false, "grant a newly created agent the sessions permission (read summaries of your other agents' sessions in the same project; Experimental, no effect until session search is available; ignored for existing agents)")
	}
	return cmd
}

func runInstall(ctx context.Context, g *globalFlags, out io.Writer, h harness.Name, f installFlags, pr prompter, uninstall bool) error {
	cfg, cfgErr := g.loadConfig()
	quipuHome := hook.ResolveHome(g.home, os.Getenv)
	server := f.server
	if server == "" {
		if st, err := hook.LoadSettings(quipuHome, os.Getenv); err == nil && st.URL != hook.DefaultURL {
			server = st.URL
		} else if cfgErr == nil {
			server = cfg.ServerURL()
		}
	}
	if server == "" {
		server = hook.DefaultURL
	}
	bin := f.bin
	if bin == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		if r, err := filepath.EvalSymlinks(exe); err == nil {
			exe = r
		}
		bin = exe
	}
	opts := install.Options{
		Harness: h, Scope: install.Scope(f.scope), ProjectDir: f.projectDir, CodexHome: f.codexHome,
		QuipuHome: quipuHome, QuipuBin: bin, ServerURL: server, KeyEnv: f.keyEnv, HookMode: f.hookMode, MCPAuth: f.mcpAuth,
		ApproveWrites: f.approveWrites, TrustHooks: !f.noTrust,
	}
	// Antigravity cannot read the key from the environment (undocumented),
	// so its user-scope MCP entry gets the literal key when one is known.
	// Project-scope files never receive a literal key.
	literalKey := h == harness.Antigravity && !uninstall && opts.Scope == install.ScopeUser
	if literalKey {
		opts.APIKey = f.apiKey
		if opts.APIKey == "" {
			if st, err := hook.LoadSettingsFor(quipuHome, os.Getenv, h); err == nil {
				opts.APIKey = st.Key
			}
		}
	}
	autoCreateAgent := shouldAutoCreateAgent(cfg, cfgErr, quipuHome, server, h, f, uninstall)
	var plan *install.Plan
	var err error
	if uninstall {
		plan, err = install.Uninstall(opts)
	} else {
		plan, err = install.Install(opts)
	}
	if err != nil {
		return err
	}
	manifest, err := install.ManifestPath(opts)
	if err != nil {
		return err
	}
	verb := "install"
	if uninstall {
		verb = "uninstall"
	}
	if f.dryRun {
		if len(plan.Changes) == 0 {
			fmt.Fprintf(out, "quipu %s %s: nothing to change\n", verb, h)
			return nil
		}
		fmt.Fprint(out, plan.Diff())
		if f.createAgent {
			fmt.Fprintln(out, "(--create-agent: an agent and API key would be created)")
		} else if autoCreateAgent {
			fmt.Fprintf(out, "(local database found with no key for %s: an agent and API key would be created and saved to %s)\n", h, hook.ClientConfigPath(quipuHome))
		}
		return nil
	}

	var key string
	createdAgent := false
	if !uninstall {
		key = f.apiKey
		if f.createAgent {
			if cfgErr != nil {
				return cfgErr
			}
			name := defaultAgentName(h, f.agentName)
			k, err := createHarnessAgent(ctx, g, h, name, f.grantSessions, pr, out)
			if err != nil {
				return err
			}
			key = k
			createdAgent = true
		} else if autoCreateAgent {
			name := defaultAgentName(h, f.agentName)
			k, err := ensureHarnessAgent(ctx, g, h, name, f.grantSessions, pr, out)
			if err != nil {
				return err
			}
			key = k
			createdAgent = true
		}
		if literalKey && key != "" && key != opts.APIKey {
			opts.APIKey = key
			if plan, err = install.Install(opts); err != nil {
				return err
			}
		}
	}

	if len(plan.Changes) == 0 {
		fmt.Fprintf(out, "quipu %s %s: already up to date\n", verb, h)
	}
	backups, err := plan.Apply(time.Now(), manifest, out)
	for _, b := range backups {
		fmt.Fprintf(out, "backup %s\n", b)
	}
	if err != nil {
		return err
	}
	if key != "" {
		path, err := saveClientConfig(quipuHome, server, string(h), key)
		if err != nil {
			return err
		}
		if opts.NeedsKeyEnv() {
			fmt.Fprintf(out, "saved the API key for the hook client to %s\n", path)
		} else {
			fmt.Fprintf(out, "saved the API key to %s (mode 0600) — no environment variables needed\n", path)
		}
	}
	for _, n := range plan.Notes {
		fmt.Fprintln(out, "note: "+n)
	}
	if !uninstall && opts.EffectiveMCPAuth() == install.MCPAuthKey && h != harness.Antigravity {
		if st, err := hook.LoadSettingsFor(quipuHome, os.Getenv, h); err == nil && st.Profile != "" {
			fmt.Fprintf(out, "note: profile %q (%s): the hooks use its key from %s; for MCP, export %s=<that key> or reinstall with --mcp-auth stdio or --mcp-auth oauth.\n",
				st.Profile, st.URL, hook.ClientConfigPath(quipuHome), f.keyEnv)
		}
	}
	if key != "" && createdAgent && opts.NeedsKeyEnv() {
		fmt.Fprintf(out, "\nAPI key (shown once): %s\nexport %s=%s\n", key, f.keyEnv, key)
	}
	if !uninstall {
		tipDir := f.projectDir
		if tipDir == "" {
			tipDir, _ = os.Getwd()
		}
		if found := bootstrap.HasConventionFiles(tipDir); len(found) > 0 {
			fmt.Fprintf(out, "tip: found project conventions (%s); run `quipu bootstrap --dry-run` or `quipu bootstrap` to seed initial memories.\n",
				strings.Join(found, ", "))
		}
	}
	return nil
}

func defaultAgentName(h harness.Name, explicit string) string {
	if explicit != "" {
		return explicit
	}
	host, _ := os.Hostname()
	if host == "" {
		host = "local"
	}
	return string(h) + "@" + host
}

// shouldAutoCreateAgent reports whether `quipu install <harness>` should
// automatically create a local agent and save its key to client.toml so a
// fresh local setup works in two commands (`quipu init` -> `quipu install`).
func shouldAutoCreateAgent(cfg *config.Config, cfgErr error, quipuHome, server string, h harness.Name, f installFlags, uninstall bool) bool {
	if uninstall || f.createAgent || f.apiKey != "" || cfgErr != nil || cfg == nil {
		return false
	}
	if server == "" {
		server = hook.DefaultURL
	}
	if !install.IsLocalURL(server) {
		return false
	}
	if _, err := os.Stat(cfg.DBPath()); err != nil {
		return false
	}
	if strings.TrimSpace(os.Getenv(f.keyEnv)) != "" {
		return false
	}
	cc, err := hook.LoadClientConfig(quipuHome)
	if err != nil {
		return false
	}
	if _, prof, err := cc.ActiveProfile(os.Getenv); err != nil || prof != nil {
		return false
	}
	if cc.Keys[string(h)] != "" {
		return false
	}
	return true
}

// ensureHarnessAgent creates the default local agent for h if it does not yet
// exist, or issues a new key for the existing agent of the same name when
// client.toml has no key for h yet.
func ensureHarnessAgent(ctx context.Context, g *globalFlags, h harness.Name, name string, grantSessions bool, pr prompter, out io.Writer) (string, error) {
	a, err := g.openApp(ctx, io.Discard)
	if err != nil {
		return "", err
	}
	defer a.Close()
	k, err := createAgentWithKey(ctx, a, h, name, grantSessions, pr, out)
	if err == nil {
		return k, nil
	}
	if !errors.Is(err, domain.ErrConflict) && !strings.Contains(err.Error(), "already exists") {
		return "", err
	}
	p, perr := defaultUser(ctx, a, "")
	if perr != nil {
		return "", err
	}
	agents, lerr := a.Agents.List(ctx, p)
	if lerr != nil {
		return "", err
	}
	for _, ag := range agents {
		if ag.Name == name && ag.DisabledAt == nil {
			_, key, kerr := a.Agents.CreateKey(ctx, p, ag.ID, service.CreateKeyInput{Name: "install"})
			if kerr != nil {
				return "", kerr
			}
			fmt.Fprintf(out, "created API key for existing agent %q (%s)\n", ag.Name, ag.ID)
			return key, nil
		}
	}
	return "", err
}

// createHarnessAgent creates an agent for the harness with the default
// grants on the user's personal projects and returns a new key. It needs
// the local database (the user identity is the local admin).
func createHarnessAgent(ctx context.Context, g *globalFlags, h harness.Name, name string, grantSessions bool, pr prompter, out io.Writer) (string, error) {
	a, err := g.openApp(ctx, io.Discard)
	if err != nil {
		return "", fmt.Errorf("--create-agent needs the local Quipu database (run it where `quipu serve` runs, or create the agent in the Web UI and pass --api-key): %w", err)
	}
	defer a.Close()
	return createAgentWithKey(ctx, a, h, name, grantSessions, pr, out)
}

func askGrantSessions(pr prompter, agentName string) (bool, error) {
	pr.Say("")
	pr.Say("Optional permission (Experimental; no effect until session search is available):")
	pr.Say("  sessions lets %s read summaries of your other agents' sessions in the same project.", agentName)
	pr.Say("  Raw session transcripts stay private to each agent, and other users' sessions are never shared.")
	for {
		ans, err := pr.Ask("Grant sessions permission to this new agent? (y/n)", "n")
		if errors.Is(err, io.EOF) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		switch strings.ToLower(strings.TrimSpace(ans)) {
		case "y", "yes":
			return true, nil
		case "n", "no":
			return false, nil
		default:
			pr.Say("Please answer y or n.")
		}
	}
}

func createAgentWithKey(ctx context.Context, a *app.App, h harness.Name, name string, grantSessions bool, pr prompter, out io.Writer) (string, error) {
	p, err := defaultUser(ctx, a, "")
	if err != nil {
		return "", err
	}
	// Check existence before prompting so we never ask about or touch an
	// existing agent's permissions.
	agents, err := a.Agents.List(ctx, p)
	if err != nil {
		return "", err
	}
	for _, ag := range agents {
		if ag.Name == name {
			return "", fmt.Errorf("an agent named %q already exists; pass --agent-name or --api-key: %w", name, domain.ErrConflict)
		}
	}
	if !grantSessions && pr != nil {
		grantSessions, err = askGrantSessions(pr, name)
		if err != nil {
			return "", err
		}
	}
	perm, err := domain.ParsePermList(defaultAgentPerms)
	if err != nil {
		return "", err
	}
	if grantSessions {
		perm |= domain.PermSessions
	}
	ag, err := a.Agents.Create(ctx, p, service.CreateAgentInput{Name: name, Harness: string(h), Description: "created by quipu install " + string(h)})
	if errors.Is(err, domain.ErrConflict) {
		return "", fmt.Errorf("an agent named %q already exists; pass --agent-name or --api-key", name)
	}
	if err != nil {
		return "", err
	}
	list, err := a.Projects.List(ctx, p)
	if err != nil {
		return "", err
	}
	for _, pa := range list {
		if pa.Project.Kind == domain.ProjectPersonal && !pa.Project.Archived() {
			if _, err := a.Grants.Put(ctx, p, ag.ID, pa.Project.ID, perm); err != nil {
				return "", err
			}
			fmt.Fprintf(out, "granted %s on project %s to agent %s\n", strings.Join(perm.Strings(), ","), pa.Project.Name, ag.Name)
		}
	}
	_, key, err := a.Agents.CreateKey(ctx, p, ag.ID, service.CreateKeyInput{Name: "install"})
	if err != nil {
		return "", err
	}
	fmt.Fprintf(out, "created agent %q (%s)\n", ag.Name, ag.ID)
	return key, nil
}

// saveClientConfig merges server_url and the harness's key ([keys]) into
// <home>/client.toml (mode 0600); api_key is set when there is none yet.
// With an active profile (quipu login) the key goes into that profile.
func saveClientConfig(home, server, h, key string) (string, error) {
	cc, err := hook.LoadClientConfig(home)
	if err != nil {
		return "", err
	}
	if err := cc.SetHarnessKey(os.Getenv, server, h, key); err != nil {
		return "", err
	}
	if err := config.EnsureHome(home); err != nil {
		return "", err
	}
	return hook.SaveClientConfig(home, cc)
}
