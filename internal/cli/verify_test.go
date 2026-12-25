package cli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/vss96/punk-records/internal/domain"
)

// testRepo is a "remote" repository and a clone of it, whose origin URL names repoName.
type testRepo struct {
	t             *testing.T
	remote, clone string
}

const repoName = "github.com/acme/app"

func (r testRepo) git(dir string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Env = gitEnv() // else a test run inside a hook would commit to the caller's repository
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// commit writes files (an empty one is deleted) to the remote's main branch, and returns the commit.
func (r testRepo) commit(files map[string]string) string {
	r.t.Helper()
	for name, content := range files {
		p := filepath.Join(r.remote, name)
		if content == "" {
			if err := os.Remove(p); err != nil {
				r.t.Fatal(err)
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			r.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			r.t.Fatal(err)
		}
	}
	r.git(r.remote, "add", "-A")
	r.git(r.remote, "commit", "-q", "-m", "change")
	return r.git(r.remote, "rev-parse", "HEAD")
}

// fetch updates the clone from the remote's path, since its origin URL isn't real.
func (r testRepo) fetch() {
	r.t.Helper()
	r.git(r.clone, "fetch", "-q", r.remote, "+refs/heads/main:refs/remotes/origin/main")
}

func newTestRepo(t *testing.T) (testRepo, string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git isn't installed")
	}
	r := testRepo{t: t, remote: filepath.Join(t.TempDir(), "remote"), clone: filepath.Join(t.TempDir(), "clone")}
	r.git(".", "init", "-q", "-b", "main", r.remote)
	first := r.commit(map[string]string{"db/pool.go": "max = 20\n", "odd $(touch pwned) name": "x\n", "other.go": "1\n", ":(literal)x": "x\n", " spaced.go": "x\n"})
	r.git(".", "clone", "-q", r.remote, r.clone)
	r.git(r.clone, "remote", "set-url", "origin", "git@github.com:acme/app.git")
	return r, first
}

func TestCLIVerify(t *testing.T) {
	repo, first := newTestRepo(t)
	env := map[string]string{"PUNK_URL": "http://punk.test", "PUNK_COMPANY": "acme", "PUNK_TEAM": "checkout", "PUNK_USER": "alice"}
	app, stdout, stderr := newTestApp(t, "", env)
	run := func(args ...string) (int, string, string) { return runCLI(app, stdout, stderr, "", args...) }
	ok := func(args ...string) string {
		t.Helper()
		code, out, errOut := run(args...)
		if code != 0 {
			t.Fatalf("punk %v: code %d, %s%s", args, code, out, errOut)
		}
		return out
	}
	if code, out, errOut := runCLI(app, stdout, stderr, "company: {slug: acme, name: Acme}\nunits: [{slug: payments, name: P, teams: [{slug: checkout, name: C}]}]\n", "org", "apply", "-f", "-"); code != 0 {
		t.Fatalf("org apply: %s%s", out, errOut)
	}
	store := func(content string, sources ...string) string {
		t.Helper()
		args := []string{"store", "--json", content}
		for _, s := range sources {
			args = append(args, "--source", s)
		}
		var res domain.StoreFactResult
		if err := json.Unmarshal([]byte(ok(args...)), &res); err != nil {
			t.Fatal(err)
		}
		return res.Fact.ID.String()
	}
	type report struct {
		Fact    domain.Fact   `json:"fact"`
		Sources []sourceCheck `json:"sources"`
	}
	check := func(id string, extra ...string) report {
		t.Helper()
		var rep report
		if err := json.Unmarshal([]byte(ok(append([]string{"verify", id, "--json", "--repo-dir", repo.clone}, extra...)...)), &rep); err != nil {
			t.Fatal(err)
		}
		return rep
	}
	want := func(when, id, result string, extra ...string) report {
		t.Helper()
		rep := check(id, extra...)
		if len(rep.Sources) != 1 || rep.Sources[0].Result != result {
			t.Fatalf("%s: got %+v, want %s", when, rep.Sources, result)
		}
		return rep
	}
	src := func(path, commit string) string { return repoName + ":" + path + "@" + commit }

	pool := store("pgxpool max is 20", src("db/pool.go", first))
	if rep := want("right after storing", pool, sourceUnchanged); rep.Fact.LastVerifiedAt != nil {
		t.Fatalf("a report alone verified the fact: %+v", rep.Fact)
	}
	if out := ok("verify", pool, "--repo-dir", repo.clone); !strings.Contains(out, "- unchanged: "+src("db/pool.go", first[:12])) || !strings.Contains(out, "Nothing recorded") {
		t.Errorf("text report = %q", out)
	}

	// The report follows what was fetched, not the working tree or the remote.
	if err := os.WriteFile(filepath.Join(repo.clone, "db/pool.go"), []byte("local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	second := repo.commit(map[string]string{"db/pool.go": "max = 20 // tuned\n"})
	want("before fetching", pool, sourceUnchanged)
	repo.fetch()
	want("after an edit upstream", pool, sourceChanged)
	want("compared with the old commit", pool, sourceUnchanged, "--ref", first)
	want("a ref that doesn't exist", pool, sourceNotCompared, "--ref", "nope")
	want("an option-like ref", pool, sourceNotCompared, "--ref", "--all")

	// Confirming moves the baseline, and leaves the cited commit alone.
	if out := ok("verify", pool, "--repo-dir", repo.clone, "--confirm"); !strings.Contains(out, "Verified fact "+pool) {
		t.Errorf("confirm = %q", out)
	}
	rep := want("after confirming", pool, sourceUnchanged)
	if f := rep.Fact; f.LastVerifiedAt == nil || f.LastVerifiedBy != "alice" || f.LastVerifiedCommits[repoName] != second || f.Sources[0].Commit != first {
		t.Fatalf("verified fact = %+v", f)
	}
	repo.commit(map[string]string{"other.go": "2\n"})
	repo.fetch()
	want("after an edit to another file", pool, sourceUnchanged)
	if out := ok("search", "pgxpool max"); !strings.Contains(out, " verified=") || !strings.Contains(out, "source="+src("db/pool.go", first[:12])) {
		t.Errorf("search doesn't show the source and verification: %q", out)
	}

	// Without a checkout nothing is compared, but the fact can be verified.
	elsewhere := store("deploys freeze on Fridays", "https://wiki.test/freeze", src("other.go", first))
	out := ok("verify", elsewhere, "--repo-dir", t.TempDir(), "--confirm")
	if strings.Count(out, "- not compared: ") != 2 || !strings.Contains(out, "Verified fact") {
		t.Errorf("verify without a checkout = %q", out)
	}
	if f := check(elsewhere).Fact; f.LastVerifiedAt == nil || f.LastVerifiedCommits != nil {
		t.Errorf("verified without a checkout = %+v, want no commits", f)
	}
	if out := ok("verify", store("the office has two kitchens"), "--confirm"); !strings.Contains(out, "cites no sources") || !strings.Contains(out, "Verified fact") {
		t.Errorf("verify without sources = %q", out)
	}

	want("a commit the clone lacks", store("squashed away", src("other.go", strings.Repeat("d", 40))), sourceNoBaseline)
	want("a file added later", store("cited too early", src("db/new.go", first)), sourceMissing)
	odd := store("odd file name", src("odd $(touch pwned) name", first))
	want("a path with shell syntax", odd, sourceUnchanged)
	want("a path with pathspec syntax", store("pathspec file name", src(":(literal)x", first)), sourceUnchanged)
	spaced := store("spaced file name", src(" spaced.go", first))
	want("a path with a leading space", spaced, sourceUnchanged)
	if out := ok("verify", spaced, "--repo-dir", repo.clone); !strings.Contains(out, "app: spaced.go@") {
		t.Errorf("the path lost its space: %q", out)
	}
	if _, err := os.Stat(filepath.Join(repo.clone, "pwned")); err == nil {
		t.Error("a stored path ran a command")
	}

	// A clone may not record its remote's default branch.
	repo.git(repo.clone, "remote", "set-head", "origin", "--delete")
	if rep := want("no default branch", pool, sourceNotCompared); !strings.Contains(rep.Sources[0].Reason, "--ref") {
		t.Errorf("reason = %q", rep.Sources[0].Reason)
	}
	want("no default branch, with --ref", pool, sourceUnchanged, "--ref", "origin/main")

	// A file that is gone can't be confirmed.
	gone := store("other.go holds the count", src("other.go", first))
	repo.commit(map[string]string{"other.go": ""})
	repo.fetch()
	want("a deleted file", gone, sourceMissing, "--ref", "origin/main")
	code, _, errOut := run("verify", gone, "--repo-dir", repo.clone, "--ref", "origin/main", "--confirm")
	if code == 0 || !strings.Contains(errOut, "no longer exists") || check(gone).Fact.LastVerifiedAt != nil {
		t.Errorf("confirm with a deleted file: code %d, %q", code, errOut)
	}

	// Exports carry sources but not the verification.
	export := ok("export")
	if !strings.Contains(export, `"commit":"`+first+`"`) || strings.Contains(export, "verified") {
		t.Errorf("export = %s", export)
	}
	if code, out, errOut := runCLI(app, stdout, stderr, export, "import", "-f", "-", "--dry-run"); code != 0 {
		t.Errorf("importing the export: %s%s", out, errOut)
	}

	ok("archive", odd)
	if code, _, errOut := run("verify", odd, "--confirm"); code == 0 || !strings.Contains(errOut, "archived") {
		t.Errorf("confirm an archived fact: code %d, %q", code, errOut)
	}
	for _, args := range [][]string{{"verify"}, {"verify", "x"}, {"store", "x", "--source", "db/pool.go"}, {"store", "x", "--source", src("a", "main")}} {
		if code, _, _ := run(args...); code == 0 {
			t.Errorf("punk %v succeeded", args)
		}
	}
}

// Inside a Git hook these variables name the hook's repository, not --repo-dir's.
func TestVerifyIgnoresGitEnvironment(t *testing.T) {
	repo, first := newTestRepo(t)
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "elsewhere"))
	co, err := findCheckout(t.Context(), []string{repo.clone}, repoName, "")
	if err != nil || co.commit != first {
		t.Fatalf("got %+v, %v; want commit %s", co, err, first)
	}
}

// A treeless clone has every commit, but the files of only those checked out.
func TestVerifyInTreelessClone(t *testing.T) {
	repo, first := newTestRepo(t)
	second := repo.commit(map[string]string{"db/pool.go": "max = 30\n"})
	repo.git(repo.remote, "config", "uploadpack.allowFilter", "true")
	clone := filepath.Join(t.TempDir(), "treeless")
	repo.git(".", "clone", "-q", "--filter=tree:0", "file://"+repo.remote, clone)
	repo.git(clone, "remote", "set-url", "origin", "https://"+repoName)

	// Let a fetch from origin succeed, so that one shows up in the results.
	repo.git(clone, "config", "url.file://"+repo.remote+".insteadOf", "https://"+repoName)
	repo.git(clone, "config", "protocol.file.allow", "always")

	t.Run("git", func(t *testing.T) { checkTreelessClone(t, clone, first, second) })
	t.Run("git that ignores GIT_NO_LAZY_FETCH", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("the stand-in for git is a shell script")
		}
		git, err := exec.LookPath("git")
		if err != nil {
			t.Fatal(err)
		}
		bin := t.TempDir()
		script := "#!/bin/sh\nunset GIT_NO_LAZY_FETCH\nexec '" + git + "' \"$@\"\n"
		if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		checkTreelessClone(t, clone, first, second)
	})
}

