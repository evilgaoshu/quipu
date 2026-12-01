package provider

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Setting sources.
const (
	SourceNone     = "none"     // not configured
	SourceConfig   = "config"   // config.toml / QUIPU_* variables
	SourceDatabase = "database" // provider_configs (Web UI settings)
)

// Effective is the resolved configuration of one provider kind.
type Effective struct {
	Settings
	// Source tells where the settings came from.
	Source string
	// KeySource is where the API key came from ("" if none).
	KeySource string
	// Err is set when settings exist but the client could not be built
	// (missing key, unknown provider, undecryptable key, ...). The provider
	// is then treated as not configured.
	Err string
}

// View is the public (key-free) shape of an Effective, used by
// GET /v1/settings/providers and `quipu doctor`.
type View struct {
	Provider  string `json:"provider"` // openai | gemini | none
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	Dim       int    `json:"dim,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	APIKeySet bool   `json:"api_key_set"`
	Source    string `json:"source"`
	Error     string `json:"error,omitempty"`
}

// View returns the key-free view.
func (e Effective) View() View {
	v := View{Provider: e.Provider, BaseURL: e.BaseURL, Model: e.Model, APIKeySet: e.APIKey != "", Source: e.Source, Error: e.Err}
	if v.Provider == "" {
		v.Provider = "none"
	}
	if e.Kind == KindEmbedding {
		v.Dim = e.Dim
	} else {
		v.MaxTokens = e.MaxTokens
	}
	return v
}

// Update is a settings change for one kind (PUT /v1/settings/providers).
// Fields other than APIKey replace the stored values.
type Update struct {
	Provider  string `json:"provider"` // openai | gemini | none
	BaseURL   string `json:"base_url"`
	Model     string `json:"model"`
	Dim       int    `json:"dim,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	// APIKey: nil keeps the stored key, "" clears it, anything else
	// replaces it. Keys from config / environment are never written.
	APIKey *string `json:"api_key,omitempty"`
}

// EmbedderListener is notified after the embedder changes. Either value may
// be nil.
type EmbedderListener func(old, new Embedder)

// Registry holds the active providers and swaps them when settings change.
type Registry struct {
	st  *store.Store
	cfg *config.Config
	log *slog.Logger
	// Getenv reads the master key variable (os.Getenv when nil).
	Getenv func(string) string
	// HTTPClient, when set, is used by every client (tests).
	HTTPClient *http.Client

	mu        sync.RWMutex
	llm       LLM
	emb       Embedder
	llmEff    Effective
	embEff    Effective
	listeners []EmbedderListener
	updateMu  sync.Mutex
	usage     *Usage
}

// NewRegistry returns an empty registry; call Load.
func NewRegistry(st *store.Store, cfg *config.Config, log *slog.Logger) *Registry {
	if log == nil {
		log = slog.Default()
	}
	return &Registry{st: st, cfg: cfg, log: log, usage: NewUsage()}
}

// Usage returns the in-memory counters of every call made through the
// registry's providers (drained into provider_usage by the stats wiring).
func (r *Registry) Usage() *Usage { return r.usage }

// LLM returns the current LLM, or nil when none is configured.
func (r *Registry) LLM() LLM {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.llm
}

// Embedder returns the current embedder, or nil when none is configured.
func (r *Registry) Embedder() Embedder {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.emb
}

// Current returns the resolved settings of a kind (including the API key:
// never send it to clients, use View).
func (r *Registry) Current(kind string) Effective {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if kind == KindLLM {
		return r.llmEff
	}
	return r.embEff
}

// OnEmbedderChange registers a listener called after Load or Update swaps
// the embedder.
func (r *Registry) OnEmbedderChange(fn EmbedderListener) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.listeners = append(r.listeners, fn)
}

