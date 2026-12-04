package extract

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"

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

func TestHasMaterialChange(t *testing.T) {
	cases := []struct {
		name string
		old  string
		new  string
		want bool
	}{
		// Numbers & units
		{
			name: "number with unit change (30s -> 60s)",
			old:  "接口超时设为 30s",
			new:  "接口超时设为 60s",
			want: true,
		},
		{
			name: "unit change (500ms -> 500s)",
			old:  "Set API request timeout to 500ms",
			new:  "Set API request timeout to 500s",
			want: true,
		},
		{
			name: "unit paraphrase (30s vs 30 秒)",
			old:  "接口超时设为 30s",
			new:  "接口超时设置为 30 秒",
			want: false,
		},
		{
			name: "unit paraphrase (30s vs 30 seconds)",
			old:  "Set API request timeout to 30s in production",
			new:  "Configure API request timeout to 30 seconds in production",
			want: false,
		},
		{
			name: "comma formatted number paraphrase",
			old:  "Set max output budget to 4,096 tokens",
			new:  "Set max output budget to 4096 tokens",
			want: false,
		},
		{
			name: "leading zero octal permission paraphrase (0600 vs 600)",
			old:  "Keep credentials file with permissions 0600",
			new:  "Keep credentials file with mode 600",
			want: false,
		},
		{
			name: "number followed by word starting with s (2 spaces)",
			old:  "Indent YAML files with 2 spaces",
			new:  "Use 2 spaces for YAML indentation",
			want: false,
		},
		// Versions
		{
			name: "major version change (Node 20 -> Node 22)",
			old:  "Use Node 20 for frontend builds",
			new:  "Use Node 22 for frontend builds",
			want: true,
		},
		{
			name: "semver change (v1.25.1 -> v1.26.1)",
			old:  "Build toolchain uses Go v1.25.1",
			new:  "Build toolchain uses Go v1.26.1",
			want: true,
		},
		{
			name: "prerelease version change",
			old:  "Pin Qdrant image to v1.20.0-rc.1",
			new:  "Pin Qdrant image to v1.20.0-rc.2",
			want: true,
		},
		{
			name: "version prefix paraphrase (v1.25.1 vs 1.25.1)",
			old:  "Build toolchain uses Go v1.25.1",
			new:  "Build toolchain requires Go 1.25.1",
			want: false,
		},
		// Negation polarity
		{
			name: "zh add negation with flag",
			old:  "安装依赖时用 `--frozen-lockfile`",
			new:  "安装依赖时不要用 `--frozen-lockfile`",
			want: true,
		},
		{
			name: "zh remove negation",
			old:  "禁止直接 push 到 main 分支",
			new:  "可以直接 push 到 main 分支",
			want: true,
		},
		{
			name: "zh synonym negation paraphrase",
			old:  "禁止直接 push 到 main 分支",
			new:  "不要直接 push 到 main 分支",
			want: false,
		},
		{
			name: "zh bie imperative negation",
			old:  "开发时使用 `--watch` 模式",
			new:  "开发时别使用 `--watch` 模式",
			want: true,
		},
		{
			name: "zh non-negating bie (特别)",
			old:  "这个模块特别依赖 WAL 模式",
			new:  "这个模块高度依赖 WAL 模式",
			want: false,
		},
		{
			name: "en add negation (never)",
			old:  "Push commits directly to main",
			new:  "Never push commits directly to main",
			want: true,
		},
		{
			name: "en remove negation (don't)",
			old:  "Don't use `--frozen-lockfile` in CI",
			new:  "Use `--frozen-lockfile` in CI",
			want: true,
		},
		{
			name: "en negation paraphrase (do not vs don't vs avoid)",
			old:  "Do not commit local env files",
			new:  "Don't commit local env files",
			want: false,
		},
		{
			name: "en double negation vs single negation",
			old:  "Do not disable authentication checks",
			new:  "Disable authentication checks",
			want: true,
		},
		// Backticks & flags
		{
			name: "backtick command change",
			old:  "Always run `make lint` before pushing",
			new:  "Always run `make test` before pushing",
			want: true,
		},
		{
			name: "backtick command flag added",
			old:  "Run `go test ./...` before merging",
			new:  "Run `go test -race ./...` before merging",
			want: true,
		},
		{
			name: "cli flag change without backticks",
			old:  "Install dependencies with --frozen-lockfile",
			new:  "Install dependencies with --no-frozen-lockfile",
			want: true,
		},
		{
			name: "zh cli flag without space",
			old:  "安装时加上--frozen-lockfile参数",
			new:  "安装时加上--prefer-offline参数",
			want: true,
		},
		{
			name: "backtick formatting paraphrase only",
			old:  "Always run make lint before pushing",
			new:  "Always run `make lint` before pushing",
			want: false,
		},
		// Tool swaps
		{
			name: "tool swap without backticks (pnpm -> bun)",
			old:  "Use pnpm for frontend package management",
			new:  "Use bun for frontend package management",
			want: true,
		},
		{
			name: "zh tool swap without backticks (pnpm -> bun)",
			old:  "前端仓库统一用 pnpm 安装依赖",
			new:  "前端仓库统一用 bun 安装依赖",
			want: true,
		},
		{
			name: "tool synonym paraphrase (Postgres vs PostgreSQL)",
			old:  "Use Postgres for the production database",
			new:  "Use PostgreSQL for the production database",
			want: false,
		},
		// Paths & URLs
		{
			name: "file path change",
			old:  "Edit internal/extract/apply.go for dedupe rules",
			new:  "Edit internal/extract/client.go for dedupe rules",
			want: true,
		},
		// Pure paraphrases & identical
		{
			name: "pure English paraphrase",
			old:  "Always run tests locally before opening a pull request",
			new:  "Make sure to run tests locally before opening a pull request",
			want: false,
		},
		{
			name: "pure Chinese paraphrase",
			old:  "提交代码前务必先在本地跑完所有测试",
			new:  "推送改动之前请先在本地运行全部测试",
			want: false,
		},
		{
			name: "identical text",
			old:  "Run `go vet ./...` before pushing",
			new:  "Run `go vet ./...` before pushing",
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := hasMaterialChange(tc.old, tc.new); got != tc.want {
				t.Errorf("hasMaterialChange(%q, %q) = %v, want %v", tc.old, tc.new, got, tc.want)
			}
		})
	}
}

