// Package buildinfo exposes version information injected at link time:
//
//	go build -ldflags "-X github.com/evilgaoshu/quipu/internal/buildinfo.Version=v0.1.0 \
//	  -X github.com/evilgaoshu/quipu/internal/buildinfo.Commit=abc1234 \
//	  -X github.com/evilgaoshu/quipu/internal/buildinfo.Date=2026-11-28T00:00:00Z"
package buildinfo

import (
	"fmt"
	"runtime"
	"runtime/debug"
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

// Get returns build information, falling back to VCS data embedded by the Go
// toolchain when ldflags were not provided.
func Get() Info {
	info := Info{
		Version:   Version,
		Commit:    Commit,
		Date:      Date,
		GoVersion: runtime.Version(),
		Platform:  runtime.GOOS + "/" + runtime.GOARCH,
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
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
			}
		}
	}
	return info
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
