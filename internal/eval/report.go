package eval

import (
	"context"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/service"
)

// variant is a named alternative to the production settings.
type variant struct {
	name string
	s    Settings
}

func variants() []variant {
	unverified := func(w float64) Settings { return Settings{UnverifiedWeight: &w} }
	scope := func(w domain.ScopeWeights) Settings { return Settings{Weights: &w} }
	return []variant{
		{"production", Settings{}},
		{"scope weights off", scope(domain.UniformScopeWeights())},
		{"scope 1/.97/.95/.93", scope(domain.ScopeWeights{Team: 1, Unit: .97, Function: .95, Company: .93})},
		{"scope 1/.95/.92/.88", scope(domain.ScopeWeights{Team: 1, Unit: .95, Function: .92, Company: .88})},
		{"scope 1/.80/.70/.60", scope(domain.ScopeWeights{Team: 1, Unit: .80, Function: .70, Company: .60})},
		{"unverified 1 (off)", unverified(1)},
		{"unverified 0.98", unverified(.98)},
		{"unverified 0.90", unverified(.90)},
		{"unverified 0.80", unverified(.80)},
	}
}

var (
	floors          = []float64{.10, .20, .30, .40, .50, .60, .70}
	dedupThresholds = []float64{.80, .85, .88, .90, .92, .94, .96, .98}
)

// WriteReport scores the runner's set and writes the tables to w. With misses,
// it also lists every query whose wanted fact did not come first.
func (r *Runner) WriteReport(ctx context.Context, w io.Writer, misses bool) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	// tw can pass text on before Flush, so keep the first error from either.
	var writeErr error
	printf := func(format string, args ...any) {
		if writeErr == nil {
			_, writeErr = fmt.Fprintf(tw, format, args...)
		}
	}
	score := func(name string, s Score) {
		printf("%s\t%d\t%s\t%s\t%.2f\n", name, s.N, percent(s.Top1), percent(s.Top5), s.MRR)
	}
	printf("Model %s (%d dimensions): %d facts, %d queries, %d pairs\n",
		r.emb.Model(), r.emb.Dimensions(), len(r.set.Facts), len(r.set.Queries), len(r.set.Pairs))

	prod, err := r.Search(ctx, Settings{})
	if err != nil {
		return err
	}
	printf("\nSearch, production settings\nkind\tqueries\tfirst\ttop 5\tMRR\n")
	for _, k := range queryKinds {
		if k != None {
			score(string(k), ScoreOf(prod, k))
		}
	}
	score("all", ScoreOf(prod))

	printf("\nRanking weights: share of queries whose fact came first\nsettings\tall")
	for _, k := range queryKinds {
		if k != None {
			printf("\t%s", k)
		}
	}
	printf("\n")
	for _, v := range variants() {
		res, err := r.Search(ctx, v.s)
		if err != nil {
			return err
		}
		printf("%s\t%s", v.name, percent(ScoreOf(res).Top1))
		for _, k := range queryKinds {
			if k != None {
				printf("\t%s", percent(ScoreOf(res, k).Top1))
			}
		}
		printf("\n")
	}

	printf("\nSimilarity floor (min_similarity, default %.2f)\nfloor\tfact in top 5\tunanswerable queries that return nothing\n", service.DefaultMinSimilarity)
	for _, f := range floors {
		res, err := r.Search(ctx, Settings{MinSimilarity: &f})
		if err != nil {
			return err
		}
		printf("%.2f\t%s\t%s\n", f, percent(ScoreOf(res).Top5), percent(SilentShare(res)))
	}

	sims, err := r.PairSimilarities(ctx)
	if err != nil {
		return err
	}
	printf("\nDuplicate threshold (%.2f in use): share of pairs treated as the same fact\nthreshold", service.DedupThreshold)
	for _, k := range pairKinds {
		printf("\t%s", k)
	}
	printf("\n")
	for _, t := range dedupThresholds {
		printf("%.2f", t)
		for _, k := range pairKinds {
			printf("\t%s", percent(r.shareAbove(sims, k, t)))
		}
		printf("\n")
	}

	if misses {
		printf("\nQueries whose fact did not come first\nkind\trank\twanted\tgot first\tquery\n")
		for _, res := range prod {
			if res.Query.Kind == None || res.Rank == 1 {
				continue
			}
			first := "-"
			if len(res.Keys) > 0 {
				first = res.Keys[0]
			}
			rank := "-"
			if res.Rank > 0 {
				rank = fmt.Sprint(res.Rank)
			}
			printf("%s\t%s\t%s\t%s\t%s\n", res.Query.Kind, rank, res.Query.Want, first, res.Query.Query)
		}
		printf("\nPair similarities\nkind\tsimilarity\tpair\n")
		for i, p := range r.set.Pairs {
			printf("%s\t%.3f\t%s\n", p.Kind, sims[i], strings.Join([]string{p.A, p.B}, " | "))
		}
	}
	if writeErr != nil {
		return writeErr
	}
	return tw.Flush()
}

func (r *Runner) shareAbove(sims []float64, k Kind, threshold float64) float64 {
	n, above := 0, 0
	for i, p := range r.set.Pairs {
		if p.Kind == k {
			n++
			if sims[i] >= threshold {
				above++
			}
		}
	}
	if n == 0 {
		return 0
	}
	return float64(above) / float64(n)
}

func percent(share float64) string { return fmt.Sprintf("%.0f%%", 100*share) }
