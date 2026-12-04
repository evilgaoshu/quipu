package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/rulesync"
)

// Item statuses in a bootstrap Report.
const (
	ItemCreated      = "created"
	ItemWouldCreate  = "would_create"
	ItemQueuedReview = "queued_review"
	ItemDuplicate    = "duplicate"
	ItemSkipped      = "skipped"
	ItemError        = "error"
)

// Session statuses in a bootstrap Report.
const (
	SessionQueued        = "queued"
	SessionClientPending = "client_pending"
	SessionCaptured      = "captured"
	SessionWouldCapture  = "would_capture"
	SessionSkipped       = "skipped"
	SessionError         = "error"
)

// ProjectAccess describes a project and the caller's permissions on it.
type ProjectAccess = rulesync.ProjectAccess

// CreateResult is returned by Backend.CreateMemory.
type CreateResult struct {
	MemoryID     string
	QueuedReview bool
	ReviewID     string
	Redactions   []string
}

// SessionResult describes the outcome of bootstrapping one local transcript.
type SessionResult struct {
	Harness    string   `json:"harness"`
	ExternalID string   `json:"external_id"`
	File       string   `json:"file"`
	Messages   int      `json:"messages"`
	Status     string   `json:"status"`
	SessionID  string   `json:"session_id,omitempty"`
	Appended   int      `json:"appended,omitempty"`
	Redactions []string `json:"redactions,omitempty"`
	Detail     string   `json:"detail,omitempty"`
}

// Backend abstracts local DB vs remote REST server persistence for bootstrap.
type Backend interface {
	Name() string
	ListProjects(ctx context.Context) ([]ProjectAccess, error)
	ExistingHashes(ctx context.Context, projectID string) (map[string]string, error)
	CreateMemory(ctx context.Context, projectID string, cand Candidate) (CreateResult, error)
	CaptureSession(ctx context.Context, rc RepoContext, sess DiscoveredSession) (SessionResult, error)
}

// Options configure a bootstrap Run.
type Options struct {
	Dir             string
	ProjectRef      string
	Mode            domain.MemoryMode // default ModeAuto
	DryRun          bool
	MaxSessions     int
	ClaudeDir       string
	ClaudeMemoryDir string
	CodexHome       string
	SkipClaudeMem   bool
	Getenv          func(string) string
}

// FileSummary reports what was discovered and parsed from one convention file.
type FileSummary struct {
	Path                  string     `json:"path"`
	Kind                  SourceKind `json:"kind"`
	Candidates            int        `json:"candidates"`
	ManagedBlocksStripped int        `json:"managed_blocks_stripped,omitempty"`
}

// ItemResult records the outcome of one candidate memory.
type ItemResult struct {
	File       string            `json:"file"`
	Line       int               `json:"line"`
	Section    string            `json:"section,omitempty"`
	Kind       domain.MemoryKind `json:"kind"`
	Mode       domain.MemoryMode `json:"mode"`
	Content    string            `json:"content"`
	Status     string            `json:"status"`
	MemoryID   string            `json:"memory_id,omitempty"`
	ReviewID   string            `json:"review_id,omitempty"`
	Reason     string            `json:"reason,omitempty"`
	Redactions []string          `json:"redactions,omitempty"`
}

// Report summarizes a `quipu bootstrap` run.
type Report struct {
	DryRun                bool            `json:"dry_run"`
	Backend               string          `json:"backend"`
	Mode                  string          `json:"mode"`
	BaseDir               string          `json:"base_dir"`
	Repo                  string          `json:"repo,omitempty"`
	Branch                string          `json:"branch,omitempty"`
	Commit                string          `json:"commit,omitempty"`
	ProjectID             string          `json:"project_id,omitempty"`
	ProjectName           string          `json:"project_name,omitempty"`
	ProjectKind           string          `json:"project_kind,omitempty"`
	ProjectReason         string          `json:"project_reason,omitempty"`
	Files                 []FileSummary   `json:"files"`
	Total                 int             `json:"total"`
	Created               int             `json:"created"`
	WouldCreate           int             `json:"would_create,omitempty"`
	QueuedReview          int             `json:"queued_review,omitempty"`
	Duplicates            int             `json:"duplicates"`
	Skipped               int             `json:"skipped"`
	Errors                int             `json:"errors"`
	Redacted              int             `json:"redacted"`
	ManagedBlocksStripped int             `json:"managed_blocks_stripped,omitempty"`
	Items                 []ItemResult    `json:"items"`
	Sessions              []SessionResult `json:"sessions,omitempty"`
	Notes                 []string        `json:"notes,omitempty"`
}

