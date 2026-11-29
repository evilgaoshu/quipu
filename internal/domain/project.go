package domain

import (
	"strings"
	"time"
)

// ProjectKind distinguishes personal and team projects.
type ProjectKind string

// Project kinds.
const (
	ProjectPersonal ProjectKind = "personal"
	ProjectTeam     ProjectKind = "team"
)

// Project is a memory container.
type Project struct {
	ID          string          `json:"id"`
	Kind        ProjectKind     `json:"kind"`
	OwnerUserID string          `json:"owner_user_id,omitempty"` // personal projects
	TeamID      string          `json:"team_id,omitempty"`       // team projects
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Settings    ProjectSettings `json:"settings"`
	Bindings    []Binding       `json:"bindings"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
	ArchivedAt  *time.Time      `json:"archived_at,omitempty"`
}

// Archived reports whether the project is archived.
func (p *Project) Archived() bool { return p.ArchivedAt != nil }

// ProjectSettings holds per-project policy overrides. Zero values mean "use the
// default for this project kind"; see Policy.
//
// Add new settings here (with omitempty) and resolve their defaults in Policy.
type ProjectSettings struct {
	// AutoCapture enables automatic extraction from sessions (default on).
	AutoCapture        *bool `json:"auto_capture,omitempty"`
	AutoCaptureReview  *bool `json:"auto_capture_review,omitempty"`
	AgentWriteReview   *bool `json:"agent_write_review,omitempty"`
	InjectMinTrust     Trust `json:"inject_min_trust,omitempty"`
	SessionStartBudget int   `json:"session_start_budget,omitempty"` // tokens
	PromptBudget       int   `json:"prompt_budget,omitempty"`        // tokens
	// AutoInjectLimit caps how many mode=auto memories one injection may add.
	AutoInjectLimit int `json:"auto_inject_limit,omitempty"`
}

// Policy is the fully resolved project policy (design §3.3, §8.2).
type Policy struct {
	AutoCapture        bool  `json:"auto_capture"`
	AutoCaptureReview  bool  `json:"auto_capture_review"`
	AgentWriteReview   bool  `json:"agent_write_review"`
	InjectMinTrust     Trust `json:"inject_min_trust"`
	SessionStartBudget int   `json:"session_start_budget"`
	PromptBudget       int   `json:"prompt_budget"`
	AutoInjectLimit    int   `json:"auto_inject_limit"`
}

// Limits for project settings.
const (
	MaxInjectBudget     = 100000 // tokens
	MaxAutoInjectLimit  = 100
	DefaultAutoInject   = 8
	DefaultStartBudget  = 1500
	DefaultPromptBudget = 800
)

// Policy resolves settings against the defaults for kind. Team projects
// default to the cautious policy of design §3.3: extracted memories and
// explicit agent writes go to review, and only human-confirmed memories are
// injected automatically.
func (s ProjectSettings) Policy(kind ProjectKind) Policy {
	p := Policy{
		AutoCapture:        true,
		AutoCaptureReview:  kind == ProjectTeam,
		AgentWriteReview:   kind == ProjectTeam,
		InjectMinTrust:     TrustAgent,
		SessionStartBudget: DefaultStartBudget,
		PromptBudget:       DefaultPromptBudget,
		AutoInjectLimit:    DefaultAutoInject,
	}
	if kind == ProjectTeam {
		p.InjectMinTrust = TrustHuman
	}
	if s.AutoCapture != nil {
		p.AutoCapture = *s.AutoCapture
	}
	if s.AutoCaptureReview != nil {
		p.AutoCaptureReview = *s.AutoCaptureReview
	}
	if s.AgentWriteReview != nil {
		p.AgentWriteReview = *s.AgentWriteReview
	}
	if s.InjectMinTrust != "" {
		p.InjectMinTrust = s.InjectMinTrust
	}
	if s.SessionStartBudget > 0 {
		p.SessionStartBudget = s.SessionStartBudget
	}
	if s.PromptBudget > 0 {
		p.PromptBudget = s.PromptBudget
	}
	if s.AutoInjectLimit > 0 {
		p.AutoInjectLimit = s.AutoInjectLimit
	}
	return p
}

// Injectable reports whether automatic injection (hooks) may use memory m
// under this policy: it must be active and not mode=manual, and its trust
// must reach InjectMinTrust unless ownWrite is true, i.e. it was written by
// an agent of the user the injection is for (design §3.3). Permission
// (inject) and scope matching are checked separately.
func (p Policy) Injectable(m *Memory, ownWrite bool) bool {
	if m == nil || m.Status != StatusActive || m.Mode == ModeManual {
		return false
	}
	return ownWrite || m.Trust.AtLeast(p.InjectMinTrust)
}

// Validate checks the settings.
func (s ProjectSettings) Validate() error {
	if s.InjectMinTrust != "" && !s.InjectMinTrust.Valid() {
		return InvalidFieldf("inject_trust", "inject_min_trust %q: want human|agent", s.InjectMinTrust)
	}
	if s.SessionStartBudget < 0 || s.PromptBudget < 0 || s.SessionStartBudget > MaxInjectBudget || s.PromptBudget > MaxInjectBudget {
		return Invalidf("budgets must be between 0 and %d tokens", MaxInjectBudget)
	}
	if s.AutoInjectLimit < 0 || s.AutoInjectLimit > MaxAutoInjectLimit {
		return Invalidf("auto_inject_limit must be between 0 and %d", MaxAutoInjectLimit)
	}
	return nil
}

// BindingType is the kind of project binding.
type BindingType string

// Binding types.
const (
	BindingGitRemote BindingType = "git_remote"
	BindingPath      BindingType = "path"
)

// Binding ties a project to a repository or path for injection. A project
// without bindings is global.
type Binding struct {
	ID        string      `json:"id"`
	ProjectID string      `json:"project_id"`
	Type      BindingType `json:"type"`
	Pattern   string      `json:"pattern"`
	CreatedAt time.Time   `json:"created_at"`
}

// NormalizeBinding validates and normalises a binding pattern.
func NormalizeBinding(t BindingType, pattern string) (string, error) {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return "", Invalidf("binding pattern must not be empty")
	}
	switch t {
	case BindingGitRemote:
		return NormalizeGitRemote(pattern), nil
	case BindingPath:
		return pattern, nil
	default:
		return "", Invalidf("binding type %q: want git_remote|path", t)
	}
}

// NormalizeGitRemote turns the many spellings of a git remote into host/path:
//
//	git@github.com:org/repo.git      -> github.com/org/repo
//	https://github.com/org/repo.git  -> github.com/org/repo
//	ssh://git@github.com/org/repo    -> github.com/org/repo
func NormalizeGitRemote(remote string) string {
	r := strings.TrimSpace(remote)
	for _, p := range []string{"https://", "http://", "ssh://", "git://", "git+ssh://"} {
		if strings.HasPrefix(strings.ToLower(r), p) {
			r = r[len(p):]
			break
		}
	}
	if at := strings.Index(r, "@"); at >= 0 && (!strings.Contains(r, "/") || at < strings.Index(r, "/")) {
		r = r[at+1:]
	}
	// scp-like syntax host:org/repo
	if colon := strings.Index(r, ":"); colon >= 0 {
		slash := strings.Index(r, "/")
		if slash < 0 || colon < slash {
			rest := r[colon+1:]
			// drop a numeric port (host:22/org/repo)
			if i := strings.Index(rest, "/"); i > 0 && isDigits(rest[:i]) {
				rest = rest[i+1:]
			}
			r = r[:colon] + "/" + rest
		}
	}
	r = strings.TrimSuffix(strings.TrimRight(r, "/"), ".git")
	if i := strings.Index(r, "/"); i >= 0 {
		r = strings.ToLower(r[:i]) + r[i:]
	} else {
		r = strings.ToLower(r)
	}
	return r
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