// Load resolves both kinds from config and the database and builds the
// clients. Build failures are recorded in Effective.Err and logged; they do
// not fail Load (the feature is then disabled).
func (r *Registry) Load(ctx context.Context) error {
	llmEff, err := r.resolve(ctx, KindLLM)
	if err != nil {
		return err
	}
	embEff, err := r.resolve(ctx, KindEmbedding)
	if err != nil {
		return err
	}
	r.install(llmEff, embEff)
	return nil
}

func (r *Registry) install(llmEff, embEff Effective) {
	var (
		llm LLM
		emb Embedder
	)
	if llmEff.Enabled() && llmEff.Err == "" {
		s := llmEff.Settings
		s.HTTPClient = r.HTTPClient
		l, err := NewLLM(s)
		if err != nil {
			llmEff.Err = err.Error()
		} else {
			prov, model := splitName(l.Name())
			llm = meteredLLM{LLM: l, usage: r.usage, provider: prov, model: model}
		}
	}
	if embEff.Enabled() && embEff.Err == "" {
		s := embEff.Settings
		s.HTTPClient = r.HTTPClient
		e, err := NewEmbedder(s)
		if err != nil {
			embEff.Err = err.Error()
		} else {
			emb = meteredEmbedder{Embedder: e, usage: r.usage}
			embEff.Dim = e.Model().Dim
		}
	}
	for _, eff := range []Effective{llmEff, embEff} {
		if eff.Err != "" {
			r.log.Warn("provider disabled", "kind", eff.Kind, "provider", eff.Provider, "err", eff.Err)
		}
	}
	r.mu.Lock()
	old := r.emb
	changed := fingerprint(r.embEff) != fingerprint(embEff) || r.embEff.Err != embEff.Err
	if !changed && old != nil {
		emb = old // unchanged settings: keep the client, do not notify
	}
	r.llm, r.emb, r.llmEff, r.embEff = llm, emb, llmEff, embEff
	listeners := append([]EmbedderListener(nil), r.listeners...)
	r.mu.Unlock()
	if !changed {
		return
	}
	for _, fn := range listeners {
		fn(old, emb)
	}
}

// fingerprint identifies the settings that affect an embedder.
func fingerprint(e Effective) string {
	h := sha256.Sum256([]byte(e.APIKey))
	return strings.Join([]string{e.Provider, e.BaseURL, e.Model, strconv.Itoa(e.Dim), e.Timeout.String(),
		hex.EncodeToString(h[:8])}, "\x00")
}

// fromConfig returns the config.toml / environment settings of a kind.
func (r *Registry) fromConfig(kind string) Effective {
	var s Settings
	if kind == KindLLM {
		c := r.cfg.LLM
		s = Settings{Kind: KindLLM, Provider: c.Provider, BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model,
			MaxTokens: c.MaxTokens, Timeout: c.Timeout.D()}
	} else {
		c := r.cfg.Embedding
		s = Settings{Kind: KindEmbedding, Provider: c.Provider, BaseURL: c.BaseURL, APIKey: c.APIKey, Model: c.Model,
			Dim: c.Dim, Timeout: c.Timeout.D()}
	}
	eff := Effective{Settings: s, Source: SourceNone}
	if s.Enabled() {
		eff.Source = SourceConfig
	}
	if s.APIKey != "" {
		eff.KeySource = SourceConfig
	}
	return eff
}

type storedParams struct {
	Disabled  bool   `json:"disabled,omitempty"`
	MaxTokens int    `json:"max_tokens,omitempty"`
	Timeout   string `json:"timeout,omitempty"`
}

type storedRow struct {
	provider, baseURL, model string
	dim                      int
	keyEnc                   []byte
	params                   storedParams
}

const settingsName = "default"

func (r *Registry) loadRow(ctx context.Context, q *store.Q, kind string) (*storedRow, error) {
	var (
		row    storedRow
		params string
	)
	err := q.QueryRow(ctx, `SELECT provider, base_url, model, dim, api_key_enc, params
		FROM provider_configs WHERE kind = ? AND is_default = 1`, kind).
		Scan(&row.provider, &row.baseURL, &row.model, &row.dim, &row.keyEnc, &params)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("provider settings: %w", err)
	}
	_ = json.Unmarshal([]byte(params), &row.params)
	return &row, nil
}

