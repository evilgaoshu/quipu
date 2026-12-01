package api

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// QueryInt parses an integer query parameter; missing means def.
func QueryInt(r *http.Request, name string, def int) (int, error) {
	v := strings.TrimSpace(r.URL.Query().Get(name))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		return 0, domain.Invalidf("query parameter %s must be a non-negative integer", name)
	}
	return n, nil
}

// QueryList returns a multi-valued query parameter. Values may be repeated
// (?kind=fact&kind=note) or comma-separated (?kind=fact,note).
func QueryList(r *http.Request, name string) []string {
	var out []string
	for _, v := range r.URL.Query()[name] {
		for _, part := range strings.Split(v, ",") {
			if part = strings.TrimSpace(part); part != "" {
				out = append(out, part)
			}
		}
	}
	return out
}

// DecodeOptionalJSON is DecodeJSON for endpoints whose body may be omitted
// entirely: an empty body leaves v unchanged.
func DecodeOptionalJSON(w http.ResponseWriter, r *http.Request, v any) error {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxBodyBytes))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return Errorf(http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "request body exceeds %d bytes", MaxBodyBytes)
		}
		if isTimeout(err) {
			return errReadTimeout()
		}
		return Errorf(http.StatusBadRequest, CodeInvalidJSON, "read body: %v", err)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return nil
	}
	r2 := r.Clone(r.Context())
	r2.Body = io.NopCloser(bytes.NewReader(body))
	return DecodeJSON(w, r2, v)
}
