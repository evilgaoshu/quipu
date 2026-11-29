package importexport

import (
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"sort"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
)

// Mem0 / OpenMemory import.
//
// Accepted inputs (detected from content):
//
//   - a JSON array of memories, or an object with "results" (Mem0
//     /v1/memories and memory.get_all(), including the paginated
//     {"count","next","results"} form), "memories" (OpenMemory export
//     memories.json, with "apps" and "user" used to resolve names) or
//     "items" (OpenMemory /api/v1/memories list);
//   - JSON Lines with one memory per line (OpenMemory memories.jsonl);
//   - gzip of either, or a zip holding memories.json or memories.jsonl[.gz]
//     (OpenMemory export archive).
//
// Field mapping per memory:
//
//	memory | content | text | data   -> content (records without text are errors)
//	id                               -> external id (report) and source excerpt
//	user_id, agent_id, run_id, app   -> source excerpt; app/agent/user choose the project (ProjectBy)
//	app_name | app | app_id          -> app (app ids resolved through "apps")
//	metadata | metadata_             -> source excerpt (JSON, truncated to 2000 characters)
//	categories                       -> scope.tags
//	created_at                       -> created_at
//	state: archived                  -> status archived; deleted -> skipped
//	(always)                         -> kind=note, mode=manual, trust=agent, source.harness=mem0|openmemory
//
// The source excerpt is a JSON object with the keys mem0_id, user_id,
// agent_id, run_id, app, metadata and categories (empty ones omitted).

type mem0Context struct {
	harness string
	apps    map[string]string // app id -> name
	userID  string
}

// ParseMem0 parses a Mem0 / OpenMemory export. projectBy chooses how
// memories are grouped into projects when the import has no target
// project: app (default), agent or user.
func ParseMem0(data []byte, projectBy string) (*service.ImportBatch, error) {
	switch strings.ToLower(strings.TrimSpace(projectBy)) {
	case "", "app", "agent", "user":
	default:
		return nil, domain.InvalidFieldf("project_by", "project_by %q: want app|agent|user", projectBy)
	}
	recs, mc, err := mem0Records(data)
	if err != nil {
		return nil, err
	}
	batch := &service.ImportBatch{Format: FormatMem0}
	for i, raw := range recs {
		batch.Memories = append(batch.Memories, mem0Memory(i+1, raw, mc, projectBy))
	}
	return batch, nil
}

func mem0Records(data []byte) ([]map[string]any, *mem0Context, error) {
	switch {
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		return mem0Zip(data)
	case bytes.HasPrefix(data, []byte{0x1f, 0x8b}):
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			return nil, nil, domain.Invalidf("invalid gzip data: %v", err)
		}
		plain, err := io.ReadAll(io.LimitReader(zr, MaxImportBytes+1))
		if err != nil {
			return nil, nil, domain.Invalidf("invalid gzip data: %v", err)
		}
		if len(plain) > MaxImportBytes {
			return nil, nil, domain.Invalidf("import file exceeds %d MiB uncompressed", MaxImportBytes>>20)
		}
		return mem0Records(plain)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, nil, domain.Invalidf("empty import file")
	}
	var v any
	if err := json.Unmarshal(trimmed, &v); err == nil {
		return mem0FromJSON(v)
	}
	// JSON Lines.
	mc := &mem0Context{harness: "openmemory"}
	var out []map[string]any
	sc := bufio.NewScanner(bytes.NewReader(trimmed))
	sc.Buffer(make([]byte, 1<<20), 16<<20)
	n := 0
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		n++
		if len(line) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			return nil, nil, domain.Invalidf("not a Mem0 export: line %d is not a JSON object", n)
		}
		out = append(out, m)
	}
	if err := sc.Err(); err != nil {
		return nil, nil, domain.Invalidf("read JSON lines: %v", err)
	}
	return out, mc, nil
}

