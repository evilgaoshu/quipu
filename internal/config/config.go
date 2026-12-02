// Package config loads Quipu's configuration.
//
// Resolution order (later wins):
//
//  1. built-in defaults (see Default)
//  2. $QUIPU_HOME/config.toml (QUIPU_HOME defaults to ~/.quipu), or an explicit path
//  3. QUIPU_* environment variables (see the `env` struct tags)
//
// To add a setting: add a field with `toml` and `env` tags to the relevant
// section struct (or add a new section struct to Config), give it a default in
// Default, and validate it in Validate if needed. Environment overrides are
// applied by reflection, so nothing else has to change.
package config

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// DefaultListen is the default listen address. Quipu only listens on loopback
// unless told otherwise.
const DefaultListen = "127.0.0.1:7737"

// FileName is the config file name inside the data directory.
const FileName = "config.toml"

// Provider names.
const (
	ProviderOpenAI = "openai"
	ProviderGemini = "gemini"
)

// Config is the full configuration.
type Config struct {
	// Home is the data directory ($QUIPU_HOME or ~/.quipu). Not read from the file.
	Home string `toml:"-"`
	// File is the config file that was loaded ("" if none existed). Not read from the file.
	File string `toml:"-"`
	// Warnings collects non-fatal problems found while loading (unknown keys, ...).
	Warnings []string `toml:"-"`

	Server    ServerConfig    `toml:"server"`
	Database  DatabaseConfig  `toml:"database"`
	Log       LogConfig       `toml:"log"`
	LLM       ProviderConfig  `toml:"llm"`
	Embedding EmbeddingConfig `toml:"embedding"`
	Index     IndexConfig     `toml:"index"`
	Search    SearchConfig    `toml:"search"`
	Client    ClientConfig    `toml:"client"`
	Auth      AuthConfig      `toml:"auth"`
	Capture   CaptureConfig   `toml:"capture"`
	Inject    InjectConfig    `toml:"inject"`
	OAuth     OAuthConfig     `toml:"oauth"`
	Backup    BackupConfig    `toml:"backup"`
	Demo      DemoConfig      `toml:"demo"`
}

// ServerConfig configures `quipu serve`.
type ServerConfig struct {
	Listen string `toml:"listen" env:"QUIPU_LISTEN"`
	// PublicURL is the externally visible base URL (used in generated
	// configs, and as the OAuth issuer and MCP resource identifier).
	// Optional, but set it on servers reached through a proxy or a public
	// name.
	PublicURL       string   `toml:"public_url" env:"QUIPU_PUBLIC_URL"`
	ShutdownTimeout Duration `toml:"shutdown_timeout" env:"QUIPU_SHUTDOWN_TIMEOUT"`
	// TrustedProxies lists the reverse proxies (CIDR prefixes or addresses)
	// whose ClientIPHeader is believed. Empty (the default): the client is
	// always the TCP peer and forwarding headers are ignored. The
	// environment variable takes a comma-separated list.
	TrustedProxies []string `toml:"trusted_proxies" env:"QUIPU_TRUSTED_PROXIES"`
	// ClientIPHeader is the header trusted proxies put the client address
	// in: X-Forwarded-For (default), Forwarded or X-Real-IP.
	ClientIPHeader string `toml:"client_ip_header" env:"QUIPU_CLIENT_IP_HEADER"`
	// ReadTimeout bounds reading a request body (counted from the end of
	// the headers). Responses, including MCP streams and exports, are not
	// limited. 0 disables it.
	ReadTimeout Duration `toml:"read_timeout" env:"QUIPU_READ_TIMEOUT"`
	// ImportReadTimeout replaces ReadTimeout for POST /v1/import, whose
	// body may be large. 0 disables it.
	ImportReadTimeout Duration `toml:"import_read_timeout" env:"QUIPU_IMPORT_READ_TIMEOUT"`
}

// DatabaseConfig configures the SQLite store.
type DatabaseConfig struct {
	// Path to the SQLite file. Relative paths are resolved against Home.
	Path string `toml:"path" env:"QUIPU_DB_PATH"`
	// BusyTimeout is SQLite's busy_timeout.
	BusyTimeout Duration `toml:"busy_timeout" env:"QUIPU_DB_BUSY_TIMEOUT"`
}

