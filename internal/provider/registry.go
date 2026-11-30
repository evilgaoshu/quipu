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

// Update validates and stores new settings for a kind, then swaps the
// clients. actor is recorded in the audit log.
func (r *Registry) Update(ctx context.Context, actor domain.Actor, kind string, u Update) (Effective, error) {
	if kind != KindLLM && kind != KindEmbedding {
		return Effective{}, domain.Invalidf("kind %q: want llm or embedding", kind)
	}
	r.updateMu.Lock()
	defer r.updateMu.Unlock()

	u.Provider = strings.ToLower(strings.TrimSpace(u.Provider))
	disabled := u.Provider == "none" || u.Provider == ""
	row, err := r.loadRow(ctx, r.st.Q, kind)
	if err != nil {
		return Effective{}, err
	}
	params := storedParams{Disabled: disabled}
	if kind == KindLLM {
		if u.MaxTokens < 0 {
			return Effective{}, domain.Invalidf("max_tokens must be >= 0")
		}
		params.MaxTokens = u.MaxTokens
	} else if u.Dim < 0 || u.Dim > 8192 {
		return Effective{}, domain.Invalidf("dim must be between 0 and 8192")
	}

	// Work out the key that would be in effect, without persisting yet.
	var (
		keyEnc    []byte
		keyChange bool
		newKey    string
	)
	if row != nil {
		keyEnc = row.keyEnc
	}
	switch {
	case u.APIKey == nil:
		newKey = r.fromConfig(kind).APIKey
		if row != nil && len(row.keyEnc) > 0 {
			k, err := r.openKey(row.keyEnc, kind)
			if err != nil {
				return Effective{}, domain.Invalidf("the stored api key cannot be decrypted; send api_key again")
			}
			newKey = k
		}
	case strings.TrimSpace(*u.APIKey) == "":
		keyEnc, keyChange, newKey = nil, true, r.fromConfig(kind).APIKey
	default:
		newKey, keyChange = strings.TrimSpace(*u.APIKey), true
		box, err := LoadSecretBox(r.cfg.Home, r.Getenv, true)
		if err != nil {
			return Effective{}, err
		}
		if keyEnc, err = box.Seal([]byte(newKey), []byte(kind)); err != nil {
			return Effective{}, err
		}
	}

	provider := u.Provider
	if disabled {
		provider = OpenAI // column is constrained; ignored while disabled
		if row != nil {
			provider = row.provider
		}
	} else {
		s := Settings{Kind: kind, Provider: u.Provider, BaseURL: u.BaseURL, APIKey: newKey, Model: u.Model,
			Dim: u.Dim, MaxTokens: u.MaxTokens}
		var err error
		if kind == KindLLM {
			_, err = NewLLM(s)
		} else {
			_, err = NewEmbedder(s)
		}
		if err != nil {
			var pe *Error
			if errors.As(err, &pe) {
				return Effective{}, domain.Invalidf("%s", pe.Message)
			}
			return Effective{}, domain.Invalidf("%v", err)
		}
	}
	pj, _ := json.Marshal(params)
	now := store.FormatTime(domain.Now())
	err = r.st.InTx(ctx, func(q *store.Q) error {
		if _, err := q.Exec(ctx, `INSERT INTO provider_configs
			(id, kind, name, provider, base_url, model, dim, api_key_enc, params, is_default, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
			ON CONFLICT(kind, name) DO UPDATE SET provider = excluded.provider, base_url = excluded.base_url,
				model = excluded.model, dim = excluded.dim, api_key_enc = excluded.api_key_enc,
				params = excluded.params, is_default = 1, updated_at = excluded.updated_at`,
			domain.NewID(), kind, settingsName, provider, strings.TrimSpace(u.BaseURL), strings.TrimSpace(u.Model), u.Dim,
			keyEnc, string(pj), now, now); err != nil {
			return fmt.Errorf("provider settings: %w", err)
		}
		return q.InsertAudit(ctx, &store.AuditEntry{
			Actor: actor, Action: "settings.provider.update", TargetType: "provider", TargetID: kind,
			Meta: map[string]any{"provider": u.Provider, "base_url": u.BaseURL, "model": u.Model, "dim": u.Dim,
				"api_key_changed": keyChange},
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
