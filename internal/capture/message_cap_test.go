package capture

import (
	"strings"
	"testing"

	"github.com/evilgaoshu/quipu/internal/tokens"
)

func TestCapMessageTokens(t *testing.T) {
	cjk := strings.Repeat("会", 16000)
	got := capMessageTokens(cjk, 12000)
	if n := tokens.Estimate(got); n > 12010 || n < 11900 || !strings.HasSuffix(got, " …[truncated]") {
		t.Fatalf("CJK message = %d tokens", n)
	}
	for name, tc := range map[string]struct {
		in    string
		chunk int
	}{
		"english under the chunk size":  {strings.Repeat("a", 16000), 12000},
		"default chunk size":            {strings.Repeat("会", 11000), 0},
		"small chunk keeps the old cap": {strings.Repeat("会", 4000), 1000},
	} {
		if capMessageTokens(tc.in, tc.chunk) != tc.in {
			t.Errorf("%s: message was cut", name)
		}
	}
}
