// Package inject chooses the memories injected into a harness session
// (design §8.2) and renders them:
//
//   - at session start: every pinned memory of the session's injectable
//     projects whose scope matches, then mode=auto memories ranked by the
//     session context (repository, branch, directory), within the
//     project's inject_budget_tokens and auto_inject_limit;
//   - at each prompt: mode=auto memories retrieved with the prompt text,
//     above a relevance threshold, not injected before in this session,
//     within prompt_budget_tokens.
//
// manual memories are never injected. A project is injectable when the
// agent has the inject permission and the project is global (no bindings)
// or bound to the session's repository or directory. With inject_trust =
// human only human-confirmed memories are injected, except memories the
// session owner's own agents wrote and nobody else has ever changed (see
// ownwrite.go). Every injection is written to
// injection_log with the per-memory token cost and ranking signals, and
// bumps use_count / last_used_at.
package inject

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
	"github.com/evilgaoshu/quipu/internal/tokens"
)

// Injection log events.
const (
	EventSessionStart = "session-start"
	EventPrompt       = "prompt"
)

// Engine selects and renders injections.
type Engine struct {
	st     *store.Store
	az     *authz.Authorizer
	search *search.Engine
	cfg    config.InjectConfig
	log    *slog.Logger
	now    func() time.Time
}

// New returns an Engine. search may be nil (keyword candidates only).
func New(st *store.Store, az *authz.Authorizer, se *search.Engine, cfg config.InjectConfig, log *slog.Logger) *Engine {
	if log == nil {
		log = slog.Default()
	}
	return &Engine{st: st, az: az, search: se, cfg: cfg, log: log.With("component", "inject"), now: domain.Now}
}

// Item is one injected memory with its accounting.
type Item struct {
	MemoryID  string         `json:"id"`
	ProjectID string         `json:"project_id"`
	Mode      string         `json:"mode"`
	Tokens    int            `json:"tokens"`
	Score     float64        `json:"score"`
	Reason    string         `json:"reason"`
	Signals   map[string]any `json:"signals,omitempty"`
}

// Result is an injection. Text is empty when nothing is injected.
type Result struct {
	Text   string `json:"text"`
	Items  []Item `json:"items"`
	Tokens int    `json:"tokens"`
	Budget int    `json:"budget"`
	// Skipped counts candidates dropped by the budget or the limit.
	Skipped int `json:"skipped"`
	// PinnedOverBudget counts pinned memories that did not fit (the Web UI
	// warns so the user can trim them).
	PinnedOverBudget int    `json:"pinned_over_budget,omitempty"`
	Mode             string `json:"mode,omitempty"` // retrieval mode for prompts
	LogID            string `json:"log_id,omitempty"`
	// Dropped lists the candidates that did not fit (at most MaxDropped),
	// with why: budget, limit, char_cap, or in_rules_file.
	Dropped []Dropped `json:"dropped,omitempty"`
	// ExcludedByRules counts eligible memories skipped because they are
	// already present in the repository's synced rule files (CLAUDE.md,
	// AGENTS.md, etc.).
	ExcludedByRules int `json:"excluded_by_rules,omitempty"`
	// MinScore is the vector similarity threshold of prompt injections
	// ([inject] min_score) at the time of the injection.
	MinScore float64 `json:"min_score,omitempty"`
}

// Dropped is a candidate left out of an injection.
type Dropped struct {
	MemoryID string  `json:"id"`
	Mode     string  `json:"mode"`
	Tokens   int     `json:"tokens"`
	Score    float64 `json:"score"`
	// Reason is budget (token budget), limit (auto_inject_limit),
	// char_cap ([inject] max_chars), or in_rules_file (already present in
	// a repository rule file managed block).
	Reason string `json:"reason"`
}

// Reasons a candidate was dropped.
const (
	DropBudget      = "budget"
	DropLimit       = "limit"
	DropCharCap     = "char_cap"
	DropInRulesFile = "in_rules_file"
)

