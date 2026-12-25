package embedder

import (
	"context"
	"fmt"
	"hash/fnv"
	"math"
	"strings"
	"unicode"
)

const defaultLocalHashDim = 256

// localHash is a deterministic, dependency-free hashing embedder intended ONLY for local
// development and automated tests. It uses signed FNV-1a projections of word unigrams and
// character 3-grams and produces unit-normalized vectors.
type localHash struct {
	dims int
}

// NewLocalHash constructs a localhash Embedder with the requested dimension (defaults to 256).
func NewLocalHash(dimensions int) Embedder {
	if dimensions <= 0 {
		dimensions = defaultLocalHashDim
	}
	return wrapProvider(&localHash{dims: dimensions})
}

func (p *localHash) name() string     { return "localhash" }
func (p *localHash) model() string    { return fmt.Sprintf("localhash-v1-%d", p.dims) }
func (p *localHash) dimensions() int  { return p.dims }
func (p *localHash) concurrency() int { return 1 }

func (p *localHash) embed(_ context.Context, trimmed string, _ TaskType) ([]float32, error) {
	vec := make([]float64, p.dims)
	words := tokenizeWords(trimmed)
	for _, w := range words {
		addHashedFeature(vec, "w:"+w, 2.0)
		runes := []rune(w)
		for i := 0; i+3 <= len(runes); i++ {
			addHashedFeature(vec, "c:"+string(runes[i:i+3]), 0.6)
		}
	}

	var normSq float64
	for _, v := range vec {
		normSq += v * v
	}
	if normSq == 0 {
		// Deterministic fallback unit vector for punctuation-only inputs.
		out := make([]float32, p.dims)
		out[0] = 1.0
		return out, nil
	}

	invNorm := 1.0 / math.Sqrt(normSq)
	out := make([]float32, p.dims)
	for i, v := range vec {
		out[i] = float32(v * invNorm)
	}
	return out, nil
}

func tokenizeWords(text string) []string {
	lower := strings.ToLower(text)
	return strings.FieldsFunc(lower, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

func addHashedFeature(vec []float64, token string, weight float64) {
	h := fnv.New64a()
	_, _ = h.Write([]byte(token))
	sum := h.Sum64()
	idx := int(sum % uint64(len(vec)))
	sign := 1.0
	if (sum>>63)&1 == 1 {
		sign = -1.0
	}
	vec[idx] += sign * weight
}
