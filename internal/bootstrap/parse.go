package bootstrap

import (
	"bufio"
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/secrets"
)

// Managed-block markers matching internal/rulesync/block.go so `quipu sync rules`
// and `quipu bootstrap` never create a feedback loop.
var (
	reBeginMarker  = regexp.MustCompile(`^<!--\s*quipu:begin(?:\s+[^>]*)?\s*-->$`)
	reEndMarker    = regexp.MustCompile(`^<!--\s*quipu:end\s*-->$`)
	reQuipuComment = regexp.MustCompile(`\s*<!--\s*quipu:[^>]*?-->\s*`)
	reHTMLComment  = regexp.MustCompile(`^\s*<!--[\s\S]*?-->\s*$`)
	reHeading      = regexp.MustCompile(`^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$`)
	reListItem     = regexp.MustCompile(`^ {0,3}(?:[-*+]|\d{1,9}[.)])\s+(.*)$`)
	reFence        = regexp.MustCompile("^ {0,3}(```|~~~)")
	reHRule        = regexp.MustCompile(`^ {0,3}(?:[-*_]\s*){3,}$`)
	reTableSep     = regexp.MustCompile(`^\s*\|?[\s:]*-{2,}[\s:]*(?:\|[\s:]*-{2,}[\s:]*)+\|?\s*$`)
	reBadgeOnly    = regexp.MustCompile(`^\s*(?:\[?!\[[^\]]*\]\([^)]*\)(?:\]\([^)]*\))?\s*)+$`)
	reMDLink       = regexp.MustCompile(`\[[^\]]+\]\(([^)#\s]+)(?:#[^)\s]*)?\)`)
)

const (
	minCandidateRunes = 8
	maxTableRunes     = 2000
	maxFenceRunes     = 1500
)

// Candidate is one parsed, secret-redacted atomic memory candidate extracted
// from a convention file.
type Candidate struct {
	File        string            `json:"file"`
	Line        int               `json:"line"`
	Section     string            `json:"section,omitempty"`
	Content     string            `json:"content"`
	ContentHash string            `json:"content_hash"`
	Kind        domain.MemoryKind `json:"kind"`
	Mode        domain.MemoryMode `json:"mode"`
	Scope       domain.Scope      `json:"scope"`
	Source      domain.Source     `json:"source"`
	Redactions  []string          `json:"redactions,omitempty"`
}

// StripManagedBlocks removes every Quipu sync managed block
// (`<!-- quipu:begin ... -->` through `<!-- quipu:end -->`) from data,
// returning the remaining bytes and the number of blocks stripped. An unclosed
// `quipu:begin` strips through EOF so generated content is never re-imported.
func StripManagedBlocks(data []byte) ([]byte, int) {
	if !bytes.Contains(data, []byte("quipu:begin")) {
		return data, 0
	}
	var out bytes.Buffer
	out.Grow(len(data))
	inBlock := false
	stripped := 0
	for pos := 0; pos < len(data); {
		nl := bytes.IndexByte(data[pos:], '\n')
		var lineEnd int
		if nl < 0 {
			lineEnd = len(data)
		} else {
			lineEnd = pos + nl + 1
		}
		rawLine := data[pos:lineEnd]
		trimmed := bytes.TrimSpace(bytes.TrimSuffix(bytes.TrimSuffix(rawLine, []byte("\n")), []byte("\r")))
		pos = lineEnd

		if reBeginMarker.Match(trimmed) {
			if !inBlock {
				inBlock = true
				stripped++
			}
			continue
		}
		if reEndMarker.Match(trimmed) {
			if inBlock {
				inBlock = false
			}
			continue
		}
		if inBlock {
			continue
		}
		out.Write(rawLine)
	}
	return out.Bytes(), stripped
}

type frontmatter struct {
	Name        string
	Description string
	Type        string
}

func stripFrontmatter(data []byte) (frontmatter, []byte, int) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return frontmatter{}, data, 0
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return frontmatter{}, data, 0
	}
	after := rest[end+4:]
	// Closing delimiter must be followed by EOF or newline.
	if after != "" && after[0] != '\n' {
		return frontmatter{}, data, 0
	}
	block := rest[:end]
	var fm frontmatter
	for _, line := range strings.Split(block, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "name":
			fm.Name = v
		case "description":
			fm.Description = v
		case "type":
			fm.Type = strings.ToLower(v)
		}
	}
	body := strings.TrimPrefix(after, "\n")
	lineOffset := 2 + strings.Count(block, "\n") + 1
	return fm, []byte(body), lineOffset
}

