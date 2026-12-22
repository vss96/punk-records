package orgsync

import (
	"context"
	"strings"
	"testing"

	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
	"go.yaml.in/yaml/v3"
)

func TestParseAndApplyYAMLAndJSON(t *testing.T) {
	ctx := context.Background()
	svc := service.New(memory.New(), embedder.NewLocalHash(256))

	yamlDoc := `
company:
  slug: acme
  name: Acme Corp
units:
  - slug: payments
    name: Payments Unit
    teams:
      - slug: checkout
        name: Checkout Team
  - slug: growth
teams:
  - unit_slug: growth
    slug: onboarding
functions:
  - slug: engineering
    name: Engineering
`
	spec, err := Parse([]byte(yamlDoc))
	if err != nil {
		t.Fatalf("Parse YAML: %v", err)
	}
	if spec.Units[1].Name != "growth" {
		t.Fatalf("expected missing unit name to default to slug, got %q", spec.Units[1].Name)
	}

	summary, err := Apply(ctx, svc, spec)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if summary.Company != "acme" || summary.Units != 2 || summary.Teams != 2 || summary.Functions != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	// Re-applying must be idempotent.
	if _, err := Apply(ctx, svc, spec); err != nil {
		t.Fatalf("second Apply failed: %v", err)
	}

	h, err := svc.GetOrgHierarchy(ctx, "acme")
	if err != nil {
		t.Fatalf("GetOrgHierarchy: %v", err)
	}
	if len(h.Units) != 2 || len(h.Teams) != 2 || len(h.Functions) != 1 {
		t.Fatalf("unexpected hierarchy: %+v", h)
	}

	// Export back to YAML and re-parse.
	exported := FromHierarchy(h)
	raw, err := yaml.Marshal(exported)
	if err != nil {
		t.Fatalf("yaml.Marshal: %v", err)
	}
	reparsed, err := Parse(raw)
	if err != nil {
		t.Fatalf("Parse exported YAML: %v", err)
	}
	if reparsed.Company.Slug != "acme" || len(reparsed.Units) != 2 || len(reparsed.Functions) != 1 {
		t.Fatalf("unexpected reparsed spec: %+v", reparsed)
	}

	// JSON input must also parse cleanly.
	jsonDoc := `{"company":{"slug":"globex","name":"Globex"},"units":[{"slug":"core","teams":[{"slug":"api"}]}]}`
	jsonSpec, err := Parse([]byte(jsonDoc))
	if err != nil {
		t.Fatalf("Parse JSON: %v", err)
	}
	if _, err := Apply(ctx, svc, jsonSpec); err != nil {
		t.Fatalf("Apply JSON: %v", err)
	}
}

func TestParseValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		doc  string
		want string
	}{
		{"empty", "   ", "empty"},
		{"missing company", "units:\n  - slug: a\n", "company.slug is required"},
		{"unknown field", "company:\n  slug: acme\nbogus: true\n", "bogus"},
		{"dup unit", "company:\n  slug: acme\nunits:\n  - slug: a\n  - slug: a\n", "duplicate unit"},
		{"dup team across nested and flat", "company:\n  slug: acme\nunits:\n  - slug: a\n    teams:\n      - slug: t1\nteams:\n  - unit_slug: a\n    slug: t1\n", "duplicate team"},
		{"unknown unit_slug", "company:\n  slug: acme\nunits:\n  - slug: a\nteams:\n  - unit_slug: missing\n    slug: t1\n", "unknown unit_slug"},
		{"dup function", "company:\n  slug: acme\nfunctions:\n  - slug: eng\n  - slug: eng\n", "duplicate function"},
		{"multi-doc YAML", "company:\n  slug: acme\n---\ncompany:\n  slug: globex\n", "single YAML/JSON document"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.doc))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Parse(%s): err = %v, want substring %q", tc.name, err, tc.want)
			}
		})
	}
}
