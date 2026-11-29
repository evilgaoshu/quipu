package importexport

import (
	"bufio"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"unicode"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// Markdown layout (export, and what the importer understands):
//
//	# <project name>
//
//	<!-- quipu:project id=<id> kind=<kind> -->
//
//	## Facts
//
//	- First line of a memory
//	  continuation lines are indented by two spaces <!-- quipu:id=<id> mode=auto trust=human -->
//
// Sections are, in order: Facts, Preferences, Decisions, Procedures, Notes.
// On import, "##" (or deeper) headings choose the kind (English singular or
// plural, or 事实/偏好/决策/步骤/备注; anything else means note), every list
// item or paragraph is one memory, and the trailing quipu:id comment, when
// it names a memory of the target project, updates that memory instead of
// creating a new one. Without a target project the project comment (or the
// "#" title) selects the project.

var kindOrder = []domain.MemoryKind{domain.KindFact, domain.KindPreference, domain.KindDecision, domain.KindProcedure, domain.KindNote}

var kindTitles = map[domain.MemoryKind]string{
	domain.KindFact:       "Facts",
	domain.KindPreference: "Preferences",
	domain.KindDecision:   "Decisions",
	domain.KindProcedure:  "Procedures",
	domain.KindNote:       "Notes",
}

// MarkdownFileName returns a safe file name for a project export.
func MarkdownFileName(project string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(project) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r) || r == '-' || r == '_' || r == '.':
			b.WriteRune(r)
		case unicode.IsSpace(r) || r == '/' || r == '\\':
			b.WriteRune('-')
		}
	}
	name := strings.Trim(b.String(), ".-")
	if name == "" {
		name = "project"
	}
	return domain.TruncateRunes(name, 80) + ".md"
}