// MaxDropped bounds Result.Dropped.
const MaxDropped = 20

const maxRuleMemoryIDs = 500

// Option configures a SessionStart or Prompt injection call.
type Option func(*callOpts)

type callOpts struct {
	ruleIDs map[string]bool
}

// WithRuleMemoryIDs excludes memories already present in repository rule
// files (CLAUDE.md, AGENTS.md, etc.) from injection and records them in the
// injection log with reason "in_rules_file".
func WithRuleMemoryIDs(ids []string) Option {
	return func(o *callOpts) {
		if len(ids) == 0 {
			return
		}
		if o.ruleIDs == nil {
			o.ruleIDs = make(map[string]bool, min(len(ids), maxRuleMemoryIDs))
		}
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			o.ruleIDs[id] = true
			if len(o.ruleIDs) >= maxRuleMemoryIDs {
				break
			}
		}
	}
}

func applyOptions(opts []Option) callOpts {
	var o callOpts
	for _, fn := range opts {
		if fn != nil {
			fn(&o)
		}
	}
	return o
}

// sessionScope is everything known about where the session runs.
type sessionScope struct {
	wc   service.WorkContext
	root string
	// projects that may be injected, by id, with how they matched.
	projects map[string]*projectInfo
	// ownAgents are the agents of the session owner.
	ownAgents map[string]bool
	// ownerHeld marks the memories resolveOwnWrites found that nobody
	// outside the owner's side has changed.
	ownerHeld map[string]bool
	userID    string
	primary   *projectInfo
}

type projectInfo struct {
	project *domain.Project
	policy  domain.Policy
	bound   bool // matched by a binding (not merely global)
}

func (e *Engine) scope(ctx context.Context, p *domain.Principal, sess *store.HarnessSession) (*sessionScope, error) {
	sc := &sessionScope{
		wc:        service.WorkContext{Repo: sess.Repo, Cwd: sess.Cwd},
		projects:  map[string]*projectInfo{},
		ownAgents: map[string]bool{},
		ownerHeld: map[string]bool{},
		userID:    p.UserID,
	}
	if r, ok := sess.Meta["root"].(string); ok {
		sc.root = r
	}
	acc, err := e.az.Accessible(ctx, p, domain.PermInject)
	if err != nil {
		return nil, err
	}
	for _, pa := range acc {
		pr := pa.Project
		if pr.Archived() {
			continue
		}
		info := &projectInfo{project: pr, policy: pr.Settings.Policy(pr.Kind)}
		if len(pr.Bindings) > 0 {
			for _, b := range pr.Bindings {
				if service.BindingMatches(b, sc.wc) {
					info.bound = true
					break
				}
			}
			if !info.bound {
				continue
			}
		}
		sc.projects[pr.ID] = info
	}
	// Primary project (budgets): the session's bound project if
	// injectable, else a binding-matched one, else the personal one.
	if pi := sc.projects[sess.ProjectID]; pi != nil {
		sc.primary = pi
	}
	if sc.primary == nil {
		for _, pi := range sc.sortedProjects() {
			if pi.bound {
				sc.primary = pi
				break
			}
		}
	}
	if sc.primary == nil {
		if pi := sc.projects[sess.PersonalProjectID]; pi != nil {
			sc.primary = pi
		}
	}
	if sc.primary == nil {
		if ps := sc.sortedProjects(); len(ps) > 0 {
			sc.primary = ps[0]
		}
	}
	agents, err := e.st.ListAgents(ctx, p.UserID)
	if err != nil {
		return nil, err
	}
	for _, a := range agents {
		sc.ownAgents[a.ID] = true
	}
	return sc, nil
}

// sortedProjects: bound projects first, then by name (stable output).
func (sc *sessionScope) sortedProjects() []*projectInfo {
	out := make([]*projectInfo, 0, len(sc.projects))
	for _, pi := range sc.projects {
		out = append(out, pi)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].bound != out[j].bound {
			return out[i].bound
		}
		return out[i].project.Name < out[j].project.Name
	})
	return out
}

