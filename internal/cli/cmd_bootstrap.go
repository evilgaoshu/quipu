package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/bootstrap"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/hook"
)

func init() { addCommand(newBootstrapCmd) }

type bootstrapFlags struct {
	dir             string
	project         string
	mode            string
	dryRun          bool
	asJSON          bool
	fromSessions    bool
	sessions        int
	claudeDir       string
	claudeMemoryDir string
	codexHome       string
	noClaudeMemory  bool
	userRef         string
	server          string
	profile         string
	apiKey          string
}

func newBootstrapCmd(g *globalFlags) *cobra.Command {
	var f bootstrapFlags
	cmd := &cobra.Command{
		Use:   "bootstrap",
		Short: "Seed initial memories from project conventions and local agent files",
		Long: `Discover existing project convention files in the current repository/directory
and import them as clean, atomic memories so new Quipu setups never start empty.

Files discovered automatically (deduplicated):
  - CLAUDE.md, AGENTS.md, .cursorrules, .claude/CLAUDE.md
  - Claude Code native project memory (~/.claude/projects/<encoded-cwd>/memory/*.md)

Any Quipu-managed sync blocks (<!-- quipu:begin ... --> ... <!-- quipu:end -->)
are stripped before parsing so ` + "`quipu sync rules`" + ` and ` + "`quipu bootstrap`" + `
never create a feedback loop. Every candidate passes through Quipu's secret
redactor (internal/secrets) before preview or storage and is deduplicated
against existing memories in the target project.

Use --from-sessions (or --sessions N) to also inspect recent local Claude Code
and Codex transcripts for the current repository and submit redacted session
captures for extraction.

Works with either the local Quipu database (~/.quipu/quipu.db) or a configured
remote server/profile (~/.quipu/client.toml, QUIPU_API_KEY, or --server).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runBootstrap(cmd.Context(), g, cmd.OutOrStdout(), f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.dir, "dir", "", "repository or project directory (default: current directory)")
	fl.StringVar(&f.project, "project", "", "target project ID or name (default: resolve by repo/dir binding or default project)")
	fl.StringVar(&f.mode, "mode", string(domain.ModeAuto), "injection mode for imported memories: auto, pinned, or manual")
	fl.BoolVar(&f.dryRun, "dry-run", false, "preview discovered files and candidate memories without writing")
	fl.BoolVar(&f.asJSON, "json", false, "output the bootstrap report as JSON")
	fl.BoolVar(&f.fromSessions, "from-sessions", false, "also discover and queue recent local Claude Code / Codex transcripts for extraction")
	fl.IntVar(&f.sessions, "sessions", 0, "maximum recent local transcripts to queue (implies --from-sessions when > 0; default 5 with --from-sessions)")
	fl.StringVar(&f.claudeDir, "claude-dir", "", "Claude Code directory (default $QUIPU_CLAUDE_DIR or ~/.claude)")
	fl.StringVar(&f.claudeMemoryDir, "claude-memory-dir", "", "override Claude Code project memory directory directly (default $QUIPU_CLAUDE_MEMORY_DIR)")
	fl.StringVar(&f.codexHome, "codex-home", "", "Codex home directory (default $CODEX_HOME or ~/.codex)")
	fl.BoolVar(&f.noClaudeMemory, "no-claude-memory", false, "skip discovering Claude Code native project memory files")
	fl.StringVar(&f.userRef, "user", "", "act as this local user when using the local database (default: admin user)")
	fl.StringVar(&f.server, "server", "", "Quipu server URL (overrides profile and QUIPU_URL)")
	fl.StringVar(&f.profile, "profile", "", "client.toml profile to use (overrides QUIPU_PROFILE)")
	fl.StringVar(&f.apiKey, "api-key", "", "agent API key (prefer `quipu login` or QUIPU_API_KEY)")
	return cmd
}

func runBootstrap(ctx context.Context, g *globalFlags, out io.Writer, f bootstrapFlags) error {
	if f.sessions < 0 {
		return errors.New("--sessions must be >= 0")
	}
	mode := domain.MemoryMode(strings.ToLower(strings.TrimSpace(f.mode)))
	if mode == "" {
		mode = domain.ModeAuto
	}
	if !mode.Valid() {
		return fmt.Errorf("invalid --mode %q: want auto, pinned, or manual", f.mode)
	}
	maxSessions := f.sessions
	if f.fromSessions && maxSessions == 0 {
		maxSessions = bootstrap.DefaultMaxSessions
	}

	backend, cleanup, err := openBootstrapBackend(ctx, g, f, os.Getenv)
	if err != nil {
		return err
	}
	if cleanup != nil {
		defer cleanup()
	}

	rep, err := bootstrap.Run(ctx, backend, bootstrap.Options{
		Dir:             f.dir,
		ProjectRef:      f.project,
		Mode:            mode,
		DryRun:          f.dryRun,
		MaxSessions:     maxSessions,
		ClaudeDir:       f.claudeDir,
		ClaudeMemoryDir: f.claudeMemoryDir,
		CodexHome:       f.codexHome,
		SkipClaudeMem:   f.noClaudeMemory,
		Getenv:          os.Getenv,
	})
	if err != nil {
		return err
	}
	if f.asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			return err
		}
		if rep.Errors > 0 {
			return &exitError{code: 1}
		}
		return nil
	}
	printBootstrapReport(out, rep)
	if rep.Errors > 0 {
		return &exitError{code: 1}
	}
	return nil
}

func openBootstrapBackend(ctx context.Context, g *globalFlags, f bootstrapFlags, getenv func(string) string) (bootstrap.Backend, func(), error) {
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
	hasExplicitRemote := strings.TrimSpace(f.server) != "" || strings.TrimSpace(f.profile) != "" || strings.TrimSpace(f.apiKey) != ""
	hasEnvRemote := strings.TrimSpace(wrappedEnv("QUIPU_API_KEY")) != "" ||
		strings.TrimSpace(wrappedEnv("QUIPU_URL")) != "" ||
		strings.TrimSpace(wrappedEnv("QUIPU_SERVER_URL")) != "" ||
		strings.TrimSpace(wrappedEnv(hook.ProfileEnv)) != ""

	home := hook.ResolveHome(g.home, wrappedEnv)
	var activeProfile bool
	if cc, err := hook.LoadClientConfig(home); err == nil {
		if _, prof, perr := cc.ActiveProfile(wrappedEnv); perr == nil && prof != nil {
			activeProfile = true
		}
	}

	cfg, cfgErr := g.loadConfig()
	localDBExists := false
	dbPath := ""
	if cfgErr == nil && cfg != nil {
		dbPath = cfg.DBPath()
		if _, err := os.Stat(dbPath); err == nil {
			localDBExists = true
		}
	}

	openLocal := func() (bootstrap.Backend, func(), error) {
		a, err := g.openApp(ctx, io.Discard)
		if err != nil {
			return nil, nil, err
		}
		p, err := defaultUser(ctx, a, f.userRef)
		if err != nil {
			_ = a.Close()
			return nil, nil, err
		}
		return &bootstrap.LocalBackend{App: a, Principal: p}, func() { _ = a.Close() }, nil
	}

	// Prefer local DB when present and no remote server/profile/key was requested.
	if localDBExists && !hasExplicitRemote && !hasEnvRemote && !activeProfile {
		return openLocal()
	}

	// Otherwise try remote REST backend via client.toml / env / flags.
	remote, rerr := buildBootstrapRemote(home, f, wrappedEnv)
	if rerr == nil {
		return remote, nil, nil
	}
	if !hasExplicitRemote && localDBExists {
		return openLocal()
	}
	if f.dryRun && !hasExplicitRemote && strings.TrimSpace(f.project) == "" {
		return nil, nil, nil
	}
	if hasExplicitRemote {
		return nil, nil, rerr
	}
	if dbPath != "" {
		return nil, nil, fmt.Errorf("no local database at %s and no API key configured: run `quipu init` or `quipu login <server-url>`", dbPath)
	}
	return nil, nil, rerr
}

func buildBootstrapRemote(home string, f bootstrapFlags, getenv func(string) string) (*bootstrap.RemoteBackend, error) {
	st, err := hook.LoadSettings(home, getenv)
	if err != nil {
		return nil, err
	}
	if st.Key == "" {
		if cc, cerr := hook.LoadClientConfig(home); cerr == nil {
			_, prof, _ := cc.ActiveProfile(getenv)
			keys := cc.Keys
			if prof != nil {
				keys = prof.Keys
			}
			st.Key = firstHarnessKey(keys)
		}
	}
	if u := strings.TrimSpace(f.server); u != "" {
		st.URL = strings.TrimRight(u, "/")
	}
	if k := strings.TrimSpace(f.apiKey); k != "" {
		st.Key = k
	}
	if st.Key == "" {
		return nil, errors.New("no API key configured: run `quipu login <server-url>` or set QUIPU_API_KEY")
	}
	return &bootstrap.RemoteBackend{
		BaseURL: st.URL,
		APIKey:  st.Key,
		Profile: st.Profile,
	}, nil
}

func printBootstrapReport(w io.Writer, rep *bootstrap.Report) {
	if rep.ProjectName != "" {
		fmt.Fprintf(w, "Project: %s (%s, %s; %s)\n", rep.ProjectName, rep.ProjectID, rep.ProjectKind, rep.ProjectReason)
	}
	if rep.Repo != "" {
		if rep.Branch != "" {
			fmt.Fprintf(w, "Repo:    %s (branch: %s)\n", rep.Repo, rep.Branch)
		} else {
			fmt.Fprintf(w, "Repo:    %s\n", rep.Repo)
		}
	} else {
		fmt.Fprintf(w, "Dir:     %s\n", rep.BaseDir)
	}

	if len(rep.Files) == 0 && len(rep.Sessions) == 0 {
		fmt.Fprintf(w, "No convention files found in %s (checked CLAUDE.md, AGENTS.md, .cursorrules, .claude/CLAUDE.md, and Claude Code project memory).\n", rep.BaseDir)
		for _, n := range rep.Notes {
			fmt.Fprintf(w, "note: %s\n", n)
		}
		return
	}

	if len(rep.Files) > 0 {
		fmt.Fprintf(w, "Discovered %d convention file(s):\n", len(rep.Files))
		for _, f := range rep.Files {
			extra := ""
			if f.ManagedBlocksStripped > 0 {
				extra = fmt.Sprintf(", %d quipu managed block(s) stripped", f.ManagedBlocksStripped)
			}
			fmt.Fprintf(w, "  %s (%d candidate(s)%s)\n", f.Path, f.Candidates, extra)
		}
	}

	if rep.DryRun {
		redSuffix := ""
		if rep.Redacted > 0 {
			redSuffix = fmt.Sprintf(", %d redacted", rep.Redacted)
		}
		fmt.Fprintf(w, "\nDry run (nothing written) — %d candidate(s): %d would create, %d duplicate(s)%s\n",
			rep.Total, rep.WouldCreate, rep.Duplicates, redSuffix)
		if len(rep.Items) > 0 {
			fmt.Fprintln(w)
			tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
			fmt.Fprintln(tw, "  STATUS\tKIND\tMODE\tSOURCE\tCONTENT")
			for _, it := range rep.Items {
				src := fmt.Sprintf("%s:%d", it.File, it.Line)
				if len(it.Redactions) > 0 {
					src += " [redacted]"
				}
				fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\t%s\n",
					it.Status, it.Kind, it.Mode, src, singleLinePreview(it.Content, 80))
			}
			_ = tw.Flush()
		}
	} else {
		parts := []string{
			fmt.Sprintf("%d created", rep.Created),
		}
		if rep.QueuedReview > 0 {
			parts = append(parts, fmt.Sprintf("%d queued for review", rep.QueuedReview))
		}
		parts = append(parts,
			fmt.Sprintf("%d duplicate(s)", rep.Duplicates),
			fmt.Sprintf("%d error(s)", rep.Errors),
		)
		if rep.Redacted > 0 {
			parts = append(parts, fmt.Sprintf("%d redacted", rep.Redacted))
		}
		fmt.Fprintf(w, "\nBootstrapped %d candidate(s): %s\n", rep.Total, strings.Join(parts, ", "))
		for _, it := range rep.Items {
			if it.Status == bootstrap.ItemError || it.Status == bootstrap.ItemQueuedReview || len(it.Redactions) > 0 {
				fmt.Fprintf(w, "  %-13s %s:%d %s\n", it.Status, it.File, it.Line, it.Reason)
			}
		}
	}

	if len(rep.Sessions) > 0 {
		fmt.Fprintf(w, "\nSessions (%d):\n", len(rep.Sessions))
		for _, s := range rep.Sessions {
			extra := s.Detail
			if len(s.Redactions) > 0 {
				if extra != "" {
					extra += "; "
				}
				extra += "redacted: " + strings.Join(s.Redactions, ",")
			}
			fmt.Fprintf(w, "  %-14s %-11s %s (%d msg(s)) %s\n", s.Status, s.Harness, s.ExternalID, s.Messages, extra)
		}
	}

	for _, n := range rep.Notes {
		fmt.Fprintf(w, "\nnote: %s\n", n)
	}
}

func singleLinePreview(s string, maxRunes int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(r[:maxRunes])
	}
	return string(r[:maxRunes-3]) + "..."
}
