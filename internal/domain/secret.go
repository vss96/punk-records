package domain

import (
	"cmp"
	"fmt"
	"net/netip"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

// privateKey matches a PEM or PGP private key header followed by a line of its
// body. The header alone is only a mention of a key.
var privateKey = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----[\s\S]{0,200}?[A-Za-z0-9+/]{60}`)

// tokenPatterns are the credentials recognised by shape alone: a prefix its
// issuer reserved for them, followed by a body of realistic length. Adding one
// needs both, so that ordinary prose can't match (ADR-0015).
var tokenPatterns = []struct {
	kind string // reads after "contains"
	re   *regexp.Regexp
}{
	{"a GitHub token", token(`gh[opusr]_[A-Za-z0-9]{36,}`)},
	{"a GitHub token", token(`ghs_[0-9]+_eyJ[A-Za-z0-9_.-]{36,}`)},
	{"a GitHub token", token(`github_pat_[A-Za-z0-9_]{50,}`)},
	{"a GitLab token", token(`gl(?:pat|oas|dt|rt|rtr|cbt|ptt|agent|soat)-[A-Za-z0-9_.-]{20,}`)},
	{"an npm token", token(`npm_[A-Za-z0-9]{36,}`)},
	{"an AWS access key ID", token(`A[KS]IA[A-Z0-9]{16}\b`)},
	{"a Google API key", token(`AIza[A-Za-z0-9_-]{35}`)},
	{"an OpenAI API key", token(`sk-(?:proj|svcacct|admin)-[A-Za-z0-9_-]{40,}`)},
	{"an OpenAI API key", token(`sk-[A-Za-z0-9]{40,}`)},
	{"an Anthropic API key", token(`sk-ant-[a-z]+[0-9]+-[A-Za-z0-9_-]{40,}`)},
	{"a Slack token", token(`(?:xoxe\.)?(?:xox[bpe]|xapp)-[0-9]+-[A-Za-z0-9_-]{20,}`)},
	{"a Slack webhook URL", token(`hooks\.slack\.com/services/T[A-Z0-9]+/B[A-Z0-9]+/[A-Za-z0-9]{20,}`)},
	{"a Stripe key", token(`(?:sk|rk|sk_org)_live_[A-Za-z0-9]{24,}`)},
	{"a Punk Records API key", token(`punk_[0-9a-f]{64}`)},
	{"a webhook signing secret", token(`whsec_[A-Za-z0-9+/]{32,}`)},
}

// token compiles a pattern that may not start in the middle of a word.
func token(pattern string) *regexp.Regexp {
	return regexp.MustCompile(`(?:^|[^A-Za-z0-9])` + pattern)
}

var (
	// urlPassword captures the password and the host list of a URL's authority.
	// A ${VAR:-default} reference counts as one unit, since it holds a colon.
	urlPassword = regexp.MustCompile("[A-Za-z][A-Za-z0-9+.-]*://" +
		"(?:\\$\\{[^}\\s]*\\}|[^\\s/?#:@\"`])*" +
		":((?:\\$\\{[^}\\s]*\\}|[^\\s/?#\"`])+)" +
		"@([^\\s/?#@\"`]+)")

	// placeholderPassword matches text that stands for a password: a variable,
	// one bracketed name, a mask, or the word itself. Brackets may not repeat, so
	// a real password between two of them is still found.
	placeholderPassword = regexp.MustCompile(`^(?:` +
		`\$[A-Z_][A-Z0-9_]*|\$?\{\{[^{}]*\}\}|\$?\{[^{}]*\}|\$\([^()]*\)|<[^<>]*>|\[[^\[\]]*\]|%[sv]` +
		`|\*+|\.{3,}|(?i:x{3,})` +
		`|(?i:(?:your[-_]?)?(?:password|passwd|pass|pwd|secret|token|redacted))` +
		`)$`)
)