// LogConfig configures slog.
type LogConfig struct {
	Level  string `toml:"level" env:"QUIPU_LOG_LEVEL"`   // debug | info | warn | error
	Format string `toml:"format" env:"QUIPU_LOG_FORMAT"` // text | json
}

// ProviderConfig configures an LLM provider. An empty Provider disables the
// feature (no automatic extraction).
type ProviderConfig struct {
	Provider  string   `toml:"provider" env:"QUIPU_LLM_PROVIDER"` // openai | gemini | ""
	BaseURL   string   `toml:"base_url" env:"QUIPU_LLM_BASE_URL"`
	APIKey    string   `toml:"api_key" env:"QUIPU_LLM_API_KEY"`
	Model     string   `toml:"model" env:"QUIPU_LLM_MODEL"`
	MaxTokens int      `toml:"max_tokens" env:"QUIPU_LLM_MAX_TOKENS"`
	Timeout   Duration `toml:"timeout" env:"QUIPU_LLM_TIMEOUT"`
}

// EmbeddingConfig configures the embedding provider. An empty Provider means
// keyword-only (FTS5) retrieval; that must never be an error.
type EmbeddingConfig struct {
	Provider string   `toml:"provider" env:"QUIPU_EMBEDDING_PROVIDER"` // openai | gemini | ""
	BaseURL  string   `toml:"base_url" env:"QUIPU_EMBEDDING_BASE_URL"`
	APIKey   string   `toml:"api_key" env:"QUIPU_EMBEDDING_API_KEY"`
	Model    string   `toml:"model" env:"QUIPU_EMBEDDING_MODEL"`
	Dim      int      `toml:"dim" env:"QUIPU_EMBEDDING_DIM"`
	Timeout  Duration `toml:"timeout" env:"QUIPU_EMBEDDING_TIMEOUT"`
}

// DefaultQdrantExactThreshold is the default maximum number of vectors in a
// narrowed filter subset for which Qdrant searches use exact scan instead of
// approximate HNSW.
const DefaultQdrantExactThreshold = 10000

// IndexConfig selects the vector index backend.
type IndexConfig struct {
	Backend   string `toml:"backend" env:"QUIPU_INDEX_BACKEND"` // sqlite | qdrant
	QdrantURL string `toml:"qdrant_url" env:"QUIPU_QDRANT_URL"`
	QdrantKey string `toml:"qdrant_api_key" env:"QUIPU_QDRANT_API_KEY"`
	// QdrantPrefix prefixes collection names (default "quipu"): one
	// collection per embedding space, {prefix}__{provider_model}__{dim}.
	QdrantPrefix string `toml:"qdrant_collection_prefix" env:"QUIPU_QDRANT_COLLECTION_PREFIX"`
	// QdrantHNSWEf sets Qdrant's per-query params.hnsw_ef on HNSW searches.
	// 0 (default) leaves unfiltered searches at Qdrant's default and
	// automatically raises hnsw_ef on narrowed filtered HNSW searches.
	QdrantHNSWEf int `toml:"qdrant_hnsw_ef" env:"QUIPU_QDRANT_HNSW_EF"`
	// QdrantExactThreshold switches narrowed filtered Qdrant searches to
	// exact scan (params.exact = true) when the filtered projects hold at
	// most this many vectors. 0 disables exact fallback.
	QdrantExactThreshold int `toml:"qdrant_exact_threshold" env:"QUIPU_QDRANT_EXACT_THRESHOLD"`
}

// SearchConfig tunes hybrid retrieval (internal/search).
type SearchConfig struct {
	// RRFK is the reciprocal rank fusion constant.
	RRFK int `toml:"rrf_k" env:"QUIPU_SEARCH_RRF_K"`
	// VectorWeight and FTSWeight weight the vector and keyword legs.
	VectorWeight float64 `toml:"vector_weight" env:"QUIPU_SEARCH_VECTOR_WEIGHT"`
	FTSWeight    float64 `toml:"fts_weight" env:"QUIPU_SEARCH_FTS_WEIGHT"`
	// FTSMode selects how the keyword leg matches terms in hybrid search:
	// "or" (default, OR + BM25 with stopword filtering and compound phrases)
	// or "and" (legacy v1.0 behavior, all terms must match).
	FTSMode string `toml:"fts_mode" env:"QUIPU_SEARCH_FTS_MODE"`
	// Candidates is the number of hits taken from each leg before fusion.
	Candidates int `toml:"candidates" env:"QUIPU_SEARCH_CANDIDATES"`
	// QueryTimeout bounds the query embedding call (then keyword only).
	QueryTimeout Duration `toml:"query_timeout" env:"QUIPU_SEARCH_QUERY_TIMEOUT"`
}

