package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/secrets"
	"github.com/evilgaoshu/quipu/internal/store"
)

// ImportProject is a project described by an import file (quipu-jsonl).
type ImportProject struct {
	// Ref is how memories of the file refer to the project (its original id).
	Ref         string
	ID          string
	Kind        domain.ProjectKind
	TeamID      string
	Name        string
	Description string
	Settings    domain.ProjectSettings
	Bindings    []domain.Binding
}

// ImportMemory is one memory read from an import file.
type ImportMemory struct {
	// Line is the record's position in the file (for the report).
	Line int
	// ProjectRef refers to ImportProject.Ref, or names a project to create
	// (ProjectName) when no ImportProject has that ref. Ignored when the
	// import has a target project.
	ProjectRef  string
	ProjectName string
	// Memory holds the fields to import. For non-lossless formats only
	// content, kind, mode, status, trust, scope, source and timestamps are
	// used; id is used by UpdateByID.
	Memory domain.Memory
	// Lossless keeps id, version, history, created_by and timestamps
	// (quipu-jsonl).
	Lossless bool
	Versions []domain.MemoryVersion
	// UpdateByID: when Memory.ID names a memory of the target project,
	// update it instead of creating a new one (Markdown round trips).
	UpdateByID bool
	// ExternalID identifies the record in its source system (mem0 id).
	ExternalID string
	// Reason is recorded on the created version.
	Reason string
	// Err is a parse error for this record; it is reported, not imported.
	Err string
	// Skip, when set, reports the record as skipped with this reason (e.g.
	// deleted in the source system).
	Skip string
}

// ImportBatch is a parsed import file.
type ImportBatch struct {
	Format   string
	Projects []ImportProject
	Memories []ImportMemory
}

// ImportOptions control an import.
type ImportOptions struct {
	// TargetProjectID puts every memory into this project.
	TargetProjectID string
	// DryRun computes the full report and then rolls everything back.
	DryRun bool
}

// Import item statuses.
const (
	ImportCreated   = "created"
	ImportUpdated   = "updated"
	ImportUnchanged = "unchanged"
	ImportDuplicate = "duplicate"
	ImportSkipped   = "skipped"
	ImportError     = "error"
)

// ImportItem is the outcome of one record.
type ImportItem struct {
	Line       int    `json:"line"`
	Status     string `json:"status"`
	MemoryID   string `json:"memory_id,omitempty"`
	ProjectID  string `json:"project_id,omitempty"`
	ExternalID string `json:"external_id,omitempty"`
	Reason     string `json:"reason,omitempty"`
	// Redactions lists the kinds of secrets replaced by [REDACTED:<type>]
	// before the record was stored (internal/secrets).
	Redactions []string `json:"redactions,omitempty"`
}

// ImportedProject is a project created by an import.
type ImportedProject struct {
	Ref  string             `json:"ref,omitempty"`
	ID   string             `json:"id"`
	Name string             `json:"name"`
	Kind domain.ProjectKind `json:"kind"`
}

// ImportReport summarises an import.
type ImportReport struct {
	Format     string `json:"format"`
	DryRun     bool   `json:"dry_run"`
	Total      int    `json:"total"`
	Created    int    `json:"created"`
	Updated    int    `json:"updated"`
	Unchanged  int    `json:"unchanged"`
	Duplicates int    `json:"duplicates"`
	Skipped    int    `json:"skipped"`
	Errors     int    `json:"errors"`
	// Redacted counts records stored with secrets redacted.
	Redacted        int               `json:"redacted"`
	ProjectsCreated []ImportedProject `json:"projects_created"`
	Items           []ImportItem      `json:"items"`
	ItemsTruncated  bool              `json:"items_truncated,omitempty"`
}

// maxReportItems bounds ImportReport.Items.
const maxReportItems = 5000