// ParseFile strips Quipu-managed blocks and parses markdown sections, bullet
// lists, and paragraphs from df into clean, secret-redacted atomic candidates.
// siblingClaudeFiles lists basenames of sibling .md files in the same Claude
// memory directory so index entries in MEMORY.md pointing to already-imported
// files are not duplicated.
func ParseFile(df DiscoveredFile, data []byte, rc RepoContext, mode domain.MemoryMode, siblingClaudeFiles map[string]bool) ([]Candidate, int) {
	if !mode.Valid() {
		mode = domain.ModeAuto
	}
	cleaned, stripped := StripManagedBlocks(data)
	fm, body, lineOffset := stripFrontmatter(cleaned)

	isMemoryIndex := df.Kind == SourceClaudeMemory && strings.EqualFold(filepath.Base(df.Path), "MEMORY.md")

	sc := bufio.NewScanner(bytes.NewReader(body))
	sc.Buffer(make([]byte, 64<<10), MaxFileBytes+1024)

	var (
		candidates   []Candidate
		section      string
		cur          []string
		curLine      int
		inList       bool
		inFence      bool
		fenceDelim   string
		pendingBlank bool
		lineNo       = lineOffset
	)

	emit := func(raw string, startLine int, sec string) {
		raw = harness.StripInjected(raw)
		raw = reQuipuComment.ReplaceAllString(raw, " ")
		raw = strings.TrimSpace(raw)
		if raw == "" || reHTMLComment.MatchString(raw) || reHRule.MatchString(raw) || reBadgeOnly.MatchString(raw) {
			return
		}
		if isMemoryIndex && isIndexLinkToSibling(raw, siblingClaudeFiles) {
			return
		}
		// Skip standalone tree diagrams or huge pure-code dumps.
		if isDirectoryTreeBlock(raw) {
			return
		}
		if utf8.RuneCountInString(raw) < minCandidateRunes {
			return
		}
		// Ensure content stays within Quipu's hard memory limit.
		if utf8.RuneCountInString(raw) > domain.MemoryHardLimit {
			raw = domain.TruncateRunes(raw, domain.MemoryHardLimit-3) + "..."
		}

		excerpt := df.DisplayPath
		if sec != "" {
			excerpt = fmt.Sprintf("%s (%s)", df.DisplayPath, sec)
		}
		if startLine > 0 {
			excerpt = fmt.Sprintf("%s:%d", excerpt, startLine)
		}

		content, contentRed := secrets.Redact(raw)
		excerpt, excerptRed := secrets.Redact(excerpt)
		redactions := mergeRedactions(contentRed, excerptRed)

		norm, err := domain.NormalizeContent(content)
		if err != nil {
			return
		}

		kind := inferKind(fm.Type, sec, norm)
		var scope domain.Scope
		if rc.Repo != "" {
			scope.Repos = []string{rc.Repo}
		}
		src := domain.Source{
			Harness: df.Harness,
			Repo:    rc.Repo,
			Branch:  rc.Branch,
			Commit:  rc.Commit,
			Cwd:     rc.BaseDir,
			Excerpt: domain.TruncateRunes(excerpt, domain.ExcerptLimit),
		}
		candidates = append(candidates, Candidate{
			File:        df.DisplayPath,
			Line:        startLine,
			Section:     sec,
			Content:     norm,
			ContentHash: domain.ContentHash(norm),
			Kind:        kind,
			Mode:        mode,
			Scope:       scope.Normalize(),
			Source:      src,
			Redactions:  redactions,
		})
	}

	flush := func() {
		if len(cur) == 0 {
			return
		}
		lines := cur
		start := curLine
		cur, pendingBlank = nil, false
		// Drop standalone table blocks that exceed maxTableRunes or are separator-only.
		if isMarkdownTable(lines) {
			joined := strings.TrimSpace(strings.Join(lines, "\n"))
			if utf8.RuneCountInString(joined) > maxTableRunes || isOnlyTableSeparators(lines) {
				return
			}
			emit(joined, start, section)
			return
		}
		text := strings.TrimRight(strings.Join(lines, "\n"), "\n ")
		// For standalone fenced blocks, skip if very large or pure directory tree;
		// otherwise include section context if available.
		if reFence.MatchString(lines[0]) {
			if utf8.RuneCountInString(text) > maxFenceRunes {
				return
			}
			if section != "" && !strings.Contains(strings.ToLower(text), strings.ToLower(section)) {
				text = section + ":\n" + text
			}
		}
		emit(text, start, section)
	}

	for sc.Scan() {
		lineNo++
		line := strings.TrimRight(sc.Text(), "\r")

		if inFence {
			if inList {
				line = trimListIndent(line)
			}
			cur = append(cur, line)
			if isClosingFence(line, fenceDelim) {
				inFence = false
				fenceDelim = ""
			}
			continue
		}

		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			if len(cur) > 0 {
				if inList {
					pendingBlank = true
				} else {
					flush()
				}
			}
			continue
		}

		if reHRule.MatchString(line) || reHTMLComment.MatchString(line) {
			flush()
			inList = false
			continue
		}

		// Indented continuation of an active list item (including nested sub-bullets or fenced blocks).
		indented := strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")
		if inList && len(cur) > 0 && indented {
			if pendingBlank {
				cur = append(cur, "")
				pendingBlank = false
			}
			unindented := trimListIndent(line)
			cur = append(cur, unindented)
			if m := reFence.FindStringSubmatch(unindented); m != nil {
				inFence = true
				fenceDelim = m[1]
			}
			continue
		}

		if m := reHeading.FindStringSubmatch(line); m != nil {
			flush()
			level := len(m[1])
			title := strings.TrimSpace(m[2])
			if level == 1 {
				if section == "" && fm.Name != "" {
					section = fm.Name
				} else {
					section = ""
				}
			} else {
				section = title
			}
			inList = false
			continue
		}

		// Attach a short fenced code block directly following an intro paragraph ending with ':'.
		if m := reFence.FindStringSubmatch(line); m != nil {
			if len(cur) > 0 && !inList && strings.HasSuffix(strings.TrimSpace(cur[len(cur)-1]), ":") {
				cur = append(cur, line)
				inFence = true
				fenceDelim = m[1]
				continue
			}
			flush()
			cur, curLine, inList = []string{line}, lineNo, false
			inFence = true
			fenceDelim = m[1]
			continue
		}

		if strings.HasPrefix(trimmed, ">") && len(cur) == 0 {
			// Preserve non-trivial callouts/blockquotes as memories (stripping '> ').
			quoteText := strings.TrimSpace(strings.TrimPrefix(trimmed, ">"))
			if quoteText == "" || strings.HasPrefix(quoteText, "[!") {
				continue
			}
			cur, curLine, inList = []string{quoteText}, lineNo, false
			continue
		}

		if m := reListItem.FindStringSubmatch(line); m != nil {
			flush()
			cur, curLine, inList = []string{m[1]}, lineNo, true
			if fm := reFence.FindStringSubmatch(m[1]); fm != nil {
				inFence = true
				fenceDelim = fm[1]
			}
			continue
		}

		if pendingBlank {
			flush()
		}
		if len(cur) == 0 {
			curLine, inList = lineNo, false
		}
		if inList {
			cur = append(cur, trimmed)
			continue
		}
		cur = append(cur, line)
	}
	flush()

	// If a Claude native memory file had frontmatter name/description and body
	// produced a single candidate without referencing the name, keep it clean;
	// if body was empty but description was present, emit the description.
	if df.Kind == SourceClaudeMemory && len(candidates) == 0 && fm.Description != "" {
		desc := fm.Description
		if fm.Name != "" && !strings.Contains(strings.ToLower(desc), strings.ToLower(fm.Name)) {
			desc = fm.Name + ": " + desc
		}
		emit(desc, 1, fm.Name)
	}

	return candidates, stripped
}

