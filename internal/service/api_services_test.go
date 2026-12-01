package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Password hashing waits for a free slot, so unauthenticated request bursts
// cannot run unbounded 19 MiB argon2 computations at once.
func TestPasswordHashingIsBounded(t *testing.T) {
	if cap(hashSlots) < 2 || cap(hashSlots) > 8 {
		t.Fatalf("hash slots = %d", cap(hashSlots))
	}
	held := cap(hashSlots)
	for range held {
		hashSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for ; held > 0; held-- {
			<-hashSlots
		}
	})
	done := make(chan struct{})
	go func() {
		_, _ = HashPassword("correct horse battery")
		close(done)
	}()
	select {
	case <-done:
		t.Fatal("hash ran although every slot was taken")
	case <-time.After(100 * time.Millisecond):
	}
	<-hashSlots
	held--
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("hash did not run after a slot was freed")
	}
}

func TestPasswordHashing(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Errorf("hash format: %s", h)
	}
	if !VerifyPassword(h, "correct horse battery") || VerifyPassword(h, "correct horse battery ") {
		t.Error("verify mismatch")
	}
	h2, _ := HashPassword("correct horse battery")
	if h == h2 {
		t.Error("salt not random")
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=19456,t=2,p=1$AAAA$AAAA", strings.Replace(h, "m=19456", "m=99999999", 1)} {
		if VerifyPassword(bad, "x") {
			t.Errorf("malformed hash %q verified", bad)
		}
	}
	for pw, ok := range map[string]bool{"short": false, "        ": false, "long enough": true, strings.Repeat("x", 300): false} {
		if err := ValidatePassword(pw); (err == nil) != ok {
			t.Errorf("ValidatePassword(%q) = %v", pw, err)
		}
	}
}

func TestSessionLogin(t *testing.T) {
	e := newEnv(t)
	if _, err := e.svc.Sessions.Login(e.ctx, "alice", "whatever-pass", LoginMeta{}); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("login without password set: %v", err)
	}
	e.must(e.svc.Users.SetPassword(e.ctx, domain.SystemPrincipal(), e.alice.UserID, "alice-password"))
	res, err := e.svc.Sessions.Login(e.ctx, "Alice", "alice-password", LoginMeta{IP: "127.0.0.1", UserAgent: "test"})
	e.must(err)
	p, sess, err := e.svc.Sessions.Authenticate(e.ctx, res.Token)
	e.must(err)
	if p.UserID != e.alice.UserID || p.Type != domain.ActorUser || sess.CSRFToken != res.Session.CSRFToken {
		t.Errorf("authenticate = %+v %+v", p, sess)
	}
	for _, bad := range []string{"", "qs_", "qs_unknown", res.Token + "x", "qp_" + res.Token[3:]} {
		if _, _, err := e.svc.Sessions.Authenticate(e.ctx, bad); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Errorf("token %q: %v", bad, err)
		}
	}
	// Disabled users lose their sessions and cannot log in.
	e.must(e.st.SetUserDisabled(e.ctx, e.alice.UserID, true))
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, res.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("disabled user session: %v", err)
	}
	if _, err := e.svc.Sessions.Login(e.ctx, "alice", "alice-password", LoginMeta{}); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("disabled user login: %v", err)
	}
	e.must(e.st.SetUserDisabled(e.ctx, e.alice.UserID, false))

	// Logout ends the session; setting a password signs out everything.
	e.must(e.svc.Sessions.Logout(e.ctx, res.Token))
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, res.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("after logout: %v", err)
	}
	res2, err := e.svc.Sessions.Login(e.ctx, "alice", "alice-password", LoginMeta{})
	e.must(err)
	bob := e.user("bob")
	if err := e.svc.Users.SetPassword(e.ctx, bob, e.alice.UserID, "bob-chose-this"); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("non-admin setting another password: %v", err)
	}
	e.must(e.svc.Users.SetPassword(e.ctx, e.alice, e.alice.UserID, "new-alice-password"))
	if _, _, err := e.svc.Sessions.Authenticate(e.ctx, res2.Token); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("session survived password change: %v", err)
	}
	// Agents cannot change passwords.
	agent := e.agent(e.alice, "a", domain.PermRead, e.proj)
	if err := e.svc.Sessions.ChangePassword(e.ctx, agent, "new-alice-password", "agent-password", ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent changing password: %v", err)
	}
}

