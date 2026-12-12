package domain

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
)

// ScopeType identifies the level of the matrix hierarchy a fact belongs to.
type ScopeType string

const (
	ScopeTeam     ScopeType = "team"
	ScopeUnit     ScopeType = "unit"
	ScopeFunction ScopeType = "function"
	ScopeCompany  ScopeType = "company"
)

// Valid reports whether s is a recognized ScopeType.
func (s ScopeType) Valid() bool {
	switch s {
	case ScopeTeam, ScopeUnit, ScopeFunction, ScopeCompany:
		return true
	default:
		return false
	}
}

// ParseScopeType trims raw and returns it as a ScopeType, or ErrInvalidInput if it names no scope.
func ParseScopeType(raw string) (ScopeType, error) {
	s := ScopeType(strings.TrimSpace(raw))
	if !s.Valid() {
		return "", fmt.Errorf("invalid scope_type %q: %w", raw, ErrInvalidInput)
	}
	return s, nil
}

// Scope is the exact place in the org hierarchy a fact lives: a ScopeType plus
// the ID of the team, unit, or function at that level. Company scope carries no
// entity ID because every fact already belongs to exactly one company.
//
// Build a Scope with TeamScope, UnitScope, FunctionScope, CompanyScope,
// ScopeFromColumns, or ResolvedContext.Scope. The fields are unexported so a
// Scope can never pair a type with the wrong ID. The zero Scope is invalid
// and IsZero reports it.
//
// Scope is comparable: two Scopes are equal when they name the same place.
type Scope struct {
	typ ScopeType
	id  uuid.UUID
}

// TeamScope returns the scope of the team with the given ID.
func TeamScope(teamID uuid.UUID) Scope { return Scope{typ: ScopeTeam, id: teamID} }

// UnitScope returns the scope of the unit with the given ID.
func UnitScope(unitID uuid.UUID) Scope { return Scope{typ: ScopeUnit, id: unitID} }

// FunctionScope returns the scope of the function with the given ID.
func FunctionScope(functionID uuid.UUID) Scope { return Scope{typ: ScopeFunction, id: functionID} }

// CompanyScope returns the company-wide scope.
func CompanyScope() Scope { return Scope{typ: ScopeCompany} }

// Type returns the scope's level.
func (s Scope) Type() ScopeType { return s.typ }

// IsZero reports whether s is the invalid zero Scope.
func (s Scope) IsZero() bool { return s.typ == "" }

// EntityID returns the ID of the team, unit, or function the scope names.
// ok is false for company scope (and the zero Scope).
func (s Scope) EntityID() (id uuid.UUID, ok bool) {
	switch s.typ {
	case ScopeTeam, ScopeUnit, ScopeFunction:
		return s.id, true
	default:
		return uuid.Nil, false
	}
}

// Columns returns s in its stored form: the (team_id, unit_id, function_id)
// triple, where at most one entry is non-nil and it matches the scope type.
func (s Scope) Columns() (teamID, unitID, functionID *uuid.UUID) {
	id := s.id
	switch s.typ {
	case ScopeTeam:
		return &id, nil, nil
	case ScopeUnit:
		return nil, &id, nil
	case ScopeFunction:
		return nil, nil, &id
	default:
		return nil, nil, nil
	}
}

// ScopeFromColumns rebuilds a Scope from its stored form. It rejects any
// combination that breaks the single-scope rule: the column matching typ must
// be set and the other two must be nil (all three nil for company scope).
func ScopeFromColumns(typ ScopeType, teamID, unitID, functionID *uuid.UUID) (Scope, error) {
	set := func(p *uuid.UUID) bool { return p != nil }
	switch {
	case typ == ScopeTeam && set(teamID) && !set(unitID) && !set(functionID):
		return TeamScope(*teamID), nil
	case typ == ScopeUnit && !set(teamID) && set(unitID) && !set(functionID):
		return UnitScope(*unitID), nil
	case typ == ScopeFunction && !set(teamID) && !set(unitID) && set(functionID):
		return FunctionScope(*functionID), nil
	case typ == ScopeCompany && !set(teamID) && !set(unitID) && !set(functionID):
		return CompanyScope(), nil
	default:
		return Scope{}, fmt.Errorf("scope_type %q does not match the set team_id/unit_id/function_id columns: %w", typ, ErrInvalidInput)
	}
}

// String renders s as "team:<id>", "unit:<id>", "function:<id>", or "company".
func (s Scope) String() string {
	if id, ok := s.EntityID(); ok {
		return string(s.typ) + ":" + id.String()
	}
	if s.typ == ScopeCompany {
		return string(ScopeCompany)
	}
	return "<zero scope>"
}
