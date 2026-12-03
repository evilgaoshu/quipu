package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/install"
	"github.com/evilgaoshu/quipu/internal/store"
)

func init() { addCommand(newDoctorCmd) }

type checkLevel int

const (
	levelOK checkLevel = iota
	levelInfo
	levelWarn
	levelFail
)

func (l checkLevel) String() string {
	return [...]string{"ok  ", "info", "warn", "FAIL"}[l]
}

type doctor struct {
	out   io.Writer
	fails int
	warns int
}

func (d *doctor) report(l checkLevel, area, format string, args ...any) {
	switch l {
	case levelFail:
		d.fails++
	case levelWarn:
		d.warns++
	}
	fmt.Fprintf(d.out, "[%s] %-10s %s\n", l, area, fmt.Sprintf(format, args...))
}

func newDoctorCmd(g *globalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check configuration, database, providers and server connectivity",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			d := &doctor{out: cmd.OutOrStdout()}
			fmt.Fprintln(d.out, buildinfo.Get().String())
			runDoctor(cmd.Context(), g, d)
			fmt.Fprintf(d.out, "\n%d failure(s), %d warning(s)\n", d.fails, d.warns)
			if d.fails > 0 {
				return &exitError{code: 1}
			}
			return nil
		},
	}
}

func runDoctor(ctx context.Context, g *globalFlags, d *doctor) {
	cfg, err := g.loadConfig()
	if err != nil {
		d.report(levelFail, "config", "%v", err)
		return
	}
	if cfg.File != "" {
		d.report(levelOK, "config", "loaded %s", cfg.File)
		if st, err := os.Stat(cfg.File); err == nil && st.Mode().Perm()&0o077 != 0 {
			d.report(levelWarn, "config", "%s is readable by other users (mode %v); run chmod 600", cfg.File, st.Mode().Perm())
		}
	} else {
		d.report(levelInfo, "config", "no config file at %s; using defaults", cfg.ConfigPath())
	}
	for _, w := range cfg.Warnings {
		d.report(levelWarn, "config", "%s", w)
	}

	if st, err := os.Stat(cfg.Home); err != nil {
		d.report(levelFail, "home", "%s: %v (run `quipu init`)", cfg.Home, err)
	} else if st.Mode().Perm()&0o077 != 0 {
		d.report(levelWarn, "home", "%s is accessible by other users (mode %v); run chmod 700", cfg.Home, st.Mode().Perm())
	} else {
		d.report(levelOK, "home", "%s", cfg.Home)
	}

	checkDatabase(ctx, cfg, d)
	checkBackup(ctx, cfg, d)
	checkRetrieval(ctx, cfg, d)
	checkHooks(ctx, cfg, d)
	checkService(cfg, d)
	checkServer(ctx, cfg, d)
}

func checkService(cfg *config.Config, d *doctor) {
	if !install.IsLocalURL(cfg.ServerURL()) {
		return
	}
	st := inspectUserService(serviceFlags{})
	if !st.Supported {
		return
	}
	switch {
	case st.Installed && st.Active:
		d.report(levelOK, "service", "running (%s: %s)", st.Kind, st.Path)
	case st.Installed:
		d.report(levelWarn, "service", "installed (%s) but not running; start it with `quipu service install`", st.Path)
	default:
		d.report(levelInfo, "service", "not installed (run `quipu service install` to keep Quipu running in the background)")
	}
}

