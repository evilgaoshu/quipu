package extract

import (
	_ "embed"
	"regexp"
	"strings"
)

// promptDoc is evals/extraction/prompt.md (v2), embedded. See its header.
//
//go:embed prompt.md
var promptDoc string

// summaryPromptDoc is evals/extraction/prompt-summary.md, embedded.
//
//go:embed prompt_summary.md
var summaryPromptDoc string

var textBlock = regexp.MustCompile("(?s)```text\n(.*?)```")

// Prompt returns the system prompt and the user template ({{context}},
// {{existing}}, {{transcript}}) of the extraction prompt.
func Prompt() (system, template string) { return promptBlocks(promptDoc) }

// SummaryPrompt returns the system prompt and the user template ({{context}},
// {{current_summary}}, {{transcript}}) of the session summary prompt.
func SummaryPrompt() (system, template string) { return promptBlocks(summaryPromptDoc) }

func promptBlocks(doc string) (system, template string) {
	m := textBlock.FindAllStringSubmatch(doc, -1)
	if len(m) < 2 {
		panic("extract: a prompt file must contain two ```text blocks")
	}
	return strings.TrimSpace(m[0][1]), strings.TrimSpace(m[1][1])
}

// renderUser fills the user template.
func renderUser(template, context, existing, transcript string) string {
	r := strings.NewReplacer("{{context}}", context, "{{existing}}", existing, "{{transcript}}", transcript)
	return r.Replace(template)
}

// renderSummaryUser fills the user template of the summary prompt.
func renderSummaryUser(template, context, currentSummary, transcript string) string {
	r := strings.NewReplacer("{{context}}", context, "{{current_summary}}", currentSummary, "{{transcript}}", transcript)
	return r.Replace(template)
}
