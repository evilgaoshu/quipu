package oauthapi_test

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
)

// TestMCPGoSDKClientOAuth connects the official MCP Go SDK client to /mcp
// with no credentials: it must discover the protected resource metadata
// from the 401, the authorization server metadata, register dynamically,
// run the authorization code flow with PKCE (the "browser" signs in and
// approves the consent form), validate iss, redeem the code and call a
// tool. This is the spec-conformance check of the whole flow.
func TestMCPGoSDKClientOAuth(t *testing.T) {
	e := apitest.New(t)
	b := newBrowser(t, e, true)
	redirect := "http://127.0.0.1:49152/callback"

	fetch := func(ctx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
		u, err := url.Parse(args.URL)
		if err != nil {
			return nil, err
		}
		if u.Query().Get("resource") != e.Server.URL+"/mcp" || u.Query().Get("code_challenge_method") != "S256" {
			t.Errorf("authorization request: %s", args.URL)
		}
		q := redirectQuery(t, b.consent(args.URL, nil))
		if q.Get("error") != "" {
			t.Fatalf("authorization failed: %v", q)
		}
		return &auth.AuthorizationResult{Code: q.Get("code"), State: q.Get("state"), Iss: q.Get("iss")}, nil
	}
	h, err := auth.NewAuthorizationCodeHandler(&auth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &auth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName:              "go-sdk conformance client",
			RedirectURIs:            []string{redirect},
			TokenEndpointAuthMethod: "none",
			GrantTypes:              []string{"authorization_code", "refresh_token"},
		}},
		RedirectURL:              redirect,
		AuthorizationCodeFetcher: fetch,
		Client:                   http.DefaultClient,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	client := mcp.NewClient(&mcp.Implementation{Name: "conformance", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: e.Server.URL + "/mcp", OAuthHandler: h, DisableStandaloneSSE: true}, nil)
	if err != nil {
		t.Fatalf("connect with OAuth: %v", err)
	}
	defer cs.Close()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "project_list", Arguments: map[string]any{}})
	if err != nil || res.IsError {
		t.Fatalf("project_list: %v %+v", err, res)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	if !strings.Contains(text.String(), e.Project.ID) {
		t.Errorf("project_list over OAuth: %s", text.String())
	}
	if auditCount(t, e, "oauth.client_register") != 1 || auditCount(t, e, "oauth.token_issue") != 1 {
		t.Error("expected one dynamic registration and one token issue")
	}
}
