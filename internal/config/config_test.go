package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
)

func envMap(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestDefaultsWithoutFile(t *testing.T) {
	home := t.TempDir()
	cfg, err := Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Listen != DefaultListen {
		t.Errorf("listen = %q", cfg.Server.Listen)
	}
	if cfg.DBPath() != filepath.Join(home, "quipu.db") {
		t.Errorf("db path = %q", cfg.DBPath())
	}
	if cfg.File != "" {
		t.Errorf("file = %q, want empty", cfg.File)
	}
	if cfg.LLM.Enabled() || cfg.Embedding.Enabled() {
		t.Error("providers should be disabled by default")
	}
	if cfg.ServerURL() != "http://127.0.0.1:7737" {
		t.Errorf("server url = %q", cfg.ServerURL())
	}
}

func TestQuipuHomeEnv(t *testing.T) {
	home := t.TempDir()
	cfg, err := Load(Options{Getenv: envMap(map[string]string{"QUIPU_HOME": home})})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Home != home {
		t.Errorf("home = %q, want %q", cfg.Home, home)
	}
}

func TestFileThenEnvPrecedence(t *testing.T) {
	home := t.TempDir()
	file := `
[server]
listen = "127.0.0.1:9000"
[llm]
provider = "OpenAI"
model = "from-file"
[embedding]
provider = "gemini"
[database]
busy_timeout = "1s"
[bogus]
x = 1
`
	if err := os.WriteFile(filepath.Join(home, FileName), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(Options{Home: home, Getenv: envMap(map[string]string{
		"QUIPU_LLM_MODEL":         "from-env",
		"QUIPU_LLM_API_KEY":       "k",
		"QUIPU_EMBEDDING_DIM":     "1536",
		"QUIPU_CLIENT_TIMEOUT":    "750ms",
		"QUIPU_DB_PATH":           "/abs/q.db",
		"QUIPU_UNRELATED_SETTING": "ignored",
	})})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Server.Listen != "127.0.0.1:9000" {
		t.Errorf("listen = %q", cfg.Server.Listen)
	}
	if cfg.LLM.Provider != ProviderOpenAI {
		t.Errorf("provider = %q (should be normalised)", cfg.LLM.Provider)
	}
	if cfg.LLM.Model != "from-env" || cfg.LLM.APIKey != "k" {
		t.Errorf("env should override file: %+v", cfg.LLM)
	}
	if cfg.Embedding.Dim != 1536 {
		t.Errorf("dim = %d", cfg.Embedding.Dim)
	}
	if cfg.Client.Timeout.D() != 750*time.Millisecond {
		t.Errorf("client timeout = %v", cfg.Client.Timeout.D())
	}
	if cfg.Database.BusyTimeout.D() != time.Second {
		t.Errorf("busy timeout = %v", cfg.Database.BusyTimeout.D())
	}
	if cfg.DBPath() != "/abs/q.db" {
		t.Errorf("db path = %q", cfg.DBPath())
	}
	if len(cfg.Warnings) == 0 || !strings.Contains(cfg.Warnings[0], "bogus") {
		t.Errorf("expected unknown-key warning, got %v", cfg.Warnings)
	}
}

func TestServerHardeningSettings(t *testing.T) {
	cfg, err := Load(Options{Home: t.TempDir(), Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	s := cfg.Server
	if len(s.TrustedProxies) != 0 || s.ClientIPHeader != "X-Forwarded-For" ||
		s.ReadTimeout.D() != 30*time.Second || s.ImportReadTimeout.D() != 10*time.Minute {
		t.Errorf("defaults: %+v", s)
	}
	home := t.TempDir()
	if err := os.WriteFile(filepath.Join(home, FileName), []byte("[server]\ntrusted_proxies = [\"10.0.0.0/8\"]\nclient_ip_header = \"forwarded\"\nread_timeout = \"0s\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Server.TrustedProxies) != 1 || cfg.Server.ReadTimeout != 0 {
		t.Errorf("from file: %+v", cfg.Server)
	}
	cfg, err = Load(Options{Home: home, Getenv: envMap(map[string]string{"QUIPU_TRUSTED_PROXIES": " 127.0.0.1, ::1/128 ,"})})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(cfg.Server.TrustedProxies, "|"); got != "127.0.0.1|::1/128" {
		t.Errorf("env list = %q", got)
	}
}

func TestGeminiDefaultDim(t *testing.T) {
	cfg, err := Load(Options{Home: t.TempDir(), Getenv: envMap(map[string]string{"QUIPU_EMBEDDING_PROVIDER": "gemini"})})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Embedding.Dim != 768 {
		t.Errorf("dim = %d, want 768", cfg.Embedding.Dim)
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]map[string]string{
		"bad provider":       {"QUIPU_LLM_PROVIDER": "anthropic"},
		"bad level":          {"QUIPU_LOG_LEVEL": "loud"},
		"bad int":            {"QUIPU_EMBEDDING_DIM": "abc"},
		"bad duration":       {"QUIPU_CLIENT_TIMEOUT": "soon"},
		"bad backend":        {"QUIPU_INDEX_BACKEND": "faiss"},
		"negative dim":       {"QUIPU_EMBEDDING_DIM": "-1"},
		"bad logformat":      {"QUIPU_LOG_FORMAT": "xml"},
		"bad proxy":          {"QUIPU_TRUSTED_PROXIES": "10.0.0.0/8, proxy.example.com"},
		"bad ip header":      {"QUIPU_CLIENT_IP_HEADER": "X-Client-IP"},
		"neg timeout":        {"QUIPU_READ_TIMEOUT": "-1s"},
		"zero reauth":        {"QUIPU_REAUTH_WINDOW": "0s"},
		"subsecond reauth":   {"QUIPU_REAUTH_WINDOW": "500ms"},
		"short session idle": {"QUIPU_SESSION_IDLE": "30s"},
		"max_age < idle":     {"QUIPU_SESSION_IDLE": "2h", "QUIPU_SESSION_MAX_AGE": "1h"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(Options{Home: t.TempDir(), Getenv: envMap(env)}); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestAuthSessionSettings(t *testing.T) {
	cfg, err := Load(Options{Home: t.TempDir(), Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.SessionIdle.D() != 7*24*time.Hour || cfg.Auth.SessionMaxAge.D() != 30*24*time.Hour || cfg.Auth.ReauthWindow.D() != 10*time.Minute {
		t.Fatalf("defaults = %+v", cfg.Auth)
	}
	// Short session_max_age remains valid even when reauth_window keeps default 10m.
	cfg, err = Load(Options{Home: t.TempDir(), Getenv: envMap(map[string]string{
		"QUIPU_SESSION_IDLE":    "1m",
		"QUIPU_SESSION_MAX_AGE": "1m",
	})})
	if err != nil {
		t.Fatalf("short session_max_age with default reauth_window: %v", err)
	}
	// Short reauth_window (>= 1s) works for tests and strict deployments.
	cfg, err = Load(Options{Home: t.TempDir(), Getenv: envMap(map[string]string{
		"QUIPU_REAUTH_WINDOW": "2s",
	})})
	if err != nil {
		t.Fatalf("2s reauth_window: %v", err)
	}
	if cfg.Auth.ReauthWindow.D() != 2*time.Second {
		t.Errorf("reauth_window = %v", cfg.Auth.ReauthWindow.D())
	}
}

func TestExplicitFileMustExist(t *testing.T) {
	_, err := Load(Options{Home: t.TempDir(), File: "/nonexistent/quipu.toml", Getenv: envMap(nil)})
	if err == nil {
		t.Fatal("expected error for missing explicit file")
	}
}

func TestTemplateParsesAndIsPrivate(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, FileName)
	wrote, err := WriteTemplate(path)
	if err != nil || !wrote {
		t.Fatalf("wrote=%v err=%v", wrote, err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", st.Mode().Perm())
	}
	wrote, err = WriteTemplate(path)
	if err != nil || wrote {
		t.Fatalf("second write should be a no-op: wrote=%v err=%v", wrote, err)
	}
	var c Config
	md, err := toml.Decode(Template, &c)
	if err != nil {
		t.Fatal(err)
	}
	if u := md.Undecoded(); len(u) != 0 {
		t.Errorf("template has keys unknown to Config: %v", u)
	}
	cfg, err := Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Warnings) != 0 {
		t.Errorf("warnings: %v", cfg.Warnings)
	}
}
