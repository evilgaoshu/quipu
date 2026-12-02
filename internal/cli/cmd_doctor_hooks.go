package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/install"
	"github.com/evilgaoshu/quipu/internal/store"
)

// checkHooks reports whether hooks actually reach the server (the only
// reliable sign that a harness runs them: Codex skips untrusted hooks
// silently), extraction failures, installed integrations and the hook
// client's recent errors.
func checkHooks(ctx context.Context, cfg *config.Config, d *doctor) {
	if _, err := os.Stat(cfg.DBPath()); err == nil {
		if st, err := store.Open(ctx, cfg.DBPath(), store.Options{SkipMigrate: true, BusyTimeout: cfg.Database.BusyTimeout.D()}); err == nil {
			defer st.Close()
			checkHookActivity(ctx, st, d)
		}
	}
	home := hook.ResolveHome("", os.Getenv)
	manifests, _ := filepath.Glob(filepath.Join(home, "install", "*.json"))
	for _, path := range manifests {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var m install.Manifest
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		d.report(levelInfo, "install", "%s (%s scope) installed %s, server %s", m.Harness, m.Scope, m.UpdatedAt.Format(time.DateOnly), m.ServerURL)
		if m.QuipuBin != "" {
			if _, err := os.Stat(m.QuipuBin); err != nil {
				d.report(levelWarn, "install", "%s hooks run %s, which no longer exists; run `quipu install %s` again", m.Harness, m.QuipuBin, m.Harness)
			}
		}
		if m.Harness == "codex" {
			checkCodexTrust(m, d)
		}
	}
	if n, last := recentHookErrors(filepath.Join(home, hook.LogFile), 24*time.Hour); n > 0 {
		d.report(levelWarn, "hook", "%d hook client error(s) in the last 24h (hooks failed open); last: %s", n, last)
	}
}

// recentHookErrors counts ERROR lines newer than maxAge in the hook log.
func recentHookErrors(path string, maxAge time.Duration) (int, string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, ""
	}
	cutoff := time.Now().Add(-maxAge)
	n, last := 0, ""
	for _, line := range strings.Split(string(b), "\n") {
		ts, rest, ok := strings.Cut(line, " ")
		if !ok || !strings.HasPrefix(rest, "ERROR ") {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil && t.After(cutoff) {
			n++
			last = strings.TrimPrefix(rest, "ERROR ")
		}
	}
	return n, last
}

func checkHookActivity(ctx context.Context, st *store.Store, d *doctor) {
	rows, err := st.Query(ctx, `SELECT a.name, a.harness, COUNT(s.id), MAX(s.last_seen_at)
		FROM agents a LEFT JOIN sessions s ON s.agent_id = a.id
		WHERE a.disabled_at IS NULL GROUP BY a.id ORDER BY a.name`)
	if err != nil {
		return
	}
	defer rows.Close()
	seen := false
	for rows.Next() {
		var name, h string
		var n int
		var last *string
		if rows.Scan(&name, &h, &n, &last) != nil {
			continue
		}
		seen = true
		if n == 0 || last == nil {
			d.report(levelInfo, "hooks", "agent %q (%s): no hook calls received yet", name, h)
			continue
		}
		d.report(levelOK, "hooks", "agent %q (%s): %d session(s), last hook call %s", name, h, n, *last)
	}
	if !seen {
		d.report(levelInfo, "hooks", "no agents yet (`quipu install <harness> --create-agent`)")
	}
	var failed int
	var lastErr string
	if err := st.QueryRow(ctx, `SELECT COUNT(*), COALESCE(MAX(error), '') FROM extraction_runs
		WHERE status = 'failed' AND created_at > ?`, store.FormatTime(time.Now().Add(-7*24*time.Hour))).Scan(&failed, &lastErr); err == nil && failed > 0 {
		d.report(levelWarn, "extraction", "%d failed extraction run(s) in the last 7 days; e.g. %s", failed, lastErr)
	}
	var noLLM int
	if err := st.QueryRow(ctx, `SELECT COUNT(*) FROM extraction_runs
		WHERE status = 'skipped' AND error LIKE '%no LLM%' AND created_at > ?`, store.FormatTime(time.Now().Add(-7*24*time.Hour))).Scan(&noLLM); err == nil && noLLM > 0 {
		d.report(levelWarn, "extraction", "%d extraction run(s) skipped in the last 7 days because no LLM provider is configured", noLLM)
	}
	checkCaptureHealth(ctx, st, d)
}

func checkCaptureHealth(ctx context.Context, st *store.Store, d *doctor) {
	sessions, err := st.RecentCaptureSessions(ctx, store.CaptureHealthFilter{
		PerHarnessLimit: store.CaptureHealthRecentLimit,
	})
	if err != nil || len(sessions) == 0 {
		return
	}
	health := store.EvaluateCaptureHealth(sessions, store.CaptureHealthRecentLimit)
	alerted := map[string]bool{}
	for _, al := range health.Alerts {
		alerted[al.Harness] = true
		d.report(levelWarn, "capture", "%s", al.Message)
	}
	for _, hh := range health.Harnesses {
		if alerted[hh.Harness] {
			continue
		}
		if hh.ParseRate != nil {
			d.report(levelOK, "capture", "harness %s: %d/%d recent session(s) have fragments; transcript parse rate %.1f%% (%d messages / %d lines)",
				hh.Harness, hh.SessionsWithFragments, hh.RecentSessions, *hh.ParseRate*100, hh.MessagesParsed, hh.LinesRead)
		} else {
			d.report(levelOK, "capture", "harness %s: %d/%d recent session(s) have fragments",
				hh.Harness, hh.SessionsWithFragments, hh.RecentSessions)
		}
	}
}

// checkCodexTrust verifies that the trust hashes written by the installer
// are still present in config.toml.
func checkCodexTrust(m install.Manifest, d *doctor) {
	if len(m.TrustKeys) == 0 {
		d.report(levelWarn, "codex", "hooks are not marked trusted; open codex and approve them with /hooks (untrusted hooks are skipped silently in `codex exec`)")
		return
	}
	for _, f := range m.Files {
		if filepath.Base(f) != "config.toml" {
			continue
		}
		var parsed map[string]any
		if _, err := toml.DecodeFile(f, &parsed); err != nil {
			d.report(levelWarn, "codex", "%s: %v", f, err)
			return
		}
		hooks, _ := parsed["hooks"].(map[string]any)
		states, _ := hooks["state"].(map[string]any)
		missing := 0
		for _, k := range m.TrustKeys {
			if _, ok := states[k]; !ok {
				missing++
			}
		}
		if missing > 0 {
			d.report(levelWarn, "codex", "%d Quipu hook(s) lost their trust entry in %s; run `quipu install codex` again", missing, f)
		} else {
			d.report(levelOK, "codex", "%d Quipu hooks trusted in %s", len(m.TrustKeys), f)
		}
		return
	}
	d.report(levelInfo, "codex", "trust state not found")
}
