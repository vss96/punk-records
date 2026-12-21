package version

import (
	"runtime/debug"
	"testing"
)

func TestFormatAndShort(t *testing.T) {
	origVer, origCommit, origDate, origRead := Version, Commit, Date, readBuildInfo
	t.Cleanup(func() {
		Version, Commit, Date, readBuildInfo = origVer, origCommit, origDate, origRead
	})

	// Isolate from test binary's own build info.
	readBuildInfo = func() (*debug.BuildInfo, bool) { return nil, false }

	Version = "v1.2.3"
	Commit = "abcdef1234567890abcdef1234567890abcdef12"
	Date = "2026-12-20T00:00:00Z"

	if got := Short(); got != "v1.2.3" {
		t.Fatalf("Short() = %q, want v1.2.3", got)
	}
	want := "punkd v1.2.3 (commit abcdef123456, built 2026-12-20T00:00:00Z)"
	if got := Format("punkd"); got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}

	Commit = ""
	Date = ""
	if got := Format("punk-mcp"); got != "punk-mcp v1.2.3" {
		t.Fatalf("Format() without commit/date = %q", got)
	}
}

func TestReadBuildInfoFallback(t *testing.T) {
	origVer, origCommit, origDate, origRead := Version, Commit, Date, readBuildInfo
	t.Cleanup(func() {
		Version, Commit, Date, readBuildInfo = origVer, origCommit, origDate, origRead
	})

	Version = "dev"
	Commit = ""
	Date = ""
	readBuildInfo = func() (*debug.BuildInfo, bool) {
		return &debug.BuildInfo{
			Main: debug.Module{Version: "v0.4.0"},
			Settings: []debug.BuildSetting{
				{Key: "vcs.revision", Value: "1234567890abcdef1234567890"},
				{Key: "vcs.time", Value: "2026-12-20T12:00:00Z"},
				{Key: "vcs.modified", Value: "true"},
			},
		}, true
	}

	if got := Short(); got != "v0.4.0" {
		t.Fatalf("Short() = %q, want v0.4.0", got)
	}
	want := "punkd v0.4.0 (commit 1234567890ab-dirty, committed 2026-12-20T12:00:00Z)"
	if got := Format("punkd"); got != want {
		t.Fatalf("Format() = %q, want %q", got, want)
	}
}
