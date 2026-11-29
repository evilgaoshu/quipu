// Package importexport reads and writes memory exchange formats and runs
// imports and exports through the memory service (which enforces
// permissions, deduplication and history):
//
//   - quipu-jsonl: lossless Quipu export (projects, memories, version
//     history, provenance; never agent keys or provider secrets). The first
//     line is a header with the format version.
//   - mem0: Mem0 / OpenMemory exports (JSON list or {"results": [...]}
//     responses of the memories API, OpenMemory export zip / memories.json
//     / memories.jsonl). Imported as trust=agent, mode=manual.
//   - markdown: one file per project, sections by kind, an id comment per
//     memory so that edited files can be imported back.
package importexport

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// Formats.
const (
	FormatJSONL    = "quipu-jsonl"
	FormatMem0     = "mem0"
	FormatMarkdown = "markdown"
)

// MaxImportBytes bounds an import file.
const MaxImportBytes = 64 << 20

// Scanner finds secrets in memory content. Scan returns the kinds of
// secrets found (e.g. "aws_access_key"); an empty result means clean.
// The hooks milestone provides the real scanner (internal/secrets); until it
// is wired in, NopScanner is used.
type Scanner interface {
	Scan(content string) []string
}

// NopScanner finds nothing.
type NopScanner struct{}

// Scan implements Scanner.
func (NopScanner) Scan(string) []string { return nil }

// ScannerFunc adapts a function to Scanner.
type ScannerFunc func(string) []string

// Scan implements Scanner.
func (f ScannerFunc) Scan(s string) []string { return f(s) }

// Service runs imports and exports.
type Service struct {
	Memories *service.MemoryService
	// Scanner checks imported content for secrets (default NopScanner).
	Scanner Scanner
}

// New returns a Service.
func New(memories *service.MemoryService, sc Scanner) *Service {
	if sc == nil {
		sc = NopScanner{}
	}
	return &Service{Memories: memories, Scanner: sc}
}

// ImportOptions control Import.
type ImportOptions struct {
	Format string // quipu-jsonl | mem0 | markdown; "" detects from content
	// ProjectID is the target project; required unless the file names its
	// projects (quipu-jsonl, Markdown with a project comment, or mem0 with
	// ProjectBy).
	ProjectID string
	DryRun    bool
	// ProjectBy (mem0 without ProjectID): app (default: app, else agent_id,
	// else user_id), agent or user. Each distinct value becomes a personal
	// project named "mem0-<value>" (created if needed).
	ProjectBy string
	// Name is the file name (used for detection and Markdown titles).
	Name string
}

// Import parses r and imports it.
func (s *Service) Import(ctx context.Context, p *domain.Principal, r io.Reader, opts ImportOptions) (*service.ImportReport, error) {
	data, err := io.ReadAll(io.LimitReader(r, MaxImportBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > MaxImportBytes {
		return nil, domain.Invalidf("import file exceeds %d MiB", MaxImportBytes>>20)
	}
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = Detect(opts.Name, data)
	}
	var batch *service.ImportBatch
	switch format {
	case FormatJSONL, "jsonl", "quipu":
		batch, err = ParseJSONL(bytes.NewReader(data))
	case FormatMem0, "openmemory":
		batch, err = ParseMem0(data, opts.ProjectBy)
	case FormatMarkdown, "md":
		batch, err = ParseMarkdown(bytes.NewReader(data), opts.Name)
	default:
		return nil, domain.InvalidFieldf("format", "format %q: want quipu-jsonl|mem0|markdown", format)
	}
	if err != nil {
		return nil, err
	}
	sc := s.Scanner
	if sc == nil {
		sc = NopScanner{}
	}
	return s.Memories.Import(ctx, p, batch, service.ImportOptions{TargetProjectID: opts.ProjectID, DryRun: opts.DryRun, Scan: sc.Scan})
}

// Detect guesses the format of an import file from its name and content.
func Detect(name string, data []byte) string {
	n := strings.ToLower(name)
	switch {
	case strings.HasSuffix(n, ".md") || strings.HasSuffix(n, ".markdown"):
		return FormatMarkdown
	case bytes.HasPrefix(data, []byte("PK\x03\x04")) || bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		return FormatMem0
	}
	trimmed := bytes.TrimSpace(data)
	if bytes.HasPrefix(trimmed, []byte("{")) {
		first := trimmed
		if i := bytes.IndexByte(first, '\n'); i > 0 {
			first = first[:i]
		}
		if bytes.Contains(first, []byte(`"format":"quipu-jsonl"`)) || bytes.Contains(first, []byte(`"format": "quipu-jsonl"`)) {
			return FormatJSONL
		}
		return FormatMem0
	}
	if bytes.HasPrefix(trimmed, []byte("[")) {
		return FormatMem0
	}
	return FormatMarkdown
}

// ExportOptions control Export.
type ExportOptions struct {
	Format     string // quipu-jsonl (default) | markdown
	ProjectIDs []string
	Statuses   []domain.MemoryStatus
}

// Export writes the selected projects. quipu-jsonl writes one stream;
// markdown calls file once per project with a suggested file name.
func (s *Service) Export(ctx context.Context, p *domain.Principal, opts ExportOptions, w io.Writer, file func(name string) (io.WriteCloser, error)) error {
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = FormatJSONL
	}
	switch format {
	case FormatJSONL, "jsonl":
		data, err := s.Memories.Export(ctx, p, service.ExportInput{ProjectIDs: opts.ProjectIDs, Statuses: opts.Statuses, Versions: true, Format: FormatJSONL})
		if err != nil {
			return err
		}
		return WriteJSONL(w, data)
	case FormatMarkdown, "md":
		statuses := opts.Statuses
		if len(statuses) == 0 {
			statuses = []domain.MemoryStatus{domain.StatusActive}
		}
		data, err := s.Memories.Export(ctx, p, service.ExportInput{ProjectIDs: opts.ProjectIDs, Statuses: statuses, Format: FormatMarkdown})
		if err != nil {
			return err
		}
		names := map[string]int{}
		for _, pr := range data.Projects {
			name := MarkdownFileName(pr.Name)
			if n := names[name]; n > 0 {
				name = strings.TrimSuffix(name, ".md") + fmt.Sprintf("-%d.md", n+1)
			}
			names[MarkdownFileName(pr.Name)]++
			f, err := file(name)
			if err != nil {
				return err
			}
			if err := WriteMarkdown(f, pr, data.Memories[pr.ID]); err != nil {
				f.Close()
				return err
			}
			if err := f.Close(); err != nil {
				return err
			}
		}
		return nil
	default:
		return domain.InvalidFieldf("format", "format %q: want quipu-jsonl|markdown", format)
	}
}