func trimListIndent(line string) string {
	if strings.HasPrefix(line, "\t") {
		return strings.TrimPrefix(line, "\t")
	}
	return strings.TrimPrefix(line, "  ")
}

func isClosingFence(line, delim string) bool {
	trimmed := strings.TrimSpace(line)
	return delim != "" && strings.HasPrefix(trimmed, delim) && strings.Trim(trimmed, string(delim[0])) == ""
}

func isIndexLinkToSibling(text string, siblings map[string]bool) bool {
	if len(siblings) == 0 {
		return false
	}
	matches := reMDLink.FindAllStringSubmatch(text, -1)
	if len(matches) == 0 {
		return false
	}
	for _, m := range matches {
		target := filepath.Base(strings.TrimSpace(m[1]))
		if siblings[strings.ToLower(target)] {
			return true
		}
	}
	return false
}

func isMarkdownTable(lines []string) bool {
	if len(lines) < 2 {
		return false
	}
	pipeLines := 0
	for _, l := range lines {
		if strings.Contains(l, "|") {
			pipeLines++
		}
	}
	return pipeLines >= 2 && strings.Contains(lines[0], "|")
}

func isOnlyTableSeparators(lines []string) bool {
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t != "" && !reTableSep.MatchString(t) {
			return false
		}
	}
	return true
}

