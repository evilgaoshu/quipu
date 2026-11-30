package main

import (
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

var (
	linkAttr = regexp.MustCompile(`\s(?:href|src)="([^"]*)"`)
	idAttr   = regexp.MustCompile(`\sid="([^"]+)"`)
)

// links returns the href and src values of an HTML page.
func links(page string) []string {
	var out []string
	for _, m := range linkAttr.FindAllStringSubmatch(page, -1) {
		out = append(out, strings.NewReplacer("&amp;", "&").Replace(m[1]))
	}
	return out
}

func ids(page string) map[string]bool {
	out := map[string]bool{}
	for _, m := range idAttr.FindAllStringSubmatch(page, -1) {
		out[m[1]] = true
	}
	return out
}

// internalPath returns the site path of a link found on page pagePath, or
// ok=false for links that leave the site.
func internalPath(pagePath, href string) (p, frag string, ok bool) {
	if href == "" || strings.HasPrefix(href, "mailto:") || strings.HasPrefix(href, "data:") || strings.HasPrefix(href, "javascript:") {
		return "", "", false
	}
	u, err := url.Parse(href)
	if err != nil {
		return "", "", false
	}
	if u.Scheme != "" || u.Host != "" {
		if u.Host != "quipumem.com" {
			return "", "", false
		}
	}
	p = u.Path
	if p == "" {
		p = pagePath
	} else if !strings.HasPrefix(p, "/") {
		dir := pagePath
		if !strings.HasSuffix(dir, "/") {
			dir = path.Dir(dir) + "/"
		}
		p = path.Join(dir, p)
		if strings.HasSuffix(u.Path, "/") {
			p += "/"
		}
	}
	return p, u.Fragment, true
}

// fileFor maps a site path to a file under root like nginx's
// try_files $uri $uri/ $uri.html.
func fileFor(root, p string) (string, bool) {
	rel := filepath.FromSlash(strings.TrimPrefix(p, "/"))
	cands := []string{filepath.Join(root, rel)}
	if strings.HasSuffix(p, "/") || p == "" {
		cands = []string{filepath.Join(root, rel, "index.html")}
	} else {
		cands = append(cands, filepath.Join(root, rel, "index.html"), filepath.Join(root, rel+".html"))
	}
	for _, c := range cands {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c, true
		}
	}
	return "", false
}

// CheckDir checks every internal link and fragment of the HTML pages under
// root (a staged site).
func CheckDir(root string) (int, []string, error) {
	pagesSeen := 0
	var broken []string
	cache := map[string]map[string]bool{}
	idsOf := func(file string) map[string]bool {
		if m, ok := cache[file]; ok {
			return m
		}
		b, _ := os.ReadFile(file)
		m := ids(string(b))
		cache[file] = m
		return m
	}
	err := filepath.WalkDir(root, func(file string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(file, ".html") {
			return err
		}
		rel, _ := filepath.Rel(root, file)
		pagePath := "/" + filepath.ToSlash(rel)
		if strings.HasSuffix(pagePath, "/index.html") {
			pagePath = strings.TrimSuffix(pagePath, "index.html")
		}
		b, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		pagesSeen++
		for _, href := range links(string(b)) {
			p, frag, ok := internalPath(pagePath, href)
			if !ok {
				continue
			}
			target, found := fileFor(root, p)
			if !found {
				broken = append(broken, fmt.Sprintf("%s: %s (no such page)", pagePath, href))
				continue
			}
			if frag != "" && strings.HasSuffix(target, ".html") && !idsOf(target)[frag] {
				broken = append(broken, fmt.Sprintf("%s: %s (no #%s on the page)", pagePath, href, frag))
			}
		}
		return nil
	})
	sort.Strings(broken)
	return pagesSeen, broken, err
}

// Crawl fetches start and every same-site page it links to under the same
// path prefix, checks that all same-site links on those pages answer 200,
// and that fragments exist.
func Crawl(start string) (int, []string, error) {
	base, err := url.Parse(start)
	if err != nil {
		return 0, nil, err
	}
	client := &http.Client{Timeout: 20 * time.Second}
	type result struct {
		status int
		body   string
		ctype  string
	}
	fetched := map[string]result{}
	fetch := func(u string) result {
		if r, ok := fetched[u]; ok {
			return r
		}
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		req.Header.Set("User-Agent", "quipu-docs-linkcheck")
		resp, err := client.Do(req)
		r := result{}
		if err == nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
			resp.Body.Close()
			r = result{status: resp.StatusCode, body: string(b), ctype: resp.Header.Get("Content-Type")}
		}
		fetched[u] = r
		return r
	}
	abs := func(p string) string { return base.Scheme + "://" + base.Host + p }

	queue := []string{base.Path}
	seen := map[string]bool{base.Path: true}
	var broken []string
	crawled := 0
	for len(queue) > 0 && crawled < 500 {
		pagePath := queue[0]
		queue = queue[1:]
		r := fetch(abs(pagePath))
		crawled++
		if r.status != http.StatusOK {
			broken = append(broken, fmt.Sprintf("%s: status %d", pagePath, r.status))
			continue
		}
		for _, href := range links(r.body) {
			p, frag, ok := internalPath(pagePath, href)
			if !ok {
				continue
			}
			u, _ := url.Parse(href)
			target := abs(p)
			if u != nil && u.RawQuery != "" {
				target += "?" + u.RawQuery
			}
			tr := fetch(target)
			if tr.status != http.StatusOK {
				broken = append(broken, fmt.Sprintf("%s: %s (status %d)", pagePath, href, tr.status))
				continue
			}
			isHTML := strings.HasPrefix(tr.ctype, "text/html")
			if frag != "" && isHTML && !ids(tr.body)[frag] {
				broken = append(broken, fmt.Sprintf("%s: %s (no #%s on the page)", pagePath, href, frag))
			}
			if isHTML && strings.HasPrefix(p, base.Path) && !seen[p] {
				seen[p] = true
				queue = append(queue, p)
			}
		}
	}
	sort.Strings(broken)
	return crawled, broken, nil
}
