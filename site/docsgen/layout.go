package main

import "html/template"

type navLink struct {
	Title   string
	URL     string
	Current bool
}

type navSection struct {
	Title string
	Links []navLink
}

type layoutData struct {
	Page    built
	Nav     []navSection
	Version string
}

func navFor(cur Page) []navSection {
	var out []navSection
	for _, s := range sections {
		sec := navSection{Title: s}
		for _, p := range pages {
			if p.Section == s {
				sec.Links = append(sec.Links, navLink{Title: p.Title, URL: p.URL(), Current: p.Slug == cur.Slug})
			}
		}
		out = append(out, sec)
	}
	return out
}

var layout = template.Must(template.New("page").Funcs(template.FuncMap{
	"canonical": func(p built) string { return siteURL + p.URL() },
	"source":    func(p built) string { return blobURL + p.Source },
}).Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>{{.Page.Title}} — Quipu docs</title>
  <meta name="description" content="{{.Page.Description}}">
  <link rel="canonical" href="{{canonical .Page}}">
  <meta name="color-scheme" content="light dark">
  <link rel="icon" href="/assets/favicon.svg?v={{.Version}}" type="image/svg+xml">
  <link rel="icon" href="/assets/favicon-32.png?v={{.Version}}" sizes="32x32" type="image/png">
  <link rel="apple-touch-icon" href="/assets/apple-touch-icon.png?v={{.Version}}">
  <meta property="og:type" content="article">
  <meta property="og:site_name" content="Quipu">
  <meta property="og:title" content="{{.Page.Title}} — Quipu docs">
  <meta property="og:description" content="{{.Page.Description}}">
  <meta property="og:url" content="{{canonical .Page}}">
  <meta property="og:image" content="https://quipumem.com/assets/og.png">
  <meta name="twitter:card" content="summary_large_image">
  <link rel="stylesheet" href="/assets/style.css?v={{.Version}}">
  <link rel="stylesheet" href="/assets/docs.css?v={{.Version}}">
  <script src="/assets/init.js?v={{.Version}}"></script>
  <script src="/assets/main.js?v={{.Version}}" defer></script>
  <script src="/assets/docs.js?v={{.Version}}" defer></script>
</head>
<body data-page="doc" class="docs">
<a class="skip" href="#main" data-i18n="skip">Skip to content</a>
<header class="site-header">
  <div class="wrap header-inner">
    <a class="brand" href="/" aria-label="Quipu home">
      <img src="/assets/favicon.svg?v={{.Version}}" alt="" width="28" height="28">
      <span>Quipu</span>
    </a>
    <nav aria-label="Main" class="nav">
      <a href="/#why" data-i18n="nav.why">Why</a>
      <a href="/#features" data-i18n="nav.features">Features</a>
      <a href="/docs/quickstart/" data-i18n="nav.quickstart">Quickstart</a>
      <a href="/#roadmap" data-i18n="nav.roadmap">Roadmap</a>
      <a href="/docs/" aria-current="page" data-i18n="nav.docs">Docs</a>
      <a href="https://demo.quipumem.com" data-i18n="nav.demo">Demo</a>
    </nav>
    <div class="header-actions">
      <button type="button" class="icon-btn" id="lang-toggle" lang="zh-CN" aria-label="切换到中文">中文</button>
      <button type="button" class="icon-btn" id="theme-toggle" aria-label="Toggle dark theme" data-i18n-aria="theme.toggle">
        <svg class="i-sun" viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><circle cx="12" cy="12" r="4.5" fill="none" stroke="currentColor" stroke-width="1.8"/><path d="M12 2v2.5M12 19.5V22M2 12h2.5M19.5 12H22M4.9 4.9l1.8 1.8M17.3 17.3l1.8 1.8M4.9 19.1l1.8-1.8M17.3 6.7l1.8-1.8" stroke="currentColor" stroke-width="1.8" stroke-linecap="round"/></svg>
        <svg class="i-moon" viewBox="0 0 24 24" width="18" height="18" aria-hidden="true"><path d="M20 14.5A8 8 0 0 1 9.5 4a8 8 0 1 0 10.5 10.5z" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linejoin="round"/></svg>
      </button>
    </div>
  </div>
</header>
<div class="docs-layout wrap">
  <aside class="docs-sidebar" id="docs-sidebar">
    <button type="button" class="docs-menu-btn" aria-expanded="false" aria-controls="docs-nav">Menu</button>
    <div class="docs-sidebar-inner" id="docs-nav">
      <form class="docs-search" role="search" action="/docs/">
        <label class="sr-only" for="docs-q">Search the documentation</label>
        <input type="search" id="docs-q" placeholder="Search docs" autocomplete="off" spellcheck="false" aria-describedby="docs-search-hint" aria-controls="docs-results">
        <span id="docs-search-hint" class="sr-only">Results appear below as you type. Press slash to focus.</span>
        <div id="docs-results" class="docs-results" aria-live="polite" hidden></div>
      </form>
      <nav aria-label="Documentation">
        {{- range .Nav}}
        <p class="docs-nav-title">{{.Title}}</p>
        <ul>
          {{- range .Links}}
          <li><a href="{{.URL}}"{{if .Current}} aria-current="page"{{end}}>{{.Title}}</a></li>
          {{- end}}
        </ul>
        {{- end}}
      </nav>
    </div>
  </aside>
  <main id="main" class="docs-main">
    <p class="docs-lang-note" lang="zh-CN">文档目前只有英文版。</p>
    <article class="docs-content">
      <p class="eyebrow">{{.Page.Section}}</p>
      <h1>{{.Page.Title}}</h1>
      {{.Page.Body}}
      <p class="docs-source">Source: <a href="{{source .Page}}">{{.Page.Source}}</a> · Documentation is available in English only for now.</p>
    </article>
  </main>
  {{- if .Page.Headings}}
  <nav class="docs-toc" aria-label="On this page">
    <p class="docs-nav-title">On this page</p>
    <ul>
      {{- range .Page.Headings}}
      <li class="toc-h{{.Level}}"><a href="#{{.ID}}">{{.Text}}</a></li>
      {{- end}}
    </ul>
  </nav>
  {{- end}}
</div>
<footer class="site-footer">
  <div class="band thin" aria-hidden="true"></div>
  <div class="wrap footer-inner">
    <p><span class="brand-sm">Quipu</span> · <span data-i18n="footer.license">Released under the <a href="https://github.com/evilgaoshu/quipu/blob/main/LICENSE">Apache-2.0</a> license.</span></p>
    <nav aria-label="Footer" class="footer-nav"><a href="https://demo.quipumem.com" data-i18n="nav.demo">Demo</a> <a href="/docs/">Docs</a> <a href="/docs/openapi.yaml">OpenAPI</a> <a href="https://github.com/evilgaoshu/quipu">GitHub</a></nav>
  </div>
</footer>
</body>
</html>
`))
