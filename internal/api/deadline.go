package api

import (
	"errors"
	"io"
	"net/http"
	"os"
	"time"
)

// Request body read deadlines.
//
// http.Server.ReadTimeout would also cut long-lived responses: once a
// request body has been read, net/http keeps a background read on the
// connection to notice disconnects, and a read deadline firing there
// cancels the request context, which would break MCP streams and large
// exports. Instead, BodyReadTimeout sets a read deadline on the connection
// only while the body is being read and clears it as soon as the body hits
// EOF. Requests without a body get no deadline at all. Routes with large
// bodies replace it with the ReadTimeout route option.

// BodyReadTimeout bounds how long a client may take to send a request body,
// counted from the end of the headers. d <= 0 disables it.
func BodyReadTimeout(d time.Duration) Middleware {
	return func(next http.Handler) http.Handler {
		if d <= 0 {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			setBodyReadDeadline(w, r, d)
			next.ServeHTTP(w, r)
		})
	}
}

// ReadTimeout replaces the server-wide body read timeout for one route
// (server.read_timeout) with d; d <= 0 removes the limit.
func ReadTimeout(d time.Duration) RouteOption {
	return func(o *routeOptions) { o.readTimeout = &d }
}

func withReadTimeout(d time.Duration, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setBodyReadDeadline(w, r, d)
		h.ServeHTTP(w, r)
	})
}

// setBodyReadDeadline sets (d > 0) or clears (d <= 0) the read deadline for
// the rest of r's body and arranges for it to be cleared at EOF.
func setBodyReadDeadline(w http.ResponseWriter, r *http.Request, d time.Duration) {
	if r.Body == nil || r.Body == http.NoBody {
		return
	}
	rc := http.NewResponseController(w)
	var deadline time.Time
	if d > 0 {
		deadline = time.Now().Add(d)
	}
	if err := rc.SetReadDeadline(deadline); err != nil {
		return // e.g. HTTP/2 or a test recorder: nothing to protect
	}
	if db, ok := r.Body.(*deadlineBody); ok {
		db.rc = rc
		return
	}
	r.Body = &deadlineBody{ReadCloser: r.Body, rc: rc}
}

// deadlineBody clears the connection's read deadline once the body has
// been read completely, before net/http starts its background read.
type deadlineBody struct {
	io.ReadCloser
	rc   *http.ResponseController
	done bool
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && !b.done && !isTimeout(err) {
		b.done = true
		_ = b.rc.SetReadDeadline(time.Time{})
	}
	return n, err
}

func isTimeout(err error) bool { return errors.Is(err, os.ErrDeadlineExceeded) }

func errReadTimeout() *Error {
	return Errorf(http.StatusRequestTimeout, CodeRequestTimeout, "the request body was not received in time")
}

// IsReadTimeout reports whether err comes from a request body read that hit
// its deadline.
func IsReadTimeout(err error) bool { return isTimeout(err) }