// resolve merges config and the stored row: a stored row replaces the
// config settings of its kind; when it has no API key the config key is
// used.
func (r *Registry) resolve(ctx context.Context, kind string) (Effective, error) {
	eff := r.fromConfig(kind)
	if r.st == nil {
		return eff, nil
	}
	row, err := r.loadRow(ctx, r.st.Q, kind)
	if err != nil || row == nil {
		return eff, err
	}
	cfgKey := eff.APIKey
	s := Settings{Kind: kind, Provider: row.provider, BaseURL: row.baseURL, Model: row.model, Dim: row.dim,
		MaxTokens: row.params.MaxTokens, Timeout: eff.Timeout}
	if d, err := time.ParseDuration(row.params.Timeout); err == nil && d > 0 {
		s.Timeout = d
	}
	out := Effective{Settings: s, Source: SourceDatabase}
	if row.params.Disabled {
		out.Provider = ""
		return out, nil
	}
	switch {
	case len(row.keyEnc) > 0:
		key, err := r.openKey(row.keyEnc, kind)
		if err != nil {
			out.Err = "stored api key: " + err.Error()
		} else {
			out.APIKey, out.KeySource = key, SourceDatabase
		}
	case cfgKey != "":
		out.APIKey, out.KeySource = cfgKey, SourceConfig
	}
	return out, nil
}

func (r *Registry) openKey(sealed []byte, kind string) (string, error) {
	box, err := LoadSecretBox(r.cfg.Home, r.Getenv, false)
	if err != nil {
		return "", err
	}
	pt, err := box.Open(sealed, []byte(kind))
	if err != nil {
		return "", err
	}
	return string(pt), nil
}

// ErrAPIKeyRequired is returned (wrapping domain.ErrInvalid, field
// "api_key") when an update would send an API key to an endpoint other than
// the one it was entered for: changing base_url (or the provider, when that
// changes the default endpoint) needs the key to be supplied again, so that
// whoever can edit settings cannot redirect a stored key to a server of
// their choosing.
var ErrAPIKeyRequired = fmt.Errorf("api key required: %w", domain.ErrInvalid)

// Endpoint returns the normalized URL requests of provider p with base URL
// u go to (the provider's default when u is empty), for comparing where an
// API key is sent.
func Endpoint(p, u string) string {
	p = strings.ToLower(strings.TrimSpace(p))
	u = strings.TrimRight(strings.TrimSpace(u), "/")
	if u == "" {
		switch p {
		case OpenAI:
			u = DefaultOpenAIBaseURL
		case Gemini:
			u = DefaultGeminiBaseURL
		}
	}
	pu, err := url.Parse(u)
	if err != nil || pu.Host == "" {
		return u
	}
	pu.Scheme = strings.ToLower(pu.Scheme)
	host, port := strings.ToLower(pu.Hostname()), pu.Port()
	if (pu.Scheme == "https" && port == "443") || (pu.Scheme == "http" && port == "80") {
		port = ""
	}
	pu.Host = host
	if strings.Contains(host, ":") {
		pu.Host = "[" + host + "]"
	}
	if port != "" {
		pu.Host += ":" + port
	}
	pu.Path = strings.TrimRight(pu.Path, "/")
	pu.RawPath = ""
	return pu.String()
}

// updatePlan is a validated, not yet stored settings change.
type updatePlan struct {
	kind, provider, baseURL string
	u                       Update
	params                  storedParams
	keyEnc                  []byte
	keyChange               bool
	newKey                  string // set when a new key must be sealed
}

