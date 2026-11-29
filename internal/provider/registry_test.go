package provider_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/provider/providertest"
	"github.com/evilgaoshu/quipu/internal/store"
)

func TestSecretBox(t *testing.T) {
	home := t.TempDir()
	noenv := func(string) string { return "" }
	if _, err := provider.LoadSecretBox(home, noenv, false); err == nil {
		t.Fatal("missing key file must fail when create=false")
	}
	box, err := provider.LoadSecretBox(home, noenv, true)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(home, "secret.key"))
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("key file: %v %v", st, err)
	}
	sealed, err := box.Seal([]byte("sk-test"), []byte("llm"))
	if err != nil || bytes.Contains(sealed, []byte("sk-test")) {
		t.Fatal(err)
	}
	box2, _ := provider.LoadSecretBox(home, noenv, false)
	if pt, err := box2.Open(sealed, []byte("llm")); err != nil || string(pt) != "sk-test" {
		t.Errorf("open: %q %v", pt, err)
	}
	if _, err := box2.Open(sealed, []byte("embedding")); err == nil {
		t.Error("aad mismatch must fail")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := box2.Open(sealed, []byte("llm")); err == nil {
		t.Error("tampering must fail")
	}
	// The environment variable takes precedence.
	key := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32))
	envBox, err := provider.LoadSecretBox(home, func(k string) string {
		if k == provider.SecretKeyEnv {
			return key
		}
		return ""
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := envBox.Seal([]byte("x"), nil)
	if _, err := box.Open(s2, nil); err == nil {
		t.Error("file key opened env-key ciphertext")
	}
	if _, err := provider.LoadSecretBox(home, func(string) string { return "short" }, false); err == nil {
		t.Error("bad env key accepted")
	}
}

func openStore(t *testing.T, home string) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), filepath.Join(home, "quipu.db"), store.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestRegistry(t *testing.T) {
	srv := providertest.New("dbkey")
	defer srv.Close()
	ctx := context.Background()
	home := t.TempDir()
	st := openStore(t, home)
	cfg := config.Default(home)
	cfg.Embedding = config.EmbeddingConfig{Provider: "gemini", BaseURL: srv.URL, APIKey: "envkey", Model: "gemini-embedding-2", Dim: 768}

	reg := provider.NewRegistry(st, cfg, slog.New(slog.DiscardHandler))
	reg.Getenv = func(string) string { return "" }
	var changes []string
	reg.OnEmbedderChange(func(old, new provider.Embedder) {
		s := "nil"
		if new != nil {
			s = new.Model().String()
		}
		changes = append(changes, s)
	})
	if err := reg.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if reg.LLM() != nil {
		t.Error("llm should be nil")
	}
	emb := reg.Embedder()
	if emb == nil || emb.Model().String() != "gemini/gemini-embedding-2@768" {
		t.Fatalf("embedder = %v", emb)
	}
	v := reg.Current(provider.KindEmbedding).View()
	if v.Source != "config" || !v.APIKeySet || v.Provider != "gemini" {
		t.Errorf("view = %+v", v)
	}
	if v := reg.Current(provider.KindLLM).View(); v.Provider != "none" || v.APIKeySet {
		t.Errorf("llm view = %+v", v)
	}
	// The config key is wrong for this server: the test reports it.
	if res := reg.Test(ctx, provider.KindEmbedding); res.OK {
		t.Errorf("test with wrong key: %+v", res)
	}

	// Validation errors are reported as invalid arguments and change nothing.
	actor := domain.Actor{Type: domain.ActorUser, ID: "u1"}
	if _, err := reg.Update(ctx, actor, provider.KindEmbedding, provider.Update{Provider: "openai", Model: "custom"}); !domainInvalid(err) {
		t.Errorf("custom model without dim: %v", err)
	}

	key := "dbkey"
	eff, err := reg.Update(ctx, actor, provider.KindEmbedding, provider.Update{Provider: "openai", BaseURL: srv.URL, Model: "gemini-embedding-2", Dim: 768, APIKey: &key})
	if err != nil {
		t.Fatal(err)
	}
	if eff.Source != "database" || eff.KeySource != "database" || reg.Embedder().Model().Provider != "openai" {
		t.Errorf("after update: %+v", eff.View())
	}
	if res := reg.Test(ctx, provider.KindEmbedding); !res.OK {
		t.Errorf("test: %+v", res)
	}
	// The key is stored encrypted, never in plaintext.
	var enc []byte
	if err := st.QueryRow(ctx, `SELECT api_key_enc FROM provider_configs WHERE kind = 'embedding'`).Scan(&enc); err != nil {
		t.Fatal(err)
	}
	if len(enc) == 0 || bytes.Contains(enc, []byte(key)) {
		t.Errorf("api_key_enc = %q", enc)
	}
	var n int
	_ = st.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE action = 'settings.provider.update'`).Scan(&n)
	if n != 1 {
		t.Errorf("audit rows = %d", n)
	}

	// A fresh registry (restart) reads the stored settings and key.
	reg2 := provider.NewRegistry(st, cfg, slog.New(slog.DiscardHandler))
	reg2.Getenv = reg.Getenv
	if err := reg2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if e := reg2.Current(provider.KindEmbedding); e.APIKey != key || e.Provider != "openai" {
		t.Errorf("reloaded: %+v", e.View())
	}

	// Omitting api_key keeps the stored key.
	if _, err := reg.Update(ctx, actor, provider.KindEmbedding, provider.Update{Provider: "gemini", BaseURL: srv.URL, Model: "gemini-embedding-2"}); err != nil {
		t.Fatal(err)
	}
	if e := reg.Current(provider.KindEmbedding); e.APIKey != key || e.Dim != 768 {
		t.Errorf("kept key: %+v", e.View())
	}
	// Disabling.
	if _, err := reg.Update(ctx, actor, provider.KindEmbedding, provider.Update{Provider: "none"}); err != nil {
		t.Fatal(err)
	}
	if reg.Embedder() != nil || reg.Current(provider.KindEmbedding).View().Provider != "none" {
		t.Error("disable failed")
	}
	// Remote providers need a key (none in config or stored for llm).
	if _, err := reg.Update(ctx, actor, provider.KindLLM, provider.Update{Provider: "gemini", Model: "gemini-4-hydrogen", BaseURL: "https://example.invalid"}); !domainInvalid(err) {
		t.Errorf("llm without key: %v", err)
	}
	if _, err := reg.Update(ctx, actor, provider.KindLLM, provider.Update{Provider: "gemini", Model: "gemini-4-hydrogen", BaseURL: srv.URL, APIKey: &key}); err != nil {
		t.Fatal(err)
	}
	if res := reg.Test(ctx, provider.KindLLM); !res.OK {
		t.Errorf("llm test: %+v", res)
	}
	// LLM-only changes do not notify embedder listeners.
	want := []string{"gemini/gemini-embedding-2@768", "openai/gemini-embedding-2@768", "gemini/gemini-embedding-2@768", "nil"}
	if len(changes) != len(want) {
		t.Fatalf("changes = %v", changes)
	}
	for i := range want {
		if changes[i] != want[i] {
			t.Errorf("changes = %v", changes)
			break
		}
	}

	// Losing the master key disables the provider instead of failing.
	if err := os.Remove(filepath.Join(home, "secret.key")); err != nil {
		t.Fatal(err)
	}
	reg3 := provider.NewRegistry(st, cfg, slog.New(slog.DiscardHandler))
	reg3.Getenv = reg.Getenv
	if err := reg3.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if reg3.LLM() != nil || reg3.Current(provider.KindLLM).Err == "" {
		t.Errorf("undecryptable key: %+v", reg3.Current(provider.KindLLM).View())
	}
}

func domainInvalid(err error) bool { return errors.Is(err, domain.ErrInvalid) }
