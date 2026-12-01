package main

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// built is a page ready for the layout.
type built struct {
	Page
	Body     template.HTML
	Headings []Heading
}

// Build stages site/public into out and writes the documentation under
// out/docs.
func Build(repo, out, version string) error {
	if err := resetOutput(out); err != nil {
		return err
	}
	if err := copyTree(filepath.Join(repo, "site", "public"), out, version); err != nil {
		return fmt.Errorf("stage site/public: %w", err)
	}
	docs := filepath.Join(out, "docs")
	if err := os.MkdirAll(docs, 0o755); err != nil {
		return err
	}

	readme, err := os.ReadFile(filepath.Join(repo, "README.md"))
	if err != nil {
		return err
	}
	order, parts := splitMarkdown(string(readme))
	readmeAnchors := readmeAnchorPages(order, parts)
	resolve := newResolver(readmeAnchors)

	var all []built
	for _, p := range pages {
		var r Rendered
		switch {
		case p.OpenAPI:
			raw, err := os.ReadFile(filepath.Join(repo, p.Source))
			if err != nil {
				return err
			}
			if r, err = renderOpenAPI(raw, resolve); err != nil {
				return fmt.Errorf("%s: %w", p.Source, err)
			}
			if err := os.WriteFile(filepath.Join(docs, "openapi.yaml"), raw, 0o644); err != nil {
				return err
			}
		case len(p.Readme) > 0:
			var b strings.Builder
			for _, sec := range p.Readme {
				body, ok := parts[sec]
				if !ok {
					return fmt.Errorf("README.md has no section %q", sec)
				}
				if sec == "" {
					body = stripTitle(body)
				} else if len(p.Readme) == 1 {
					// The section heading is the page title.
					body = body[strings.IndexByte(body, '\n')+1:]
				}
				b.WriteString(body)
				b.WriteString("\n")
			}
			if r, err = renderMarkdown(p.Source, []byte(b.String()), resolve); err != nil {
				return err
			}
		default:
			raw, err := os.ReadFile(filepath.Join(repo, p.Source))
			if err != nil {
				return err
			}
			if r, err = renderMarkdown(p.Source, []byte(stripTitle(string(raw))), resolve); err != nil {
				return fmt.Errorf("%s: %w", p.Source, err)
			}
		}
		// The site sits behind Cloudflare, whose email obfuscation rewrites
		// anything shaped like an address (git@github.com in examples) into a
		// /cdn-cgi/ link. The markers turn that off for the page body; they
		// must live in the body value because html/template drops comments
		// written in the layout.
		all = append(all, built{Page: p, Body: template.HTML("<!--email_off-->" + r.HTML + "<!--/email_off-->"), Headings: r.Headings})
	}

	var index []searchEntry
	for _, b := range all {
		dir := filepath.Join(docs, filepath.FromSlash(b.Slug))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		f, err := os.Create(filepath.Join(dir, "index.html"))
		if err != nil {
			return err
		}
		err = layout.Execute(f, layoutData{Page: b, Nav: navFor(b.Page), Version: version})
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("render %s: %w", b.URL(), err)
		}
		index = append(index, searchEntries(b)...)
	}
	idx, err := json.Marshal(index)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(docs, "search-index.json"), idx, 0o644); err != nil {
		return err
	}
	return writeSitemap(out)
}

// readmeAnchorPages maps each README heading id to the page it ends up on.
func readmeAnchorPages(order []string, parts map[string]string) map[string]string {
	var full strings.Builder
	owner := []string{}
	for _, sec := range order {
		page := ""
		for _, p := range pages {
			for _, s := range p.Readme {
				if s == sec {
					page = p.URL()
				}
			}
		}
		for range headingIDs(parts[sec]) {
			owner = append(owner, page)
		}
		full.WriteString(parts[sec])
	}
	out := map[string]string{}
	for i, id := range headingIDs(full.String()) {
		if i < len(owner) && owner[i] != "" {
			out[id] = owner[i]
		}
	}
	// A page made from one section is the target of the section's anchor.
	for _, p := range pages {
		if len(p.Readme) == 1 && p.Readme[0] != "" {
			out[slug(p.Readme[0])] = p.URL() + "#"
		}
	}
	return out
}

