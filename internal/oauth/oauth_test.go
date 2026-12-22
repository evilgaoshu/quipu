package oauth

import (
	"net/netip"
	"testing"

	"github.com/evilgaoshu/quipu/internal/domain"
)

func TestCanonicalURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://Quipu.Example.com/":     "https://quipu.example.com",
		"https://quipu.example.com:443":  "https://quipu.example.com",
		"http://127.0.0.1:7737/mcp/":     "http://127.0.0.1:7737/mcp",
		"HTTP://LOCALHOST:80/mcp":        "http://localhost/mcp",
		"https://[::1]:8443/x":           "https://[::1]:8443/x",
		"https://quipu.example.com/base": "https://quipu.example.com/base",
	} {
		if got, err := CanonicalURL(in); err != nil || got != want {
			t.Errorf("CanonicalURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"quipu.example.com", "ftp://x/y", "https://x/y#f", "https://u:p@x/", "https://x/?q=1"} {
		if _, err := CanonicalURL(bad); err == nil {
			t.Errorf("CanonicalURL(%q) accepted", bad)
		}
	}
}

func TestRedirectURIRules(t *testing.T) {
	for _, ok := range []string{"https://app.example.com/cb", "http://127.0.0.1/cb", "http://localhost:3000/callback", "http://[::1]:9/cb"} {
		if err := ValidateRedirectURI(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []string{"http://example.com/cb", "http://127.0.0.1.evil.example/cb", "myapp://cb", "https://x/cb#f",
		"https://user@x/cb", "/relative", "javascript:alert(1)"} {
		if err := ValidateRedirectURI(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	reg := []string{"http://127.0.0.1/callback", "https://app.example.com/cb"}
	for req, want := range map[string]bool{
		"http://127.0.0.1/callback":         true,
		"http://127.0.0.1:51234/callback":   true, // loopback: any port
		"http://localhost:51234/callback":   false,
		"http://127.0.0.1:51234/callback/x": false,
		"http://127.0.0.1:51234/callback?a": false,
		"https://app.example.com/cb":        true,
		"https://app.example.com:8443/cb":   false, // https: exact match only
		"https://app.example.com/cb/":       false,
	} {
		if got := MatchRedirectURI(reg, req); got != want {
			t.Errorf("MatchRedirectURI(%s) = %v", req, got)
		}
	}
}

func TestScopes(t *testing.T) {
	p, k := ParseScope("read inject agent_key offline_access READ bogus")
	if p != domain.PermRead|domain.PermInject || !k {
		t.Errorf("ParseScope: %v %v", p, k)
	}
	if s := FormatScope(domain.PermRead|domain.PermWrite, true); s != "read write agent_key" {
		t.Errorf("FormatScope: %q", s)
	}
	old, _ := ParseScope("read inject write update delete")
	if old.Has(domain.PermSessions) || DefaultScope.Has(domain.PermSessions) {
		t.Errorf("sessions must not be in legacy scopes or DefaultScope (old=%v default=%v)", old, DefaultScope)
	}
	sess, _ := ParseScope("read sessions")
	if sess != domain.PermRead|domain.PermSessions {
		t.Errorf("ParseScope(read sessions) = %v", sess)
	}
	if s := FormatScope(domain.PermRead|domain.PermSessions, false); s != "read sessions" {
		t.Errorf("FormatScope(read,sessions) = %q", s)
	}
}

func TestPKCEHelpers(t *testing.T) {
	v := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"
	if s256(v) != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" { // RFC 7636 appendix B
		t.Errorf("s256: %s", s256(v))
	}
	if !validVerifier(v) || validVerifier("short") || validVerifier(v+"!") {
		t.Error("validVerifier")
	}
	if !validChallenge("E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM") || validChallenge("plain") {
		t.Error("validChallenge")
	}
}

func TestSafeReturn(t *testing.T) {
	if SafeReturn("/oauth/authorize?client_id=x") == "" {
		t.Error("authorization endpoint refused")
	}
	for _, bad := range []string{"https://evil.example/oauth/authorize?x", "//evil.example/oauth/authorize?x", "/v1/projects",
		"/oauth/authorize/../../x?", "/oauth/authorize?x\r\nSet-Cookie: a=b", "/oauth/authorizex?"} {
		if SafeReturn(bad) != "" {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestPublicAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1111": true,
		"127.0.0.1": false, "10.1.2.3": false, "192.168.1.1": false, "169.254.169.254": false, "::1": false,
		"fc00::1": false, "100.64.1.1": false, "0.0.0.0": false, "::ffff:127.0.0.1": false,
	} {
		if got := publicAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("publicAddr(%s) = %v", addr, got)
		}
	}
}

func TestRandomToken(t *testing.T) {
	a, _ := randomToken(AccessTokenPrefix)
	b, _ := randomToken(AccessTokenPrefix)
	if a == b || len(a) < len(AccessTokenPrefix)+43 {
		t.Errorf("tokens %q %q", a, b)
	}
}