func TestBindingMatches(t *testing.T) {
	cases := []struct {
		b    domain.Binding
		wc   WorkContext
		want bool
	}{
		{domain.Binding{Type: domain.BindingGitRemote, Pattern: "github.com/org/repo"}, WorkContext{Repo: "git@GitHub.com:org/repo.git"}, true},
		{domain.Binding{Type: domain.BindingGitRemote, Pattern: "github.com/org/repo"}, WorkContext{Repo: "github.com/org/repo2"}, false},
		{domain.Binding{Type: domain.BindingPath, Pattern: "/home/me/work"}, WorkContext{Cwd: "/home/me/work"}, true},
		{domain.Binding{Type: domain.BindingPath, Pattern: "/home/me/work/"}, WorkContext{Cwd: "/home/me/work/a/b"}, true},
		{domain.Binding{Type: domain.BindingPath, Pattern: "/home/me/work"}, WorkContext{Cwd: "/home/me/workshop"}, false},
		{domain.Binding{Type: domain.BindingPath, Pattern: "/home/*/src"}, WorkContext{Cwd: "/home/me/src/x"}, true},
		{domain.Binding{Type: domain.BindingPath, Pattern: "/home/*/src"}, WorkContext{Cwd: "/opt/src"}, false},
		{domain.Binding{Type: domain.BindingPath, Pattern: `C:\work`}, WorkContext{Cwd: `C:\work\proj`}, true},
		{domain.Binding{Type: domain.BindingPath, Pattern: "/x"}, WorkContext{}, false},
	}
	for _, c := range cases {
		if got := BindingMatches(c.b, c.wc); got != c.want {
			t.Errorf("%+v vs %+v: got %v", c.b, c.wc, got)
		}
	}
}

func TestSettingsMapping(t *testing.T) {
	str := func(s string) *string { return &s }
	for _, mode := range []string{ExtractionOn, ExtractionReview, ExtractionOff} {
		ds, err := ProjectSettingsInput{Extraction: str(mode), InjectTrust: str(InjectTrustHuman)}.toDomain()
		if err != nil {
			t.Fatal(err)
		}
		v := SettingsView(ds.Policy(domain.ProjectPersonal))
		if v.Extraction != mode || v.InjectTrust != InjectTrustHuman {
			t.Errorf("%s: %+v", mode, v)
		}
	}
	// Team defaults: review and human-only injection.
	v := SettingsView(domain.ProjectSettings{}.Policy(domain.ProjectTeam))
	if v.Extraction != ExtractionReview || v.InjectTrust != InjectTrustHuman {
		t.Errorf("team defaults: %+v", v)
	}
}