// ClientConfig is used by client-side commands (`quipu hook`, `quipu install`)
// that talk to a running server.
type ClientConfig struct {
	ServerURL string   `toml:"server_url" env:"QUIPU_SERVER_URL"`
	APIKey    string   `toml:"api_key" env:"QUIPU_API_KEY"`
	Timeout   Duration `toml:"timeout" env:"QUIPU_CLIENT_TIMEOUT"`
}

// Enabled reports whether an LLM provider is configured.
func (p ProviderConfig) Enabled() bool { return p.Provider != "" }

// Enabled reports whether an embedding provider is configured.
func (e EmbeddingConfig) Enabled() bool { return e.Provider != "" }

// Default returns the built-in defaults for the given home directory.
func Default(home string) *Config {
	return &Config{
		Home: home,
		Server: ServerConfig{
			Listen:            DefaultListen,
			ShutdownTimeout:   Duration(10 * time.Second),
			ClientIPHeader:    "X-Forwarded-For",
			ReadTimeout:       Duration(30 * time.Second),
			ImportReadTimeout: Duration(10 * time.Minute),
		},
		Database: DatabaseConfig{
			Path:        "quipu.db",
			BusyTimeout: Duration(5 * time.Second),
		},
		Log:       LogConfig{Level: "info", Format: "text"},
		LLM:       ProviderConfig{MaxTokens: 4096, Timeout: Duration(120 * time.Second)},
		Embedding: EmbeddingConfig{Timeout: Duration(30 * time.Second)},
		Index: IndexConfig{
			Backend:              "sqlite",
			QdrantPrefix:         "quipu",
			QdrantExactThreshold: DefaultQdrantExactThreshold,
		},
		Search:  SearchConfig{RRFK: 60, VectorWeight: 1, FTSWeight: 0.5, FTSMode: "or", Candidates: 50, QueryTimeout: Duration(5 * time.Second)},
		Client:  ClientConfig{Timeout: Duration(2 * time.Second)},
		Auth:    defaultAuth(),
		Capture: defaultCapture(),
		Inject:  defaultInject(),
		OAuth:   defaultOAuth(),
		Backup:  defaultBackup(),
		Demo:    defaultDemo(),
	}
}

// Options control Load.
type Options struct {
	// Home overrides QUIPU_HOME / ~/.quipu.
	Home string
	// File overrides $Home/config.toml. When set, the file must exist.
	File string
	// Getenv is used to read environment variables (os.Getenv when nil).
	Getenv func(string) string
}

// ResolveHome returns the data directory: explicit value, $QUIPU_HOME, or ~/.quipu.
func ResolveHome(explicit string, getenv func(string) string) (string, error) {
	if getenv == nil {
		getenv = os.Getenv
	}
	home := explicit
	if home == "" {
		home = getenv("QUIPU_HOME")
	}
	if home == "" {
		uh, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("config: cannot determine home directory (set QUIPU_HOME): %w", err)
		}
		home = filepath.Join(uh, ".quipu")
	}
	return filepath.Abs(home)
}

// Load resolves and loads the configuration.
func Load(opts Options) (*Config, error) {
	getenv := opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	home, err := ResolveHome(opts.Home, getenv)
	if err != nil {
		return nil, err
	}
	cfg := Default(home)

	file := opts.File
	mustExist := file != ""
	if file == "" {
		file = filepath.Join(home, FileName)
	}
	if _, statErr := os.Stat(file); statErr == nil {
		md, err := toml.DecodeFile(file, cfg)
		if err != nil {
			return nil, fmt.Errorf("config: parse %s: %w", file, err)
		}
		for _, k := range md.Undecoded() {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf("unknown config key %q in %s", k.String(), file))
		}
		cfg.File = file
	} else if mustExist || !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("config: %w", statErr)
	}

	if err := applyEnv(reflect.ValueOf(cfg).Elem(), getenv); err != nil {
		return nil, err
	}
	cfg.normalize()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// DBPath returns the absolute database path.
