package service

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Statistics at the target scale (issue #21: < 200 ms per endpoint with
// 100 000 memories). Run with
//
//	go test ./internal/service -run '^$' -bench Stats -benchtime 20x
//
// QUIPU_BENCH_MEMORIES overrides the number of memories (default 100000).
// Seeding writes ~100k memories, ~250k versions and ~60k injection items.

type benchEnv struct {
	ctx   context.Context
	st    *store.Store
	stats *StatsService
	alice *domain.Principal
}

func seedStats(b *testing.B) *benchEnv {
	b.Helper()
	n := 100000
	if v := os.Getenv("QUIPU_BENCH_MEMORIES"); v != "" {
		n, _ = strconv.Atoi(v)
	}
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(b.TempDir(), "bench.db"), store.Options{})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { st.Close() })
	svc := New(st, authz.New(st), slog.New(slog.DiscardHandler))
	res, err := svc.Users.Bootstrap(ctx, "alice")
	if err != nil {
		b.Fatal(err)
	}
	alice := PrincipalFor(res.User)
	projects := []string{res.Project.ID}
	for i := 0; i < 4; i++ {
		p, err := svc.Projects.Create(ctx, alice, CreateProjectInput{Name: fmt.Sprintf("p%d", i)})
		if err != nil {
			b.Fatal(err)
		}
		projects = append(projects, p.ID)
	}
	ag, err := svc.Agents.Create(ctx, alice, CreateAgentInput{Name: "cc"})
	if err != nil {
		b.Fatal(err)
	}
	sess, err := st.UpsertHarnessSession(ctx, &store.HarnessSession{AgentID: ag.ID, Harness: "claude-code", ExternalID: "bench"})
	if err != nil {
		b.Fatal(err)
	}
	if err := st.SetSessionProjects(ctx, sess.ID, projects[0], projects[0]); err != nil {
		b.Fatal(err)
	}
	rng := rand.New(rand.NewPCG(7, 11))
	kinds := []domain.MemoryKind{domain.KindFact, domain.KindPreference, domain.KindDecision, domain.KindProcedure, domain.KindNote}
	now := time.Now().UTC()
	start := time.Now()
	var ids []string
	err = st.InTx(ctx, func(q *store.Q) error {
		for i := 0; i < n; i++ {
			created := now.Add(-time.Duration(rng.IntN(365*24)) * time.Hour)
			m := &domain.Memory{ID: domain.NewID(), ProjectID: projects[i%len(projects)],
				Content: fmt.Sprintf("memory %d about subsystem %d and component %d", i, rng.IntN(500), rng.IntN(50)),
				Kind:    kinds[rng.IntN(len(kinds))], Mode: domain.ModeAuto, Status: domain.StatusActive, Trust: domain.TrustAgent,
				CreatedBy: domain.Actor{Type: domain.ActorAgent, ID: ag.ID}, Source: domain.Source{AgentID: ag.ID},
				Version: 1, CreatedAt: created, UpdatedAt: created}
			switch r := rng.IntN(20); {
			case r == 0:
				m.Status = domain.StatusArchived
			case r == 1:
				m.Status = domain.StatusPending
			case r < 5:
				m.Mode = domain.ModeManual
			case r == 5:
				m.Mode = domain.ModePinned
			case r < 10:
				m.Trust, m.CreatedBy = domain.TrustHuman, domain.Actor{Type: domain.ActorUser, ID: alice.UserID}
			}
			if rng.IntN(3) == 0 {
				used := created.Add(time.Duration(rng.IntN(1000)) * time.Hour)
				if used.After(now) {
					used = now
				}
				m.LastUsedAt = &used
			}
			m.ContentHash = domain.ContentHash(m.Content)
			if err := q.InsertMemory(ctx, m); err != nil {
				return err
			}
			versions := 1 + rng.IntN(4)
			for v := 1; v <= versions; v++ {
				op := domain.OpCreate
				if v > 1 {
					op = domain.OpUpdate
				}
				snap := *m
				if err := q.InsertVersion(ctx, &domain.MemoryVersion{ID: domain.NewID(), MemoryID: m.ID, Version: v, Op: op,
					Snapshot: snap, Actor: m.CreatedBy, CreatedAt: created.Add(time.Duration(v) * time.Hour)}); err != nil {
					return err
				}
			}
			ids = append(ids, m.ID)
		}
		// 20 000 injections of 3 memories each over the last 90 days.
		for i := 0; i < 20000; i++ {
			at := now.Add(-time.Duration(rng.IntN(90*24*60)) * time.Minute)
			var items []map[string]any
			var mids []string
			for j := 0; j < 3; j++ {
				id := ids[rng.IntN(len(ids))]
				mids = append(mids, id)
				items = append(items, map[string]any{"id": id, "project_id": projects[0], "mode": "auto", "tokens": 20})
			}
			ev := "prompt"
			if i%4 == 0 {
				ev = "session-start"
			}
			details, _ := json.Marshal(map[string]any{"budget": 800, "tokens": 70, "items": items})
			if err := q.InsertInjection(ctx, &store.Injection{SessionID: sess.ID, AgentID: ag.ID, Event: ev, MemoryIDs: mids,
				Details: details, Tokens: 70, CreatedAt: at}); err != nil {
				return err
			}
		}
		for i := 0; i < 5000; i++ {
			at := now.Add(-time.Duration(rng.IntN(90*24*60)) * time.Minute)
			if err := q.InsertExtractionRun(ctx, &store.ExtractionRun{SessionID: sess.ID, AgentID: ag.ID, Status: "ok", LLMCalls: 1,
				Model: "gemini/gemini-4-hydrogen", InputTokens: 2700, OutputTokens: 500, DurationMS: 5000, Proposed: 2,
				Results: json.RawMessage(`[{"action":"created"},{"action":"duplicate"}]`), CreatedAt: at}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	if _, err := st.Exec(ctx, `ANALYZE`); err != nil {
		b.Fatal(err)
	}
	b.Logf("seeded %d memories in %s", n, time.Since(start).Round(time.Millisecond))
	return &benchEnv{ctx: ctx, st: st, stats: NewStatsService(st, authz.New(st), slog.New(slog.DiscardHandler), svc.Users), alice: alice}
}

func BenchmarkStats(b *testing.B) {
	e := seedStats(b)
	for _, days := range []int{30, 365} {
		for _, c := range []struct {
			name string
			fn   func() error
		}{
			{"overview", func() error { _, err := e.stats.Overview(e.ctx, e.alice, StatsQuery{Days: days}); return err }},
			{"injections", func() error { _, err := e.stats.Injections(e.ctx, e.alice, StatsQuery{Days: days}); return err }},
			{"usage", func() error { _, err := e.stats.Usage(e.ctx, e.alice, StatsQuery{Days: days}); return err }},
		} {
			b.Run(fmt.Sprintf("%s/days=%d", c.name, days), func(b *testing.B) {
				var worst time.Duration
				for i := 0; i < b.N; i++ {
					t0 := time.Now()
					if err := c.fn(); err != nil {
						b.Fatal(err)
					}
					if d := time.Since(t0); d > worst {
						worst = d
					}
				}
				b.ReportMetric(float64(worst.Microseconds())/1000, "worst-ms")
				if worst > 200*time.Millisecond {
					b.Errorf("%s took %s (> 200ms)", c.name, worst)
				}
			})
		}
	}
	b.Run("plans", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			checkPlans(b, e)
		}
	})
}

// checkPlans asserts that the hot statistics queries use their indexes.
func checkPlans(b *testing.B, e *benchEnv) {
	pid := e.alice.UserID // any value: only the plan matters
	for _, c := range []struct{ query, want string }{
		{`SELECT project_id, status, mode, kind, trust, count(*) FROM memories WHERE project_id IN (?) GROUP BY project_id, status, mode, kind, trust`, "memories_stats"},
		{`SELECT count(*) FROM memories WHERE project_id = ? AND status = 'active' AND mode = 'auto' AND max(COALESCE(last_used_at, updated_at), updated_at) < ?`, "memories_activity"},
		{`SELECT count(*) FROM injection_items WHERE project_id IN (?) AND created_at >= ?`, "PRIMARY KEY (project_id=? AND created_at>?)"},
		{`SELECT count(*) FROM injection_projects WHERE project_id IN (?) AND created_at >= ?`, "PRIMARY KEY (project_id=? AND created_at>?)"},
		{`SELECT day, op, sum(n) FROM memory_activity_days WHERE project_id IN (?) AND day >= ? GROUP BY day, op`, "PRIMARY KEY (project_id=? AND day>?)"},
		{`SELECT created_by_type, COALESCE(source_agent_id, ''), count(*) FROM memories WHERE project_id IN (?) AND created_at >= ? GROUP BY 1, 2`, "COVERING INDEX memories_created"},
	} {
		args := []any{}
		for i := 0; i < strings.Count(c.query, "?"); i++ {
			args = append(args, pid)
		}
		rows, err := e.st.Query(e.ctx, `EXPLAIN QUERY PLAN `+c.query, args...)
		if err != nil {
			b.Fatal(err)
		}
		var plan []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				b.Fatal(err)
			}
			plan = append(plan, detail)
		}
		rows.Close()
		if !strings.Contains(strings.Join(plan, "\n"), c.want) {
			b.Errorf("query does not use %s:\n%s\n%s", c.want, c.query, strings.Join(plan, "\n"))
		}
	}
}
