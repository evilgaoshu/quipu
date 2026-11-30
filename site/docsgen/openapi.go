package main

import (
	"fmt"
	"strings"

	"go.yaml.in/yaml/v3"
)

// node helpers over a yaml.v3 document (order-preserving).

func get(n *yaml.Node, key string) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func str(n *yaml.Node, key string) string {
	if v := get(n, key); v != nil && v.Kind == yaml.ScalarNode {
		return v.Value
	}
	return ""
}

// pairs returns the key/value pairs of a mapping in document order.
func pairs(n *yaml.Node) [][2]*yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	var out [][2]*yaml.Node
	for i := 0; i+1 < len(n.Content); i += 2 {
		out = append(out, [2]*yaml.Node{n.Content[i], n.Content[i+1]})
	}
	return out
}

func items(n *yaml.Node) []*yaml.Node {
	if n == nil || n.Kind != yaml.SequenceNode {
		return nil
	}
	return n.Content
}

type apiDoc struct {
	root    *yaml.Node
	resolve linkResolver
	b       strings.Builder
}

func (d *apiDoc) w(format string, args ...any) { fmt.Fprintf(&d.b, format, args...) }

func (d *apiDoc) md(s string) string { return renderInline(s, d.resolve) }

// ref resolves a local $ref ("#/components/parameters/ID").
func (d *apiDoc) ref(n *yaml.Node) *yaml.Node {
	r := str(n, "$ref")
	if r == "" {
		return n
	}
	cur := d.root
	for _, part := range strings.Split(strings.TrimPrefix(r, "#/"), "/") {
		cur = get(cur, part)
	}
	if cur == nil {
		return n
	}
	return cur
}

func refName(r string) string { return r[strings.LastIndexByte(r, '/')+1:] }

// typeHTML describes a schema in one line, linking component schemas.
func (d *apiDoc) typeHTML(n *yaml.Node) string {
	if n == nil {
		return "any"
	}
	if r := str(n, "$ref"); r != "" {
		name := refName(r)
		return fmt.Sprintf(`<a href="#schema-%s">%s</a>`, name, name)
	}
	if alts := items(get(n, "oneOf")); len(alts) > 0 {
		var parts []string
		for _, a := range alts {
			parts = append(parts, d.typeHTML(a))
		}
		return strings.Join(parts, " or ")
	}
	t := str(n, "type")
	if enum := items(get(n, "enum")); len(enum) > 0 {
		var vals []string
		for _, e := range enum {
			vals = append(vals, "<code>"+htmlEscape(e.Value)+"</code>")
		}
		return strings.Join(vals, " | ")
	}
	switch t {
	case "array":
		return "array of " + d.typeHTML(get(n, "items"))
	case "object":
		if ap := get(n, "additionalProperties"); ap != nil && ap.Kind == yaml.MappingNode {
			return "map of " + d.typeHTML(ap)
		}
		return "object"
	case "string":
		if f := str(n, "format"); f != "" {
			return "string (" + f + ")"
		}
		if str(n, "contentMediaType") != "" {
			return "binary"
		}
		return "string"
	case "":
		return "any"
	}
	return t
}

// constraints lists defaults and bounds of a schema.
func constraints(n *yaml.Node) string {
	var parts []string
	if v := str(n, "default"); v != "" {
		parts = append(parts, "default <code>"+htmlEscape(v)+"</code>")
	}
	lo, hi := str(n, "minimum"), str(n, "maximum")
	switch {
	case lo != "" && hi != "":
		parts = append(parts, lo+"–"+hi)
	case hi != "":
		parts = append(parts, "at most "+hi)
	}
	if v := str(n, "maxLength"); v != "" {
		parts = append(parts, "at most "+v+" characters")
	}
	if v := str(n, "minLength"); v != "" {
		parts = append(parts, "at least "+v+" characters")
	}
	if len(parts) == 0 {
		return ""
	}
	return ` <span class="api-constraint">(` + strings.Join(parts, ", ") + `)</span>`
}

