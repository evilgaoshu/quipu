package provider

import (
	"net/http"
	"testing"
)

func TestSameHostRedirect(t *testing.T) {
	mk := func(raw string) *http.Request {
		r, err := http.NewRequest(http.MethodPost, raw, nil)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	via := []*http.Request{mk("https://gw.example/v1beta/models/m:generateContent")}
	for _, c := range []struct {
		to string
		ok bool
	}{
		{"https://gw.example/other/path", true},
		{"https://GW.example/v1beta/x", true},
		{"https://evil.example/collect", false},
		{"http://gw.example/v1beta/x", false},
		{"https://gw.example:8443/x", false},
	} {
		err := sameHostRedirect(mk(c.to), via)
		if (err == nil) != c.ok {
			t.Errorf("redirect to %s: err = %v, want ok=%v", c.to, err, c.ok)
		}
	}
	if newHTTPClient().CheckRedirect == nil {
		t.Error("provider HTTP client must restrict redirects")
	}
}

func TestJoinURL(t *testing.T) {
	for _, c := range []struct{ base, path, want string }{
		{"https://api.openai.com", "/v1/embeddings", "https://api.openai.com/v1/embeddings"},
		{"https://api.openai.com/", "/v1/embeddings", "https://api.openai.com/v1/embeddings"},
		{"https://api.openai.com/v1", "/v1/embeddings", "https://api.openai.com/v1/embeddings"},
		{"https://api.openai.com/v1/", "/v1/chat/completions", "https://api.openai.com/v1/chat/completions"},
		{"https://gw.example/openai/v1", "/v1/embeddings", "https://gw.example/openai/v1/embeddings"},
		{"https://generativelanguage.googleapis.com/v1beta", "/v1beta/models/m:generateContent", "https://generativelanguage.googleapis.com/v1beta/models/m:generateContent"},
		{"https://gw.example/v1", "/v1beta/models/m:generateContent", "https://gw.example/v1/v1beta/models/m:generateContent"},
		{"https://gw.example/prefix", "/v1/embeddings", "https://gw.example/prefix/v1/embeddings"},
	} {
		if got := joinURL(c.base, c.path); got != c.want {
			t.Errorf("joinURL(%q, %q) = %q, want %q", c.base, c.path, got, c.want)
		}
	}
}
