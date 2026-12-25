package cli

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/vss96/punk-records/internal/domain"
)

func TestKeysWorkflow(t *testing.T) {
	env := map[string]string{"PUNK_URL": "http://punk.test", "PUNK_API_KEY": "root", "PUNK_COMPANY": "acme", "PUNK_TEAM": "checkout"}
	app, stdout, stderr := newTestApp(t, "root", env)
	run := func(args ...string) (int, string, string) {
		stdout.Reset()
		stderr.Reset()
		return app.Run(context.Background(), args), stdout.String(), stderr.String()
	}
	app.Stdin = strings.NewReader("company: {slug: acme, name: Acme}\nunits: [{slug: payments, name: Payments, teams: [{slug: checkout, name: Checkout}]}]\n")
	if code, _, errOut := run("org", "apply", "-f", "-"); code != 0 {
		t.Fatalf("org apply: %s", errOut)
	}

	if code, out, _ := run("keys", "list"); code != 0 || out != "No keys.\n" {
		t.Errorf("empty list: code=%d out=%q", code, out)
	}
	// The secret is alone on stdout, and the role defaults to the least.
	code, out, errOut := run("keys", "create", "checkout-agents")
	secret := strings.TrimSpace(out)
	if code != 0 || secret == "" || strings.ContainsAny(secret, " \n") || !strings.Contains(errOut, "Created member key checkout-agents (acme/checkout)") {
		t.Fatalf("create: code=%d out=%q err=%q", code, out, errOut)
	}
	// The team in the environment doesn't get in the way of an admin key.
	if code, _, errOut := run("keys", "create", "ops", "--role", "admin"); code != 0 || !strings.Contains(errOut, "every company") {
		t.Errorf("create admin: code=%d err=%q", code, errOut)
	}
	if code, _, _ := run("keys", "create", "ops2", "--role", "admin", "--team", "checkout"); code != 1 {
		t.Errorf("admin key with --team: code=%d, want 1", code)
	}

	// Nobody can read a secret again, so losing it has to be an error.
	for _, args := range [][]string{{"keys", "create", "lost"}, {"keys", "create", "lost-json", "--json"}} {
		app.Stdout = failingWriter{}
		code, _, errOut := run(args...)
		app.Stdout = stdout
		if code != 1 || !strings.Contains(errOut, "key "+args[2]+" was created, but its secret could not be written") {
			t.Errorf("%v with stdout closed: code=%d err=%q", args, code, errOut)
		}
		run("keys", "revoke", args[2])
	}

	env["PUNK_API_KEY"] = secret
	if code, _, errOut := run("store", "Checkout deploys on Tuesdays"); code != 0 {
		t.Errorf("store with the new key: %s", errOut)
	}
	if code, out, _ := run("list"); code != 0 || !strings.Contains(out, "key=checkout-agents") {
		t.Errorf("list: code=%d out=%q", code, out)
	}
	if code, _, errOut := run("keys", "list"); code != 1 || !strings.Contains(errOut, "forbidden") {
		t.Errorf("keys list with a member key: code=%d err=%q", code, errOut)
	}
	env["PUNK_API_KEY"] = "root"

	if code, out, _ := run("keys", "revoke", "checkout-agents"); code != 0 || out != "Revoked key checkout-agents\n" {
		t.Errorf("revoke: code=%d out=%q", code, out)
	}
	code, out, _ = run("keys", "list", "--json")
	var keys []domain.APIKey
	if err := json.Unmarshal([]byte(out), &keys); code != 0 || err != nil || len(keys) != 4 || keys[0].RevokedAt == nil || keys[3].RevokedAt != nil {
		t.Errorf("list --json: code=%d err=%v out=%s", code, err, out)
	}
	if code, out, _ := run("keys", "list"); code != 0 || !strings.Contains(out, ", revoked ") {
		t.Errorf("list: code=%d out=%q", code, out)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("broken pipe") }
