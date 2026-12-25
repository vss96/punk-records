package eval

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/orgsync"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
)

// searchLimit is how many results each query asks for: the default of search_facts.
const searchLimit = 10

// Settings are the search parameters under test. The zero value searches as
// production does.
type Settings struct {
	Weights          *domain.ScopeWeights
	UnverifiedWeight *float64
	MinSimilarity    *float64
}

// Result is what one query returned.
type Result struct {
	Query Query
	// Rank is the 1-based position of the wanted fact, 0 if it was not returned.
	Rank int
	// Keys are the returned facts, best first.
	Keys []string
}

// Runner holds a set's facts in a fresh in-memory store, embedded and ready to search.
type Runner struct {
	set     *Set
	svc     *service.Service
	emb     embedder.Embedder
	keys    map[uuid.UUID]string
	company string
}

// NewRunner stores the facts of set through the service, as agents would.
func NewRunner(ctx context.Context, set *Set, emb embedder.Embedder) (*Runner, error) {
	emb = &cachingEmbedder{Embedder: emb, cache: map[cacheKey]domain.Embedding{}}
	r := &Runner{
		set:     set,
		svc:     service.New(memory.New(), emb),
		emb:     emb,
		keys:    make(map[uuid.UUID]string, len(set.Facts)),
		company: set.Org.Company.Slug,
	}
	if _, err := orgsync.Apply(ctx, r.svc, set.Org); err != nil {
		return nil, err
	}
	for _, f := range set.Facts {
		caller, err := r.callerFor(f)
		if err != nil {
			return nil, err
		}
		res, err := r.svc.StoreFact(ctx, domain.StoreFactInput{Context: caller, ScopeType: f.ScopeType, Content: f.Content})
		if err != nil {
			return nil, fmt.Errorf("store fact %s: %w", f.Key, err)
		}
		if f.Verified {
			if _, err := r.svc.VerifyFact(ctx, res.Fact.ID, domain.VerifyFactInput{Context: caller}); err != nil {
				return nil, fmt.Errorf("verify fact %s: %w", f.Key, err)
			}
		}
		r.keys[res.Fact.ID] = f.Key
	}
	return r, nil
}

func (r *Runner) callerFor(f Fact) (domain.CallerContext, error) {
	caller := domain.CallerContext{CompanySlug: r.company}
	switch f.ScopeType {
	case domain.ScopeTeam:
		caller.TeamSlug = f.ScopeSlug
	case domain.ScopeUnit:
		caller.UnitSlug = f.ScopeSlug
	case domain.ScopeFunction:
		caller.FunctionSlug = f.ScopeSlug
	case domain.ScopeCompany:
	default:
		return caller, fmt.Errorf("fact %s: unknown scope type %q", f.Key, f.ScopeType)
	}
	return caller, nil
}

// Search runs every query with the given settings.
func (r *Runner) Search(ctx context.Context, s Settings) ([]Result, error) {
	out := make([]Result, 0, len(r.set.Queries))
	for _, q := range r.set.Queries {
		found, err := r.svc.SearchFacts(ctx, domain.SearchFactsInput{
			Context:          domain.CallerContext{CompanySlug: r.company, TeamSlug: q.Team, FunctionSlug: q.Function},
			Query:            q.Query,
			Limit:            searchLimit,
			Weights:          s.Weights,
			UnverifiedWeight: s.UnverifiedWeight,
			MinSimilarity:    s.MinSimilarity,
		})
		if err != nil {
			return nil, fmt.Errorf("search %q: %w", q.Query, err)
		}
		res := Result{Query: q}
		for i, f := range found {
			key := r.keys[f.Fact.ID]
			res.Keys = append(res.Keys, key)
			if key == q.Want {
				res.Rank = i + 1
			}
		}
		out = append(out, res)
	}
	return out, nil
}

// PairSimilarities returns the similarity duplicate detection would see for
// each pair, in the set's order.
func (r *Runner) PairSimilarities(ctx context.Context) ([]float64, error) {
	out := make([]float64, 0, len(r.set.Pairs))
	for _, p := range r.set.Pairs {
		a, err := r.emb.Embed(ctx, p.A, embedder.TaskDocument)
		if err != nil {
			return nil, err
		}
		b, err := r.emb.Embed(ctx, p.B, embedder.TaskDocument)
		if err != nil {
			return nil, err
		}
		out = append(out, a.CosineSimilarity(b))
	}
	return out, nil
}

// Score summarises the results of queries that have an answer.
type Score struct {
	N int
	// Top1 and Top5 are the shares of queries whose wanted fact came first, or in the first five.
	Top1, Top5 float64
	// MRR is the mean of 1/rank, counting 0 for a fact that was not returned.
	MRR float64
}

// ScoreOf scores the results whose query is of one of kinds, or of any kind if
// none is given. Queries of kind None have no answer to rank and never count.
func ScoreOf(results []Result, kinds ...Kind) Score {
	var s Score
	for _, r := range results {
		if r.Query.Kind == None || len(kinds) > 0 && !slices.Contains(kinds, r.Query.Kind) {
			continue
		}
		s.N++
		if r.Rank == 1 {
			s.Top1++
		}
		if r.Rank >= 1 && r.Rank <= 5 {
			s.Top5++
		}
		if r.Rank >= 1 {
			s.MRR += 1 / float64(r.Rank)
		}
	}
	if s.N > 0 {
		n := float64(s.N)
		s.Top1, s.Top5, s.MRR = s.Top1/n, s.Top5/n, s.MRR/n
	}
	return s
}

// SilentShare is the share of kind None queries that correctly returned nothing.
func SilentShare(results []Result) float64 {
	n, silent := 0, 0
	for _, r := range results {
		if r.Query.Kind == None {
			n++
			if len(r.Keys) == 0 {
				silent++
			}
		}
	}
	if n == 0 {
		return 0
	}
	return float64(silent) / float64(n)
}

type cacheKey struct {
	text string
	task embedder.TaskType
}

// cachingEmbedder embeds each text once, since every setting searches with the
// same queries. It is not safe for concurrent use.
type cachingEmbedder struct {
	embedder.Embedder
	cache map[cacheKey]domain.Embedding
}

func (c *cachingEmbedder) Embed(ctx context.Context, text string, task embedder.TaskType) (domain.Embedding, error) {
	key := cacheKey{text, task}
	if e, ok := c.cache[key]; ok {
		return e, nil
	}
	e, err := c.Embedder.Embed(ctx, text, task)
	if err == nil {
		c.cache[key] = e
	}
	return e, err
}