// ResolveProject selects the writable, non-archived project for wc (or
// explicitRef when non-empty). Unlike rulesync (which writes to shared repo
// files), bootstrap reads into Quipu so personal projects are eligible by
// default. Precedence matches service.ProjectService.ResolveWriteTarget:
//
//  1. explicit --project (by ID or case-insensitive name)
//  2. single writable project whose binding matches repo/cwd
//  3. only writable project
//  4. only writable global project (no bindings)
func ResolveProject(all []ProjectAccess, wc rulesync.WorkContext, explicitRef string) (*ProjectAccess, string, error) {
	var writable []ProjectAccess
	for _, pa := range all {
		if pa.Project == nil || pa.Project.Archived() || !pa.Perms.Has(domain.PermWrite) {
			continue
		}
		writable = append(writable, pa)
	}
	if len(writable) == 0 {
		return nil, "", errors.New("no writable active projects found (check permissions or run `quipu init`)")
	}

	if ref := strings.TrimSpace(explicitRef); ref != "" {
		for i := range writable {
			if writable[i].Project.ID == ref {
				p := writable[i]
				return &p, "explicit --project", nil
			}
		}
		var byName []ProjectAccess
		for _, pa := range writable {
			if strings.EqualFold(pa.Project.Name, ref) {
				byName = append(byName, pa)
			}
		}
		switch len(byName) {
		case 1:
			p := byName[0]
			return &p, "explicit --project", nil
		case 0:
			return nil, "", fmt.Errorf("project %q not found among writable active projects", ref)
		default:
			return nil, "", ambiguousProjects(fmt.Sprintf("project name %q is ambiguous", ref), byName)
		}
	}

	if !wc.IsZero() {
		var matched []ProjectAccess
		var reasons []string
		for _, pa := range writable {
			for _, b := range pa.Project.Bindings {
				if rulesync.BindingMatches(b, wc) {
					matched = append(matched, pa)
					reasons = append(reasons, fmt.Sprintf("binding %s:%s", b.Type, b.Pattern))
					break
				}
			}
		}
		if len(matched) == 1 {
			p := matched[0]
			return &p, reasons[0], nil
		}
		if len(matched) > 1 {
			return nil, "", ambiguousProjects("several writable projects are bound to this repository/directory", matched)
		}
	}

	if len(writable) == 1 {
		p := writable[0]
		return &p, "only writable project", nil
	}

	var global []ProjectAccess
	for _, pa := range writable {
		if len(pa.Project.Bindings) == 0 {
			global = append(global, pa)
		}
	}
	if len(global) == 1 {
		p := global[0]
		return &p, "only writable global project (no bindings)", nil
	}
	return nil, "", ambiguousProjects("cannot choose a target project automatically", writable)
}

func ambiguousProjects(why string, cands []ProjectAccess) error {
	lines := make([]string, 0, len(cands))
	for _, pa := range cands {
		var bs []string
		for _, b := range pa.Project.Bindings {
			bs = append(bs, string(b.Type)+":"+b.Pattern)
		}
		desc := "global"
		if len(bs) > 0 {
			desc = strings.Join(bs, ", ")
		}
		lines = append(lines, fmt.Sprintf("%s (id %s, %s; %s)", pa.Project.Name, pa.Project.ID, pa.Project.Kind, desc))
	}
	sort.Strings(lines)
	return fmt.Errorf("%s; pass --project explicitly. Candidates: %s", why, strings.Join(lines, "; "))
}

