//go:build qdrant

package extract

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/capture"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/index"
	"github.com/evilgaoshu/quipu/internal/jobs"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// TestQdrantExtractMaterialChange verifies material-change near-duplicate
// handling and missing-target update inference against a real Qdrant server
// (QUIPU_TEST_QDRANT_URL).
func TestQdrantExtractMaterialChange(t *testing.T) {
	url := os.Getenv("QUIPU_TEST_QDRANT_URL")
	if url == "" {
		t.Skip("QUIPU_TEST_QDRANT_URL not set")
	}
	ctx := context.Background()
	home := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(home, "quipu.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	log := slog.New(slog.DiscardHandler)
	az := authz.New(st)
	svc := service.New(st, az, log)
	q := jobs.New(st, log, jobs.Options{})

	embSrv := newControlledEmbedServer(t, 8)
	prefix := fmt.Sprintf("quipu_extract_%d", time.Now().UnixNano())
	cfg := config.Default(home)
	cfg.Embedding = config.EmbeddingConfig{
		Provider: provider.OpenAI,
		BaseURL:  embSrv.srv.URL,
		APIKey:   "test-embed-key",
		Model:    "test-embed",
		Dim:      8,
	}
	reg := provider.NewRegistry(st, cfg, log)
	if err := reg.Load(ctx); err != nil {
		t.Fatal(err)
	}

	idx, err := index.NewQdrant(st, index.QdrantOptions{
		URL:    url,
		APIKey: os.Getenv("QUIPU_TEST_QDRANT_API_KEY"),
		Prefix: prefix,
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if spaces, err := idx.Spaces(ctx); err == nil {
			for _, s := range spaces {
				_ = idx.Retire(ctx, s.ID)
			}
		}
		_, _ = st.Exec(ctx, `UPDATE embedding_spaces SET status = 'retired'`)
		_, _, _ = idx.Prune(ctx)
	})

	se, err := search.New(ctx, st, az, idx, q, reg, log, search.Options{})
	if err != nil {
		t.Fatal(err)
	}
	svc.Memories.AddHook(se.MemoryHook)
	if err := se.Start(ctx); err != nil {
		t.Fatal(err)
	}

	boot, err := svc.Users.Bootstrap(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	alice := service.PrincipalFor(boot.User)
	ag, err := svc.Agents.Create(ctx, alice, service.CreateAgentInput{Name: "cc"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Grants.Put(ctx, alice, ag.ID, boot.Project.ID, domain.PermAll); err != nil {
		t.Fatal(err)
	}
	sess, err := st.UpsertHarnessSession(ctx, &store.HarnessSession{
		ID: domain.NewID(), AgentID: ag.ID, Harness: "claude-code", ExternalID: "ext-qdrant-" + domain.NewID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetSessionProjects(ctx, sess.ID, boot.Project.ID, boot.Project.ID); err != nil {
		t.Fatal(err)
	}
	sess.ProjectID, sess.PersonalProjectID = boot.Project.ID, boot.Project.ID

	cs := capture.New(st, az, svc.Projects, q, cfg.Capture, log)
	ext := New(st, svc.Memories, cs, se, func() provider.LLM { return nil }, cfg.Capture, log)
	agentP, err := ext.agentPrincipal(ctx, ag.ID)
	if err != nil {
		t.Fatal(err)
	}
	targets := ext.targets(ctx, sess)

	oldText := "Set API request timeout to 30s in production"
	changedText := "Set API request timeout to 60s in production"
	paraphraseText := "Configure API request timeout to 30 seconds in production"
	inferredText := "Set API request timeout to 45s in staging and production"

	embSrv.setCosinePair(oldText, changedText, 0.96)
	embSrv.mu.Lock()
	embSrv.vectors[paraphraseText] = embSrv.vectors[changedText]
	embSrv.mu.Unlock()
	// Give inferredText cosine 0.88 against oldText.
	vInf := make([]float32, 8)
	vInf[0] = 0.88
	vInf[1] = 0.47497368 // sqrt(1 - 0.88^2)
	embSrv.mu.Lock()
	embSrv.vectors[inferredText] = vInf
	embSrv.mu.Unlock()

	created, err := svc.Memories.Create(ctx, agentP, service.CreateMemoryInput{
		ProjectID: boot.Project.ID, Kind: domain.KindDecision, Content: oldText,
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200; i++ {
		n, err := q.RunOnce(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			break
		}
	}

	// 1. Material change at cosine >= 0.92 -> update proposal (not dropped).
	out1 := ext.apply(ctx, agentP, sess, targets, Proposal{
		Op: "add", Kind: "decision", Mode: "auto", Target: "project",
		Content: changedText, Reason: "timeout raised",
	}, ext.now())
	if out1.Action != ActUpdateProposed || out1.MemoryID != created.Memory.ID || out1.ReviewID == "" {
		t.Fatalf("material change via qdrant: got %+v", out1)
	}
	if !strings.Contains(out1.Reason, "material change vs m:"+created.Memory.ID) {
		t.Errorf("material change reason = %q", out1.Reason)
	}
	cur, err := svc.Memories.Get(ctx, alice, created.Memory.ID)
	if err != nil {
		t.Fatal(err)
	}
	if cur.Content != oldText {
		t.Fatalf("existing memory overwritten without review: %q", cur.Content)
	}

	// 2. Pure paraphrase at cosine >= 0.92 -> duplicate.
	out2 := ext.apply(ctx, agentP, sess, targets, Proposal{
		Op: "add", Kind: "decision", Mode: "auto", Target: "project",
		Content: paraphraseText, Reason: "paraphrase",
	}, ext.now())
	if out2.Action != ActDuplicate || out2.MemoryID != created.Memory.ID {
		t.Fatalf("paraphrase via qdrant: got %+v", out2)
	}

	// 3. Update missing target_id with nearest cosine >= 0.85 -> inferred update proposal.
	out3 := ext.apply(ctx, agentP, sess, targets, Proposal{
		Op: "update", TargetID: nil, Kind: "decision", Mode: "auto", Target: "project",
		Content: inferredText, Reason: "adjusted timeout",
	}, ext.now())
	if out3.Action != ActUpdateProposed || out3.MemoryID != created.Memory.ID || out3.ReviewID == "" {
		t.Fatalf("inferred target via qdrant: got %+v", out3)
	}
	if !strings.Contains(out3.Reason, "target inferred from nearest m:"+created.Memory.ID) {
		t.Errorf("inferred target reason = %q", out3.Reason)
	}
}
