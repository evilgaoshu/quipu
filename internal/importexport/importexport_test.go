package importexport_test

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	ie "github.com/evilgaoshu/quipu/internal/importexport"
	"github.com/evilgaoshu/quipu/internal/search"
	"github.com/evilgaoshu/quipu/internal/service"
)

func readFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestParseMem0Shapes(t *testing.T) {
	b, err := ie.ParseMem0(readFile(t, "mem0_results.json"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Memories) != 4 {
		t.Fatalf("results: %d records", len(b.Memories))
	}
	m := b.Memories[0]
	if m.Memory.Kind != domain.KindNote || m.Memory.Mode != domain.ModeManual || m.Memory.Trust != domain.TrustAgent ||
		m.Memory.Source.Harness != "mem0" || m.ExternalID != "0b8f8e5c-1111-4a5e-9c1e-000000000001" ||
		strings.Join(m.Memory.Scope.Tags, ",") != "preferences,tooling" || m.ProjectName != "mem0-sample-user" {
		t.Errorf("record 1 = %+v", m)
	}
	var ex map[string]any
	if err := json.Unmarshal([]byte(m.Memory.Source.Excerpt), &ex); err != nil || ex["user_id"] != "sample-user" || ex["metadata"] == nil {
		t.Errorf("excerpt = %s", m.Memory.Source.Excerpt)
	}
	if m.Memory.CreatedAt.IsZero() || m.Memory.CreatedAt.Year() != 2025 {
		t.Errorf("created_at = %v", m.Memory.CreatedAt)
	}
	if b.Memories[1].ProjectName != "mem0-sample-agent" {
		t.Errorf("agent record project = %s", b.Memories[1].ProjectName)
	}
	if b.Memories[3].Err == "" {
		t.Error("record without text should be an error")
	}

	b, err = ie.ParseMem0(readFile(t, "openmemory_export.json"), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Memories) != 3 || b.Memories[0].ProjectName != "mem0-cursor" || b.Memories[0].Memory.Source.Harness != "openmemory" ||
		b.Memories[1].Memory.Status != domain.StatusArchived || b.Memories[2].Skip == "" || b.Memories[0].Memory.Scope.Tags[0] != "work" {
		t.Errorf("openmemory = %+v", b.Memories)
	}
	b, err = ie.ParseMem0(readFile(t, "openmemory_export.json"), "user")
	if err != nil || b.Memories[0].ProjectName != "mem0-sample-user" {
		t.Errorf("project_by=user: %v %+v", err, b)
	}

	// OpenMemory zip with memories.jsonl.gz.
	var gz bytes.Buffer
	gw := gzip.NewWriter(&gz)
	gw.Write([]byte(`{"id":"x1","content":"Zip memory one","app":"cursor","state":"active"}` + "\n" +
		`{"id":"x2","content":"Zip memory two","app":"cursor","state":"paused"}` + "\n"))
	gw.Close()
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	f, _ := zw.Create("memories.jsonl.gz")
	f.Write(gz.Bytes())
	zw.Close()
	b, err = ie.ParseMem0(zb.Bytes(), "")
	if err != nil || len(b.Memories) != 2 || b.Memories[0].Memory.Content != "Zip memory one" || b.Memories[0].ProjectName != "mem0-cursor" {
		t.Errorf("zip: %v %+v", err, b)
	}
	if ie.Detect("export.zip", zb.Bytes()) != ie.FormatMem0 || ie.Detect("x.md", nil) != ie.FormatMarkdown {
		t.Error("detect")
	}
	if _, err := ie.ParseMem0([]byte(`{"hello":"world"}`), ""); err == nil {
		t.Error("unrelated JSON accepted")
	}
}

func TestMem0ImportDedupeDryRunAndSearch(t *testing.T) {
	e := apitest.New(t)
	ctx := e.Ctx
	opts := ie.ImportOptions{Format: ie.FormatMem0, ProjectID: e.Project.ID, DryRun: true}
	rep, err := e.App.ImportExport.Import(ctx, e.Alice, bytes.NewReader(readFile(t, "mem0_results.json")), opts)
	if err != nil {
		t.Fatal(err)
	}
	if !rep.DryRun || rep.Created != 2 || rep.Duplicates != 1 || rep.Errors != 1 {
		t.Errorf("dry run = %+v", rep)
	}
	list, _ := e.App.Memories.List(ctx, e.Alice, service.ListMemoriesInput{ProjectIDs: []string{e.Project.ID}})
	if len(list) != 0 {
		t.Fatalf("dry run wrote %d memories", len(list))
	}

	opts.DryRun = false
	rep, err = e.App.ImportExport.Import(ctx, e.Alice, bytes.NewReader(readFile(t, "mem0_results.json")), opts)
	if err != nil || rep.Created != 2 || rep.Duplicates != 1 || rep.Errors != 1 {
		t.Fatalf("import = %+v %v", rep, err)
	}
	list, _ = e.App.Memories.List(ctx, e.Alice, service.ListMemoriesInput{ProjectIDs: []string{e.Project.ID}})
	if len(list) != 2 {
		t.Fatalf("imported %d", len(list))
	}
	for _, m := range list {
		if m.Trust != domain.TrustAgent || m.Mode != domain.ModeManual || m.Kind != domain.KindNote || m.CreatedBy.ID != e.Alice.UserID {
			t.Errorf("imported memory = %+v", m)
		}
	}
	// Importing again finds only duplicates.
	rep, err = e.App.ImportExport.Import(ctx, e.Alice, bytes.NewReader(readFile(t, "mem0_results.json")), opts)
	if err != nil || rep.Created != 0 || rep.Duplicates != 3 {
		t.Errorf("re-import = %+v %v", rep, err)
	}
	// Imported memories are searchable (manual memories are search-only).
	res, err := e.App.Search.Search(ctx, e.Alice, search.Request{Query: "staging database port"})
	if err != nil || len(res.Items) == 0 || !strings.Contains(res.Items[0].Memory.Content, "6543") {
		t.Errorf("search after import: %v %+v", err, res)
	}

	// Without a target project memories are grouped into mem0-<app> projects.
	rep, err = e.App.ImportExport.Import(ctx, e.Alice, bytes.NewReader(readFile(t, "openmemory_export.json")), ie.ImportOptions{})
	if err != nil || rep.Created != 2 || rep.Skipped != 1 || len(rep.ProjectsCreated) != 2 {
		t.Fatalf("openmemory import = %+v %v", rep, err)
	}
	pa, err := e.App.Projects.Find(ctx, e.Alice, "mem0-claude")
	if err != nil {
		t.Fatal(err)
	}
	arch, _ := e.App.Memories.List(ctx, e.Alice, service.ListMemoriesInput{ProjectIDs: []string{pa.Project.ID},
		Statuses: []domain.MemoryStatus{domain.StatusArchived}})
	if len(arch) != 1 {
		t.Errorf("archived import: %d", len(arch))
	}

	// Agents cannot import.
	_, key := e.Agent(e.Alice, "cc", domain.PermAll, e.Project)
	ap, _ := e.App.Agents.Authenticate(ctx, key)
	if _, err := e.App.ImportExport.Import(ctx, ap, bytes.NewReader(readFile(t, "mem0_list.json")), ie.ImportOptions{ProjectID: e.Project.ID}); err == nil {
		t.Error("agent import allowed")
	}
}

func TestImportRedactsSecrets(t *testing.T) {
	e := apitest.New(t)
	// A made-up key in the AWS access key format (not a real credential).
	data := `[{"id":"1","memory":"deploy key is AKIA3XQ7Z2PL9KMW4TRB for the bucket"},{"id":"2","memory":"plain fact"}]`
	rep, err := e.App.ImportExport.Import(e.Ctx, e.Alice, strings.NewReader(data), ie.ImportOptions{ProjectID: e.Project.ID})
	if err != nil || rep.Created != 2 || rep.Redacted != 1 || len(rep.Items[0].Redactions) == 0 {
		t.Fatalf("report = %+v %v", rep, err)
	}
	m, err := e.App.Memories.Get(e.Ctx, e.Alice, rep.Items[0].MemoryID)
	e.Must(err)
	if strings.Contains(m.Content, "AKIA3XQ7Z2PL9KMW4TRB") || !strings.Contains(m.Content, "[REDACTED:") || len(m.Redactions) == 0 {
		t.Errorf("stored = %q %v", m.Content, m.Redactions)
	}
	vs, _ := e.App.Memories.Versions(e.Ctx, e.Alice, m.ID)
	for _, v := range vs {
		if strings.Contains(v.Snapshot.Content, "AKIA3XQ7Z2PL9KMW4TRB") {
			t.Error("secret kept in version history")
		}
	}
}

func TestJSONLRoundTripIsLossless(t *testing.T) {
	src := apitest.New(t)
	ctx := src.Ctx
	a := src.App
	mk := func(content string, kind domain.MemoryKind) *domain.Memory {
		res, err := a.Memories.Create(ctx, src.Alice, service.CreateMemoryInput{ProjectID: src.Project.ID, Content: content, Kind: kind,
			Scope: domain.Scope{Tags: []string{"t"}}, Source: domain.Source{Repo: "github.com/o/r", Harness: "cli"}})
		src.Must(err)
		return res.Memory
	}
	m1 := mk("first memory", domain.KindFact)
	c := "first memory, edited"
	_, err := a.Memories.Update(ctx, src.Alice, m1.ID, service.UpdateMemoryInput{Content: &c, Reason: "edit"})
	src.Must(err)
	m2 := mk("second memory", domain.KindDecision)
	_, err = a.Memories.Archive(ctx, src.Alice, m2.ID, "old")
	src.Must(err)
	m3 := mk("third memory", domain.KindNote)
	_, err = a.Memories.Delete(ctx, src.Alice, m3.ID, "gone")
	src.Must(err)

	var buf bytes.Buffer
	src.Must(a.ImportExport.Export(ctx, src.Alice, ie.ExportOptions{Format: ie.FormatJSONL}, &buf, nil))
	out := buf.String()
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if !strings.Contains(lines[0], `"format":"quipu-jsonl"`) || !strings.Contains(lines[0], `"version":1`) ||
		!strings.Contains(lines[len(lines)-1], `"type":"end"`) || len(lines) != 1+1+3+1 {
		t.Fatalf("export:\n%s", out)
	}
	if strings.Contains(out, "qp_") || strings.Contains(out, "api_key") {
		t.Error("export contains key material")
	}

	// Into a fresh instance: same ids, history, statuses.
	dst := apitest.New(t)
	rep, err := dst.App.ImportExport.Import(dst.Ctx, dst.Alice, strings.NewReader(out), ie.ImportOptions{})
	if err != nil || rep.Created != 3 || rep.Errors != 0 {
		t.Fatalf("import = %+v %v", rep, err)
	}
	got, err := dst.App.Memories.Get(dst.Ctx, dst.Alice, m1.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != c || got.Version != 2 || got.Source.Repo != "github.com/o/r" || got.Trust != domain.TrustHuman {
		t.Errorf("m1 = %+v", got)
	}
	vs, _ := dst.App.Memories.Versions(dst.Ctx, dst.Alice, m1.ID)
	if len(vs) != 2 || vs[0].Op != domain.OpCreate || vs[1].Reason != "edit" || vs[0].Snapshot.Content != "first memory" {
		t.Errorf("versions = %+v", vs)
	}
	if g2, _ := dst.App.Memories.Get(dst.Ctx, dst.Alice, m2.ID); g2 == nil || g2.Status != domain.StatusArchived {
		t.Errorf("m2 = %+v", g2)
	}
	if g3, _ := dst.App.Memories.Get(dst.Ctx, dst.Alice, m3.ID); g3 == nil || g3.Status != domain.StatusDeleted {
		t.Errorf("m3 = %+v", g3)
	}
	// The project name was matched (the destination's own "personal").
	if got.ProjectID != dst.Project.ID {
		t.Errorf("imported into %s, want %s", got.ProjectID, dst.Project.ID)
	}
	// Importing the same file again: nothing new.
	rep, err = dst.App.ImportExport.Import(dst.Ctx, dst.Alice, strings.NewReader(out), ie.ImportOptions{})
	if err != nil || rep.Created != 0 || rep.Duplicates != 3 {
		t.Errorf("re-import = %+v %v", rep, err)
	}
	if _, err := dst.App.ImportExport.Import(dst.Ctx, dst.Alice, strings.NewReader(`{"type":"header","format":"quipu-jsonl","version":99}`), ie.ImportOptions{}); err == nil {
		t.Error("future version accepted")
	}
}

func TestMarkdownRoundTrip(t *testing.T) {
	e := apitest.New(t)
	ctx := e.Ctx
	for _, in := range []service.CreateMemoryInput{
		{Content: "Migrations must be tested on MySQL 8", Kind: domain.KindDecision},
		{Content: "Release steps:\n\n1. tag\n2. push\n\n```\nmake release\n```", Kind: domain.KindProcedure, Mode: domain.ModePinned},
		{Content: "Likes short commits", Kind: domain.KindPreference},
	} {
		in.ProjectID = e.Project.ID
		_, err := e.App.Memories.Create(ctx, e.Alice, in)
		e.Must(err)
	}
	var md bytes.Buffer
	e.Must(e.App.ImportExport.Export(ctx, e.Alice, ie.ExportOptions{Format: ie.FormatMarkdown, ProjectIDs: []string{e.Project.ID}}, nil,
		func(name string) (io.WriteCloser, error) {
			if name != "personal.md" {
				t.Errorf("file name %q", name)
			}
			return nopWC{&md}, nil
		}))
	text := md.String()
	for _, want := range []string{"# personal", "## Decisions", "## Procedures", "## Preferences", "<!-- quipu:id="} {
		if !strings.Contains(text, want) {
			t.Errorf("markdown lacks %q:\n%s", want, text)
		}
	}
	// Unchanged round trip.
	rep, err := e.App.ImportExport.Import(ctx, e.Alice, strings.NewReader(text), ie.ImportOptions{Name: "personal.md"})
	if err != nil || rep.Unchanged != 3 || rep.Created != 0 {
		t.Fatalf("round trip = %+v %v\n%s", rep, err, text)
	}
	// Edit one memory, add a paragraph and a list item.
	edited := strings.Replace(text, "Likes short commits", "Likes small, focused commits", 1) +
		"\n## Facts\n\n- CI runs on GitHub Actions\n\nA paragraph memory\nspanning two lines.\n"
	rep, err = e.App.ImportExport.Import(ctx, e.Alice, strings.NewReader(edited), ie.ImportOptions{ProjectID: e.Project.ID})
	if err != nil || rep.Updated != 1 || rep.Unchanged != 2 || rep.Created != 2 {
		t.Fatalf("edited import = %+v %v", rep, err)
	}
	list, _ := e.App.Memories.List(ctx, e.Alice, service.ListMemoriesInput{ProjectIDs: []string{e.Project.ID}})
	byContent := map[string]*domain.Memory{}
	for _, m := range list {
		byContent[m.Content] = m
	}
	if m := byContent["Likes small, focused commits"]; m == nil || m.Version != 2 || m.Kind != domain.KindPreference {
		t.Errorf("edited memory = %+v", m)
	}
	if m := byContent["CI runs on GitHub Actions"]; m == nil || m.Kind != domain.KindFact {
		t.Errorf("new item = %+v", m)
	}
	if m := byContent["A paragraph memory\nspanning two lines."]; m == nil {
		t.Errorf("paragraph not imported: %v", list)
	}
	if m := byContent["Release steps:\n\n1. tag\n2. push\n\n```\nmake release\n```"]; m == nil || m.Mode != domain.ModePinned {
		t.Errorf("multi-line memory changed: %q", text)
	}
}

type nopWC struct{ io.Writer }

func (nopWC) Close() error { return nil }

func TestImportExportHTTP(t *testing.T) {
	e := apitest.New(t)
	c := e.Login("alice", apitest.Password)

	// Multipart upload, dry run.
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "memories.json")
	fw.Write(readFile(t, "mem0_list.json"))
	mw.WriteField("project_id", e.Project.ID)
	mw.WriteField("dry_run", "true")
	mw.Close()
	cks, csrf := login(t, e)
	req, _ := http.NewRequest("POST", e.Server.URL+"/v1/import", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("X-CSRF-Token", csrf)
	for _, ck := range cks {
		req.AddCookie(ck)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var rep service.ImportReport
	json.NewDecoder(resp.Body).Decode(&rep)
	resp.Body.Close()
	if resp.StatusCode != 200 || !rep.DryRun || rep.Created != 2 || rep.Format != "mem0" {
		t.Fatalf("multipart dry run: %d %+v", resp.StatusCode, rep)
	}

	// Raw body with query parameters.
	c.Do("POST", "/v1/import?format=mem0&project_id="+e.Project.ID, string(readFile(t, "mem0_list.json"))).Want(200).JSON(&rep)
	if rep.Created != 2 || rep.DryRun {
		t.Errorf("raw import = %+v", rep)
	}
	c.Do("POST", "/v1/import?format=yaml&project_id="+e.Project.ID, "x").WantError(400, "invalid_argument")

	// Export.
	r := c.Do("GET", "/v1/export", nil).Want(200)
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/x-ndjson") || !strings.Contains(r.Header.Get("Content-Disposition"), ".jsonl") ||
		!r.Contains(`"type":"header"`) {
		t.Errorf("jsonl export: %v %s", r.Header, r.Body)
	}
	r = c.Do("GET", "/v1/export?format=markdown&project_id="+e.Project.ID, nil).Want(200)
	if !strings.HasPrefix(r.Header.Get("Content-Type"), "text/markdown") || !r.Contains("## Facts") && !r.Contains("## Notes") {
		t.Errorf("markdown export: %v %s", r.Header, r.Body)
	}
	c.Do("POST", "/v1/projects", map[string]any{"name": "work"}).Want(201)
	r = c.Do("GET", "/v1/export?format=markdown", nil).Want(200)
	if r.Header.Get("Content-Type") != "application/zip" {
		t.Errorf("multi-project markdown: %v", r.Header)
	}
	c.Do("GET", "/v1/export?project_id=nope", nil).WantError(400, "invalid_argument")

	_, key := e.Agent(e.Alice, "cc", domain.PermAll, e.Project)
	e.Bearer(key).Do("GET", "/v1/export", nil).WantError(403, "forbidden")
	e.Bearer(key).Do("POST", "/v1/import?project_id="+e.Project.ID, "[]").WantError(403, "forbidden")
}

// login opens a separate session for a hand-built request.
func login(t *testing.T, e *apitest.Env) ([]*http.Cookie, string) {
	t.Helper()
	body := `{"username":"alice","password":"` + apitest.Password + `"}`
	resp, err := http.Post(e.Server.URL+"/v1/auth/login", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var lr struct {
		CSRF string `json:"csrf_token"`
	}
	json.NewDecoder(resp.Body).Decode(&lr)
	return resp.Cookies(), lr.CSRF
}