// propertiesTable renders an object schema's properties.
func (d *apiDoc) propertiesTable(n *yaml.Node) {
	props := pairs(get(n, "properties"))
	if len(props) == 0 {
		return
	}
	required := map[string]bool{}
	for _, r := range items(get(n, "required")) {
		required[r.Value] = true
	}
	d.w("<div class=\"table-wrap\"><table class=\"api-table\">\n<thead><tr><th>Field</th><th>Type</th><th>Description</th></tr></thead>\n<tbody>\n")
	for _, p := range props {
		name, s := p[0].Value, p[1]
		req := ""
		if required[name] {
			req = ` <span class="api-req">required</span>`
		}
		d.w("<tr><td><code>%s</code>%s</td><td>%s</td><td>%s%s</td></tr>\n", htmlEscape(name), req, d.typeHTML(s), d.md(str(s, "description")), constraints(s))
	}
	d.w("</tbody></table></div>\n")
}

// bodySchema renders a request or response body schema: a link for a
// component, a property table for an inline object.
func (d *apiDoc) bodySchema(s *yaml.Node) {
	if s == nil {
		return
	}
	if str(s, "$ref") != "" || get(s, "properties") == nil {
		d.w("<p>%s</p>\n", d.typeHTML(s))
		return
	}
	d.propertiesTable(s)
}

func renderOpenAPI(raw []byte, resolve linkResolver) (Rendered, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(raw, &root); err != nil {
		return Rendered{}, err
	}
	d := &apiDoc{root: &root, resolve: resolve}
	info := get(&root, "info")

	// Introduction (its "## Conventions" heading is part of the TOC).
	intro, err := renderMarkdown("docs/openapi.yaml", []byte(str(info, "description")), resolve)
	if err != nil {
		return Rendered{}, err
	}
	var heads []Heading
	for _, h := range intro.Headings {
		if h.Level == 2 {
			heads = append(heads, h)
		}
	}
	server := str(items(get(&root, "servers"))[0], "url")
	d.w(`<p class="api-meta">API version <code>%s</code> · OpenAPI %s · base URL <code>%s/v1</code> · <a href="/docs/openapi.yaml" download>openapi.yaml</a></p>`+"\n",
		htmlEscape(str(info, "version")), htmlEscape(str(&root, "openapi")), htmlEscape(server))
	d.b.WriteString(intro.HTML)

	// Operations grouped by tag, in the order of the tags list.
	type op struct {
		method, path string
		n, pathItem  *yaml.Node
	}
	byTag := map[string][]op{}
	for _, pi := range pairs(get(&root, "paths")) {
		for _, m := range pairs(pi[1]) {
			method := m[0].Value
			if method == "parameters" {
				continue
			}
			for _, t := range items(get(m[1], "tags")) {
				byTag[t.Value] = append(byTag[t.Value], op{method: method, path: pi[0].Value, n: m[1], pathItem: pi[1]})
			}
		}
	}
	for _, tag := range items(get(&root, "tags")) {
		name := str(tag, "name")
		ops := byTag[name]
		if len(ops) == 0 {
			continue
		}
		title := tagTitle(name)
		id := "tag-" + name
		heads = append(heads, Heading{Level: 2, ID: id, Text: title})
		d.w("<h2 id=\"%s\">%s</h2>\n<p>%s</p>\n", id, htmlEscape(title), d.md(str(tag, "description")))
		for _, o := range ops {
			d.operation(o.method, o.path, o.n, o.pathItem)
		}
	}

	// Schemas.
	heads = append(heads, Heading{Level: 2, ID: "schemas", Text: "Schemas"})
	d.w("<h2 id=\"schemas\">Schemas</h2>\n<p>Objects may gain fields in later 1.x versions; clients must ignore fields they do not know (see <a href=\"/docs/compatibility/\">compatibility</a>).</p>\n")
	for _, s := range pairs(get(get(&root, "components"), "schemas")) {
		name, n := s[0].Value, s[1]
		d.w("<h3 id=\"schema-%s\" class=\"api-schema\">%s</h3>\n", name, name)
		if desc := str(n, "description"); desc != "" {
			d.w("<p>%s</p>\n", d.md(desc))
		}
		if get(n, "properties") != nil {
			d.propertiesTable(n)
		} else {
			d.w("<p>Type: %s%s</p>\n", d.typeHTML(n), constraints(n))
		}
	}
	return Rendered{HTML: d.b.String(), Headings: heads}, nil
}

