package provider

import "testing"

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