// RejectSecrets returns ErrInvalidInput if the content, summary, tags,
// sources, or metadata hold a recognisable credential. The error names the field and the
// kind of secret, never the value. Metadata is checked at any depth, whether it
// holds decoded JSON or typed Go maps and slices.
func (in StoreFactInput) RejectSecrets() error {
	if err := rejectSecret("content", in.Content); err != nil {
		return err
	}
	if err := rejectSecret("summary", in.Summary); err != nil {
		return err
	}
	for i, tag := range in.Tags {
		if err := rejectSecret(fmt.Sprintf("tags[%d]", i), tag); err != nil {
			return err
		}
	}
	for i, src := range in.Sources {
		for _, f := range []struct{ name, value string }{
			{"repo", src.Repo}, {"path", src.Path}, {"commit", src.Commit}, {"url", src.URL},
		} {
			if err := rejectSecret(fmt.Sprintf("sources[%d].%s", i, f.name), f.value); err != nil {
				return err
			}
		}
	}
	return rejectMetadataSecret("metadata", reflect.ValueOf(in.Metadata))
}

func rejectMetadataSecret(path string, value reflect.Value) error {
	switch value.Kind() {
	case reflect.String:
		return rejectSecret(path, value.String())
	case reflect.Interface, reflect.Pointer:
		return rejectMetadataSecret(path, value.Elem())
	case reflect.Slice, reflect.Array:
		for i := range value.Len() {
			if err := rejectMetadataSecret(fmt.Sprintf("%s[%d]", path, i), value.Index(i)); err != nil {
				return err
			}
		}
	case reflect.Map:
		keys := value.MapKeys()
		slices.SortFunc(keys, func(a, b reflect.Value) int { return cmp.Compare(fmt.Sprint(a), fmt.Sprint(b)) })
		for _, key := range keys {
			name := fmt.Sprint(key)
			// Checked before the key becomes part of a reported path.
			if err := rejectSecret("a key in "+path, name); err != nil {
				return err
			}
			if err := rejectMetadataSecret(path+"."+name, value.MapIndex(key)); err != nil {
				return err
			}
		}
	}
	return nil
}

func rejectSecret(field, text string) error {
	kind := findSecret(text)
	if kind == "" {
		return nil
	}
	return fmt.Errorf("%s contains %s; store a reference to where the secret lives (a vault path or variable name), not the secret itself: %w",
		field, kind, ErrInvalidInput)
}

// findSecret names the first kind of secret in text, or returns "".
func findSecret(text string) string {
	if privateKey.MatchString(text) {
		return "a private key"
	}
	for _, p := range tokenPatterns {
		for _, match := range p.re.FindAllString(text, -1) {
			if !isSampleToken(match) {
				return p.kind
			}
		}
	}
	for _, m := range urlPassword.FindAllStringSubmatch(text, -1) {
		if password, hosts := m[1], m[2]; !placeholderPassword.MatchString(password) && !onlyLocalHosts(hosts) {
			return "a URL with an embedded password"
		}
	}
	return ""
}

// isSampleToken reports whether a match is visibly made up, like
// AKIAIOSFODNN7EXAMPLE or ghp_xxxxxxxx. A random token practically never is.
func isSampleToken(match string) bool {
	lower := strings.ToLower(match)
	return strings.Contains(lower, "example") || strings.Contains(lower, "xxxxxxxx")
}

// onlyLocalHosts reports whether every host in a URL's comma-separated host
// list is one where a password opens nothing on another machine: loopback, or a
// name reserved for documentation (RFC 2606). An image digest is not a host.
func onlyLocalHosts(hosts string) bool {
	for host := range strings.SplitSeq(strings.TrimRight(hosts, ".,;:!)}>'*_"), ",") {
		if !isLocalHost(host) {
			return false
		}
	}
	return true
}

func isLocalHost(hostport string) bool {
	host := hostport
	if rest, ok := strings.CutPrefix(host, "["); ok {
		host, _, _ = strings.Cut(rest, "]")
	} else {
		host, _, _ = strings.Cut(host, ":")
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.IsLoopback()
	}
	host = strings.ToLower(host)
	if host == "sha256" { // docker://alpine:3.20@sha256:...
		return true
	}
	for _, name := range []string{"localhost", "example", "example.com", "example.net", "example.org", "test", "invalid"} {
		if host == name || strings.HasSuffix(host, "."+name) {
			return true
		}
	}
	return false
}
