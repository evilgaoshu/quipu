package main

// Page is one page of the documentation site.
type Page struct {
	// Slug is the URL segment: /docs/<slug>/ ("" is /docs/ itself).
	Slug  string
	Title string
	// Description is the meta description.
	Description string
	// Section groups pages in the sidebar.
	Section string
	// Source is the repository path the page is built from.
	Source string
	// Readme lists the README.md "## " sections to include ("" is the text
	// before the first section).
	Readme []string
	// OpenAPI renders Source as an OpenAPI 3.1 reference.
	OpenAPI bool
}

// URL is the page's path on the site.
func (p Page) URL() string {
	if p.Slug == "" {
		return "/docs/"
	}
	return "/docs/" + p.Slug + "/"
}

// sections orders the sidebar.
var sections = []string{"Getting started", "Guides", "Reference", "Project"}

// pages are the English user documents published on the site. Design
// documents (Chinese, docs/design.md and friends) stay on GitHub.
var pages = []Page{
	{Slug: "", Title: "Overview", Section: "Getting started", Source: "README.md", Readme: []string{"", "Features", "Harness support", "Security model"},
		Description: "Quipu: transparent, auditable memory for AI agents. Overview, features, harness support and security model."},
	{Slug: "quickstart", Title: "Quickstart", Section: "Getting started", Source: "README.md", Readme: []string{"Quickstart"},
		Description: "Choose between personal local or shared multi-machine/team setups, install Quipu, and connect your agent in minutes."},
	{Slug: "harness-setup", Title: "Harness setup", Section: "Guides", Source: "docs/harness-setup.md",
		Description: "Connect Claude Code, Codex CLI, Gemini CLI, Antigravity, Cursor and other MCP clients to Quipu, sign in with OAuth, use several machines with one server, and troubleshoot."},
	{Slug: "configuration", Title: "Configuration", Section: "Guides", Source: "docs/configuration.md",
		Description: "Every Quipu setting, environment variable and init option."},
	{Slug: "deploy", Title: "Deploying a shared server", Section: "Guides", Source: "docs/deploy.md",
		Description: "Run one shared Quipu server for multiple machines or a team: SQLite vs. Qdrant, Docker Compose, reverse proxy and TLS, security checklist, backups and upgrades."},
	{Slug: "api", Title: "REST API reference", Section: "Reference", Source: "docs/openapi.yaml", OpenAPI: true,
		Description: "Every endpoint of the Quipu REST API v1, rendered from the OpenAPI 3.1 specification."},
	{Slug: "api-examples", Title: "API by example", Section: "Reference", Source: "docs/api-examples.md",
		Description: "The Quipu REST API and MCP tools with curl."},
	{Slug: "compatibility", Title: "Compatibility and versioning", Section: "Reference", Source: "docs/compatibility.md",
		Description: "What Quipu 1.x promises to keep stable, how features are deprecated, and how database upgrades work."},
	{Slug: "evals", Title: "Evaluations", Section: "Project", Source: "docs/evals.md",
		Description: "How Quipu's retrieval, extraction and hook latency are evaluated, and the current results."},
	{Slug: "security", Title: "Security policy", Section: "Project", Source: "SECURITY.md",
		Description: "How to report vulnerabilities in Quipu, supported versions and how to verify releases."},
	{Slug: "changelog", Title: "Changelog", Section: "Project", Source: "CHANGELOG.md",
		Description: "Notable changes in each Quipu release."},
}

// Site constants.
const (
	siteURL   = "https://quipumem.com"
	githubURL = "https://github.com/evilgaoshu/quipu"
	blobURL   = githubURL + "/blob/main/"
)
