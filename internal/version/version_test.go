package version

import "testing"

func TestFormatAndShort(t *testing.T) {
	origVer, origCommit, origDate := Version, Commit, Date
	t.Cleanup(func() {
		Version, Commit, Date = origVer, origCommit, origDate
	})

	Version = "v1.2.3"
	Commit = "abcdef123456"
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
