package domain

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Role is what an API key may do (ADR-0021). Every role reads all of its
// company's facts; they differ in what they may change.
type Role string

const (
	// RoleMember changes its own team's facts.
	RoleMember Role = "member"
	// RoleMaintainer also changes its company's unit, function, and company facts.
	RoleMaintainer Role = "maintainer"
	// RoleAdmin does everything, in every company, and belongs to no team.
	RoleAdmin Role = "admin"
)

// ParseRole trims raw and returns it as a Role, or ErrInvalidInput if it names no role.
func ParseRole(raw string) (Role, error) {
	switch r := Role(strings.TrimSpace(raw)); r {
	case RoleMember, RoleMaintainer, RoleAdmin:
		return r, nil
	default:
		return "", fmt.Errorf("invalid role %q (supported: member, maintainer, admin): %w", raw, ErrInvalidInput)
	}
}

// keyName is the form of a key's name. Facts show the name next to stored text,
// so it holds nothing that could be read as another field.
var keyName = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)

// ParseKeyName trims raw and returns it, or ErrInvalidInput if it can't name a key.
func ParseKeyName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if !keyName.MatchString(name) {
		return "", fmt.Errorf("invalid key name %q: use up to 63 lowercase letters, digits, '.', '_', or '-', starting with a letter or digit: %w", raw, ErrInvalidInput)
	}
	return name, nil
}

// SecretHash is the SHA-256 of a key's secret, which is all a store keeps of it.
// The secret is 256 random bits, so it needs no salt or slow hash.
type SecretHash [sha256.Size]byte

// HashSecret returns the hash a key with the given secret is stored under.
func HashSecret(secret string) SecretHash { return sha256.Sum256([]byte(secret)) }

var keySecret = regexp.MustCompile(`^punk_[0-9a-f]{64}$`)

// IsKeySecret reports whether s has the form of a secret NewSecret returns.
func IsKeySecret(s string) bool { return keySecret.MatchString(s) }

// NewSecret returns a new random secret. RejectSecrets recognises its form.
func NewSecret() string {
	var b [32]byte
	_, _ = rand.Read(b[:]) // never fails: crypto/rand aborts the program instead
	return "punk_" + hex.EncodeToString(b[:])
}

// APIKey is a named key as read back from a store. The secret itself is not
// kept anywhere. An admin key has no company or team; any other key has both.
type APIKey struct {
	ID          uuid.UUID  `json:"id"`
	Name        string     `json:"name"`
	Role        Role       `json:"role"`
	CompanyID   uuid.UUID  `json:"-"`
	CompanySlug string     `json:"company,omitempty"`
	TeamID      uuid.UUID  `json:"-"`
	TeamSlug    string     `json:"team,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	RevokedAt   *time.Time `json:"revoked_at,omitempty"`
}

// NewAPIKey is a validated key ready to be written to a store. CompanySlug and
// TeamSlug are both empty for an admin key and both set for any other.
type NewAPIKey struct {
	Name        string
	Role        Role
	CompanySlug string
	TeamSlug    string
	SecretHash  SecretHash
}

// CreateKeyInput is the raw request to create an API key.
type CreateKeyInput struct {
	Name        string `json:"name"`
	Role        string `json:"role"`
	CompanySlug string `json:"company,omitempty"`
	TeamSlug    string `json:"team,omitempty"`
}

// CreatedKey is a new key together with its secret, which can't be read again.
type CreatedKey struct {
	Key    APIKey `json:"key"`
	Secret string `json:"secret"`
}

// Principal is who a request was authenticated as, and so what it may do. The
// zero Principal may do nothing.
type Principal struct {
	// ID tells one credential from another. It is empty when punkd runs without
	// authentication.
	ID string
	// KeyName is empty for PUNK_API_KEY and without authentication.
	KeyName     string
	Role        Role
	CompanyID   uuid.UUID
	CompanySlug string
	TeamID      uuid.UUID
	TeamSlug    string
}

// Unauthenticated is every caller of a punkd that runs without authentication:
// one that may do everything.
func Unauthenticated() Principal { return Principal{Role: RoleAdmin} }

// RootPrincipal is the holder of PUNK_API_KEY.
func RootPrincipal() Principal { return Principal{ID: "root", Role: RoleAdmin} }

// Principal returns who a request made with k is.
func (k APIKey) Principal() Principal {
	return Principal{
		ID:          k.ID.String(),
		KeyName:     k.Name,
		Role:        k.Role,
		CompanyID:   k.CompanyID,
		CompanySlug: k.CompanySlug,
		TeamID:      k.TeamID,
		TeamSlug:    k.TeamSlug,
	}
}

// Confine checks a caller context against p and fills in what p implies. A
// member or maintainer key always acts in its own company: naming another is
// ErrForbidden. Its team is the default when c names neither a team nor a unit;
// naming another team is allowed, since reading is open within the company.
func (p Principal) Confine(c CallerContext) (CallerContext, error) {
	switch p.Role {
	case RoleAdmin:
		return c, nil
	case RoleMember, RoleMaintainer:
	default:
		return CallerContext{}, ErrForbidden
	}
	if company := strings.TrimSpace(c.CompanySlug); company != "" && company != p.CompanySlug {
		return CallerContext{}, fmt.Errorf("key %q belongs to company %q, so it can't be used for %q: %w", p.KeyName, p.CompanySlug, company, ErrForbidden)
	}
	c.CompanySlug = p.CompanySlug
	if strings.TrimSpace(c.TeamSlug) == "" && strings.TrimSpace(c.UnitSlug) == "" {
		c.TeamSlug = p.TeamSlug
	}
	return c, nil
}

// CheckAdmin reports ErrForbidden unless p is an admin.
func (p Principal) CheckAdmin() error {
	if p.Role != RoleAdmin {
		return fmt.Errorf("this needs an admin key: %w", ErrForbidden)
	}
	return nil
}

// MustPropose reports whether a fact p stores in scope waits for review: a
// member's fact for more than one team does.
func (p Principal) MustPropose(scope Scope) bool {
	return p.Role == RoleMember && scope.Type() != ScopeTeam
}

// CheckChange reports ErrForbidden unless p may add, supersede, archive, or
// review facts in scope, which must be in a company Confine let p act in.
func (p Principal) CheckChange(scope Scope) error {
	switch p.Role {
	case RoleAdmin:
		return nil
	case RoleMember, RoleMaintainer:
	default:
		return ErrForbidden
	}
	if scope.Type() == ScopeTeam {
		return p.checkOwnTeam(scope)
	}
	if p.Role != RoleMaintainer {
		return fmt.Errorf("key %q is a member key, so it can't change or review a %s fact; that needs a maintainer key: %w", p.KeyName, scope.Type(), ErrForbidden)
	}
	return nil
}

// CheckVerify reports ErrForbidden unless p may verify facts in scope: those of
// its own team, and the wider ones its team also relies on.
func (p Principal) CheckVerify(scope Scope) error {
	switch p.Role {
	case RoleAdmin:
		return nil
	case RoleMember, RoleMaintainer:
	default:
		return ErrForbidden
	}
	if scope.Type() == ScopeTeam {
		return p.checkOwnTeam(scope)
	}
	return nil
}

func (p Principal) checkOwnTeam(scope Scope) error {
	if scope != TeamScope(p.TeamID) {
		return fmt.Errorf("key %q belongs to team %q, so it can't change another team's facts: %w", p.KeyName, p.TeamSlug, ErrForbidden)
	}
	return nil
}
