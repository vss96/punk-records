package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/vss96/punk-records/internal/domain"
)

// gitDir runs read-only git commands in one directory. It starts git directly,
// never through a shell, and never contacts a remote.
type gitDir string

// gitEnv is the environment without the variables that, set inside a hook,
// would point git at another repository than the directory it runs in.
func gitEnv() []string {
	return slices.DeleteFunc(os.Environ(), func(kv string) bool {
		switch name, _, _ := strings.Cut(kv, "="); name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE":
			return true
		}
		return false
	})
}

func (d gitDir) run(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", string(d)}, args...)...)
	// Without the first, a partial clone fetches the objects it lacks. Older
	// versions of git ignore it, so the second also allows no transport at all.
	cmd.Env = append(gitEnv(), "GIT_NO_LAZY_FETCH=1", "GIT_ALLOW_PROTOCOL=", "GIT_TERMINAL_PROMPT=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			err = fmt.Errorf("%w: %s", err, msg)
		}
		return "", err
	}
	return string(out), nil
}

// checkout is a local clone of a repository and the commit to compare with.
type checkout struct {
	dir    gitDir
	commit string // the default branch as last fetched, or --ref
	date   string // the commit's date
}

// findCheckout looks in dirs, in order, for a clone with a remote that is repo.
// If none can be used, the error says why; that is a normal outcome.
func findCheckout(ctx context.Context, dirs []string, repo, ref string) (*checkout, error) {
	if _, err := exec.LookPath("git"); err != nil {
		return nil, errors.New("git isn't installed")
	}
	reason, specific := errors.New("no Git repository here"), false
	for _, dir := range dirs {
		d := gitDir(dir)
		if _, err := d.run(ctx, "rev-parse", "--git-dir"); err != nil {
			continue
		}
		remotes := d.remotesFor(ctx, repo)
		if len(remotes) == 0 {
			if !specific {
				reason = fmt.Errorf("no checkout of %s here; pass one with --repo-dir", repo)
			}
			continue
		}
		refs := []string{ref}
		if ref == "" {
			refs = refs[:0]
			for _, r := range remotes {
				refs = append(refs, "refs/remotes/"+r+"/HEAD")
			}
		}
		for _, r := range refs {
			commit, err := d.commit(ctx, r)
			if err != nil {
				continue
			}
			date, err := d.run(ctx, "log", "-1", "--no-show-signature", "--format=%cs", commit)
			if err != nil {
				return nil, err
			}
			return &checkout{dir: d, commit: commit, date: strings.TrimSpace(date)}, nil
		}
		specific = true
		reason = fmt.Errorf("%s has no commit %s", dir, ref)
		if ref == "" {
			reason = fmt.Errorf("%s doesn't record its remote's default branch; pass --ref, such as --ref origin/main", dir)
		}
	}
	return nil, reason
}

// remotesFor lists the remotes of d whose URL is repo, "origin" first.
func (d gitDir) remotesFor(ctx context.Context, repo string) []string {
	out, err := d.run(ctx, "config", "--null", "--get-regexp", `^remote\..*\.url$`)
	if err != nil { // also when there are none
		return nil
	}
	var names []string
	for entry := range strings.SplitSeq(out, "\x00") {
		key, url, ok := strings.Cut(entry, "\n")
		if !ok {
			continue
		}
		if got, err := domain.ParseRepo(url); err != nil || got != repo {
			continue
		}
		name := strings.TrimSuffix(strings.TrimPrefix(key, "remote."), ".url")
		if name == "origin" {
			names = append([]string{name}, names...)
		} else {
			names = append(names, name)
		}
	}
	return names
}

// commit resolves rev to a commit ID that d has.
func (d gitDir) commit(ctx context.Context, rev string) (string, error) {
	out, err := d.run(ctx, "rev-parse", "--verify", "--quiet", "--end-of-options", rev+"^{commit}")
	return strings.TrimSpace(out), err
}

// object returns the ID of what path holds at commit, or "" if nothing is there.
func (d gitDir) object(ctx context.Context, commit, path string) (string, error) {
	// Unlike rev-parse commit:path, this tells a missing path from a failure.
	// A path such as ":(top)x" is a file name here, not a pathspec.
	// On macOS git would also compose the path's Unicode, and then not match a
	// name committed in decomposed form.
	out, err := d.run(ctx, "-c", "core.precomposeunicode=false", "--literal-pathspecs", "ls-tree", "-z", "--full-tree", commit, "--", path)
	if err != nil {
		return "", err
	}
	meta, name, ok := strings.Cut(strings.TrimSuffix(out, "\x00"), "\t")
	fields := strings.Fields(meta) // mode, type, object ID
	if !ok || name != path || len(fields) != 3 {
		return "", nil
	}
	return fields[2], nil
}