// controlledEmbedServer serves an OpenAI-compatible /v1/embeddings endpoint
// returning caller-assigned L2-normalized vectors so tests control exact cosine
// similarities deterministically without network access.
type controlledEmbedServer struct {
	srv     *httptest.Server
	mu      sync.Mutex
	vectors map[string][]float32
	dim     int
}

func newControlledEmbedServer(t *testing.T, dim int) *controlledEmbedServer {
	t.Helper()
	c := &controlledEmbedServer{vectors: map[string][]float32{}, dim: dim}
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/embeddings" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Input json.RawMessage `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var texts []string
		if err := json.Unmarshal(req.Input, &texts); err != nil {
			var one string
			if err2 := json.Unmarshal(req.Input, &one); err2 != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			texts = []string{one}
		}
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		data := make([]item, len(texts))
		c.mu.Lock()
		for i, text := range texts {
			vec, ok := c.vectors[text]
			if !ok {
				// Fallback orthogonal vector on the last axis.
				vec = make([]float32, c.dim)
				vec[c.dim-1] = 1
			}
			data[i] = item{Index: i, Embedding: vec}
		}
		c.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *controlledEmbedServer) setCosinePair(a, b string, cos float64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v1 := make([]float32, c.dim)
	v1[0] = 1
	v2 := make([]float32, c.dim)
	v2[0] = float32(cos)
	if cos < 1 {
		v2[1] = float32(math.Sqrt(1 - cos*cos))
	}
	c.vectors[a] = v1
	c.vectors[b] = v2
}

type dedupeFixture struct {
	st      *store.Store
	svc     *service.Services
	q       *jobs.Queue
	se      *search.Engine
	ext     *Extractor
	emb     *controlledEmbedServer
	alice   *domain.Principal
	agent   *domain.Agent
	agentP  *domain.Principal
	project *domain.Project
	sess    *store.HarnessSession
	targets map[string]*target
}