func (c *Config) DBPath() string {
	if filepath.IsAbs(c.Database.Path) {
		return c.Database.Path
	}
	return filepath.Join(c.Home, c.Database.Path)
}

// BackupDir returns the absolute directory for scheduled snapshots and
// default `quipu backup` output.
func (c *Config) BackupDir() string {
	dir := c.Backup.Dir
	if dir == "" {
		dir = "backups"
	}
	if filepath.IsAbs(dir) {
		return dir
	}
	return filepath.Join(c.Home, dir)
}

// ConfigPath returns the path config.toml would live at in Home.
func (c *Config) ConfigPath() string {
	if c.File != "" {
		return c.File
	}
	return filepath.Join(c.Home, FileName)
}

// LocalURL returns the local HTTP base URL derived from Server.Listen.
// Wildcard bind hosts (empty, 0.0.0.0, ::) are rewritten to loopback
// (127.0.0.1 for empty/IPv4, ::1 for IPv6).
func (c *Config) LocalURL() string {
	return listenToLocalURL(c.Server.Listen)
}

func listenToLocalURL(listen string) string {
	addr := strings.TrimSpace(listen)
	if addr == "" {
		addr = DefaultListen
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		trimmed := strings.TrimPrefix(strings.TrimSuffix(addr, "]"), "[")
		if ip := net.ParseIP(trimmed); ip != nil {
			if ip.IsUnspecified() {
				if ip.To4() != nil {
					return "http://127.0.0.1"
				}
				return "http://[::1]"
			}
			if ip.To4() == nil {
				return "http://[" + trimmed + "]"
			}
			return "http://" + trimmed
		}
		return "http://" + addr
	}
	if host == "" {
		host = "127.0.0.1"
	} else if ip := net.ParseIP(host); ip != nil && ip.IsUnspecified() {
		if ip.To4() != nil {
			host = "127.0.0.1"
		} else {
			host = "::1"
		}
	}
	return "http://" + net.JoinHostPort(host, port)
}

// ServerURL is the base URL clients use to reach the server.
func (c *Config) ServerURL() string {
	if c.Client.ServerURL != "" {
		return strings.TrimRight(c.Client.ServerURL, "/")
	}
	if c.Server.PublicURL != "" {
		return strings.TrimRight(c.Server.PublicURL, "/")
	}
	return c.LocalURL()
}

func (c *Config) normalize() {
	c.LLM.Provider = strings.ToLower(strings.TrimSpace(c.LLM.Provider))
	c.Embedding.Provider = strings.ToLower(strings.TrimSpace(c.Embedding.Provider))
	c.Log.Level = strings.ToLower(c.Log.Level)
	c.Log.Format = strings.ToLower(c.Log.Format)
	c.Search.FTSMode = strings.ToLower(strings.TrimSpace(c.Search.FTSMode))
	c.Capture.Extractor = strings.ToLower(strings.TrimSpace(c.Capture.Extractor))
	if c.Capture.Extractor == "" {
		c.Capture.Extractor = ExtractorServer
	}
	if c.Embedding.Provider == ProviderGemini && c.Embedding.Dim == 0 {
		c.Embedding.Dim = 768
	}
	c.Backup.normalize()
	c.Demo.normalize()
}

