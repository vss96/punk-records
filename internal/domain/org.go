package domain

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// Company represents a top-level organization.
type Company struct {
	ID        uuid.UUID `json:"id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Unit represents a grouping of teams within a company (e.g. "payments", "core-infra").
type Unit struct {
	ID        uuid.UUID `json:"id"`
	CompanyID uuid.UUID `json:"company_id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Team represents a single team belonging to a unit within a company.
type Team struct {
	ID        uuid.UUID `json:"id"`
	CompanyID uuid.UUID `json:"company_id"`
	UnitID    uuid.UUID `json:"unit_id"`
	UnitSlug  string    `json:"unit_slug,omitempty"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Function represents a cross-cutting organizational discipline (e.g. "engineering", "product", "ops").
type Function struct {
	ID        uuid.UUID `json:"id"`
	CompanyID uuid.UUID `json:"company_id"`
	Slug      string    `json:"slug"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// OrgHierarchy describes the full matrix hierarchy of a company.
type OrgHierarchy struct {
	Company   Company    `json:"company"`
	Units     []Unit     `json:"units"`
	Teams     []Team     `json:"teams"`
	Functions []Function `json:"functions"`
}

// CallerContext carries the organizational identity and session provenance of an agent or user.
type CallerContext struct {
	CompanySlug  string `json:"company,omitempty"`
	TeamSlug     string `json:"team,omitempty"`
	UnitSlug     string `json:"unit,omitempty"`
	FunctionSlug string `json:"function,omitempty"`
	User         string `json:"user,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	Agent        string `json:"agent,omitempty"`
}

// Merge returns a copy of c where non-empty fields from override take precedence.
func (c CallerContext) Merge(override CallerContext) CallerContext {
	out := c
	if override.CompanySlug != "" {
		out.CompanySlug = override.CompanySlug
	}
	if override.TeamSlug != "" {
		out.TeamSlug = override.TeamSlug
	}
	if override.UnitSlug != "" {
		out.UnitSlug = override.UnitSlug
	}
	if override.FunctionSlug != "" {
		out.FunctionSlug = override.FunctionSlug
	}
	if override.User != "" {
		out.User = override.User
	}
	if override.SessionID != "" {
		out.SessionID = override.SessionID
	}
	if override.Agent != "" {
		out.Agent = override.Agent
	}
	return out
}

// OrgRef names one resolved org entity (team, unit, or function) by ID and slug.
type OrgRef struct {
	ID   uuid.UUID
	Slug string
}

// ResolvedContext is a CallerContext checked against the store: each level the
// caller named exists, and a team's unit is filled in from the team.
// A nil Team, Unit, or Function means the caller's context does not include it.
type ResolvedContext struct {
	CompanyID   uuid.UUID
	CompanySlug string
	Team        *OrgRef
	Unit        *OrgRef
	Function    *OrgRef
}

// Scope returns the caller's scope at level t. It returns ErrInvalidInput when
// the caller's context does not include that level (for example a team scope
// for a caller who named no team).
func (r ResolvedContext) Scope(t ScopeType) (Scope, error) {
	missing := func(level string) error {
		return fmt.Errorf("%s scope needs a %s in the caller context: %w", t, level, ErrInvalidInput)
	}
	switch t {
	case ScopeTeam:
		if r.Team == nil {
			return Scope{}, missing("team")
		}
		return TeamScope(r.Team.ID), nil
	case ScopeUnit:
		if r.Unit == nil {
			return Scope{}, missing("unit (or a team in that unit)")
		}
		return UnitScope(r.Unit.ID), nil
	case ScopeFunction:
		if r.Function == nil {
			return Scope{}, missing("function")
		}
		return FunctionScope(r.Function.ID), nil
	case ScopeCompany:
		return CompanyScope(), nil
	default:
		return Scope{}, fmt.Errorf("invalid scope_type %q: %w", t, ErrInvalidInput)
	}
}

// Path returns every scope on the caller's path, nearest first: team, unit,
// and function when the context includes them, then always company. This is
// the default set of scopes a weighted upward cascade searches.
func (r ResolvedContext) Path() []Scope {
	path := make([]Scope, 0, 4)
	for _, t := range []ScopeType{ScopeTeam, ScopeUnit, ScopeFunction} {
		if s, err := r.Scope(t); err == nil {
			path = append(path, s)
		}
	}
	return append(path, CompanyScope())
}
