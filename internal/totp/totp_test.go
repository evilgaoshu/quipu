package totp

import (
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"hash"
	"strings"
	"testing"
	"time"
)

// RFC 6238 Appendix B test vectors (8 digits, T0 = 0, X = 30).
func TestRFC6238Vectors(t *testing.T) {
	seed20 := []byte("12345678901234567890")
	seed32 := []byte("12345678901234567890123456789012")
	seed64 := []byte("1234567890123456789012345678901234567890123456789012345678901234")
	algs := []struct {
		name string
		h    func() hash.Hash
		seed []byte
	}{{"SHA1", sha1.New, seed20}, {"SHA256", sha256.New, seed32}, {"SHA512", sha512.New, seed64}}
	vectors := []struct {
		unix int64
		want [3]string
	}{
		{59, [3]string{"94287082", "46119246", "90693936"}},
		{1111111109, [3]string{"07081804", "68084774", "25091201"}},
		{1111111111, [3]string{"14050471", "67062674", "99943326"}},
		{1234567890, [3]string{"89005924", "91819424", "93441116"}},
		{2000000000, [3]string{"69279037", "90698825", "38618901"}},
		{20000000000, [3]string{"65353130", "77737706", "47863826"}},
	}
	for _, v := range vectors {
		for i, a := range algs {
			got := HOTP(a.h, a.seed, uint64(Step(time.Unix(v.unix, 0))), 8)
			if got != v.want[i] {
				t.Errorf("%s t=%d: got %s want %s", a.name, v.unix, got, v.want[i])
			}
		}
	}
}

// RFC 4226 Appendix D: HOTP values for counters 0..9 (6 digits).
func TestRFC4226Vectors(t *testing.T) {
	want := []string{"755224", "287082", "359152", "969429", "338314", "254676", "287922", "162583", "399871", "520489"}
	for i, w := range want {
		if got := HOTP(sha1.New, []byte("12345678901234567890"), uint64(i), 6); got != w {
			t.Errorf("counter %d: got %s want %s", i, got, w)
		}
	}
}

func TestMatchWindowAndReplay(t *testing.T) {
	secret := []byte("12345678901234567890")
	now := time.Unix(1111111111, 0)
	cur := Step(now)
	for _, d := range []int64{-1, 0, 1} {
		code := Code(secret, cur+d)
		step, ok := Match(secret, code, now, 0)
		if !ok || step != cur+d {
			t.Errorf("offset %d: ok=%v step=%d", d, ok, step)
		}
		// Already used: a code for a step at or before `after` is refused.
		if _, ok := Match(secret, code, now, cur+d); ok {
			t.Errorf("offset %d: replay accepted", d)
		}
	}
	for _, d := range []int64{-3, -2, 2, 3} {
		if _, ok := Match(secret, Code(secret, cur+d), now, 0); ok {
			t.Errorf("offset %d accepted outside the window", d)
		}
	}
	if _, ok := Match(secret, "12345", now, 0); ok {
		t.Error("short code accepted")
	}
	if _, ok := Match(secret, "abcdef", now, 0); ok {
		t.Error("non-numeric code accepted")
	}
	// Spaces and dashes are ignored.
	c := Code(secret, cur)
	if _, ok := Match(secret, c[:3]+" "+c[3:], now, 0); !ok {
		t.Error("spaced code refused")
	}
}

func TestSecretAndURI(t *testing.T) {
	s, err := NewSecret()
	if err != nil || len(s) != SecretSize {
		t.Fatal(err, len(s))
	}
	enc := EncodeSecret(s)
	if strings.Contains(enc, "=") {
		t.Errorf("padded: %s", enc)
	}
	back, err := DecodeSecret(strings.ToLower(enc[:4]) + " " + enc[4:])
	if err != nil || string(back) != string(s) {
		t.Fatalf("round trip: %v", err)
	}
	u := URI("Quipu (example.com)", "alice", s)
	if got := URI("a:b", "x", s); !strings.HasPrefix(got, "otpauth://totp/a%20b:x?") {
		t.Errorf("colon in issuer: %s", got)
	}
	if !strings.HasPrefix(u, "otpauth://totp/Quipu%20%28example.com%29:alice?") ||
		!strings.Contains(u, "secret="+enc) || !strings.Contains(u, "issuer=Quipu%20%28example.com%29") ||
		!strings.Contains(u, "digits=6") || !strings.Contains(u, "period=30") {
		t.Errorf("uri: %s", u)
	}
}
