// Package clientip resolves the address of the client behind a request.
//
// By default the client is the TCP peer: forwarding headers are written by
// whoever sends the request and are ignored. When Quipu runs behind reverse
// proxies, list them in server.trusted_proxies; only when the peer is one of
// them is the forwarding header (server.client_ip_header) read, from right
// to left, skipping further trusted proxies, and the first address that is
// not a trusted proxy is the client. Addresses a client prepends itself are
// therefore never used.
//
// The server resolves the address once per request (Middleware) and stores
// it in the request context; rate limiters and the audit log read it with
// FromRequest.
package clientip

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Supported forwarding headers (server.client_ip_header).
const (
	HeaderXForwardedFor = "X-Forwarded-For"
	HeaderForwarded     = "Forwarded"
	HeaderXRealIP       = "X-Real-IP"
)

// CanonicalHeader returns the canonical name of a supported header, matched
// case-insensitively, or "" when it is not supported.
func CanonicalHeader(name string) string {
	for _, h := range []string{HeaderXForwardedFor, HeaderForwarded, HeaderXRealIP} {
		if strings.EqualFold(strings.TrimSpace(name), h) {
			return h
		}
	}
	return ""
}

// ParsePrefixes parses CIDR prefixes or bare addresses (a single host).
func ParsePrefixes(list []string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if strings.Contains(s, "/") {
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("%q is not a CIDR prefix or IP address", s)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("%q is not a CIDR prefix or IP address", s)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// Resolver derives the client address of requests.
type Resolver struct {
	trusted []netip.Prefix
	header  string
}

// New returns a resolver trusting the given proxies (CIDR prefixes or
// addresses) to set header (one of the Header constants; "" means
// X-Forwarded-For).
func New(trustedProxies []string, header string) (*Resolver, error) {
	ps, err := ParsePrefixes(trustedProxies)
	if err != nil {
		return nil, err
	}
	h := HeaderXForwardedFor
	if header != "" {
		if h = CanonicalHeader(header); h == "" {
			return nil, fmt.Errorf("unsupported client IP header %q", header)
		}
	}
	return &Resolver{trusted: ps, header: h}, nil
}

func (r *Resolver) isTrusted(a netip.Addr) bool {
	a = a.Unmap()
	for _, p := range r.trusted {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Resolve returns the client address of req.
func (r *Resolver) Resolve(req *http.Request) string {
	peer := PeerIP(req)
	if r == nil || len(r.trusted) == 0 {
		return peer
	}
	cur, err := netip.ParseAddr(peer)
	if err != nil || !r.isTrusted(cur) {
		return peer
	}
	var hops []string
	switch r.header {
	case HeaderForwarded:
		hops = forwardedFor(req.Header.Values(HeaderForwarded))
	case HeaderXRealIP:
		if vs := req.Header.Values(HeaderXRealIP); len(vs) > 0 {
			hops = []string{vs[len(vs)-1]}
		}
	default:
		for _, v := range req.Header.Values(HeaderXForwardedFor) {
			for _, h := range strings.Split(v, ",") {
				hops = append(hops, h)
			}
		}
	}
	// Walk from the closest hop outwards. cur is the last trusted address
	// seen: when the chain ends, or a hop cannot be parsed (an obfuscated
	// identifier, "unknown", garbage), the client is attributed to it,
	// which is never an address the client chose.
	for i := len(hops) - 1; i >= 0; i-- {
		a, ok := parseHop(hops[i])
		if !ok {
			break
		}
		cur = a.Unmap()
		if !r.isTrusted(cur) {
			break
		}
	}
	return cur.String()
}

// parseHop parses one X-Forwarded-For element or Forwarded "for" value:
// an address, optionally bracketed and/or with a port.
func parseHop(s string) (netip.Addr, bool) {
	s = strings.Trim(strings.TrimSpace(s), `"`)
	if s == "" {
		return netip.Addr{}, false
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return ap.Addr(), true
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Addr{}, false
	}
	return a, true
}

// forwardedFor extracts the "for" parameter of every element of RFC 7239
// Forwarded header values, in order. An element without "for" yields "" so
// that it stops the walk.
func forwardedFor(values []string) []string {
	var out []string
	for _, v := range values {
		for _, elem := range splitQuoted(v, ',') {
			found := ""
			for _, pair := range splitQuoted(elem, ';') {
				k, val, ok := strings.Cut(strings.TrimSpace(pair), "=")
				if ok && strings.EqualFold(strings.TrimSpace(k), "for") {
					found = strings.TrimSpace(val)
				}
			}
			out = append(out, found)
		}
	}
	return out
}

// splitQuoted splits s at sep outside double-quoted strings.
func splitQuoted(s string, sep byte) []string {
	var (
		out   []string
		start int
		quote bool
	)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && quote:
			i++
		case c == '"':
			quote = !quote
		case c == sep && !quote:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// PeerIP is the TCP peer address of req (without port).
func PeerIP(req *http.Request) string {
	host, _, err := net.SplitHostPort(req.RemoteAddr)
	if err != nil {
		return req.RemoteAddr
	}
	return host
}

type ctxKey struct{}

// WithIP returns ctx carrying the resolved client address.
func WithIP(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, ctxKey{}, ip)
}

// FromRequest returns the client address resolved by Middleware, or the TCP
// peer address when the request did not pass through it (tests).
func FromRequest(req *http.Request) string {
	if ip, ok := req.Context().Value(ctxKey{}).(string); ok && ip != "" {
		return ip
	}
	return PeerIP(req)
}

// Middleware resolves the client address of every request and stores it in
// the request context.
func (r *Resolver) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		next.ServeHTTP(w, req.WithContext(WithIP(req.Context(), r.Resolve(req))))
	})
}
