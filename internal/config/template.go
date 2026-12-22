package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Template is the commented config.toml written by `quipu init`.
const Template = `# Quipu configuration.
# Every key can be overridden by an environment variable (shown in brackets).
# Keep this file private (mode 0600): it may contain API keys.

[server]
listen = "127.0.0.1:7737"      # [QUIPU_LISTEN]
# public_url = ""              # [QUIPU_PUBLIC_URL]
# Reverse proxies allowed to set the client address (rate limits, audit log).
# trusted_proxies = ["127.0.0.1/32", "::1/128"]   # comma-separated in [QUIPU_TRUSTED_PROXIES]
# client_ip_header = "X-Forwarded-For"  # or Forwarded, X-Real-IP [QUIPU_CLIENT_IP_HEADER]
# read_timeout = "30s"         # request body read limit, 0 = off [QUIPU_READ_TIMEOUT]
# import_read_timeout = "10m"  # for POST /v1/import [QUIPU_IMPORT_READ_TIMEOUT]

[database]
path = "quipu.db"              # relative to the data directory [QUIPU_DB_PATH]

[log]
level = "info"                 # debug | info | warn | error [QUIPU_LOG_LEVEL]
format = "text"                # text | json [QUIPU_LOG_FORMAT]

# LLM used for session extraction. Leave provider empty to disable extraction.
[llm]
provider = ""                  # openai | gemini [QUIPU_LLM_PROVIDER]
# base_url = ""                # [QUIPU_LLM_BASE_URL]
# api_key = ""                 # prefer the env var [QUIPU_LLM_API_KEY]
# model = ""                   # [QUIPU_LLM_MODEL]
# max_tokens = 4096            # [QUIPU_LLM_MAX_TOKENS]

# Embeddings for semantic search. Leave provider empty for keyword-only (FTS5) search.
[embedding]
provider = ""                  # openai | gemini [QUIPU_EMBEDDING_PROVIDER]
# base_url = ""                # [QUIPU_EMBEDDING_BASE_URL]
# api_key = ""                 # prefer the env var [QUIPU_EMBEDDING_API_KEY]
# model = ""                   # [QUIPU_EMBEDDING_MODEL]
# dim = 768                    # [QUIPU_EMBEDDING_DIM]

[index]
backend = "sqlite"             # sqlite | qdrant [QUIPU_INDEX_BACKEND]
# qdrant_url = "http://127.0.0.1:6333"  # qdrant backend only [QUIPU_QDRANT_URL]
# qdrant_api_key = ""          # prefer the env var [QUIPU_QDRANT_API_KEY]
# qdrant_collection_prefix = "quipu"    # [QUIPU_QDRANT_COLLECTION_PREFIX]
# qdrant_hnsw_ef = 0           # 0 = auto (Qdrant default when broad, raised on filtered HNSW) [QUIPU_QDRANT_HNSW_EF]
# qdrant_exact_threshold = 10000  # exact scan on narrowed filters up to N vectors, 0 = off [QUIPU_QDRANT_EXACT_THRESHOLD]

# Web UI login sessions.
[auth]
# session_idle = "168h"        # sliding idle timeout [QUIPU_SESSION_IDLE]
# session_max_age = "720h"     # absolute lifetime [QUIPU_SESSION_MAX_AGE]
# cookie_secure = false        # force Secure cookies (automatic over HTTPS) [QUIPU_COOKIE_SECURE]
# reauth_window = "10m"        # how long a sign-in or re-authentication unlocks sensitive actions [QUIPU_REAUTH_WINDOW]

# Session capture from harness hooks and automatic extraction.
[capture]
# retain = "days"              # days: keep redacted session fragments retain_days; none: delete them once extracted [QUIPU_CAPTURE_RETAIN]
# retain_days = 7              # [QUIPU_CAPTURE_RETAIN_DAYS]
# tools = "truncated"          # truncated | essential | none (Experimental, may change in 1.x) [QUIPU_CAPTURE_TOOLS]
# summaries = false            # keep session summaries, one more LLM call per chunk (Experimental, may change in 1.x) [QUIPU_CAPTURE_SUMMARIES]
# extractor = "server"         # server | auto | client (Experimental, may change in 1.x) [QUIPU_CAPTURE_EXTRACTOR]
# client_lease = "5m"          # lease duration for client extraction claims (Experimental, may change in 1.x) [QUIPU_CAPTURE_CLIENT_LEASE]
# extract_tokens = 8000        # extract at a turn end once this many tokens are pending [QUIPU_CAPTURE_EXTRACT_TOKENS]
# idle_timeout = "30m"         # close and extract sessions that stop reporting [QUIPU_CAPTURE_IDLE_TIMEOUT]

# Automatic injection at session start and per prompt (budgets are per project).
[inject]
# max_chars = 6000             # hard cap per injection [QUIPU_INJECT_MAX_CHARS]
# min_score = 0.66             # minimum similarity for prompt injection [QUIPU_INJECT_MIN_SCORE]

# Scheduled SQLite snapshots while quipu serve is running (secret.key is never included).
[backup]
# schedule = ""                # "" / "off" | "daily" (03:00 UTC) | "hourly" | "HH:MM" | duration >= 1m [QUIPU_BACKUP_SCHEDULE]
# dir = "backups"              # relative to the data directory [QUIPU_BACKUP_DIR]
# keep = 7                     # scheduled snapshots to keep; 0 = keep all [QUIPU_BACKUP_KEEP]
# compress = true              # gzip-compress scheduled snapshots [QUIPU_BACKUP_COMPRESS]

# Public demo mode (read-only account/instance protection + Web UI banner).
[demo]
# enabled = false              # [QUIPU_DEMO_ENABLED]
# banner_en = "This is a live demo — data resets every hour."  # [QUIPU_DEMO_BANNER_EN]
# banner_zh = "这是演示站，数据每小时清空"                       # [QUIPU_DEMO_BANNER_ZH]
# username = ""                # optional public demo username shown in the Web UI [QUIPU_DEMO_USERNAME]
# password = ""                # optional public demo password shown in the Web UI [QUIPU_DEMO_PASSWORD]
`

