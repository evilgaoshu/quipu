package rulesync

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// WorkContext describes the repository/directory being synced (mirrors
// service.WorkContext without importing internal/service).
type WorkContext struct {
	Repo string // git remote in any spelling
	Cwd  string // absolute working directory
}

// IsZero reports whether neither repo nor cwd is known.
func (w WorkContext) IsZero() bool { return w.Repo == "" && w.Cwd == "" }

// ProjectAccess mirrors authz.ProjectAccess as returned by GET /v1/projects.
type ProjectAccess struct {
	Project   *domain.Project `json:"project"`
	Perms     domain.Perm     `json:"perms"`
	CanManage bool            `json:"can_manage"`
}

// UnmarshalJSON decodes a project response, ignoring permission names this
// client does not know so that a newer server cannot break it.
func (a *ProjectAccess) UnmarshalJSON(b []byte) error {
	var raw struct {
		Project   *domain.Project `json:"project"`
		Perms     []string        `json:"perms"`
		CanManage bool            `json:"can_manage"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*a = ProjectAccess{Project: raw.Project, Perms: domain.KnownPerms(raw.Perms), CanManage: raw.CanManage}
	return nil
}

// ErrPersonalExcluded is returned when a personal project is excluded by
// default (pass --allow-personal to include it).
var ErrPersonalExcluded = errors.New("personal project excluded by default")

// BindingMatches reports whether b applies to wc. It implements the same rules
// as service.BindingMatches (git_remote matches the normalized remote; path
// matches the directory, any subdirectory, or path.Match globs on ancestors).
func BindingMatches(b domain.Binding, wc WorkContext) bool {
	switch b.Type {
	case domain.BindingGitRemote:
		return wc.Repo != "" && strings.EqualFold(domain.NormalizeGitRemote(wc.Repo), b.Pattern)
	case domain.BindingPath:
		if wc.Cwd == "" {
			return false
		}
		cwd := path.Clean(strings.ReplaceAll(wc.Cwd, `\`, "/"))
		pat := strings.TrimRight(strings.ReplaceAll(b.Pattern, `\`, "/"), "/")
		if pat == "" {
			pat = "/"
		}
		if strings.ContainsAny(pat, "*?[") {
			for dir := cwd; ; dir = path.Dir(dir) {
				if ok, _ := path.Match(pat, dir); ok {
					return true
				}
				if dir == "/" || dir == "." {
					return false
				}
			}
		}
		return cwd == pat || pat == "/" || strings.HasPrefix(cwd, pat+"/")
	}
	return false
}

// ResolveProject selects the single readable, non-archived project for wc
// (or explicitRef when non-empty). Personal projects are excluded by default
// unless allowPersonal is true so personal memories are not accidentally
// written into shared repository files.
func ResolveProject(all []ProjectAccess, wc WorkContext, explicitRef string, allowPersonal bool) (*ProjectAccess, string, error) {
	var readable []ProjectAccess
	for _, pa := range all {
		if pa.Project == nil || pa.Project.Archived() || !pa.Perms.Has(domain.PermRead) {
			continue
		}
		readable = append(readable, pa)
	}
	if len(readable) == 0 {
		return nil, "", errors.New("no readable active projects found (check that your profile or API key has read permission)")
	}

	if ref := strings.TrimSpace(explicitRef); ref != "" {
		pa, err := findByRef(readable, ref)
		if err != nil {
			return nil, "", err
		}
		if pa.Project.Kind == domain.ProjectPersonal && !allowPersonal {
			return nil, "", fmt.Errorf("%w: project %q (%s) is a personal project; pass --allow-personal to write personal memories into repository files",
				ErrPersonalExcluded, pa.Project.Name, pa.Project.ID)
		}
		return pa, "explicit --project", nil
	}

	var eligible, excludedPersonal []ProjectAccess
	for _, pa := range readable {
		if pa.Project.Kind == domain.ProjectPersonal && !allowPersonal {
			excludedPersonal = append(excludedPersonal, pa)
			continue
		}
		eligible = append(eligible, pa)
	}

	// 1. Projects bound to the repository or working directory.
	matched, reasons := matchBindings(eligible, wc)
	switch len(matched) {
	case 1:
		p := matched[0]
		return &p, reasons[0], nil
	case 0:
	default:
		return nil, "", ambiguousProjects("several projects are bound to this repository/directory", matched)
	}

	// Check if a personal project matched the binding so we can give a clear reason.
	if persMatched, _ := matchBindings(excludedPersonal, wc); len(persMatched) > 0 {
		names := projectNames(persMatched)
		return nil, "", fmt.Errorf("%w: repository matches personal project %s; personal projects are not written to shared repository files by default (pass --allow-personal to include, or bind a team project)",
			ErrPersonalExcluded, strings.Join(names, ", "))
	}

	// 2. Fallback to a single unbound (global) eligible project.
	var global []ProjectAccess
	for _, pa := range eligible {
		if len(pa.Project.Bindings) == 0 {
			global = append(global, pa)
		}
	}
	if len(global) == 1 {
		p := global[0]
		return &p, "only readable global project (no bindings)", nil
	}

	if len(eligible) == 0 && len(excludedPersonal) > 0 {
		return nil, "", fmt.Errorf("%w: no team project matches this repository and personal projects (%s) are excluded by default; bind a team project or pass --allow-personal",
			ErrPersonalExcluded, strings.Join(projectNames(excludedPersonal), ", "))
	}
	return nil, "", ambiguousProjects("no project binding matches this repository/directory", eligible)
}

func findByRef(list []ProjectAccess, ref string) (*ProjectAccess, error) {
	for i := range list {
		if list[i].Project.ID == ref {
			return &list[i], nil
		}
	}
	var byName []ProjectAccess
	for _, pa := range list {
		if strings.EqualFold(pa.Project.Name, ref) {
			byName = append(byName, pa)
		}
	}
	switch len(byName) {
	case 1:
		p := byName[0]
		return &p, nil
	case 0:
		return nil, fmt.Errorf("project %q not found among readable active projects", ref)
	default:
		return nil, ambiguousProjects(fmt.Sprintf("project name %q is ambiguous", ref), byName)
	}
}

func matchBindings(list []ProjectAccess, wc WorkContext) ([]ProjectAccess, []string) {
	if wc.IsZero() {
		return nil, nil
	}
	var matched []ProjectAccess
	var reasons []string
	for _, pa := range list {
		for _, b := range pa.Project.Bindings {
			if BindingMatches(b, wc) {
				matched = append(matched, pa)
				reasons = append(reasons, fmt.Sprintf("binding %s:%s", b.Type, b.Pattern))
				break
			}
		}
	}
	return matched, reasons
}

func projectNames(list []ProjectAccess) []string {
	names := make([]string, 0, len(list))
	for _, pa := range list {
		names = append(names, fmt.Sprintf("%q (%s)", pa.Project.Name, pa.Project.ID))
	}
	sort.Strings(names)
	return names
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
	if len(lines) == 0 {
		return fmt.Errorf("%s; bind a project to this repository or pass --project", why)
	}
	return fmt.Errorf("%s; pass --project explicitly. Candidates: %s", why, strings.Join(lines, "; "))
}
