// Package buildinfo exposes version information injected at link time:
//
//	go build -ldflags "-X github.com/evilgaoshu/quipu/internal/buildinfo.Version=0.1.0 \
//	  -X github.com/evilgaoshu/quipu/internal/buildinfo.Commit=abc1234 \
//	  -X github.com/evilgaoshu/quipu/internal/buildinfo.Date=2026-11-28T00:00:00Z"
//
// Release builds (GoReleaser, `make build`) set all three. Without ldflags
// the values come from the Go toolchain's embedded build information: the
// module version for `go install ...@v0.1.0`, and the VCS revision and time
// for builds from a git checkout.
package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
)

// Set via -ldflags -X.
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// Info is the structured build information.
type Info struct {
	Version   string `json:"version"`
	Commit    string `json:"commit,omitempty"`
	Date      string `json:"date,omitempty"`
	GoVersion string `json:"go_version"`
	Platform  string `json:"platform"`
}

var (
	once   sync.Once
	cached Info
)

// Get returns build information. It is computed once per process.
func Get() Info {
	once.Do(func() {
		bi, _ := debug.ReadBuildInfo()
		cached = resolve(Version, Commit, Date, bi)
	})
	return cached
}

// resolve fills ldflags values, falling back to the toolchain's build info.
func resolve(version, commit, date string, bi *debug.BuildInfo) Info {
	info := Info{
		Version:   normalizeVersion(version),
		Commit:    commit,
		Date:      date,
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
	if bi == nil {
		return info
	}
	if info.Version == "dev" && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		// go install github.com/evilgaoshu/quipu/cmd/quipu@v0.1.0
		info.Version = normalizeVersion(bi.Main.Version)
	}
	dirty := false
	for _, s := range bi.Settings {
		switch s.Key {
		case "vcs.revision":
			if info.Commit == "" && len(s.Value) >= 7 {
				info.Commit = s.Value[:7]
			}
		case "vcs.time":
			if info.Date == "" {
				info.Date = s.Value
			}
		case "vcs.modified":
			dirty = s.Value == "true"
		}
	}
	if dirty && commit == "" && info.Commit != "" {
		info.Commit += "-dirty"
	}
	return info
}

// normalizeVersion drops a leading "v" so that every source reports the
// same form ("0.1.0", "0.1.1-0.20261128...").
func normalizeVersion(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return "dev"
	}
	if len(v) > 1 && v[0] == 'v' && v[1] >= '0' && v[1] <= '9' {
		return v[1:]
	}
	return v
}

// String renders a single human-readable line.
func (i Info) String() string {
	s := "quipu " + i.Version
	if i.Commit != "" {
		s += " (" + i.Commit + ")"
	}
	if i.Date != "" {
		s += " built " + i.Date
	}
	return fmt.Sprintf("%s %s %s", s, i.GoVersion, i.Platform)
}
