package extract

import (
	_ "embed"
	"regexp"
	"strings"
)

// promptDoc is evals/extraction/prompt.md (v3), embedded. See its header.
//
//go:embed prompt.md
var promptDoc string

var textBlock = regexp.MustCompile("(?s)```text\n(.*?)```")

// Prompt returns the system prompt and the user template ({{context}},
// {{existing}}, {{current_summary}}, {{transcript}}) of the extraction prompt.
func Prompt() (system, template string) {
	m := textBlock.FindAllStringSubmatch(promptDoc, -1)
	if len(m) < 2 {
		panic("extract: prompt.md must contain two ```text blocks")
	}
	return strings.TrimSpace(m[0][1]), strings.TrimSpace(m[1][1])
}

// renderUser fills the user template.
func renderUser(template, context, existing, currentSummary, transcript string) string {
	r := strings.NewReplacer(
		"{{context}}", context,
		"{{existing}}", existing,
		"{{current_summary}}", currentSummary,
		"{{transcript}}", transcript,
	)
	return r.Replace(template)
}
