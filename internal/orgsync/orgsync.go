// Package orgsync parses, validates, exports, and applies declarative organization
// hierarchy manifests (YAML or JSON) against Punk Records.
package orgsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/vss96/punk-records/internal/domain"
	"go.yaml.in/yaml/v3"
)

// OrgSpec is the declarative YAML/JSON representation of a company's matrix org hierarchy.
type OrgSpec struct {
	Company   EntitySpec   `yaml:"company" json:"company"`
	Units     []UnitSpec   `yaml:"units,omitempty" json:"units,omitempty"`
	Teams     []TeamSpec   `yaml:"teams,omitempty" json:"teams,omitempty"`
	Functions []EntitySpec `yaml:"functions,omitempty" json:"functions,omitempty"`
}

// EntitySpec identifies a company, unit, team, or function by slug and optional display name.
// When Name is omitted, Slug is used as the display name.
type EntitySpec struct {
	Slug string `yaml:"slug" json:"slug"`
	Name string `yaml:"name,omitempty" json:"name,omitempty"`
}

// UnitSpec defines a unit and optionally nests its child teams inline.
type UnitSpec struct {
	Slug  string       `yaml:"slug" json:"slug"`
	Name  string       `yaml:"name,omitempty" json:"name,omitempty"`
	Teams []EntitySpec `yaml:"teams,omitempty" json:"teams,omitempty"`
}

// TeamSpec defines a team referencing its parent unit by slug (used for flat teams lists).
type TeamSpec struct {
	UnitSlug string `yaml:"unit_slug" json:"unit_slug"`
	Slug     string `yaml:"slug" json:"slug"`
	Name     string `yaml:"name,omitempty" json:"name,omitempty"`
}

// Applier is the subset of api.Client / service.Service needed to apply an OrgSpec.
type Applier interface {
	UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error)
	UpsertUnit(ctx context.Context, companySlug, slug, name string) (*domain.Unit, error)
	UpsertTeam(ctx context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error)
	UpsertFunction(ctx context.Context, companySlug, slug, name string) (*domain.Function, error)
}

// ApplySummary reports how many entities were applied.
type ApplySummary struct {
	Company   string `json:"company"`
	Units     int    `json:"units"`
	Teams     int    `json:"teams"`
	Functions int    `json:"functions"`
}

// Parse decodes a YAML or JSON org manifest and validates its structure before any API calls.
func Parse(data []byte) (*OrgSpec, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, errors.New("org manifest is empty")
	}

	var spec OrgSpec
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("parse org manifest: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, errors.New("org manifest must contain a single YAML/JSON document")
	}
	if err := NormalizeAndValidate(&spec); err != nil {
		return nil, err
	}
	return &spec, nil
}

// NormalizeAndValidate trims fields, fills missing names from slugs, checks for
// duplicate slugs, and ensures every flat team references a declared unit.
func NormalizeAndValidate(spec *OrgSpec) error {
	if spec == nil {
		return errors.New("org spec is nil")
	}
	spec.Company.Slug = strings.TrimSpace(spec.Company.Slug)
	spec.Company.Name = defaultName(spec.Company.Slug, spec.Company.Name)
	if spec.Company.Slug == "" {
		return errors.New("company.slug is required")
	}

	unitSlugs := make(map[string]struct{}, len(spec.Units))
	teamSlugs := make(map[string]struct{})
	for i := range spec.Units {
		u := &spec.Units[i]
		u.Slug = strings.TrimSpace(u.Slug)
		u.Name = defaultName(u.Slug, u.Name)
		if u.Slug == "" {
			return fmt.Errorf("units[%d].slug is required", i)
		}
		if _, dup := unitSlugs[u.Slug]; dup {
			return fmt.Errorf("duplicate unit slug %q", u.Slug)
		}
		unitSlugs[u.Slug] = struct{}{}

		for j := range u.Teams {
			t := &u.Teams[j]
			t.Slug = strings.TrimSpace(t.Slug)
			t.Name = defaultName(t.Slug, t.Name)
			if t.Slug == "" {
				return fmt.Errorf("units[%d].teams[%d].slug is required", i, j)
			}
			if _, dup := teamSlugs[t.Slug]; dup {
				return fmt.Errorf("duplicate team slug %q", t.Slug)
			}
			teamSlugs[t.Slug] = struct{}{}
		}
	}

	for i := range spec.Teams {
		t := &spec.Teams[i]
		t.UnitSlug = strings.TrimSpace(t.UnitSlug)
		t.Slug = strings.TrimSpace(t.Slug)
		t.Name = defaultName(t.Slug, t.Name)
		if t.Slug == "" {
			return fmt.Errorf("teams[%d].slug is required", i)
		}
		if t.UnitSlug == "" {
			return fmt.Errorf("teams[%d].unit_slug is required for team %q", i, t.Slug)
		}
		if _, exists := unitSlugs[t.UnitSlug]; !exists {
			return fmt.Errorf("team %q references unknown unit_slug %q", t.Slug, t.UnitSlug)
		}
		if _, dup := teamSlugs[t.Slug]; dup {
			return fmt.Errorf("duplicate team slug %q", t.Slug)
		}
		teamSlugs[t.Slug] = struct{}{}
	}

	funcSlugs := make(map[string]struct{}, len(spec.Functions))
	for i := range spec.Functions {
		f := &spec.Functions[i]
		f.Slug = strings.TrimSpace(f.Slug)
		f.Name = defaultName(f.Slug, f.Name)
		if f.Slug == "" {
			return fmt.Errorf("functions[%d].slug is required", i)
		}
		if _, dup := funcSlugs[f.Slug]; dup {
			return fmt.Errorf("duplicate function slug %q", f.Slug)
		}
		funcSlugs[f.Slug] = struct{}{}
	}

	return nil
}

