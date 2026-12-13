package api

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/service"
)

// Server exposes the HTTP REST API (and optional /mcp Streamable HTTP handler) for the fact store.
type Server struct {
	svc        *service.Service
	apiKey     string
	mcpHandler http.Handler
	mux        *http.ServeMux
}

// NewServer constructs an HTTP Server with optional Bearer API key auth and an optional /mcp handler.
func NewServer(svc *service.Service, apiKey string, mcpHandler http.Handler) *Server {
	s := &Server{
		svc:        svc,
		apiKey:     strings.TrimSpace(apiKey),
		mcpHandler: mcpHandler,
		mux:        http.NewServeMux(),
	}
	s.routes()
	return s
}

// Handler returns the root http.Handler with authentication middleware applied.
func (s *Server) Handler() http.Handler {
	return s.mux
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)

	s.mux.Handle("POST /api/v1/companies", s.requireAuth(http.HandlerFunc(s.handleUpsertCompany)))
	s.mux.Handle("GET /api/v1/companies", s.requireAuth(http.HandlerFunc(s.handleListCompanies)))

	s.mux.Handle("POST /api/v1/companies/{company}/units", s.requireAuth(http.HandlerFunc(s.handleUpsertUnit)))
	s.mux.Handle("GET /api/v1/companies/{company}/units", s.requireAuth(http.HandlerFunc(s.handleListUnits)))

	s.mux.Handle("POST /api/v1/companies/{company}/teams", s.requireAuth(http.HandlerFunc(s.handleUpsertTeam)))
	s.mux.Handle("GET /api/v1/companies/{company}/teams", s.requireAuth(http.HandlerFunc(s.handleListTeams)))

	s.mux.Handle("POST /api/v1/companies/{company}/functions", s.requireAuth(http.HandlerFunc(s.handleUpsertFunction)))
	s.mux.Handle("GET /api/v1/companies/{company}/functions", s.requireAuth(http.HandlerFunc(s.handleListFunctions)))

	s.mux.Handle("GET /api/v1/companies/{company}/org", s.requireAuth(http.HandlerFunc(s.handleGetOrgHierarchy)))

	s.mux.Handle("POST /api/v1/facts", s.requireAuth(http.HandlerFunc(s.handleStoreFact)))
	s.mux.Handle("POST /api/v1/facts/search", s.requireAuth(http.HandlerFunc(s.handleSearchFacts)))
	s.mux.Handle("GET /api/v1/facts", s.requireAuth(http.HandlerFunc(s.handleListFacts)))
	s.mux.Handle("GET /api/v1/facts/{id}", s.requireAuth(http.HandlerFunc(s.handleGetFact)))
	s.mux.Handle("POST /api/v1/facts/{id}/archive", s.requireAuth(http.HandlerFunc(s.handleArchiveFact)))

	if s.mcpHandler != nil {
		s.mux.Handle("/mcp", s.requireAuth(s.mcpHandler))
	}
}