func isDirectoryTreeBlock(s string) bool {
	lines := strings.Split(s, "\n")
	if len(lines) < 5 {
		return false
	}
	treeLike := 0
	for _, l := range lines {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "```") || strings.HasPrefix(t, "~~~") {
			continue
		}
		if strings.Contains(t, "├──") || strings.Contains(t, "└──") || strings.Contains(t, "│") ||
			(strings.HasPrefix(t, "internal/") || strings.HasPrefix(t, "cmd/") || strings.HasPrefix(t, "src/") || strings.HasPrefix(t, "pkg/")) && strings.Contains(t, "  ") {
			treeLike++
		}
	}
	return treeLike >= 4 && treeLike*2 >= len(lines)-2
}

func mergeRedactions(a, b []string) []string {
	if len(a) == 0 && len(b) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, list := range [][]string{a, b} {
		for _, v := range list {
			if !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
	}
	return out
}

func inferKind(fmType, section, content string) domain.MemoryKind {
	// 1. Exact Quipu section heading names (matches importexport/markdown.go).
	secLower := strings.ToLower(strings.TrimSpace(section))
	switch secLower {
	case "fact", "facts", "事实":
		return domain.KindFact
	case "preference", "preferences", "偏好":
		return domain.KindPreference
	case "decision", "decisions", "决策", "决定":
		return domain.KindDecision
	case "procedure", "procedures", "how-to", "howto", "步骤", "操作步骤", "流程":
		return domain.KindProcedure
	case "note", "notes", "备注":
		return domain.KindNote
	}

	// 2. Claude Code memory frontmatter type.
	switch fmType {
	case "feedback", "user":
		return domain.KindPreference
	case "project", "reference":
		return domain.KindFact
	}

	// 3. Section heading keyword heuristics (word-boundary matched for ASCII
	// tokens so e.g. "ci" never matches "decisions").
	if secLower != "" {
		if headingMatches(secLower,
			[]string{"procedure", "procedures", "workflow", "workflows", "build", "building", "test", "tests", "testing", "deploy", "deployment", "release", "releases", "setup", "install", "installation", "command", "commands", "run", "running", "howto", "debug", "debugging", "ci"},
			[]string{"how to", "how-to", "步骤", "流程", "构建", "测试", "发布", "部署"}) {
			return domain.KindProcedure
		}
		if headingMatches(secLower,
			[]string{"decision", "decisions", "architecture", "design", "stack", "adr", "adrs", "rationale", "strategy", "tradeoff", "tradeoffs"},
			[]string{"tech stack", "决策", "架构", "设计", "技术栈", "战略"}) {
			return domain.KindDecision
		}
		if headingMatches(secLower,
			[]string{"preference", "preferences", "style", "convention", "conventions", "rule", "rules", "guideline", "guidelines", "standard", "standards", "lint", "linting", "format", "formatting"},
			[]string{"code style", "偏好", "规范", "规则", "约定", "风格"}) {
			return domain.KindPreference
		}
		if headingMatches(secLower,
			[]string{"fact", "facts", "overview", "directory", "directories", "structure", "layout", "endpoint", "endpoints", "api", "schema", "migration", "migrations", "environment", "config", "configuration", "reference", "extension", "extensions"},
			[]string{"目录", "结构", "环境", "迁移", "扩展"}) {
			return domain.KindFact
		}
	}

	// 4. Content heuristics.
	cLower := strings.ToLower(strings.TrimSpace(content))
	plain := strings.TrimLeft(cLower, "*_` ")
	for _, pref := range []string{"never ", "always ", "prefer ", "avoid ", "do not ", "don't ", "must ", "绝不", "不要", "优先", "必须"} {
		if strings.HasPrefix(plain, pref) {
			return domain.KindPreference
		}
	}
	if containsAny(cLower, "`go test", "`npm ", "`pnpm ", "`make ", "`pytest", "`cargo ", "before committing", "before opening a pr") {
		return domain.KindProcedure
	}
	if containsAny(cLower, "decided to ", "we chose ", "instead of ", "replaced by ", "取代") {
		return domain.KindDecision
	}
	return domain.KindNote
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

func headingMatches(secLower string, words, phrases []string) bool {
	for _, p := range phrases {
		if strings.Contains(secLower, p) {
			return true
		}
	}
	toks := strings.FieldsFunc(secLower, func(r rune) bool {
		return !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'))
	})
	tokSet := make(map[string]bool, len(toks))
	for _, t := range toks {
		tokSet[t] = true
	}
	for _, w := range words {
		if tokSet[w] {
			return true
		}
	}
	return false
}