// prepare validates u against the stored settings without changing
// anything. Call it with updateMu held when the plan is to be committed.
func (r *Registry) prepare(ctx context.Context, kind string, u Update) (*updatePlan, error) {
	if kind != KindLLM && kind != KindEmbedding {
		return nil, domain.Invalidf("kind %q: want llm or embedding", kind)
	}
	u.Provider = strings.ToLower(strings.TrimSpace(u.Provider))
	disabled := u.Provider == "none" || u.Provider == ""
	row, err := r.loadRow(ctx, r.st.Q, kind)
	if err != nil {
		return nil, err
	}
	plan := &updatePlan{kind: kind, u: u, baseURL: strings.TrimSpace(u.BaseURL), params: storedParams{Disabled: disabled}}
	if kind == KindLLM {
		if u.MaxTokens < 0 {
			return nil, domain.Invalidf("max_tokens must be >= 0")
		}
		plan.params.MaxTokens = u.MaxTokens
	} else if u.Dim < 0 || u.Dim > 8192 {
		return nil, domain.Invalidf("dim must be between 0 and 8192")
	}

	// Work out the key that would be in effect, and the endpoint it was
	// entered for, without persisting anything.
	var (
		newKey    string
		supplied  bool
		boundTo   string
		keyFromDB bool
	)
	if row != nil {
		plan.keyEnc = row.keyEnc
	}
	cfg := r.fromConfig(kind)
	switch {
	case u.APIKey == nil && row != nil && len(row.keyEnc) > 0:
		k, err := r.openKey(row.keyEnc, kind)
		if err != nil {
			return nil, domain.Invalidf("the stored api key cannot be decrypted; send api_key again")
		}
		newKey, keyFromDB = k, true
		boundTo = Endpoint(row.provider, row.baseURL)
	case u.APIKey == nil:
		newKey, boundTo = cfg.APIKey, Endpoint(cfg.Provider, cfg.BaseURL)
	case strings.TrimSpace(*u.APIKey) == "":
		plan.keyEnc, plan.keyChange = nil, true
		newKey, boundTo = cfg.APIKey, Endpoint(cfg.Provider, cfg.BaseURL)
	default:
		newKey, supplied, plan.keyChange = strings.TrimSpace(*u.APIKey), true, true
		plan.newKey = newKey
	}

	plan.provider = u.Provider
	if disabled {
		plan.provider = OpenAI // column is constrained; ignored while disabled
		if row != nil {
			plan.provider = row.provider
			if keyFromDB {
				// The kept key stays bound to the endpoint it was entered
				// for: disabling does not move it.
				plan.baseURL = row.baseURL
			}
		}
		return plan, nil
	}
	if newKey != "" && !supplied && Endpoint(u.Provider, u.BaseURL) != boundTo {
		msg := "changing the endpoint (base_url or provider) needs the api_key again: the saved key is not sent to a different server"
		if !keyFromDB {
			msg = "this endpoint differs from the configured one: send an api_key for it; the key from the config file or environment is only sent to the configured base_url"
		}
		return nil, &domain.Error{Kind: ErrAPIKeyRequired, Msg: msg, Field: "api_key"}
	}
	s := Settings{Kind: kind, Provider: u.Provider, BaseURL: u.BaseURL, APIKey: newKey, Model: u.Model,
		Dim: u.Dim, MaxTokens: u.MaxTokens}
	if kind == KindLLM {
		_, err = NewLLM(s)
	} else {
		_, err = NewEmbedder(s)
	}
	if err != nil {
		var pe *Error
		if errors.As(err, &pe) {
			return nil, domain.Invalidf("%s", pe.Message)
		}
		return nil, domain.Invalidf("%v", err)
	}
	return plan, nil
}

// Check validates a settings change for a kind like Update, without
// storing anything. Callers updating several kinds check them all first so
// that a rejected change leaves every kind as it was.
func (r *Registry) Check(ctx context.Context, kind string, u Update) error {
	_, err := r.prepare(ctx, kind, u)
	return err
}

