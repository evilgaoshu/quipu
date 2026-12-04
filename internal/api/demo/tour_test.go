package demo_test

import (
	"net/http"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/api/demo"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestDemoTourMetadata(t *testing.T) {
	t.Run("omitted when disabled or demo dataset is empty", func(t *testing.T) {
		env := apitest.New(t)
		env.User("demo")
		env.App.Config.Demo.Username = "demo"
		env.App.Config.Demo.Password = apitest.Password

		// Disabled: tour omitted.
		var disabled demo.StatusResponse
		env.Anon().Do("GET", "/v1/demo", nil).Want(http.StatusOK).JSON(&disabled)
		if disabled.Enabled || disabled.Tour != nil {
			t.Fatalf("disabled response should omit tour: %+v", disabled)
		}

		// Enabled, but demo user has no memories/reviews/sessions yet (even if alice has one).
		_, err := env.App.Memories.Create(env.Ctx, env.Alice, service.CreateMemoryInput{
			ProjectID: env.Project.ID,
			Content:   "Alice private admin memory that must never leak into demo tour.",
			Kind:      domain.KindFact,
		})
		env.Must(err)

		env.App.Config.Demo.Enabled = true
		r := env.Anon().Do("GET", "/v1/demo", nil).Want(http.StatusOK)
		var empty demo.StatusResponse
		r.JSON(&empty)
		if !empty.Enabled {
			t.Fatal("expected enabled=true")
		}
		if empty.Tour != nil {
			t.Fatalf("expected nil tour when demo user has no resources, got %+v", empty.Tour)
		}
	})

	t.Run("returns real seeded demo resource IDs without leaking other users", func(t *testing.T) {
		env := apitest.New(t)
		demoUser, demoProj := env.User("demo")

		// Seed private admin data to ensure it is never returned.
		_, err := env.App.Memories.Create(env.Ctx, env.Alice, service.CreateMemoryInput{
			ProjectID: env.Project.ID,
			Content:   "Admin-only secret note.",
			Kind:      domain.KindNote,
		})
		env.Must(err)

		// 1. Seed a plain v1 memory and a multi-version memory with provenance.
		plainMem, err := env.App.Memories.Create(env.Ctx, demoUser, service.CreateMemoryInput{
			ProjectID: demoProj.ID,
			Content:   "Simple single-version demo memory.",
			Kind:      domain.KindFact,
		})
		env.Must(err)
		_ = plainMem

		richMem, err := env.App.Memories.Create(env.Ctx, demoUser, service.CreateMemoryInput{
			ProjectID: demoProj.ID,
			Content:   "Ledger amounts use int64 minor units.",
			Kind:      domain.KindDecision,
			Mode:      domain.ModePinned,
			Source: domain.Source{
				Harness: "claude-code",
				Repo:    "github.com/aurora-labs/aurora-payments",
				Branch:  "main",
				Excerpt: "ADR-004: integer minor units",
			},
		})
		env.Must(err)
		updatedMem, err := env.App.Memories.Update(env.Ctx, demoUser, richMem.Memory.ID, service.UpdateMemoryInput{
			Content: ptrStr("Ledger amounts always use int64 minor units (cents)."),
			Reason:  "clarify currency unit",
		})
		env.Must(err)

		// 2. Seed a demo agent with write/update permissions and create a pending update review.
		agentID, _ := env.Agent(demoUser, "claude-demo", domain.PermAll, demoProj)
		agentPrincipal := &domain.Principal{
			Type:    domain.ActorAgent,
			UserID:  demoUser.UserID,
			AgentID: agentID,
		}
		// Updating a human-confirmed memory as an agent queues a pending update review.
		reviewRes, err := env.App.Memories.Update(env.Ctx, agentPrincipal, updatedMem.Memory.ID, service.UpdateMemoryInput{
			Content: ptrStr("Ledger amounts always use int64 minor units (cents) and never float64."),
			Reason:  "add explicit float64 warning",
		})
		env.Must(err)
		if reviewRes.Review == nil {
			t.Fatal("expected pending update review from agent edit")
		}

		// 3. Seed a harness session with an injection_log entry for the demo agent.
		sess, err := env.App.Store.UpsertHarnessSession(env.Ctx, &store.HarnessSession{
			AgentID:    agentID,
			Harness:    "claude-code",
			ExternalID: "demo-tour-session-1",
			Repo:       "github.com/aurora-labs/aurora-payments",
			Branch:     "main",
			LastSeenAt: time.Now().UTC(),
		})
		env.Must(err)
		env.Must(env.App.Store.InsertInjection(env.Ctx, &store.Injection{
			ID:        domain.NewID(),
			SessionID: sess.ID,
			AgentID:   agentID,
			Event:     "SessionStart",
			MemoryIDs: []string{updatedMem.Memory.ID},
			Tokens:    120,
			CreatedAt: time.Now().UTC(),
		}))

		env.App.Config.Demo.Enabled = true
		env.App.Config.Demo.Username = "demo"
		env.App.Config.Demo.Password = apitest.Password

		var got demo.StatusResponse
		env.Anon().Do("GET", "/v1/demo", nil).Want(http.StatusOK).JSON(&got)
		if got.Tour == nil {
			t.Fatal("expected tour object in GET /v1/demo")
		}
		if got.Tour.InjectionSessionID != sess.ID {
			t.Errorf("tour.injection_session_id = %q, want %q", got.Tour.InjectionSessionID, sess.ID)
		}
		if got.Tour.ReviewID != reviewRes.Review.ID {
			t.Errorf("tour.review_id = %q, want %q", got.Tour.ReviewID, reviewRes.Review.ID)
		}
		if got.Tour.MemoryID != updatedMem.Memory.ID {
			t.Errorf("tour.memory_id = %q, want %q", got.Tour.MemoryID, updatedMem.Memory.ID)
		}
	})

	t.Run("partial tour omits missing fields", func(t *testing.T) {
		env := apitest.New(t)
		demoUser, demoProj := env.User("demo")
		m, err := env.App.Memories.Create(env.Ctx, demoUser, service.CreateMemoryInput{
			ProjectID: demoProj.ID,
			Content:   "Only memory exists in this demo DB.",
			Kind:      domain.KindFact,
		})
		env.Must(err)

		env.App.Config.Demo.Enabled = true
		env.App.Config.Demo.Username = "demo"

		r := env.Anon().Do("GET", "/v1/demo", nil).Want(http.StatusOK)
		var got demo.StatusResponse
		r.JSON(&got)
		if got.Tour == nil || got.Tour.MemoryID != m.Memory.ID {
			t.Fatalf("unexpected tour: %+v", got.Tour)
		}
		if got.Tour.InjectionSessionID != "" || got.Tour.ReviewID != "" {
			t.Errorf("expected empty injection_session_id and review_id, got %+v", got.Tour)
		}
		if r.Contains("injection_session_id") || r.Contains("review_id") {
			t.Errorf("missing tour fields should be omitted from JSON: %s", r.Body)
		}
	})
}

func ptrStr(s string) *string { return &s }
