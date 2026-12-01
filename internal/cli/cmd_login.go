package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/evilgaoshu/quipu/internal/buildinfo"
	"github.com/evilgaoshu/quipu/internal/hook"
	"github.com/evilgaoshu/quipu/internal/oauth"
)

func init() {
	addCommand(newLoginCmd)
	addCommand(newLogoutCmd)
	addCommand(newProfileCmd)
}

type loginFlags struct {
	profile, agentName  string
	noBrowser, keyStdin bool
	port                int
	timeout             time.Duration
}

func newLoginCmd(g *globalFlags) *cobra.Command {
	var f loginFlags
	cmd := &cobra.Command{
		Use:   "login <server-url>",
		Short: "Sign in to a (remote) Quipu server and save an agent key for this machine",
		Long: `Sign in to a Quipu server from this machine, typically one shared by several
machines (a personal VPS or a team server reached over HTTPS).

quipu login opens the server's sign-in and consent page in a browser (OAuth 2.1
authorization code flow with PKCE and a loopback redirect to 127.0.0.1). On the
consent page you choose the agent this machine acts as (a new one, or an
existing one), the projects and the permissions. The command then exchanges its
short-lived OAuth token for a long-lived API key of that agent and stores it in
<home>/client.toml as a named profile, which becomes the current one. The hook
client and "quipu install" use the current profile's server and key.

Hooks use the API key rather than OAuth tokens because they run as short,
concurrent, non-interactive processes: refreshing rotating tokens from many
processes at once would trip the server's refresh-token reuse detection. The
harness's MCP connection can still use OAuth itself (quipu install
--mcp-auth oauth).

Over SSH, run with --no-browser --port N, forward the port (ssh -L N:127.0.0.1:N)
and open the printed URL locally. --api-key-stdin skips the browser and saves a
key you created in the Web UI.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runLogin(cmd.Context(), g, cmd.InOrStdin(), cmd.OutOrStdout(), args[0], f)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.profile, "profile", "", "profile name in client.toml (default: the server's host name)")
	fl.StringVar(&f.agentName, "agent-name", "", "suggested name of a new agent (default: this machine's host name)")
	fl.BoolVar(&f.noBrowser, "no-browser", false, "print the sign-in URL instead of opening a browser")
	fl.IntVar(&f.port, "port", 0, "local port for the OAuth redirect (default: any free port)")
	fl.DurationVar(&f.timeout, "timeout", 5*time.Minute, "how long to wait for the browser sign-in")
	fl.BoolVar(&f.keyStdin, "api-key-stdin", false, "read an existing API key from stdin instead of signing in with a browser")
	return cmd
}

// loginBase normalises the server URL given to login (scheme defaults to
// https; a trailing /mcp is dropped).
func loginBase(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	raw = strings.TrimSuffix(strings.TrimRight(raw, "/"), oauth.MCPPath)
	base, err := oauth.CanonicalURL(raw)
	if err != nil {
		return "", fmt.Errorf("server URL %q: %w", raw, err)
	}
	return base, nil
}

// defaultProfileName derives a profile name from a server URL's host.
func defaultProfileName(base string) string {
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return "default"
	}
	name := strings.NewReplacer(":", "-", "[", "", "]", "").Replace(u.Host)
	if hook.ValidProfileName(name) != nil {
		return "default"
	}
	return name
}

var loginHTTP = &http.Client{Timeout: 15 * time.Second}

func runLogin(ctx context.Context, g *globalFlags, in io.Reader, out io.Writer, rawURL string, f loginFlags) error {
	base, err := loginBase(rawURL)
	if err != nil {
		return err
	}
	if u, _ := url.Parse(base); u != nil && u.Scheme == "http" && !oauth.IsLoopbackHost(u.Hostname()) {
		fmt.Fprintf(out, "warning: %s is not HTTPS; your password and keys would cross the network in clear text.\n", base)
	}
	name := f.profile
	if name == "" {
		name = defaultProfileName(base)
	}
	if err := hook.ValidProfileName(name); err != nil {
		return err
	}
	home := hook.ResolveHome(g.home, os.Getenv)
	cc, err := hook.LoadClientConfig(home)
	if err != nil {
		return err
	}

	var prof *hook.Profile
	if f.keyStdin {
		prof, err = loginWithKey(ctx, base, in)
	} else {
		prof, err = loginWithBrowser(ctx, base, out, f)
	}
	if err != nil {
		return err
	}
	if cc.Profiles == nil {
		cc.Profiles = map[string]*hook.Profile{}
	}
	if old := cc.Profiles[name]; old != nil && old.APIKey != "" && old.APIKey != prof.APIKey && old.ServerURL == prof.ServerURL {
		if err := revokeRemote(ctx, old.ServerURL, old.APIKey); err != nil {
			fmt.Fprintf(out, "note: could not revoke the profile's previous key: %v\n", err)
		}
	}
	cc.Profiles[name] = prof
	cc.Profile = name
	path, err := hook.SaveClientConfig(home, cc)
	if err != nil {
		return err
	}
	who := prof.AgentName
	if prof.Username != "" {
		who += " (user " + prof.Username + ")"
	}
	fmt.Fprintf(out, "Logged in to %s as agent %s.\nSaved profile %q in %s; it is now the current profile.\n", base, who, name, path)
	fmt.Fprintf(out, "Next: quipu install claude-code (or codex, gemini-cli, ...) to connect a harness on this machine.\n")
	return nil
}

// loginWithKey saves a key read from stdin after checking it with the server.
func loginWithKey(ctx context.Context, base string, in io.Reader) (*hook.Profile, error) {
	b, err := io.ReadAll(io.LimitReader(in, 4096))
	if err != nil {
		return nil, err
	}
	key := strings.TrimSpace(string(b))
	if key == "" {
		return nil, errors.New("no API key on stdin")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/auth/me", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	var me struct {
		Principal struct {
			Username string `json:"username"`
		} `json:"principal"`
		Agent *struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"agent"`
	}
	if err := doJSON(req, &me); err != nil {
		return nil, fmt.Errorf("checking the key with %s: %w", base, err)
	}
	if me.Agent == nil {
		return nil, errors.New("the key does not belong to an agent")
	}
	return &hook.Profile{ServerURL: base, APIKey: key, AgentID: me.Agent.ID, AgentName: me.Agent.Name,
		Username: me.Principal.Username, LoggedIn: time.Now().UTC().Format(time.RFC3339)}, nil
}

