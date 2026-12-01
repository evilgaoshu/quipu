// Package domain holds Quipu's core types, enums, validation and errors.
// It has no dependencies on storage or transport.
package domain

import (
	"errors"
	"fmt"
	"time"
)

// Sentinel error kinds. Use errors.Is to test; the transport layers map them
// to HTTP status codes / MCP tool errors (see internal/api/errors.go).
var (
	ErrNotFound        = errors.New("not found")
	ErrInvalid         = errors.New("invalid argument")
	ErrConflict        = errors.New("conflict")
	ErrForbidden       = errors.New("forbidden")
	ErrUnauthenticated = errors.New("unauthenticated")
	ErrRateLimited     = errors.New("rate limited")
)

// RateLimitError is an ErrRateLimited error that says when to retry.
type RateLimitError struct {
	Msg  string
	Wait time.Duration
}

func (e *RateLimitError) Error() string { return e.Msg }
func (e *RateLimitError) Unwrap() error { return ErrRateLimited }

// RateLimited returns an ErrRateLimited error; retry after wait.
func RateLimited(wait time.Duration, format string, args ...any) error {
	return &RateLimitError{Msg: fmt.Sprintf(format, args...), Wait: wait}
}

// Error is a domain error with a human-readable message and a sentinel kind.
// Field, when set, names the request field the error is about (validation
// errors), so clients can highlight it.
type Error struct {
	Kind  error
	Msg   string
	Field string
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

// InvalidFieldf returns an ErrInvalid error about a request field.
func InvalidFieldf(field, format string, args ...any) error {
	return &Error{Kind: ErrInvalid, Msg: fmt.Sprintf(format, args...), Field: field}
}

// WithField sets the field of a domain error that has none (other errors are
// returned unchanged).
func WithField(err error, field string) error {
	var de *Error
	if errors.As(err, &de) && de.Field == "" {
		return &Error{Kind: de.Kind, Msg: de.Msg, Field: field}
	}
	return err
}

// FieldOf returns the field a domain error is about, or "".
func FieldOf(err error) string {
	var de *Error
	if errors.As(err, &de) {
		return de.Field
	}
	return ""
}

// Conflictf returns an ErrConflict error.
func Conflictf(format string, args ...any) error { return newErr(ErrConflict, format, args...) }

// Forbiddenf returns an ErrForbidden error.
func Forbiddenf(format string, args ...any) error { return newErr(ErrForbidden, format, args...) }

// Unauthenticatedf returns an ErrUnauthenticated error.
func Unauthenticatedf(format string, args ...any) error {
	return newErr(ErrUnauthenticated, format, args...)
}
