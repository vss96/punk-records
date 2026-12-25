package domain

import (
	"fmt"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxSources is how many sources one fact may cite.
	MaxSources = 10
	// maxSourceFieldBytes caps each field of a source, which search results show.
	maxSourceFieldBytes = 1024
)

// Source is evidence for a fact: a file in a repository at a commit, or a URL.
// Build one with ParseSource. Punk Records never opens it (ADR-0017).
type Source struct {
	// Repo, Path, and Commit are set together for a file, and URL is then empty.
	Repo   string `json:"repo,omitempty" yaml:"repo,omitempty"`
	Path   string `json:"path,omitempty" yaml:"path,omitempty"`
	Commit string `json:"commit,omitempty" yaml:"commit,omitempty"`
	URL    string `json:"url,omitempty" yaml:"url,omitempty"`
}

// IsFile reports whether s names a file in a repository rather than a URL.
func (s Source) IsFile() bool { return s.Repo != "" }

// ParseSources parses each of raw, dropping repeats. Its errors name the
// source and field but never the value, which may hold a credential.
func ParseSources(raw []Source) ([]Source, error) {
	if len(raw) > MaxSources {
		return nil, fmt.Errorf("a fact may have at most %d sources, got %d: %w", MaxSources, len(raw), ErrInvalidInput)
	}
	var out []Source
	for i, r := range raw {
		s, err := ParseSource(r)
		if err != nil {
			return nil, fmt.Errorf("sources[%d]: %w", i, err)
		}
		if !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return out, nil
}

// ParseSource checks raw is one whole file source or one URL, and normalises it.
func ParseSource(raw Source) (Source, error) {
	hasFile := raw.Repo != "" || raw.Path != "" || raw.Commit != ""
	switch {
	case hasFile && raw.URL != "":
		return Source{}, fmt.Errorf("give either repo, path, and commit, or url, not both: %w", ErrInvalidInput)
	case raw.URL != "":
		u, err := parseSourceURL(raw.URL)
		if err != nil {
			return Source{}, err
		}
		return Source{URL: u}, nil
	case raw.Repo == "" || raw.Path == "" || raw.Commit == "":
		return Source{}, fmt.Errorf("needs repo, path, and commit together, or a url: %w", ErrInvalidInput)
	}
	repo, err := ParseRepo(raw.Repo)
	if err != nil {
		return Source{}, err
	}
	file, err := parseSourcePath(raw.Path)
	if err != nil {
		return Source{}, err
	}
	commit, err := ParseCommit(raw.Commit)
	if err != nil {
		return Source{}, err
	}
	return Source{Repo: repo, Path: file, Commit: commit}, nil
}

var (
	repoHost   = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)
	repoScheme = regexp.MustCompile(`^(?:https?|ssh|git|git\+ssh)://`)
	repoPort   = regexp.MustCompile(`:[0-9]*$`)
	commitID   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// ParseRepo normalises a Git remote to host/path, so that the HTTPS and SSH
// forms of one remote are equal. It drops the scheme, user, port, and ".git".
func ParseRepo(raw string) (string, error) {
	invalid := fmt.Errorf("repo must be a Git remote that names its host, such as github.com/acme/app: %w", ErrInvalidInput)
	s := strings.TrimSpace(raw)
	if err := checkSourceField("repo", s); err != nil {
		return "", err
	}
	var host, rest string
	if scheme := repoScheme.FindString(s); scheme != "" {
		host, rest, _ = strings.Cut(s[len(scheme):], "/")
		host = repoPort.ReplaceAllString(host, "")
	} else {
		if strings.Contains(s, "://") { // another scheme, such as file
			return "", invalid
		}
		host, rest, _ = strings.Cut(s, "/")
		// The scp form, git@github.com:acme/app.
		if h, first, ok := strings.Cut(host, ":"); ok {
			host, rest = h, first+"/"+rest
		}
	}
	host = strings.ToLower(host[strings.LastIndex(host, "@")+1:])
	rest = strings.Trim(rest, "/")
	// Every ".git" goes, so that parsing the result again changes nothing.
	for strings.HasSuffix(rest, ".git") {
		rest = strings.TrimSuffix(rest, ".git")
	}

	segments := strings.Split(rest, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." || strings.ContainsAny(seg, `?#@:\`) || strings.ContainsFunc(seg, unicode.IsSpace) {
			return "", invalid
		}
	}
	// "acme/app" would otherwise read as repository "app" on host "acme".
	if !repoHost.MatchString(host) || (!strings.Contains(host, ".") && len(segments) < 2) {
		return "", invalid
	}
	return host + "/" + rest, nil
}

