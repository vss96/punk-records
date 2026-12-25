package store

import (
	"fmt"
	"maps"
	"slices"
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

// CheckArchivable returns the ErrConflict that ArchiveFact reports for a
// superseded fact: it is already retired, and marking it archived would hide
// that it was replaced. A proposed fact is one too, since only a review records
// who turned it down. Archiving an archived fact again is allowed.
func CheckArchivable(id uuid.UUID, status domain.FactStatus) error {
	if status == domain.StatusSuperseded {
		return fmt.Errorf("fact %s is already superseded, so it cannot be archived; archive its replacement if that is obsolete too: %w", id, domain.ErrConflict)
	}
	if status == domain.StatusProposed {
		return fmt.Errorf("fact %s waits for review, so it cannot be archived; reject it instead: %w", id, domain.ErrConflict)
	}
	return nil
}

// CheckReviewable returns the ErrConflict that ReviewFact reports for a fact
// that isn't waiting for review, or for approving one that has expired.
func CheckReviewable(id uuid.UUID, status domain.FactStatus, expired, approve bool) error {
	if status != domain.StatusProposed {
		return fmt.Errorf("fact %s is %s, not waiting for review: %w", id, status, domain.ErrConflict)
	}
	if expired && approve {
		return fmt.Errorf("fact %s has expired, so it cannot be approved: %w", id, domain.ErrConflict)
	}
	return nil
}

// CheckSupersedable reports why InsertFact may not supersede the fact id, whose
// scope and status are given, with a new fact in newScope.
//
// A fact in any other scope is ErrInvalidInput: a team's fact must not retire
// one the whole company, or another team, relies on (ADR-0014). It is checked
// first, since no change of status would make that write valid.
//
// A fact that is not active is ErrConflict. Only an active fact can be
// superseded: a superseded fact already points at its replacement, and an
// archived one was retired on purpose, so neither may be rewritten.
func CheckSupersedable(id uuid.UUID, scope domain.Scope, status domain.FactStatus, newScope domain.Scope) error {
	if scope != newScope {
		return fmt.Errorf("supersedes_fact_id %s is in scope %s, but the new fact is in %s; store the replacement in the same scope: %w", id, scope, newScope, domain.ErrInvalidInput)
	}
	if status != domain.StatusActive {
		return fmt.Errorf("supersedes_fact_id %s is %s, not active: %w", id, status, domain.ErrConflict)
	}
	return nil
}

// CheckVerifiable reports why VerifyFact may not verify the fact id. A retired
// or expired fact is ErrConflict. A commit for a repository that none of its
// file sources names is ErrInvalidInput: nothing would ever compare with it.
func CheckVerifiable(id uuid.UUID, status domain.FactStatus, expired bool, sources []domain.Source, commits map[string]string) error {
	if status != domain.StatusActive {
		return fmt.Errorf("fact %s is %s, not active, so it cannot be verified: %w", id, status, domain.ErrConflict)
	}
	if expired {
		return fmt.Errorf("fact %s has expired, so it cannot be verified; store it again if it still holds: %w", id, domain.ErrConflict)
	}
	for _, repo := range slices.Sorted(maps.Keys(commits)) {
		if !slices.ContainsFunc(sources, func(s domain.Source) bool { return s.Repo == repo }) {
			return fmt.Errorf("commits names %s, which no file source of fact %s is in: %w", repo, id, domain.ErrInvalidInput)
		}
	}
	return nil
}
