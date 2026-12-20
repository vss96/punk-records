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

// Resolved returns version, commit, and build date, falling back to Go build info
// (such as `go install module@vX.Y.Z` and VCS stamps) when ldflags were not set.
func Resolved() (ver, commit, date string) {
	ver = strings.TrimSpace(Version)
	commit = strings.TrimSpace(Commit)
	date = strings.TrimSpace(Date)

	if bi, ok := debug.ReadBuildInfo(); ok && bi != nil {
		if (ver == "" || ver == "dev") && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
			ver = bi.Main.Version
		}
		for _, s := range bi.Settings {
			switch s.Key {
			case "vcs.revision":
				if commit == "" && s.Value != "" {
					commit = s.Value
					if len(commit) > 12 {
						commit = commit[:12]
					}
				}
			case "vcs.time":
				if date == "" && s.Value != "" {
					date = s.Value
				}
			}
		}
	}

	if ver == "" {
		ver = "dev"
	}
	return ver, commit, date
}

// Short returns the version string alone (for MCP implementation metadata and headers).
func Short() string {
	ver, _, _ := Resolved()
	return ver
}

// Format returns a human-readable single-line version string for `--version` output.
func Format(binary string) string {
	ver, commit, date := Resolved()
	var details []string
	if commit != "" {
		details = append(details, "commit "+commit)
	}
	if date != "" {
		details = append(details, "built "+date)
	}
	if len(details) == 0 {
		return fmt.Sprintf("%s %s", binary, ver)
	}
	return fmt.Sprintf("%s %s (%s)", binary, ver, strings.Join(details, ", "))
}
