package main

import (
	"bytes"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Heading is an entry of a page's table of contents.
type Heading struct {
	Level int
	ID    string
	Text  string
}

// slugger generates GitHub-compatible heading ids, so that links written
// for GitHub (configuration.md#capture) keep working on the site.
type slugger struct{ seen map[string]int }

func newSlugger() *slugger { return &slugger{seen: map[string]int{}} }

// slug is GitHub's algorithm: lower case, drop everything but letters,
// digits, spaces, hyphens and underscores, spaces to hyphens.
func slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('-')
		}
	}
	return b.String()
}

func (s *slugger) next(text string) string {
	id := slug(text)
	if id == "" {
		id = "section"
	}
	n := s.seen[id]
	s.seen[id] = n + 1
	if n > 0 {
		return fmt.Sprintf("%s-%d", id, n)
	}
	return id
}

// Generate implements parser.IDs.
func (s *slugger) Generate(value []byte, _ ast.NodeKind) []byte {
	return []byte(s.next(plainMarkdown(string(value))))
}

// Put implements parser.IDs.
func (s *slugger) Put(value []byte) { s.seen[string(value)]++ }

var mdLink = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)

// plainMarkdown strips inline markup from a heading's source text.
func plainMarkdown(s string) string {
	s = mdLink.ReplaceAllString(s, "$1")
	return strings.NewReplacer("`", "", "*", "").Replace(s)
}

// linkResolver maps a link found in a source file to its URL on the site.
type linkResolver func(source, dest string) string

// rewriter is an AST transformer that rewrites link destinations and
// collects the headings.
type rewriter struct {
	source   string
	resolve  linkResolver
	headings []Heading
}

func (rw *rewriter) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	src := reader.Source()
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch v := n.(type) {
		case *ast.Link:
			v.Destination = []byte(rw.resolve(rw.source, string(v.Destination)))
		case *ast.Image:
			v.Destination = []byte(rw.resolve(rw.source, string(v.Destination)))
		case *ast.Heading:
			if v.Level == 2 || v.Level == 3 {
				id, _ := v.AttributeString("id")
				idb, _ := id.([]byte)
				rw.headings = append(rw.headings, Heading{Level: v.Level, ID: string(idb), Text: nodeText(v, src)})
			}
		}
		return ast.WalkContinue, nil
	})
}

// nodeText is the plain text of an inline subtree.
func nodeText(n ast.Node, src []byte) string {
	var b strings.Builder
	_ = ast.Walk(n, func(c ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		switch t := c.(type) {
		case *ast.Text:
			b.Write(t.Segment.Value(src))
			if t.SoftLineBreak() {
				b.WriteByte(' ')
			}
		case *ast.String:
			b.Write(t.Value)
		}
		return ast.WalkContinue, nil
	})
	return b.String()
}

// Rendered is a converted Markdown document.
type Rendered struct {
	HTML     string
	Headings []Heading
}

// renderMarkdown converts src (from the repository file source) to HTML.
// Raw HTML in the source is dropped (goldmark's safe default).
func renderMarkdown(source string, src []byte, resolve linkResolver) (Rendered, error) {
	rw := &rewriter{source: source, resolve: resolve}
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM),
		goldmark.WithParserOptions(
			parser.WithAutoHeadingID(),
			parser.WithASTTransformers(util.Prioritized(rw, 100)),
		),
	)
	var buf bytes.Buffer
	ctx := parser.NewContext(parser.WithIDs(newSlugger()))
	if err := md.Convert(src, &buf, parser.WithContext(ctx)); err != nil {
		return Rendered{}, err
	}
	html := buf.String()
	// Wide tables scroll inside their own box on small screens.
	html = strings.ReplaceAll(html, "<table>", `<div class="table-wrap"><table>`)
	html = strings.ReplaceAll(html, "</table>", "</table></div>")
	return Rendered{HTML: html, Headings: rw.headings}, nil
}

// renderInline renders a short Markdown text (a description) without the
// enclosing paragraph when it is a single one.
func renderInline(src string, resolve linkResolver) string {
	if strings.TrimSpace(src) == "" {
		return ""
	}
	r, err := renderMarkdown("docs/openapi.yaml", []byte(src), resolve)
	if err != nil {
		return htmlEscape(src)
	}
	h := strings.TrimSpace(r.HTML)
	if strings.Count(h, "<p>") == 1 && strings.HasPrefix(h, "<p>") && strings.HasSuffix(h, "</p>") {
		h = strings.TrimSuffix(strings.TrimPrefix(h, "<p>"), "</p>")
	}
	return h
}

func htmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// splitMarkdown splits a document at its "## " headings (outside code
// fences). The text before the first one has the key "".
func splitMarkdown(src string) (order []string, parts map[string]string) {
	parts = map[string]string{}
	cur := ""
	order = append(order, cur)
	var b strings.Builder
	fence := false
	for _, line := range strings.SplitAfter(src, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			fence = !fence
		}
		if !fence && strings.HasPrefix(line, "## ") {
			parts[cur] = b.String()
			b.Reset()
			cur = strings.TrimSpace(strings.TrimPrefix(line, "## "))
			order = append(order, cur)
		}
		b.WriteString(line)
	}
	parts[cur] = b.String()
	return order, parts
}

// stripTitle removes a leading "# Title" line.
func stripTitle(src string) string {
	s := strings.TrimLeft(src, "\n")
	if strings.HasPrefix(s, "# ") {
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			return s[i+1:]
		}
		return ""
	}
	return src
}

// headingIDs lists the ids of all headings (levels 1–6) in Markdown, in the
// order GitHub would assign them.
func headingIDs(src string) []string {
	s := newSlugger()
	var out []string
	fence := false
	for _, line := range strings.Split(src, "\n") {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			fence = !fence
			continue
		}
		if fence || !strings.HasPrefix(line, "#") {
			continue
		}
		t := strings.TrimLeft(line, "#")
		if len(line)-len(t) > 6 || !strings.HasPrefix(t, " ") {
			continue
		}
		out = append(out, s.next(plainMarkdown(strings.TrimSpace(t))))
	}
	return out
}

// isExternal reports whether dest has a URL scheme or is protocol-relative.
func isExternal(dest string) bool {
	if strings.HasPrefix(dest, "//") {
		return true
	}
	u, err := url.Parse(dest)
	return err == nil && u.Scheme != ""
}

// cleanRepoPath resolves dest relative to the directory of source.
func cleanRepoPath(source, dest string) string {
	if strings.HasPrefix(dest, "/") {
		return strings.TrimPrefix(path.Clean(dest), "/")
	}
	return path.Clean(path.Join(path.Dir(source), dest))
}
