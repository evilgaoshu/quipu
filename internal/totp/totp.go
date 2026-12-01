// Package totp implements time-based one-time passwords (RFC 6238, on top of
// HOTP, RFC 4226) and the otpauth:// key URI understood by authenticator
// apps. Quipu uses the defaults every authenticator supports: HMAC-SHA-1,
// 6 digits, 30-second steps, and accepts the previous and next step to allow
// for clock drift.
package totp

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 default; HMAC-SHA-1 is not affected by SHA-1 collisions
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"hash"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Parameters of the codes Quipu issues.
const (
	Digits     = 6
	Period     = 30 // seconds
	Skew       = 1  // steps accepted before and after the current one
	SecretSize = 20 // bytes (160 bits, the HMAC-SHA-1 block-size recommendation of RFC 4226)
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewSecret returns a random secret of SecretSize bytes.
func NewSecret() ([]byte, error) {
	b := make([]byte, SecretSize)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	return b, nil
}

// EncodeSecret returns the secret in unpadded base32, the form typed into an
// authenticator app.
func EncodeSecret(secret []byte) string { return b32.EncodeToString(secret) }

// DecodeSecret parses an (optionally padded, case-insensitive, spaced)
// base32 secret.
func DecodeSecret(s string) ([]byte, error) {
	s = strings.ToUpper(strings.NewReplacer(" ", "", "-", "", "=", "").Replace(s))
	return b32.DecodeString(s)
}

// HOTP returns the RFC 4226 one-time password for counter, with the given
// HMAC hash and number of digits (6–9).
func HOTP(h func() hash.Hash, secret []byte, counter uint64, digits int) string {
	mac := hmac.New(h, secret)
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	mac.Write(msg[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	mod := uint32(1)
	for range digits {
		mod *= 10
	}
	s := strconv.FormatUint(uint64(bin%mod), 10)
	return strings.Repeat("0", digits-len(s)) + s
}

// Step returns the time step containing t.
func Step(t time.Time) int64 { return t.Unix() / Period }

// Code returns the code of a time step with Quipu's parameters.
func Code(secret []byte, step int64) string {
	return HOTP(sha1.New, secret, uint64(step), Digits)
}

// Normalize strips spaces and dashes from a typed code.
func Normalize(code string) string {
	return strings.NewReplacer(" ", "", "-", "", "\t", "").Replace(strings.TrimSpace(code))
}

// LooksLikeCode reports whether s (after Normalize) has the shape of a TOTP
// code (Digits decimal digits).
func LooksLikeCode(s string) bool {
	s = Normalize(s)
	if len(s) != Digits {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

// Match checks code against the steps around now (±Skew) that are later than
// after (the last step already used, for replay protection; 0 for none). It
// returns the matching step. All candidate steps are compared, in constant
// time, so the timing does not reveal which one matched.
func Match(secret []byte, code string, now time.Time, after int64) (int64, bool) {
	code = Normalize(code)
	if !LooksLikeCode(code) {
		return 0, false
	}
	cur := Step(now)
	var found int64
	ok := 0
	for s := cur - Skew; s <= cur+Skew; s++ {
		eq := subtle.ConstantTimeCompare([]byte(Code(secret, s)), []byte(code))
		if eq == 1 && s > after && ok == 0 {
			found, ok = s, 1
		}
	}
	return found, ok == 1
}

// URI returns the otpauth://totp key URI (Google Authenticator key URI
// format) for an account, as encoded in the enrolment QR code. Colons are
// removed from the issuer (they separate issuer and account in the label).
func URI(issuer, account string, secret []byte) string {
	issuer = strings.TrimSpace(strings.ReplaceAll(issuer, ":", " "))
	esc := func(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }
	return "otpauth://totp/" + esc(issuer) + ":" + esc(account) +
		"?secret=" + EncodeSecret(secret) + "&issuer=" + esc(issuer) +
		"&algorithm=SHA1&digits=" + strconv.Itoa(Digits) + "&period=" + strconv.Itoa(Period)
}
