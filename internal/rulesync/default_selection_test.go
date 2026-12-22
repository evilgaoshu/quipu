package rulesync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// selectionServer serves one project with a confirmed memory, an unconfirmed
// pinned one and an unconfirmed auto one. settings is the response of the
// settings endpoint; "" answers 404 and "boom" answers 500.
func selectionServer(t *testing.T, kind domain.ProjectKind, settings string, asked *int) *Client {
	t.Helper()
	proj := &domain.Project{ID: "01PROJ", Name: "demo", Kind: kind}
	mem := func(id, content string, mode domain.MemoryMode, trust domain.Trust) *domain.Memory {
		return &domain.Memory{ID: id, ProjectID: proj.ID, Kind: domain.KindFact, Mode: mode, Trust: trust,
			Status: domain.StatusActive, Content: content}
	}
	mems := []*domain.Memory{
		mem("01A", "Confirmed rule.", domain.ModeAuto, domain.TrustHuman),
		mem("01B", "Unconfirmed pinned rule.", domain.ModePinned, domain.TrustAgent),
		mem("01C", "Unconfirmed note.", domain.ModeAuto, domain.TrustAgent),
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/projects":
			json.NewEncoder(w).Encode(map[string]any{"items": []ProjectAccess{{Project: proj, Perms: domain.PermRead}}})
		case "/v1/projects/01PROJ/memories":
			json.NewEncoder(w).Encode(map[string]any{"items": mems})
		case "/v1/projects/01PROJ/settings":
			*asked++
			switch settings {
			case "":
				http.NotFound(w, r)
			case "boom":
				http.Error(w, `{"error":{"code":"internal","message":"boom"}}`, http.StatusInternalServerError)
			default:
				w.Write([]byte(settings))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, APIKey: "qp_test"}
}

func TestDefaultSelectionFollowsInjectTrust(t *testing.T) {
	const human, anyTrust = `{"inject_trust":"human"}`, `{"inject_trust":"any"}`
	for _, tc := range []struct {
		name     string
		kind     domain.ProjectKind
		settings string
		include  string
		want     []string // memory IDs
		leftOut  []string
		unknown  bool // inject_trust could not be read
	}{
		{name: "team, human", kind: domain.ProjectTeam, settings: human, want: []string{"01A"}, leftOut: []string{"01B"}},
		{name: "team, any", kind: domain.ProjectTeam, settings: anyTrust, want: []string{"01B", "01A"}},
		{name: "team, unknown value", kind: domain.ProjectTeam, settings: `{"inject_trust":"reviewed"}`, want: []string{"01A"}, leftOut: []string{"01B"}},
		{name: "team, server without settings", kind: domain.ProjectTeam, want: []string{"01A"}, leftOut: []string{"01B"}, unknown: true},
		{name: "team, server error", kind: domain.ProjectTeam, settings: "boom", want: []string{"01A"}, leftOut: []string{"01B"}, unknown: true},
		{name: "team, field missing", kind: domain.ProjectTeam, settings: `{}`, want: []string{"01A"}, leftOut: []string{"01B"}, unknown: true},
		{name: "personal", kind: domain.ProjectPersonal, settings: human, want: []string{"01B", "01A"}},
		{name: "explicit default value", kind: domain.ProjectTeam, settings: human, include: "human,pinned", want: []string{"01B", "01A"}},
		{name: "explicit pinned", kind: domain.ProjectTeam, settings: human, include: "pinned", want: []string{"01B"}},
		{name: "explicit all", kind: domain.ProjectTeam, settings: human, include: "all", want: []string{"01B", "01A", "01C"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			asked := 0
			client := selectionServer(t, tc.kind, tc.settings, &asked)
			dir := t.TempDir()
			path := filepath.Join(dir, "CLAUDE.md")
			// A block written by an earlier version, holding all three.
			stale := "# Demo\n\n" + BeginMarker("01PROJ") + "\n\n## Facts\n\n" +
				"- Confirmed rule. <!-- quipu:id=01A mode=auto trust=human -->\n" +
				"- Unconfirmed pinned rule. <!-- quipu:id=01B mode=pinned trust=agent -->\n" +
				"- Unconfirmed note. <!-- quipu:id=01C mode=auto trust=agent -->\n\n" + EndMarker + "\n"
			if err := os.WriteFile(path, []byte(stale), 0o644); err != nil {
				t.Fatal(err)
			}
			opts := Options{Dir: dir, Include: tc.include, AllowPersonal: true}
			run := func() (*Report, map[string]any) {
				rep, err := Sync(context.Background(), client, opts)
				if err != nil {
					t.Fatal(err)
				}
				b, err := json.Marshal(rep)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]any
				if err := json.Unmarshal(b, &fields); err != nil {
					t.Fatal(err)
				}
				return rep, fields
			}
			rep, fields := run()
			if !slices.Equal(rep.MemoryIDs, tc.want) {
				t.Errorf("selected = %v, want %v", rep.MemoryIDs, tc.want)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			got := ExtractBlockMemoryIDs(data)
			slices.Sort(got)
			want := slices.Sorted(slices.Values(tc.want))
			if !slices.Equal(got, want) || !strings.HasPrefix(string(data), "# Demo\n\n") {
				t.Errorf("file holds %v, want %v:\n%s", got, want, data)
			}
			var leftOut []string
			ids, _ := fields["excluded_unconfirmed_pinned_ids"].([]any)
			for _, id := range ids {
				leftOut = append(leftOut, id.(string))
			}
			n, _ := fields["excluded_unconfirmed_pinned"].(float64)
			if !slices.Equal(leftOut, tc.leftOut) || int(n) != len(tc.leftOut) {
				t.Errorf("left out = %v (%v), want %v", leftOut, n, tc.leftOut)
			}
			if msg, _ := fields["settings_error"].(string); (msg != "") != tc.unknown {
				t.Errorf("settings_error = %q", msg)
			}
			if wantAsked := tc.kind == domain.ProjectTeam && tc.include == ""; (asked > 0) != wantAsked {
				t.Errorf("settings requested %d times", asked)
			}
			// Running again changes nothing.
			rep, _ = run()
			if rep.Files[0].Status != StatusUnchanged {
				t.Errorf("second run: %s", rep.Files[0].Status)
			}
		})
	}
}
