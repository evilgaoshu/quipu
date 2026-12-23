package digestreplay_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	digestreplay "github.com/evilgaoshu/quipu/evals/digest"
	"github.com/evilgaoshu/quipu/internal/digest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

var start = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

type seeder struct {
	t       *testing.T
	st      *store.Store
	project string
	user    string
	ids     []string // everything that must not be printed
}

type item struct {
	day      int
	content  string
	proposed string // default: signalled
	status   domain.ReviewStatus
	after    time.Duration // decision time after creation
	vector   []float32     // stored when the memory ends up active
}

func (s *seeder) memory(content string, status domain.MemoryStatus, at time.Time) *domain.Memory {
	s.t.Helper()
	m := &domain.Memory{
		ID: domain.NewID(), ProjectID: s.project, Content: content, ContentHash: domain.ContentHash(content),
		Kind: domain.KindFact, Mode: domain.ModeAuto, Status: status, Trust: domain.TrustAgent,
		CreatedBy: domain.Actor{Type: domain.ActorSystem}, Version: 1, CreatedAt: at, UpdatedAt: at,
	}
	s.check(s.st.InsertMemory(context.Background(), m))
	s.version(m, at)
	s.ids = append(s.ids, m.ID, content)
	return m
}

func (s *seeder) version(m *domain.Memory, at time.Time) {
	s.check(s.st.InsertVersion(context.Background(), &domain.MemoryVersion{
		ID: domain.NewID(), MemoryID: m.ID, Version: m.Version, Op: domain.OpCreate, Snapshot: *m,
		Actor: domain.Actor{Type: domain.ActorSystem}, CreatedAt: at,
	}))
}

func (s *seeder) vector(m *domain.Memory, v []float32) {
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	_, err := s.st.Exec(context.Background(), `INSERT INTO memory_embeddings (space_id, memory_id, project_id, content_hash, vector, created_at)
		VALUES (1, ?, ?, ?, ?, ?)`, m.ID, m.ProjectID, m.ContentHash, b, store.FormatTime(m.CreatedAt))
	s.check(err)
}

// add queues a new memory and applies the decision a person made, if any.
func (s *seeder) add(it item) {
	s.t.Helper()
	at := start.AddDate(0, 0, it.day)
	m := s.memory(it.content, domain.StatusPending, at)
	if it.proposed == "" {
		it.proposed = `{"signals":1}`
	}
	r := &domain.Review{
		ID: domain.NewID(), ProjectID: s.project, MemoryID: m.ID, Op: "add", Proposed: json.RawMessage(it.proposed),
		BaseVersion: 1, Proposer: domain.Actor{Type: domain.ActorSystem}, Reason: "auto-extracted: secret-reason",
		Status: domain.ReviewPending, CreatedAt: at,
	}
	if it.status != "" {
		decided := at.Add(it.after)
		r.Status, r.DecidedBy, r.DecidedAt = it.status, s.user, &decided
		prev := m.Version
		m.Version, m.UpdatedAt = 2, decided
		if it.status == domain.ReviewApproved {
			m.Status = domain.StatusActive
		} else {
			m.Status, m.DeletedAt = domain.StatusDeleted, &decided
		}
		s.check(s.st.UpdateMemoryRow(context.Background(), m, prev))
		s.version(m, decided)
		if it.vector != nil {
			s.vector(m, it.vector)
		}
	}
	s.check(s.st.InsertReview(context.Background(), r))
	s.ids = append(s.ids, r.ID, "secret-reason")
}

func (s *seeder) check(err error) {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
}

func seed(t *testing.T) (*seeder, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "quipu.db")
	st, err := store.Open(ctx, path, store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := &seeder{t: t, st: st, project: domain.NewID(), user: domain.NewID()}
	s.check(st.CreateUser(ctx, &domain.User{ID: s.user, Username: "secret-user", CreatedAt: start, UpdatedAt: start}, ""))
	s.check(st.CreateProject(ctx, &domain.Project{ID: s.project, Kind: domain.ProjectPersonal, OwnerUserID: s.user,
		Name: "secret-project", CreatedAt: start, UpdatedAt: start}))
	_, err = st.Exec(ctx, `INSERT INTO embedding_spaces (id, provider, model, dim, status, created_at, updated_at)
		VALUES (1, 'openai', 'test', 2, 'active', ?, ?)`, store.FormatTime(start), store.FormatTime(start))
	s.check(err)
	s.ids = append(s.ids, s.project, s.user, "secret-user", "secret-project")

	existing := s.memory("The deploy script lives in tools/deploy.sh", domain.StatusActive, start.Add(-time.Hour))
	s.vector(existing, []float32{1, 0})

	// Day 0: accepted by the digest and approved by the person later.
	s.add(item{day: 0, content: "Integration tests need a running database", status: domain.ReviewApproved,
		after: 48 * time.Hour})
	// Duplicate of the existing memory; the person rejected it.
	s.add(item{day: 0, content: "The deploy script lives in tools/deploy.sh", status: domain.ReviewRejected, after: 48 * time.Hour})
	// Two of the same in one batch: the second is a duplicate.
	s.add(item{day: 1, content: "Release notes are written by hand in CHANGELOG"})
	s.add(item{day: 1, content: "Release notes are written by hand in CHANGELOG"})
	// Without signals: held, then expired.
	s.add(item{day: 1, content: "Frontend uses pnpm workspaces", proposed: `{}`})
	// Same vector as the existing memory, unrelated words: vector mode. The
	// person approved it, after the digest had rejected it.
	s.add(item{day: 2, content: "Completely unrelated wording about tools/deploy.sh", status: domain.ReviewApproved,
		after: 72 * time.Hour, vector: []float32{1, 0}})
	// Decided before the first run.
	s.add(item{day: 3, content: "Logs are kept for two weeks", status: domain.ReviewApproved, after: time.Minute})
	// Held, expired by the digest, approved by the person later still.
	s.add(item{day: 4, content: "Backups are copied off the host nightly", proposed: `{}`, status: domain.ReviewApproved,
		after: 35 * 24 * time.Hour})
	// Held, and still young when the data ends.
	s.add(item{day: 39, content: "Metrics are scraped every minute", proposed: `{}`})
	return s, path
}