// WriteMarkdown writes one project.
func WriteMarkdown(w io.Writer, pr *domain.Project, mems []service.ExportMemory) error {
	bw := bufio.NewWriter(w)
	fmt.Fprintf(bw, "# %s\n\n", oneLine(pr.Name))
	fmt.Fprintf(bw, "<!-- quipu:project id=%s kind=%s -->\n", pr.ID, pr.Kind)
	if d := strings.TrimSpace(pr.Description); d != "" {
		fmt.Fprintf(bw, "\n> %s\n", oneLine(d))
	}
	byKind := map[domain.MemoryKind][]*domain.Memory{}
	for _, em := range mems {
		k := em.Memory.Kind
		if _, ok := kindTitles[k]; !ok {
			k = domain.KindNote
		}
		byKind[k] = append(byKind[k], em.Memory)
	}
	for _, k := range kindOrder {
		list := byKind[k]
		if len(list) == 0 {
			continue
		}
		fmt.Fprintf(bw, "\n## %s\n\n", kindTitles[k])
		for _, m := range list {
			lines := strings.Split(strings.ReplaceAll(m.Content, "\r\n", "\n"), "\n")
			for i, l := range lines {
				l = strings.TrimRight(l, " \t")
				switch {
				case i == 0:
					bw.WriteString("- " + l)
				case l == "":
					bw.WriteString("\n")
					continue
				default:
					bw.WriteString("  " + l)
				}
				if i < len(lines)-1 {
					bw.WriteString("\n")
				}
			}
			fmt.Fprintf(bw, " <!-- quipu:id=%s mode=%s trust=%s", m.ID, m.Mode, m.Trust)
			if m.Status != domain.StatusActive {
				fmt.Fprintf(bw, " status=%s", m.Status)
			}
			bw.WriteString(" -->\n")
		}
	}
	return bw.Flush()
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

var (
	reHeading  = regexp.MustCompile(`^ {0,3}(#{1,6})\s+(.*?)\s*#*\s*$`)
	reListItem = regexp.MustCompile(`^ {0,3}(?:[-*+]|\d{1,9}[.)])\s+(.*)$`)
	reComment  = regexp.MustCompile(`\s*<!--\s*quipu:([^>]*?)\s*-->\s*$`)
	reProject  = regexp.MustCompile(`^\s*<!--\s*quipu:project\s+([^>]*?)\s*-->\s*$`)
	reFence    = regexp.MustCompile("^ {0,3}(```|~~~)")
)

func parseAttrs(s string) map[string]string {
	out := map[string]string{}
	for _, f := range strings.Fields(s) {
		if k, v, ok := strings.Cut(f, "="); ok {
			out[strings.ToLower(k)] = v
		}
	}
	return out
}

func headingKind(title string) domain.MemoryKind {
	t := strings.ToLower(strings.TrimSpace(title))
	switch t {
	case "fact", "facts", "事实":
		return domain.KindFact
	case "preference", "preferences", "偏好":
		return domain.KindPreference
	case "decision", "decisions", "决策", "决定":
		return domain.KindDecision
	case "procedure", "procedures", "how-to", "howto", "步骤", "操作步骤", "流程":
		return domain.KindProcedure
	}
	return domain.KindNote
}

// ParseMarkdown reads a Markdown file: each list item or paragraph becomes a
// memory (trust=human, mode=auto unless the id comment says otherwise).
func ParseMarkdown(r io.Reader, fileName string) (*service.ImportBatch, error) {
	batch := &service.ImportBatch{Format: FormatMarkdown}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)

	var (
		title, projID, projKind string
		kind                    = domain.KindNote
		cur                     []string
		curLine                 int
		inList, inFence         bool
		pendingBlank            bool
		n                       int
	)
	flush := func() {
		if len(cur) == 0 {
			return
		}
		text := strings.TrimRight(strings.Join(cur, "\n"), "\n ")
		cur, pendingBlank = nil, false
		im := service.ImportMemory{Line: curLine, Memory: domain.Memory{Kind: kind, Mode: domain.ModeAuto, Trust: domain.TrustHuman}}
		if loc := reComment.FindStringSubmatchIndex(text); loc != nil {
			attrs := parseAttrs(text[loc[2]:loc[3]])
			text = strings.TrimRight(text[:loc[0]], " \t\n")
			if id := attrs["id"]; id != "" {
				im.Memory.ID, im.UpdateByID = id, true
			}
			if m := domain.MemoryMode(attrs["mode"]); m.Valid() {
				im.Memory.Mode = m
			}
			if k := domain.MemoryKind(attrs["kind"]); k.Valid() {
				im.Memory.Kind = k
			}
			// Only lower trust survives a round trip through Markdown.
			if attrs["trust"] == string(domain.TrustAgent) {
				im.Memory.Trust = domain.TrustAgent
			}
		}
		if strings.TrimSpace(text) == "" {
			return
		}
		im.Memory.Content = text
		batch.Memories = append(batch.Memories, im)
	}
	for sc.Scan() {
		n++
		line := strings.TrimRight(sc.Text(), "\r")
		if inFence {
			if inList {
				line = strings.TrimPrefix(line, "  ")
			}
			cur = append(cur, line)
			if reFence.MatchString(line) {
				inFence = false
			}
			continue
		}
		if strings.TrimSpace(line) == "" {
			if len(cur) > 0 {
				if inList {
					pendingBlank = true
				} else {
					flush()
				}
			}
			continue
		}
		if m := reProject.FindStringSubmatch(line); m != nil {
			flush()
			a := parseAttrs(m[1])
			projID, projKind = a["id"], a["kind"]
			continue
		}
		indented := strings.HasPrefix(line, "  ") || strings.HasPrefix(line, "\t")
		if inList && len(cur) > 0 && indented {
			if pendingBlank {
				cur = append(cur, "")
				pendingBlank = false
			}
			cur = append(cur, strings.TrimPrefix(strings.TrimPrefix(line, "\t"), "  "))
			continue
		}
		if m := reHeading.FindStringSubmatch(line); m != nil {
			flush()
			if len(m[1]) == 1 {
				if title == "" {
					title = m[2]
				}
			} else {
				kind = headingKind(m[2])
			}
			inList = false
			continue
		}
		if strings.HasPrefix(strings.TrimSpace(line), ">") && len(cur) == 0 {
			continue // block quotes (project description) are not memories
		}
		if m := reListItem.FindStringSubmatch(line); m != nil {
			flush()
			cur, curLine, inList = []string{m[1]}, n, true
			if reFence.MatchString(m[1]) {
				inFence = true
			}
			continue
		}
		if pendingBlank {
			flush()
		}
		if len(cur) == 0 {
			curLine, inList = n, false
		}
		if inList {
			// A lazy continuation line of a list item.
			cur = append(cur, strings.TrimSpace(line))
			continue
		}
		cur = append(cur, line)
		if reFence.MatchString(line) {
			inFence = true
		}
	}
	if err := sc.Err(); err != nil {
		return nil, domain.Invalidf("read markdown: %v", err)
	}
	flush()
	name := strings.TrimSpace(title)
	if name == "" && fileName != "" {
		name = strings.TrimSuffix(path.Base(strings.ReplaceAll(fileName, "\\", "/")), path.Ext(fileName))
	}
	if projID != "" || name != "" {
		ref := projID
		if ref == "" {
			ref = "md:" + name
		}
		kind := domain.ProjectPersonal
		if projKind == string(domain.ProjectTeam) {
			kind = domain.ProjectTeam
		}
		batch.Projects = append(batch.Projects, service.ImportProject{Ref: ref, ID: projID, Kind: kind, Name: name,
			Description: "Imported from Markdown."})
		for i := range batch.Memories {
			batch.Memories[i].ProjectRef = ref
		}
	}
	return batch, nil
}