func (sc *sessionScope) ids() []string {
	out := make([]string, 0, len(sc.projects))
	for _, pi := range sc.sortedProjects() {
		out = append(out, pi.project.ID)
	}
	return out
}

// entryMeta builds the provenance context rendered for m. Team projects
// always carry project name and scope=team so the model can distinguish
// shared memories from personal ones.
func (sc *sessionScope) entryMeta(m *domain.Memory) entryMeta {
	em := entryMeta{OwnWrite: sc.isOwnWrite(m)}
	if pi := sc.projects[m.ProjectID]; pi != nil {
		em.ProjectKind = pi.project.Kind
		if pi.project.Kind == domain.ProjectTeam || len(sc.projects) > 1 {
			em.ProjectName = pi.project.Name
		}
	}
	return em
}

// eligible applies mode, status, trust and scope rules. resolveOwnWrites
// must have seen m first.
func (sc *sessionScope) eligible(m *domain.Memory) (bool, string) {
	if ok, why := sc.injectable(m); !ok {
		return false, why
	}
	if !m.Trust.AtLeast(sc.projects[m.ProjectID].policy.InjectMinTrust) && !sc.isOwnWrite(m) {
		return false, "below inject_trust"
	}
	return true, ""
}

// injectable applies every rule of eligible except trust.
func (sc *sessionScope) injectable(m *domain.Memory) (bool, string) {
	pi := sc.projects[m.ProjectID]
	if pi == nil {
		return false, "project not injectable"
	}
	if m.Status != domain.StatusActive {
		return false, "not active"
	}
	if m.Mode == domain.ModeManual {
		return false, "manual"
	}
	if len(m.SupersededBy) > 0 {
		return false, "superseded"
	}
	if m.ExpiresAt != nil && !m.ExpiresAt.After(domain.Now()) {
		return false, "expired"
	}
	if !scopeMatches(m.Scope, sc.wc.Repo, sc.wc.Cwd, sc.root) {
		return false, "scope"
	}
	return true, ""
}

// scopeMatches: repos must include the session's repository; path globs
// (repository-relative) must overlap the working directory. Tags do not
// restrict injection.
func scopeMatches(s domain.Scope, repo, cwd, root string) bool {
	if len(s.Repos) > 0 {
		if repo == "" {
			return false
		}
		nr := domain.NormalizeGitRemote(repo)
		ok := false
		for _, r := range s.Repos {
			if strings.EqualFold(r, nr) {
				ok = true
				break
			}
		}
		if !ok {
			return false
		}
	}
	if len(s.Paths) > 0 && root != "" && cwd != "" {
		rel, err := filepath.Rel(root, cwd)
		if err != nil || strings.HasPrefix(rel, "..") {
			return true
		}
		rel = filepath.ToSlash(rel)
		for _, g := range s.Paths {
			if pathOverlaps(strings.TrimPrefix(filepath.ToSlash(g), "./"), rel) {
				return true
			}
		}
		return false
	}
	return true
}

// pathOverlaps reports whether the directory rel ("." = repository root)
// contains files the glob can match, or lies inside them.
func pathOverlaps(glob, rel string) bool {
	if rel == "." || rel == "" {
		return true
	}
	if ok, _ := path.Match(glob, rel); ok {
		return true
	}
	base := glob
	if i := strings.IndexAny(base, "*?["); i >= 0 {
		base = base[:i]
	}
	base = strings.TrimSuffix(base, "/")
	if base == "" {
		return true
	}
	return rel == base || strings.HasPrefix(rel, base+"/") || strings.HasPrefix(base, rel+"/")
}

type candidate struct {
	m       *domain.Memory
	score   float64
	reason  string
	signals map[string]any
}

