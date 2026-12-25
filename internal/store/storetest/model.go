package storetest

import (
	"bytes"
	"context"
	"errors"
	"math"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/store"
	"pgregory.net/rapid"
)

// eps absorbs the difference between Go's float64 cosine and pgvector's
// float32 one. The suite's vectors keep every distinct similarity, and every
// min_similarity threshold, much further apart than eps.
const eps = 1e-5

// binaryVectors are the 15 non-zero {0,1}^4 vectors. Their pairwise
// similarities form a small known set, so thresholds can sit between them.
var binaryVectors = func() [][]float32 {
	var out [][]float32
	for bits := 1; bits < 16; bits++ {
		v := make([]float32, Dim)
		for i := range Dim {
			if bits&(1<<i) != 0 {
				v[i] = 1
			}
		}
		out = append(out, v)
	}
	return out
}()

// thresholds are min_similarity values halfway between consecutive achievable similarities.
var thresholds = func() []float64 {
	seen := map[float64]bool{}
	var sims []float64
	for _, a := range binaryVectors {
		for _, b := range binaryVectors {
			ea, _ := domain.NewEmbedding(mainModel, a, Dim)
			eb, _ := domain.NewEmbedding(mainModel, b, Dim)
			s := math.Round(ea.CosineSimilarity(eb)*1e9) / 1e9
			if !seen[s] {
				seen[s] = true
				sims = append(sims, s)
			}
		}
	}
	sort.Float64s(sims)
	out := make([]float64, 0, len(sims)-1)
	for i := 1; i < len(sims); i++ {
		out = append(out, (sims[i-1]+sims[i])/2)
	}
	return out
}()

var (
	allTags = []string{"a", "b", "c"}
	weights = []float64{1, 0.9, 0.85, 0.78, 0.5}
)

// modelFact is the reference model's record of one fact.
type modelFact struct {
	fact domain.Fact // as the store returned it on insert, then updated by the model
	emb  domain.Embedding
}

// model is the reference: a plain list of facts and brute-force queries.
type model struct {
	org    org
	slugOf map[domain.Scope]string
	facts  []*modelFact
}

