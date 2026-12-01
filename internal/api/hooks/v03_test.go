package hooks_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/service"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Superseded memories are not injected; injection logs carry dropped
// candidates, the prompt threshold, memory summaries and hits; the memory
// detail page can list a memory's injections; sessions show their last
// extraction run.
func TestInjectionV03(t *testing.T) {
	f := setup(t)
	old := f.memory(f.Alice, "Widgets deploy with make deploy-widgets.", domain.ModePinned, domain.Scope{})
	repl := f.memory(f.Alice, "Widgets deploy with the release workflow.", domain.ModePinned, domain.Scope{})
	_, err := f.App.Memories.AddRelation(f.Ctx, f.Alice, repl.ID, service.AddRelationInput{ToID: old.ID, Type: domain.RelSupersedes})
	f.Must(err)
	// Many auto memories so that the auto limit drops some.
	_, err = f.App.Projects.PutSettings(f.Ctx, f.Alice, f.Project.ID, service.ProjectSettingsInput{AutoInjectLimit: ptr(1)})
	f.Must(err)
	autos := map[string]string{}
	for _, c := range []string{"Widgets fact alpha.", "Widgets fact beta."} {
		autos[f.memory(f.Alice, c, domain.ModeAuto, domain.Scope{}).ID] = c
	}

	ctx := additional(t, f.hook("SessionStart", map[string]any{"source": "startup"}).Want(http.StatusOK))
	if strings.Contains(ctx, old.ID) || !strings.Contains(ctx, repl.ID) {
		t.Fatalf("superseded memory injected or replacement missing:\n%s", ctx)
	}
	c := f.Login("alice", apitest.Password)
	var list struct {
		Items []struct {
			ID       string                    `json:"id"`
			Details  json.RawMessage           `json:"details"`
			Memories map[string]map[string]any `json:"memories"`
		} `json:"items"`
	}
	c.Do("GET", "/v1/injections", nil).Want(200).JSON(&list)
	if len(list.Items) != 1 {
		t.Fatalf("injections = %d", len(list.Items))
	}
	var det struct {
		Dropped []struct {
			ID, Reason string
		} `json:"dropped"`
	}
	f.Must(json.Unmarshal(list.Items[0].Details, &det))
	if len(det.Dropped) == 0 || det.Dropped[0].Reason != "limit" || autos[det.Dropped[0].ID] == "" {
		t.Fatalf("dropped = %s", list.Items[0].Details)
	}
	dropped := det.Dropped[0].ID
	var a1 string // the auto memory that was injected
	for id := range autos {
		if id != dropped {
			a1 = id
		}
	}
	if m := list.Items[0].Memories[repl.ID]; m == nil || m["kind"] != "fact" || !strings.Contains(m["content"].(string), "release workflow") {
		t.Errorf("memories = %v", list.Items[0].Memories)
	}
	// Dropped candidates are summarised too (#34), without a hit.
	if m := list.Items[0].Memories[dropped]; m == nil || m["content"] != autos[dropped] || m["mode"] != "auto" || m["hit"] != nil {
		t.Errorf("dropped memory not summarised: %v", list.Items[0].Memories)
	}

	// Prompt injection records min_score.
	r := f.hook("UserPromptSubmit", map[string]any{"prompt": strings.TrimSuffix(autos[dropped], ".")}).Want(http.StatusOK)
	_ = r
	c.Do("GET", "/v1/injections?limit=1", nil).Want(200).JSON(&list)
	if len(list.Items) != 1 || !strings.Contains(string(list.Items[0].Details), `"min_score"`) {
		t.Errorf("prompt details lack min_score: %s", list.Items[0].Details)
	}

	// Injection history of one memory.
	c.Do("GET", "/v1/injections?memory_id="+repl.ID, nil).Want(200).JSON(&list)
	if len(list.Items) != 1 {
		t.Errorf("history of repl = %d", len(list.Items))
	}
	c.Do("GET", "/v1/injections?memory_id="+old.ID, nil).Want(200).JSON(&list)
	if len(list.Items) != 0 {
		t.Errorf("history of superseded = %d", len(list.Items))
	}
	c.Do("GET", "/v1/injections?memory_id=01NOPE", nil).WantError(404, "not_found")

	// An assistant message citing the memory is a hit, shown in the view.
	sess := onlySession(t, f)
	_, err = f.App.Store.AppendSessionEvents(f.Ctx, sess.ID, []store.SessionEvent{{Role: "assistant", Content: "Using [m:" + a1 + "]."}})
	f.Must(err)
	c.Do("GET", "/v1/injections?memory_id="+a1, nil).Want(200).JSON(&list)
	if len(list.Items) != 1 || list.Items[0].Memories[a1]["hit"] == nil {
		t.Errorf("hit not shown: %+v", list.Items)
	}

	// last_extraction on sessions.
	f.Must(f.App.Store.InsertExtractionRun(f.Ctx, &store.ExtractionRun{SessionID: sess.ID, Status: "failed", Error: "gateway said no"}))
	var sessions struct {
		Items []struct {
			LastExtraction *struct{ Status, Error string } `json:"last_extraction"`
		} `json:"items"`
	}
	c.Do("GET", "/v1/sessions", nil).Want(200).JSON(&sessions)
	if len(sessions.Items) != 1 || sessions.Items[0].LastExtraction == nil || sessions.Items[0].LastExtraction.Status != "failed" {
		t.Errorf("last_extraction = %+v", sessions.Items)
	}
	// Reviews by session: none here, but the filter is accepted.
	c.Do("GET", "/v1/reviews?session_id="+sess.ID, nil).Want(200)
}

func ptr[T any](v T) *T { return &v }
