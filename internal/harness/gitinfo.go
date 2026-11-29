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
}

// ReadGit finds the git repository containing dir and reads its origin
// remote and current branch by parsing .git files directly (no git
// process: hooks must be fast). It supports linked worktrees and
// submodules (".git" files with "gitdir:"). ok is false outside a
// repository.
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
			info := GitInfo{Root: d}
			info.Branch = readHead(gitDir)
			info.Remote = readRemote(commonDir(gitDir))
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

func readHead(gitDir string) string {
	b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
	if err != nil {
		return ""
	}
	head := strings.TrimSpace(string(b))
	if ref, ok := strings.CutPrefix(head, "ref:"); ok {
		return strings.TrimPrefix(strings.TrimSpace(ref), "refs/heads/")
	}
	return "" // detached HEAD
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
