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

// LocalHash is a deterministic, dependency-free hashing embedder intended ONLY for local
// development and automated tests. It uses signed FNV-1a projections of word unigrams and
// character 3-grams and produces unit-normalized vectors.
type LocalHash struct {
	dimensions int
}

// NewLocalHash constructs a LocalHash provider with the requested dimension (defaults to 256).
func NewLocalHash(dimensions int) *LocalHash {
	if dimensions <= 0 {
		dimensions = defaultLocalHashDim
	}
	return &LocalHash{dimensions: dimensions}
}

func (p *LocalHash) Name() string    { return "localhash" }
func (p *LocalHash) Model() string   { return fmt.Sprintf("localhash-v1-%d", p.dimensions) }
func (p *LocalHash) Dimensions() int { return p.dimensions }

func (p *LocalHash) Embed(_ context.Context, text string, _ TaskType) ([]float32, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return nil, fmt.Errorf("cannot embed empty text")
	}

	vec := make([]float64, p.dimensions)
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
		out := make([]float32, p.dimensions)
		out[0] = 1.0
		return out, nil
	}

	invNorm := 1.0 / math.Sqrt(normSq)
	out := make([]float32, p.dimensions)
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