func checkTreelessClone(t *testing.T, clone, first, second string) {
	t.Helper()
	fact := domain.Fact{Sources: []domain.Source{{Repo: repoName, Path: "db/pool.go", Commit: first}}}
	for _, tc := range []struct{ ref, result, commit string }{
		{"", sourceNoBaseline, second},
		{first, sourceNotCompared, ""},
	} {
		checks, commits, err := checkSources(t.Context(), fact, []string{clone}, tc.ref)
		if err != nil {
			t.Fatalf("ref %q: %v", tc.ref, err)
		}
		if checks[0].Result != tc.result || !strings.Contains(checks[0].Reason, "can't read commit") || commits[repoName] != tc.commit {
			t.Errorf("ref %q: got %+v, commits %v; want %s at %q", tc.ref, checks[0], commits, tc.result, tc.commit)
		}
	}
}

// Git on macOS composes the Unicode of its arguments unless told not to.
func TestVerifyDecomposedFileName(t *testing.T) {
	repo, first := newTestRepo(t)
	const name = "cafe\u0301.go"
	blob := repo.git(repo.remote, "rev-parse", first+":other.go")
	repo.git(repo.remote, "-c", "core.precomposeunicode=false", "update-index", "--add", "--cacheinfo", "100644,"+blob+","+name)
	repo.git(repo.remote, "commit", "-q", "-m", "decomposed name")
	commit := repo.git(repo.remote, "rev-parse", "HEAD")
	repo.fetch()
	repo.git(repo.clone, "config", "core.precomposeunicode", "true")
	if got, err := gitDir(repo.clone).object(t.Context(), commit, name); err != nil || got != blob {
		t.Errorf("object = %q, %v; want %s", got, err, blob)
	}
}

