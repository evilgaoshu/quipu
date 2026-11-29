package domain

import (
	"time"

	"github.com/oklog/ulid/v2"
)

// NewID returns a new ULID string. ULIDs sort by creation time.
func NewID() string { return ulid.Make().String() }

// Now returns the current UTC time truncated to milliseconds, the precision
// used for stored timestamps.
func Now() time.Time { return time.Now().UTC().Truncate(time.Millisecond) }