func newDedupeFixture(t *testing.T, withVector bool) *dedupeFixture {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	st, err := store.Open(ctx, filepath.Join(home, "quipu.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })

	log := slog.New(slog.DiscardHandler)
	az := authz.New(st)
	svc := service.New(st, az, log)
	q := jobs.New(st, log, jobs.Options{})

	cfg := config.Default(home)
	var embSrv *controlledEmbedServer
	if withVector {
		embSrv = newControlledEmbedServer(t, 8)
		cfg.Embedding = config.EmbeddingConfig{
			Provider: provider.OpenAI,
			BaseURL:  embSrv.srv.URL,
			APIKey:   "test-embed-key",
			Model:    "test-embed",
			Dim:      8,
		}
	}
	reg := provider.NewRegistry(st, cfg, log)
	if err := reg.Load(ctx); err != nil {
		t.Fatal(err)
	}
	idx := index.NewSQLite(st, log)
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
		ID: domain.NewID(), AgentID: ag.ID, Harness: "claude-code", ExternalID: "ext-dedupe-" + domain.NewID(),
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

	return &dedupeFixture{
		st: st, svc: svc, q: q, se: se, ext: ext, emb: embSrv,
		alice: alice, agent: ag, agentP: agentP, project: boot.Project, sess: sess, targets: targets,
	}
}

func (f *dedupeFixture) drainJobs(t *testing.T) {
	t.Helper()
	for i := 0; i < 200; i++ {
		n, err := f.q.RunOnce(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
	}
	t.Fatal("jobs did not drain")
}

func (f *dedupeFixture) seedMemory(t *testing.T, content string) *domain.Memory {
	t.Helper()
	res, err := f.svc.Memories.Create(context.Background(), f.agentP, service.CreateMemoryInput{
		ProjectID: f.project.ID, Kind: domain.KindDecision, Content: content,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.drainJobs(t)
	return res.Memory
}

func TestApplyDedupeAndMissingTarget(t *testing.T) {
	type testCase struct {
		name           string
		existing       string
		proposal       Proposal
		cos            float64 // cosine similarity used in sqlite-vector mode
		wantAction     string
		wantOp         string
		wantReasonSub  string
		wantNoteSub    string
		wantReview     bool
		checkUnchanged bool
	}

	cases := []testCase{
		{
			name:     "number change triggers update proposal",
			existing: "Configure backend API request timeout value in production gateway to 30s",
			proposal: Proposal{
				Op: "add", Kind: "decision", Mode: "auto", Target: "project",
				Content: "Configure backend API request timeout value in production gateway to 60s",
				Reason:  "timeout raised",
			},
			cos:            0.96,
			wantAction:     ActUpdateProposed,
			wantOp:         "update",
			wantReasonSub:  "material change vs m:",
			wantNoteSub:    "material change vs m:",
			wantReview:     true,
			checkUnchanged: true,
		},
		{
			name:     "version change triggers update proposal",
			existing: "Frontend web application build pipeline requires runtime version Node 20",
			proposal: Proposal{
				Op: "add", Kind: "fact", Mode: "auto", Target: "project",
				Content: "Frontend web application build pipeline requires runtime version Node 22",
				Reason:  "upgraded node",
			},
			cos:            0.96,
			wantAction:     ActUpdateProposed,
			wantOp:         "update",
			wantReasonSub:  "material change vs m:",
			wantNoteSub:    "material change vs m:",
			wantReview:     true,
			checkUnchanged: true,
		},
		{
			name:     "adding negation triggers update proposal",
			existing: "Run workspace package installation with `--frozen-lockfile` flag during local development builds",
			proposal: Proposal{
				Op: "add", Kind: "procedure", Mode: "auto", Target: "project",
				Content: "Never run workspace package installation with `--frozen-lockfile` flag during local development builds",
				Reason:  "rule reversed",
			},
			cos:            0.95,
			wantAction:     ActUpdateProposed,
			wantOp:         "update",
			wantReasonSub:  "material change vs m:",
			wantNoteSub:    "material change vs m:",
			wantReview:     true,
			checkUnchanged: true,
		},
		{
			name:     "removing Chinese negation triggers update proposal",
			existing: "在持续集成构建镜像步骤中不要使用 `--frozen-lockfile` 参数执行依赖安装流程",
			proposal: Proposal{
				Op: "add", Kind: "procedure", Mode: "auto", Target: "project",
				Content: "在持续集成构建镜像步骤中使用 `--frozen-lockfile` 参数执行依赖安装流程",
				Reason:  "policy changed",
			},
			cos:            0.95,
			wantAction:     ActUpdateProposed,
			wantOp:         "update",
			wantReasonSub:  "material change vs m:",
			wantNoteSub:    "material change vs m:",
			wantReview:     true,
			checkUnchanged: true,
		},
		{
			name:     "backtick command change triggers update proposal",
			existing: "Always run workspace verification command `make lint` locally before pushing feature branch commits",
			proposal: Proposal{
				Op: "add", Kind: "procedure", Mode: "auto", Target: "project",
				Content: "Always run workspace verification command `make test` locally before pushing feature branch commits",
				Reason:  "command changed",
			},
			cos:            0.96,
			wantAction:     ActUpdateProposed,
			wantOp:         "update",
			wantReasonSub:  "material change vs m:",
			wantNoteSub:    "material change vs m:",
			wantReview:     true,
			checkUnchanged: true,
		},
		{
			name:     "tool swap pnpm to bun triggers update proposal",
			existing: "Always manage frontend workspace dependencies and scripts using pnpm across every package",
			proposal: Proposal{
				Op: "add", Kind: "decision", Mode: "auto", Target: "project",
				Content: "Always manage frontend workspace dependencies and scripts using bun across every package",
				Reason:  "migrated to bun",
			},
			cos:            0.95,
			wantAction:     ActUpdateProposed,
			wantOp:         "update",
			wantReasonSub:  "material change vs m:",
			wantNoteSub:    "material change vs m:",
			wantReview:     true,
			checkUnchanged: true,
		},
		{
			name:     "pure paraphrase stays duplicate",
			existing: "Always run local database migration verification tests before pushing commits to upstream repository",
			proposal: Proposal{
				Op: "add", Kind: "procedure", Mode: "auto", Target: "project",
				Content: "Always run local database migration verification tests before pushing commits to remote repository",
				Reason:  "paraphrase",
			},
			cos:         0.96,
			wantAction:  ActDuplicate,
			wantOp:      "add",
			wantNoteSub: "near-duplicate of m:",
		},
		{
			name:     "identical content stays exact duplicate",
			existing: "Always run go vet before opening a pull request",
			proposal: Proposal{
				Op: "add", Kind: "procedure", Mode: "auto", Target: "project",
				Content: "Always run go vet before opening a pull request",
				Reason:  "exact dup",
			},
			cos:         1.0,
			wantAction:  ActDuplicate,
			wantOp:      "add",
			wantNoteSub: "identical memory exists",
		},
		{
			name:     "update missing target_id with close neighbour infers update proposal",
			existing: "Run Go integration tests remotely on de build server with race detector",
			proposal: Proposal{
				Op: "update", TargetID: nil, Kind: "procedure", Mode: "auto", Target: "project",
				Content: "Run Go integration tests remotely on de build server with race detector and qdrant tag",
				Reason:  "added qdrant tag",
			},
			cos:            0.88,
			wantAction:     ActUpdateProposed,
			wantOp:         "update",
			wantReasonSub:  "target inferred from nearest m:",
			wantNoteSub:    "target inferred from nearest m:",
			wantReview:     true,
			checkUnchanged: true,
		},
		{
			name:     "update missing target_id without close neighbour falls back to add",
			existing: "Run Go integration tests remotely on de build server",
			proposal: Proposal{
				Op: "update", TargetID: nil, Kind: "preference", Mode: "auto", Target: "project",
				Content: "Format frontend CSS tokens using Tailwind theme variables",
				Reason:  "unrelated rule",
			},
			cos:        0.10,
			wantAction: ActCreated,
			wantOp:     "add",
		},
		{
			name:     "archive missing target_id stays skipped",
			existing: "Run Go integration tests remotely on de build server",
			proposal: Proposal{
				Op: "archive", TargetID: nil, Kind: "procedure", Mode: "auto", Target: "project",
				Content: "",
				Reason:  "stale",
			},
			cos:         0.95,
			wantAction:  ActSkipped,
			wantOp:      "archive",
			wantNoteSub: "no target_id",
		},
	}

	for _, mode := range []struct {
		name       string
		withVector bool
	}{
		{name: "sqlite-vector", withVector: true},
		{name: "keyword", withVector: false},
	} {
		t.Run(mode.name, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					f := newDedupeFixture(t, mode.withVector)
					if f.emb != nil {
						f.emb.setCosinePair(tc.existing, tc.proposal.Content, tc.cos)
					}
					existing := f.seedMemory(t, tc.existing)

					out := f.ext.apply(context.Background(), f.agentP, f.sess, f.targets, tc.proposal, f.ext.now())
					if out.Action != tc.wantAction {
						t.Fatalf("action = %q, want %q (outcome=%+v)", out.Action, tc.wantAction, out)
					}
					if tc.wantOp != "" && out.Op != tc.wantOp {
						t.Errorf("op = %q, want %q", out.Op, tc.wantOp)
					}
					if tc.wantReasonSub != "" && !strings.Contains(out.Reason, tc.wantReasonSub) {
						t.Errorf("reason = %q, want substring %q", out.Reason, tc.wantReasonSub)
					}
					if tc.wantNoteSub != "" && !strings.Contains(out.Note, tc.wantNoteSub) {
						t.Errorf("note = %q, want substring %q", out.Note, tc.wantNoteSub)
					}
					if tc.wantReview {
						if out.ReviewID == "" {
							t.Fatalf("expected non-empty ReviewID, got empty (outcome=%+v)", out)
						}
						if out.MemoryID != existing.ID {
							t.Errorf("MemoryID = %q, want %q", out.MemoryID, existing.ID)
						}
						rv, err := f.svc.Reviews.Get(context.Background(), f.alice, out.ReviewID)
						if err != nil {
							t.Fatalf("get review %s: %v", out.ReviewID, err)
						}
						if rv.Action != "update" || rv.MemoryID != existing.ID {
							t.Errorf("review = %+v, want action=update memory_id=%s", rv, existing.ID)
						}
						if tc.wantReasonSub != "" && !strings.Contains(rv.Reason, tc.wantReasonSub+existing.ID) {
							t.Errorf("review reason = %q, want %q", rv.Reason, tc.wantReasonSub+existing.ID)
						}
					}
					if tc.checkUnchanged {
						// Even in a personal project, automatic extraction update proposals
						// must queue for review and never overwrite the existing memory directly.
						cur, err := f.svc.Memories.Get(context.Background(), f.alice, existing.ID)
						if err != nil {
							t.Fatal(err)
						}
						if cur.Content != tc.existing || cur.Version != 1 {
							t.Errorf("existing memory mutated without review: v%d %q", cur.Version, cur.Content)
						}
					}
				})
			}
		})
	}
}

func TestUpdateProposalVersionRecoveryAfterApproval(t *testing.T) {
	ctx := context.Background()
	f := newDedupeFixture(t, true)
	oldText := "Set API timeout to 30s in production"
	newText := "Set API timeout to 60s in production"
	f.emb.setCosinePair(oldText, newText, 0.97)
	existing := f.seedMemory(t, oldText)

	out := f.ext.apply(ctx, f.agentP, f.sess, f.targets, Proposal{
		Op: "add", Kind: "decision", Mode: "auto", Target: "project",
		Content: newText, Reason: "increased timeout",
	}, f.ext.now())
	if out.Action != ActUpdateProposed || out.ReviewID == "" {
		t.Fatalf("unexpected outcome: %+v", out)
	}
	// Approve the review and verify version 1 is preserved and restorable.
	if _, err := f.svc.Reviews.Approve(ctx, f.alice, out.ReviewID, service.ApproveInput{}); err != nil {
		t.Fatal(err)
	}
	vs, err := f.svc.Memories.Versions(ctx, f.alice, existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) != 2 || vs[0].Snapshot.Content != oldText || vs[1].Snapshot.Content != newText {
		t.Fatalf("versions = %+v, want v1=%q v2=%q", vs, oldText, newText)
	}
	if _, err := f.svc.Memories.Restore(ctx, f.alice, existing.ID, 1, "rollback"); err != nil {
		t.Fatal(err)
	}
	restored, err := f.svc.Memories.Get(ctx, f.alice, existing.ID)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Content != oldText {
		t.Fatalf("restored content = %q, want %q", restored.Content, oldText)
	}
}

func TestSubmitClientUsesMaterialChangeAndInferredTarget(t *testing.T) {
	ctx := context.Background()
	f := newDedupeFixture(t, true)
	f.ext.cfg.Extractor = config.ExtractorClient

	oldTimeout := "Set production gateway timeout to 30s"
	newTimeout := "Set production gateway timeout to 60s"
	f.emb.setCosinePair(oldTimeout, newTimeout, 0.96)
	mTimeout := f.seedMemory(t, oldTimeout)

	oldNode := "Frontend pipeline builds with Node 20"
	newNode := "Frontend pipeline builds with Node 22"
	// Place Node pair on orthogonal axes (dim 2/3) so it does not collide with timeout pair (dim 0/1).
	vNode1 := make([]float32, 8)
	vNode1[2] = 1
	vNode2 := make([]float32, 8)
	vNode2[2] = 0.88
	vNode2[3] = float32(math.Sqrt(1 - 0.88*0.88))
	f.emb.mu.Lock()
	f.emb.vectors[oldNode] = vNode1
	f.emb.vectors[newNode] = vNode2
	f.emb.mu.Unlock()
	mNode := f.seedMemory(t, oldNode)

	if _, err := f.st.AppendSessionEvents(ctx, f.sess.ID, []store.SessionEvent{
		{Seq: 1, Role: "user", Content: "We raised timeout to 60s and upgraded Node to 22", Tokens: 20},
		{Seq: 2, Role: "assistant", Content: "Understood.", Tokens: 5},
	}); err != nil {
		t.Fatal(err)
	}

	claim, err := f.ext.ClaimClient(ctx, f.agentP, ClaimInput{SessionID: f.sess.ID})
	if err != nil || claim == nil {
		t.Fatalf("ClaimClient = %v, %v", claim, err)
	}

	rawOut := fmt.Sprintf(`{"memories":[
		{"op":"add","target_id":null,"kind":"decision","content":%q,"mode":"auto","target":"project","confidence":0.9,"evidence":"","conflicts_with":[],"reason":"timeout updated"},
		{"op":"update","target_id":null,"kind":"fact","content":%q,"mode":"auto","target":"project","confidence":0.9,"evidence":"","conflicts_with":[],"reason":"node upgraded"}
	]}`, newTimeout, newNode)

	res, err := f.ext.SubmitClient(ctx, f.agentP, claim.LeaseID, SubmitInput{
		LeaseToken: claim.LeaseToken,
		RawOutput:  rawOut,
		Harness:    "claude-code",
		Model:      "test-model",
	})
	if err != nil {
		t.Fatalf("SubmitClient: %v", err)
	}
	if !res.Advanced || res.Run.Status != RunOK {
		t.Fatalf("submit result = %+v", res)
	}
	var outcomes []Outcome
	if err := json.Unmarshal(res.Run.Results, &outcomes); err != nil {
		t.Fatal(err)
	}
	if len(outcomes) != 2 {
		t.Fatalf("outcomes = %+v", outcomes)
	}
	if outcomes[0].Action != ActUpdateProposed || outcomes[0].MemoryID != mTimeout.ID ||
		!strings.Contains(outcomes[0].Reason, "material change vs m:"+mTimeout.ID) {
		t.Errorf("outcome[0] unexpected: %+v", outcomes[0])
	}
	if outcomes[1].Action != ActUpdateProposed || outcomes[1].MemoryID != mNode.ID ||
		!strings.Contains(outcomes[1].Reason, "target inferred from nearest m:"+mNode.ID) {
		t.Errorf("outcome[1] unexpected: %+v", outcomes[1])
	}
}