// newResolver maps links in repository files to site URLs: other published
// documents become their pages, everything else in the repository links to
// GitHub.
func newResolver(readmeAnchors map[string]string) linkResolver {
	bySource := map[string]string{}
	for _, p := range pages {
		if len(p.Readme) == 0 {
			bySource[p.Source] = p.URL()
		}
	}
	bySource["docs/api.md"] = "/docs/api/" // the Chinese contract; the site renders openapi.yaml
	var resolve linkResolver
	resolve = func(source, dest string) string {
		if strings.HasPrefix(dest, blobURL) {
			// GitHub links to published documents stay on the site.
			if u := resolve("", "/"+strings.TrimPrefix(dest, blobURL)); strings.HasPrefix(u, "/docs/") {
				return u
			}
			return dest
		}
		if dest == "" || isExternal(dest) {
			return dest
		}
		target, frag, _ := strings.Cut(dest, "#")
		if target == "" && source != "README.md" {
			return dest // same page
		}
		repoPath := source
		if target != "" {
			repoPath = cleanRepoPath(source, target)
		}
		if repoPath == "README.md" {
			if frag == "" {
				return "/docs/"
			}
			if u, ok := readmeAnchors[frag]; ok {
				if strings.HasSuffix(u, "#") {
					return strings.TrimSuffix(u, "#")
				}
				return u + "#" + frag
			}
			return githubURL + "#" + frag
		}
		if repoPath == "docs/openapi.yaml" {
			return "/docs/openapi.yaml"
		}
		if u, ok := bySource[repoPath]; ok {
			if frag != "" {
				return u + "#" + frag
			}
			return u
		}
		if target == "" {
			return "#" + frag
		}
		u := blobURL + repoPath
		if frag != "" {
			u += "#" + frag
		}
		return u
	}
	return resolve
}

// ---- search index ----

type searchEntry struct {
	Title   string `json:"t"`
	Section string `json:"s,omitempty"`
	URL     string `json:"u"`
	Text    string `json:"x"`
}

var (
	headingTag = regexp.MustCompile(`(?s)<h([23])[^>]*\bid="([^"]+)"[^>]*>(.*?)</h[23]>`)
	anyTag     = regexp.MustCompile(`(?s)<[^>]+>`)
	spaces     = regexp.MustCompile(`\s+`)
)

func plainHTML(s string) string {
	s = anyTag.ReplaceAllString(s, " ")
	s = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&quot;", `"`, "&#39;", "'", "&amp;", "&").Replace(s)
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}

// searchEntries splits a page at its h2/h3 headings.
func searchEntries(b built) []searchEntry {
	body := string(b.Body)
	locs := headingTag.FindAllStringSubmatchIndex(body, -1)
	limit := func(s string) string {
		if r := []rune(s); len(r) > 600 {
			return string(r[:600])
		}
		return s
	}
	out := []searchEntry{{Title: b.Title, URL: b.URL(), Text: limit(plainHTML(body[:firstOr(locs, len(body))]))}}
	for i, l := range locs {
		end := len(body)
		if i+1 < len(locs) {
			end = locs[i+1][0]
		}
		out = append(out, searchEntry{
			Title:   b.Title,
			Section: plainHTML(body[l[6]:l[7]]),
			URL:     b.URL() + "#" + body[l[4]:l[5]],
			Text:    limit(plainHTML(body[l[1]:end])),
		})
	}
	return out
}

func firstOr(locs [][]int, def int) int {
	if len(locs) > 0 {
		return locs[0][0]
	}
	return def
}

// ---- files ----

func writeSitemap(out string) error {
	var b strings.Builder
	b.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n<urlset xmlns=\"http://www.sitemaps.org/schemas/sitemap/0.9\">\n")
	b.WriteString("  <url><loc>" + siteURL + "/</loc></url>\n")
	for _, p := range pages {
		b.WriteString("  <url><loc>" + siteURL + p.URL() + "</loc></url>\n")
	}
	b.WriteString("</urlset>\n")
	return os.WriteFile(filepath.Join(out, "sitemap.xml"), []byte(b.String()), 0o644)
}

// outputMarker marks a directory as docsgen output, which Build may empty.
const outputMarker = ".docsgen-output"

// resetOutput empties out so that files removed from the sources do not
// linger, refusing directories that docsgen did not create.
func resetOutput(out string) error {
	ents, err := os.ReadDir(out)
	switch {
	case os.IsNotExist(err):
	case err != nil:
		return err
	case len(ents) > 0:
		if _, err := os.Stat(filepath.Join(out, outputMarker)); err != nil {
			return fmt.Errorf("refusing to overwrite %s: not empty and not made by docsgen", out)
		}
		if err := os.RemoveAll(out); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(out, outputMarker), nil, 0o644)
}

// copyTree copies src into dst, skipping dot files. In HTML files the
// asset cache-busting token ?v=dev becomes ?v=<version>.
func copyTree(src, dst, version string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if strings.HasPrefix(path.Base(filepath.ToSlash(rel)), ".") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if strings.HasSuffix(p, ".html") {
			b = []byte(strings.ReplaceAll(string(b), "?v=dev", "?v="+version))
		}
		return os.WriteFile(target, b, 0o644)
	})
}
