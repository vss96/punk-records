package domain

import (
	"errors"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestParseKeyName(t *testing.T) {
	for _, ok := range []string{"checkout-agents", " a ", "0.b_c", strings.Repeat("a", 63)} {
		if got, err := ParseKeyName(ok); err != nil || got != strings.TrimSpace(ok) {
			t.Errorf("ParseKeyName(%q) = %q, %v", ok, got, err)
		}
	}
	for _, bad := range []string{"", " ", "Checkout", "-a", "a b", "a=b", "a/b", strings.Repeat("a", 64)} {
		if _, err := ParseKeyName(bad); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ParseKeyName(%q): want ErrInvalidInput, got %v", bad, err)
		}
	}
}

// A key pasted into a fact is caught like any other credential.
func TestNewSecretIsRandomAndRecognised(t *testing.T) {
	a, b := NewSecret(), NewSecret()
	if a == b || HashSecret(a) == HashSecret(b) {
		t.Fatal("two new secrets are the same")
	}
	if err := (StoreFactInput{Content: "use " + a + " for checkout"}).RejectSecrets(); !errors.Is(err, ErrInvalidInput) || strings.Contains(err.Error(), a) {
		t.Errorf("RejectSecrets: got %v, want ErrInvalidInput without the secret", err)
	}
}

// A Principal nobody set must not be able to do anything.
func TestZeroPrincipalMayDoNothing(t *testing.T) {
	var p Principal
	_, confineErr := p.Confine(CallerContext{CompanySlug: "acme"})
	for name, err := range map[string]error{
		"confine": confineErr,
		"admin":   p.CheckAdmin(),
		"change":  p.CheckChange(TeamScope(uuid.Nil)),
		"verify":  p.CheckVerify(CompanyScope()),
	} {
		if !errors.Is(err, ErrForbidden) {
			t.Errorf("%s: want ErrForbidden, got %v", name, err)
		}
	}
}

func TestConfine(t *testing.T) {
	p := Principal{Role: RoleMember, CompanySlug: "acme", TeamSlug: "checkout"}
	for name, tc := range map[string]struct{ in, want CallerContext }{
		"fills company and team":     {CallerContext{User: "dana"}, CallerContext{CompanySlug: "acme", TeamSlug: "checkout", User: "dana"}},
		"keeps another team to read": {CallerContext{CompanySlug: " acme ", TeamSlug: "refunds"}, CallerContext{CompanySlug: "acme", TeamSlug: "refunds"}},
		"leaves a unit on its own":   {CallerContext{UnitSlug: "growth"}, CallerContext{CompanySlug: "acme", UnitSlug: "growth"}},
	} {
		if got, err := p.Confine(tc.in); err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v; want %+v", name, got, err, tc.want)
		}
	}
	if _, err := p.Confine(CallerContext{CompanySlug: "globex"}); !errors.Is(err, ErrForbidden) {
		t.Errorf("another company: want ErrForbidden, got %v", err)
	}
}
