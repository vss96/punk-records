package domain

import (
	"errors"
	"strings"
	"testing"

	"pgregory.net/rapid"
)

// Fake secrets are assembled from parts so that no complete one appears in the
// source, where a secret scanner would block the push.
const (
	fake36 = "aB3dE5fG7hJ9kL2mN4pQ6rS8tU1vW3xY5zA7"
	fake64 = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj"
)

func TestRejectSecretsFindsEachKind(t *testing.T) {
	cases := []struct {
		name, kind, secret string
	}{
		{"private key", "private key", "-----BEGIN " + "PRIVATE KEY-----\n" + fake64 + "\n" + fake64 + "\n-----END " + "PRIVATE KEY-----"},
		{"RSA private key with escaped newlines", "private key", "-----BEGIN RSA " + `PRIVATE KEY-----\n` + fake64 + `\n`},
		{"encrypted private key with headers", "private key", "-----BEGIN RSA " + "PRIVATE KEY-----\nProc-Type: 4,ENCRYPTED\nDEK-Info: AES-256-CBC,0123456789ABCDEF0123456789ABCDEF\n\n" + fake64},
		{"OpenSSH private key", "private key", "-----BEGIN OPENSSH " + "PRIVATE KEY-----\n" + fake64},
		{"PGP private key", "private key", "-----BEGIN PGP " + "PRIVATE KEY BLOCK-----\nComment: made by bob@example.com\n\n" + fake64},

		{"classic personal access token", "GitHub token", "ghp" + "_" + fake36},
		{"OAuth token", "GitHub token", "gho" + "_" + fake36},
		{"app user token", "GitHub token", "ghu" + "_" + fake36},
		{"refresh token", "GitHub token", "ghr" + "_" + fake36 + fake36},
		{"legacy installation token", "GitHub token", "ghs" + "_" + fake36},
		{"stateless installation token", "GitHub token", "ghs" + "_1234567_eyJ" + fake36 + ".eyJ" + fake36 + "." + fake36},
		{"fine-grained token", "GitHub token", "github" + "_pat_" + fake36[:22] + "_" + fake36 + fake36[:23]},
		{"GitLab personal access token", "GitLab token", "gl" + "pat-" + fake36[:20]},
		{"GitLab routable token", "GitLab token", "gl" + "pat-" + fake36 + ".01.0a1b2c3d4"},
		{"GitLab runner token", "GitLab token", "gl" + "rt-" + fake36[:20]},
		{"npm token", "npm token", "npm" + "_" + fake36},

		{"long-term AWS key", "AWS access key ID", "AK" + "IA" + "Q3EGR5T7YHUJ2K4L"},
		{"temporary AWS key", "AWS access key ID", "AS" + "IA" + "Q3EGR5T7YHUJ2K4L"},
		{"Google API key", "Google API key", "AI" + "za" + fake36[:35]},

		{"OpenAI project key", "OpenAI API key", "sk-" + "proj-" + fake36 + "_-" + fake36},
		{"OpenAI service account key", "OpenAI API key", "sk-" + "svcacct-" + fake36 + fake36},
		{"OpenAI admin key", "OpenAI API key", "sk-" + "admin-" + fake36 + fake36},
		{"OpenAI legacy key", "OpenAI API key", "sk-" + fake36 + fake36[:12]},
		{"Anthropic API key", "Anthropic API key", "sk-" + "ant-api03-" + fake36 + "-" + fake36 + "_AA"},

		{"Slack bot token", "Slack token", "xo" + "xb-1234567890-1234567890123-" + fake36[:24]},
		{"Slack user token", "Slack token", "xo" + "xp-1234567890-1234567890-1234567890-" + fake36[:32]},
		{"Slack app token", "Slack token", "xa" + "pp-1-A0123456789-1234567890-" + fake36},
		{"Slack rotated token", "Slack token", "xo" + "xe.xo" + "xb-1-" + fake36},
		{"Slack refresh token", "Slack token", "xo" + "xe-1-" + fake36},
		{"Slack webhook", "Slack webhook URL", "https://hooks.slack" + ".com/services/T0123ABCD/B0123ABCD/" + fake36[:24]},

		{"Stripe secret key", "Stripe key", "sk" + "_live_" + fake36[:24]},
		{"Stripe restricted key", "Stripe key", "rk" + "_live_" + fake36},
		{"Stripe organization key", "Stripe key", "sk" + "_org_live_" + fake36},
		{"Stripe webhook secret", "webhook signing secret", "wh" + "sec_" + fake36[:32]},

		{"URL password", "URL with an embedded password", "postgres://app:hunter2" + "@db.acme.internal:5432/app"},
		{"URL password without a user", "URL with an embedded password", "redis://:hunter2" + "@cache.acme.internal"},
		{"URL password with an unescaped at sign", "URL with an embedded password", "https://bob:hun@ter2" + "@acme.internal/x"},
		{"URL password equal to the user, off the machine", "URL with an embedded password", "postgres://app:app" + "@db/app"},
		{"URL password with one remote host in the list", "URL with an embedded password", "postgres://app:hunter2" + "@localhost:5432,db.acme.internal:5432/app"},
		{"URL password between two bracketed parts", "URL with an embedded password", "postgres://app:[a]hunter2[b]" + "@db.acme.internal/app"},
		{"URL password between two variables", "URL with an embedded password", "postgres://app:${A}hunter2${B}" + "@db.acme.internal/app"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, content := range []string{
				tc.secret,
				"Deploys use " + tc.secret + ", rotated monthly",
				`KEY="` + tc.secret + `"`,
			} {
				err := StoreFactInput{Content: content}.RejectSecrets()
				assertSecretError(t, err, "content", tc.kind, tc.secret)
			}
		})
	}
}

