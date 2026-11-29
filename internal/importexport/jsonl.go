package importexport

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// JSONLVersion is the quipu-jsonl format version written by this build.
// Readers accept versions up to this one.
const JSONLVersion = 1

// JSONL record types (the "type" field of every line).
const (
	recHeader  = "header"
	recProject = "project"
	recMemory  = "memory"
	recEnd     = "end"
)

// JSONLHeader is the first line of a quipu-jsonl file.
type JSONLHeader struct {
	Type       string    `json:"type"` // "header"
	Format     string    `json:"format"`
	Version    int       `json:"version"`
	ExportedAt time.Time `json:"exported_at"`
	Generator  string    `json:"generator,omitempty"`
}

// JSONLProject is a project line. It never contains grants, agents or keys.
type JSONLProject struct {
	ID          string                 `json:"id"`
	Kind        domain.ProjectKind     `json:"kind"`
	TeamID      string                 `json:"team_id,omitempty"`
	Name        string                 `json:"name"`
	Description string                 `json:"description"`
	Settings    domain.ProjectSettings `json:"settings"`
	Bindings    []domain.Binding       `json:"bindings"`
	CreatedAt   time.Time              `json:"created_at"`
	ArchivedAt  *time.Time             `json:"archived_at,omitempty"`
}

// JSONLMemory is a memory line: the memory and its history, oldest first.
type JSONLMemory struct {
	Memory   *domain.Memory          `json:"memory"`
	Versions []*domain.MemoryVersion `json:"versions"`
}

type jsonlLine struct {
	Type     string                  `json:"type"`
	Format   string                  `json:"format,omitempty"`
	Version  int                     `json:"version,omitempty"`
	Project  *JSONLProject           `json:"project,omitempty"`
	Memory   *domain.Memory          `json:"memory,omitempty"`
	Versions []*domain.MemoryVersion `json:"versions,omitempty"`
	Projects *int                    `json:"projects,omitempty"`
	Memories *int                    `json:"memories,omitempty"`
}

// WriteJSONL writes data as quipu-jsonl: header, project lines, memory
// lines, and an end line with counts (to detect truncated files).
func WriteJSONL(w io.Writer, data *service.ExportData) error {
	bw := bufio.NewWriter(w)
	enc := json.NewEncoder(bw)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(JSONLHeader{Type: recHeader, Format: FormatJSONL, Version: JSONLVersion,
		ExportedAt: domain.Now(), Generator: "quipu " + buildinfo.Get().Version}); err != nil {
		return err
	}
	nm := 0
	for _, pr := range data.Projects {
		jp := &JSONLProject{ID: pr.ID, Kind: pr.Kind, TeamID: pr.TeamID, Name: pr.Name, Description: pr.Description,
			Settings: pr.Settings, Bindings: pr.Bindings, CreatedAt: pr.CreatedAt, ArchivedAt: pr.ArchivedAt}
		if jp.Bindings == nil {
			jp.Bindings = []domain.Binding{}
		}
		if err := enc.Encode(struct {
			Type    string        `json:"type"`
			Project *JSONLProject `json:"project"`
		}{recProject, jp}); err != nil {
			return err
		}
	}
	for _, pr := range data.Projects {
		for _, em := range data.Memories[pr.ID] {
			vs := em.Versions
			if vs == nil {
				vs = []*domain.MemoryVersion{}
			}
			if err := enc.Encode(struct {
				Type     string                  `json:"type"`
				Memory   *domain.Memory          `json:"memory"`
				Versions []*domain.MemoryVersion `json:"versions"`
			}{recMemory, em.Memory, vs}); err != nil {
				return err
			}
			nm++
		}
	}
	np := len(data.Projects)
	if err := enc.Encode(jsonlLine{Type: recEnd, Projects: &np, Memories: &nm}); err != nil {
		return err
	}
	return bw.Flush()
}

// ParseJSONL reads a quipu-jsonl file. Lines that cannot be decoded are
// reported as errors in the import, not fatal; a missing or unsupported
// header is fatal.
func ParseJSONL(r io.Reader) (*service.ImportBatch, error) {
	br := bufio.NewReaderSize(r, 1<<20)
	batch := &service.ImportBatch{Format: FormatJSONL}
	lineNo, header := 0, false
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			lineNo++
			line = bytes.TrimSpace(line)
			if len(line) > 0 {
				if perr := parseJSONLLine(batch, line, lineNo, &header); perr != nil {
					return nil, perr
				}
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	if !header {
		return nil, domain.Invalidf("not a quipu-jsonl file: missing header line")
	}
	return batch, nil
}

func parseJSONLLine(batch *service.ImportBatch, line []byte, n int, header *bool) error {
	var rec jsonlLine
	if err := json.Unmarshal(line, &rec); err != nil {
		if !*header {
			return domain.Invalidf("not a quipu-jsonl file: line %d: %v", n, err)
		}
		batch.Memories = append(batch.Memories, service.ImportMemory{Line: n, Err: fmt.Sprintf("invalid JSON: %v", err)})
		return nil
	}
	if !*header {
		if rec.Type != recHeader || rec.Format != FormatJSONL {
			return domain.Invalidf("not a quipu-jsonl file: the first line must be a header with format %q", FormatJSONL)
		}
		if rec.Version < 1 || rec.Version > JSONLVersion {
			return domain.Invalidf("unsupported quipu-jsonl version %d (this build reads up to %d)", rec.Version, JSONLVersion)
		}
		*header = true
		return nil
	}
	switch rec.Type {
	case recProject:
		if rec.Project == nil {
			return nil
		}
		jp := rec.Project
		batch.Projects = append(batch.Projects, service.ImportProject{Ref: jp.ID, ID: jp.ID, Kind: jp.Kind, TeamID: jp.TeamID,
			Name: jp.Name, Description: jp.Description, Settings: jp.Settings, Bindings: jp.Bindings})
	case recMemory:
		if rec.Memory == nil {
			batch.Memories = append(batch.Memories, service.ImportMemory{Line: n, Err: "memory line without memory"})
			return nil
		}
		m := *rec.Memory
		im := service.ImportMemory{Line: n, ProjectRef: m.ProjectID, Memory: m, Lossless: true, ExternalID: m.ID}
		for _, v := range rec.Versions {
			if v != nil {
				im.Versions = append(im.Versions, *v)
			}
		}
		im.Memory.PromotedTo = nil
		batch.Memories = append(batch.Memories, im)
	case recEnd, recHeader:
	default:
		// Unknown record types from newer minor additions are ignored.
	}
	return nil
}
