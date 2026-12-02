package hooks_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/api/hooks"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/rulesync"
)

func TestHookExcludesSyncedRuleMemories(t *testing.T) {
	f := setup(t)
	syncedPinned := f.memory(f.Alice, "Never push directly to main.", domain.ModePinned, domain.Scope{})
	unsyncedPinned := f.memory(f.Alice, "Run make vet before commit.", domain.ModePinned, domain.Scope{})
	syncedAuto := f.memory(f.Alice, "Widgets database uses wal journal mode.", domain.ModeAuto, domain.Scope{Repos: []string{"github.com/acme/widgets"}})
	unsyncedAuto := f.memory(f.Alice, "Widgets cache uses redis cluster.", domain.ModeAuto, domain.Scope{Repos: []string{"github.com/acme/widgets"}})

	// SessionStart from hook client reporting syncedPinned and syncedAuto in rule_memory_ids.
	r := f.hook("SessionStart", map[string]any{
		"source": "startup",
		"quipu": map[string]any{
			"repo":            "github.com/acme/widgets",
			"root":            f.repoDir,
			"rule_memory_ids": []string{syncedPinned.ID, syncedAuto.ID},
		},
	}).Want(http.StatusOK)
	var cr hooks.ClientResponse
	r.JSON(&cr)
	var out struct {
		HookSpecificOutput struct {
			AdditionalContext string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	f.Must(json.Unmarshal(cr.Output, &out))
	ctx := out.HookSpecificOutput.AdditionalContext

	if strings.Contains(ctx, syncedPinned.ID) || strings.Contains(ctx, syncedAuto.ID) {
		t.Fatalf("synced memories must not be injected:\n%s", ctx)
	}
	if !strings.Contains(ctx, unsyncedPinned.ID) || !strings.Contains(ctx, unsyncedAuto.ID) {
		t.Fatalf("unsynced memories missing from injection:\n%s", ctx)
	}

	// Verify injection log records excluded_by_rules and dropped reason in_rules_file.
	c := f.Login("alice", apitest.Password)
	var list struct {
		Items []struct {
			Event     string                    `json:"event"`
			MemoryIDs []string                  `json:"memory_ids"`
			Details   json.RawMessage           `json:"details"`
			Memories  map[string]map[string]any `json:"memories"`
		} `json:"items"`
	}
	c.Do("GET", "/v1/injections", nil).Want(http.StatusOK).JSON(&list)
	if len(list.Items) != 1 {
		t.Fatalf("expected 1 injection log row, got %d", len(list.Items))
	}
	var det struct {
		ExcludedByRules int `json:"excluded_by_rules"`
		Dropped         []struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		} `json:"dropped"`
	}
	f.Must(json.Unmarshal(list.Items[0].Details, &det))
	if det.ExcludedByRules != 2 {
		t.Fatalf("excluded_by_rules = %d, want 2 (details: %s)", det.ExcludedByRules, list.Items[0].Details)
	}
	droppedReasons := map[string]string{}
	for _, d := range det.Dropped {
		droppedReasons[d.ID] = d.Reason
	}
	if droppedReasons[syncedPinned.ID] != "in_rules_file" || droppedReasons[syncedAuto.ID] != "in_rules_file" {
		t.Fatalf("dropped reasons = %v, want in_rules_file for both synced memories", droppedReasons)
	}
	if list.Items[0].Memories[syncedPinned.ID] == nil || list.Items[0].Memories[syncedAuto.ID] == nil {
		t.Fatalf("excluded memories should be summarised in injection view: %+v", list.Items[0].Memories)
	}

	// Prompt matching syncedAuto must also exclude it and log the exclusion even when nothing is injected.
	r = f.hook("UserPromptSubmit", map[string]any{
		"prompt": "widgets database wal journal mode",
		"quipu": map[string]any{
			"repo":            "github.com/acme/widgets",
			"root":            f.repoDir,
			"rule_memory_ids": []string{syncedPinned.ID, syncedAuto.ID},
		},
	}).Want(http.StatusOK)
	cr = hooks.ClientResponse{}
	r.JSON(&cr)
	if cr.Injected != 0 || string(cr.Output) != "null" {
		t.Fatalf("expected nothing injected for synced prompt match, got %+v", cr)
	}

	c.Do("GET", "/v1/injections?limit=1", nil).Want(http.StatusOK).JSON(&list)
	if len(list.Items) != 1 || list.Items[0].Event != "prompt" || len(list.Items[0].MemoryIDs) != 0 {
		t.Fatalf("expected prompt exclusion log row with 0 injected memory_ids, got %+v", list.Items)
	}
	det.ExcludedByRules, det.Dropped = 0, nil
	f.Must(json.Unmarshal(list.Items[0].Details, &det))
	if det.ExcludedByRules != 1 || len(det.Dropped) != 1 || det.Dropped[0].ID != syncedAuto.ID || det.Dropped[0].Reason != "in_rules_file" {
		t.Fatalf("prompt exclusion log mismatch: %s", list.Items[0].Details)
	}
}

func TestHookAllMemoriesInRulesStillLogsExclusion(t *testing.T) {
	f := setup(t)
	only := f.memory(f.Alice, "Single pinned rule.", domain.ModePinned, domain.Scope{})
	// Write a CLAUDE.md in repoDir so loopback http-hook path is tested too.
	block, err := rulesync.RenderBlock(f.Project.ID, []*domain.Memory{only})
	f.Must(err)
	f.Must(os.WriteFile(filepath.Join(f.repoDir, "CLAUDE.md"), []byte(block+"\n"), 0o644))

	// Local http hook (no "quipu" field): server reads CLAUDE.md on loopback.
	r := f.hook("SessionStart", map[string]any{"source": "startup"}).Want(http.StatusOK)
	if strings.TrimSpace(string(r.Body)) != "{}" {
		t.Fatalf("expected empty injection output when all memories are in CLAUDE.md, got %s", r.Body)
	}

	c := f.Login("alice", apitest.Password)
	var list struct {
		Items []struct {
			MemoryIDs []string        `json:"memory_ids"`
			Details   json.RawMessage `json:"details"`
		} `json:"items"`
	}
	c.Do("GET", "/v1/injections", nil).Want(http.StatusOK).JSON(&list)
	if len(list.Items) != 1 || len(list.Items[0].MemoryIDs) != 0 {
		t.Fatalf("expected 1 log entry with 0 injected IDs, got %+v", list.Items)
	}
	var det struct {
		ExcludedByRules int `json:"excluded_by_rules"`
		Dropped         []struct {
			ID     string `json:"id"`
			Reason string `json:"reason"`
		} `json:"dropped"`
	}
	f.Must(json.Unmarshal(list.Items[0].Details, &det))
	if det.ExcludedByRules != 1 || len(det.Dropped) != 1 || det.Dropped[0].ID != only.ID || det.Dropped[0].Reason != "in_rules_file" {
		t.Fatalf("unexpected details: %s", list.Items[0].Details)
	}
}
