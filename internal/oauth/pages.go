package oauth

import (
	"bytes"
	"embed"
	"html/template"
	"io/fs"
	"net/http"
	"net/url"
	"strings"
)

//go:embed templates/*.html
var templateFS embed.FS

//go:embed assets/oauth.css
var assetFS embed.FS

var pages = template.Must(template.ParseFS(templateFS, "templates/*.html"))

// StylesheetPath is where the pages' stylesheet is served.
const StylesheetPath = "/oauth/assets/oauth.css"

// Stylesheet returns the CSS of the OAuth pages.
func Stylesheet() []byte {
	b, _ := fs.ReadFile(assetFS, "assets/oauth.css")
	return b
}

// LoginPage is the data of the sign-in page.
type LoginPage struct {
	Return     string
	CSRF       string
	Error      string
	Username   string
	ClientName string
}

// SecondFactorPage is the data of the sign-in page's second step (users with
// two-factor authentication).
type SecondFactorPage struct {
	Return   string
	CSRF     string
	MFAToken string
	Error    string
}

// ConsentPage is the data of the consent page.
type ConsentPage struct {
	Username          string
	ClientName        string
	ClientID          string
	ClientKind        string
	ClientURI         string
	RedirectURI       string
	RedirectHost      string
	Loopback          bool
	RequestedScopes   []string
	Hidden            []Hidden
	CSRF              string
	Error             string
	Projects          []ProjectChoice
	Perms             []PermChoice
	Agents            []AgentChoice
	BindExisting      bool
	NewAgentName      string
	AgentKeyRequested bool
}

// Hidden is a hidden form field.
type Hidden struct{ Name, Value string }

// ProjectChoice is a project checkbox.
type ProjectChoice struct {
	ID, Name, Kind, Note string
	Checked              bool
}

// PermChoice is a permission checkbox.
type PermChoice struct {
	Name, Desc         string
	Checked, Requested bool
}

// AgentChoice is an existing agent.
type AgentChoice struct{ ID, Name, Harness string }

// MessagePage is an error or information page.
type MessagePage struct{ Title, Message, Detail string }

// PermDescriptions explain the permission bits on the consent page.
var PermDescriptions = map[string]string{
	"read":     "Search and read memories (memory_search, memory_get, project_list).",
	"inject":   "Have memories injected automatically by this agent's hooks.",
	"write":    "Save new memories (memory_add; also needed for automatic extraction from sessions).",
	"update":   "Edit and archive memories (memory_update, memory_archive). Memories confirmed by a person go to review.",
	"delete":   "Soft-delete memories.",
	"sessions": "Read summaries of your other agents' sessions in the same project (Experimental: no effect until session search is available; raw transcripts stay private to each agent).",
}

// SetPageHeaders sets the security headers of an HTML page. formTargets
// are extra origins forms may submit (and therefore redirect) to.
func SetPageHeaders(w http.ResponseWriter, formTargets ...string) {
	h := w.Header()
	formAction := "'self'"
	for _, t := range formTargets {
		if u, err := url.Parse(t); err == nil && u.Scheme != "" && u.Host != "" {
			formAction += " " + u.Scheme + "://" + u.Host
		}
	}
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'self'; img-src 'self'; form-action "+formAction+
		"; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Cache-Control", "no-store")
	h.Set("Pragma", "no-cache")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Type", "text/html; charset=utf-8")
}

// Render writes a page (login, consent or message).
func Render(w http.ResponseWriter, status int, name string, data any, formTargets ...string) {
	var buf bytes.Buffer
	if err := pages.ExecuteTemplate(&buf, name, data); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	SetPageHeaders(w, formTargets...)
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// RenderMessage writes an error or information page.
func RenderMessage(w http.ResponseWriter, status int, title, msg, detail string) {
	Render(w, status, "message", MessagePage{Title: title, Message: msg, Detail: detail})
}

// SafeReturn accepts only a relative URL to the authorization endpoint as
// the target after sign-in (open redirect protection).
func SafeReturn(ret string) string {
	if !strings.HasPrefix(ret, "/oauth/authorize?") || strings.ContainsAny(ret, "\\\r\n") || strings.HasPrefix(ret, "//") {
		return ""
	}
	u, err := url.Parse(ret)
	if err != nil || u.IsAbs() || u.Host != "" || u.Path != "/oauth/authorize" {
		return ""
	}
	return ret
}
