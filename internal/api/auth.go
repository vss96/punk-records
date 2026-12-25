package api

import (
	"context"
	"crypto/subtle"
	"fmt"
	"net/http"
	"strings"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/service"
)

type principalKey struct{}

// PrincipalFromContext returns who a request that passed authentication is. For
// any other context it is the zero Principal, which may do nothing.
func PrincipalFromContext(ctx context.Context) domain.Principal {
	p, _ := ctx.Value(principalKey{}).(domain.Principal)
	return p
}

// requireAuth identifies the caller by its bearer token, either PUNK_API_KEY
// or a named key, and passes that on in the request's context.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, err := s.authenticate(r)
		if err != nil {
			s.respondError(w, r, err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), principalKey{}, p)))
	})
}

func (s *Server) authenticate(r *http.Request) (domain.Principal, error) {
	if s.apiKey == "" {
		return domain.Unauthenticated(), nil
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return domain.Principal{}, domain.ErrUnauthorized
	}
	token = strings.TrimSpace(token)
	if subtle.ConstantTimeCompare([]byte(token), []byte(s.apiKey)) == 1 {
		return domain.RootPrincipal(), nil
	}
	return s.svc.Authenticate(r.Context(), token)
}

// as returns the service acting for the request's caller. Every handler behind
// requireAuth goes through it.
func (s *Server) as(r *http.Request) *service.Service {
	return s.svc.As(PrincipalFromContext(r.Context()))
}

func (s *Server) handleCreateKey(w http.ResponseWriter, r *http.Request) {
	var req domain.CreateKeyInput
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	if s.apiKey == "" {
		s.respondError(w, r, fmt.Errorf("punkd runs without authentication, so a key would protect nothing; set PUNK_API_KEY on punkd first: %w", domain.ErrConflict))
		return
	}
	created, err := s.as(r).CreateKey(r.Context(), req)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) handleListKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := s.as(r).ListKeys(r.Context())
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"keys": keys})
}

func (s *Server) handleRevokeKey(w http.ResponseWriter, r *http.Request) {
	key, err := s.as(r).RevokeKey(r.Context(), r.PathValue("name"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, key)
}
