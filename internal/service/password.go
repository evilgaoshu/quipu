package service

import (
	"bufio"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"fmt"
	"runtime"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"

	"github.com/evilgaoshu/quipu/internal/domain"
)

// Password rules.
const (
	MinPasswordLen = 8   // characters
	MaxPasswordLen = 256 // characters; bounds hashing cost
)

// argon2id parameters: OWASP's recommended m=19 MiB, t=2, p=1. They are
// encoded in every hash, so they can be raised later without invalidating
// existing hashes.
var argonParams = struct {
	memory  uint32 // KiB
	time    uint32
	threads uint8
	keyLen  uint32
	saltLen int
}{memory: 19 * 1024, time: 2, threads: 1, keyLen: 32, saltLen: 16}

// hashSlots bounds concurrent argon2 computations. Each one allocates
// argonParams.memory (19 MiB), and password checks are reachable without
// authentication (login, invitation signup, the OAuth sign-in page), so a
// burst of requests must queue instead of exhausting memory.
var hashSlots = make(chan struct{}, max(2, min(8, runtime.GOMAXPROCS(0))))

// argonKey is argon2.IDKey limited by hashSlots.
func argonKey(pw, salt []byte, time, memory uint32, threads uint8, keyLen uint32) []byte {
	hashSlots <- struct{}{}
	defer func() { <-hashSlots }()
	return argon2.IDKey(pw, salt, time, memory, threads, keyLen)
}

//go:embed common_passwords.txt
var commonPasswordsTxt string

// commonPasswords is the set of well-known passwords that are refused.
var commonPasswords = sync.OnceValue(func() map[string]bool {
	m := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(commonPasswordsTxt))
	for sc.Scan() {
		if l := strings.TrimSpace(sc.Text()); l != "" && !strings.HasPrefix(l, "#") {
			m[strings.ToLower(l)] = true
		}
	}
	return m
})

// ValidatePassword checks the password policy: 8–256 characters, not blank,
// and not one of the most common passwords.
func ValidatePassword(pw string) error {
	n := utf8.RuneCountInString(pw)
	switch {
	case !utf8.ValidString(pw):
		return domain.InvalidFieldf("password", "password must be valid UTF-8")
	case n < MinPasswordLen:
		return domain.InvalidFieldf("password", "password must be at least %d characters", MinPasswordLen)
	case n > MaxPasswordLen:
		return domain.InvalidFieldf("password", "password must be at most %d characters", MaxPasswordLen)
	case strings.TrimSpace(pw) == "":
		return domain.InvalidFieldf("password", "password must not be blank")
	case commonPasswords()[strings.ToLower(strings.TrimSpace(pw))]:
		return domain.InvalidFieldf("password", "this password is too common; choose another")
	}
	return nil
}

// ValidatePasswordFor checks the password policy for a user: in addition to
// ValidatePassword, the password must not be the username (in any case,
// forwards or backwards).
func ValidatePasswordFor(username, pw string) error {
	if err := ValidatePassword(pw); err != nil {
		return err
	}
	u := strings.ToLower(strings.TrimSpace(username))
	p := strings.ToLower(strings.TrimSpace(pw))
	if u != "" && (p == u || p == reverse(u)) {
		return domain.InvalidFieldf("password", "password must not be the username")
	}
	return nil
}

func reverse(s string) string {
	r := []rune(s)
	for i, j := 0, len(r)-1; i < j; i, j = i+1, j-1 {
		r[i], r[j] = r[j], r[i]
	}
	return string(r)
}

// HashPassword returns an argon2id hash in PHC string format
// (argon2id, v=19, m=<KiB>,t=<iterations>,p=<threads>, base64 salt, base64 key,
// separated by "$").
func HashPassword(pw string) (string, error) {
	salt := make([]byte, argonParams.saltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	p := argonParams
	key := argonKey([]byte(pw), salt, p.time, p.memory, p.threads, p.keyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version, p.memory, p.time, p.threads,
		b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword reports whether pw matches a hash made by HashPassword.
// Malformed hashes never match.
func VerifyPassword(hash, pw string) bool {
	parts := strings.Split(hash, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var (
		memory, iters uint32
		threads       uint8
	)
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iters, &threads); err != nil ||
		memory < 8 || memory > 1<<21 || iters == 0 || iters > 16 || threads == 0 {
		return false
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil || len(salt) < 8 {
		return false
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil || len(want) < 16 || len(want) > 64 {
		return false
	}
	got := argonKey([]byte(pw), salt, iters, memory, threads, uint32(len(want)))
	return subtle.ConstantTimeCompare(got, want) == 1
}

// dummyHash is verified against when the user does not exist or has no
// password, so that a failed login takes about as long either way. It is
// computed lazily: most commands (hooks in particular) never log anyone in.
var dummyHash = sync.OnceValue(func() string {
	h, err := HashPassword("quipu-timing-equaliser")
	if err != nil {
		return ""
	}
	return h
})
