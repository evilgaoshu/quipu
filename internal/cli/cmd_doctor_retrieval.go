package cli

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/store"
)

// checkRetrieval reports the effective providers (config + Web UI
// settings), calls each configured provider once, and checks that the
// vector index matches the configured model and the memories table.
func checkRetrieval(ctx context.Context, cfg *config.Config, d *doctor) {
	if st, err := os.Stat(filepath.Join(cfg.Home, provider.SecretKeyFile)); err == nil && st.Mode().Perm()&0o077 != 0 {
		d.report(levelWarn, "secret key", "%s is readable by other users (mode %v); run chmod 600",
			filepath.Join(cfg.Home, provider.SecretKeyFile), st.Mode().Perm())
	}
	var st *store.Store
	if _, err := os.Stat(cfg.DBPath()); err == nil {
		st, err = store.Open(ctx, cfg.DBPath(), store.Options{SkipMigrate: true, BusyTimeout: cfg.Database.BusyTimeout.D()})
		if err == nil {
			defer st.Close()
		} else {
			st = nil
		}
	}
	reg := provider.NewRegistry(st, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := reg.Load(ctx); err != nil {
		// provider_configs missing (pending migrations): config only.
		reg = provider.NewRegistry(nil, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
		_ = reg.Load(ctx)
	}

	for _, kind := range []string{provider.KindLLM, provider.KindEmbedding} {
		eff := reg.Current(kind)
		v := eff.View()
		area := kind
		if !eff.Enabled() {
			if kind == provider.KindLLM {
				d.report(levelInfo, area, "not configured: automatic extraction disabled")
			} else {
				d.report(levelInfo, area, "not configured: keyword (FTS5) search only")
			}
			continue
		}
		desc := fmt.Sprintf("%s model=%q base_url=%q (from %s)", v.Provider, v.Model, v.BaseURL, v.Source)
		if kind == provider.KindEmbedding {
			desc = fmt.Sprintf("%s model=%q dim=%d base_url=%q (from %s)", v.Provider, v.Model, v.Dim, v.BaseURL, v.Source)
		}
		if eff.Err != "" {
			d.report(levelFail, area, "%s: %s", desc, eff.Err)
			continue
		}
		tctx, cancel := context.WithTimeout(ctx, 90*time.Second)
		res := reg.Test(tctx, kind)
		cancel()
		if res.OK {
			d.report(levelOK, area, "%s: reachable in %d ms", desc, res.LatencyMS)
		} else {
			d.report(levelFail, area, "%s: %s", desc, res.Detail)
		}
	}

	if st != nil {
		checkIndex(ctx, st, reg, d)
	}
}

func checkIndex(ctx context.Context, st *store.Store, reg *provider.Registry, d *doctor) {
	idx := index.NewSQLite(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	spaces, err := idx.Spaces(ctx)
	if err != nil {
		d.report(levelInfo, "index", "vector index tables not created yet (applied on next start)")
		return
	}
	var active, target *index.Space
	retired, retiredVectors := 0, 0
	emb := reg.Embedder()
	for i := range spaces {
		s := &spaces[i]
		switch s.Status {
		case index.SpaceActive:
			active = s
		case index.SpaceRetired:
			retired++
			retiredVectors += s.Vectors
		}
		if emb != nil && s.Model == emb.Model() {
			target = s
		}
	}
	switch {
	case emb == nil && active == nil:
		return
	case emb == nil:
		d.report(levelInfo, "index", "embedding not configured; %d vectors for %s are unused", active.Vectors, active.Model)
	case target == nil:
		d.report(levelWarn, "index", "no index for %s yet; start the server or run `quipu reindex`", emb.Model())
	case target.Status != index.SpaceActive:
		d.report(levelWarn, "index", "index for %s is still building (%d vectors); active index: %s",
			emb.Model(), target.Vectors, describeSpace(active))
	}
	if target != nil {
		var total, indexed, stale, orphans int
		if err := st.QueryRow(ctx, `SELECT
				(SELECT count(*) FROM memories WHERE status = 'active'),
				(SELECT count(*) FROM memories m JOIN memory_embeddings e ON e.memory_id = m.id AND e.space_id = ?
					WHERE m.status = 'active' AND e.content_hash = m.content_hash),
				(SELECT count(*) FROM memories m JOIN memory_embeddings e ON e.memory_id = m.id AND e.space_id = ?
					WHERE m.status = 'active' AND e.content_hash <> m.content_hash),
				(SELECT count(*) FROM memories m JOIN memory_embeddings e ON e.memory_id = m.id AND e.space_id = ?
					WHERE m.status <> 'active')`, target.ID, target.ID, target.ID).Scan(&total, &indexed, &stale, &orphans); err != nil {
			d.report(levelFail, "index", "%v", err)
			return
		}
		lvl := levelOK
		msg := fmt.Sprintf("%s: %d / %d active memories indexed", emb.Model(), indexed, total)
		if indexed < total {
			lvl = levelWarn
			msg += fmt.Sprintf(" (%d missing, %d stale; the server indexes them in the background, or run `quipu reindex`)",
				total-indexed-stale, stale)
		}
		d.report(lvl, "index", "%s", msg)
		if orphans > 0 {
			d.report(levelWarn, "index", "%d vectors belong to archived/deleted memories (search filters them; `quipu reindex` removes them)", orphans)
		}
	}
	var failed int
	if err := st.QueryRow(ctx, `SELECT count(*) FROM jobs WHERE status = 'failed' AND type IN ('index_memory', 'reindex')`).Scan(&failed); err == nil && failed > 0 {
		var last string
		_ = st.QueryRow(ctx, `SELECT last_error FROM jobs WHERE status = 'failed' AND type IN ('index_memory', 'reindex')
			ORDER BY updated_at DESC LIMIT 1`).Scan(&last)
		d.report(levelWarn, "jobs", "%d indexing job(s) failed; last error: %s", failed, last)
	}
	if retired > 0 {
		d.report(levelInfo, "index", "%d retired embedding space(s) keep %d vectors; `quipu reindex --prune` deletes them", retired, retiredVectors)
	}
}

func describeSpace(s *index.Space) string {
	if s == nil {
		return "none (keyword search)"
	}
	return s.Model.String()
}