// https://host/repo:path@commit is refused, since it could be either kind.
func TestParseSourceFlagHTTP(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, raw := range []string{
		"https://github.com/acme/app:db/pool.go@" + sha,
		"https://git.test:8443/acme/app.git:a@b:c.go@" + sha,
		"https://github.com/acme/app:db/pool.go@abc1234",
		"http://wiki.test/Help:Contents@" + sha,
	} {
		if got, err := parseSourceFlag(raw); err == nil || !strings.Contains(err.Error(), "could be a file or a URL") {
			t.Errorf("parseSourceFlag(%q) = %+v, %v; want it refused as ambiguous", raw, got, err)
		}
	}
	for _, raw := range []string{
		"https://wiki.test:8443/db",
		"https://wiki.test/Help:Contents",
		"https://wiki.test/Help:Contents%40" + sha, // the way out that the error names
		"https://wiki.test/diff?from=a:b@" + sha,
		"https://git.test:8443/acme/app/blob/pool.go@" + sha,
	} {
		got, err := parseSourceFlag(raw)
		if err != nil || got != (domain.Source{URL: raw}) {
			t.Errorf("parseSourceFlag(%q) = %+v, %v; want a URL", raw, got, err)
		}
		if stored, err := domain.ParseSource(got); err != nil || stored != got {
			t.Errorf("ParseSource(%+v) = %+v, %v; want it unchanged", got, stored, err)
		}
	}
	want := domain.Source{Repo: repoName, Path: "db/pool.go", Commit: sha}
	if got, err := parseSourceFlag(repoName + ":db/pool.go@" + sha); err != nil || got != want {
		t.Errorf("a file source = %+v, %v", got, err)
	}
}
