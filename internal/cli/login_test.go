package cli

import (
	"context"
	"encoding/json"
	"html"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/evilgaoshu/quipu/internal/api/apitest"
	"github.com/evilgaoshu/quipu/internal/harness"
	"github.com/evilgaoshu/quipu/internal/hook"
)

// urlWatcher is the login command's output; it hands the authorization URL
// to a simulated browser.
type urlWatcher struct {
	mu   sync.Mutex
	buf  strings.Builder
	once sync.Once
	urls chan string
}

var authURLRE = regexp.MustCompile(`http://\S+/oauth/authorize\?\S+`)

func (w *urlWatcher) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf.Write(p)
	if m := authURLRE.FindString(w.buf.String()); m != "" {
		w.once.Do(func() { w.urls <- m })
	}
	return len(p), nil
}

var hiddenFieldRE = regexp.MustCompile(`<input type="hidden" name="([^"]+)" value="([^"]*)">`)

// approveInBrowser signs in as alice, approves the consent page (keeping
// the agent key option) and follows the redirect to the CLI's loopback.
func approveInBrowser(t *testing.T, e *apitest.Env, authURL string) {
	jar, _ := cookiejar.New(nil)
	c := &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Post(e.Server.URL+"/v1/auth/login", "application/json",
		strings.NewReader(`{"username":"alice","password":"`+apitest.Password+`"}`))
	if err != nil || resp.StatusCode != 200 {
		t.Errorf("browser login: %v", err)
		return
	}
	resp.Body.Close()
	resp, err = c.Get(authURL)
	if err != nil {
		t.Error(err)
		return
	}
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	form := url.Values{}
	for _, m := range hiddenFieldRE.FindAllStringSubmatch(string(page), -1) {
		form.Set(m[1], html.UnescapeString(m[2]))
	}
	if !strings.Contains(string(page), `value="test-machine"`) {
		t.Errorf("the suggested agent name is not on the consent page")
	}
	form.Set("action", "approve")
	form.Set("agent_mode", "new")
	form.Set("agent_name", "test-machine")
	form.Set("project", e.Project.ID)
	form["perm"] = []string{"read", "inject", "write"}
	form.Set("agent_key", "1")
	resp, err = c.PostForm(e.Server.URL+"/oauth/authorize", form)
	if err != nil || resp.StatusCode != http.StatusSeeOther {
		t.Errorf("consent: %v %v", err, resp)
		return
	}
	resp.Body.Close()
	cb, err := http.Get(resp.Header.Get("Location")) // the CLI's loopback listener
	if err != nil {
		t.Error(err)
		return
	}
	cb.Body.Close()
}

