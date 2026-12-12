package domain

import (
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

// ResolvedContext holds validated UUIDs and slugs for a caller's organizational path.
type ResolvedContext struct {
	CompanyID    uuid.UUID  `json:"company_id"`
	CompanySlug  string     `json:"company_slug"`
	TeamID       *uuid.UUID `json:"team_id,omitempty"`
	TeamSlug     string     `json:"team_slug,omitempty"`
	UnitID       *uuid.UUID `json:"unit_id,omitempty"`
	UnitSlug     string     `json:"unit_slug,omitempty"`
	FunctionID   *uuid.UUID `json:"function_id,omitempty"`
	FunctionSlug string     `json:"function_slug,omitempty"`
}