// ParseCommit checks raw is a full SHA-1 or SHA-256 commit ID. A short one may
// become ambiguous, and a branch or tag may move.
func ParseCommit(raw string) (string, error) {
	c := strings.ToLower(strings.TrimSpace(raw))
	if !commitID.MatchString(c) {
		return "", fmt.Errorf("commit must be a full commit ID of 40 or 64 hexadecimal digits: %w", ErrInvalidInput)
	}
	return c, nil
}

func parseSourcePath(raw string) (string, error) {
	if err := checkSourceField("path", raw); err != nil {
		return "", err
	}
	p := path.Clean(raw)
	if p == "." || p == ".." || strings.HasPrefix(p, "../") || strings.HasPrefix(p, "/") ||
		strings.HasPrefix(p, "-") || strings.Contains(p, `\`) {
		return "", fmt.Errorf(`path must be relative to the repository root, use "/", stay inside the repository, and not start with "-": %w`, ErrInvalidInput)
	}
	return p, nil
}

func parseSourceURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if err := checkSourceField("url", s); err != nil {
		return "", err
	}
	// The parse error is left out because it repeats the URL.
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return "", fmt.Errorf("url must be an http or https URL without a user name or password: %w", ErrInvalidInput)
	}
	// Escaping can make it longer, dropping an empty fragment can leave a space at
	// the end, and exported facts are parsed again.
	out := strings.TrimSpace(u.String())
	return out, checkSourceField("url", out)
}

func checkSourceField(name, value string) error {
	if len(value) > maxSourceFieldBytes {
		return fmt.Errorf("%s must be at most %d bytes, got %d: %w", name, maxSourceFieldBytes, len(value), ErrInvalidInput)
	}
	if !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) {
		return fmt.Errorf("%s must be UTF-8 text without control characters: %w", name, ErrInvalidInput)
	}
	return nil
}

// VerifyFactInput is the raw request to record that the caller checked a fact
// and it still holds.
type VerifyFactInput struct {
	Context CallerContext `json:"context"`
	// Commits maps a repository the fact cites to the commit it was checked
	// at. Repositories the caller has no commit for are left out.
	Commits map[string]string `json:"commits,omitempty"`
}

// ParseCommits normalises the repositories and commits of a verification. Like
// ParseSources, its errors don't repeat values.
func ParseCommits(raw map[string]string) (map[string]string, error) {
	if len(raw) > MaxSources {
		return nil, fmt.Errorf("commits may name at most %d repositories, got %d: %w", MaxSources, len(raw), ErrInvalidInput)
	}
	out := make(map[string]string, len(raw))
	for r, c := range raw {
		repo, err := ParseRepo(r)
		if err != nil {
			return nil, fmt.Errorf("commits: %w", err)
		}
		commit, err := ParseCommit(c)
		if err != nil {
			return nil, fmt.Errorf("commits[%s]: %w", repo, err)
		}
		if prev, ok := out[repo]; ok && prev != commit {
			return nil, fmt.Errorf("commits names %s twice with different commits: %w", repo, ErrInvalidInput)
		}
		out[repo] = commit
	}
	return out, nil
}