func mem0FromJSON(v any) ([]map[string]any, *mem0Context, error) {
	mc := &mem0Context{harness: "mem0", apps: map[string]string{}}
	objects := func(arr []any) []map[string]any {
		var out []map[string]any
		for _, x := range arr {
			if m, ok := x.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	}
	switch t := v.(type) {
	case []any:
		return objects(t), mc, nil
	case map[string]any:
		if arr, ok := t["results"].([]any); ok {
			return objects(arr), mc, nil
		}
		if arr, ok := t["memories"].([]any); ok {
			mc.harness = "openmemory"
			if apps, ok := t["apps"].([]any); ok {
				for _, a := range objects(apps) {
					if id, name := str(a["id"]), str(a["name"]); id != "" && name != "" {
						mc.apps[id] = name
					}
				}
			}
			if u, ok := t["user"].(map[string]any); ok {
				mc.userID = firstStr(u, "user_id", "id")
			}
			return objects(arr), mc, nil
		}
		if arr, ok := t["items"].([]any); ok {
			mc.harness = "openmemory"
			return objects(arr), mc, nil
		}
		if firstStr(t, "memory", "content", "text", "data") != "" {
			return []map[string]any{t}, mc, nil
		}
	}
	return nil, nil, domain.Invalidf("not a Mem0 export: expected a list of memories, or an object with results, memories or items")
}

func mem0Zip(data []byte) ([]map[string]any, *mem0Context, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, domain.Invalidf("invalid zip archive: %v", err)
	}
	rank := func(name string) int {
		switch strings.ToLower(path.Base(name)) {
		case "memories.json":
			return 0
		case "memories.jsonl", "memories.jsonl.gz":
			return 1
		}
		if strings.HasSuffix(strings.ToLower(name), ".json") || strings.Contains(strings.ToLower(name), ".jsonl") {
			return 2
		}
		return -1
	}
	files := append([]*zip.File(nil), zr.File...)
	sort.SliceStable(files, func(i, j int) bool { return rank(files[i].Name) < rank(files[j].Name) })
	for _, f := range files {
		if rank(f.Name) < 0 || f.FileInfo().IsDir() {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return nil, nil, domain.Invalidf("zip entry %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(io.LimitReader(rc, MaxImportBytes+1))
		rc.Close()
		if err != nil {
			return nil, nil, domain.Invalidf("zip entry %s: %v", f.Name, err)
		}
		if len(b) > MaxImportBytes {
			return nil, nil, domain.Invalidf("zip entry %s exceeds %d MiB", f.Name, MaxImportBytes>>20)
		}
		recs, mc, err := mem0Records(b)
		if err == nil {
			mc.harness = "openmemory"
			return recs, mc, nil
		}
	}
	return nil, nil, domain.Invalidf("zip archive has no memories.json or memories.jsonl")
}

func mem0Memory(line int, r map[string]any, mc *mem0Context, projectBy string) service.ImportMemory {
	im := service.ImportMemory{Line: line, ExternalID: str(r["id"])}
	content := firstStr(r, "memory", "content", "text", "data")
	if strings.TrimSpace(content) == "" {
		im.Err = "record has no memory text (memory/content/text)"
		return im
	}
	state := strings.ToLower(firstStr(r, "state", "status"))
	if state == "deleted" {
		im.Skip = "deleted in the source"
		return im
	}
	app := firstStr(r, "app_name")
	switch a := r["app"].(type) {
	case string:
		if app == "" {
			app = a
		}
	case map[string]any:
		if app == "" {
			app = str(a["name"])
		}
	}
	if app == "" {
		if id := firstStr(r, "app_id"); id != "" {
			app = mc.apps[id]
			if app == "" {
				app = id
			}
		}
	}
	userID := firstStr(r, "user_id")
	if userID == "" {
		userID = mc.userID
	}
	agentID, runID := firstStr(r, "agent_id"), firstStr(r, "run_id")
	var tags []string
	if cats, ok := r["categories"].([]any); ok {
		for _, c := range cats {
			switch cv := c.(type) {
			case string:
				tags = append(tags, cv)
			case map[string]any:
				if n := str(cv["name"]); n != "" {
					tags = append(tags, n)
				}
			}
		}
	}
	meta := r["metadata"]
	if meta == nil {
		meta = r["metadata_"]
	}
	excerpt := map[string]any{}
	for k, v := range map[string]any{"mem0_id": im.ExternalID, "user_id": userID, "agent_id": agentID, "run_id": runID, "app": app} {
		if s, _ := v.(string); s != "" {
			excerpt[k] = s
		}
	}
	if m, ok := meta.(map[string]any); ok && len(m) > 0 {
		excerpt["metadata"] = m
	}
	if len(tags) > 0 {
		excerpt["categories"] = tags
	}
	exb, _ := json.Marshal(excerpt)
	status := domain.StatusActive
	if state == "archived" {
		status = domain.StatusArchived
	}
	im.Memory = domain.Memory{
		Content:   content,
		Kind:      domain.KindNote,
		Mode:      domain.ModeManual,
		Status:    status,
		Trust:     domain.TrustAgent,
		Scope:     domain.Scope{Tags: tags},
		Source:    domain.Source{Harness: mc.harness, Excerpt: domain.TruncateRunes(string(exb), domain.ExcerptLimit)},
		CreatedAt: service.ParseTimeOr(firstStr(r, "created_at")),
	}
	im.Reason = "imported from " + mc.harness
	if im.ExternalID != "" {
		im.Reason += " (id " + im.ExternalID + ")"
	}
	key := ""
	switch strings.ToLower(projectBy) {
	case "agent":
		key = agentID
	case "user":
		key = userID
	default:
		key = app
		if key == "" {
			key = agentID
		}
		if key == "" {
			key = userID
		}
	}
	if key == "" {
		key = "default"
	}
	im.ProjectName = mem0ProjectName(key)
	return im
}

// mem0ProjectName is the project created for a Mem0 user/agent/app.
func mem0ProjectName(key string) string {
	key = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return '-'
		}
		return r
	}, strings.TrimSpace(key))
	return domain.TruncateRunes("mem0-"+key, 100)
}

func str(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return fmt.Sprint(t)
	}
	return ""
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if s := str(m[k]); s != "" {
			return s
		}
	}
	return ""
}