func doJSON(req *http.Request, v any) error {
	req.Header.Set("User-Agent", "quipu-cli/"+buildinfo.Get().Version)
	resp, err := loginHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error any    `json:"error"`
			Desc  string `json:"error_description"`
		}
		_ = json.Unmarshal(data, &e)
		msg := e.Desc
		if m, ok := e.Error.(map[string]any); ok {
			msg, _ = m["message"].(string)
		} else if s, ok := e.Error.(string); ok && msg == "" {
			msg = s
		}
		if msg == "" {
			msg = strings.TrimSpace(string(data))
		}
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, msg)
	}
	if v == nil {
		return nil
	}
	return json.Unmarshal(data, v)
}

func randomURLSafe(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

type callbackResult struct {
	code string
	err  error
}

// loginWithBrowser runs the authorization code flow with PKCE against the
// built-in "quipu-cli" client, then exchanges the token for an agent key.
func loginWithBrowser(ctx context.Context, base string, out io.Writer, f loginFlags) (*hook.Profile, error) {
	// 1. Discover the authorization server.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/.well-known/oauth-authorization-server", nil)
	if err != nil {
		return nil, err
	}
	var meta oauth.ServerMetadata
	if err := doJSON(req, &meta); err != nil {
		return nil, fmt.Errorf("%s does not look like a Quipu server with OAuth enabled: %w", base, err)
	}
	if meta.Issuer != base {
		return nil, fmt.Errorf("the server calls itself %s (its server.public_url); run quipu login %s", meta.Issuer, meta.Issuer)
	}
	if !slices.Contains(meta.CodeChallengeMethodsSupported, "S256") {
		return nil, errors.New("the server does not support PKCE (S256)")
	}

	// 2. Loopback redirect (RFC 8252).
	ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(f.port))
	if err != nil {
		return nil, fmt.Errorf("listen for the OAuth redirect: %w", err)
	}
	defer ln.Close()
	redirect := fmt.Sprintf("http://127.0.0.1:%d/callback", ln.Addr().(*net.TCPAddr).Port)
	verifier, state := randomURLSafe(32), randomURLSafe(24)
	sum := sha256.Sum256([]byte(verifier))
	agentName := f.agentName
	if agentName == "" {
		agentName, _ = os.Hostname()
	}
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {oauth.BuiltinCLIClient},
		"redirect_uri":          {redirect},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(sum[:])},
		"code_challenge_method": {"S256"},
		"scope":                 {"read inject write update " + oauth.ScopeAgentKey},
		"resource":              {base + oauth.MCPPath},
	}
	if agentName != "" {
		q.Set(oauth.AgentNameParam, agentName)
	}
	authURL := meta.AuthorizationEndpoint + "?" + q.Encode()

	results := make(chan callbackResult, 1)
	srv := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/callback" {
			http.NotFound(w, r)
			return
		}
		res := callbackResult{}
		v := r.URL.Query()
		switch {
		case subtle.ConstantTimeCompare([]byte(v.Get("state")), []byte(state)) != 1:
			res.err = errors.New("the redirect's state does not match (ignored)")
			http.Error(w, "state mismatch", http.StatusBadRequest)
			return // keep waiting for the real redirect
		case meta.AuthorizationResponseIssParameterSupported && v.Get("iss") != meta.Issuer:
			res.err = fmt.Errorf("the redirect's issuer %q is not %s", v.Get("iss"), meta.Issuer)
		case v.Get("error") != "":
			res.err = fmt.Errorf("authorization failed: %s %s", v.Get("error"), v.Get("error_description"))
		case v.Get("code") == "":
			res.err = errors.New("the redirect carries no authorization code")
		default:
			res.code = v.Get("code")
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		msg := "Signed in. You can close this tab and return to the terminal."
		if res.err != nil {
			msg = "Sign-in failed: " + res.err.Error()
		}
		fmt.Fprintf(w, "<!doctype html><meta charset=utf-8><title>Quipu</title><p style=\"font:16px system-ui;margin:3em\">%s</p>", html.EscapeString(msg))
		select {
		case results <- res:
		default:
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()

	fmt.Fprintf(out, "Sign in to %s in your browser to authorize this machine.\n", base)
	opened := false
	if !f.noBrowser {
		opened = openBrowser(authURL) == nil
	}
	if !opened {
		fmt.Fprintf(out, "Open this URL in a browser on this machine:\n\n  %s\n\n", authURL)
	} else {
		fmt.Fprintf(out, "If the browser did not open, visit:\n\n  %s\n\n", authURL)
	}
	fmt.Fprintln(out, "Waiting for the browser...")

	ctx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()
	var res callbackResult
	select {
	case res = <-results:
	case <-ctx.Done():
		return nil, fmt.Errorf("no answer from the browser within %s", f.timeout)
	}
	if res.err != nil {
		return nil, res.err
	}

	// 3. Exchange the code.
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {res.code},
		"redirect_uri":  {redirect},
		"code_verifier": {verifier},
		"client_id":     {oauth.BuiltinCLIClient},
		"resource":      {base + oauth.MCPPath},
	}
	var tok oauth.TokenResponse
	if err := postForm(ctx, meta.TokenEndpoint, form, &tok); err != nil {
		return nil, fmt.Errorf("token request: %w", err)
	}
	defer func() {
		// The OAuth tokens only bootstrap the API key; revoke the chain.
		if meta.RevocationEndpoint != "" && tok.RefreshToken != "" {
			_ = postForm(context.Background(), meta.RevocationEndpoint,
				url.Values{"token": {tok.RefreshToken}, "token_type_hint": {"refresh_token"}, "client_id": {oauth.BuiltinCLIClient}}, nil)
		}
	}()
	if !slices.Contains(strings.Fields(tok.Scope), oauth.ScopeAgentKey) {
		return nil, errors.New("the hook client key was not approved on the consent page; run quipu login again and keep \"Issue an API key\" checked")
	}

	// 4. Turn the token into the agent's API key.
	host, _ := os.Hostname()
	body := strings.NewReader(fmt.Sprintf(`{"name":%q}`, strings.TrimSpace("quipu login "+host)))
	kreq, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/oauth/agent-key", body)
	if err != nil {
		return nil, err
	}
	kreq.Header.Set("Authorization", "Bearer "+tok.AccessToken)
	kreq.Header.Set("Content-Type", "application/json")
	var ak oauth.AgentKey
	if err := doJSON(kreq, &ak); err != nil {
		return nil, fmt.Errorf("issuing the agent key: %w", err)
	}
	return &hook.Profile{ServerURL: base, APIKey: ak.APIKey, AgentID: ak.AgentID, AgentName: ak.AgentName,
		Username: ak.Username, KeyID: ak.KeyID, LoggedIn: time.Now().UTC().Format(time.RFC3339)}, nil
}