// SessionStart computes the session-start injection and logs it.
func (e *Engine) SessionStart(ctx context.Context, p *domain.Principal, sess *store.HarnessSession, opts ...Option) (*Result, error) {
	co := applyOptions(opts)
	sc, err := e.scope(ctx, p, sess)
	if err != nil {
		return nil, err
	}
	res := &Result{Items: []Item{}}
	if sc.primary == nil {
		return res, nil
	}
	mems, err := e.st.ListMemories(ctx, store.MemoryFilter{
		ProjectIDs: sc.ids(), Statuses: []domain.MemoryStatus{domain.StatusActive},
		Modes: []domain.MemoryMode{domain.ModePinned, domain.ModeAuto}, Limit: 500, ExcludeSuperseded: true,
	})
	if err != nil {
		return nil, err
	}
	// Only memories that could be injected have their history read.
	mems = slices.DeleteFunc(mems, func(m *domain.Memory) bool {
		ok, _ := sc.injectable(m)
		return !ok
	})
	if err := e.resolveOwnWrites(ctx, sc, mems); err != nil {
		return nil, err
	}
	ctxHits := e.contextHits(ctx, sc, sess)
	var pinned, auto []candidate
	var ruleExcluded []*domain.Memory
	now := e.now()
	for _, m := range mems {
		if ok, _ := sc.eligible(m); !ok {
			continue
		}
		if co.ruleIDs[m.ID] {
			ruleExcluded = append(ruleExcluded, m)
			continue
		}
		pi := sc.projects[m.ProjectID]
		if m.Mode == domain.ModePinned {
			pinned = append(pinned, candidate{m: m, reason: "pinned", signals: map[string]any{"bound_project": pi.bound}})
			continue
		}
		c := candidate{m: m, signals: map[string]any{}}
		var reasons []string
		if len(m.Scope.Repos) > 0 {
			c.score += 1.0
			c.signals["scope_repo"] = true
			reasons = append(reasons, "scoped to this repository")
		}
		if pi.bound {
			c.score += 0.5
			c.signals["bound_project"] = true
			reasons = append(reasons, "project bound to this repository")
		}
		if sess.Repo != "" && strings.EqualFold(m.Source.Repo, sess.Repo) {
			c.score += 0.3
			c.signals["source_repo"] = true
			reasons = append(reasons, "learned in this repository")
		}
		if r, ok := ctxHits[m.ID]; ok {
			c.score += 0.8 / float64(r)
			c.signals["context_rank"] = r
			reasons = append(reasons, "matches session context")
		}
		if m.Trust == domain.TrustHuman {
			c.score += 0.2
			c.signals["human"] = true
		}
		if m.UseCount > 0 {
			u := math.Min(1, math.Log1p(float64(m.UseCount))/math.Log1p(20))
			c.score += 0.3 * u
			c.signals["use_count"] = m.UseCount
		}
		age := now.Sub(m.UpdatedAt).Hours() / 24
		c.score += 0.3 * math.Exp(-age/30)
		if len(reasons) == 0 {
			reasons = append(reasons, "recent / frequently used")
		}
		c.reason = strings.Join(reasons, ", ")
		c.signals["score"] = round(c.score)
		auto = append(auto, c)
	}
	// Pinned: bound projects first, then oldest first (stable rules).
	sort.SliceStable(pinned, func(i, j int) bool {
		bi, bj := sc.projects[pinned[i].m.ProjectID].bound, sc.projects[pinned[j].m.ProjectID].bound
		if bi != bj {
			return bi
		}
		return pinned[i].m.CreatedAt.Before(pinned[j].m.CreatedAt)
	})
	sort.SliceStable(auto, func(i, j int) bool { return auto[i].score > auto[j].score })

	budget := sc.primary.policy.SessionStartBudget
	limit := sc.primary.policy.AutoInjectLimit
	e.fill(res, EventSessionStart, sc, pinned, auto, budget, limit)
	if len(ruleExcluded) > 0 {
		sort.Slice(ruleExcluded, func(i, j int) bool { return ruleExcluded[i].ID < ruleExcluded[j].ID })
		res.ExcludedByRules += len(ruleExcluded)
		for _, m := range ruleExcluded {
			if len(res.Dropped) >= MaxDropped {
				break
			}
			t := tokens.Estimate(entryLine(m, sc.entryMeta(m)))
			res.Dropped = append(res.Dropped, Dropped{MemoryID: m.ID, Mode: string(m.Mode), Tokens: t, Reason: DropInRulesFile})
		}
	}
	if err := e.record(ctx, p, sess, EventSessionStart, "", res); err != nil {
		return nil, err
	}
	return res, nil
}

