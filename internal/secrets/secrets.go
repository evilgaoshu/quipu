// Package secrets finds credentials in text and redacts them.
//
// Quipu stores and forwards text written by agents and people: memory
// content, source excerpts, session transcripts sent to the LLM for
// extraction. Every one of those paths runs the text through Redact before it
// is stored or sent, so a key pasted into a session never ends up in the
// memory store, in an injected context, or at the LLM provider.
//
// Matches are replaced with "[REDACTED:<type>]" (for example
// "[REDACTED:aws_access_key]"), and the types found are reported so callers
// can flag the memory or warn the writer. Rules are deliberately specific:
// provider key formats, private key blocks, JWTs, credentials in URLs and
// "password=..." style assignments, plus a conservative high-entropy check
// that leaves hex digests, UUIDs, paths and identifiers alone.
package secrets

import (
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// Marker prefix of a redaction; the full form is "[REDACTED:<type>]".
const markerPrefix = "[REDACTED:"

// Marker returns the replacement text for a secret of the given type.
func Marker(typ string) string { return markerPrefix + typ + "]" }

// Finding is one detected secret.
type Finding struct {
	Type  string `json:"type"`
	Start int    `json:"start"` // byte offsets of the redacted span
	End   int    `json:"end"`
}

// rule is one detector. When group > 0 only that submatch is redacted (the
// key name in "password=..." stays readable).
type rule struct {
	typ   string
	re    *regexp.Regexp
	group int
	// keep, when set, vetoes a match (placeholders, type names, ...).
	// password_assignment has its own check (assignmentLooksSecret).
	keep func(value string) bool
}

// Rules are applied in order; earlier rules win overlapping matches of the
// same length, so specific formats come before generic ones.
var rules = []rule{
	{typ: "private_key", re: regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----(?:[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY(?: BLOCK)?-----|(?:\s*[A-Za-z0-9+/=]{16,})*)`)},
	{typ: "anthropic_key", re: regexp.MustCompile(`\bsk-ant-[A-Za-z0-9_\-]{20,}`)},
	{typ: "stripe_key", re: regexp.MustCompile(`\b(?:sk|rk)_(?:live|test)_[A-Za-z0-9]{16,}\b`)},
	{typ: "openai_key", re: regexp.MustCompile(`\bsk-(?:proj-|svcacct-|admin-)?[A-Za-z0-9_\-]{20,}`)},
	{typ: "github_token", re: regexp.MustCompile(`\b(?:gh[pousr]_[A-Za-z0-9]{36,}|github_pat_[A-Za-z0-9_]{22,})\b`)},
	{typ: "aws_access_key", re: regexp.MustCompile(`\b(?:AKIA|ASIA|ABIA|ACCA)[A-Z0-9]{16}\b`)},
	{typ: "aws_secret_key", re: regexp.MustCompile(`(?i)\baws_?secret_?(?:access_?)?key["']?\s*(?:[:=]|=>)\s*["']?([A-Za-z0-9/+=]{40})\b`), group: 1},
	{typ: "google_api_key", re: regexp.MustCompile(`\bAIza[0-9A-Za-z_\-]{35}`)},
	{typ: "slack_token", re: regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`)},
	{typ: "slack_webhook", re: regexp.MustCompile(`https://hooks\.slack\.com/services/[A-Za-z0-9_/\-]+`)},
	{typ: "quipu_api_key", re: regexp.MustCompile(`\bqp_[A-Za-z0-9]{30,}\b`)},
	// OAuth access/refresh tokens, authorization codes and client secrets.
	{typ: "quipu_oauth_token", re: regexp.MustCompile(`\bqp[acrs]_[A-Za-z0-9]{30,}\b`)},
	{typ: "jwt", re: regexp.MustCompile(`\beyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}`)},
	// scheme://user:password@host -> only the password is replaced.
	{typ: "url_password", re: regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9+.\-]*://[^\s:/@"'<>]+:([^\s@/"'<>]+)@`), group: 1, keep: isPlaceholder},
	{typ: "bearer_token", re: regexp.MustCompile(`(?i)\bbearer\s+([A-Za-z0-9\-._~+/]{16,}=*)`), group: 1, keep: isPlaceholder},
	// --password xyz, --token=xyz
	{typ: "password_flag", re: regexp.MustCompile(`(?i)(?:^|\s)--?(?:password|passwd|token|api-key|apikey|secret|client-secret)(?:=|\s+)["']?([^\s"']{4,})`), group: 1, keep: keepAssignment},
	// password = "...", "api_key": "...", DB_PASSWORD=..., token: ...
	{typ: "password_assignment", re: regexp.MustCompile(`(?i)\b[A-Za-z0-9_.\-]*(?:password|passwd|pwd|secret|token|api[_\-]?key|access[_\-]?key|auth[_\-]?key|private[_\-]?key|credentials?)["']?\s*(?:[:=]|=>)\s*(?:"([^"\n]{1,200})"|'([^'\n]{1,200})'|([^\s"'` + "`" + `,;]{4,}))`)},
}

// Redact returns s with every detected secret replaced by its marker, and
// the distinct types found (sorted). Text without secrets is returned
// unchanged with a nil slice.
func Redact(s string) (string, []string) {
	fs := Scan(s)
	if len(fs) == 0 {
		return s, nil
	}
	var b strings.Builder
	b.Grow(len(s))
	prev := 0
	for _, f := range fs {
		b.WriteString(s[prev:f.Start])
		b.WriteString(Marker(f.Type))
		prev = f.End
	}
	b.WriteString(s[prev:])
	return b.String(), Types(fs)
}

// RedactAll redacts several texts and returns the union of types found.
func RedactAll(texts ...*string) []string {
	seen := map[string]bool{}
	for _, t := range texts {
		if t == nil {
			continue
		}
		var types []string
		*t, types = Redact(*t)
		for _, typ := range types {
			seen[typ] = true
		}
	}
	return sortedKeys(seen)
}

// Contains reports whether s contains a detectable secret.
func Contains(s string) bool { return len(Scan(s)) > 0 }

// Types returns the distinct, sorted types of findings.
func Types(fs []Finding) []string {
	seen := map[string]bool{}
	for _, f := range fs {
		seen[f.Type] = true
	}
	return sortedKeys(seen)
}

func sortedKeys(m map[string]bool) []string {
	if len(m) == 0 {
		return nil
	}
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Scan returns the non-overlapping secrets in s, in order.
func Scan(s string) []Finding {
	if s == "" {
		return nil
	}
	var cands []Finding
	for _, r := range rules {
		for _, m := range r.re.FindAllStringSubmatchIndex(s, -1) {
			start, end := m[0], m[1]
			quoted := false
			switch {
			case r.typ == "password_assignment":
				// Groups: 1 double-quoted, 2 single-quoted, 3 bare value.
				start = -1
				for g := 1; g <= 3; g++ {
					if m[2*g] >= 0 {
						start, end, quoted = m[2*g], m[2*g+1], g < 3
						break
					}
				}
				if start < 0 {
					continue
				}
			case r.group > 0:
				gi := 2 * r.group
				if m[gi] < 0 {
					continue
				}
				start, end = m[gi], m[gi+1]
			}
			if start >= end {
				continue
			}
			val := s[start:end]
			if r.typ == "password_assignment" {
				if !assignmentLooksSecret(s[m[0]:start], val, quoted) {
					continue
				}
			} else if r.keep != nil && r.keep(val) {
				continue
			}
			if insideMarker(s, start) {
				continue
			}
			cands = append(cands, Finding{Type: r.typ, Start: start, End: end})
		}
	}
	// The entropy check only fills gaps: a token overlapping a specific
	// match is that match's business.
	for _, h := range highEntropy(s) {
		overlaps := false
		for _, c := range cands {
			if h.Start < c.End && c.Start < h.End {
				overlaps = true
				break
			}
		}
		if !overlaps {
			cands = append(cands, h)
		}
	}
	if len(cands) == 0 {
		return nil
	}
	// Resolve overlaps: earliest start first, then longest, then rule order
	// (stable sort keeps rule order for identical spans).
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].Start != cands[j].Start {
			return cands[i].Start < cands[j].Start
		}
		return cands[i].End-cands[i].Start > cands[j].End-cands[j].Start
	})
	out := cands[:0:0]
	lastEnd := -1
	for _, c := range cands {
		if c.Start < lastEnd {
			continue
		}
		out = append(out, c)
		lastEnd = c.End
	}
	return out
}

// insideMarker reports whether position i is inside an existing
// "[REDACTED:...]" marker (text that was already redacted).
func insideMarker(s string, i int) bool {
	open := strings.LastIndex(s[:i], markerPrefix)
	if open < 0 {
		return false
	}
	close := strings.IndexByte(s[open:], ']')
	return close >= 0 && open+close >= i
}

// placeholderWords are values that name a type or a placeholder rather than
// being a secret.
var placeholderWords = map[string]bool{
	"string": true, "str": true, "number": true, "int": true, "integer": true, "bool": true, "boolean": true,
	"any": true, "none": true, "null": true, "nil": true, "undefined": true, "true": true, "false": true,
	"required": true, "optional": true, "empty": true, "unset": true, "redacted": true, "changeme": false,
	"example": true, "placeholder": true, "your_password": true, "your_token": true, "your_api_key": true,
	"password": true, "secret": true, "token": true, "xxxx": true, "xxxxx": true, "xxxxxx": true, "****": true,
	"bytes": true, "char": true, "text": true, "varchar": true, "uuid": true, "env": true, "os.getenv": true,
}

// isPlaceholder reports values that are references or placeholders, not
// literal secrets: ${VAR}, $VAR, <token>, {{ .x }}, %s, ***, xxx, ...
func isPlaceholder(v string) bool {
	v = strings.Trim(v, `"'`)
	lv := strings.ToLower(v)
	if placeholderWords[lv] {
		return true
	}
	switch {
	case v == "":
		return true
	case strings.HasPrefix(v, "$"), strings.HasPrefix(v, "{"), strings.HasPrefix(v, "<"),
		strings.HasPrefix(v, "%"), strings.HasPrefix(v, "("), strings.HasPrefix(v, "["),
		strings.HasPrefix(v, "*"):
		return true
	case strings.HasPrefix(lv, "process.env"), strings.HasPrefix(lv, "os.environ"), strings.HasPrefix(lv, "os.getenv"),
		strings.HasPrefix(lv, "env("), strings.HasPrefix(lv, "env."), strings.HasPrefix(lv, "secrets."),
		strings.HasPrefix(lv, "vault:"), strings.HasPrefix(lv, "op://"):
		return true
	}
	if strings.Trim(lv, "x*.-_") == "" {
		return true // xxxx, ****, ....
	}
	return false
}

func keepAssignment(v string) bool { return isPlaceholder(v) }

// assignmentLooksSecret decides whether the value of a "key = value"
// assignment whose key names a secret is itself secret. Quoted values are
// literals; unquoted ones must look like data rather than a type annotation,
// a variable reference or prose ("token: string", "password = cfg.Password",
// "the token: expired").
func assignmentLooksSecret(prefix, v string, quoted bool) bool {
	if isPlaceholder(v) {
		return false
	}
	if quoted {
		return len(v) >= 4
	}
	// Key spelled like an environment variable (DB_PASSWORD=hunter2): literal.
	key := strings.TrimRight(prefix, " \t\"':=>")
	if i := strings.LastIndexAny(key, " \t\n\"'(,;{"); i >= 0 {
		key = key[i+1:]
	}
	if key != "" && key == strings.ToUpper(key) && strings.ContainsAny(key, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") {
		return true
	}
	hasDigit, hasSymbol, hasDot := false, false, false
	for _, r := range v {
		switch {
		case unicode.IsDigit(r):
			hasDigit = true
		case r == '.':
			hasDot = true
		case !unicode.IsLetter(r) && r != '_':
			hasSymbol = true
		}
	}
	// a.b.c with letters only is a field reference (cfg.Password).
	if hasDot && !hasDigit && !hasSymbol {
		return false
	}
	// Call expressions: getToken(), os.Getenv("X") were cut at the quote.
	if strings.HasSuffix(v, "(") || strings.Contains(v, "()") {
		return false
	}
	return hasDigit || hasSymbol || len(v) >= 12
}

// ---- high entropy ----

// minEntropyLen is the shortest token the entropy check considers.
const minEntropyLen = 32

var entropyToken = regexp.MustCompile(`[A-Za-z0-9+/_\-]{32,}={0,2}`)

// highEntropy finds long random-looking tokens that no specific rule
// caught. It is conservative on purpose: hex strings (git SHAs, digests),
// UUIDs, paths, identifiers and words joined by separators are left alone.
func highEntropy(s string) []Finding {
	var out []Finding
	for _, m := range entropyToken.FindAllStringIndex(s, -1) {
		tok := strings.TrimRight(s[m[0]:m[1]], "=")
		if len(tok) < minEntropyLen || !looksRandom(tok) {
			continue
		}
		// Do not cut a token out of a larger word (e.g. a URL path segment
		// glued to other characters).
		out = append(out, Finding{Type: "high_entropy", Start: m[0], End: m[1]})
	}
	return out
}

func looksRandom(tok string) bool {
	if isHex(strings.ReplaceAll(tok, "-", "")) {
		return false // digests, UUIDs, git SHAs
	}
	var upper, lower, digit int
	for _, r := range tok {
		switch {
		case r >= 'A' && r <= 'Z':
			upper++
		case r >= 'a' && r <= 'z':
			lower++
		case r >= '0' && r <= '9':
			digit++
		}
	}
	if digit < 2 || upper < 2 || lower < 2 {
		return false
	}
	// Paths and slugs: segments made of plain lowercase words.
	for _, sep := range []string{"/", "_", "-"} {
		if strings.Contains(tok, sep) && wordySegments(strings.Split(tok, sep)) {
			return false
		}
	}
	if camelWords(tok) {
		return false
	}
	return shannon(tok) >= 4.3
}

func isHex(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// wordySegments reports whether most segments look like words (letters
// only, at least three characters), as in paths and slugs.
func wordySegments(segs []string) bool {
	words, n := 0, 0
	for _, seg := range segs {
		if seg == "" {
			continue
		}
		n++
		allLetters := len(seg) >= 3
		for _, r := range seg {
			if !unicode.IsLetter(r) {
				allLetters = false
				break
			}
		}
		if allLetters && strings.ToLower(seg) == seg {
			words++
		}
	}
	return n >= 2 && words*2 >= n
}

// camelWords reports identifiers such as getUserProfileByIdentifier2: long
// runs of lowercase letters between capitals.
func camelWords(tok string) bool {
	run, longRuns, letters := 0, 0, 0
	for _, r := range tok {
		if r >= 'a' && r <= 'z' {
			run++
			letters++
			continue
		}
		if run >= 4 {
			longRuns++
		}
		run = 0
		if r >= 'A' && r <= 'Z' {
			letters++
		}
	}
	if run >= 4 {
		longRuns++
	}
	return longRuns >= 3 && letters*10 >= len(tok)*8
}

func shannon(s string) float64 {
	counts := map[rune]int{}
	n := 0
	for _, r := range s {
		counts[r]++
		n++
	}
	var h float64
	for _, c := range counts {
		p := float64(c) / float64(n)
		h -= p * math.Log2(p)
	}
	return h
}

// Markers returns the distinct redaction types present as markers in the
// texts ("[REDACTED:aws_access_key]" -> "aws_access_key"), sorted.
func Markers(texts ...string) []string {
	seen := map[string]bool{}
	for _, t := range texts {
		for _, m := range markerRe.FindAllStringSubmatch(t, -1) {
			seen[m[1]] = true
		}
	}
	return sortedKeys(seen)
}

var markerRe = regexp.MustCompile(`\[REDACTED:([a-z0-9_]+)\]`)
