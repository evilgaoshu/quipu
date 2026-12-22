package service

import (
	"context"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Extraction modes (ProjectSettingsView.Extraction).
const (
	ExtractionOn     = "on"     // extracted memories are stored directly
	ExtractionReview = "review" // extracted memories wait in the review queue
	ExtractionOff    = "off"    // no automatic extraction
)

// Injection trust modes (ProjectSettingsView.InjectTrust).
const (
	InjectTrustAny   = "any"   // agent-written memories are injected too
	InjectTrustHuman = "human" // only human-confirmed memories are auto-injected to others
)

// ProjectSettingsView is the REST shape of a project's effective policy
// (GET/PUT /v1/projects/{id}/settings). It maps onto domain.ProjectSettings.
type ProjectSettingsView struct {
	// InjectBudgetTokens bounds the SessionStart injection.
	InjectBudgetTokens int `json:"inject_budget_tokens"`
	// PromptBudgetTokens bounds each per-prompt injection.
	PromptBudgetTokens int `json:"prompt_budget_tokens"`
	// AutoInjectLimit caps the number of mode=auto memories per injection.
	AutoInjectLimit int `json:"auto_inject_limit"`
	// Extraction is on | review | off.
	Extraction string `json:"extraction"`
	// AgentWriteReview sends explicit agent writes (memory_add) to review.
	AgentWriteReview bool `json:"agent_write_review"`
	// InjectTrust is any | human: the minimum trust for automatic injection
	// into other people's sessions (an agent's own writes are eligible for
	// its owner unless somebody else has changed them).
	InjectTrust string `json:"inject_trust"`
	// Decay is off | flag | demote: what happens to mode=auto memories not
	// used for DecayDays (flag: marked stale; demote: also switched to
	// manual daily, except human-confirmed ones).
	Decay     domain.DecayMode `json:"decay"`
	DecayDays int              `json:"decay_days"`
	// PoisonDefense is review | warn | off: how rule-based poisoning
	// detections on agent writes and extraction are handled (default review).
	PoisonDefense domain.PoisonDefenseMode `json:"poison_defense"`
}

// ProjectSettingsInput is the body of PUT /v1/projects/{id}/settings. It
// replaces the project's overrides: omitted (null) fields revert to the
// default for the project kind.
type ProjectSettingsInput struct {
	InjectBudgetTokens *int    `json:"inject_budget_tokens,omitempty"`
	PromptBudgetTokens *int    `json:"prompt_budget_tokens,omitempty"`
	AutoInjectLimit    *int    `json:"auto_inject_limit,omitempty"`
	Extraction         *string `json:"extraction,omitempty"`
	AgentWriteReview   *bool   `json:"agent_write_review,omitempty"`
	InjectTrust        *string `json:"inject_trust,omitempty"`
	Decay              *string `json:"decay,omitempty"`
	DecayDays          *int    `json:"decay_days,omitempty"`
	PoisonDefense      *string `json:"poison_defense,omitempty"`
}

// SettingsView converts a resolved policy to its REST shape.
func SettingsView(pol domain.Policy) ProjectSettingsView {
	v := ProjectSettingsView{
		InjectBudgetTokens: pol.SessionStartBudget,
		PromptBudgetTokens: pol.PromptBudget,
		AutoInjectLimit:    pol.AutoInjectLimit,
		AgentWriteReview:   pol.AgentWriteReview,
		Extraction:         ExtractionOn,
		InjectTrust:        InjectTrustAny,
		Decay:              pol.Decay,
		DecayDays:          pol.DecayDays,
		PoisonDefense:      pol.PoisonDefense,
	}
	switch {
	case !pol.AutoCapture:
		v.Extraction = ExtractionOff
	case pol.AutoCaptureReview:
		v.Extraction = ExtractionReview
	}
	if pol.InjectMinTrust == domain.TrustHuman {
		v.InjectTrust = InjectTrustHuman
	}
	return v
}

// toDomain converts the input to stored overrides.
func (in ProjectSettingsInput) toDomain() (domain.ProjectSettings, error) {
	var s domain.ProjectSettings
	positive := func(name string, v *int) (int, error) {
		if v == nil {
			return 0, nil
		}
		if *v <= 0 {
			return 0, domain.InvalidFieldf(name, "%s must be > 0", name)
		}
		return *v, nil
	}
	var err error
	if s.SessionStartBudget, err = positive("inject_budget_tokens", in.InjectBudgetTokens); err != nil {
		return s, err
	}
	if s.PromptBudget, err = positive("prompt_budget_tokens", in.PromptBudgetTokens); err != nil {
		return s, err
	}
	if s.AutoInjectLimit, err = positive("auto_inject_limit", in.AutoInjectLimit); err != nil {
		return s, err
	}
	if in.Extraction != nil {
		on, review := true, false
		switch *in.Extraction {
		case ExtractionOn:
		case ExtractionReview:
			review = true
		case ExtractionOff:
			on = false
		default:
			return s, domain.InvalidFieldf("extraction", "extraction %q: want on|review|off", *in.Extraction)
		}
		s.AutoCapture, s.AutoCaptureReview = &on, &review
	}
	if in.AgentWriteReview != nil {
		v := *in.AgentWriteReview
		s.AgentWriteReview = &v
	}
	if in.InjectTrust != nil {
		switch *in.InjectTrust {
		case InjectTrustAny:
			s.InjectMinTrust = domain.TrustAgent
		case InjectTrustHuman:
			s.InjectMinTrust = domain.TrustHuman
		default:
			return s, domain.InvalidFieldf("inject_trust", "inject_trust %q: want any|human", *in.InjectTrust)
		}
	}
	if in.Decay != nil {
		d := domain.DecayMode(*in.Decay)
		if !d.Valid() {
			return s, domain.InvalidFieldf("decay", "decay %q: want off|flag|demote", *in.Decay)
		}
		s.Decay = d
	}
	if s.DecayDays, err = positive("decay_days", in.DecayDays); err != nil {
		return s, err
	}
	if in.PoisonDefense != nil {
		pd := domain.PoisonDefenseMode(*in.PoisonDefense)
		if !pd.Valid() {
			return s, domain.InvalidFieldf("poison_defense", "poison_defense %q: want review|warn|off", *in.PoisonDefense)
		}
		s.PoisonDefense = pd
	}
	return s, s.Validate()
}

// Settings returns a project's effective policy. Any principal that can see
// the project may read it (hooks read it with the agent's key).
func (s *ProjectService) Settings(ctx context.Context, p *domain.Principal, id string) (ProjectSettingsView, error) {
	pol, _, err := s.Policy(ctx, p, id)
	if err != nil {
		return ProjectSettingsView{}, err
	}
	return SettingsView(pol), nil
}

// Policy returns the resolved policy of a project the principal can see,
// together with the project. Injection and extraction code should use this
// (or domain.Project.Settings.Policy) rather than reading raw settings.
func (s *ProjectService) Policy(ctx context.Context, p *domain.Principal, id string) (domain.Policy, *domain.Project, error) {
	pa, err := s.Get(ctx, p, id)
	if err != nil {
		return domain.Policy{}, nil, err
	}
	return pa.Project.Settings.Policy(pa.Project.Kind), pa.Project, nil
}

// PutSettings replaces a project's policy overrides. Requires manage rights.
func (s *ProjectService) PutSettings(ctx context.Context, p *domain.Principal, id string, in ProjectSettingsInput) (ProjectSettingsView, error) {
	ds, err := in.toDomain()
	if err != nil {
		return ProjectSettingsView{}, err
	}
	proj, err := s.mutate(ctx, p, id, "project.settings", func(proj *domain.Project) error {
		proj.Settings = ds
		return nil
	})
	if err != nil {
		return ProjectSettingsView{}, err
	}
	return SettingsView(proj.Settings.Policy(proj.Kind)), nil
}

// Bindings lists a project's bindings.
func (s *ProjectService) Bindings(ctx context.Context, p *domain.Principal, id string) ([]domain.Binding, error) {
	pa, err := s.Get(ctx, p, id)
	if err != nil {
		return nil, err
	}
	if pa.Project.Bindings == nil {
		return []domain.Binding{}, nil
	}
	return pa.Project.Bindings, nil
}
