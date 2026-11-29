package provider

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// TestEnv is the model gateway used by live tests and evals.
type TestEnv struct {
	BaseURL    string
	APIKey     string
	LLMModel   string
	EmbedModel string
}

// LoadTestEnv reads QUIPU_TEST_* from the environment, falling back to
// ~/.config/quipu/dev.env (KEY=VALUE lines). ok is false when no base URL
// or key is available. Values are never logged.
func LoadTestEnv() (TestEnv, bool) {
	vals := map[string]string{}
	if home, err := os.UserHomeDir(); err == nil {
		if f, err := os.Open(filepath.Join(home, ".config", "quipu", "dev.env")); err == nil {
			sc := bufio.NewScanner(f)
			for sc.Scan() {
				line := strings.TrimSpace(sc.Text())
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
				line = strings.TrimPrefix(line, "export ")
				k, v, ok := strings.Cut(line, "=")
				if !ok {
					continue
				}
				vals[strings.TrimSpace(k)] = strings.Trim(strings.TrimSpace(v), `"'`)
			}
			f.Close()
		}
	}
	get := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		if v := vals[k]; v != "" {
			return v
		}
		return def
	}
	e := TestEnv{
		BaseURL:    get("QUIPU_TEST_BASE_URL", ""),
		APIKey:     get("QUIPU_TEST_API_KEY", ""),
		LLMModel:   get("QUIPU_TEST_LLM_MODEL", "gemini-4-hydrogen"),
		EmbedModel: get("QUIPU_TEST_EMBED_MODEL", "gemini-embedding-2"),
	}
	return e, e.BaseURL != "" && e.APIKey != ""
}
