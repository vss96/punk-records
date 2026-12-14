package memory

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
)

func (s *Store) UpsertCompany(_ context.Context, slug, name string) (*domain.Company, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &slug), store.Req("company name", &name)); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, c := range s.companies {
		if c.Slug == slug {
			c.Name = name
			s.companies[id] = c
			out := c
			return &out, nil
		}
	}
	c := domain.Company{ID: uuid.New(), Slug: slug, Name: name, CreatedAt: time.Now().UTC()}
	s.companies[c.ID] = c
	out := c
	return &out, nil
}

func (s *Store) ListCompanies(_ context.Context) ([]domain.Company, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]domain.Company, 0, len(s.companies))
	for _, c := range s.companies {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out, nil
}

func (s *Store) UpsertUnit(_ context.Context, companySlug, slug, name string) (*domain.Unit, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug), store.Req("unit slug", &slug), store.Req("unit name", &name)); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	co, err := s.companyLocked(companySlug)
	if err != nil {
		return nil, err
	}
	for id, u := range s.units {
		if u.CompanyID == co.ID && u.Slug == slug {
			u.Name = name
			s.units[id] = u
			out := u
			return &out, nil
		}
	}
	u := domain.Unit{ID: uuid.New(), CompanyID: co.ID, Slug: slug, Name: name, CreatedAt: time.Now().UTC()}
	s.units[u.ID] = u
	out := u
	return &out, nil
}

func (s *Store) ListUnits(_ context.Context, companySlug string) ([]domain.Unit, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug)); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	co, err := s.companyLocked(companySlug)
	if err != nil {
		return nil, err
	}
	return s.unitsLocked(co.ID), nil
}

func (s *Store) UpsertTeam(_ context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug), store.Req("unit slug", &unitSlug), store.Req("team slug", &slug), store.Req("team name", &name)); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	co, err := s.companyLocked(companySlug)
	if err != nil {
		return nil, err
	}
	u, err := s.unitLocked(co.ID, unitSlug)
	if err != nil {
		return nil, err
	}
	for id, t := range s.teams {
		if t.CompanyID == co.ID && t.Slug == slug {
			t.UnitID = u.ID
			t.UnitSlug = u.Slug
			t.Name = name
			s.teams[id] = t
			out := t
			return &out, nil
		}
	}
	t := domain.Team{ID: uuid.New(), CompanyID: co.ID, UnitID: u.ID, UnitSlug: u.Slug, Slug: slug, Name: name, CreatedAt: time.Now().UTC()}
	s.teams[t.ID] = t
	out := t
	return &out, nil
}

func (s *Store) ListTeams(_ context.Context, companySlug string) ([]domain.Team, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug)); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	co, err := s.companyLocked(companySlug)
	if err != nil {
		return nil, err
	}
	return s.teamsLocked(co.ID), nil
}

func (s *Store) UpsertFunction(_ context.Context, companySlug, slug, name string) (*domain.Function, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug), store.Req("function slug", &slug), store.Req("function name", &name)); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	co, err := s.companyLocked(companySlug)
	if err != nil {
		return nil, err
	}
	for id, fn := range s.functions {
		if fn.CompanyID == co.ID && fn.Slug == slug {
			fn.Name = name
			s.functions[id] = fn
			out := fn
			return &out, nil
		}
	}
	fn := domain.Function{ID: uuid.New(), CompanyID: co.ID, Slug: slug, Name: name, CreatedAt: time.Now().UTC()}
	s.functions[fn.ID] = fn
	out := fn
	return &out, nil
}

func (s *Store) ListFunctions(_ context.Context, companySlug string) ([]domain.Function, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug)); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	co, err := s.companyLocked(companySlug)
	if err != nil {
		return nil, err
	}
	return s.functionsLocked(co.ID), nil
}

func (s *Store) GetOrgHierarchy(_ context.Context, companySlug string) (*domain.OrgHierarchy, error) {
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug)); err != nil {
		return nil, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	co, err := s.companyLocked(companySlug)
	if err != nil {
		return nil, err
	}
	return &domain.OrgHierarchy{
		Company:   co,
		Units:     s.unitsLocked(co.ID),
		Teams:     s.teamsLocked(co.ID),
		Functions: s.functionsLocked(co.ID),
	}, nil
}

