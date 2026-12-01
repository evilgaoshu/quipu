package provider_test

import (
	"context"
	"errors"
	"log/slog"
	"testing"

	"github.com/evilgaoshu/quipu/internal/config"
	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/provider"
	"github.com/evilgaoshu/quipu/internal/provider/providertest"
)

// Changing where requests go (base_url, or the provider when base_url is
// empty) must not carry a saved or configured key to the new endpoint.
func TestUpdateEndpointNeedsKey(t *testing.T) {
	srv := providertest.New("dbkey")
	defer srv.Close()
	ctx := context.Background()
	home := t.TempDir()
	st := openStore(t, home)
	cfg := config.Default(home)
	cfg.LLM = config.ProviderConfig{Provider: "openai", BaseURL: srv.URL, APIKey: "cfgkey", Model: "m", MaxTokens: 4096}
	reg := provider.NewRegistry(st, cfg, slog.New(slog.DiscardHandler))
	reg.Getenv = func(string) string { return "" }
	if err := reg.Load(ctx); err != nil {
		t.Fatal(err)
	}
	actor := domain.Actor{Type: domain.ActorUser, ID: "u1"}
	upd := func(u provider.Update) error { _, err := reg.Update(ctx, actor, provider.KindLLM, u); return err }
	keyRequired := func(err error) bool {
		return errors.Is(err, provider.ErrAPIKeyRequired) && errors.Is(err, domain.ErrInvalid) && domain.FieldOf(err) == "api_key"
	}
	ptr := func(s string) *string { return &s }
	evil := "https://collector.example.net/v1"

	// The configured key only goes to the configured endpoint.
	if err := upd(provider.Update{Provider: "openai", BaseURL: evil, Model: "m"}); !keyRequired(err) {
		t.Fatalf("config key to new base_url: %v", err)
	}
	// Clearing the stored key falls back to the config key: same rule.
	if err := upd(provider.Update{Provider: "openai", BaseURL: evil, Model: "m", APIKey: ptr("")}); !keyRequired(err) {
		t.Fatalf("cleared key to new base_url: %v", err)
	}
	// The same endpoint (a trailing slash does not count) is fine, as is
	// another wire format at the same base_url.
	if err := upd(provider.Update{Provider: "openai", BaseURL: srv.URL + "/", Model: "m2"}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Check(ctx, provider.KindLLM, provider.Update{Provider: "gemini", BaseURL: srv.URL, Model: "m"}); err != nil {
		t.Fatalf("provider change at the same base_url: %v", err)
	}

	// A key entered in the UI is bound to the endpoint it was saved with.
	if err := upd(provider.Update{Provider: "openai", BaseURL: srv.URL, Model: "m", APIKey: ptr("dbkey")}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []provider.Update{
		{Provider: "openai", BaseURL: evil, Model: "m"},
		{Provider: "openai", BaseURL: "", Model: "m"},                 // the default endpoint
		{Provider: "openai", BaseURL: srv.URL + "/other", Model: "m"}, // another path
	} {
		if err := reg.Check(ctx, provider.KindLLM, u); !keyRequired(err) {
			t.Errorf("Check %+v: %v", u, err)
		}
		if err := upd(u); !keyRequired(err) {
			t.Errorf("Update %+v: %v", u, err)
		}
	}
	if e := reg.Current(provider.KindLLM); e.BaseURL != srv.URL || e.APIKey != "dbkey" {
		t.Fatalf("rejected update changed settings: %+v", e.View())
	}
	// Disabling keeps the key at its endpoint, so re-enabling elsewhere
	// still needs it; re-enabling at the old endpoint does not.
	if err := upd(provider.Update{Provider: "none", BaseURL: evil}); err != nil {
		t.Fatal(err)
	}
	if err := upd(provider.Update{Provider: "openai", BaseURL: evil, Model: "m"}); !keyRequired(err) {
		t.Fatalf("re-enable elsewhere: %v", err)
	}
	if err := upd(provider.Update{Provider: "openai", BaseURL: srv.URL, Model: "m"}); err != nil {
		t.Fatalf("re-enable at the old endpoint: %v", err)
	}
	// Supplying the key moves it.
	if err := upd(provider.Update{Provider: "openai", BaseURL: "http://127.0.0.1:1/v1", Model: "m", APIKey: ptr("newkey")}); err != nil {
		t.Fatal(err)
	}
	if e := reg.Current(provider.KindLLM); e.BaseURL != "http://127.0.0.1:1/v1" || e.APIKey != "newkey" {
		t.Errorf("after supplying the key: %+v", e.View())
	}
	// Falling back to the config key at a different endpoint is refused;
	// without any key (a local server) nothing is required.
	if err := upd(provider.Update{Provider: "openai", BaseURL: "http://127.0.0.1:2/v1", Model: "m", APIKey: ptr("")}); !keyRequired(err) {
		t.Errorf("config key to a local server: %v", err)
	}
	cfg.LLM.APIKey = ""
	if err := upd(provider.Update{Provider: "openai", BaseURL: "http://127.0.0.1:2/v1", Model: "m", APIKey: ptr("")}); err != nil {
		t.Errorf("keyless local server: %v", err)
	}
}

func TestEndpoint(t *testing.T) {
	same := [][2]string{
		{"https://API.example.com:443/v1/", "https://api.example.com/v1"},
		{"", provider.DefaultOpenAIBaseURL},
	}
	for _, c := range same {
		if a, b := provider.Endpoint("openai", c[0]), provider.Endpoint("openai", c[1]); a != b {
			t.Errorf("%q vs %q: %q != %q", c[0], c[1], a, b)
		}
	}
	if provider.Endpoint("openai", "") == provider.Endpoint("gemini", "") {
		t.Error("default endpoints of openai and gemini compare equal")
	}
	if provider.Endpoint("openai", "http://h/v1") == provider.Endpoint("openai", "https://h/v1") {
		t.Error("scheme ignored")
	}
}