func postForm(ctx context.Context, endpoint string, form url.Values, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	return doJSON(req, v)
}

// revokeRemote revokes an API key at the server (RFC 7009 endpoint).
func revokeRemote(ctx context.Context, base, key string) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return postForm(ctx, base+"/oauth/revoke", url.Values{"token": {key}, "token_type_hint": {"api_key"}}, nil)
}

// openBrowser opens url with the platform's opener.
func openBrowser(u string) error {
	if os.Getenv("QUIPU_NO_BROWSER") != "" {
		return errors.New("disabled")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", u)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", u)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return errors.New("no display")
		}
		cmd = exec.Command("xdg-open", u)
	}
	cmd.Stdout, cmd.Stderr = nil, nil
	if err := cmd.Start(); err != nil {
		return err
	}
	go func() { _ = cmd.Wait() }()
	return nil
}

func newLogoutCmd(g *globalFlags) *cobra.Command {
	var (
		profile  string
		noRevoke bool
	)
	cmd := &cobra.Command{
		Use:   "logout",
		Short: "Revoke this machine's key on the server and remove the profile from client.toml",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			out := cmd.OutOrStdout()
			home := hook.ResolveHome(g.home, os.Getenv)
			cc, err := hook.LoadClientConfig(home)
			if err != nil {
				return err
			}
			name := profile
			if name == "" {
				name, _, _ = cc.ActiveProfile(os.Getenv)
			}
			p := cc.Profiles[name]
			if name == "" || p == nil {
				return errors.New("no profile to log out of (quipu profile list); pass --profile")
			}
			if !noRevoke {
				keys := []string{p.APIKey}
				for _, k := range p.Keys {
					keys = append(keys, k)
				}
				seen := map[string]bool{}
				for _, k := range keys {
					if k == "" || seen[k] {
						continue
					}
					seen[k] = true
					if err := revokeRemote(cmd.Context(), p.ServerURL, k); err != nil {
						fmt.Fprintf(out, "warning: could not revoke a key at %s: %v (revoke it in the Web UI)\n", p.ServerURL, err)
					}
				}
			}
			delete(cc.Profiles, name)
			if cc.Profile == name {
				cc.Profile = ""
			}
			path, err := hook.SaveClientConfig(home, cc)
			if err != nil {
				return err
			}
			fmt.Fprintf(out, "Logged out of %s: profile %q removed from %s.\n", p.ServerURL, name, path)
			return nil
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "", "profile to remove (default: the current one)")
	cmd.Flags().BoolVar(&noRevoke, "no-revoke", false, "keep the key valid on the server; only remove it locally")
	return cmd
}

