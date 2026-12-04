package config

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"strings"

	"github.com/evilgaoshu/quipu/internal/clientip"
)

var (
	loopbackV4Prefix = netip.MustParsePrefix("127.0.0.0/8")
	loopbackV6Addr   = netip.MustParseAddr("::1")
)

func (s ServerConfig) validate() error {
	var errs []error
	if _, err := clientip.ParsePrefixes(s.TrustedProxies); err != nil {
		errs = append(errs, fmt.Errorf("server.trusted_proxies: %w", err))
	}
	if s.ClientIPHeader != "" && clientip.CanonicalHeader(s.ClientIPHeader) == "" {
		errs = append(errs, fmt.Errorf("server.client_ip_header %q: want X-Forwarded-For, Forwarded or X-Real-IP", s.ClientIPHeader))
	}
	if s.ReadTimeout < 0 || s.ImportReadTimeout < 0 {
		errs = append(errs, errors.New("server.read_timeout and server.import_read_timeout must be >= 0 (0 disables them)"))
	}
	return errors.Join(errs...)
}

// IsLoopbackHost reports whether host (a hostname or IP literal without port,
// optionally bracketed for IPv6) refers strictly to loopback (127.0.0.0/8,
// ::1, or localhost).
func IsLoopbackHost(host string) bool {
	host = strings.TrimSpace(host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || addr.Zone() != "" {
		return false
	}
	return addr.Unmap().IsLoopback()
}

// IsLoopbackListen reports whether listen (host:port) binds exclusively to a
// loopback host (127.0.0.0/8, ::1, or localhost). Empty or wildcard hosts
// (e.g. ":7737", "0.0.0.0:7737", "[::]:7737") return false.
func IsLoopbackListen(listen string) bool {
	listen = strings.TrimSpace(listen)
	if listen == "" {
		return false
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil || host == "" {
		return false
	}
	return IsLoopbackHost(host)
}

// IsLoopbackHostHeader reports whether an HTTP Host header value (host or
// host:port) names a loopback host.
func IsLoopbackHostHeader(hostHeader string) bool {
	h := strings.TrimSpace(hostHeader)
	if h == "" {
		return false
	}
	if host, port, err := net.SplitHostPort(h); err == nil {
		if host == "" || port == "" {
			return false
		}
		for i := 0; i < len(port); i++ {
			if port[i] < '0' || port[i] > '9' {
				return false
			}
		}
		return IsLoopbackHost(host)
	}
	return IsLoopbackHost(h)
}

// IsRemotePublicURL reports whether raw (server.public_url) is set to a
// non-loopback or unparseable URL, indicating external or reverse-proxied access.
func IsRemotePublicURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return true
	}
	return !IsLoopbackHost(u.Hostname())
}

// ListenIsLoopback reports whether s.Listen binds exclusively to loopback.
func (s ServerConfig) ListenIsLoopback() bool {
	return IsLoopbackListen(s.Listen)
}

// TrustedProxyContains reports whether rawIP matches any entry in s.TrustedProxies.
func (s ServerConfig) TrustedProxyContains(rawIP string) bool {
	if len(s.TrustedProxies) == 0 {
		return false
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(rawIP))
	if err != nil || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	prefixes, err := clientip.ParsePrefixes(s.TrustedProxies)
	if err != nil {
		return true // fail closed if misconfigured
	}
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// TrustedProxyMatchesLoopback reports whether any entry in s.TrustedProxies
// covers a loopback address (indicating a reverse proxy on the same host).
func (s ServerConfig) TrustedProxyMatchesLoopback() bool {
	if len(s.TrustedProxies) == 0 {
		return false
	}
	prefixes, err := clientip.ParsePrefixes(s.TrustedProxies)
	if err != nil {
		return true // fail closed if misconfigured
	}
	for _, p := range prefixes {
		if p.Overlaps(loopbackV4Prefix) || p.Contains(loopbackV6Addr) {
			return true
		}
	}
	return false
}