func checkDatabase(ctx context.Context, cfg *config.Config, d *doctor) {
	path := cfg.DBPath()
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		d.report(levelFail, "database", "%s does not exist (run `quipu init`)", path)
		return
	}
	st, err := store.Open(ctx, path, store.Options{SkipMigrate: true, BusyTimeout: cfg.Database.BusyTimeout.D()})
	if err != nil {
		d.report(levelFail, "database", "%v", err)
		return
	}
	defer st.Close()
	db := st.DB()

	var version, journal string
	_ = db.QueryRowContext(ctx, `SELECT sqlite_version()`).Scan(&version)
	_ = db.QueryRowContext(ctx, `PRAGMA journal_mode`).Scan(&journal)
	d.report(levelOK, "database", "%s (SQLite %s, journal_mode=%s)", path, version, journal)
	if !strings.EqualFold(journal, "wal") {
		d.report(levelWarn, "database", "journal_mode is %s, expected wal", journal)
	}
	if _, err := db.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS temp.doctor_fts USING fts5(x, tokenize='unicode61 remove_diacritics 2')`); err != nil {
		d.report(levelFail, "database", "FTS5 (unicode61) unavailable: %v", err)
	} else {
		_, _ = db.ExecContext(ctx, `DROP TABLE temp.doctor_fts`)
	}

	states, unknown, err := st.MigrationStatus(ctx)
	if err != nil {
		d.report(levelFail, "migrations", "%v", err)
		return
	}
	var pending []string
	for _, s := range states {
		if !s.Applied {
			pending = append(pending, s.File)
		}
	}
	switch {
	case len(pending) > 0:
		d.report(levelWarn, "migrations", "%d pending (applied on next start): %s", len(pending), strings.Join(pending, ", "))
	default:
		d.report(levelOK, "migrations", "%d applied", len(states))
	}
	if len(unknown) > 0 {
		d.report(levelWarn, "migrations", "database has migrations this binary does not know (newer version?): %s", strings.Join(unknown, ", "))
	}
	if len(pending) == len(states) {
		return
	}
	counts := map[string]int{}
	for _, t := range []string{"users", "projects", "agents", "memories"} {
		var n int
		if err := db.QueryRowContext(ctx, `SELECT count(*) FROM `+t).Scan(&n); err == nil {
			counts[t] = n
		}
	}
	d.report(levelInfo, "data", "%d user(s), %d project(s), %d agent(s), %d memories",
		counts["users"], counts["projects"], counts["agents"], counts["memories"])
	if counts["users"] == 0 {
		d.report(levelWarn, "data", "no users; run `quipu init`")
	}
}

func checkServer(ctx context.Context, cfg *config.Config, d *doctor) {
	base := cfg.ServerURL()
	clientSt, _ := hook.LoadSettings(cfg.Home, os.Getenv)
	manifests := loadInstallManifests(cfg.Home)
	hasClients := len(manifests) > 0 || clientSt.Key != "" || inspectUserService(serviceFlags{}).Installed

	client := &http.Client{Timeout: 2 * time.Second}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	resp, err := client.Do(req)
	if err != nil {
		if hasClients {
			d.report(levelWarn, "server", "not reachable at %s — hooks cannot reach the server and will fail open (start it with `quipu service install` or `quipu serve`)", base)
		} else {
			d.report(levelInfo, "server", "not reachable at %s (start it with `quipu service install` or `quipu serve`)", base)
		}
		return
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		d.report(levelWarn, "server", "%s/healthz returned %s (hooks cannot reach a healthy server)", base, resp.Status)
		return
	}
	d.report(levelOK, "server", "running at %s", base)

	// Verify the server URL that hooks actually target when it differs from config.toml.
	hookTarget := base
	if clientSt.URL != "" && strings.TrimRight(clientSt.URL, "/") != strings.TrimRight(base, "/") {
		hookTarget = strings.TrimRight(clientSt.URL, "/")
		hreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, hookTarget+"/healthz", nil)
		hresp, herr := client.Do(hreq)
		if herr != nil {
			d.report(levelWarn, "hook", "hooks target %s which is not reachable (hooks will fail open): %v", hookTarget, herr)
			return
		}
		hresp.Body.Close()
		if hresp.StatusCode != http.StatusOK {
			d.report(levelWarn, "hook", "hooks target %s/healthz returned %s", hookTarget, hresp.Status)
			return
		}
	}

	key := cfg.Client.APIKey
	keySource := ""
	if key == "" && clientSt.Key != "" {
		key = clientSt.Key
		keySource = hook.ClientConfigPath(cfg.Home)
	}
	if key == "" {
		d.report(levelInfo, "api key", "QUIPU_API_KEY not set and no key in client.toml; skipping authentication check")
		return
	}
	req, _ = http.NewRequestWithContext(ctx, http.MethodGet, hookTarget+"/v1/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+key)
	resp, err = client.Do(req)
	if err != nil {
		d.report(levelFail, "api key", "%v", err)
		return
	}
	defer resp.Body.Close()
	var body struct {
		Principal struct {
			AgentName string `json:"agent_name"`
			Username  string `json:"username"`
		} `json:"principal"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&body)
	if resp.StatusCode != http.StatusOK {
		msg := resp.Status
		if body.Error != nil {
			msg = body.Error.Message
		}
		if keySource != "" {
			d.report(levelFail, "api key", "rejected (from %s): %s", keySource, msg)
		} else {
			d.report(levelFail, "api key", "rejected: %s", msg)
		}
		return
	}
	if keySource != "" {
		if manifestsNeedKeyEnv(manifests) {
			d.report(levelOK, "api key", "valid for agent %q (user %s) via %s (export QUIPU_API_KEY for MCP / HTTP hooks)", body.Principal.AgentName, body.Principal.Username, keySource)
		} else {
			d.report(levelOK, "api key", "valid for agent %q (user %s) via %s (hooks and stdio MCP can reach %s)", body.Principal.AgentName, body.Principal.Username, keySource, hookTarget)
		}
	} else {
		d.report(levelOK, "api key", "valid for agent %q (user %s)", body.Principal.AgentName, body.Principal.Username)
	}
}
