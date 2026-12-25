package domain

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

const testCommit = "0123456789abcdef0123456789abcdef01234567"

func TestParseRepoMakesFormsOfOneRemoteEqual(t *testing.T) {
	for _, raw := range []string{
		"github.com/acme/app", "GitHub.com/acme/app/", " github.com/acme/app.git ",
		"https://github.com/acme/app", "https://github.com/acme/app.git/", "github.com/acme/app.git.git", "https://github.com:443/acme/app.git",
		"https://token@github.com/acme/app.git", "http://github.com/acme/app",
		"git@github.com:acme/app.git", "github.com:acme/app", "ssh://git@github.com/acme/app.git",
		"ssh://git@github.com:22/acme/app", "git://github.com/acme/app",
	} {
		if got, err := ParseRepo(raw); err != nil || got != "github.com/acme/app" {
			t.Errorf("ParseRepo(%q) = %q, %v", raw, got, err)
		}
	}
	for raw, want := range map[string]string{
		"git@gitlab.acme.dev:group/sub/app.git": "gitlab.acme.dev/group/sub/app",
		"ssh://git@forge:2222/team/app":         "forge/team/app",
	} {
		if got, err := ParseRepo(raw); err != nil || got != want {
			t.Errorf("ParseRepo(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	for _, raw := range []string{
		"", " ", "app", "acme/app", "github.com", "github.com/", "https://github.com", "https:///acme/app", "/srv/git/app", "../app",
		"file:///srv/git/app", "github.com/acme/../app", "github.com/acme//app", "github.com/acme/app?x=1", "github.com/acme/app#x",
		"github.com/acme/my app", "-oProxyCommand=x/acme/app", "github.com/" + strings.Repeat("a", 1100),
	} {
		if got, err := ParseRepo(raw); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ParseRepo(%q) = %q, %v; want ErrInvalidInput", raw, got, err)
		}
	}
}

func TestParseSource(t *testing.T) {
	file := func(path, commit string) Source {
		return Source{Repo: "github.com/acme/app", Path: path, Commit: commit}
	}
	for name, tc := range map[string]struct{ in, want Source }{
		"file":            {file("a/b.go", testCommit), file("a/b.go", testCommit)},
		"cleaned path":    {file("./a/../b.go", strings.ToUpper(testCommit)), file("b.go", testCommit)},
		"odd but legal":   {file("a b/$(x)@é.go", testCommit), file("a b/$(x)@é.go", testCommit)},
		"SHA-256":         {file("a", strings.Repeat("ab", 32)), file("a", strings.Repeat("ab", 32))},
		"URL":             {Source{URL: " https://wiki.test/a?b=c#d "}, Source{URL: "https://wiki.test/a?b=c#d"}},
		"URL with a port": {Source{URL: "http://localhost:3000/x"}, Source{URL: "http://localhost:3000/x"}},
	} {
		if got, err := ParseSource(tc.in); err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", name, got, err, tc.want)
		}
	}
	for name, in := range map[string]Source{
		"empty":               {},
		"no commit":           file("a.go", ""),
		"no path":             file("", testCommit),
		"no repo":             {Path: "a.go", Commit: testCommit},
		"file and URL":        {Repo: "github.com/acme/app", Path: "a.go", Commit: testCommit, URL: "https://wiki.test"},
		"short commit":        file("a.go", testCommit[:12]),
		"branch":              file("a.go", "main"),
		"parent path":         file("../a.go", testCommit),
		"hidden parent":       file("a/../../b.go", testCommit),
		"absolute path":       file("/etc/passwd", testCommit),
		"option-like":         file("--output=x", testCommit),
		"option once cleaned": file("./-x", testCommit),
		"root":                file(".", testCommit),
		"backslash":           file(`a\b.go`, testCommit),
		"line break":          file("a\nb.go", testCommit),
		"NUL":                 file("a\x00", testCommit),
		"not UTF-8":           file("a\xff", testCommit),
		"long once escaped":   {URL: "https://wiki.test/" + strings.Repeat("é", 200)},
		"long path":           file(strings.Repeat("a", 1025), testCommit),
		"other scheme":        {URL: "javascript:alert(1)"},
		"file URL":            {URL: "file:///etc/passwd"},
		"no host":             {URL: "https:///x"},
		"user in URL":         {URL: "https://alice@wiki.test/x"},
		"control in URL":      {URL: "https://wiki.test/\x1b"},
	} {
		if got, err := ParseSource(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: got %+v, %v; want ErrInvalidInput", name, got, err)
		}
	}
}

