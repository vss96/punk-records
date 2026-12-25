package storetest

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

// A key is found by its secret's hash until it is revoked, and its name is
// never free again. The store may hold other tests' keys.
func testAPIKeys(t *testing.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	prefix := "storetest-" + uuid.NewString()[:8]
	member := domain.NewAPIKey{
		Name:        prefix + "-member",
		Role:        domain.RoleMember,
		CompanySlug: o.company.Slug,
		TeamSlug:    o.teams[0].Slug,
		SecretHash:  domain.HashSecret(domain.NewSecret()),
	}
	admin := domain.NewAPIKey{Name: prefix + "-admin", Role: domain.RoleAdmin, SecretHash: domain.HashSecret(domain.NewSecret())}

	created, err := st.CreateAPIKey(ctx, member)
	if err != nil {
		t.Fatalf("CreateAPIKey: %v", err)
	}
	if created.ID == uuid.Nil || created.Name != member.Name || created.Role != domain.RoleMember ||
		created.CompanyID != o.company.ID || created.CompanySlug != o.company.Slug ||
		created.TeamID != o.teams[0].ID || created.TeamSlug != o.teams[0].Slug ||
		created.CreatedAt.IsZero() || created.RevokedAt != nil {
		t.Fatalf("created key: got %+v", created)
	}
	if k, err := st.CreateAPIKey(ctx, admin); err != nil || k.CompanyID != uuid.Nil || k.CompanySlug != "" || k.TeamID != uuid.Nil || k.TeamSlug != "" {
		t.Fatalf("admin key: got %+v, %v", k, err)
	}

	found, err := st.FindAPIKey(ctx, member.SecretHash)
	if err != nil || found.ID != created.ID || found.TeamID != created.TeamID || found.CompanySlug != created.CompanySlug {
		t.Fatalf("FindAPIKey: got %+v, %v", found, err)
	}
	if _, err := st.FindAPIKey(ctx, domain.HashSecret("no such secret")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindAPIKey with an unknown secret: want ErrNotFound, got %v", err)
	}

	unknownTeam, unknownCompany := member, member
	unknownTeam.Name, unknownTeam.TeamSlug, unknownTeam.SecretHash = prefix+"-x", "no-such-team", domain.HashSecret("x"+prefix)
	unknownCompany.Name, unknownCompany.CompanySlug, unknownCompany.SecretHash = prefix+"-y", prefix+"-nobody", domain.HashSecret("y"+prefix)
	for name, nk := range map[string]domain.NewAPIKey{"team": unknownTeam, "company": unknownCompany} {
		if _, err := st.CreateAPIKey(ctx, nk); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("key for an unknown %s: want ErrNotFound, got %v", name, err)
		}
	}

	first, err := st.RevokeAPIKey(ctx, member.Name)
	if err != nil || first.RevokedAt == nil {
		t.Fatalf("RevokeAPIKey: got %+v, %v", first, err)
	}
	if again, err := st.RevokeAPIKey(ctx, member.Name); err != nil || again.RevokedAt == nil || !again.RevokedAt.Equal(*first.RevokedAt) {
		t.Errorf("revoking again: got %+v, %v; want the first revocation unchanged", again, err)
	}
	if _, err := st.FindAPIKey(ctx, member.SecretHash); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("FindAPIKey of a revoked key: want ErrNotFound, got %v", err)
	}
	if _, err := st.FindAPIKey(ctx, admin.SecretHash); err != nil {
		t.Errorf("revoking one key affected another: %v", err)
	}
	if _, err := st.RevokeAPIKey(ctx, prefix+"-nobody"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoking an unknown key: want ErrNotFound, got %v", err)
	}
	reused := member
	reused.SecretHash = domain.HashSecret(domain.NewSecret())
	if _, err := st.CreateAPIKey(ctx, reused); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("reusing a revoked key's name: want ErrConflict, got %v", err)
	}

	keys, err := st.ListAPIKeys(ctx)
	if err != nil {
		t.Fatalf("ListAPIKeys: %v", err)
	}
	var names []string
	for _, k := range keys {
		names = append(names, k.Name)
	}
	if !slices.IsSorted(names) || !slices.Contains(names, member.Name) || !slices.Contains(names, admin.Name) {
		t.Errorf("ListAPIKeys: got %v, want both keys, by name", names)
	}
}