func TestLoginProfilesLogout(t *testing.T) {
	e := apitest.New(t)
	home := t.TempDir()
	t.Setenv("QUIPU_PROFILE", "")
	t.Setenv("QUIPU_API_KEY", "")
	t.Setenv("QUIPU_URL", "")
	t.Setenv("QUIPU_SERVER_URL", "")
	w := &urlWatcher{urls: make(chan string, 1)}
	go func() {
		select {
		case u := <-w.urls:
			approveInBrowser(t, e, u)
		case <-time.After(20 * time.Second):
		}
	}()
	g := &globalFlags{home: home}
	err := runLogin(context.Background(), g, strings.NewReader(""), w, e.Server.URL,
		loginFlags{profile: "work", agentName: "test-machine", noBrowser: true, timeout: 20 * time.Second})
	if err != nil {
		t.Fatalf("login: %v\n%s", err, w.buf.String())
	}

	none := func(string) string { return "" }
	st, err := hook.LoadSettingsFor(home, none, harness.ClaudeCode)
	if err != nil || st.Profile != "work" || st.URL != e.Server.URL || !strings.HasPrefix(st.Key, "qp_") {
		t.Fatalf("settings after login: %+v %v", st, err)
	}
	// The key authenticates as the new agent, which got the chosen grants.
	r := e.Bearer(st.Key).Do("GET", "/v1/auth/me", nil).Want(200)
	var me struct {
		Agent struct{ ID, Name string } `json:"agent"`
	}
	r.JSON(&me)
	if me.Agent.Name != "test-machine" {
		t.Errorf("agent: %+v", me.Agent)
	}
	gs, _ := e.App.Grants.List(e.Ctx, e.Alice, me.Agent.ID)
	if len(gs) != 1 || strings.Join(gs[0].Perms.Strings(), ",") != "read,inject,write" {
		t.Errorf("grants: %+v", gs)
	}
	// The bootstrap OAuth tokens were revoked.
	list, err := e.App.OAuth.ListGrants(e.Ctx, e.Alice, me.Agent.ID)
	if err != nil || len(list) != 1 || list[0].ActiveTokens != 0 || list[0].KeyIssuedAt == nil {
		t.Errorf("oauth grant after login: %+v %v", list, err)
	}

	// Profiles: list (no keys printed), add a second one with a key, switch.
	code, out, _ := run(t, "--home", home, "profile", "list", "--json")
	if code != 0 || strings.Contains(out, "qp_") {
		t.Fatalf("profile list: %d %s", code, out)
	}
	var views []profileView
	if err := json.Unmarshal([]byte(out), &views); err != nil || len(views) != 1 || !views[0].Current || views[0].AgentName != "test-machine" {
		t.Fatalf("profiles: %s", out)
	}
	_, key2 := e.Agent(e.Alice, "second", 1, e.Project)
	if err := runLogin(context.Background(), g, strings.NewReader(key2+"\n"), io.Discard, e.Server.URL,
		loginFlags{profile: "other", keyStdin: true}); err != nil {
		t.Fatalf("login --api-key-stdin: %v", err)
	}
	if st, _ := hook.LoadSettings(home, none); st.Profile != "other" || st.Key != key2 {
		t.Errorf("after second login: %+v", st)
	}
	if code, out, _ := run(t, "--home", home, "profile", "use", "work"); code != 0 || !strings.Contains(out, "work") {
		t.Errorf("profile use: %d %s", code, out)
	}
	if st, _ := hook.LoadSettings(home, func(k string) string {
		if k == hook.ProfileEnv {
			return "other"
		}
		return ""
	}); st.Key != key2 {
		t.Errorf("QUIPU_PROFILE did not select the profile: %+v", st)
	}
	if code, _, errOut := run(t, "--home", home, "profile", "use", "nope"); code == 0 || !strings.Contains(errOut, "no profile") {
		t.Errorf("profile use nope: %d %s", code, errOut)
	}

	// Logout revokes the key on the server and drops the profile.
	work, _ := hook.LoadSettings(home, none)
	if code, out, errOut := run(t, "--home", home, "logout"); code != 0 {
		t.Fatalf("logout: %d %s %s", code, out, errOut)
	}
	e.Bearer(work.Key).Do("GET", "/v1/auth/me", nil).WantError(401, "unauthenticated")
	cc, _ := hook.LoadClientConfig(home)
	if _, ok := cc.Profiles["work"]; ok || cc.Profile != "" || cc.Profiles["other"] == nil {
		t.Errorf("client.toml after logout: %+v", cc)
	}
}

func TestLoginRejectsMismatchedIssuer(t *testing.T) {
	e := apitest.New(t)
	e.App.Config.Server.PublicURL = "https://quipu.example.com"
	err := runLogin(context.Background(), &globalFlags{home: t.TempDir()}, strings.NewReader(""), io.Discard, e.Server.URL,
		loginFlags{noBrowser: true, timeout: time.Second})
	if err == nil || !strings.Contains(err.Error(), "https://quipu.example.com") {
		t.Errorf("want an issuer mismatch error, got %v", err)
	}
}

func TestLoginBase(t *testing.T) {
	for in, want := range map[string]string{
		"quipu.example.com":             "https://quipu.example.com",
		"https://quipu.example.com/mcp": "https://quipu.example.com",
		"http://127.0.0.1:7737/":        "http://127.0.0.1:7737",
	} {
		if got, err := loginBase(in); err != nil || got != want {
			t.Errorf("loginBase(%q) = %q, %v", in, got, err)
		}
	}
	if n := defaultProfileName("http://127.0.0.1:7737"); n != "127.0.0.1-7737" {
		t.Errorf("defaultProfileName: %s", n)
	}
}