// assertSecretError checks err is an ErrInvalidInput that names field and kind
// and gives away no 8-character piece of the secret beyond what the kind says.
func assertSecretError(t *testing.T, err error, field, kind, secret string) {
	t.Helper()
	if !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("got %v, want ErrInvalidInput", err)
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, field+" contains ") || !strings.Contains(msg, kind) || !strings.Contains(msg, "reference") {
		t.Fatalf("error %q should name field %q and kind %q and ask for a reference", msg, field, kind)
	}
	for i := 0; i+8 <= len(secret); i++ {
		if strings.Contains(msg, secret[i:i+8]) {
			t.Fatalf("error %q leaks part of the secret", msg)
		}
	}
}

func TestRejectSecretsAllowsNearMisses(t *testing.T) {
	cases := map[string]string{
		"plain fact":                "Checkout requires pgxpool max 20 connections per pod",
		"secret reference":          "The Stripe key lives in vault at kv/checkout/stripe, exported as STRIPE_SECRET_KEY",
		"generic assignment":        "password=hunter2 api_key=abcdef token: 12345",
		"prefix alone":              "GitHub tokens start with ghp_ or github_pat_, OpenAI keys with sk-proj-, AWS IDs with AKIA",
		"short GitHub token":        "ghp" + "_" + fake36[:35],
		"prefix inside a word":      "xghp" + "_" + fake36,
		"short AWS ID":              "AK" + "IA" + "Q3EGR5T7YHUJ2K4",
		"overlong AWS ID":           "AK" + "IA" + "Q3EGR5T7YHUJ2K4LMN",
		"AWS documentation example": "AK" + "IA" + "IOSFODNN7EXAMPLE",
		"masked token":              "ghp" + "_" + strings.Repeat("x", 36),
		"masked Slack webhook":      "https://hooks.slack" + ".com/services/T00000000/B00000000/" + strings.Repeat("X", 24),
		"git commit":                "Fixed in da32bd3f0c1e2d3c4b5a69788796a5b4c3d2e1f0",
		"hyphenated words":          "xoxb-token-rotation-runbook-for-the-payments-team risk-assessment",
		"kebab name after sk":       "task-" + fake36 + fake36,
		"Stripe publishable key":    "pk" + "_live_" + fake36,
		"Stripe test key":           "sk" + "_test_" + fake36,
		"public key":                "-----BEGIN PUBLIC KEY-----\n" + fake64,
		"certificate":               "-----BEGIN CERTIFICATE-----\n" + fake64,
		"private key header alone":  "The file must start with -----BEGIN " + "PRIVATE KEY----- on its own line",
		"elided private key":        "-----BEGIN " + "PRIVATE KEY-----\n...\n-----END " + "PRIVATE KEY-----",

		"this repo's DSN":           "postgres://punkrecords:punkrecords@localhost:5432/punkrecords?sslmode=disable",
		"this repo's compose DSN":   "postgres://${POSTGRES_USER:-punkrecords}:${POSTGRES_PASSWORD:-punkrecords}@postgres:5432/${POSTGRES_DB:-punkrecords}",
		"loopback IPv4":             "redis://:hunter2@127.0.0.1:6379/0",
		"loopback IPv6":             "redis://:hunter2@[::1]:6379/0",
		"loopback at sentence end":  "Connect to postgres://app:hunter2@localhost.",
		"several loopback hosts":    "postgres://app:hunter2@localhost:5432,127.0.0.1:5433/app",
		"documentation host":        "https://bob:hunter2@db.example.com/x",
		"environment variable":      "postgres://app:$DB_PASSWORD@db.acme.internal/app",
		"angle-bracket placeholder": "postgres://app:<password>@db.acme.internal/app",
		"brace placeholder":         "postgres://app:{password}@db.acme.internal/app",
		"template placeholder":      "postgres://app:{{password}}@db.acme.internal/app",
		"workflow placeholder":      "postgres://app:${{secrets.DB}}@db.acme.internal/app",
		"bracket placeholder":       "postgres://app:[YOUR-PASSWORD]@db.acme.internal/app",
		"word placeholder":          "postgres://user:password@db.acme.internal/app",
		"masked password":           "postgres://app:****@db.acme.internal/app",
		"Go redacted password":      "postgres://app:xxxxx@db.acme.internal/app",

		"URL user only":    "ssh://git@github.com:22/acme/repo.git",
		"URL port":         "https://acme.internal:8443/a@b",
		"at sign in query": "https://acme.internal:8443?owner=bob@acme.internal",
		"scp-style remote": "git@github.com:acme/repo.git",
		"image digest":     "docker://alpine:3.20@sha256:" + strings.Repeat("0a", 32),
		"email after URL":  "See https://acme.internal:8443 or mail bob@acme.internal",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			if err := (StoreFactInput{Content: content}).RejectSecrets(); err != nil {
				t.Fatalf("RejectSecrets(%q) = %v, want nil", content, err)
			}
		})
	}
}

