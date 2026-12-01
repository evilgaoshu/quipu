package hook

import (
	"os"
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/harness"
)

func TestProfilesInClientConfig(t *testing.T) {
	home := t.TempDir()
	none := func(string) string { return "" }
	cc := &ClientConfig{ServerURL: "http://127.0.0.1:7737", APIKey: "qp_local", Keys: map[string]string{"codex": "qp_localcodex"}}
	if _, err := SaveClientConfig(home, cc); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(ClientConfigPath(home)); err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("client.toml mode: %v %v", st, err)
	}
	// Without a profile the top level applies (files from before profiles).
	if s, _ := LoadSettingsFor(home, none, harness.Codex); s.URL != "http://127.0.0.1:7737" || s.Key != "qp_localcodex" || s.Profile != "" {
		t.Errorf("top level: %+v", s)
	}

	cc, _ = LoadClientConfig(home)
	cc.Profiles = map[string]*Profile{"team": {ServerURL: "https://quipu.example.com", APIKey: "qp_team"}}
	cc.Profile = "team"
	// install stores a harness key in the active profile.
	if err := cc.SetHarnessKey(none, "https://quipu.example.com", "codex", "qp_teamcodex"); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveClientConfig(home, cc); err != nil {
		t.Fatal(err)
	}
	s, _ := LoadSettingsFor(home, none, harness.Codex)
	if s.Profile != "team" || s.URL != "https://quipu.example.com" || s.Key != "qp_teamcodex" {
		t.Errorf("codex in profile: %+v", s)
	}
	if s, _ := LoadSettingsFor(home, none, harness.ClaudeCode); s.Key != "qp_team" {
		t.Errorf("claude-code in profile: %+v", s)
	}
	// Environment variables still win; a missing profile is an error.
	if s, _ := LoadSettingsFor(home, func(k string) string {
		if k == "QUIPU_API_KEY" {
			return "qp_env"
		}
		return ""
	}, harness.Codex); s.Key != "qp_env" {
		t.Errorf("QUIPU_API_KEY: %+v", s)
	}
	if _, err := LoadSettingsFor(home, func(k string) string {
		if k == ProfileEnv {
			return "missing"
		}
		return ""
	}, harness.Codex); err == nil || !strings.Contains(err.Error(), "missing") {
		t.Errorf("missing profile: %v", err)
	}
	if err := ValidProfileName("a b"); err == nil {
		t.Error("profile name with a space accepted")
	}
}
