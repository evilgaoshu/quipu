package harness

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// GitInfo is the repository context of a directory.
type GitInfo struct {
	Root   string // working tree root
	Remote string // URL of origin (or the first remote), as configured
	Branch string // current branch; "" when detached
	Commit string // HEAD commit SHA (lowercase hex); "" when unborn/unknown
}

// ReadGit finds the git repository containing dir and reads its origin
// remote, current branch and HEAD commit by parsing .git files directly (no
// git process: hooks must be fast). It supports linked worktrees, submodules
// (".git" files with "gitdir:"), detached HEADs and packed-refs. ok is false
// outside a repository.
func ReadGit(dir string) (GitInfo, bool) {
	if dir == "" {
		return GitInfo{}, false
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return GitInfo{}, false
	}
	for d := dir; ; d = filepath.Dir(d) {
		dotgit := filepath.Join(d, ".git")
		if st, err := os.Stat(dotgit); err == nil {
			gitDir := dotgit
			if !st.IsDir() {
				gitDir = readGitFile(dotgit, d)
				if gitDir == "" {
					return GitInfo{}, false
				}
			}
			common := commonDir(gitDir)
			info := GitInfo{Root: d}
			info.Branch, info.Commit = readHead(gitDir, common)
			info.Remote = readRemote(common)
			return info, true
		}
		if parent := filepath.Dir(d); parent == d {
			return GitInfo{}, false
		}
	}
}

// readGitFile resolves a "gitdir: <path>" file.
func readGitFile(path, base string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line := strings.TrimSpace(string(b))
	if !strings.HasPrefix(line, "gitdir:") {
		return ""
	}
	p := strings.TrimSpace(strings.TrimPrefix(line, "gitdir:"))
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return p
}

// commonDir returns the directory holding config for a (possibly linked
// worktree) git dir.
func commonDir(gitDir string) string {
	b, err := os.ReadFile(filepath.Join(gitDir, "commondir"))
	if err != nil {
		return gitDir
	}
	p := strings.TrimSpace(string(b))
	if !filepath.IsAbs(p) {
		p = filepath.Join(gitDir, p)
	}
	return filepath.Clean(p)
}

func readHead(gitDir, common string) (branch, commit string) {
	b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return "", ""
	}
	head := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(head, "ref:"); ok {
		refName := strings.TrimSpace(ref)
		branch = strings.TrimPrefix(refName, "refs/heads/")
		commit = resolveRef(gitDir, common, refName, 0)
		return branch, commit
	}
	return "", normalizeSHA(head) // detached HEAD
}

func resolveRef(gitDir, common, refName string, depth int) string {
	if refName == "" || depth >= 4 {
		return ""
	}
	// Reject traversal outside gitDir/commonDir.
	if strings.Contains(refName, "..") || filepath.IsAbs(refName) {
		return ""
	}
	rel := filepath.FromSlash(refName)
	for _, base := range []string{gitDir, common} {
		if base == "" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(base, rel))
		if err != nil {
			continue
		}
		val := strings.TrimSpace(string(b))
		if next, ok := strings.CutPrefix(val, "ref:"); ok {
			return resolveRef(gitDir, common, strings.TrimSpace(next), depth+1)
		}
		if sha := normalizeSHA(val); sha != "" {
			return sha
		}
	}
	return readPackedRef(common, refName)
}

func readPackedRef(common, refName string) string {
	if common == "" {
		return ""
	}
	f, err := os.Open(filepath.Join(common, "packed-refs"))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == '^' {
			continue
		}
		sha, name, ok := strings.Cut(line, " ")
		if !ok {
			continue
		}
		if strings.TrimSpace(name) == refName {
			return normalizeSHA(sha)
		}
	}
	return ""
}

func normalizeSHA(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) != 40 && len(s) != 64 {
		return ""
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return ""
		}
	}
	return s
}

// readRemote returns the url of [remote "origin"], else the first remote.
func readRemote(dir string) string {
	f, err := os.Open(filepath.Join(dir, "config"))
	if err != nil {
		return ""
	}
	defer f.Close()
	var section, first, origin string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || line[0] == '#' || line[0] == ';' {
			continue
		}
		if line[0] == '[' {
			section = strings.TrimSpace(strings.Trim(line, "[]"))
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok || !strings.EqualFold(strings.TrimSpace(k), "url") || !strings.HasPrefix(section, "remote ") {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"`)
		name := strings.Trim(strings.TrimSpace(strings.TrimPrefix(section, "remote ")), `"`)
		if first == "" {
			first = v
		}
		if name == "origin" && origin == "" {
			origin = v
		}
	}
	if origin != "" {
		return origin
	}
	return first
}
