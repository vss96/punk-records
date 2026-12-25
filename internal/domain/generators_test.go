package domain

import (
	"math"
	"time"

	"github.com/google/uuid"
	"pgregory.net/rapid"
)

// Generators shared by the domain property tests.

func genUUID() *rapid.Generator[uuid.UUID] {
	return rapid.Custom(func(t *rapid.T) uuid.UUID {
		var id uuid.UUID
		copy(id[:], rapid.SliceOfN(rapid.Byte(), 16, 16).Draw(t, "uuid bytes"))
		return id
	})
}

var allScopeTypes = []ScopeType{ScopeTeam, ScopeUnit, ScopeFunction, ScopeCompany}

func genScope() *rapid.Generator[Scope] {
	return rapid.Custom(func(t *rapid.T) Scope {
		switch rapid.SampledFrom(allScopeTypes).Draw(t, "scope type") {
		case ScopeTeam:
			return TeamScope(genUUID().Draw(t, "team id"))
		case ScopeUnit:
			return UnitScope(genUUID().Draw(t, "unit id"))
		case ScopeFunction:
			return FunctionScope(genUUID().Draw(t, "function id"))
		default:
			return CompanyScope()
		}
	})
}

// genFloat32 includes the values validation must care about: zero, NaN, and infinities.
func genFloat32() *rapid.Generator[float32] {
	return rapid.OneOf(
		rapid.Float32Range(-10, 10),
		rapid.Just(float32(0)),
		rapid.Just(float32(math.NaN())),
		rapid.Just(float32(math.Inf(1))),
		rapid.Just(float32(math.Inf(-1))),
	)
}

// genValidEmbedding draws a valid embedding of model "m" and the given dimension.
func genValidEmbedding(dim int) *rapid.Generator[Embedding] {
	return rapid.Custom(func(t *rapid.T) Embedding {
		vec := rapid.SliceOfN(rapid.Float32Range(-1000, 1000), dim, dim).
			Filter(func(v []float32) bool {
				for _, x := range v {
					if x != 0 {
						return true
					}
				}
				return false
			}).Draw(t, "vector")
		e, err := NewEmbedding("m", vec, dim)
		if err != nil {
			t.Fatalf("NewEmbedding(valid): %v", err)
		}
		return e
	})
}

// genTime draws a UTC time with microsecond precision, as PostgreSQL stores it.
func genTime() *rapid.Generator[time.Time] {
	return rapid.Custom(func(t *rapid.T) time.Time {
		micros := rapid.Int64Range(0, 4102444800_000000).Draw(t, "unix micros") // 1970..2100
		return time.UnixMicro(micros).UTC()
	})
}

func genFact() *rapid.Generator[Fact] {
	return rapid.Custom(func(t *rapid.T) Fact {
		f := Fact{
			ID:              genUUID().Draw(t, "id"),
			CompanyID:       genUUID().Draw(t, "company id"),
			Scope:           genScope().Draw(t, "scope"),
			ScopeSlug:       rapid.String().Draw(t, "scope slug"),
			Content:         rapid.String().Draw(t, "content"),
			Summary:         rapid.String().Draw(t, "summary"),
			SourceSessionID: rapid.String().Draw(t, "session"),
			SourceAgent:     rapid.String().Draw(t, "agent"),
			CreatedBy:       rapid.String().Draw(t, "user"),
			CreatedByKey:    rapid.String().Draw(t, "key"),
			ReviewedByKey:   rapid.String().Draw(t, "reviewer"),
			Confidence:      Confidence(rapid.Float32Range(0.01, 1).Draw(t, "confidence")),
			Status:          rapid.SampledFrom([]FactStatus{StatusActive, StatusSuperseded, StatusArchived, StatusProposed}).Draw(t, "status"),
			EmbeddingModel:  rapid.String().Draw(t, "model"),
			EmbeddingDim:    rapid.IntRange(1, 4096).Draw(t, "dim"),
			CreatedAt:       genTime().Draw(t, "created"),
			UpdatedAt:       genTime().Draw(t, "updated"),
		}
		if tags := rapid.SliceOfN(rapid.String(), 0, 4).Draw(t, "tags"); len(tags) > 0 {
			f.Tags = tags
		}
		if meta := rapid.MapOfN(rapid.String(), rapid.String(), 0, 3).Draw(t, "metadata"); len(meta) > 0 {
			f.Metadata = make(map[string]any, len(meta))
			for k, v := range meta {
				f.Metadata[k] = v
			}
		}
		f.SupersededBy = rapid.Ptr(genUUID(), true).Draw(t, "superseded by")
		f.Supersedes = rapid.Ptr(genUUID(), true).Draw(t, "supersedes")
		f.ReviewedAt = rapid.Ptr(genTime(), true).Draw(t, "reviewed at")
		f.ExpiresAt = rapid.Ptr(genTime(), true).Draw(t, "expires at")
		return f
	})
}