func TestParseSourcesLimitsAndDropsRepeats(t *testing.T) {
	a, b := Source{URL: "https://a.test"}, Source{URL: "https://b.test"}
	if got, err := ParseSources([]Source{a, b, {URL: " https://a.test"}}); err != nil || !slices.Equal(got, []Source{a, b}) {
		t.Errorf("got %v, %v", got, err)
	}
	if got, err := ParseSources(nil); err != nil || got != nil {
		t.Errorf("no sources: got %v, %v", got, err)
	}
	if _, err := ParseSources(slices.Repeat([]Source{a}, MaxSources+1)); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("too many: want ErrInvalidInput, got %v", err)
	}
	if _, err := ParseSources([]Source{a, {URL: "ftp://hunter2.test"}}); err == nil || !strings.Contains(err.Error(), "sources[1]") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("error should name the source without its value, got %v", err)
	}
}

// Dropping an empty fragment can leave a space at the end.
func TestParseSourceURLTrimsAfterEmptyFragment(t *testing.T) {
	want := Source{URL: "http://wiki.test/?q=a"}
	if got, err := ParseSource(Source{URL: "http://wiki.test/?q=a #"}); err != nil || got != want {
		t.Errorf("got %+v, %v; want %+v", got, err, want)
	}
}

func TestParseCommits(t *testing.T) {
	other := strings.Repeat("b", 40)
	got, err := ParseCommits(map[string]string{"git@github.com:acme/app.git": strings.ToUpper(testCommit), "github.com/acme/app": testCommit, "github.com/acme/lib": other})
	if err != nil || !maps.Equal(got, map[string]string{"github.com/acme/app": testCommit, "github.com/acme/lib": other}) {
		t.Errorf("got %v, %v", got, err)
	}
	for name, in := range map[string]map[string]string{
		"two commits for one repository": {"git@github.com:acme/app": other, "github.com/acme/app": testCommit},
		"branch":                         {"github.com/acme/app": "main"},
		"no host":                        {"acme/app": testCommit},
	} {
		if _, err := ParseCommits(in); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("%s: want ErrInvalidInput, got %v", name, err)
		}
	}
}

// Exported facts are imported again, so parsing a parsed source changes nothing.
func TestParseSourceIsIdempotent(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		word := rapid.StringMatching(`[a-zA-Z0-9 .:@/%?=&#~é_-]{0,12}`)
		in := Source{URL: rapid.SampledFrom([]string{"https://", "http://wiki.test/", ""}).Draw(t, "scheme") + word.Draw(t, "url")}
		if rapid.Bool().Draw(t, "file?") {
			in = Source{
				Repo:   rapid.SampledFrom([]string{"", "https://", "ssh://git@", "git@", "forge/", "github.com/"}).Draw(t, "prefix") + word.Draw(t, "repo"),
				Path:   word.Draw(t, "path"),
				Commit: testCommit,
			}
		}
		once, err := ParseSource(in)
		if err != nil {
			t.Skip("invalid")
		}
		if twice, err := ParseSource(once); err != nil || twice != once {
			t.Fatalf("%+v parsed to %+v, then to %+v, %v", in, once, twice, err)
		}
	})
}

// An unverified fact in a narrower scope outranks an equally similar verified
// one in any broader scope, with the default weights.
func TestUnverifiedWeightKeepsScopeOrder(t *testing.T) {
	w := DefaultScopeWeights()
	order := []float64{w.Team, w.Unit, w.Function, w.Company}
	for i := 1; i < len(order); i++ {
		if order[i-1]*DefaultUnverifiedWeight <= order[i] {
			t.Errorf("weight %v unverified ranks at or below weight %v verified", order[i-1], order[i])
		}
	}
}