// A placeholder must not hide a real secret next to it.
func TestRejectSecretsLooksPastPlaceholders(t *testing.T) {
	token := "ghp" + "_" + fake36
	err := StoreFactInput{Content: "not ghp" + "_" + strings.Repeat("x", 36) + " but " + token}.RejectSecrets()
	assertSecretError(t, err, "content", "GitHub token", token)

	dsn := "postgres://app:hunter2" + "@db.acme.internal/app"
	err = StoreFactInput{Content: "local postgres://a:b@localhost/x, prod " + dsn}.RejectSecrets()
	assertSecretError(t, err, "content", "URL with an embedded password", dsn)
}

func TestRejectSecretsChecksEveryField(t *testing.T) {
	token := "ghp" + "_" + fake36
	cases := []struct {
		name, field string
		in          StoreFactInput
	}{
		{"content", "content", StoreFactInput{Content: token}},
		{"summary", "summary", StoreFactInput{Content: "ok", Summary: token}},
		{"tag", "tags[1]", StoreFactInput{Content: "ok", Tags: []string{"ci", token}}},
		{"metadata value", "metadata.token", StoreFactInput{Content: "ok", Metadata: map[string]any{"token": token}}},
		{"nested metadata value", "metadata.ci.steps[1].env", StoreFactInput{Content: "ok", Metadata: map[string]any{
			"ci": map[string]any{"steps": []any{1.5, map[string]any{"env": token}, nil, true}},
		}}},
		{"typed metadata slice", "metadata.env[1]", StoreFactInput{Content: "ok", Metadata: map[string]any{"env": []string{"ok", token}}}},
		{"typed metadata map", "metadata.env.token", StoreFactInput{Content: "ok", Metadata: map[string]any{"env": map[string]string{"token": token}}}},
		{"source URL", "sources[1].url", StoreFactInput{Content: "ok", Sources: []Source{{URL: "https://wiki.test"}, {URL: "https://wiki.test/?t=" + token}}}},
		{"source repository", "sources[0].repo", StoreFactInput{Content: "ok", Sources: []Source{{Repo: "https://" + token + "@github.com/acme/app"}}}},
		{"metadata key", "a key in metadata", StoreFactInput{Content: "ok", Metadata: map[string]any{token: "x"}}},
		{"nested metadata key", "a key in metadata.ci", StoreFactInput{Content: "ok", Metadata: map[string]any{
			"ci": map[string]any{token: token},
		}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertSecretError(t, tc.in.RejectSecrets(), tc.field, "GitHub token", token)
		})
	}
}

// A token is found wherever it sits in the text, and its value is never quoted.
func TestRejectSecretsFindsTokenAnywhere(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		token := "ghp" + "_" + rapid.StringMatching(`[a-wyzA-DF-WYZ0-9]{36}`).Draw(rt, "token")
		before := rapid.StringMatching(`([ -~\n]{0,40}[ \n"'=(:/_-])?`).Draw(rt, "before")
		after := rapid.StringMatching(`([ \n"',.)/-][ -~\n]{0,40})?`).Draw(rt, "after")
		err := StoreFactInput{Content: before + token + after}.RejectSecrets()
		if !errors.Is(err, ErrInvalidInput) {
			rt.Fatalf("got %v, want ErrInvalidInput", err)
		}
		if strings.Contains(err.Error(), token[4:]) {
			rt.Fatalf("error %q leaks the token", err)
		}
	})
}
