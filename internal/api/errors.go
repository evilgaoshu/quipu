package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Error codes used in {"error": {"code": ..., "message": ...}}.
const (
	CodeInvalidArgument  = "invalid_argument"
	CodeInvalidJSON      = "invalid_json"
	CodeUnauthenticated  = "unauthenticated"
	CodeForbidden        = "forbidden"
	CodeNotFound         = "not_found"
	CodeConflict         = "conflict"
	CodeMethodNotAllowed = "method_not_allowed"
	CodePayloadTooLarge  = "payload_too_large"
	CodeRateLimited      = "rate_limited"
	CodeRequestTimeout   = "request_timeout"
	CodeCSRF             = "csrf_failed"
	CodeReauthRequired   = "reauth_required"
	CodeDemoRestricted   = "demo_restricted"
	CodeInternal         = "internal"
)

// Error is an HTTP error with a stable machine-readable code. Field names
// the request field a validation error is about (JSON name, e.g. "content"),
// when known. Methods lists the accepted re-authentication methods on
// reauth_required errors ("password", or "totp" and "recovery_code").
type Error struct {
	Status  int      `json:"-"`
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Field   string   `json:"field,omitempty"`
	Methods []string `json:"methods,omitempty"`
}

func (e *Error) Error() string { return e.Message }

// Errorf builds an *Error.
func Errorf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// DemoRestricted builds the 403 error returned when an operation is disabled
// because the server is running in public demo mode ([demo] enabled = true).
func DemoRestricted(action string) *Error {
	return Errorf(http.StatusForbidden, CodeDemoRestricted, "%s is disabled in demo mode", action)
}

// ErrorBody is the JSON envelope of every error response.
type ErrorBody struct {
	Error *Error `json:"error"`
}

// toAPIError maps any error to an *Error. Unknown errors become 500 with a
// generic message (details are logged, never sent to the client).
func toAPIError(err error) (*Error, bool) {
	var ae *Error
	if errors.As(err, &ae) {
		return ae, false
	}
	if isTimeout(err) {
		return errReadTimeout(), false
	}
	var de *domain.Error
	msg := err.Error()
	if errors.As(err, &de) {
		msg = de.Msg
	}
	switch {
	case errors.Is(err, domain.ErrInvalid):
		return &Error{Status: http.StatusBadRequest, Code: CodeInvalidArgument, Message: msg, Field: domain.FieldOf(err)}, false
	case errors.Is(err, domain.ErrUnauthenticated):
		return &Error{Status: http.StatusUnauthorized, Code: CodeUnauthenticated, Message: msg}, false
	case errors.Is(err, domain.ErrForbidden):
		return &Error{Status: http.StatusForbidden, Code: CodeForbidden, Message: msg}, false
	case errors.Is(err, domain.ErrNotFound):
		return &Error{Status: http.StatusNotFound, Code: CodeNotFound, Message: msg}, false
	case errors.Is(err, domain.ErrConflict):
		return &Error{Status: http.StatusConflict, Code: CodeConflict, Message: msg}, false
	case errors.Is(err, domain.ErrRateLimited):
		return &Error{Status: http.StatusTooManyRequests, Code: CodeRateLimited, Message: err.Error()}, false
	}
	return &Error{Status: http.StatusInternalServerError, Code: CodeInternal, Message: "internal server error"}, true
}

// WriteError writes err as a JSON error response. 5xx errors are logged.
func WriteError(w http.ResponseWriter, r *http.Request, err error) {
	ae, internal := toAPIError(err)
	if internal {
		LoggerFrom(r.Context()).Error("request failed", "err", err)
	}
	var rl *domain.RateLimitError
	if errors.As(err, &rl) && rl.Wait > 0 && w.Header().Get("Retry-After") == "" {
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(rl.Wait.Seconds()))))
	}
	if ae.Status == http.StatusUnauthorized && w.Header().Get("WWW-Authenticate") == "" {
		w.Header().Set("WWW-Authenticate", `Bearer realm="quipu"`)
	}
	WriteJSON(w, ae.Status, ErrorBody{Error: ae})
}

// WriteJSON writes v as JSON with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// MaxBodyBytes bounds JSON request bodies.
const MaxBodyBytes = 1 << 20

// DecodeJSON decodes the request body into v, rejecting unknown fields,
// trailing data and bodies over MaxBodyBytes.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	if ct := r.Header.Get("Content-Type"); ct != "" && !strings.HasPrefix(ct, "application/json") {
		return Errorf(http.StatusUnsupportedMediaType, CodeInvalidJSON, "Content-Type must be application/json")
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var mbe *http.MaxBytesError
		switch {
		case errors.As(err, &mbe):
			return Errorf(http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "request body exceeds %d bytes", MaxBodyBytes)
		case isTimeout(err):
			return errReadTimeout()
		case errors.Is(err, io.EOF):
			return Errorf(http.StatusBadRequest, CodeInvalidJSON, "request body is empty")
		case errors.Is(err, domain.ErrInvalid):
			return err
		default:
			ae := Errorf(http.StatusBadRequest, CodeInvalidJSON, "invalid JSON: %v", err)
			ae.Field = jsonErrorField(err)
			return ae
		}
	}
	if dec.More() {
		return Errorf(http.StatusBadRequest, CodeInvalidJSON, "unexpected data after JSON body")
	}
	return nil
}

// jsonErrorField extracts the offending field from a decoding error.
func jsonErrorField(err error) string {
	var te *json.UnmarshalTypeError
	if errors.As(err, &te) {
		return te.Field
	}
	msg := err.Error()
	if i := strings.Index(msg, "unknown field \""); i >= 0 {
		rest := msg[i+len("unknown field \""):]
		if j := strings.Index(rest, "\""); j >= 0 {
			return rest[:j]
		}
	}
	return ""
}