// EnsureHome creates the data directory with mode 0700 if it does not exist.
func EnsureHome(home string) error {
	if err := os.MkdirAll(home, 0o700); err != nil {
		return fmt.Errorf("config: create %s: %w", home, err)
	}
	return nil
}

// WriteTemplate writes Template to path with mode 0600 unless the file exists.
// It reports whether a file was written.
func WriteTemplate(path string) (bool, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return false, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := f.WriteString(Template); err != nil {
		f.Close()
		return false, err
	}
	return true, f.Close()
}

// SetCaptureExtractor updates or adds `extractor = "<mode>"` under [capture]
// in config.toml while preserving existing comments and file mode (0600).
// mode must be one of ExtractorServer, ExtractorAuto, or ExtractorClient.
func SetCaptureExtractor(path, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	switch mode {
	case ExtractorServer, ExtractorAuto, ExtractorClient:
	default:
		return fmt.Errorf("capture.extractor %q: want server|auto|client", mode)
	}
	if _, err := WriteTemplate(path); err != nil {
		return err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	perm := os.FileMode(0o600)
	if st, err := os.Stat(path); err == nil {
		perm = st.Mode().Perm()
	}

	lineText := fmt.Sprintf("extractor = %q           # server | auto | client (Experimental, may change in 1.x) [QUIPU_CAPTURE_EXTRACTOR]", mode)
	lines := strings.Split(string(raw), "\n")
	inCapture := false
	captureIdx := -1
	replaced := false

	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "[") && !strings.HasPrefix(trimmed, "[[") && strings.HasSuffix(trimmed, "]") {
			if trimmed == "[capture]" {
				inCapture = true
				captureIdx = i
			} else {
				inCapture = false
			}
			continue
		}
		if !inCapture {
			continue
		}
		// Match active `extractor = ...` or template's commented `# extractor = ...`.
		candidate := trimmed
		if strings.HasPrefix(candidate, "#") {
			candidate = strings.TrimSpace(strings.TrimPrefix(candidate, "#"))
		}
		if key, _, ok := strings.Cut(candidate, "="); ok && strings.TrimSpace(key) == "extractor" {
			lines[i] = lineText
			replaced = true
			break
		}
	}

	if !replaced {
		if captureIdx >= 0 {
			out := make([]string, 0, len(lines)+1)
			out = append(out, lines[:captureIdx+1]...)
			out = append(out, lineText)
			out = append(out, lines[captureIdx+1:]...)
			lines = out
		} else {
			if len(lines) > 0 && lines[len(lines)-1] != "" {
				lines = append(lines, "")
			}
			lines = append(lines, "[capture]", lineText, "")
		}
	}

	content := strings.Join(lines, "\n")
	if !strings.HasSuffix(content, "\n") {
		content += "\n"
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".config.toml.quipu-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