func tagTitle(s string) string {
	s = strings.ReplaceAll(s, "-", " and ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func (d *apiDoc) operation(method, path string, n, pathItem *yaml.Node) {
	id := "op-" + str(n, "operationId")
	m := strings.ToUpper(method)
	d.w("<section class=\"api-op\" aria-labelledby=\"%s\">\n", id)
	d.w("<h3 id=\"%s\"><span class=\"api-method api-%s\">%s</span> <code>%s</code></h3>\n", id, method, m, htmlEscape(path))
	var badges []string
	if sec := get(n, "security"); sec != nil && len(sec.Content) == 0 {
		badges = append(badges, `<span class="api-badge">public</span>`)
	}
	if str(n, "deprecated") == "true" {
		badges = append(badges, `<span class="api-badge api-deprecated">deprecated</span>`)
	}
	d.w("<p class=\"api-summary\"><strong>%s</strong> %s</p>\n", htmlEscape(str(n, "summary")), strings.Join(badges, " "))
	if desc := str(n, "description"); desc != "" {
		r, err := renderMarkdown("docs/openapi.yaml", []byte(desc), d.resolve)
		if err == nil {
			d.b.WriteString(r.HTML)
		}
	}

	params := append(append([]*yaml.Node(nil), items(get(pathItem, "parameters"))...), items(get(n, "parameters"))...)
	if len(params) > 0 {
		d.w("<h4>Parameters</h4>\n<div class=\"table-wrap\"><table class=\"api-table\">\n<thead><tr><th>Name</th><th>In</th><th>Type</th><th>Description</th></tr></thead>\n<tbody>\n")
		for _, p := range params {
			p = d.ref(p)
			req := ""
			if str(p, "required") == "true" {
				req = ` <span class="api-req">required</span>`
			}
			s := get(p, "schema")
			d.w("<tr><td><code>%s</code>%s</td><td>%s</td><td>%s</td><td>%s%s</td></tr>\n",
				htmlEscape(str(p, "name")), req, str(p, "in"), d.typeHTML(s), d.md(str(p, "description")), constraints(s))
		}
		d.w("</tbody></table></div>\n")
	}

	if rb := get(n, "requestBody"); rb != nil {
		rb = d.ref(rb)
		opt := " (optional)"
		if str(rb, "required") == "true" {
			opt = ""
		}
		d.w("<h4>Request body%s</h4>\n", opt)
		for _, c := range pairs(get(rb, "content")) {
			d.w("<p class=\"api-ctype\"><code>%s</code></p>\n", htmlEscape(c[0].Value))
			d.bodySchema(get(c[1], "schema"))
		}
	}

	d.w("<h4>Responses</h4>\n<div class=\"table-wrap\"><table class=\"api-table\">\n<thead><tr><th>Status</th><th>Description</th><th>Body</th></tr></thead>\n<tbody>\n")
	for _, r := range pairs(get(n, "responses")) {
		code, resp := r[0].Value, d.ref(r[1])
		if code == "default" {
			code = "4xx, 5xx"
		}
		var bodies []string
		for _, c := range pairs(get(resp, "content")) {
			s := get(c[1], "schema")
			t := d.typeHTML(s)
			if s != nil && str(s, "$ref") == "" && get(s, "properties") != nil {
				t = d.inlineObject(s)
			}
			bodies = append(bodies, t+` <span class="api-constraint">`+htmlEscape(c[0].Value)+`</span>`)
		}
		d.w("<tr><td><code>%s</code></td><td>%s</td><td>%s</td></tr>\n", code, d.md(str(resp, "description")), strings.Join(bodies, "<br>"))
	}
	d.w("</tbody></table></div>\n</section>\n")
}

// inlineObject renders a small inline object as {field: type, ...}.
func (d *apiDoc) inlineObject(s *yaml.Node) string {
	var parts []string
	for _, p := range pairs(get(s, "properties")) {
		parts = append(parts, "<code>"+htmlEscape(p[0].Value)+"</code>: "+d.typeHTML(p[1]))
	}
	return "{" + strings.Join(parts, ", ") + "}"
}