func (s *Store) ResolveContext(_ context.Context, caller domain.CallerContext) (domain.ResolvedContext, error) {
	companySlug, teamSlug, unitSlug, funcSlug := caller.CompanySlug, caller.TeamSlug, caller.UnitSlug, caller.FunctionSlug
	if err := store.RequireTrimmed(store.Req("company slug", &companySlug)); err != nil {
		return domain.ResolvedContext{}, err
	}
	// Optional slugs are trimmed and checked for NUL bytes; blank means "not in context".
	if err := store.TrimOptional(
		store.Opt("team slug", &teamSlug),
		store.Opt("unit slug", &unitSlug),
		store.Opt("function slug", &funcSlug),
	); err != nil {
		return domain.ResolvedContext{}, err
	}

	s.mu.RLock()
	defer s.mu.RUnlock()
	co, err := s.companyLocked(companySlug)
	if err != nil {
		return domain.ResolvedContext{}, err
	}
	res := domain.ResolvedContext{CompanyID: co.ID, CompanySlug: co.Slug}

	if teamSlug != "" {
		team, err := s.teamLocked(co.ID, teamSlug)
		if err != nil {
			return domain.ResolvedContext{}, err
		}
		if err := store.CheckTeamUnit(team.Slug, team.UnitSlug, unitSlug); err != nil {
			return domain.ResolvedContext{}, err
		}
		res.Team = &domain.OrgRef{ID: team.ID, Slug: team.Slug}
		res.Unit = &domain.OrgRef{ID: team.UnitID, Slug: team.UnitSlug}
	} else if unitSlug != "" {
		unit, err := s.unitLocked(co.ID, unitSlug)
		if err != nil {
			return domain.ResolvedContext{}, err
		}
		res.Unit = &domain.OrgRef{ID: unit.ID, Slug: unit.Slug}
	}
	if funcSlug != "" {
		fn, err := s.functionLocked(co.ID, funcSlug)
		if err != nil {
			return domain.ResolvedContext{}, err
		}
		res.Function = &domain.OrgRef{ID: fn.ID, Slug: fn.Slug}
	}
	return res, nil
}

func (s *Store) companyLocked(slug string) (domain.Company, error) {
	for _, c := range s.companies {
		if c.Slug == slug {
			return c, nil
		}
	}
	return domain.Company{}, fmt.Errorf("company %q: %w", slug, domain.ErrNotFound)
}

func (s *Store) unitLocked(companyID uuid.UUID, slug string) (domain.Unit, error) {
	for _, u := range s.units {
		if u.CompanyID == companyID && u.Slug == slug {
			return u, nil
		}
	}
	return domain.Unit{}, fmt.Errorf("unit %q: %w", slug, domain.ErrNotFound)
}

func (s *Store) teamLocked(companyID uuid.UUID, slug string) (domain.Team, error) {
	for _, t := range s.teams {
		if t.CompanyID == companyID && t.Slug == slug {
			if u, ok := s.units[t.UnitID]; ok {
				t.UnitSlug = u.Slug
			}
			return t, nil
		}
	}
	return domain.Team{}, fmt.Errorf("team %q: %w", slug, domain.ErrNotFound)
}

func (s *Store) functionLocked(companyID uuid.UUID, slug string) (domain.Function, error) {
	for _, fn := range s.functions {
		if fn.CompanyID == companyID && fn.Slug == slug {
			return fn, nil
		}
	}
	return domain.Function{}, fmt.Errorf("function %q: %w", slug, domain.ErrNotFound)
}

func (s *Store) unitsLocked(companyID uuid.UUID) []domain.Unit {
	out := []domain.Unit{}
	for _, u := range s.units {
		if u.CompanyID == companyID {
			out = append(out, u)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

func (s *Store) teamsLocked(companyID uuid.UUID) []domain.Team {
	out := []domain.Team{}
	for _, t := range s.teams {
		if t.CompanyID == companyID {
			if u, ok := s.units[t.UnitID]; ok {
				t.UnitSlug = u.Slug
			}
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}

func (s *Store) functionsLocked(companyID uuid.UUID) []domain.Function {
	out := []domain.Function{}
	for _, fn := range s.functions {
		if fn.CompanyID == companyID {
			out = append(out, fn)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Slug < out[j].Slug })
	return out
}
