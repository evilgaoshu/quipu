// Package domain holds Quipu's core types, enums, validation and errors.
// It has no dependencies on storage or transport.
package domain

import (
	"errors"
	"fmt"
)

// Sentinel error kinds. Use errors.Is to test; the transport layers map them
// to HTTP status codes / MCP tool errors (see internal/api/errors.go).
var (
	ErrNotFound        = errors.New("not found")
	ErrInvalid         = errors.New("invalid argument")
	ErrConflict        = errors.New("conflict")
	ErrForbidden       = errors.New("forbidden")
	ErrUnauthenticated = errors.New("unauthenticated")
)

// Error is a domain error with a human-readable message and a sentinel kind.
type Error struct {
	Kind error
	Msg  string
}

func (e *Error) Error() string { return e.Msg }
func (e *Error) Unwrap() error { return e.Kind }

func newErr(kind error, format string, args ...any) error {
	return &Error{Kind: kind, Msg: fmt.Sprintf(format, args...)}
}

// NotFoundf returns an ErrNotFound error.
func NotFoundf(format string, args ...any) error { return newErr(ErrNotFound, format, args...) }

// Invalidf returns an ErrInvalid error.
func Invalidf(format string, args ...any) error { return newErr(ErrInvalid, format, args...) }

// Conflictf returns an ErrConflict error.
func Conflictf(format string, args ...any) error { return newErr(ErrConflict, format, args...) }

// Forbiddenf returns an ErrForbidden error.
func Forbiddenf(format string, args ...any) error { return newErr(ErrForbidden, format, args...) }

// Unauthenticatedf returns an ErrUnauthenticated error.
func Unauthenticatedf(format string, args ...any) error {
	return newErr(ErrUnauthenticated, format, args...)
}
