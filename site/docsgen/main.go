// Command docsgen builds the documentation site at quipumem.com/docs/ from
// the repository's English user documentation and docs/openapi.yaml.
//
//	go run . -repo ../.. -out ../build          # stage site/public + docs, check links
//	go run . -crawl https://quipumem.com/docs/  # check a deployed site
//
// The output directory receives a copy of site/public with the generated
// pages under docs/ (one directory per page, served as /docs/<slug>/), the
// search index docs/search-index.json, docs/openapi.yaml and a sitemap.
// Every internal link and #fragment in the staged site is checked; broken
// ones fail the build. Pages use the site's stylesheet and scripts and make
// no external requests.
package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

func main() {
	repo := flag.String("repo", "../..", "repository root")
	out := flag.String("out", "../build", "output directory (receives site/public and docs/)")
	version := flag.String("version", "dev", "cache-busting token for asset URLs (?v=)")
	crawl := flag.String("crawl", "", "instead of building, crawl this deployed URL and check every same-site link")
	flag.Parse()

	if *crawl != "" {
		n, broken, err := Crawl(*crawl)
		if err != nil {
			fail(err)
		}
		report(n, broken)
		return
	}
	if err := Build(*repo, *out, *version); err != nil {
		fail(err)
	}
	n, broken, err := CheckDir(*out)
	if err != nil {
		fail(err)
	}
	report(n, broken)
	abs, _ := filepath.Abs(filepath.Join(*out, "docs"))
	fmt.Printf("docs written to %s\n", abs)
}

func report(pages int, broken []string) {
	for _, b := range broken {
		fmt.Fprintln(os.Stderr, "broken link:", b)
	}
	if len(broken) > 0 {
		fail(fmt.Errorf("%d broken links in %d pages", len(broken), pages))
	}
	fmt.Printf("checked %d pages: no broken links\n", pages)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "docsgen:", err)
	os.Exit(1)
}
