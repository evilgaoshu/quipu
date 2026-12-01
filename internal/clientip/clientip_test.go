package clientip

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func req(peer string, hdr map[string][]string) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = peer
	for k, vs := range hdr {
		for _, v := range vs {
			r.Header.Add(k, v)
		}
	}
	return r
}

func TestResolve(t *testing.T) {
	proxies := []string{"10.0.0.0/8", "127.0.0.1", "::1", "fd00::/8"}
	xff, _ := New(proxies, "")
	fwd, _ := New(proxies, "forwarded")
	real, _ := New(proxies, "x-real-ip")
	none, _ := New(nil, "")
	cases := []struct {
		name string
		r    *Resolver
		peer string
		hdr  map[string][]string
		want string
	}{
		{"no proxies configured: headers ignored", none, "203.0.113.9:5000",
			map[string][]string{"X-Forwarded-For": {"198.51.100.1"}}, "203.0.113.9"},
		{"untrusted peer spoofing XFF", xff, "203.0.113.9:5000",
			map[string][]string{"X-Forwarded-For": {"198.51.100.1"}}, "203.0.113.9"},
		{"untrusted peer spoofing Forwarded", fwd, "203.0.113.9:5000",
			map[string][]string{"Forwarded": {"for=198.51.100.1"}}, "203.0.113.9"},
		{"untrusted peer spoofing X-Real-IP", real, "203.0.113.9:5000",
			map[string][]string{"X-Real-Ip": {"198.51.100.1"}}, "203.0.113.9"},
		{"trusted proxy, one hop", xff, "127.0.0.1:4000",
			map[string][]string{"X-Forwarded-For": {"198.51.100.1"}}, "198.51.100.1"},
		{"client-prepended values are skipped", xff, "127.0.0.1:4000",
			map[string][]string{"X-Forwarded-For": {"1.2.3.4, 198.51.100.1"}}, "198.51.100.1"},
		{"chain of trusted proxies, several header lines", xff, "127.0.0.1:4000",
			map[string][]string{"X-Forwarded-For": {"1.2.3.4, 198.51.100.1", "10.1.2.3"}}, "198.51.100.1"},
		{"all hops trusted: leftmost", xff, "127.0.0.1:4000",
			map[string][]string{"X-Forwarded-For": {"10.9.9.9, 10.1.1.1"}}, "10.9.9.9"},
		{"garbage hop stops at the last trusted address", xff, "127.0.0.1:4000",
			map[string][]string{"X-Forwarded-For": {"198.51.100.1, nonsense, 10.1.1.1"}}, "10.1.1.1"},
		{"trusted proxy without header", xff, "127.0.0.1:4000", nil, "127.0.0.1"},
		{"empty header", xff, "127.0.0.1:4000", map[string][]string{"X-Forwarded-For": {""}}, "127.0.0.1"},
		{"IPv6 hop with port", xff, "[::1]:4000",
			map[string][]string{"X-Forwarded-For": {"[2001:db8::7]:1234"}}, "2001:db8::7"},
		{"IPv4-mapped peer", xff, "[::ffff:10.0.0.5]:4000",
			map[string][]string{"X-Forwarded-For": {"198.51.100.2"}}, "198.51.100.2"},
		{"Forwarded with quoted IPv6 and params", fwd, "10.0.0.1:1",
			map[string][]string{"Forwarded": {`for=1.2.3.4, for="[2001:db8::1]:4711";proto=https;by=10.0.0.1`}}, "2001:db8::1"},
		{"Forwarded skips trusted hops", fwd, "10.0.0.1:1",
			map[string][]string{"Forwarded": {"for=198.51.100.3", "For=10.0.0.2;proto=http"}}, "198.51.100.3"},
		{"Forwarded obfuscated identifier", fwd, "10.0.0.1:1",
			map[string][]string{"Forwarded": {"for=_hidden, for=10.0.0.2"}}, "10.0.0.2"},
		{"Forwarded element without for", fwd, "10.0.0.1:1",
			map[string][]string{"Forwarded": {"for=1.2.3.4, proto=https"}}, "10.0.0.1"},
		{"Forwarded header ignored in XFF mode", xff, "10.0.0.1:1",
			map[string][]string{"Forwarded": {"for=198.51.100.1"}}, "10.0.0.1"},
		{"XFF ignored in Forwarded mode", fwd, "10.0.0.1:1",
			map[string][]string{"X-Forwarded-For": {"198.51.100.1"}}, "10.0.0.1"},
		{"X-Real-IP from trusted proxy", real, "10.0.0.1:1",
			map[string][]string{"X-Real-Ip": {"198.51.100.4"}}, "198.51.100.4"},
		{"peer without port", xff, "203.0.113.5", nil, "203.0.113.5"},
	}
	for _, c := range cases {
		if got := c.r.Resolve(req(c.peer, c.hdr)); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

func TestNewRejectsBadInput(t *testing.T) {
	for _, p := range []string{"10.0.0.0/33", "example.com", "1.2.3"} {
		if _, err := New([]string{p}, ""); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
	if _, err := New(nil, "X-Client-IP"); err == nil {
		t.Error("unsupported header accepted")
	}
}

func TestMiddlewareAndFromRequest(t *testing.T) {
	r, _ := New([]string{"127.0.0.0/8"}, "")
	var got string
	h := r.Middleware(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) { got = FromRequest(req) }))
	h.ServeHTTP(httptest.NewRecorder(), req("127.0.0.1:9", map[string][]string{"X-Forwarded-For": {"198.51.100.8"}}))
	if got != "198.51.100.8" {
		t.Errorf("through middleware: %q", got)
	}
	// Without the middleware: the peer.
	if ip := FromRequest(req("127.0.0.1:9", map[string][]string{"X-Forwarded-For": {"198.51.100.8"}})); ip != "127.0.0.1" {
		t.Errorf("without middleware: %q", ip)
	}
}
