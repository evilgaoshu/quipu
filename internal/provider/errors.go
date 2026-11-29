package provider

import (
	"errors"
	"fmt"
	"net/http"
)

// ErrorKind classifies provider failures.
type ErrorKind string

// Error kinds.
const (
	ErrAuth            ErrorKind = "auth"             // 401 / 403: bad or missing API key
	ErrRateLimited     ErrorKind = "rate_limited"     // 429
	ErrServer          ErrorKind = "server"           // 5xx
	ErrBadRequest      ErrorKind = "bad_request"      // other 4xx (unknown model, content filter, ...)
	ErrTimeout         ErrorKind = "timeout"          // per-attempt timeout
	ErrNetwork         ErrorKind = "network"          // connection refused, DNS, reset, ...
	ErrInvalidResponse ErrorKind = "invalid_response" // unparseable or unexpected body
	ErrTruncated       ErrorKind = "truncated"        // output hit max_tokens before any content
	ErrConfig          ErrorKind = "config"           // misconfiguration detected client-side
)

// Error is a classified provider failure. Messages never contain API keys.
type Error struct {
	Kind     ErrorKind
	Provider string
	Status   int // HTTP status, 0 if none
	Message  string
	Attempts int
	Err      error
}

func (e *Error) Error() string {
	s := fmt.Sprintf("%s provider: %s", e.Provider, e.Kind)
	if e.Status != 0 {
		s += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Message != "" {
		s += ": " + e.Message
	}
	if e.Attempts > 1 {
		s += fmt.Sprintf(" after %d attempts", e.Attempts)
	}
	return s
}

func (e *Error) Unwrap() error { return e.Err }

// Retryable reports whether retrying the same request may succeed.
func (e *Error) Retryable() bool {
	switch e.Kind {
	case ErrRateLimited, ErrServer, ErrTimeout, ErrNetwork:
		return true
	}
	return false
}

// IsRetryable reports whether err is a retryable provider error. Unknown
// errors are treated as retryable (transient until proven otherwise).
func IsRetryable(err error) bool {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Retryable()
	}
	return true
}

// KindOf returns the error kind, or "" for non-provider errors.
func KindOf(err error) ErrorKind {
	var pe *Error
	if errors.As(err, &pe) {
		return pe.Kind
	}
	return ""
}

func kindForStatus(status int) ErrorKind {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return ErrAuth
	case status == http.StatusTooManyRequests:
		return ErrRateLimited
	case status == http.StatusRequestTimeout:
		return ErrTimeout
	case status >= 500:
		return ErrServer
	default:
		return ErrBadRequest
	}
}
