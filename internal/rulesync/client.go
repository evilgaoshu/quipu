package rulesync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
)

// Client talks to a (possibly remote) Quipu server over its REST API using a
// Bearer API key (from a client.toml profile, QUIPU_API_KEY, or --api-key).
type Client struct {
	BaseURL    string
	APIKey     string
	Profile    string
	HTTPClient *http.Client
}

func (c *Client) httpClient() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c *Client) getJSON(ctx context.Context, reqPath string, out any) error {
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		return errors.New("no server URL configured")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+reqPath, nil)
	if err != nil {
		return err
	}
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "quipu-cli/"+buildinfo.Get().Version)
	resp, err := c.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Code, Message string
			} `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		msg := e.Error.Message
		if msg == "" {
			msg = strings.TrimSpace(string(body))
		}
		err := fmt.Errorf("GET %s: %s: %s", reqPath, resp.Status, domain.TruncateRunes(msg, 300))
		if resp.StatusCode == http.StatusUnauthorized && c.Profile != "" {
			err = fmt.Errorf("%w (profile %q: run `quipu login %s --profile %s` again)", err, c.Profile, base, c.Profile)
		}
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("decode %s: %w", reqPath, err)
	}
	return nil
}

// ListProjects calls GET /v1/projects.
func (c *Client) ListProjects(ctx context.Context) ([]ProjectAccess, error) {
	var resp struct {
		Items []ProjectAccess `json:"items"`
	}
	if err := c.getJSON(ctx, "/v1/projects", &resp); err != nil {
		return nil, err
	}
	return resp.Items, nil
}

// ListActiveMemories pages through GET /v1/projects/{id}/memories?status=active.
func (c *Client) ListActiveMemories(ctx context.Context, projectID string) ([]*domain.Memory, error) {
	var all []*domain.Memory
	cursor := ""
	for page := 0; page < 1000; page++ {
		q := url.Values{}
		q.Set("status", string(domain.StatusActive))
		q.Set("limit", "200")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var resp struct {
			Items      []*domain.Memory `json:"items"`
			NextCursor string           `json:"next_cursor"`
		}
		if err := c.getJSON(ctx, "/v1/projects/"+url.PathEscape(projectID)+"/memories?"+q.Encode(), &resp); err != nil {
			return nil, err
		}
		all = append(all, resp.Items...)
		if resp.NextCursor == "" {
			break
		}
		cursor = resp.NextCursor
	}
	return all, nil
}

// InjectTrust returns a project's effective inject_trust setting from
// GET /v1/projects/{id}/settings.
func (c *Client) InjectTrust(ctx context.Context, projectID string) (string, error) {
	var resp struct {
		InjectTrust string `json:"inject_trust"`
	}
	if err := c.getJSON(ctx, "/v1/projects/"+url.PathEscape(projectID)+"/settings", &resp); err != nil {
		return "", err
	}
	if resp.InjectTrust == "" {
		return "", errors.New("the server did not report inject_trust")
	}
	return resp.InjectTrust, nil
}

// SecretError is returned when internal/secrets detects a secret in memory
// content or the rendered managed block. No files are written.
type SecretError struct {
	Hits []SecretHit
}

func (e *SecretError) Error() string {
	var parts []string
	for _, h := range e.Hits {
		if h.MemoryID != "" {
			parts = append(parts, fmt.Sprintf("memory %s (%s)", h.MemoryID, strings.Join(h.Types, ", ")))
		} else {
			parts = append(parts, fmt.Sprintf("rendered block (%s)", strings.Join(h.Types, ", ")))
		}
	}
	return "refused to write rule files: potential secret detected in " + strings.Join(parts, "; ")
}

// Options configures Sync.
type Options struct {
	Dir        string
	Files      []string // explicit targets; when empty, existing DefaultFiles are updated
	ProjectRef string   // optional explicit project ID or name
	// Include is an --include specification, honoured as given. Empty selects
	// the default for the project (see defaultSelection).
	Include       string
	AllowPersonal bool
	DryRun        bool
	Check         bool
	Now           func() time.Time
}

// FileStatus describes what happened (or would happen) to one rule file.
type FileStatus string

const (
	StatusUnchanged   FileStatus = "unchanged"
	StatusUpdated     FileStatus = "updated"
	StatusCreated     FileStatus = "created"
	StatusWouldUpdate FileStatus = "would_update"
	StatusWouldCreate FileStatus = "would_create"
	StatusOutdated    FileStatus = "outdated"
)

// FileResult reports the outcome for one target rule file.
type FileResult struct {
	Path    string     `json:"path"`
	Status  FileStatus `json:"status"`
	Changed bool       `json:"changed"`
	Existed bool       `json:"existed"`
	// Block is populated when DryRun is true and Changed is true (for preview).
	Block string `json:"-"`
}

// Report summarizes a `quipu sync rules` run.
type Report struct {
	ProjectID     string       `json:"project_id"`
	ProjectName   string       `json:"project_name"`
	ProjectKind   string       `json:"project_kind"`
	ProjectReason string       `json:"project_reason"`
	BaseDir       string       `json:"base_dir"`
	Repo          string       `json:"repo,omitempty"`
	Include       string       `json:"include"`
	MemoryCount   int          `json:"memory_count"`
	MemoryIDs     []string     `json:"memory_ids"`
	Files         []FileResult `json:"files"`
	Outdated      bool         `json:"outdated"`
	DryRun        bool         `json:"dry_run,omitempty"`
	Check         bool         `json:"check,omitempty"`
	// ExcludedUnconfirmedPinned counts the pinned memories nobody has
	// confirmed that the default selection left out, and
	// ExcludedUnconfirmedPinnedIDs lists them.
	ExcludedUnconfirmedPinned    int      `json:"excluded_unconfirmed_pinned,omitempty"`
	ExcludedUnconfirmedPinnedIDs []string `json:"excluded_unconfirmed_pinned_ids,omitempty"`
	// SettingsError says why the project's inject_trust could not be read, in
	// which case only human-confirmed memories were selected.
	SettingsError string `json:"settings_error,omitempty"`
}

// defaultSelection is the selection used when no --include is given:
// DefaultInclude, except that a team project injects unconfirmed memories
// only with inject_trust=any, and rule files follow it. A setting that
// cannot be read counts as human; the error is returned for reporting.
func defaultSelection(ctx context.Context, client *Client, p *domain.Project) (spec string, settingsErr error) {
	if p.Kind == domain.ProjectPersonal {
		return DefaultInclude, nil
	}
	trust, err := client.InjectTrust(ctx, p.ID)
	if err == nil && trust == "any" {
		return DefaultInclude, nil
	}
	return "human", err
}

// Sync resolves the project for opts.Dir against client, fetches its active
// memories, filters and renders the managed block, scans for secrets, and
// updates (or checks / dry-runs) the target rule files.
func Sync(ctx context.Context, client *Client, opts Options) (*Report, error) {
	// An invalid --include fails before anything else happens.
	incLabel := strings.TrimSpace(opts.Include)
	if _, err := ParseInclude(incLabel); err != nil {
		return nil, err
	}
	dir := opts.Dir
	if dir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return nil, err
		}
		dir = wd
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(absDir); err != nil || !st.IsDir() {
		if err != nil {
			return nil, fmt.Errorf("dir %s: %w", absDir, err)
		}
		return nil, fmt.Errorf("dir %s is not a directory", absDir)
	}

	baseDir := absDir
	var repo string
	if gi, ok := harness.ReadGit(absDir); ok {
		baseDir = gi.Root
		if gi.Remote != "" {
			repo = domain.NormalizeGitRemote(gi.Remote)
		}
	}

	targets, err := resolveTargets(baseDir, opts.Files)
	if err != nil {
		return nil, err
	}

	projects, err := client.ListProjects(ctx)
	if err != nil {
		return nil, err
	}
	pa, reason, err := ResolveProject(projects, WorkContext{Repo: repo, Cwd: absDir}, opts.ProjectRef, opts.AllowPersonal)
	if err != nil {
		return nil, err
	}

	rawMems, err := client.ListActiveMemories(ctx, pa.Project.ID)
	if err != nil {
		return nil, err
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = domain.Now
	}
	now := nowFn()

	var settingsErr error
	explicit := incLabel != ""
	if !explicit {
		incLabel, settingsErr = defaultSelection(ctx, client, pa.Project)
	}
	inc, err := ParseInclude(incLabel)
	if err != nil {
		return nil, err
	}
	selected := SelectMemories(rawMems, inc, repo, now)
	var leftOut []string
	if !explicit && !inc.Pinned {
		for _, m := range SelectMemories(rawMems, IncludeFilter{Pinned: true}, repo, now) {
			if !inc.Match(m) {
				leftOut = append(leftOut, m.ID)
			}
		}
	}
	block, err := RenderBlock(pa.Project.ID, selected)
	if err != nil {
		return nil, err
	}
	if hits := CheckSecrets(selected, block); len(hits) > 0 {
		return nil, &SecretError{Hits: hits}
	}

	memIDs := make([]string, len(selected))
	for i, m := range selected {
		memIDs[i] = m.ID
	}
	rep := &Report{
		ProjectID:     pa.Project.ID,
		ProjectName:   pa.Project.Name,
		ProjectKind:   string(pa.Project.Kind),
		ProjectReason: reason,
		BaseDir:       baseDir,
		Repo:          repo,
		Include:       incLabel,
		MemoryCount:   len(selected),
		MemoryIDs:     memIDs,
		DryRun:        opts.DryRun,
		Check:         opts.Check,

		ExcludedUnconfirmedPinned:    len(leftOut),
		ExcludedUnconfirmedPinnedIDs: leftOut,
	}
	if settingsErr != nil {
		rep.SettingsError = settingsErr.Error()
	}

	type plannedWrite struct {
		path    string
		data    []byte
		mode    os.FileMode
		existed bool
	}
	var writes []plannedWrite

	// Validate and compute updates for every target before writing anything.
	for _, path := range targets {
		orig, err := os.ReadFile(path)
		existed := true
		mode := os.FileMode(0o644)
		if errors.Is(err, os.ErrNotExist) {
			existed = false
			orig = nil
		} else if err != nil {
			return nil, fmt.Errorf("read %s: %w", path, err)
		} else if info, serr := os.Stat(path); serr == nil {
			mode = info.Mode().Perm()
		}

		updated, changed, err := ApplyBlock(orig, block, len(selected) > 0)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
		if !existed && len(selected) == 0 {
			// Explicit --file that doesn't exist yet and 0 memories: still
			// create an empty managed block only if requested? Keep untouched
			// unless memories exist so empty syncs stay no-op.
			changed = false
		}

		fr := FileResult{Path: path, Changed: changed, Existed: existed}
		switch {
		case !changed:
			fr.Status = StatusUnchanged
		case opts.Check:
			fr.Status = StatusOutdated
			rep.Outdated = true
		case opts.DryRun:
			if existed {
				fr.Status = StatusWouldUpdate
			} else {
				fr.Status = StatusWouldCreate
			}
			fr.Block = block
			rep.Outdated = true
		default:
			if existed {
				fr.Status = StatusUpdated
			} else {
				fr.Status = StatusCreated
			}
			writes = append(writes, plannedWrite{path: path, data: updated, mode: mode, existed: existed})
		}
		rep.Files = append(rep.Files, fr)
	}

	for _, w := range writes {
		if err := writeFileAtomic(w.path, w.data, w.mode); err != nil {
			return nil, fmt.Errorf("write %s: %w", w.path, err)
		}
	}
	return rep, nil
}

func resolveTargets(baseDir string, explicit []string) ([]string, error) {
	if len(explicit) > 0 {
		seen := map[string]bool{}
		var out []string
		for _, f := range explicit {
			f = strings.TrimSpace(f)
			if f == "" {
				continue
			}
			p := f
			if !filepath.IsAbs(p) {
				p = filepath.Join(baseDir, filepath.FromSlash(f))
			}
			p = filepath.Clean(p)
			if seen[p] {
				continue
			}
			seen[p] = true
			out = append(out, p)
		}
		if len(out) == 0 {
			return nil, errors.New("--file must name at least one rule file")
		}
		return out, nil
	}

	var found []string
	for _, rel := range DefaultFiles {
		p := filepath.Join(baseDir, rel)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			found = append(found, p)
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf("no rule files found in %s (checked %s); specify a target with --file (e.g. --file CLAUDE.md or --file .cursor/rules/quipu.mdc)",
			baseDir, strings.Join(DefaultFiles, ", "))
	}
	return found, nil
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".quipu-sync-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
