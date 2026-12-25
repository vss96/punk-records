package cli

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/vss96/punk-records/internal/domain"
)

func (a *App) runKeys(ctx context.Context, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		_, _ = fmt.Fprint(a.Stdout, `Manage named API keys. Needs PUNK_API_KEY to be punkd's own key, or an admin key.

Usage:
  punk keys create <name> [--role member|maintainer|admin] [--company <slug>] [--team <slug>] [--json]
  punk keys list [--json]
  punk keys revoke <name> [--json]

Everyone reads all of their company's facts. A member key changes its own team's
facts; a maintainer key also changes unit, function, and company facts; an admin
key does everything, in every company.
`)
		return nil
	}
	switch args[0] {
	case "create":
		return a.runKeysCreate(ctx, args[1:])
	case "list":
		return a.runKeysList(ctx, args[1:])
	case "revoke":
		return a.runKeysRevoke(ctx, args[1:])
	default:
		return fmt.Errorf("unknown keys subcommand %q (supported: create, list, revoke)", args[0])
	}
}

func (a *App) runKeysCreate(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk keys create")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	role := fs.String("role", string(domain.RoleMember), "What the key may do: member, maintainer, or admin")
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("exactly one key name is required")
	}
	client, cfg, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}
	input := domain.CreateKeyInput{
		Name:        fs.Arg(0),
		Role:        *role,
		CompanySlug: cfg.DefaultContext.CompanySlug,
		TeamSlug:    cfg.DefaultContext.TeamSlug,
	}
	if strings.TrimSpace(*role) == string(domain.RoleAdmin) {
		// An admin key has neither, so only flags count here, for punkd to reject.
		input.CompanySlug, input.TeamSlug = cf.company, cf.team
	}
	created, err := client.CreateKey(ctx, input)
	if err != nil {
		return err
	}
	if *jsonOut {
		err = writeIndentedJSON(a.Stdout, created)
	} else {
		// Only the secret goes to stdout, so it can be piped into a secret store.
		printText(a.Stderr, "Created %s key %s (%s). Save it now: it can't be shown again.\n", created.Key.Role, created.Key.Name, keyTeam(created.Key))
		_, err = fmt.Fprintln(a.Stdout, escapeText(created.Secret))
	}
	if err != nil {
		return fmt.Errorf("key %s was created, but its secret could not be written, so revoke it and create another: %w", created.Key.Name, err)
	}
	return nil
}

func (a *App) runKeysList(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk keys list")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if err := requireNoPositionalArgs(fs); err != nil {
		return err
	}
	client, _, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}
	keys, err := client.ListKeys(ctx)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(a.Stdout, keys)
	}
	if len(keys) == 0 {
		_, _ = fmt.Fprintln(a.Stdout, "No keys.")
		return nil
	}
	for _, k := range keys {
		state := "created " + k.CreatedAt.UTC().Format(time.DateOnly)
		if k.RevokedAt != nil {
			state += ", revoked " + k.RevokedAt.UTC().Format(time.DateOnly)
		}
		printText(a.Stdout, "%s  %s  %s  %s\n", k.Name, k.Role, keyTeam(k), state)
	}
	return nil
}

func (a *App) runKeysRevoke(ctx context.Context, args []string) error {
	fs := a.newFlagSet("punk keys revoke")
	var cf commonFlags
	a.bindCommonFlags(fs, &cf)
	jsonOut := fs.Bool("json", false, "Output result as JSON")
	if err := parseFlagsInterspersed(fs, args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("exactly one key name is required")
	}
	client, _, err := a.resolveClientAndContext(cf)
	if err != nil {
		return err
	}
	key, err := client.RevokeKey(ctx, fs.Arg(0))
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeIndentedJSON(a.Stdout, key)
	}
	printText(a.Stdout, "Revoked key %s\n", key.Name)
	return nil
}

// keyTeam says where a key belongs, as company/team.
func keyTeam(k domain.APIKey) string {
	if k.Role == domain.RoleAdmin {
		return "every company"
	}
	return k.CompanySlug + "/" + k.TeamSlug
}
