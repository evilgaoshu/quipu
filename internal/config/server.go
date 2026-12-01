package config

import (
	"errors"
	"fmt"

	"github.com/evilgaoshu/quipu/internal/clientip"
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