// contextHits searches with the session context (repository name, branch,
// directory) and returns memory id -> rank (1-based). Failures are logged
// and ignored: structural signals still rank the candidates.
func (e *Engine) contextHits(ctx context.Context, sc *sessionScope, sess *store.HarnessSession) map[string]int {
	out := map[string]int{}
	if e.search == nil {
		return out
	}
	var terms []string
	if sess.Repo != "" {
		terms = append(terms, path.Base(sess.Repo))
	}
	if b := sess.Branch; b != "" && b != "main" && b != "master" && !strings.HasPrefix(b, "worktree-") {
		terms = append(terms, strings.NewReplacer("/", " ", "-", " ", "_", " ").Replace(b))
	}
	if sess.Cwd != "" {
		if base := filepath.Base(sess.Cwd); len(terms) == 0 || !strings.EqualFold(base, terms[0]) {
			terms = append(terms, base)
		}
	}
	q := strings.TrimSpace(strings.Join(terms, " "))
	if q == "" {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, e.promptTimeout())
	defer cancel()
	res, err := e.search.Search(ctx, domain.SystemPrincipal(), search.Request{Query: q, ProjectIDs: sc.ids(), Limit: 20, NoTouch: true})
	if err != nil {
		e.log.Debug("session-start context search failed", "err", err)
		return out
	}
	for i, it := range res.Items {
		if it.Signals.VectorRank > 0 && float64(it.Signals.VectorScore) < e.cfg.MinScore*0.8 {
			continue
		}
		out[it.Memory.ID] = i + 1
	}
	return out
}

func (e *Engine) promptTimeout() time.Duration {
	if d := e.cfg.PromptTimeout.D(); d > 0 {
		return d
	}
	return 1500 * time.Millisecond
}

// fill adds pinned then auto candidates within the token budget, the auto
// limit and the character cap, and renders the block.
func (e *Engine) fill(res *Result, event string, sc *sessionScope, pinned, auto []candidate, budget, limit int) {
	res.Budget = budget
	used := overhead(event)
	chars := baseChars(event)
	var lines []string
	drop := func(c candidate, t int, reason string) {
		if len(res.Dropped) < MaxDropped {
			res.Dropped = append(res.Dropped, Dropped{MemoryID: c.m.ID, Mode: string(c.m.Mode), Tokens: t,
				Score: round(c.score), Reason: reason})
		}
	}
	add := func(c candidate) bool {
		line := entryLine(c.m, sc.entryMeta(c.m))
		t := tokens.Estimate(line)
		if used+t > budget {
			drop(c, t, DropBudget)
			return false
		}
		if !fitChars(chars, line, e.cfg.MaxChars) {
			drop(c, t, DropCharCap)
			return false
		}
		used += t
		chars += utf8.RuneCountInString(line) + 1
		lines = append(lines, line)
		res.Items = append(res.Items, Item{MemoryID: c.m.ID, ProjectID: c.m.ProjectID, Mode: string(c.m.Mode),
			Tokens: t, Score: round(c.score), Reason: c.reason, Signals: c.signals})
		return true
	}
	for _, c := range pinned {
		if !add(c) {
			res.PinnedOverBudget++
		}
	}
	n := 0
	for _, c := range auto {
		if n >= limit {
			res.Skipped++
			drop(c, tokens.Estimate(entryLine(c.m, sc.entryMeta(c.m))), DropLimit)
			continue
		}
		if add(c) {
			n++
		} else {
			res.Skipped++
		}
	}
	if len(lines) == 0 {
		return
	}
	res.Text = render(event, lines)
	res.Tokens = used
}

