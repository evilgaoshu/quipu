package service

import (
	"context"
	"fmt"
	"path"
	"sort"
	"strings"

	"github.com/evilgaoshu/quipu/internal/authz"
	"github.com/evilgaoshu/quipu/internal/domain"
)

// WorkContext describes where an agent is working, as far as it is known.
type WorkContext struct {
	Repo string // git remote in any spelling
	Cwd  string // absolute working directory
}

// IsZero reports whether nothing is known.
func (w WorkContext) IsZero() bool { return w.Repo == "" && w.Cwd == "" }

// WriteTarget is the project chosen for a write and why.
type WriteTarget struct {
	Access authz.ProjectAccess
	// Reason explains the choice: "binding git_remote:github.com/org/repo",
	// "only writable project", "only writable global project".
	Reason string
}

// BindingMatches reports whether a binding applies to the work context.
// git_remote bindings match the normalised remote exactly (host case-
// insensitively); path bindings match the directory or any subdirectory, and
// may be globs (path.Match syntax) matched against the directory or one of
// its ancestors.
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

// ResolveWriteTarget picks the project a write without an explicit project
// goes to:
//
//  1. writable projects with a binding matching the work context; exactly
//     one match wins;
//  2. otherwise, if the principal can write to exactly one project, that one;
//  3. otherwise, if exactly one writable project has no bindings (a global
//     project such as the default "personal"), that one.
//
// Anything else is ambiguous and returns an invalid-argument error that lists
// the candidates, so the caller can pass a project explicitly.
func (s *ProjectService) ResolveWriteTarget(ctx context.Context, p *domain.Principal, wc WorkContext) (*WriteTarget, error) {
	writable, err := s.az.Accessible(ctx, p, domain.PermWrite)
	if err != nil {
		return nil, err
	}
	if len(writable) == 0 {
		return nil, domain.Forbiddenf("no project grants write permission to this caller")
	}
	var matched []authz.ProjectAccess
	var reasons []string
	if !wc.IsZero() {
		for _, pa := range writable {
			for _, b := range pa.Project.Bindings {
				if BindingMatches(b, wc) {
					matched = append(matched, pa)
					reasons = append(reasons, fmt.Sprintf("binding %s:%s", b.Type, b.Pattern))
					break
				}
			}
		}
	}
	switch {
	case len(matched) == 1:
		return &WriteTarget{Access: matched[0], Reason: reasons[0]}, nil
	case len(matched) > 1:
		return nil, ambiguous("several writable projects are bound to this repository/directory", matched)
	case len(writable) == 1:
		return &WriteTarget{Access: writable[0], Reason: "only writable project"}, nil
	}
	var global []authz.ProjectAccess
	for _, pa := range writable {
		if len(pa.Project.Bindings) == 0 {
			global = append(global, pa)
		}
	}
	if len(global) == 1 {
		return &WriteTarget{Access: global[0], Reason: "only writable global project (no bindings)"}, nil
	}
	return nil, ambiguous("cannot choose a project automatically", writable)
}

func ambiguous(why string, cands []authz.ProjectAccess) error {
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
		lines = append(lines, fmt.Sprintf("%s (id %s; %s)", pa.Project.Name, pa.Project.ID, desc))
	}
	sort.Strings(lines)
	return domain.Invalidf("%s; pass project explicitly. Candidates: %s", why, strings.Join(lines, "; "))
}