func options(path string) digestreplay.Options {
	return digestreplay.Options{DBPath: path, ExpireDays: 30, Thresholds: digest.DefaultThresholds(), At: 3 * time.Hour}
}

func replay(t *testing.T, o digestreplay.Options) (*digestreplay.Report, string) {
	t.Helper()
	rep, err := digestreplay.Run(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := json.NewEncoder(&out).Encode(rep); err != nil {
		t.Fatal(err)
	}
	rep.WriteText(&out)
	return rep, out.String()
}

func count(list []digestreplay.Count, action digest.Action, rule digest.Rule) int {
	i := slices.IndexFunc(list, func(c digestreplay.Count) bool { return c.Action == action && c.Rule == rule })
	if i < 0 {
		return 0
	}
	return list[i].Count
}

func snapshot(t *testing.T, path string) (files []string, sum [32]byte) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		files = append(files, e.Name())
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return files, sha256.Sum256(b)
}

func TestReplay(t *testing.T) {
	s, path := seed(t)
	s.check(s.st.Close())
	files, sum := snapshot(t, path)

	rep, out := replay(t, options(path))

	if f, h := snapshot(t, path); !slices.Equal(f, files) || h != sum {
		t.Fatalf("replay changed the database directory: %v -> %v", files, f)
	}
	for _, secret := range s.ids {
		if strings.Contains(out, secret) {
			t.Fatalf("output contains %q:\n%s", secret, out)
		}
	}
	for _, want := range []struct {
		action digest.Action
		rule   digest.Rule
		n      int
	}{
		{digest.Accept, digest.RuleNew, 3},
		{digest.Reject, digest.RuleDuplicate, 3},
		{digest.Person, digest.RuleUnsignalled, 3},
	} {
		if got := count(rep.FirstRun, want.action, want.rule); got != want.n {
			t.Errorf("%s/%s = %d, want %d\n%s", want.action, want.rule, got, want.n, out)
		}
	}
	if rep.Reviews != 9 || rep.Signalled != 6 || rep.AutoCount != 6 || rep.AutoShare != 0.667 {
		t.Errorf("totals: %s", out)
	}
	if rep.Similarity[digest.ModeVector] != 1 || rep.Similarity[digest.ModeKeyword] != 5 {
		t.Errorf("modes: %v", rep.Similarity)
	}
	if count(rep.LaterRuns, digest.Reject, digest.RuleExpired) != 2 || rep.Held != 3 || rep.HeldExpired != 2 ||
		rep.HeldOldEnough != 2 || rep.ExpiredShare != 0.667 || rep.ExpiredShareOfOldEnough != 1 {
		t.Errorf("expiry: %s", out)
	}
	want := digestreplay.Agreement{Compared: 5, AcceptApproved: 2, RejectApproved: 1, RejectRejected: 1, PersonApproved: 1,
		AgreementShare: 0.75, ApprovedAfterExpiry: 1}
	if rep.Agreement != want {
		t.Errorf("agreement = %+v, want %+v", rep.Agreement, want)
	}
	if rep.DecidedBeforeRun != 1 {
		t.Errorf("decided before run = %d", rep.DecidedBeforeRun)
	}
	last := rep.Queue[len(rep.Queue)-1]
	if rep.Days != len(rep.Queue) || rep.Queue[1].WithExpiry != 1 || last.WithExpiry != 1 || last.WithoutExpiry != 2 || rep.Queue[34].WithoutExpiry != 2 || rep.Queue[34].WithExpiry != 0 {
		t.Errorf("queue: days=%d second=%+v last=%+v", rep.Days, rep.Queue[1], last)
	}

	o := options(path)
	o.KeywordOnly = true
	if rep, out := replay(t, o); rep.Similarity[digest.ModeVector] != 0 || count(rep.FirstRun, digest.Accept, digest.RuleNew) != 4 {
		t.Errorf("keyword only: %s", out)
	}
	o = options(path)
	o.AssumeSignals = true
	if rep, out := replay(t, o); count(rep.FirstRun, digest.Person, digest.RuleUnsignalled) != 0 || rep.Signalled != 6 {
		t.Errorf("assumed signals: %s", out)
	}
	o = options(path)
	o.ExpireDays = 0
	if rep, out := replay(t, o); rep.HeldExpired != 0 || rep.Queue[len(rep.Queue)-1].WithExpiry != 2 {
		t.Errorf("no expiry: %s", out)
	}
	o = options(path)
	o.Since = start.AddDate(0, 0, 100)
	if rep, out := replay(t, o); count(rep.FirstRun, digest.Person, digest.RuleBeforeSince) != 9 || rep.HeldExpired != 0 {
		t.Errorf("since: %s", out)
	}
}

// A copy taken from a running instance keeps recent rows in the WAL.
func TestReplayReadsWAL(t *testing.T) {
	_, path := seed(t)
	if st, err := os.Stat(path + "-wal"); err != nil || st.Size() == 0 {
		t.Fatal("test needs a non-empty WAL")
	}
	_, sum := snapshot(t, path)
	if rep, _ := replay(t, options(path)); rep.Reviews != 9 {
		t.Fatalf("reviews = %d", rep.Reviews)
	}
	if _, h := snapshot(t, path); h != sum {
		t.Fatal("database file changed")
	}
}