// Apply idempotently upserts the company, units, teams, and functions described by spec.
func Apply(ctx context.Context, client Applier, spec *OrgSpec) (*ApplySummary, error) {
	if err := NormalizeAndValidate(spec); err != nil {
		return nil, err
	}
	if _, err := client.UpsertCompany(ctx, spec.Company.Slug, spec.Company.Name); err != nil {
		return nil, fmt.Errorf("upsert company %q: %w", spec.Company.Slug, err)
	}

	summary := &ApplySummary{Company: spec.Company.Slug}
	for _, u := range spec.Units {
		if _, err := client.UpsertUnit(ctx, spec.Company.Slug, u.Slug, u.Name); err != nil {
			return nil, fmt.Errorf("upsert unit %q: %w", u.Slug, err)
		}
		summary.Units++
		for _, t := range u.Teams {
			if _, err := client.UpsertTeam(ctx, spec.Company.Slug, u.Slug, t.Slug, t.Name); err != nil {
				return nil, fmt.Errorf("upsert team %q in unit %q: %w", t.Slug, u.Slug, err)
			}
			summary.Teams++
		}
	}

	for _, t := range spec.Teams {
		if _, err := client.UpsertTeam(ctx, spec.Company.Slug, t.UnitSlug, t.Slug, t.Name); err != nil {
			return nil, fmt.Errorf("upsert team %q in unit %q: %w", t.Slug, t.UnitSlug, err)
		}
		summary.Teams++
	}

	for _, f := range spec.Functions {
		if _, err := client.UpsertFunction(ctx, spec.Company.Slug, f.Slug, f.Name); err != nil {
			return nil, fmt.Errorf("upsert function %q: %w", f.Slug, err)
		}
		summary.Functions++
	}

	return summary, nil
}

// FromHierarchy converts a live OrgHierarchy into a clean declarative OrgSpec
// with teams nested under their parent units.
func FromHierarchy(h *domain.OrgHierarchy) *OrgSpec {
	if h == nil {
		return nil
	}
	teamsByUnit := make(map[string][]EntitySpec)
	for _, t := range h.Teams {
		teamsByUnit[t.UnitSlug] = append(teamsByUnit[t.UnitSlug], EntitySpec{
			Slug: t.Slug,
			Name: t.Name,
		})
	}
	units := make([]UnitSpec, 0, len(h.Units))
	for _, u := range h.Units {
		units = append(units, UnitSpec{
			Slug:  u.Slug,
			Name:  u.Name,
			Teams: teamsByUnit[u.Slug],
		})
	}
	funcs := make([]EntitySpec, 0, len(h.Functions))
	for _, f := range h.Functions {
		funcs = append(funcs, EntitySpec{
			Slug: f.Slug,
			Name: f.Name,
		})
	}
	return &OrgSpec{
		Company:   EntitySpec{Slug: h.Company.Slug, Name: h.Company.Name},
		Units:     units,
		Functions: funcs,
	}
}

func defaultName(slug, name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return slug
	}
	return name
}