func runModel(t *rapid.T, st store.Store) {
	ctx := context.Background()
	o := newOrg(t, st)
	otherCo, err := st.UpsertCompany(ctx, "storetest-other-"+uuid.NewString(), "Other Co")
	if err != nil {
		t.Fatalf("seed other company: %v", err)
	}
	m := &model{org: o, slugOf: map[domain.Scope]string{}}
	for _, s := range o.scopes() {
		m.slugOf[s.scope] = s.slug
	}
	// Each run puts its facts in a few scopes, so scopes often hold more
	// facts than a query's per-scope limit and the cut-offs get exercised.
	active := rapid.SliceOfNDistinct(rapid.SampledFrom(o.scopes()), 1, 3, func(s scopeWithSlug) domain.Scope { return s.scope }).Draw(t, "active scopes")
	scopeGen := rapid.SampledFrom(active)

	drawEmbedding := func(t *rapid.T, label string, model string) domain.Embedding {
		return embedding(t, model, rapid.SampledFrom(binaryVectors).Draw(t, label)...)
	}
	drawNewFact := func(t *rapid.T) domain.NewFact {
		model := mainModel
		if rapid.IntRange(0, 9).Draw(t, "other model?") == 0 {
			model = otherModel
		}
		nf := newFact(o, scopeGen.Draw(t, "scope").scope, "fact "+uuid.NewString()[:8], drawEmbedding(t, "vector", model))
		if tags := rapid.SliceOfDistinct(rapid.SampledFrom(allTags), func(s string) string { return s }).Draw(t, "tags"); len(tags) > 0 {
			nf.Tags = tags
		}
		switch rapid.IntRange(0, 5).Draw(t, "expiry") {
		case 0:
			past := time.Now().Add(-time.Hour)
			nf.ExpiresAt = &past
		case 1:
			future := time.Now().Add(24 * time.Hour)
			nf.ExpiresAt = &future
		}
		return nf
	}
	pickFact := func(t *rapid.T) *modelFact {
		if len(m.facts) == 0 {
			t.Skip("no facts yet")
		}
		return rapid.SampledFrom(m.facts).Draw(t, "existing fact")
	}

	t.Repeat(map[string]func(*rapid.T){
		"insert": func(t *rapid.T) {
			nf := drawNewFact(t)
			f, err := st.InsertFact(ctx, nf, nil)
			if err != nil {
				t.Fatalf("InsertFact: %v", err)
			}
			m.add(*f, nf.Embedding)
		},
		"supersede": func(t *rapid.T) {
			old := pickFact(t)
			nf := drawNewFact(t)
			// Mostly the target's own scope, so valid supersedes stay common.
			if rapid.IntRange(0, 3).Draw(t, "any scope?") != 0 {
				nf.Scope = old.fact.Scope
			}
			f, err := st.InsertFact(ctx, nf, &old.fact.ID)
			if nf.Scope != old.fact.Scope {
				// Only a fact in the same scope can be superseded; nothing is stored.
				if !errors.Is(err, domain.ErrInvalidInput) {
					t.Fatalf("superseding %s fact %s from %s: want ErrInvalidInput, got %v", old.fact.Scope, old.fact.ID, nf.Scope, err)
				}
				return
			}
			if old.fact.Status != domain.StatusActive {
				// Only an active fact can be superseded; nothing is stored.
				if !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("superseding %s fact %s: want ErrConflict, got %v", old.fact.Status, old.fact.ID, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("InsertFact superseding %s: %v", old.fact.ID, err)
			}
			old.fact.Status = domain.StatusSuperseded
			old.fact.SupersededBy = &f.ID
			m.add(*f, nf.Embedding)
		},
		"propose": func(t *rapid.T) {
			nf := drawNewFact(t)
			var replaces *uuid.UUID
			if len(m.facts) > 0 && rapid.Bool().Draw(t, "replaces one?") {
				old := pickFact(t)
				nf.Scope = old.fact.Scope
				replaces = &old.fact.ID
				if old.fact.Status != domain.StatusActive {
					if _, err := st.ProposeFact(ctx, nf, replaces); !errors.Is(err, domain.ErrConflict) {
						t.Fatalf("proposing to replace %s fact %s: want ErrConflict, got %v", old.fact.Status, old.fact.ID, err)
					}
					return
				}
			}
			f, err := st.ProposeFact(ctx, nf, replaces)
			if err != nil {
				t.Fatalf("ProposeFact: %v", err)
			}
			if f.Status != domain.StatusProposed || !sameID(f.Supersedes, replaces) {
				t.Fatalf("ProposeFact replacing %v: got %+v", replaces, f)
			}
			m.add(*f, nf.Embedding)
		},
		"review": func(t *rapid.T) {
			f := pickFact(t)
			approve := rapid.Bool().Draw(t, "approve?")
			var old *modelFact
			if f.fact.Supersedes != nil {
				old = m.find(*f.fact.Supersedes)
			}
			expired := f.fact.ExpiresAt != nil && !f.fact.ExpiresAt.After(time.Now())
			allowed := f.fact.Status == domain.StatusProposed &&
				(!approve || !expired && (old == nil || old.fact.Status == domain.StatusActive))
			got, err := st.ReviewFact(ctx, o.company.ID, f.fact.ID, store.Review{Approve: approve, ByKey: "lead"})
			if !allowed {
				if !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("review (approve=%v) of %+v: want ErrConflict, got %v", approve, f.fact, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReviewFact: %v", err)
			}
			f.fact.Status = domain.StatusArchived
			if approve {
				f.fact.Status = domain.StatusActive
				if old != nil {
					old.fact.Status = domain.StatusSuperseded
					old.fact.SupersededBy = &f.fact.ID
				}
			}
			if got.Status != f.fact.Status || got.ReviewedAt == nil || got.ReviewedByKey != "lead" {
				t.Fatalf("ReviewFact (approve=%v): got %+v", approve, got)
			}
		},
		"list proposals": func(t *rapid.T) {
			limit, offset := rapid.IntRange(0, 8).Draw(t, "limit"), rapid.IntRange(0, 3).Draw(t, "offset")
			got, err := st.ListProposals(ctx, o.company.ID, limit, offset)
			if err != nil {
				t.Fatalf("ListProposals: %v", err)
			}
			if want := m.proposals(limit, offset); !slices.Equal(ids(got), ids(want)) {
				t.Fatalf("ListProposals(%d, %d): got %v, want %v", limit, offset, ids(got), ids(want))
			}
		},
		"supersede unknown": func(t *rapid.T) {
			missing := uuid.New()
			if _, err := st.InsertFact(ctx, drawNewFact(t), &missing); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("superseding unknown fact: want ErrNotFound, got %v", err)
			}
		},
		"archive": func(t *rapid.T) {
			f := pickFact(t)
			err := st.ArchiveFact(ctx, o.company.ID, f.fact.ID)
			if f.fact.Status == domain.StatusSuperseded || f.fact.Status == domain.StatusProposed {
				// Already retired, and its trail must stay intact; or up for review.
				if !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("archiving %s fact %s: want ErrConflict, got %v", f.fact.Status, f.fact.ID, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ArchiveFact: %v", err)
			}
			f.fact.Status = domain.StatusArchived
		},
		"verify": func(t *rapid.T) {
			f := pickFact(t)
			got, err := st.VerifyFact(ctx, o.company.ID, f.fact.ID, store.Verification{By: "alice"})
			if !m.visible(f.fact, time.Now()) {
				// Retired or expired.
				if !errors.Is(err, domain.ErrConflict) {
					t.Fatalf("verifying %s fact %s: want ErrConflict, got %v", f.fact.Status, f.fact.ID, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("VerifyFact: %v", err)
			}
			f.fact.LastVerifiedAt = got.LastVerifiedAt
		},
		"get": func(t *rapid.T) {
			want := pickFact(t).fact
			got, err := st.GetFact(ctx, o.company.ID, want.ID)
			if err != nil {
				t.Fatalf("GetFact: %v", err)
			}
			if got.Status != want.Status || got.Scope != want.Scope || got.ScopeSlug != m.slugOf[want.Scope] ||
				(got.LastVerifiedAt == nil) != (want.LastVerifiedAt == nil) || got.Content != want.Content || !slices.Equal(got.Tags, want.Tags) || !sameID(got.SupersededBy, want.SupersededBy) {
				t.Fatalf("GetFact:\n got %+v\nwant %+v", got, want)
			}
		},
		"foreign access": func(t *rapid.T) {
			f := pickFact(t)
			if _, err := st.GetFact(ctx, otherCo.ID, f.fact.ID); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("GetFact from another company: want ErrNotFound, got %v", err)
			}
			if err := st.ArchiveFact(ctx, otherCo.ID, f.fact.ID); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("ArchiveFact from another company: want ErrNotFound, got %v", err)
			}
			if _, err := st.ReviewFact(ctx, otherCo.ID, f.fact.ID, store.Review{Approve: true}); !errors.Is(err, domain.ErrNotFound) {
				t.Fatalf("ReviewFact from another company: want ErrNotFound, got %v", err)
			}
			if got, err := st.ListProposals(ctx, otherCo.ID, 0, 0); err != nil || len(got) != 0 {
				t.Fatalf("ListProposals of another company: got %v, %v", ids(got), err)
			}
		},
		"list": func(t *rapid.T) {
			filter := store.ListFilter{
				CompanyID: o.company.ID,
				Scope:     scopeGen.Draw(t, "scope").scope,
				Tag:       rapid.SampledFrom(append([]string{""}, allTags...)).Draw(t, "tag"),
				Limit:     rapid.IntRange(0, 8).Draw(t, "limit"),
				Offset:    rapid.IntRange(0, 3).Draw(t, "offset"),
			}
			got, err := st.ListFacts(ctx, filter)
			if err != nil {
				t.Fatalf("ListFacts: %v", err)
			}
			want := m.list(filter)
			if len(got) != len(want) {
				t.Fatalf("ListFacts(%+v): got %d facts %v, want %d %v", filter, len(got), ids(got), len(want), ids(want))
			}
			for i := range want {
				if got[i].ID != want[i].ID || got[i].ScopeSlug != m.slugOf[want[i].Scope] {
					t.Fatalf("ListFacts(%+v)[%d]: got %s (%s), want %s", filter, i, got[i].Content, got[i].ScopeSlug, want[i].Content)
				}
			}
		},
		"similar": func(t *rapid.T) {
			q := store.SimilarInScopeQuery(
				o.company.ID,
				scopeGen.Draw(t, "scope").scope,
				drawEmbedding(t, "query", mainModel),
				rapid.SampledFrom(thresholds).Draw(t, "min similarity"),
				rapid.IntRange(1, 6).Draw(t, "limit"),
			)
			if rapid.Bool().Draw(t, "proposals?") {
				q.Status = domain.StatusProposed
			}
			got, err := st.Search(ctx, q)
			if err != nil {
				t.Fatalf("Search (similar in scope): %v", err)
			}
			one := func(domain.ScopeType) float64 { return 1 }
			m.checkRanked(t, got, q.Status, q.Scopes, one, 1, q.Query, nil, q.MinSimilarity, q.PerScopeLimit, q.Limit)
		},
		"search": func(t *rapid.T) {
			all := make([]domain.Scope, 0, len(o.scopes()))
			for _, s := range o.scopes() {
				all = append(all, s.scope)
			}
			scopes := rapid.Permutation(all).Draw(t, "scope order")[:rapid.IntRange(1, len(all)).Draw(t, "scope count")]
			w := rapid.SampledFrom(weights)
			q := store.SearchQuery{
				CompanyID:        o.company.ID,
				Scopes:           scopes,
				Query:            drawEmbedding(t, "query", mainModel),
				Tags:             rapid.SliceOfNDistinct(rapid.SampledFrom(allTags), 0, 2, func(s string) string { return s }).Draw(t, "tags"),
				MinSimilarity:    rapid.SampledFrom(thresholds).Draw(t, "min similarity"),
				PerScopeLimit:    rapid.IntRange(1, 6).Draw(t, "per-scope limit"),
				Limit:            rapid.IntRange(1, 8).Draw(t, "limit"),
				UnverifiedWeight: rapid.SampledFrom([]float64{1, 0.95, 0.5, 0}).Draw(t, "unverified w"),
				Weights:          domain.ScopeWeights{Team: w.Draw(t, "team w"), Unit: w.Draw(t, "unit w"), Function: w.Draw(t, "function w"), Company: w.Draw(t, "company w")},
			}
			got, err := st.Search(ctx, q)
			if err != nil {
				t.Fatalf("Search: %v", err)
			}
			m.checkRanked(t, got, q.Status, q.Scopes, q.Weights.WeightFor, q.UnverifiedWeight, q.Query, q.Tags, q.MinSimilarity, q.PerScopeLimit, q.Limit)
		},
	})
}

func (m *model) add(f domain.Fact, emb domain.Embedding) {
	m.facts = append(m.facts, &modelFact{fact: f, emb: emb})
}

func (m *model) visible(f domain.Fact, now time.Time) bool {
	return unexpiredWith(f, domain.StatusActive, now)
}

func unexpiredWith(f domain.Fact, status domain.FactStatus, now time.Time) bool {
	return f.Status == status && (f.ExpiresAt == nil || f.ExpiresAt.After(now))
}

func (m *model) find(id uuid.UUID) *modelFact {
	for _, mf := range m.facts {
		if mf.fact.ID == id {
			return mf
		}
	}
	return nil
}

// proposals is ListProposals by brute force: oldest first, ties by ID.
func (m *model) proposals(limit, offset int) []domain.Fact {
	now := time.Now()
	var out []domain.Fact
	for _, mf := range m.facts {
		if unexpiredWith(mf.fact, domain.StatusProposed, now) {
			out = append(out, mf.fact)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.Before(out[j].CreatedAt)
		}
		return bytes.Compare(out[i].ID[:], out[j].ID[:]) < 0
	})
	if limit <= 0 {
		limit = 50
	}
	out = out[min(offset, len(out)):]
	return out[:min(limit, len(out))]
}

// list is ListFacts by brute force: newest first, ties by ID.
func (m *model) list(filter store.ListFilter) []domain.Fact {
	now := time.Now()
	var out []domain.Fact
	for _, mf := range m.facts {
		f := mf.fact
		if !m.visible(f, now) || f.Scope != filter.Scope || (filter.Tag != "" && !slices.Contains(f.Tags, filter.Tag)) {
			continue
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return bytes.Compare(out[i].ID[:], out[j].ID[:]) < 0
	})
	limit := filter.Limit
	if limit <= 0 {
		limit = 50
	}
	out = out[min(filter.Offset, len(out)):]
	return out[:min(limit, len(out))]
}

// checkRanked checks got is a correct answer to a per-scope top-K search:
// each scope contributes its perScope most similar visible facts at or above
// minSim, scored similarity * weight * verification weight, and the best limit of those come back
// in descending score order. Facts whose similarity ties (within eps) with a
// scope's K-th best may stand in for one another. If some of those are verified
// and some aren't, the scores depend on which ones do, so each score is checked
// against the lowest and highest possible.
func (m *model) checkRanked(t *rapid.T, got []domain.ScoredFact, status domain.FactStatus, scopes []domain.Scope, weightFor func(domain.ScopeType) float64, unverifiedWeight float64,
	query domain.Embedding, tags []string, minSim float64, perScope, limit int) {
	t.Helper()
	if status == "" {
		status = domain.StatusActive
	}
	now := time.Now()
	type candidate struct {
		fact domain.Fact
		sim  float64
	}
	allowed := map[uuid.UUID]candidate{}
	verification := func(f domain.Fact) float64 {
		if f.LastVerifiedAt == nil {
			return unverifiedWeight
		}
		return 1
	}
	var lowest, highest []float64
	for _, scope := range scopes {
		var cands []candidate
		for _, mf := range m.facts {
			f := mf.fact
			if !unexpiredWith(f, status, now) || f.Scope != scope || !mf.emb.Comparable(query) || !hasAll(f.Tags, tags) {
				continue
			}
			if sim := mf.emb.CosineSimilarity(query); sim >= minSim {
				cands = append(cands, candidate{f, sim})
			}
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].sim > cands[j].sim })
		cutoff := math.Inf(-1)
		if len(cands) > perScope {
			cutoff = cands[perScope-1].sim - eps
		}
		w := weightFor(scope.Type())
		var low, high, tied []float64 // tied: those that may stand in for the K-th best
		for _, c := range cands {
			if c.sim < cutoff {
				continue
			}
			allowed[c.fact.ID] = c
			score := c.sim * w * verification(c.fact)
			if len(cands) > perScope && c.sim <= cutoff+2*eps {
				tied = append(tied, score)
			} else {
				low, high = append(low, score), append(high, score)
			}
		}
		sort.Float64s(tied)
		free := min(perScope, len(cands)) - len(low)
		lowest = append(append(lowest, low...), tied[:free]...)
		highest = append(append(highest, high...), tied[len(tied)-free:]...)
	}
	for _, scores := range []*[]float64{&lowest, &highest} {
		sort.Sort(sort.Reverse(sort.Float64Slice(*scores)))
		*scores = (*scores)[:min(limit, len(*scores))]
	}

	if len(got) != len(highest) {
		t.Fatalf("got %d results %v, want %d with scores %v", len(got), scoredIDs(got), len(highest), highest)
	}
	seen := map[uuid.UUID]bool{}
	fromScope := map[domain.Scope]int{}
	for i, r := range got {
		c, ok := allowed[r.Fact.ID]
		fromScope[r.Fact.Scope]++
		switch {
		case seen[r.Fact.ID]:
			t.Fatalf("result %d: %s returned twice", i, r.Fact.Content)
		case !ok:
			t.Fatalf("result %d: %s (%s, score %.4f) should not be returned; got %v", i, r.Fact.Content, r.Fact.Scope, r.FinalScore, scoredIDs(got))
		case r.Fact.Scope != c.fact.Scope:
			t.Fatalf("result %d: %s returned in scope %s, stored in %s", i, r.Fact.Content, r.Fact.Scope, c.fact.Scope)
		case fromScope[r.Fact.Scope] > perScope:
			t.Fatalf("result %d: more than %d results from scope %s; got %v", i, perScope, r.Fact.Scope, scoredIDs(got))
		case math.Abs(r.Similarity-c.sim) > eps:
			t.Fatalf("result %d: similarity %.6f, want %.6f", i, r.Similarity, c.sim)
		case r.ScopeWeight != weightFor(r.Fact.Scope.Type()):
			t.Fatalf("result %d: scope weight %v, want %v", i, r.ScopeWeight, weightFor(r.Fact.Scope.Type()))
		case r.VerificationWeight != verification(c.fact):
			t.Fatalf("result %d: verification weight %v, want %v", i, r.VerificationWeight, verification(c.fact))
		case math.Abs(r.FinalScore-r.Similarity*r.ScopeWeight*r.VerificationWeight) > eps:
			t.Fatalf("result %d: final score %.6f is not similarity * weights", i, r.FinalScore)
		case i > 0 && r.FinalScore > got[i-1].FinalScore:
			t.Fatalf("result %d: ranked below a lower score; got %v", i, scoredIDs(got))
		case r.FinalScore < lowest[i]-eps || r.FinalScore > highest[i]+eps:
			t.Fatalf("result %d: score %.6f, want %.6f to %.6f (all: %v)", i, r.FinalScore, lowest[i], highest[i], scoredIDs(got))
		case r.Fact.Status != status || r.Fact.ScopeSlug != m.slugOf[r.Fact.Scope]:
			t.Fatalf("result %d: fact %+v", i, r.Fact)
		}
		seen[r.Fact.ID] = true
	}
}

func hasAll(have, want []string) bool {
	for _, w := range want {
		if !slices.Contains(have, w) {
			return false
		}
	}
	return true
}

func sameID(a, b *uuid.UUID) bool {
	return (a == nil) == (b == nil) && (a == nil || *a == *b)
}