// Update validates and stores new settings for a kind, then swaps the
// clients. actor is recorded in the audit log.
func (r *Registry) Update(ctx context.Context, actor domain.Actor, kind string, u Update) (Effective, error) {
	r.updateMu.Lock()
	defer r.updateMu.Unlock()

	plan, err := r.prepare(ctx, kind, u)
	if err != nil {
		return Effective{}, err
	}
	if plan.newKey != "" {
		box, err := LoadSecretBox(r.cfg.Home, r.Getenv, true)
		if err != nil {
			return Effective{}, err
		}
		if plan.keyEnc, err = box.Seal([]byte(plan.newKey), []byte(kind)); err != nil {
			return Effective{}, err
		}
	}
	u = plan.u
	pj, _ := json.Marshal(plan.params)
	now := store.FormatTime(domain.Now())
	err = r.st.InTx(ctx, func(q *store.Q) error {
		if _, err := q.Exec(ctx, `INSERT INTO provider_configs
			(id, kind, name, provider, base_url, model, dim, api_key_enc, params, is_default, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(kind, name) DO UPDATE SET provider = excluded.provider, base_url = excluded.base_url,
				model = excluded.model, dim = excluded.dim, api_key_enc = excluded.api_key_enc,
				params = excluded.params, is_default = 1, updated_at = excluded.updated_at`,
			domain.NewID(), kind, settingsName, plan.provider, plan.baseURL, strings.TrimSpace(u.Model), u.Dim,
			plan.keyEnc, string(pj), now, now); err != nil {
			return fmt.Errorf("provider settings: %w", err)
		}
		return q.InsertAudit(ctx, &store.AuditEntry{
			Actor: actor, Action: "settings.provider.update", TargetType: "provider", TargetID: kind,
			Meta: map[string]any{"provider": u.Provider, "base_url": u.BaseURL, "model": u.Model, "dim": u.Dim,
				"api_key_changed": plan.keyChange},
		})
	})
	if err != nil {
		return Effective{}, err
	}
	if err := r.Load(ctx); err != nil {
		return Effective{}, err
	}
	return r.Current(kind), nil
}

// TestResult is the outcome of a connectivity test.
type TestResult struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Detail    string `json:"detail"`
}

// Test calls the current provider of a kind once.
func (r *Registry) Test(ctx context.Context, kind string) TestResult {
	eff := r.Current(kind)
	if !eff.Enabled() {
		return TestResult{Detail: kind + " provider is not configured"}
	}
	if eff.Err != "" {
		return TestResult{Detail: eff.Err}
	}
	start := time.Now()
	ctx = WithPurpose(ctx, PurposeTest)
	switch kind {
	case KindEmbedding:
		emb := r.Embedder()
		if emb == nil {
			return TestResult{Detail: "embedding provider unavailable"}
		}
		vs, err := emb.Embed(ctx, []string{"Quipu connectivity test"})
		lat := time.Since(start).Milliseconds()
		if err != nil {
			return TestResult{LatencyMS: lat, Detail: err.Error()}
		}
		return TestResult{OK: true, LatencyMS: lat, Detail: fmt.Sprintf("%s returned a %d-dimension vector", emb.Model(), len(vs[0]))}
	case KindLLM:
		llm := r.LLM()
		if llm == nil {
			return TestResult{Detail: "llm provider unavailable"}
		}
		resp, err := llm.Chat(ctx, ChatRequest{
			System:   "You are a connectivity check.",
			Messages: []Message{{Role: "user", Content: `Reply with the JSON object {"ok": true} and nothing else.`}},
			JSON:     true,
		})
		lat := time.Since(start).Milliseconds()
		if err != nil {
			return TestResult{LatencyMS: lat, Detail: err.Error()}
		}
		return TestResult{OK: true, LatencyMS: lat, Detail: fmt.Sprintf("%s replied %q (%d in / %d out tokens)",
			llm.Name(), truncate(strings.TrimSpace(resp.Content), 80), resp.InputTokens, resp.OutputTokens)}
	}
	return TestResult{Detail: "unknown kind " + kind}
}
