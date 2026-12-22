package authz

import (
	"fmt"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// relation describes how the (agent's owning) user relates to the project.
type relation struct {
	name    string
	kind    domain.ProjectKind
	isOwner bool
	role    domain.Role
	// ceiling is written out by hand from design §3.2, independently of
	// RoleCeiling, so the test checks the implementation against the spec.
	ceiling string
}

var relations = []relation{
	{"personal/owner", domain.ProjectPersonal, true, "", "read,inject,write,update,delete,sessions"},
	{"personal/other-user", domain.ProjectPersonal, false, "", ""},
	{"team/owner", domain.ProjectTeam, false, domain.RoleOwner, "read,inject,write,update,delete,sessions"},
	{"team/admin", domain.ProjectTeam, false, domain.RoleAdmin, "read,inject,write,update,delete,sessions"},
	{"team/member", domain.ProjectTeam, false, domain.RoleMember, "read,inject,write,update,sessions"},
	{"team/viewer", domain.ProjectTeam, false, domain.RoleViewer, "read,inject,sessions"},
	{"team/non-member", domain.ProjectTeam, false, "", ""},
	// A personal-project owner flag must not leak into team projects and a
	// team role must not grant anything on a personal project.
	{"team/owner-flag-only", domain.ProjectTeam, true, "", ""},
	{"personal/role-only", domain.ProjectPersonal, false, domain.RoleOwner, ""},
}

func set(s string) map[string]bool {
	out := map[string]bool{}
	for _, p := range strings.Split(s, ",") {
		if p != "" {
			out[p] = true
		}
	}
	return out
}

func names(p domain.Perm) map[string]bool { return set(strings.Join(p.Strings(), ",")) }

func sameSet(a, b map[string]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

func TestRoleCeilingMatchesSpec(t *testing.T) {
	for _, r := range relations {
		in := Input{Principal: domain.ActorUser, ProjectKind: r.kind, IsOwner: r.isOwner, TeamRole: r.role}
		if got := names(Ceiling(in)); !sameSet(got, set(r.ceiling)) {
			t.Errorf("%s: ceiling = %v, want %q", r.name, Ceiling(in), r.ceiling)
		}
	}
	if RoleCeiling("superuser") != domain.PermNone {
		t.Error("unknown role must have no permissions")
	}
}

// TestEffectiveAgentMatrix checks every relation × every grant subset ×
// archived × disabled flags, and every individual permission bit.
func TestEffectiveAgentMatrix(t *testing.T) {
	for _, r := range relations {
		ceiling := set(r.ceiling)
		for grant := domain.Perm(0); grant <= domain.PermValid; grant++ {
			for _, hasGrant := range []bool{true, false} {
				if !hasGrant && grant != 0 {
					continue
				}
				for _, archived := range []bool{false, true} {
					for _, userDisabled := range []bool{false, true} {
						for _, agentDisabled := range []bool{false, true} {
							in := Input{
								Principal:       domain.ActorAgent,
								ProjectKind:     r.kind,
								ProjectArchived: archived,
								IsOwner:         r.isOwner,
								TeamRole:        r.role,
								UserDisabled:    userDisabled,
								AgentDisabled:   agentDisabled,
								Grant:           grant,
								HasGrant:        hasGrant,
							}
							got := Effective(in)
							name := fmt.Sprintf("%s grant=%v(has=%v) archived=%v userDisabled=%v agentDisabled=%v",
								r.name, grant, hasGrant, archived, userDisabled, agentDisabled)
							grantNames := names(grant)
							for _, bit := range domain.AllPerms {
								bitName := bit.String()
								want := hasGrant && !userDisabled && !agentDisabled &&
									grantNames[bitName] && ceiling[bitName] &&
									(!archived || bitName == "read")
								if got.Has(bit) != want {
									t.Fatalf("%s: %s allowed=%v, want %v (effective=%v)", name, bitName, got.Has(bit), want, got)
								}
							}
							if got&^domain.PermValid != 0 {
								t.Fatalf("%s: unknown bits set: %b", name, got)
							}
						}
					}
				}
			}
		}
	}
}

// TestEffectiveUserMatrix: users get their role ceiling, without grants.
func TestEffectiveUserMatrix(t *testing.T) {
	for _, r := range relations {
		for _, archived := range []bool{false, true} {
			for _, disabled := range []bool{false, true} {
				// A grant on a user principal must be ignored.
				in := Input{Principal: domain.ActorUser, ProjectKind: r.kind, ProjectArchived: archived,
					IsOwner: r.isOwner, TeamRole: r.role, UserDisabled: disabled, Grant: domain.PermNone, HasGrant: true}
				want := set(r.ceiling)
				if disabled {
					want = set("")
				}
				if archived {
					if want["read"] {
						want = set("read")
					} else {
						want = set("")
					}
				}
				if got := names(Effective(in)); !sameSet(got, want) {
					t.Errorf("%s archived=%v disabled=%v: got %v want %v", r.name, archived, disabled, Effective(in), want)
				}
			}
		}
	}
}

// Representative rows, written out explicitly as documentation.
func TestEffectiveExamples(t *testing.T) {
	p := func(s string) domain.Perm {
		v, err := domain.ParsePermList(s)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	cases := []struct {
		name string
		in   Input
		want string
	}{
		{"owner agent with read+inject on personal",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true, Grant: p("read,inject"), HasGrant: true},
			"read,inject"},
		{"owner agent with all on personal excludes sessions",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true, Grant: domain.PermAll, HasGrant: true},
			"read,inject,write,update,delete"},
		{"owner agent with read+sessions on personal",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true, Grant: p("read,sessions"), HasGrant: true},
			"read,sessions"},
		{"agent of another user cannot use a grant on a personal project",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: false, Grant: domain.PermAll, HasGrant: true},
			""},
		{"viewer's agent with all is capped to read+inject",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectTeam, TeamRole: domain.RoleViewer, Grant: domain.PermAll, HasGrant: true},
			"read,inject"},
		{"viewer's agent with read+sessions keeps sessions",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectTeam, TeamRole: domain.RoleViewer, Grant: p("read,write,sessions"), HasGrant: true},
			"read,sessions"},
		{"member's agent cannot delete but can hold sessions",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectTeam, TeamRole: domain.RoleMember, Grant: p("write,delete,sessions"), HasGrant: true},
			"write,sessions"},
		{"admin's agent gets exactly its grant",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectTeam, TeamRole: domain.RoleAdmin, Grant: p("read,delete"), HasGrant: true},
			"read,delete"},
		{"removed member's agent loses access despite grant",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectTeam, TeamRole: "", Grant: domain.PermAll, HasGrant: true},
			""},
		{"no grant row means no access even for the owner",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true},
			""},
		{"archived project is read-only",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true, ProjectArchived: true, Grant: domain.PermValid, HasGrant: true},
			"read"},
		{"archived project without read grant",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true, ProjectArchived: true, Grant: p("inject,write"), HasGrant: true},
			""},
		{"disabled agent",
			Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true, AgentDisabled: true, Grant: domain.PermAll, HasGrant: true},
			""},
		{"system principal",
			Input{Principal: domain.ActorSystem, ProjectKind: domain.ProjectTeam},
			"read,inject,write,update,delete,sessions"},
		{"unknown principal type",
			Input{Principal: "robot", ProjectKind: domain.ProjectPersonal, IsOwner: true, Grant: domain.PermAll, HasGrant: true},
			""},
		{"unknown project kind",
			Input{Principal: domain.ActorUser, ProjectKind: "shared", IsOwner: true, TeamRole: domain.RoleOwner},
			""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Effective(c.in); got != p(c.want) {
				t.Errorf("got %v, want %q", got, c.want)
			}
		})
	}
}

