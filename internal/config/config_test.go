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
	if cfg.Index.QdrantHNSWEf != 0 || cfg.Index.QdrantExactThreshold != DefaultQdrantExactThreshold {
		t.Errorf("qdrant search defaults = ef:%d exact:%d", cfg.Index.QdrantHNSWEf, cfg.Index.QdrantExactThreshold)
	}
	if cfg.Search.FTSMode != "or" {
		t.Errorf("search.fts_mode = %q, want or", cfg.Search.FTSMode)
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
		"neg qdrant hnsw_ef": {"QUIPU_QDRANT_HNSW_EF": "-1"},
		"bad qdrant hnsw_ef": {"QUIPU_QDRANT_HNSW_EF": "high"},
		"neg qdrant exact":   {"QUIPU_QDRANT_EXACT_THRESHOLD": "-10"},
		"bad qdrant exact":   {"QUIPU_QDRANT_EXACT_THRESHOLD": "yes"},
		"bad fts mode":       {"QUIPU_SEARCH_FTS_MODE": "fuzzy"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(Options{Home: t.TempDir(), Getenv: envMap(env)}); err == nil {
				t.Fatal("expected error")
			}
		})
	}
	// Valid search.fts_mode override normalizes case.
	cfg, err := Load(Options{Home: t.TempDir(), Getenv: envMap(map[string]string{"QUIPU_SEARCH_FTS_MODE": " AND "})})
	if err != nil || cfg.Search.FTSMode != "and" {
		t.Errorf("fts_mode override: cfg=%v err=%v", cfg, err)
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
	_, err = Load(Options{Home: t.TempDir(), Getenv: envMap(map[string]string{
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

func TestQdrantSearchParamsSettings(t *testing.T) {
	home := t.TempDir()
	file := `
[index]
backend = "qdrant"
qdrant_url = "http://127.0.0.1:6333"
qdrant_hnsw_ef = 256
qdrant_exact_threshold = 0
`
	if err := os.WriteFile(filepath.Join(home, FileName), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Index.QdrantHNSWEf != 256 || cfg.Index.QdrantExactThreshold != 0 {
		t.Errorf("from file: ef=%d exact=%d", cfg.Index.QdrantHNSWEf, cfg.Index.QdrantExactThreshold)
	}
	cfg, err = Load(Options{Home: home, Getenv: envMap(map[string]string{
		"QUIPU_QDRANT_HNSW_EF":         "512",
		"QUIPU_QDRANT_EXACT_THRESHOLD": "5000",
	})})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Index.QdrantHNSWEf != 512 || cfg.Index.QdrantExactThreshold != 5000 {
		t.Errorf("from env: ef=%d exact=%d", cfg.Index.QdrantHNSWEf, cfg.Index.QdrantExactThreshold)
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

func TestBackupConfig(t *testing.T) {
	home := t.TempDir()
	cfg, err := Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Backup.Enabled() {
		t.Errorf("backup should be disabled by default, got schedule=%q", cfg.Backup.Schedule)
	}
	if cfg.BackupDir() != filepath.Join(home, "backups") {
		t.Errorf("backup dir = %q", cfg.BackupDir())
	}
	if cfg.Backup.Keep != 7 || !cfg.Backup.Compress {
		t.Errorf("backup defaults = %+v", cfg.Backup)
	}

	tomlData := `
[backup]
schedule = "DAILY"
dir = "snaps"
keep = 14
compress = false
`
	if err := os.WriteFile(filepath.Join(home, FileName), []byte(tomlData), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Backup.Enabled() || cfg.Backup.Schedule != "daily" || cfg.BackupDir() != filepath.Join(home, "snaps") || cfg.Backup.Keep != 14 || cfg.Backup.Compress {
		t.Errorf("backup from file = %+v, dir=%q", cfg.Backup, cfg.BackupDir())
	}

	// Env overrides TOML.
	cfg, err = Load(Options{Home: home, Getenv: envMap(map[string]string{
		"QUIPU_BACKUP_SCHEDULE": "04:30",
		"QUIPU_BACKUP_DIR":      "/var/backups/quipu",
		"QUIPU_BACKUP_KEEP":     "3",
		"QUIPU_BACKUP_COMPRESS": "true",
	})})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Backup.Enabled() || cfg.Backup.Schedule != "04:30" || cfg.BackupDir() != "/var/backups/quipu" || cfg.Backup.Keep != 3 || !cfg.Backup.Compress {
		t.Errorf("backup from env = %+v, dir=%q", cfg.Backup, cfg.BackupDir())
	}

	// Disabled schedules.
	for _, s := range []string{"off", "NONE", ""} {
		cfg, err = Load(Options{Home: t.TempDir(), Getenv: envMap(map[string]string{"QUIPU_BACKUP_SCHEDULE": s})})
		if err != nil {
			t.Fatalf("schedule %q: %v", s, err)
		}
		if cfg.Backup.Enabled() {
			t.Errorf("schedule %q should be disabled", s)
		}
	}

	// Invalid backup configs.
	for name, env := range map[string]map[string]string{
		"bad schedule":  {"QUIPU_BACKUP_SCHEDULE": "weekly"},
		"bad clock":     {"QUIPU_BACKUP_SCHEDULE": "25:00"},
		"short dur":     {"QUIPU_BACKUP_SCHEDULE": "30s"},
		"negative keep": {"QUIPU_BACKUP_KEEP": "-1"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := Load(Options{Home: t.TempDir(), Getenv: envMap(env)}); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestNextBackupTime(t *testing.T) {
	base := time.Date(2026, 12, 1, 2, 15, 0, 0, time.UTC)

	next, err := NextBackupTime("daily", base)
	if err != nil || !next.Equal(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)) {
		t.Errorf("daily before 03:00 = %v, %v", next, err)
	}
	next, err = NextBackupTime("daily", time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC))
	if err != nil || !next.Equal(time.Date(2026, 12, 2, 3, 0, 0, 0, time.UTC)) {
		t.Errorf("daily at 03:00 = %v, %v", next, err)
	}
	next, err = NextBackupTime("hourly", base)
	if err != nil || !next.Equal(time.Date(2026, 12, 1, 3, 0, 0, 0, time.UTC)) {
		t.Errorf("hourly = %v, %v", next, err)
	}
	next, err = NextBackupTime("01:45", base)
	if err != nil || !next.Equal(time.Date(2026, 12, 2, 1, 45, 0, 0, time.UTC)) {
		t.Errorf("clock past = %v, %v", next, err)
	}
	next, err = NextBackupTime("6h", base)
	if err != nil || !next.Equal(base.Add(6*time.Hour)) {
		t.Errorf("duration = %v, %v", next, err)
	}
}

func TestLocalURLAndServerURL(t *testing.T) {
	cases := []struct {
		name   string
		listen string
		want   string
	}{
		{"empty falls back to default", "", "http://127.0.0.1:7737"},
		{"empty host wildcard", ":8080", "http://127.0.0.1:8080"},
		{"ipv4 wildcard", "0.0.0.0:8080", "http://127.0.0.1:8080"},
		{"ipv6 wildcard bracketed", "[::]:8080", "http://[::1]:8080"},
		{"ipv6 expanded wildcard", "[0:0:0:0:0:0:0:0]:8080", "http://[::1]:8080"},
		{"ipv4-mapped wildcard", "[::ffff:0.0.0.0]:8080", "http://127.0.0.1:8080"},
		{"explicit ipv4 loopback", "127.0.0.1:9090", "http://127.0.0.1:9090"},
		{"explicit ipv6 loopback", "[::1]:9090", "http://[::1]:9090"},
		{"explicit ipv4 host", "10.0.0.2:8080", "http://10.0.0.2:8080"},
		{"explicit ipv6 host", "[2001:db8::1]:8080", "http://[2001:db8::1]:8080"},
		{"hostname", "localhost:8080", "http://localhost:8080"},
		{"bare ipv6 wildcard", "::", "http://[::1]"},
		{"bare bracketed ipv6 wildcard", "[::]", "http://[::1]"},
		{"bare ipv4 wildcard", "0.0.0.0", "http://127.0.0.1"},
		{"whitespace trimmed", " 0.0.0.0:7737 ", "http://127.0.0.1:7737"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Default(t.TempDir())
			cfg.Server.Listen = tc.listen
			cfg.Server.PublicURL = "https://memory.example.com"
			cfg.Client.ServerURL = "https://client.example.com"

			if got := cfg.LocalURL(); got != tc.want {
				t.Errorf("LocalURL(%q) = %q, want %q", tc.listen, got, tc.want)
			}
			// ServerURL still honors Client.ServerURL > Server.PublicURL > LocalURL.
			if got := cfg.ServerURL(); got != "https://client.example.com" {
				t.Errorf("ServerURL with client url = %q", got)
			}
			cfg.Client.ServerURL = ""
			if got := cfg.ServerURL(); got != "https://memory.example.com" {
				t.Errorf("ServerURL with public url = %q", got)
			}
			cfg.Server.PublicURL = ""
			if got := cfg.ServerURL(); got != tc.want {
				t.Errorf("ServerURL fallback(%q) = %q, want %q", tc.listen, got, tc.want)
			}
		})
	}
}

func TestDemoConfig(t *testing.T) {
	home := t.TempDir()
	cfg, err := Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Demo.Enabled {
		t.Fatal("demo should be disabled by default")
	}
	if cfg.Demo.BannerEN != DefaultDemoBannerEN || cfg.Demo.BannerZH != DefaultDemoBannerZH {
		t.Errorf("default banners = %+v", cfg.Demo)
	}
	if cfg.Demo.Username != "" || cfg.Demo.Password != "" {
		t.Errorf("default credentials should be empty, got %+v", cfg.Demo)
	}

	tomlData := `
[demo]
enabled = true
banner_en = "  Custom English banner  "
banner_zh = "  自定义中文横幅  "
username = " demo "
password = "quipu-demo"
`
	if err := os.WriteFile(filepath.Join(home, FileName), []byte(tomlData), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Demo.Enabled || cfg.Demo.BannerEN != "Custom English banner" || cfg.Demo.BannerZH != "自定义中文横幅" ||
		cfg.Demo.Username != "demo" || cfg.Demo.Password != "quipu-demo" {
		t.Errorf("from file = %+v", cfg.Demo)
	}

	// Env overrides TOML; whitespace-only banners fall back to defaults.
	cfg, err = Load(Options{Home: home, Getenv: envMap(map[string]string{
		"QUIPU_DEMO_ENABLED":   "false",
		"QUIPU_DEMO_BANNER_EN": "   ",
		"QUIPU_DEMO_BANNER_ZH": "   ",
		"QUIPU_DEMO_USERNAME":  "guest",
		"QUIPU_DEMO_PASSWORD":  "guest-pass",
	})})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Demo.Enabled || cfg.Demo.BannerEN != DefaultDemoBannerEN || cfg.Demo.BannerZH != DefaultDemoBannerZH ||
		cfg.Demo.Username != "guest" || cfg.Demo.Password != "guest-pass" {
		t.Errorf("from env = %+v", cfg.Demo)
	}
}

func TestCaptureExtractorConfig(t *testing.T) {
	home := t.TempDir()
	cfg, err := Load(Options{Home: home, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Capture.Extractor != ExtractorServer || cfg.Capture.ClientLease.D() != 5*time.Minute {
		t.Fatalf("defaults = %+v", cfg.Capture)
	}
	for _, mode := range []string{"server", "auto", "client", " AUTO "} {
		c, err := Load(Options{Home: home, Getenv: envMap(map[string]string{
			"QUIPU_CAPTURE_EXTRACTOR":    mode,
			"QUIPU_CAPTURE_CLIENT_LEASE": "2m",
		})})
		if err != nil {
			t.Fatalf("mode %q: %v", mode, err)
		}
		if c.Capture.Extractor != strings.ToLower(strings.TrimSpace(mode)) || c.Capture.ClientLease.D() != 2*time.Minute {
			t.Fatalf("mode %q: %+v", mode, c.Capture)
		}
	}
	if _, err := Load(Options{Home: home, Getenv: envMap(map[string]string{"QUIPU_CAPTURE_EXTRACTOR": "invalid"})}); err == nil {
		t.Fatal("expected error for invalid capture.extractor")
	}
}

func TestSetCaptureExtractor(t *testing.T) {
	// 1. From fresh template: uncomments extractor under [capture] and preserves mode 0600.
	home := t.TempDir()
	cfgPath := filepath.Join(home, FileName)
	if err := SetCaptureExtractor(cfgPath, ExtractorAuto); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, want 0600", st.Mode().Perm())
	}
	cfg, err := Load(Options{Home: home, File: cfgPath, Getenv: envMap(nil)})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Capture.Extractor != ExtractorAuto {
		t.Fatalf("loaded extractor = %q, want auto", cfg.Capture.Extractor)
	}

	// 2. Updating an already-active line replaces it in place without duplicating keys.
	if err := SetCaptureExtractor(cfgPath, ExtractorClient); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(cfgPath)
	if strings.Count(string(b), "extractor =") != 1 {
		t.Fatalf("expected single extractor line:\n%s", string(b))
	}
	cfg, err = Load(Options{Home: home, File: cfgPath, Getenv: envMap(nil)})
	if err != nil || cfg.Capture.Extractor != ExtractorClient {
		t.Fatalf("loaded = %q err=%v", cfg.Capture.Extractor, err)
	}

	// 3. Minimal file without [capture] appends section cleanly.
	minPath := filepath.Join(t.TempDir(), FileName)
	if err := os.WriteFile(minPath, []byte("[server]\nlisten = \"127.0.0.1:7737\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SetCaptureExtractor(minPath, ExtractorAuto); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(Options{Home: filepath.Dir(minPath), File: minPath, Getenv: envMap(nil)})
	if err != nil || cfg.Capture.Extractor != ExtractorAuto {
		t.Fatalf("minimal loaded = %q err=%v", cfg.Capture.Extractor, err)
	}

	// 4. Rejects invalid mode.
	if err := SetCaptureExtractor(cfgPath, "bogus"); err == nil {
		t.Fatal("expected error for bogus mode")
	}
}

func TestLoopbackAndProxyHelpers(t *testing.T) {
	listenCases := []struct {
		in   string
		want bool
	}{
		{"127.0.0.1:7737", true},
		{"127.0.0.2:8080", true},
		{"[::1]:7737", true},
		{"localhost:7737", true},
		{"LOCALHOST:7737", true},
		{"[::ffff:127.0.0.1]:7737", true},
		{"0.0.0.0:7737", false},
		{"[::]:7737", false},
		{":7737", false},
		{"192.168.1.10:7737", false},
		{"quipu.example.com:7737", false},
		{"127.0.0.1", false},
		{"", false},
	}
	for _, tc := range listenCases {
		if got := IsLoopbackListen(tc.in); got != tc.want {
			t.Errorf("IsLoopbackListen(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	hostCases := []struct {
		in   string
		want bool
	}{
		{"127.0.0.1:7737", true},
		{"127.0.0.1", true},
		{"localhost:7737", true},
		{"localhost", true},
		{"[::1]:7737", true},
		{"[::1]", true},
		{"::1", true},
		{"quipu.example.com", false},
		{"quipu.example.com:443", false},
		{"quipu", false},
		{"127.0.0.1.evil.com:7737", false},
		{"0.0.0.0:7737", false},
		{"localhost:abc", false},
		{"", false},
	}
	for _, tc := range hostCases {
		if got := IsLoopbackHostHeader(tc.in); got != tc.want {
			t.Errorf("IsLoopbackHostHeader(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	publicCases := []struct {
		in   string
		want bool
	}{
		{"", false},
		{"http://127.0.0.1:7737", false},
		{"http://localhost:7737", false},
		{"http://[::1]:7737", false},
		{"https://quipu.example.com", true},
		{"http://192.168.1.5:7737", true},
		{"://bad", true},
	}
	for _, tc := range publicCases {
		if got := IsRemotePublicURL(tc.in); got != tc.want {
			t.Errorf("IsRemotePublicURL(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}

	s := ServerConfig{TrustedProxies: []string{"127.0.0.1", "10.0.0.0/8"}}
	if !s.TrustedProxyContains("127.0.0.1") || !s.TrustedProxyContains("10.1.2.3") || s.TrustedProxyContains("192.168.1.1") {
		t.Errorf("TrustedProxyContains unexpected for %+v", s.TrustedProxies)
	}
	if !s.TrustedProxyMatchesLoopback() {
		t.Error("expected TrustedProxyMatchesLoopback true")
	}
	if (ServerConfig{TrustedProxies: []string{"10.0.0.0/8"}}).TrustedProxyMatchesLoopback() {
		t.Error("expected TrustedProxyMatchesLoopback false for 10.0.0.0/8")
	}
}

func TestCaptureToolsConfig(t *testing.T) {
	cfg := Default("")
	if cfg.Capture.Tools != CaptureToolsTruncated {
		t.Fatalf("default capture.tools = %q, want %q", cfg.Capture.Tools, CaptureToolsTruncated)
	}
	for _, mode := range []string{CaptureToolsTruncated, CaptureToolsEssential, CaptureToolsNone} {
		c := Default("")
		c.Capture.Tools = mode
		if err := c.Validate(); err != nil {
			t.Errorf("valid capture.tools %q rejected: %v", mode, err)
		}
	}
	bad := Default("")
	bad.Capture.Tools = "full"
	if err := bad.Validate(); err == nil {
		t.Fatalf("invalid capture.tools accepted")
	}
	t.Setenv("QUIPU_CAPTURE_TOOLS", CaptureToolsEssential)
	loaded, err := Load(Options{Home: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Capture.Tools != CaptureToolsEssential {
		t.Fatalf("env QUIPU_CAPTURE_TOOLS = %q, want %q", loaded.Capture.Tools, CaptureToolsEssential)
	}
}

func TestCaptureSummariesConfig(t *testing.T) {
	if Default("").Capture.Summaries {
		t.Fatal("capture.summaries must be off by default")
	}
	load := func(file string, env map[string]string) (*Config, error) {
		home := t.TempDir()
		if file != "" {
			if err := os.WriteFile(filepath.Join(home, FileName), []byte(file), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return Load(Options{Home: home, Getenv: envMap(env)})
	}
	for name, tc := range map[string]struct {
		file string
		env  map[string]string
		want bool
	}{
		"unset":          {},
		"file":           {file: "[capture]\nsummaries = true\n", want: true},
		"env":            {env: map[string]string{"QUIPU_CAPTURE_SUMMARIES": "true"}, want: true},
		"env over file":  {file: "[capture]\nsummaries = true\n", env: map[string]string{"QUIPU_CAPTURE_SUMMARIES": "false"}},
		"other keys set": {file: "[capture]\nretain_days = 3\n"},
	} {
		cfg, err := load(tc.file, tc.env)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if cfg.Capture.Summaries != tc.want {
			t.Errorf("%s: capture.summaries = %v, want %v", name, cfg.Capture.Summaries, tc.want)
		}
	}
	if _, err := load("", map[string]string{"QUIPU_CAPTURE_SUMMARIES": "maybe"}); err == nil {
		t.Error("invalid QUIPU_CAPTURE_SUMMARIES accepted")
	}
}
