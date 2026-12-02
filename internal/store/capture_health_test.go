package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestEvaluateCaptureHealth(t *testing.T) {
	now := time.Now().UTC()

	t.Run("healthy claude and codex parse rates emit no alerts", func(t *testing.T) {
		sessions := []store.CaptureHealthSession{
			{
				ID:         "s1",
				Harness:    "claude-code",
				LastSeenAt: now,
				EventCount: 4,
				Stats: harness.TranscriptStats{
					LinesRead:      29,
					MessagesParsed: 4,
					LinesSkipped:   25, // 4/29 = 13.8% (real Claude Code 2.1.334)
					SkippedTypes:   map[string]int{"attachment": 10, "api-request": 5},
				},
			},
			{
				ID:           "s2",
				Harness:      "codex",
				LastSeenAt:   now,
				EventCount:   0,
				ExtractedSeq: 5, // events purged by retain=none after extraction
				Stats: harness.TranscriptStats{
					LinesRead:      25,
					MessagesParsed: 5,
					LinesSkipped:   20, // 5/25 = 20.0% (real Codex 0.173.0)
					SkippedTypes:   map[string]int{"event_msg:token_count": 10},
				},
			},
		}
		h := store.EvaluateCaptureHealth(sessions, 10)
		if len(h.Alerts) != 0 {
			t.Fatalf("expected 0 alerts for healthy transcripts, got %+v", h.Alerts)
		}
		if len(h.Harnesses) != 2 {
			t.Fatalf("expected 2 harnesses, got %d", len(h.Harnesses))
		}
	})

	t.Run("broken parser triggers low_parse_rate and zero_fragments", func(t *testing.T) {
		sessions := []store.CaptureHealthSession{
			{
				ID:         "s1",
				Harness:    "claude-code",
				LastSeenAt: now,
				EventCount: 0,
				Stats: harness.TranscriptStats{
					LinesRead:      20,
					MessagesParsed: 0,
					LinesSkipped:   20,
					SkippedTypes:   map[string]int{"v3_turn": 16, "system": 4},
				},
			},
		}
		h := store.EvaluateCaptureHealth(sessions, 10)
		if len(h.Alerts) != 2 {
			t.Fatalf("expected 2 alerts (low_parse_rate + zero_fragments), got %+v", h.Alerts)
		}
		codes := map[string]bool{}
		for _, al := range h.Alerts {
			codes[al.Code] = true
			if al.Code == "low_parse_rate" && (len(al.TopSkippedTypes) == 0 || al.TopSkippedTypes[0].Type != "v3_turn") {
				t.Errorf("expected top skipped type v3_turn, got %+v", al.TopSkippedTypes)
			}
		}
		if !codes["low_parse_rate"] || !codes["zero_fragments"] {
			t.Fatalf("unexpected alert codes: %+v", h.Alerts)
		}
	})

	t.Run("low non-zero parse rate triggers low_parse_rate", func(t *testing.T) {
		sessions := []store.CaptureHealthSession{
			{
				ID:         "s1",
				Harness:    "codex",
				LastSeenAt: now,
				EventCount: 1,
				Stats: harness.TranscriptStats{
					LinesRead:      50,
					MessagesParsed: 1,
					LinesSkipped:   49, // 2% < 5%
					SkippedTypes:   map[string]int{"new_event_v2": 49},
				},
			},
		}
		h := store.EvaluateCaptureHealth(sessions, 10)
		if len(h.Alerts) != 1 || h.Alerts[0].Code != "low_parse_rate" {
			t.Fatalf("expected low_parse_rate alert only, got %+v", h.Alerts)
		}
	})
}

func TestRecentCaptureSessionsStore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, ":memory:", store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	u := &domain.User{ID: domain.NewID(), Username: "alice"}
	if err := st.CreateUser(ctx, u, "hash"); err != nil {
		t.Fatal(err)
	}
	pr := &domain.Project{ID: domain.NewID(), Name: "demo", Kind: domain.ProjectPersonal, OwnerUserID: u.ID}
	if err := st.CreateProject(ctx, pr); err != nil {
		t.Fatal(err)
	}
	ag := &domain.Agent{ID: domain.NewID(), UserID: u.ID, Name: "cc", Harness: "claude-code"}
	if err := st.CreateAgent(ctx, ag); err != nil {
		t.Fatal(err)
	}
	sess, err := st.UpsertHarnessSession(ctx, &store.HarnessSession{
		AgentID: ag.ID, Harness: "claude-code", ExternalID: "ext-1",
		Meta: map[string]any{
			"transcript_stats": map[string]any{
				"lines_read":      15,
				"messages_parsed": 0,
				"lines_skipped":   15,
				"skipped_types":   map[string]any{"unknown_v2": 15},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionProjects(ctx, sess.ID, pr.ID, pr.ID); err != nil {
		t.Fatal(err)
	}

	rows, err := st.RecentCaptureSessions(ctx, store.CaptureHealthFilter{
		ProjectIDs:      []string{pr.ID},
		PerHarnessLimit: 10,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("expected 1 session, got %d", len(rows))
	}
	if rows[0].Stats.LinesRead != 15 || rows[0].Stats.SkippedTypes["unknown_v2"] != 15 {
		t.Fatalf("unexpected stats: %+v", rows[0].Stats)
	}
	health := store.EvaluateCaptureHealth(rows, 10)
	if len(health.Alerts) != 2 {
		t.Fatalf("expected 2 alerts, got %+v", health.Alerts)
	}
}