func TestCanManage(t *testing.T) {
	for _, r := range relations {
		for _, typ := range []domain.ActorType{domain.ActorUser, domain.ActorAgent} {
			in := Input{Principal: typ, ProjectKind: r.kind, IsOwner: r.isOwner, TeamRole: r.role}
			want := typ == domain.ActorUser && (r.name == "personal/owner" || r.name == "team/owner" || r.name == "team/admin")
			if got := CanManage(in); got != want {
				t.Errorf("%s as %s: CanManage = %v, want %v", r.name, typ, got, want)
			}
		}
	}
	if CanManage(Input{Principal: domain.ActorUser, ProjectKind: domain.ProjectPersonal, IsOwner: true, UserDisabled: true}) {
		t.Error("disabled user must not manage")
	}
	if !CanManage(Input{Principal: domain.ActorSystem}) {
		t.Error("system manages everything")
	}
}

func TestCanBeGranted(t *testing.T) {
	for _, r := range relations {
		in := Input{Principal: domain.ActorAgent, ProjectKind: r.kind, IsOwner: r.isOwner, TeamRole: r.role}
		if got, want := CanBeGranted(in), r.ceiling != ""; got != want {
			t.Errorf("%s: CanBeGranted = %v, want %v", r.name, got, want)
		}
	}
}

