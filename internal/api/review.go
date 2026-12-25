package api

import (
	"context"
	"net/http"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/service"
)

func (s *Server) handleListProposals(w http.ResponseWriter, r *http.Request) {
	limit, offset, err := pageParams(r.URL.Query())
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	facts, err := s.as(r).ListProposals(r.Context(), domain.ListProposalsInput{Context: factCaller(r), Limit: limit, Offset: offset})
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"facts": facts})
}

// handleReview handles approving or rejecting a proposed fact, whichever decide does.
func (s *Server) handleReview(decide func(*service.Service, context.Context, domain.CallerContext, uuid.UUID) (*domain.Fact, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, err := uuid.Parse(r.PathValue("id"))
		if err != nil {
			s.respondError(w, r, domain.ErrInvalidInput)
			return
		}
		fact, err := decide(s.as(r), r.Context(), factCaller(r), id)
		if err != nil {
			s.respondError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, fact)
	})
}