func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.apiKey == "" {
			next.ServeHTTP(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(auth, prefix) {
			writeError(w, domain.ErrUnauthorized)
			return
		}
		token := strings.TrimSpace(strings.TrimPrefix(auth, prefix))
		if subtle.ConstantTimeCompare([]byte(token), []byte(s.apiKey)) != 1 {
			writeError(w, domain.ErrUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type slugNameReq struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	UnitSlug string `json:"unit_slug,omitempty"`
}

func (s *Server) handleUpsertCompany(w http.ResponseWriter, r *http.Request) {
	var req slugNameReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	co, err := s.svc.UpsertCompany(r.Context(), req.Slug, req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, co)
}

func (s *Server) handleListCompanies(w http.ResponseWriter, r *http.Request) {
	cos, err := s.svc.ListCompanies(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"companies": cos})
}

func (s *Server) handleUpsertUnit(w http.ResponseWriter, r *http.Request) {
	var req slugNameReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	u, err := s.svc.UpsertUnit(r.Context(), r.PathValue("company"), req.Slug, req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleListUnits(w http.ResponseWriter, r *http.Request) {
	units, err := s.svc.ListUnits(r.Context(), r.PathValue("company"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"units": units})
}

func (s *Server) handleUpsertTeam(w http.ResponseWriter, r *http.Request) {
	var req slugNameReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	team, err := s.svc.UpsertTeam(r.Context(), r.PathValue("company"), req.UnitSlug, req.Slug, req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, team)
}

func (s *Server) handleListTeams(w http.ResponseWriter, r *http.Request) {
	teams, err := s.svc.ListTeams(r.Context(), r.PathValue("company"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"teams": teams})
}

func (s *Server) handleUpsertFunction(w http.ResponseWriter, r *http.Request) {
	var req slugNameReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	fn, err := s.svc.UpsertFunction(r.Context(), r.PathValue("company"), req.Slug, req.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fn)
}

func (s *Server) handleListFunctions(w http.ResponseWriter, r *http.Request) {
	funcs, err := s.svc.ListFunctions(r.Context(), r.PathValue("company"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"functions": funcs})
}

func (s *Server) handleGetOrgHierarchy(w http.ResponseWriter, r *http.Request) {
	org, err := s.svc.GetOrgHierarchy(r.Context(), r.PathValue("company"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func (s *Server) handleStoreFact(w http.ResponseWriter, r *http.Request) {
	var req domain.StoreFactInput
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	req.Context = ContextFromHeaders(r).Merge(req.Context)
	res, err := s.svc.StoreFact(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	status := http.StatusCreated
	if res.Deduplicated {
		status = http.StatusOK
	}
	writeJSON(w, status, res)
}

func (s *Server) handleSearchFacts(w http.ResponseWriter, r *http.Request) {
	var req domain.SearchFactsInput
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, err)
		return
	}
	req.Context = ContextFromHeaders(r).Merge(req.Context)
	results, err := s.svc.SearchFacts(r.Context(), req)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

func (s *Server) handleListFacts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	caller := ContextFromHeaders(r).Merge(domain.CallerContext{
		CompanySlug:  q.Get("company"),
		TeamSlug:     q.Get("team"),
		UnitSlug:     q.Get("unit"),
		FunctionSlug: q.Get("function"),
	})

	limit := 0
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, domain.ErrInvalidInput)
			return
		}
		limit = n
	}
	offset := 0
	if raw := q.Get("offset"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			writeError(w, domain.ErrInvalidInput)
			return
		}
		offset = n
	}

	facts, err := s.svc.ListFacts(r.Context(), domain.ListFactsInput{
		Context:   caller,
		ScopeType: domain.ScopeType(q.Get("scope_type")),
		Tag:       q.Get("tag"),
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"facts": facts})
}

func (s *Server) handleGetFact(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, domain.ErrInvalidInput)
		return
	}
	fact, err := s.svc.GetFact(r.Context(), factCaller(r), id)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, fact)
}

func (s *Server) handleArchiveFact(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		writeError(w, domain.ErrInvalidInput)
		return
	}
	if err := s.svc.ArchiveFact(r.Context(), factCaller(r), id); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "archived"})
}

// factCaller is the caller context of a request for one fact by ID: the
// company comes from the `company` query parameter, else X-Punk-Company.
func factCaller(r *http.Request) domain.CallerContext {
	return ContextFromHeaders(r).Merge(domain.CallerContext{CompanySlug: r.URL.Query().Get("company")})
}

// SetContextHeaders writes non-empty fields of caller onto h as X-Punk-* HTTP headers.
// It is the inverse of ContextFromHeaders.
func SetContextHeaders(h http.Header, caller domain.CallerContext) {
	for _, kv := range []struct{ key, val string }{
		{"X-Punk-Company", caller.CompanySlug},
		{"X-Punk-Team", caller.TeamSlug},
		{"X-Punk-Unit", caller.UnitSlug},
		{"X-Punk-Function", caller.FunctionSlug},
		{"X-Punk-User", caller.User},
		{"X-Punk-Session-ID", caller.SessionID},
		{"X-Punk-Agent", caller.Agent},
	} {
		if v := strings.TrimSpace(kv.val); v != "" {
			h.Set(kv.key, v)
		}
	}
}

// ContextFromHeaders extracts optional organizational context from X-Punk-* HTTP headers.
func ContextFromHeaders(r *http.Request) domain.CallerContext {
	return domain.CallerContext{
		CompanySlug:  strings.TrimSpace(r.Header.Get("X-Punk-Company")),
		TeamSlug:     strings.TrimSpace(r.Header.Get("X-Punk-Team")),
		UnitSlug:     strings.TrimSpace(r.Header.Get("X-Punk-Unit")),
		FunctionSlug: strings.TrimSpace(r.Header.Get("X-Punk-Function")),
		User:         strings.TrimSpace(r.Header.Get("X-Punk-User")),
		SessionID:    strings.TrimSpace(r.Header.Get("X-Punk-Session-ID")),
		Agent:        strings.TrimSpace(r.Header.Get("X-Punk-Agent")),
	}
}

func decodeJSON(r *http.Request, dst any) error {
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2<<20))
	if err := dec.Decode(dst); err != nil {
		return errors.Join(domain.ErrInvalidInput, err)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, domain.ErrInvalidInput):
		status = http.StatusBadRequest
	case errors.Is(err, domain.ErrUnauthorized):
		status = http.StatusUnauthorized
	case errors.Is(err, domain.ErrNotFound):
		status = http.StatusNotFound
	case errors.Is(err, domain.ErrConflict):
		status = http.StatusConflict
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}
