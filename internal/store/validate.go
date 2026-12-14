package store

import (
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

// Field names a string argument for RequireTrimmed.
type Field struct {
	Name  string
	Value *string
}

// Req pairs a human-readable argument name (such as "company slug") with the
// argument, for RequireTrimmed.
func Req(name string, value *string) Field { return Field{Name: name, Value: value} }

// Opt pairs a human-readable argument name with an optional argument, for TrimOptional.
func Opt(name string, value *string) Field { return Field{Name: name, Value: value} }

// RequireTrimmed trims every field in place and returns ErrInvalidInput naming
// the first one left blank or containing a NUL byte (which PostgreSQL rejects
// in text parameters). Every Store adapter applies it to slugs and names, so
// they all accept and reject the same org input.
func RequireTrimmed(fields ...Field) error {
	for _, f := range fields {
		*f.Value = strings.TrimSpace(*f.Value)
	}
	for _, f := range fields {
		if *f.Value == "" {
			return fmt.Errorf("%s is required: %w", f.Name, domain.ErrInvalidInput)
		}
		if strings.ContainsRune(*f.Value, '\x00') {
			return fmt.Errorf("%s must not contain NUL bytes: %w", f.Name, domain.ErrInvalidInput)
		}
	}
	return nil
}

// TrimOptional trims every optional field in place and returns ErrInvalidInput
// if any contains a NUL byte. Empty values after trimming remain valid and
// mean "not in context".
func TrimOptional(fields ...Field) error {
	for _, f := range fields {
		*f.Value = strings.TrimSpace(*f.Value)
	}
	for _, f := range fields {
		if strings.ContainsRune(*f.Value, '\x00') {
			return fmt.Errorf("%s must not contain NUL bytes: %w", f.Name, domain.ErrInvalidInput)
		}
	}
	return nil
}

// CheckTeamUnit returns the ErrInvalidInput that ResolveContext reports when a
// caller names a unit that is not the named team's unit. An empty unitSlug
// matches any unit.
func CheckTeamUnit(teamSlug, teamUnitSlug, unitSlug string) error {
	if unitSlug != "" && teamUnitSlug != unitSlug {
		return fmt.Errorf("team %q belongs to unit %q, not %q: %w", teamSlug, teamUnitSlug, unitSlug, domain.ErrInvalidInput)
	}
	return nil
}

// CheckSupersedable returns the ErrConflict that InsertFact reports when the
// fact named by supersedes_fact_id is not active. Only an active fact can be
// superseded: a superseded fact already points at its replacement, and an
// archived one was retired on purpose, so neither may be rewritten.
func CheckSupersedable(id uuid.UUID, status domain.FactStatus) error {
	if status != domain.StatusActive {
		return fmt.Errorf("supersedes_fact_id %s is %s, not active: %w", id, status, domain.ErrConflict)
	}
	return nil
}
