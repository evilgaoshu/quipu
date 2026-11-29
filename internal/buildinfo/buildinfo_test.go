package buildinfo

import (
	"runtime/debug"
	"strings"
	"testing"
)

func TestResolveLdflags(t *testing.T) {
	bi := &debug.BuildInfo{Main: debug.Module{Version: "v9.9.9"}, Settings: []debug.BuildSetting{
		{Key: "vcs.revision", Value: "ffffffffffffffff"}, {Key: "vcs.modified", Value: "true"},
	}}
	got := resolve("v0.1.0", "abc1234", "2026-11-29T00:00:00Z", bi)
	if got.Version != "0.1.0" || got.Commit != "abc1234" || got.Date != "2026-11-29T00:00:00Z" {
		t.Errorf("ldflags must win: %+v", got)
	}
	if !strings.HasPrefix(got.String(), "quipu 0.1.0 (abc1234) built 2026-11-29T00:00:00Z go") {
		t.Errorf("String() = %q", got.String())
	}
}

func TestResolveGoInstall(t *testing.T) {
	bi := &debug.BuildInfo{Main: debug.Module{Version: "v0.1.0"}}
	if got := resolve("dev", "", "", bi); got.Version != "0.1.0" || got.Commit != "" {
		t.Errorf("go install: %+v", got)
	}
}

func TestResolveCheckout(t *testing.T) {
	bi := &debug.BuildInfo{Main: debug.Module{Version: "(devel)"}, Settings: []debug.BuildSetting{
		{Key: "vcs.revision", Value: "0123456789abcdef"}, {Key: "vcs.time", Value: "2026-11-28T10:00:00Z"},
		{Key: "vcs.modified", Value: "true"},
	}}
	got := resolve("dev", "", "", bi)
	if got.Version != "dev" || got.Commit != "0123456-dirty" || got.Date != "2026-11-28T10:00:00Z" {
		t.Errorf("checkout: %+v", got)
	}
	if got := resolve("", "", "", nil); got.Version != "dev" || got.Platform == "" || got.GoVersion == "" {
		t.Errorf("empty: %+v", got)
	}
}

func TestNormalizeVersion(t *testing.T) {
	for in, want := range map[string]string{"v0.1.0": "0.1.0", "0.1.0": "0.1.0", "dev": "dev", "": "dev", "v": "v", "vnext": "vnext"} {
		if got := normalizeVersion(in); got != want {
			t.Errorf("normalizeVersion(%q) = %q, want %q", in, got, want)
		}
	}
}