// Validate checks the configuration for errors.
func (c *Config) Validate() error {
	var errs []error
	if c.Server.Listen == "" {
		errs = append(errs, errors.New("server.listen must not be empty"))
	}
	if err := c.Server.validate(); err != nil {
		errs = append(errs, err)
	}
	if c.Database.Path == "" {
		errs = append(errs, errors.New("database.path must not be empty"))
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("log.level %q: want debug|info|warn|error", c.Log.Level))
	}
	switch c.Log.Format {
	case "text", "json":
	default:
		errs = append(errs, fmt.Errorf("log.format %q: want text|json", c.Log.Format))
	}
	for name, p := range map[string]string{"llm.provider": c.LLM.Provider, "embedding.provider": c.Embedding.Provider} {
		switch p {
		case "", ProviderOpenAI, ProviderGemini:
		default:
			errs = append(errs, fmt.Errorf("%s %q: want openai|gemini or empty", name, p))
		}
	}
	if c.Embedding.Dim < 0 {
		errs = append(errs, errors.New("embedding.dim must be >= 0"))
	}
	if c.Search.RRFK < 0 || c.Search.Candidates < 0 || c.Search.VectorWeight < 0 || c.Search.FTSWeight < 0 {
		errs = append(errs, errors.New("search.rrf_k, candidates and weights must be >= 0"))
	}
	switch c.Search.FTSMode {
	case "", "or", "and":
	default:
		errs = append(errs, fmt.Errorf("search.fts_mode %q: want or|and", c.Search.FTSMode))
	}
	switch c.Index.Backend {
	case "sqlite":
	case "qdrant":
		if strings.TrimSpace(c.Index.QdrantURL) == "" {
			errs = append(errs, errors.New("index.backend = \"qdrant\" needs index.qdrant_url"))
		}
	default:
		errs = append(errs, fmt.Errorf("index.backend %q: want sqlite|qdrant", c.Index.Backend))
	}
	if c.Index.QdrantHNSWEf < 0 {
		errs = append(errs, errors.New("index.qdrant_hnsw_ef must be >= 0"))
	}
	if c.Index.QdrantExactThreshold < 0 {
		errs = append(errs, errors.New("index.qdrant_exact_threshold must be >= 0"))
	}
	if err := c.Auth.validate(); err != nil {
		errs = append(errs, err)
	}
	if err := c.Capture.validate(); err != nil {
		errs = append(errs, err)
	}
	if err := c.Inject.validate(); err != nil {
		errs = append(errs, err)
	}
	if err := c.OAuth.validate(); err != nil {
		errs = append(errs, err)
	}
	if err := c.Backup.validate(); err != nil {
		errs = append(errs, err)
	}
	if len(errs) > 0 {
		return fmt.Errorf("config: %w", errors.Join(errs...))
	}
	return nil
}

// applyEnv walks the struct and overrides fields tagged `env:"NAME"` whose
// variable is set to a non-empty value.
func applyEnv(v reflect.Value, getenv func(string) string) error {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		fv := v.Field(i)
		if !f.IsExported() {
			continue
		}
		if f.Type.Kind() == reflect.Struct && f.Type != reflect.TypeOf(Duration(0)) {
			if err := applyEnv(fv, getenv); err != nil {
				return err
			}
			continue
		}
		name := f.Tag.Get("env")
		if name == "" {
			continue
		}
		raw := getenv(name)
		if raw == "" {
			continue
		}
		if err := setFromString(fv, raw); err != nil {
			return fmt.Errorf("config: env %s=%q: %w", name, raw, err)
		}
	}
	return nil
}

func setFromString(fv reflect.Value, raw string) error {
	if fv.Type() == reflect.TypeOf(Duration(0)) {
		d, err := time.ParseDuration(raw)
		if err != nil {
			return err
		}
		fv.SetInt(int64(d))
		return nil
	}
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
	case reflect.Slice:
		if fv.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("unsupported field kind %s", fv.Type())
		}
		var items []string
		for _, it := range strings.Split(raw, ",") {
			if it = strings.TrimSpace(it); it != "" {
				items = append(items, it)
			}
		}
		fv.Set(reflect.ValueOf(items))
	case reflect.Int, reflect.Int64, reflect.Int32:
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return err
		}
		fv.SetInt(n)
	case reflect.Bool:
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		fv.SetBool(b)
	case reflect.Float64:
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return err
		}
		fv.SetFloat(n)
	default:
		return fmt.Errorf("unsupported field kind %s", fv.Kind())
	}
	return nil
}

// Duration is a time.Duration that reads from TOML strings like "5s".
type Duration time.Duration

// D returns the value as a time.Duration.
func (d Duration) D() time.Duration { return time.Duration(d) }

// UnmarshalText implements encoding.TextUnmarshaler.
func (d *Duration) UnmarshalText(b []byte) error {
	v, err := time.ParseDuration(string(b))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// MarshalText implements encoding.TextMarshaler.
func (d Duration) MarshalText() ([]byte, error) { return []byte(time.Duration(d).String()), nil }