// Prompt computes the injection for a user prompt and logs it. It returns
// an empty Result when nothing is relevant enough.
func (e *Engine) Prompt(ctx context.Context, p *domain.Principal, sess *store.HarnessSession, prompt string, opts ...Option) (*Result, error) {
	co := applyOptions(opts)
	res := &Result{Items: []Item{}}
	q := strings.TrimSpace(harness.StripInjected(prompt))
	if utf8.RuneCountInString(q) < e.cfg.MinPromptChars || strings.HasPrefix(q, "/") {
		return res, nil
	}
	// The prompt goes to the embedding provider and into injection_log.
	q, _ = secrets.Redact(domain.TruncateRunes(q, search.MaxQueryLength))
	sc, err := e.scope(ctx, p, sess)
	if err != nil {
		return nil, err
	}
	if sc.primary == nil {
		return res, nil
	}
	seen, err := e.st.InjectedMemoryIDs(ctx, sess.ID)
	if err != nil {
		return nil, err
	}
	items, mode := e.retrieve(ctx, sc, q)
	res.Mode = mode
	var cands []candidate
	var ruleExcluded []candidate
	unseen := func(m *domain.Memory) bool { return !seen[m.ID] && m.Mode == domain.ModeAuto }
	var check []*domain.Memory
	for _, it := range items {
		if ok, _ := sc.injectable(it.Memory); ok && unseen(it.Memory) {
			check = append(check, it.Memory)
		}
	}
	if err := e.resolveOwnWrites(ctx, sc, check); err != nil {
		return nil, err
	}
	for rank, it := range items {
		m := it.Memory
		if !unseen(m) {
			continue
		}
		if ok, _ := sc.eligible(m); !ok {
			continue
		}
		sig := map[string]any{"rank": rank + 1}
		reason := ""
		switch {
		case it.Signals.VectorRank > 0:
			if float64(it.Signals.VectorScore) < e.cfg.MinScore {
				continue
			}
			sig["vector_score"] = round(float64(it.Signals.VectorScore))
			reason = "semantically similar to the prompt"
			if it.Signals.FTSRank > 0 {
				sig["fts_rank"] = it.Signals.FTSRank
				reason += " and matches its keywords"
			}
		case it.Signals.FTSRank > 0 && !it.Signals.FTSPartial:
			sig["fts_rank"] = it.Signals.FTSRank
			reason = "matches all prompt keywords"
		default:
			continue // partial keyword matches are too weak to inject
		}
		c := candidate{m: m, score: it.Score, reason: reason, signals: sig}
		if co.ruleIDs[m.ID] {
			ruleExcluded = append(ruleExcluded, c)
			continue
		}
		cands = append(cands, c)
	}
	res.MinScore = e.cfg.MinScore
	e.fill(res, EventPrompt, sc, nil, cands, sc.primary.policy.PromptBudget, sc.primary.policy.AutoInjectLimit)
	if len(ruleExcluded) > 0 {
		res.ExcludedByRules += len(ruleExcluded)
		for _, c := range ruleExcluded {
			if len(res.Dropped) >= MaxDropped {
				break
			}
			t := tokens.Estimate(entryLine(c.m, sc.entryMeta(c.m)))
			res.Dropped = append(res.Dropped, Dropped{MemoryID: c.m.ID, Mode: string(c.m.Mode), Tokens: t, Score: round(c.score), Reason: DropInRulesFile})
		}
	}
	if err := e.record(ctx, p, sess, EventPrompt, q, res); err != nil {
		return nil, err
	}
	return res, nil
}