func (r *ImportReport) add(it ImportItem) {
	switch it.Status {
	case ImportCreated:
		r.Created++
	case ImportUpdated:
		r.Updated++
	case ImportUnchanged:
		r.Unchanged++
	case ImportDuplicate:
		r.Duplicates++
	case ImportSkipped:
		r.Skipped++
	case ImportError:
		r.Errors++
	}
	if len(it.Redactions) > 0 && (it.Status == ImportCreated || it.Status == ImportUpdated) {
		r.Redacted++
	}
	if len(r.Items) < maxReportItems {
		r.Items = append(r.Items, it)
	} else {
		r.ItemsTruncated = true
	}
}

var errDryRun = errors.New("dry run")

// Import applies a parsed import file in one transaction: it resolves (or
// creates) the target projects, skips records whose content already exists
// in the project (content hash) or contains secrets, and writes the rest
// with their history. Only users can import, and they need write permission
// on every target project. With DryRun the transaction is rolled back after
// the report is complete.
func (s *MemoryService) Import(ctx context.Context, p *domain.Principal, batch *ImportBatch, opts ImportOptions) (*ImportReport, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	if p.Type == domain.ActorSystem || p.UserID == "" {
		return nil, domain.Invalidf("imports run as a user")
	}
	rep := &ImportReport{Format: batch.Format, DryRun: opts.DryRun, ProjectsCreated: []ImportedProject{}, Items: []ImportItem{}}
	err := s.st.InTx(ctx, func(q *store.Q) error {
		im := &importer{s: s, q: q, p: p, rep: rep, opts: opts, seen: map[string]string{},
			refs: map[string]string{}, refErr: map[string]error{}, counts: map[string]map[string]int{}}
		if err := im.resolveProjects(ctx, batch); err != nil {
			return err
		}
		for i := range batch.Memories {
			if err := im.memory(ctx, &batch.Memories[i]); err != nil {
				return err
			}
		}
		rep.Total = len(batch.Memories)
		if opts.DryRun {
			return errDryRun
		}
		ids := make([]string, 0, len(im.counts))
		for id := range im.counts {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			meta := map[string]any{"format": batch.Format}
			for k, v := range im.counts[id] {
				meta[k] = v
			}
			if err := s.audit(ctx, q, p, "import", "project", id, id, meta); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errDryRun) {
		return nil, err
	}
	return rep, nil
}

type importer struct {
	s    *MemoryService
	q    *store.Q
	p    *domain.Principal
	rep  *ImportReport
	opts ImportOptions
	// refs maps project refs (and "name:<name>") to project ids.
	refs   map[string]string
	refErr map[string]error
	// seen: project id + content hash -> memory id, for duplicates within the file.
	seen   map[string]string
	counts map[string]map[string]int
	agents map[string]bool
}

func (im *importer) count(projectID, status string) {
	if projectID == "" {
		return
	}
	c := im.counts[projectID]
	if c == nil {
		c = map[string]int{}
		im.counts[projectID] = c
	}
	c[status]++
}

// writable returns the projects the user can write to.
func (im *importer) writable(ctx context.Context) ([]*domain.Project, error) {
	list, err := im.s.az.Accessible(ctx, im.p, domain.PermWrite)
	if err != nil {
		return nil, err
	}
	out := make([]*domain.Project, 0, len(list))
	for _, pa := range list {
		out = append(out, pa.Project)
	}
	return out, nil
}

func (im *importer) resolveProjects(ctx context.Context, batch *ImportBatch) error {
	if im.opts.TargetProjectID != "" {
		proj, err := im.q.GetProject(ctx, im.opts.TargetProjectID)
		if err != nil {
			return domain.WithField(err, "project_id")
		}
		if err := im.s.az.Require(ctx, im.p, proj, domain.PermWrite); err != nil {
			return domain.WithField(err, "project_id")
		}
		im.refs[""] = proj.ID
		return nil
	}
	writable, err := im.writable(ctx)
	if err != nil {
		return err
	}
	byName := func(name string, kind domain.ProjectKind, teamID string) *domain.Project {
		for _, pr := range writable {
			if !strings.EqualFold(pr.Name, name) {
				continue
			}
			if kind == domain.ProjectTeam && (pr.Kind != kind || (teamID != "" && pr.TeamID != teamID)) {
				continue
			}
			if kind != domain.ProjectTeam && pr.Kind != domain.ProjectPersonal {
				continue
			}
			return pr
		}
		return nil
	}
	for _, ip := range batch.Projects {
		id, err := im.resolveOne(ctx, ip, byName, &writable)
		if err != nil {
			if errors.Is(err, domain.ErrInvalid) || errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrNotFound) || errors.Is(err, domain.ErrConflict) {
				im.refErr[ip.Ref] = err
				continue
			}
			return err
		}
		im.refs[ip.Ref] = id
	}
	// Memories that name a project instead of referring to a project record.
	for _, m := range batch.Memories {
		if m.ProjectName == "" {
			continue
		}
		key := "name:" + strings.ToLower(m.ProjectName)
		if _, ok := im.refs[key]; ok {
			continue
		}
		if _, ok := im.refErr[key]; ok {
			continue
		}
		id, err := im.resolveOne(ctx, ImportProject{Ref: key, Kind: domain.ProjectPersonal, Name: m.ProjectName,
			Description: "Imported from " + batch.Format + "."}, byName, &writable)
		if err != nil {
			if errors.Is(err, domain.ErrInvalid) || errors.Is(err, domain.ErrConflict) {
				im.refErr[key] = err
				continue
			}
			return err
		}
		im.refs[key] = id
	}
	return nil
}

func (im *importer) resolveOne(ctx context.Context, ip ImportProject, byName func(string, domain.ProjectKind, string) *domain.Project, writable *[]*domain.Project) (string, error) {
	if ip.ID != "" {
		if pr, err := im.q.GetProject(ctx, ip.ID); err == nil {
			if eff, err := im.s.az.Effective(ctx, im.p, pr); err != nil {
				return "", err
			} else if eff.Has(domain.PermWrite) {
				return pr.ID, nil
			}
		}
	}
	name, err := domain.ValidateName("project", ip.Name)
	if err != nil {
		return "", err
	}
	if pr := byName(name, ip.Kind, ip.TeamID); pr != nil {
		return pr.ID, nil
	}
	now := domain.Now()
	proj := &domain.Project{ID: domain.NewID(), Kind: domain.ProjectPersonal, OwnerUserID: im.p.UserID, Name: name,
		Description: strings.TrimSpace(ip.Description), Settings: ip.Settings, CreatedAt: now, UpdatedAt: now, Bindings: []domain.Binding{}}
	if ip.Kind == domain.ProjectTeam {
		if ip.TeamID == "" {
			return "", domain.Invalidf("team project %q: no team", name)
		}
		role, ok, err := im.q.TeamRole(ctx, ip.TeamID, im.p.UserID)
		if err != nil {
			return "", err
		}
		if !ok || !role.CanManageTeam() {
			return "", domain.Forbiddenf("team project %q does not exist here and you cannot create it; import with a target project", name)
		}
		proj.Kind, proj.OwnerUserID, proj.TeamID = domain.ProjectTeam, "", ip.TeamID
	}
	if ip.ID != "" {
		if _, err := im.q.GetProject(ctx, ip.ID); errors.Is(err, domain.ErrNotFound) {
			proj.ID = ip.ID
		}
	}
	if err := proj.Settings.Validate(); err != nil {
		proj.Settings = domain.ProjectSettings{}
	}
	for _, b := range ip.Bindings {
		pat, err := domain.NormalizeBinding(b.Type, b.Pattern)
		if err != nil {
			continue
		}
		proj.Bindings = append(proj.Bindings, domain.Binding{ID: domain.NewID(), Type: b.Type, Pattern: pat, CreatedAt: now})
	}
	if err := im.q.CreateProject(ctx, proj); err != nil {
		return "", err
	}
	if err := im.s.audit(ctx, im.q, im.p, "project.create", "project", proj.ID, proj.ID,
		map[string]any{"name": proj.Name, "kind": proj.Kind, "via": "import"}); err != nil {
		return "", err
	}
	*writable = append(*writable, proj)
	im.rep.ProjectsCreated = append(im.rep.ProjectsCreated, ImportedProject{Ref: ip.Ref, ID: proj.ID, Name: proj.Name, Kind: proj.Kind})
	return proj.ID, nil
}

func (im *importer) projectFor(rec *ImportMemory) (string, error) {
	if id, ok := im.refs[""]; ok && im.opts.TargetProjectID != "" {
		return id, nil
	}
	key := rec.ProjectRef
	if key == "" && rec.ProjectName != "" {
		key = "name:" + strings.ToLower(rec.ProjectName)
	}
	if err := im.refErr[key]; err != nil {
		return "", err
	}
	if id, ok := im.refs[key]; ok {
		return id, nil
	}
	return "", domain.Invalidf("no target project for this record; pass a target project")
}

func (im *importer) memory(ctx context.Context, rec *ImportMemory) error {
	item := ImportItem{Line: rec.Line, ExternalID: rec.ExternalID}
	finish := func(status, reason string) {
		item.Status, item.Reason = status, reason
		im.rep.add(item)
		im.count(item.ProjectID, status)
	}
	if rec.Err != "" {
		finish(ImportError, rec.Err)
		return nil
	}
	if rec.Skip != "" {
		finish(ImportSkipped, rec.Skip)
		return nil
	}
	pid, err := im.projectFor(rec)
	if err != nil {
		finish(ImportError, errMsg(err))
		return nil
	}
	item.ProjectID = pid
	m := rec.Memory
	// Secrets are redacted (never stored), like on every other write path;
	// the record is still imported and marked.
	item.Redactions = secrets.RedactAll(&m.Content, &m.Source.Excerpt)
	for i := range rec.Versions {
		secrets.RedactAll(&rec.Versions[i].Snapshot.Content, &rec.Versions[i].Snapshot.Source.Excerpt, &rec.Versions[i].Reason)
	}
	content, err := domain.NormalizeContent(m.Content)
	if err != nil {
		finish(ImportError, errMsg(err))
		return nil
	}
	m.Content, m.ContentHash = content, domain.ContentHash(content)
	if m.Kind == "" {
		m.Kind = domain.KindNote
	}
	if m.Mode == "" {
		m.Mode = domain.ModeAuto
	}
	if m.Status == "" {
		m.Status = domain.StatusActive
	}
	if !m.Kind.Valid() || !m.Mode.Valid() || !m.Status.Valid() || (m.Trust != "" && !m.Trust.Valid()) {
		finish(ImportError, fmt.Sprintf("invalid kind/mode/status/trust (%s/%s/%s/%s)", m.Kind, m.Mode, m.Status, m.Trust))
		return nil
	}
	if len(item.Redactions) > 0 {
		item.Reason = "secrets redacted: " + strings.Join(item.Redactions, ", ")
	}

	// Markdown round trip: update the memory the id comment points at.
	if rec.UpdateByID && m.ID != "" {
		cur, err := im.q.GetMemory(ctx, m.ID)
		if err == nil && cur.ProjectID == pid && cur.Status != domain.StatusDeleted {
			item.MemoryID = cur.ID
			if cur.ContentHash == m.ContentHash && cur.Content == m.Content && cur.Kind == m.Kind && cur.Mode == m.Mode {
				finish(ImportUnchanged, "")
				im.seen[pid+"\x00"+m.ContentHash] = cur.ID
				return nil
			}
			c, k, md := m.Content, m.Kind, m.Mode
			_, err := im.s.mutateQ(ctx, im.q, im.p, cur.ID, mutation{
				op: domain.OpUpdate, reviewOp: "update", perm: domain.PermUpdate, reason: firstNonEmpty(rec.Reason, "imported from "+im.rep.Format),
				proposed: map[string]any{"content": c, "kind": k, "mode": md},
				apply: func(x *domain.Memory) error {
					x.Content, x.ContentHash, x.Kind, x.Mode = c, domain.ContentHash(c), k, md
					x.Redactions = secrets.Markers(x.Content, x.Source.Excerpt)
					return nil
				},
			})
			if err != nil {
				if isClientErr(err) {
					finish(ImportError, errMsg(err))
					return nil
				}
				return err
			}
			im.seen[pid+"\x00"+m.ContentHash] = cur.ID
			finish(ImportUpdated, item.Reason)
			return nil
		} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}

	// A lossless record whose id is already in the project was imported before.
	if rec.Lossless && m.ID != "" {
		if cur, err := im.q.GetMemory(ctx, m.ID); err == nil && cur.ProjectID == pid {
			item.MemoryID = cur.ID
			finish(ImportDuplicate, "already imported (same id)")
			return nil
		} else if err != nil && !errors.Is(err, domain.ErrNotFound) {
			return err
		}
	}
	// Duplicates: same content in the project already, or earlier in the file.
	key := pid + "\x00" + m.ContentHash
	if id, ok := im.seen[key]; ok {
		item.MemoryID = id
		finish(ImportDuplicate, "duplicate of an earlier record")
		return nil
	}
	dups, err := im.q.FindMemoryByHash(ctx, pid, m.ContentHash)
	if err != nil {
		return err
	}
	if len(dups) > 0 {
		item.MemoryID = dups[0].ID
		im.seen[key] = dups[0].ID
		finish(ImportDuplicate, "same content already in the project")
		return nil
	}

	now := domain.Now()
	m.ProjectID = pid
	m.Scope = m.Scope.Normalize()
	m.Source.Excerpt = domain.TruncateRunes(strings.TrimSpace(m.Source.Excerpt), domain.ExcerptLimit)
	if m.Source.Repo != "" {
		m.Source.Repo = domain.NormalizeGitRemote(m.Source.Repo)
	}
	if err := im.sanitizeSource(ctx, &m.Source); err != nil {
		return err
	}
	m.UseCount, m.LastUsedAt = 0, nil
	m.Redactions = secrets.Markers(m.Content, m.Source.Excerpt)
	if m.Status == domain.StatusDeleted && m.DeletedAt == nil {
		m.DeletedAt = &now
	}
	if m.Status != domain.StatusDeleted {
		m.DeletedAt = nil
	}
	var versions []domain.MemoryVersion
	if rec.Lossless {
		if m.Trust == "" {
			m.Trust = domain.TrustAgent
		}
		if m.CreatedBy.Type == "" {
			m.CreatedBy = im.p.Actor()
		}
		if m.ID == "" {
			m.ID = domain.NewID()
		} else if _, err := im.q.GetMemory(ctx, m.ID); err == nil {
			m.ID = domain.NewID() // the id is taken (e.g. importing a copy)
		} else if !errors.Is(err, domain.ErrNotFound) {
			return err
		}
		if m.CreatedAt.IsZero() {
			m.CreatedAt = now
		}
		if m.UpdatedAt.IsZero() {
			m.UpdatedAt = m.CreatedAt
		}
		versions, err = losslessVersions(&m, rec.Versions)
		if err != nil {
			finish(ImportError, errMsg(err))
			return nil
		}
	} else {
		if m.Trust == "" {
			m.Trust = domain.TrustHuman
		}
		m.ID = domain.NewID()
		m.CreatedBy = im.p.Actor()
		m.Version = 1
		if m.CreatedAt.IsZero() || m.CreatedAt.After(now) {
			m.CreatedAt = now
		}
		m.UpdatedAt = now
		reason := firstNonEmpty(rec.Reason, "imported from "+im.rep.Format)
		versions = []domain.MemoryVersion{{ID: domain.NewID(), MemoryID: m.ID, Version: 1, Op: domain.OpCreate,
			Snapshot: m, Actor: im.p.Actor(), Reason: reason, CreatedAt: now}}
	}
	if err := im.q.InsertMemory(ctx, &m); err != nil {
		if isClientErr(err) {
			finish(ImportError, errMsg(err))
			return nil
		}
		return err
	}
	for i := range versions {
		if err := im.q.InsertVersion(ctx, &versions[i]); err != nil {
			return err
		}
	}
	if rec.Lossless && m.PromotedFrom != nil && m.PromotedFrom.MemoryID != "" {
		if err := im.q.InsertPromotion(ctx, &store.Promotion{TargetMemoryID: m.ID, TargetProjectID: pid,
			SourceMemoryID: m.PromotedFrom.MemoryID, SourceProjectID: m.PromotedFrom.ProjectID,
			Actor: m.PromotedFrom.Actor, CreatedAt: m.PromotedFrom.At}); err != nil {
			return err
		}
	}
	if m.Status == domain.StatusPending {
		if _, err := im.s.queueReview(ctx, im.q, im.p, &m, "add", nil, "imported pending memory", ""); err != nil {
			return err
		}
	}
	if err := im.s.runHooks(ctx, im.q, MemoryEvent{Op: domain.OpCreate, Memory: &m, Actor: im.p.Actor()}); err != nil {
		return err
	}
	im.seen[key] = m.ID
	item.MemoryID = m.ID
	finish(ImportCreated, item.Reason)
	return nil
}

// losslessVersions prepares a memory's history for insertion: ids and
// snapshots are rebound to the (possibly new) memory id and project, and
// the memory's version is at least the newest history entry. A memory
// without history gets a single create version.
func losslessVersions(m *domain.Memory, in []domain.MemoryVersion) ([]domain.MemoryVersion, error) {
	if m.Version < 1 {
		m.Version = 1
	}
	if len(in) == 0 {
		snap := *m
		snap.PromotedFrom, snap.PromotedTo = nil, nil
		return []domain.MemoryVersion{{ID: domain.NewID(), MemoryID: m.ID, Version: m.Version, Op: domain.OpCreate,
			Snapshot: snap, Actor: m.CreatedBy, Reason: "imported without history", CreatedAt: m.UpdatedAt}}, nil
	}
	out := make([]domain.MemoryVersion, 0, len(in))
	seen := map[int]bool{}
	for _, v := range in {
		if v.Version < 1 || seen[v.Version] {
			return nil, domain.Invalidf("invalid or repeated version number %d in history", v.Version)
		}
		seen[v.Version] = true
		if v.Op == "" {
			v.Op = domain.OpUpdate
		}
		if v.Actor.Type == "" {
			v.Actor = m.CreatedBy
		}
		if v.CreatedAt.IsZero() {
			v.CreatedAt = m.UpdatedAt
		}
		v.ID, v.MemoryID = domain.NewID(), m.ID
		v.Snapshot.ID, v.Snapshot.ProjectID = m.ID, m.ProjectID
		v.Snapshot.PromotedFrom, v.Snapshot.PromotedTo = nil, nil
		if v.Version > m.Version {
			m.Version = v.Version
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Version < out[j].Version })
	return out, nil
}

// sanitizeSource drops provenance links that would point at agents of
// other users or at missing rows (foreign keys).
func (im *importer) sanitizeSource(ctx context.Context, src *domain.Source) error {
	if src.AgentID != "" {
		if im.agents == nil {
			im.agents = map[string]bool{}
			list, err := im.q.ListAgents(ctx, im.p.UserID)
			if err != nil {
				return err
			}
			for _, a := range list {
				im.agents[a.ID] = true
			}
		}
		if !im.agents[src.AgentID] {
			src.AgentID = ""
		}
	}
	if src.SessionID != "" {
		var n int
		if err := im.q.QueryRow(ctx, `SELECT count(*) FROM sessions s JOIN agents a ON a.id = s.agent_id
			WHERE s.id = ? AND a.user_id = ?`, src.SessionID, im.p.UserID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			src.SessionID = ""
		}
	}
	if src.Commit != "" {
		if c, err := domain.NormalizeCommit(src.Commit); err == nil {
			src.Commit = c
		} else {
			src.Commit = ""
		}
	}
	return nil
}

func isClientErr(err error) bool {
	return errors.Is(err, domain.ErrInvalid) || errors.Is(err, domain.ErrConflict) ||
		errors.Is(err, domain.ErrForbidden) || errors.Is(err, domain.ErrNotFound)
}

func errMsg(err error) string {
	var de *domain.Error
	if errors.As(err, &de) {
		return de.Msg
	}
	return err.Error()
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// ---- export ----

// ExportInput selects what to export.
type ExportInput struct {
	// ProjectIDs to export; empty means every project the user can read.
	ProjectIDs []string
	// Statuses to include; empty means all (deleted included).
	Statuses []domain.MemoryStatus
	// Versions includes the version history of each memory.
	Versions bool
	// Format is recorded in the audit log.
	Format string
}

// ExportMemory is a memory with its history (oldest first).
type ExportMemory struct {
	Memory   *domain.Memory
	Versions []*domain.MemoryVersion
}

// ExportData is the exported content, grouped by project.
type ExportData struct {
	Projects []*domain.Project
	Memories map[string][]ExportMemory // project id -> memories, oldest first
}

// Export reads the memories of projects the user can read. Agents cannot
// export. Every export is written to the audit log.
func (s *MemoryService) Export(ctx context.Context, p *domain.Principal, in ExportInput) (*ExportData, error) {
	if err := requireUser(p); err != nil {
		return nil, err
	}
	readable, err := s.az.Accessible(ctx, p, domain.PermRead)
	if err != nil {
		return nil, err
	}
	byID := map[string]*domain.Project{}
	for _, pa := range readable {
		byID[pa.Project.ID] = pa.Project
	}
	out := &ExportData{Memories: map[string][]ExportMemory{}}
	if len(in.ProjectIDs) == 0 {
		for _, pa := range readable {
			out.Projects = append(out.Projects, pa.Project)
		}
	} else {
		seen := map[string]bool{}
		for _, id := range in.ProjectIDs {
			pr := byID[id]
			if pr == nil {
				return nil, domain.InvalidFieldf("project_id", "project %s not found", id)
			}
			if !seen[id] {
				seen[id] = true
				out.Projects = append(out.Projects, pr)
			}
		}
	}
	statuses := in.Statuses
	if len(statuses) == 0 {
		statuses = []domain.MemoryStatus{domain.StatusActive, domain.StatusPending, domain.StatusArchived, domain.StatusDeleted}
	}
	for _, st := range statuses {
		if !st.Valid() {
			return nil, domain.InvalidFieldf("status", "status %q: want active|pending|archived|deleted", st)
		}
	}
	counts := map[string]int{}
	for _, pr := range out.Projects {
		f := store.MemoryFilter{ProjectIDs: []string{pr.ID}, Statuses: statuses, Limit: 500}
		var list []ExportMemory
		for {
			rows, err := s.st.ListMemories(ctx, f)
			if err != nil {
				return nil, err
			}
			if err := s.DecorateProvenance(ctx, p, rows...); err != nil {
				return nil, err
			}
			for _, m := range rows {
				em := ExportMemory{Memory: m}
				if in.Versions {
					if em.Versions, err = s.st.ListVersions(ctx, m.ID); err != nil {
						return nil, err
					}
					snaps := make([]*domain.Memory, len(em.Versions))
					for i := range em.Versions {
						snaps[i] = &em.Versions[i].Snapshot
					}
					if err := s.DecorateProvenance(ctx, p, snaps...); err != nil {
						return nil, err
					}
				}
				list = append(list, em)
			}
			if len(rows) < 500 {
				break
			}
			last := rows[len(rows)-1]
			f.UpdatedBefore, f.BeforeID = last.UpdatedAt, last.ID
		}
		// Oldest first reads more naturally and keeps exports stable.
		sort.SliceStable(list, func(i, j int) bool {
			if !list[i].Memory.CreatedAt.Equal(list[j].Memory.CreatedAt) {
				return list[i].Memory.CreatedAt.Before(list[j].Memory.CreatedAt)
			}
			return list[i].Memory.ID < list[j].Memory.ID
		})
		out.Memories[pr.ID] = list
		counts[pr.ID] = len(list)
	}
	err = s.st.InTx(ctx, func(q *store.Q) error {
		for _, pr := range out.Projects {
			if err := s.audit(ctx, q, p, "export", "project", pr.ID, pr.ID, map[string]any{"format": in.Format,
				"memories": counts[pr.ID], "versions": in.Versions}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// ParseTimeOr parses an RFC 3339 time, returning zero for empty or invalid input.
func ParseTimeOr(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999", "2006-01-02 15:04:05.999999", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Truncate(time.Millisecond)
		}
	}
	return time.Time{}
}