func TestCanReadSessionOwner(t *testing.T) {
	cases := []struct {
		name string
		p    *domain.Principal
		want bool
	}{
		{"nil principal", nil, false},
		{"system", domain.SystemPrincipal(), true},
		{"owning user", &domain.Principal{Type: domain.ActorUser, UserID: "u1"}, true},
		{"other user", &domain.Principal{Type: domain.ActorUser, UserID: "u2"}, false},
		{"other admin user", &domain.Principal{Type: domain.ActorUser, UserID: "u2", IsAdmin: true}, false},
		{"same agent", &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a1"}, true},
		{"sibling agent of same user", &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"}, false},
		{"agent of another user", &domain.Principal{Type: domain.ActorAgent, UserID: "u2", AgentID: "a3"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanReadSessionOwner(tc.p, "a1", "u1"); got != tc.want {
				t.Errorf("CanReadSessionOwner = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCanReadSessionSummary(t *testing.T) {
	cases := []struct {
		name string
		in   SessionSummaryInput
		want bool
	}{
		{
			name: "nil principal denied",
			in:   SessionSummaryInput{SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1"},
			want: false,
		},
		{
			name: "system allowed",
			in:   SessionSummaryInput{Principal: domain.SystemPrincipal(), SessionAgentID: "a1", SessionOwnerUserID: "u1"},
			want: true,
		},
		{
			name: "owner user reads own agent session in project",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorUser, UserID: "u1"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1"},
			want: true,
		},
		{
			name: "owner user reads own agent session without project",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorUser, UserID: "u1"}, SessionAgentID: "a1", SessionOwnerUserID: "u1"},
			want: true,
		},
		{
			name: "disabled owner user denied",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorUser, UserID: "u1"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1", UserDisabled: true},
			want: false,
		},
		{
			name: "agent reads own session in project without sessions perm",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a1"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1", ProjectPerms: domain.PermNone},
			want: true,
		},
		{
			name: "agent reads own session without project",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a1"}, SessionAgentID: "a1", SessionOwnerUserID: "u1"},
			want: true,
		},
		{
			name: "sibling agent with read and sessions on same project allowed",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1", ProjectPerms: domain.PermRead | domain.PermSessions},
			want: true,
		},
		{
			name: "sibling agent with only PermAll (no sessions) denied",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1", ProjectPerms: domain.PermAll},
			want: false,
		},
		{
			name: "sibling agent with only sessions (no read) denied",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1", ProjectPerms: domain.PermSessions},
			want: false,
		},
		{
			name: "sibling agent on different project (no perms on session project) denied",
			in: SessionSummaryInput{
				Principal:          &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"},
				SessionAgentID:     "a1",
				SessionOwnerUserID: "u1",
				SessionProjectID:   "p2",
				ProjectPerms:       Effective(Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true, Grant: domain.PermRead, HasGrant: true}),
			},
			want: false,
		},
		{
			name: "sibling agent on archived project denied even with read and sessions grant",
			in: SessionSummaryInput{
				Principal:          &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"},
				SessionAgentID:     "a1",
				SessionOwnerUserID: "u1",
				SessionProjectID:   "p1",
				ProjectPerms:       Effective(Input{Principal: domain.ActorAgent, ProjectKind: domain.ProjectPersonal, IsOwner: true, ProjectArchived: true, Grant: domain.PermRead | domain.PermSessions, HasGrant: true}),
			},
			want: false,
		},
		{
			name: "sibling agent on unbound session denied even with read and sessions",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "", ProjectPerms: domain.PermRead | domain.PermSessions},
			want: false,
		},
		{
			name: "other user denied even as admin",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorUser, UserID: "u2", IsAdmin: true}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1"},
			want: false,
		},
		{
			name: "other user's agent denied even with admin owner and read+sessions on team project",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u2", IsAdmin: true, AgentID: "a3"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "team-p1", ProjectPerms: domain.PermValid},
			want: false,
		},
		{
			name: "oauth token missing sessions scope denied even if ProjectPerms uncapped",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2", OAuthGrantID: "og1", OAuthScope: domain.PermRead}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1", ProjectPerms: domain.PermRead | domain.PermSessions},
			want: false,
		},
		{
			name: "disabled agent denied for own session",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a1"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1", AgentDisabled: true},
			want: false,
		},
		{
			name: "disabled user denied for agent session",
			in:   SessionSummaryInput{Principal: &domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"}, SessionAgentID: "a1", SessionOwnerUserID: "u1", SessionProjectID: "p1", ProjectPerms: domain.PermRead | domain.PermSessions, UserDisabled: true},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := CanReadSessionSummary(tc.in); got != tc.want {
				t.Errorf("CanReadSessionSummary = %v, want %v", got, tc.want)
			}
		})
	}
	// Raw transcript visibility must remain unaffected by PermSessions.
	if CanReadSessionOwner(&domain.Principal{Type: domain.ActorAgent, UserID: "u1", AgentID: "a2"}, "a1", "u1") {
		t.Error("CanReadSessionOwner must still deny sibling agents")
	}
}
