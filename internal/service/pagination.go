package service

import (
	"encoding/base64"
	"strings"
	"time"

	"github.com/evilgaoshu/quipu/internal/domain"
	"github.com/evilgaoshu/quipu/internal/store"
)

// Page sizes for list endpoints.
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

func clampPage(n int) int {
	if n <= 0 {
		return DefaultPageSize
	}
	if n > MaxPageSize {
		return MaxPageSize
	}
	return n
}

// encodeCursor builds an opaque keyset cursor from a sort timestamp and id.
func encodeCursor(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(store.FormatTime(t) + "|" + id))
}

func decodeCursor(c string) (time.Time, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, "", domain.Invalidf("invalid cursor")
	}
	ts, id, ok := strings.Cut(string(b), "|")
	if !ok || id == "" {
		return time.Time{}, "", domain.Invalidf("invalid cursor")
	}
	t, err := store.ParseTime(ts)
	if err != nil {
		return time.Time{}, "", domain.Invalidf("invalid cursor")
	}
	return t, id, nil
}