// retrieve runs hybrid search bounded by the prompt timeout, falling back
// to the keyword index when it fails or times out.
func (e *Engine) retrieve(ctx context.Context, sc *sessionScope, q string) ([]search.Item, string) {
	if e.search != nil {
		sctx, cancel := context.WithTimeout(ctx, e.promptTimeout())
		res, err := e.search.Search(sctx, domain.SystemPrincipal(), search.Request{Query: q, ProjectIDs: sc.ids(), Limit: 20, NoTouch: true})
		cancel()
		if err == nil {
			return res.Items, res.Mode
		}
		e.log.Debug("prompt search failed, using keywords", "err", err)
	}
	hits, err := e.st.KeywordSearch(ctx, q, store.KeywordFilter{ProjectIDs: sc.ids(), Limit: 20})
	if err != nil || len(hits) == 0 {
		return nil, search.ModeKeyword
	}
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = h.MemoryID
	}
	mems, err := e.st.ListMemories(ctx, store.MemoryFilter{IDs: ids, ProjectIDs: sc.ids(), Limit: len(ids)})
	if err != nil {
		return nil, search.ModeKeyword
	}
	byID := map[string]*domain.Memory{}
	for _, m := range mems {
		byID[m.ID] = m
	}
	var out []search.Item
	for i, h := range hits {
		if m := byID[h.MemoryID]; m != nil {
			out = append(out, search.Item{Memory: m, Score: 1 / float64(60+i+1), Signals: search.Signals{FTSRank: i + 1}})
		}
	}
	return out, search.ModeKeyword
}

// logDetails is the injection_log.scores JSON.
type logDetails struct {
	Budget           int    `json:"budget"`
	Tokens           int    `json:"tokens"`
	Items            []Item `json:"items"`
	Skipped          int    `json:"skipped,omitempty"`
	PinnedOverBudget int    `json:"pinned_over_budget,omitempty"`
	Mode             string `json:"mode,omitempty"`
	Chars            int    `json:"chars"`
	// Dropped: candidates that did not fit and why (budget, limit,
	// char_cap, in_rules_file); MinScore: the prompt similarity threshold.
	Dropped         []Dropped `json:"dropped,omitempty"`
	ExcludedByRules int       `json:"excluded_by_rules,omitempty"`
	MinScore        float64   `json:"min_score,omitempty"`
}

// record writes injection_log and bumps usage. Nothing is logged when
// nothing was injected and nothing was excluded by repository rule files.
func (e *Engine) record(ctx context.Context, p *domain.Principal, sess *store.HarnessSession, event, query string, res *Result) error {
	if len(res.Items) == 0 && res.ExcludedByRules == 0 {
		return nil
	}
	ids := make([]string, len(res.Items))
	for i, it := range res.Items {
		ids[i] = it.MemoryID
	}
	details, _ := json.Marshal(logDetails{Budget: res.Budget, Tokens: res.Tokens, Items: res.Items, Skipped: res.Skipped,
		PinnedOverBudget: res.PinnedOverBudget, Mode: res.Mode, Chars: utf8.RuneCountInString(res.Text),
		Dropped: res.Dropped, ExcludedByRules: res.ExcludedByRules, MinScore: res.MinScore})
	row := &store.Injection{SessionID: sess.ID, AgentID: p.AgentID, Event: event,
		Query: domain.TruncateRunes(query, 500), MemoryIDs: ids, Details: details, Tokens: res.Tokens}
	err := e.st.InTx(ctx, func(q *store.Q) error {
		if err := q.InsertInjection(ctx, row); err != nil {
			return err
		}
		return q.MarkMemoriesUsed(ctx, ids, e.now())
	})
	if err != nil {
		return err
	}
	res.LogID = row.ID
	return nil
}

func round(f float64) float64 { return math.Round(f*1000) / 1000 }
