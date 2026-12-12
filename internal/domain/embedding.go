package domain

import (
	"errors"
	"fmt"
	"math"
	"strings"
)

// Embedding is a vector produced by one embedding model. NewEmbedding is the
// only way to build one, so every Embedding is known to be non-empty, finite,
// and of non-zero length (pgvector's cosine distance is NaN on zero vectors).
//
// Vectors from different models, or of different dimensions, live in
// different spaces and are never compared: see Comparable.
type Embedding struct {
	model  string
	vector []float32
}

// NewEmbedding validates vec and returns it as an Embedding of the given model.
// When wantDim > 0 the vector must have exactly that many dimensions.
// NewEmbedding copies vec, so later changes to vec do not affect the Embedding.
func NewEmbedding(model string, vec []float32, wantDim int) (Embedding, error) {
	if strings.TrimSpace(model) == "" {
		return Embedding{}, errors.New("embedding model name is empty")
	}
	if len(vec) == 0 {
		return Embedding{}, errors.New("embedding vector is empty")
	}
	if wantDim > 0 && len(vec) != wantDim {
		return Embedding{}, fmt.Errorf("embedding dimension mismatch: got %d, want %d", len(vec), wantDim)
	}
	var sumSq float64
	for i, v := range vec {
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return Embedding{}, fmt.Errorf("embedding contains non-finite value at index %d", i)
		}
		sumSq += f * f
	}
	if sumSq == 0 {
		return Embedding{}, errors.New("embedding vector has zero L2 norm")
	}
	return Embedding{model: model, vector: append([]float32(nil), vec...)}, nil
}

// Model returns the name of the model that produced the embedding.
func (e Embedding) Model() string { return e.model }

// Dim returns the number of dimensions.
func (e Embedding) Dim() int { return len(e.vector) }

// IsZero reports whether e is the invalid zero Embedding.
func (e Embedding) IsZero() bool { return len(e.vector) == 0 }

// Vector returns a copy of the embedding's values.
func (e Embedding) Vector() []float32 { return append([]float32(nil), e.vector...) }

// Comparable reports whether e and other come from the same model and have the
// same dimensions, the only case in which their similarity means anything.
func (e Embedding) Comparable(other Embedding) bool {
	return e.model == other.model && len(e.vector) == len(other.vector)
}

// CosineSimilarity returns the cosine of the angle between e and other, in [-1, 1].
// It returns 0 when the two are not Comparable.
func (e Embedding) CosineSimilarity(other Embedding) float64 {
	if !e.Comparable(other) || e.IsZero() {
		return 0
	}
	var dot, normA, normB float64
	for i := range e.vector {
		a := float64(e.vector[i])
		b := float64(other.vector[i])
		dot += a * b
		normA += a * a
		normB += b * b
	}
	sim := dot / (math.Sqrt(normA) * math.Sqrt(normB))
	// Rounding can push the result a hair outside [-1, 1].
	return math.Max(-1, math.Min(1, sim))
}
