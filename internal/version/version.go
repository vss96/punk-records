// Package version exposes build version metadata populated via -ldflags or Go module build info.
package version

import (
	"fmt"
	"runtime/debug"
	"strings"
)

// Build-time variables overridden via -ldflags "-X github.com/vss96/punk-records/internal/version.Version=...".
var (
	Version = "dev"
	Commit  = ""
	Date    = ""
)

// readBuildInfo is overridden in tests so VCS fallback behavior is deterministic
// regardless of whether `go test` runs with -buildvcs=true or -buildvcs=false.
var readBuildInfo = debug.ReadBuildInfo

// Info holds resolved version metadata.
type Info struct {
	Version    string
	Commit     string
	BuildDate  string
	CommitTime string
}

// Resolve returns version metadata from ldflags, falling back to Go build info
// (such as `go install module@vX.Y.Z` and VCS stamps) when ldflags were not set.
func Resolve() Info {
	info := Info{
		Version:   strings.TrimSpace(Version),
		Commit:    truncateCommit(strings.TrimSpace(Commit)),
		BuildDate: strings.TrimSpace(Date),
	}

	if bi, ok := readBuildInfo(); ok && bi != nil {
		if (info.Version == "" || info.Version == "dev") && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			info.Version = bi.Main.Version
		}
		var vcsRev, vcsTime string
		var vcsModified bool
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				vcsRev = strings.TrimSpace(s.Value)
			case "vcs.time":
				vcsTime = strings.TrimSpace(s.Value)
			case "vcs.modified":
				vcsModified = s.Value == "true"
			}
		}
		if info.Commit == "" && vcsRev != "" {
			info.Commit = truncateCommit(vcsRev)
			if vcsModified {
				info.Commit += "-dirty"
			}
		}
		if info.BuildDate == "" && vcsTime != "" {
			info.CommitTime = vcsTime
		}
	}

	if info.Version == "" {
		info.Version = "dev"
	}
	return info
}

// Resolved returns version, commit, and timestamp (build date if set via ldflags, else VCS commit time).
func Resolved() (ver, commit, date string) {
	info := Resolve()
	ts := info.BuildDate
	if ts == "" {
		ts = info.CommitTime
	}
	return info.Version, info.Commit, ts
}

// Short returns the version string alone (for MCP implementation metadata and headers).
func Short() string {
	return Resolve().Version
}

// Format returns a human-readable single-line version string for `--version` output.
func Format(binary string) string {
	info := Resolve()
	var details []string
	if info.Commit != "" {
		details = append(details, "commit "+info.Commit)
	}
	switch {
	case info.BuildDate != "":
		details = append(details, "built "+info.BuildDate)
	case info.CommitTime != "":
		details = append(details, "committed "+info.CommitTime)
	}
	if len(details) == 0 {
		return fmt.Sprintf("%s %s", binary, info.Version)
	}
	return fmt.Sprintf("%s %s (%s)", binary, info.Version, strings.Join(details, ", "))
}

func truncateCommit(c string) string {
	if len(c) > 12 {
		return c[:12]
	}
	return c
}