func TestGrantReplaceAndAgentDelete(t *testing.T) {
	e := newEnv(t)
	work, err := e.svc.Projects.Create(e.ctx, e.alice, CreateProjectInput{Name: "work"})
	e.must(err)
	a, err := e.svc.Agents.Create(e.ctx, e.alice, CreateAgentInput{Name: "laptop"})
	e.must(err)
	_, err = e.svc.Grants.Put(e.ctx, e.alice, a.ID, e.proj.ID, domain.PermAll)
	e.must(err)
	views, err := e.svc.Grants.Replace(e.ctx, e.alice, a.ID, []GrantInput{{ProjectID: work.ID, Perms: domain.PermRead}})
	e.must(err)
	if len(views) != 1 || views[0].ProjectID != work.ID || views[0].Perms != domain.PermRead {
		t.Errorf("replace = %+v", views)
	}
	// Atomic: a bad entry leaves the previous set intact.
	if _, err := e.svc.Grants.Replace(e.ctx, e.alice, a.ID, []GrantInput{{ProjectID: e.proj.ID, Perms: domain.PermAll}, {ProjectID: "nope"}}); err == nil {
		t.Error("expected error")
	}
	views, err = e.svc.Grants.List(e.ctx, e.alice, a.ID)
	e.must(err)
	if len(views) != 1 || views[0].ProjectID != work.ID {
		t.Errorf("after failed replace = %+v", views)
	}
	e.must(e.svc.Agents.Delete(e.ctx, e.alice, a.ID))
	if _, err := e.svc.Agents.Get(e.ctx, e.alice, a.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("deleted agent: %v", err)
	}
}

func TestApproveRestoreReview(t *testing.T) {
	e := newEnv(t)
	agent := e.agent(e.alice, "a", domain.PermAll, e.proj)
	m := e.create(e.alice, "first")
	_, err := e.svc.Memories.Update(e.ctx, e.alice, m.ID, UpdateMemoryInput{Content: ptr("second")})
	e.must(err)
	res, err := e.svc.Memories.Restore(e.ctx, agent, m.ID, 1, "the first was right")
	e.must(err)
	if !res.Queued() || res.Review.Op != "restore" {
		t.Fatalf("restore by agent = %+v", res)
	}
	d, err := e.svc.Reviews.Approve(e.ctx, e.alice, res.Review.ID, ApproveInput{})
	e.must(err)
	if d.Memory.Content != "first" || d.Memory.Version != 3 || d.Review.Status != domain.ReviewApproved {
		t.Errorf("approve restore = %+v", d.Memory)
	}
	if _, err := e.svc.Reviews.List(e.ctx, agent, ListReviewsInput{}); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("agent listing reviews: %v", err)
	}
}

func TestResolveWriteTarget(t *testing.T) {
	e := newEnv(t)
	repo, err := e.svc.Projects.Create(e.ctx, e.alice, CreateProjectInput{Name: "repo",
		Bindings: []BindingInput{{Type: domain.BindingGitRemote, Pattern: "github.com/o/r"}}})
	e.must(err)
	dup, err := e.svc.Projects.Create(e.ctx, e.alice, CreateProjectInput{Name: "repo-too",
		Bindings: []BindingInput{{Type: domain.BindingPath, Pattern: "/src/r"}}})
	e.must(err)
	agent := e.agent(e.alice, "a", domain.PermWrite, e.proj, repo, dup)

	tgt, err := e.svc.Projects.ResolveWriteTarget(e.ctx, agent, WorkContext{Repo: "https://github.com/o/r"})
	e.must(err)
	if tgt.Access.Project.ID != repo.ID {
		t.Errorf("by repo: %+v", tgt)
	}
	if _, err := e.svc.Projects.ResolveWriteTarget(e.ctx, agent, WorkContext{Repo: "github.com/o/r", Cwd: "/src/r/x"}); !errors.Is(err, domain.ErrInvalid) ||
		!strings.Contains(err.Error(), "repo-too") {
		t.Errorf("two bindings match: %v", err)
	}
	tgt, err = e.svc.Projects.ResolveWriteTarget(e.ctx, agent, WorkContext{Cwd: "/elsewhere"})
	e.must(err)
	if tgt.Access.Project.ID != e.proj.ID {
		t.Errorf("fallback to global: %+v", tgt)
	}
	// Archived projects are not writable.
	_, err = e.svc.Projects.Archive(e.ctx, e.alice, e.proj.ID, true)
	e.must(err)
	if _, err := e.svc.Projects.ResolveWriteTarget(e.ctx, agent, WorkContext{}); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("no global project left: %v", err)
	}
}
