package domain

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestPermJSONRoundTrip(t *testing.T) {
	for _, p := range []Perm{PermNone, PermRead, PermRead | PermInject, PermAll, PermSessions, PermRead | PermSessions, PermValid} {
		b, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var got Perm
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatal(err)
		}
		if got != p {
			t.Errorf("%v -> %s -> %v", p, b, got)
		}
	}
	if b, _ := json.Marshal(PermNone); string(b) != "[]" {
		t.Errorf("none = %s, want []", b)
	}
	var p Perm
	if err := json.Unmarshal([]byte(`["read","fly"]`), &p); !errors.Is(err, ErrInvalid) {
		t.Errorf("want ErrInvalid, got %v", err)
	}
}

func TestParsePermList(t *testing.T) {
	cases := map[string]Perm{
		"read":                PermRead,
		"read, inject":        PermRead | PermInject,
		"all":                 PermAll,
		"sessions":            PermSessions,
		"all,sessions":        PermValid,
		"":                    PermNone,
		"WRITE,update,delete": PermWrite | PermUpdate | PermDelete,
	}
	for in, want := range cases {
		got, err := ParsePermList(in)
		if err != nil || got != want {
			t.Errorf("%q: got %v, %v; want %v", in, got, err, want)
		}
	}
	if PermAll.Has(PermSessions) {
		t.Error("PermAll must exclude PermSessions")
	}
	if !PermValid.Has(PermAll | PermSessions) {
		t.Error("PermValid must include PermAll and PermSessions")
	}
	if _, err := ParsePermList("read,admin"); err == nil {
		t.Error("expected error")
	}
}

func TestPrincipalPermCapIncludesSessionsOnlyWithoutOAuth(t *testing.T) {
	apiKey := &Principal{Type: ActorAgent, UserID: "u1", AgentID: "a1"}
	if !apiKey.PermCap().Has(PermSessions) || apiKey.PermCap() != PermValid {
		t.Errorf("API key PermCap = %v, want PermValid (%v)", apiKey.PermCap(), PermValid)
	}
	oldOAuth := &Principal{Type: ActorAgent, UserID: "u1", AgentID: "a1", OAuthGrantID: "og1", OAuthScope: PermAll}
	if oldOAuth.PermCap().Has(PermSessions) {
		t.Errorf("OAuth principal without sessions scope must not pass PermSessions: %v", oldOAuth.PermCap())
	}
	withSessions := &Principal{Type: ActorAgent, UserID: "u1", AgentID: "a1", OAuthGrantID: "og2", OAuthScope: PermRead | PermSessions}
	if !withSessions.PermCap().Has(PermRead | PermSessions) {
		t.Errorf("OAuth principal with sessions scope lost it: %v", withSessions.PermCap())
	}
}

func TestNormalizeGitRemote(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Org/Repo.git":           "github.com/Org/Repo",
		"https://github.com/org/repo.git":       "github.com/org/repo",
		"https://user:tok@GitHub.com/org/repo/": "github.com/org/repo",
		"ssh://git@github.com/org/repo":         "github.com/org/repo",
		"ssh://git@host.example:2222/org/repo":  "host.example/org/repo",
		"github.com/org/repo":                   "github.com/org/repo",
	}
	for in, want := range cases {
		if got := NormalizeGitRemote(in); got != want {
			t.Errorf("%q: got %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeContent(t *testing.T) {
	if _, err := NormalizeContent("   "); !errors.Is(err, ErrInvalid) {
		t.Error("empty content should be invalid")
	}
	if _, err := NormalizeContent(strings.Repeat("记", MemoryHardLimit+1)); !errors.Is(err, ErrInvalid) {
		t.Error("over-limit content should be invalid")
	}
	got, err := NormalizeContent(strings.Repeat("记", MemoryHardLimit))
	if err != nil || len([]rune(got)) != MemoryHardLimit {
		t.Errorf("limit counts characters, not bytes: %v", err)
	}
	if ContentHash("Hello   World") != ContentHash("hello world") {
		t.Error("content hash should ignore case and whitespace")
	}
}

func TestPolicyDefaults(t *testing.T) {
	personal := ProjectSettings{}.Policy(ProjectPersonal)
	team := ProjectSettings{}.Policy(ProjectTeam)
	if personal.AutoCaptureReview || personal.InjectMinTrust != TrustAgent || personal.PoisonDefense != PoisonDefenseReview {
		t.Errorf("personal defaults: %+v", personal)
	}
	if !team.AutoCaptureReview || team.InjectMinTrust != TrustHuman || team.PoisonDefense != PoisonDefenseReview {
		t.Errorf("team defaults: %+v", team)
	}
	off := false
	over := ProjectSettings{AutoCaptureReview: &off, InjectMinTrust: TrustAgent, PromptBudget: 100, PoisonDefense: PoisonDefenseWarn}.Policy(ProjectTeam)
	if over.AutoCaptureReview || over.InjectMinTrust != TrustAgent || over.PromptBudget != 100 || over.PoisonDefense != PoisonDefenseWarn {
		t.Errorf("overrides: %+v", over)
	}
	if err := (ProjectSettings{PoisonDefense: "invalid"}).Validate(); err == nil {
		t.Error("expected validation error for invalid poison_defense")
	}
}

func TestTrustAtLeast(t *testing.T) {
	if !TrustAgent.AtLeast(TrustAgent) || !TrustHuman.AtLeast(TrustAgent) || TrustAgent.AtLeast(TrustHuman) {
		t.Error("trust ordering wrong")
	}
}