// profileView is the --json output of `quipu profile list` (keys are never
// printed).
type profileView struct {
	Name      string `json:"name"`
	Current   bool   `json:"current"`
	ServerURL string `json:"server_url"`
	AgentID   string `json:"agent_id,omitempty"`
	AgentName string `json:"agent_name,omitempty"`
	Username  string `json:"username,omitempty"`
	LoggedIn  string `json:"logged_in,omitempty"`
	HasKey    bool   `json:"has_key"`
}

func newProfileCmd(g *globalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "profile",
		Short: "List and switch the servers this machine is logged in to (client.toml profiles)",
	}
	var asJSON bool
	list := &cobra.Command{
		Use:   "list",
		Short: "List profiles; * marks the current one",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			cc, err := hook.LoadClientConfig(hook.ResolveHome(g.home, os.Getenv))
			if err != nil {
				return err
			}
			cur, _, _ := cc.ActiveProfile(os.Getenv)
			views := []profileView{}
			for _, n := range cc.ProfileNames() {
				p := cc.Profiles[n]
				views = append(views, profileView{Name: n, Current: n == cur, ServerURL: p.ServerURL, AgentID: p.AgentID,
					AgentName: p.AgentName, Username: p.Username, LoggedIn: p.LoggedIn, HasKey: p.APIKey != "" || len(p.Keys) > 0})
			}
			out := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(views)
			}
			if len(views) == 0 {
				fmt.Fprintln(out, "no profiles; run quipu login <server-url>")
				return nil
			}
			for _, v := range views {
				mark := " "
				if v.Current {
					mark = "*"
				}
				fmt.Fprintf(out, "%s %-24s %-40s agent=%s user=%s\n", mark, v.Name, v.ServerURL, v.AgentName, v.Username)
			}
			return nil
		},
	}
	list.Flags().BoolVar(&asJSON, "json", false, "print JSON")
	use := &cobra.Command{
		Use:   "use <name>",
		Short: "Make a profile the current one",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			home := hook.ResolveHome(g.home, os.Getenv)
			cc, err := hook.LoadClientConfig(home)
			if err != nil {
				return err
			}
			if _, ok := cc.Profiles[args[0]]; !ok {
				return fmt.Errorf("no profile %q (quipu profile list)", args[0])
			}
			cc.Profile = args[0]
			if _, err := hook.SaveClientConfig(home, cc); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "current profile: %s (%s)\n", args[0], cc.Profiles[args[0]].ServerURL)
			return nil
		},
	}
	cmd.AddCommand(list, use)
	return cmd
}
