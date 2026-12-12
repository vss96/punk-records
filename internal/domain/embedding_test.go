package domain

import (
	"math"
	"testing"

	"pgregory.net/rapid"
)

// NewEmbedding accepts a vector exactly when it is non-empty, finite, not all
// zeros, of the requested dimension, and from a named model.
func TestNewEmbeddingAcceptsExactlyValidVectors(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		model := rapid.SampledFrom([]string{"", "  ", "m"}).Draw(t, "model")
		vec := rapid.SliceOfN(genFloat32(), 0, 6).Draw(t, "vec")
		wantDim := rapid.SampledFrom([]int{0, len(vec), len(vec) + 1}).Draw(t, "want dim")

		finite, nonZero := true, false
		for _, v := range vec {
			if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
				finite = false
			}
			if v != 0 {
				nonZero = true
			}
		}
		valid := model == "m" && len(vec) > 0 && finite && nonZero && (wantDim == 0 || wantDim == len(vec))

		e, err := NewEmbedding(model, vec, wantDim)
		if valid != (err == nil) {
			t.Fatalf("NewEmbedding(%q, %v, %d): valid=%v err=%v", model, vec, wantDim, valid, err)
		}
		if err == nil && (e.Model() != model || e.Dim() != len(vec) || e.IsZero()) {
			t.Fatalf("got model %q dim %d zero=%v", e.Model(), e.Dim(), e.IsZero())
		}
	})
}

func TestEmbeddingIsImmutable(t *testing.T) {
	vec := []float32{1, 2, 3}
	e, err := NewEmbedding("m", vec, 3)
	if err != nil {
		t.Fatal(err)
	}
	vec[0] = 99
	out := e.Vector()
	out[1] = 99
	if got := e.Vector(); got[0] != 1 || got[1] != 2 {
		t.Fatalf("embedding changed through a shared slice: %v", got)
	}
}

func TestCosineSimilarityProperties(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		dim := rapid.IntRange(1, 8).Draw(t, "dim")
		a := genValidEmbedding(dim).Draw(t, "a")
		b := genValidEmbedding(dim).Draw(t, "b")

		ab := a.CosineSimilarity(b)
		if ab < -1 || ab > 1 {
			t.Fatalf("similarity %v outside [-1, 1]", ab)
		}
		if ba := b.CosineSimilarity(a); ab != ba {
			t.Fatalf("not symmetric: %v vs %v", ab, ba)
		}
		if self := a.CosineSimilarity(a); math.Abs(self-1) > 1e-9 {
			t.Fatalf("self similarity %v, want 1", self)
		}

		// Scaling a vector by a positive constant does not change its direction.
		scaled := a.Vector()
		for i := range scaled {
			scaled[i] *= 2
		}
		a2, err := NewEmbedding("m", scaled, dim)
		if err != nil {
			t.Fatal(err)
		}
		if got := a2.CosineSimilarity(b); math.Abs(got-ab) > 1e-12 {
			t.Fatalf("scaling changed similarity: %v vs %v", got, ab)
		}
	})
}

// Vectors from different models or of different sizes are never compared.
func TestIncomparableEmbeddingsHaveZeroSimilarity(t *testing.T) {
	a, _ := NewEmbedding("m", []float32{1, 0}, 2)
	otherModel, _ := NewEmbedding("other", []float32{1, 0}, 2)
	otherDim, _ := NewEmbedding("m", []float32{1, 0, 0}, 3)
	for name, b := range map[string]Embedding{"model": otherModel, "dim": otherDim} {
		if a.Comparable(b) || a.CosineSimilarity(b) != 0 {
			t.Errorf("different %s: comparable=%v similarity=%v", name, a.Comparable(b), a.CosineSimilarity(b))
		}
	}
}