// Run executes convention discovery, parsing, redaction, deduplication, and
// (unless DryRun is set) memory creation and optional session capture.
// backend may be nil only when opts.DryRun is true (offline preview mode).
func Run(ctx context.Context, backend Backend, opts Options) (*Report, error) {
	mode := opts.Mode
	if mode == "" {
		mode = domain.ModeAuto
	}
	if !mode.Valid() {
		return nil, domain.InvalidFieldf("mode", "mode %q: want auto|pinned|manual", mode)
	}
	if backend == nil && !opts.DryRun {
		return nil, errors.New("bootstrap backend is required unless --dry-run is set")
	}

	rc, err := ResolveRepoContext(opts.Dir)
	if err != nil {
		return nil, err
	}

	rep := &Report{
		DryRun:  opts.DryRun,
		Backend: "offline",
		Mode:    string(mode),
		BaseDir: rc.BaseDir,
		Repo:    rc.Repo,
		Branch:  rc.Branch,
		Commit:  rc.Commit,
		Files:   []FileSummary{},
		Items:   []ItemResult{},
	}
	if backend != nil {
		rep.Backend = backend.Name()
	}

	// Discover convention files.
	files, err := DiscoverFiles(rc, DiscoverOptions{
		ClaudeDir:       opts.ClaudeDir,
		ClaudeMemoryDir: opts.ClaudeMemoryDir,
		SkipClaudeMem:   opts.SkipClaudeMem,
		Getenv:          opts.Getenv,
	})
	if err != nil {
		return nil, err
	}

	// Collect sibling Claude memory filenames so MEMORY.md index links aren't duplicated.
	claudeSiblings := map[string]bool{}
	for _, f := range files {
		if f.Kind == SourceClaudeMemory {
			base := strings.ToLower(filepath.Base(f.Path))
			if base != "memory.md" {
				claudeSiblings[base] = true
			}
		}
	}

	var allCandidates []Candidate
	for _, df := range files {
		data, rerr := readFileCapped(df.Path, MaxFileBytes)
		if rerr != nil {
			rep.Notes = append(rep.Notes, fmt.Sprintf("skipped %s: %v", df.DisplayPath, rerr))
			continue
		}
		cands, stripped := ParseFile(df, data, rc, mode, claudeSiblings)
		rep.ManagedBlocksStripped += stripped
		rep.Files = append(rep.Files, FileSummary{
			Path:                  df.DisplayPath,
			Kind:                  df.Kind,
			Candidates:            len(cands),
			ManagedBlocksStripped: stripped,
		})
		allCandidates = append(allCandidates, cands...)
	}

	// Optional session discovery.
	var sessions []DiscoveredSession
	if opts.MaxSessions > 0 {
		sessions, err = DiscoverSessions(rc, SessionDiscoverOptions{
			MaxSessions: opts.MaxSessions,
			ClaudeDir:   opts.ClaudeDir,
			CodexHome:   opts.CodexHome,
			Getenv:      opts.Getenv,
		})
		if err != nil {
			rep.Notes = append(rep.Notes, fmt.Sprintf("session discovery warning: %v", err))
		}
	}

	// Resolve target project and existing content hashes when a backend is present.
	existingHashes := map[string]string{}
	if backend != nil && (len(allCandidates) > 0 || opts.ProjectRef != "" || len(sessions) > 0) {
		projects, perr := backend.ListProjects(ctx)
		if perr != nil {
			return nil, perr
		}
		pa, reason, perr := ResolveProject(projects, rulesync.WorkContext{Repo: rc.Repo, Cwd: rc.Dir}, opts.ProjectRef)
		if perr != nil {
			return nil, perr
		}
		rep.ProjectID = pa.Project.ID
		rep.ProjectName = pa.Project.Name
		rep.ProjectKind = string(pa.Project.Kind)
		rep.ProjectReason = reason

		if len(allCandidates) > 0 {
			hashes, herr := backend.ExistingHashes(ctx, pa.Project.ID)
			if herr != nil {
				return nil, herr
			}
			if hashes != nil {
				existingHashes = hashes
			}
		}
	} else if backend == nil && len(allCandidates) > 0 {
		rep.Notes = append(rep.Notes, "no local database or server configured; target project and duplicate checks skipped")
	}

	// Process candidate memories with batch + existing-project deduplication.
	seenBatch := map[string]bool{}
	for _, cand := range allCandidates {
		item := ItemResult{
			File:       cand.File,
			Line:       cand.Line,
			Section:    cand.Section,
			Kind:       cand.Kind,
			Mode:       cand.Mode,
			Content:    cand.Content,
			Redactions: cand.Redactions,
		}
		if len(cand.Redactions) > 0 {
			item.Reason = "secrets redacted: " + strings.Join(cand.Redactions, ", ")
		}

		if existingID, ok := existingHashes[cand.ContentHash]; ok {
			item.Status = ItemDuplicate
			item.MemoryID = existingID
			item.Reason = "same content already in target project"
			rep.Duplicates++
			rep.Items = append(rep.Items, item)
			continue
		}
		if seenBatch[cand.ContentHash] {
			item.Status = ItemDuplicate
			item.Reason = "duplicate of an earlier discovered item"
			rep.Duplicates++
			rep.Items = append(rep.Items, item)
			continue
		}
		seenBatch[cand.ContentHash] = true

		if opts.DryRun {
			item.Status = ItemWouldCreate
			rep.WouldCreate++
			if len(item.Redactions) > 0 {
				rep.Redacted++
			}
			rep.Items = append(rep.Items, item)
			continue
		}

		res, cerr := backend.CreateMemory(ctx, rep.ProjectID, cand)
		if cerr != nil {
			item.Status = ItemError
			item.Reason = cerr.Error()
			rep.Errors++
			rep.Items = append(rep.Items, item)
			continue
		}
		item.MemoryID = res.MemoryID
		item.ReviewID = res.ReviewID
		if len(res.Redactions) > 0 {
			item.Redactions = mergeRedactions(item.Redactions, res.Redactions)
			item.Reason = "secrets redacted: " + strings.Join(item.Redactions, ", ")
		}
		if res.QueuedReview {
			item.Status = ItemQueuedReview
			if item.Reason == "" {
				item.Reason = "queued for human review"
			}
			rep.QueuedReview++
		} else {
			item.Status = ItemCreated
			rep.Created++
		}
		if len(item.Redactions) > 0 {
			rep.Redacted++
		}
		existingHashes[cand.ContentHash] = res.MemoryID
		rep.Items = append(rep.Items, item)
	}
	rep.Total = len(rep.Items)

	// Process optional discovered sessions (fail-clean).
	var clientPendingCount int
	for _, sess := range sessions {
		if opts.DryRun {
			rep.Sessions = append(rep.Sessions, SessionResult{
				Harness:    string(sess.Harness),
				ExternalID: sess.ExternalID,
				File:       sess.DisplayPath,
				Messages:   sess.MsgCount,
				Status:     SessionWouldCapture,
				Redactions: sess.Redactions,
				Detail:     "would submit redacted transcript for extraction",
			})
			continue
		}
		sr, serr := backend.CaptureSession(ctx, rc, sess)
		if serr != nil {
			rep.Sessions = append(rep.Sessions, SessionResult{
				Harness:    string(sess.Harness),
				ExternalID: sess.ExternalID,
				File:       sess.DisplayPath,
				Messages:   sess.MsgCount,
				Status:     SessionError,
				Redactions: sess.Redactions,
				Detail:     serr.Error(),
			})
			continue
		}
		if sr.Status == SessionClientPending {
			clientPendingCount++
		}
		rep.Sessions = append(rep.Sessions, sr)
	}
	if clientPendingCount > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf("%d session(s) pending client extraction; run `quipu extract-worker` to extract memories", clientPendingCount))
	}

	return rep, nil
}

func readFileCapped(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file exceeds %d bytes", limit)
	}
	return data, nil
}
