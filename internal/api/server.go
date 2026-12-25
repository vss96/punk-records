package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/service"
)

const maxRequestBodyBytes = 2 << 20

var errRequestBodyTooLarge = errors.New("request body too large")

// ServerOption configures optional HTTP server behavior.
type ServerOption func(*Server)

// WithLogger sets the structured logger used for 5xx errors, readiness failures, and panic recovery.
func WithLogger(logger *slog.Logger) ServerOption {
	return func(s *Server) {
		if logger != nil {
			s.logger = logger
		}
	}
}

// WithReadinessCheck registers a dependency probe (such as a database Ping) for GET /readyz.
func WithReadinessCheck(check func(context.Context) error) ServerOption {
	return func(s *Server) {
		s.readyCheck = check
	}
}

// Server exposes the HTTP REST API (and optional /mcp Streamable HTTP handler) for the fact store.
type Server struct {
	svc        *service.Service
	apiKey     string
	mcpHandler http.Handler
	logger     *slog.Logger
	readyCheck func(context.Context) error
	mux        *http.ServeMux
}

// NewServer constructs an HTTP Server with an optional /mcp handler. With an
// apiKey, every API and /mcp request needs that key or a named one (ADR-0021);
// without, anyone may do everything.
func NewServer(svc *service.Service, apiKey string, mcpHandler http.Handler, opts ...ServerOption) *Server {
	s := &Server{
		svc:        svc,
		apiKey:     strings.TrimSpace(apiKey),
		mcpHandler: mcpHandler,
		logger:     slog.Default(),
		mux:        http.NewServeMux(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(s)
		}
	}
	s.routes()
	return s
}

// Handler returns the root http.Handler with panic recovery and authentication middleware applied.
func (s *Server) Handler() http.Handler {
	return s.recoverPanic(s.mux)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /healthz", s.handleHealth)
	s.mux.HandleFunc("GET /readyz", s.handleReady)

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
	s.mux.Handle("POST /api/v1/facts/batch", s.requireAuth(http.HandlerFunc(s.handleStoreFacts)))
	s.mux.Handle("POST /api/v1/reembed", s.requireAuth(http.HandlerFunc(s.handleReembed)))
	s.mux.Handle("POST /api/v1/facts/search", s.requireAuth(http.HandlerFunc(s.handleSearchFacts)))
	s.mux.Handle("GET /api/v1/facts", s.requireAuth(http.HandlerFunc(s.handleListFacts)))
	s.mux.Handle("GET /api/v1/facts/{id}", s.requireAuth(http.HandlerFunc(s.handleGetFact)))
	s.mux.Handle("POST /api/v1/facts/{id}/archive", s.requireAuth(http.HandlerFunc(s.handleArchiveFact)))
	s.mux.Handle("POST /api/v1/facts/{id}/verify", s.requireAuth(http.HandlerFunc(s.handleVerifyFact)))

	s.mux.Handle("GET /api/v1/proposals", s.requireAuth(http.HandlerFunc(s.handleListProposals)))
	s.mux.Handle("POST /api/v1/proposals/{id}/approve", s.requireAuth(s.handleReview((*service.Service).ApproveFact)))
	s.mux.Handle("POST /api/v1/proposals/{id}/reject", s.requireAuth(s.handleReview((*service.Service).RejectFact)))

	s.mux.Handle("POST /api/v1/keys", s.requireAuth(http.HandlerFunc(s.handleCreateKey)))
	s.mux.Handle("GET /api/v1/keys", s.requireAuth(http.HandlerFunc(s.handleListKeys)))
	s.mux.Handle("POST /api/v1/keys/{name}/revoke", s.requireAuth(http.HandlerFunc(s.handleRevokeKey)))

	if s.mcpHandler != nil {
		s.mux.Handle("/mcp", s.requireAuth(s.mcpHandler))
	}
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleReady(w http.ResponseWriter, r *http.Request) {
	if s.readyCheck != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		if err := s.readyCheck(ctx); err != nil {
			s.logger.ErrorContext(r.Context(), "readiness check failed", "error", err)
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

type slugNameReq struct {
	Slug     string `json:"slug"`
	Name     string `json:"name"`
	UnitSlug string `json:"unit_slug,omitempty"`
}

func (s *Server) handleUpsertCompany(w http.ResponseWriter, r *http.Request) {
	var req slugNameReq
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	co, err := s.as(r).UpsertCompany(r.Context(), req.Slug, req.Name)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, co)
}

func (s *Server) handleListCompanies(w http.ResponseWriter, r *http.Request) {
	cos, err := s.as(r).ListCompanies(r.Context())
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"companies": cos})
}

func (s *Server) handleUpsertUnit(w http.ResponseWriter, r *http.Request) {
	var req slugNameReq
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	u, err := s.as(r).UpsertUnit(r.Context(), r.PathValue("company"), req.Slug, req.Name)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) handleListUnits(w http.ResponseWriter, r *http.Request) {
	units, err := s.as(r).ListUnits(r.Context(), r.PathValue("company"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"units": units})
}

func (s *Server) handleUpsertTeam(w http.ResponseWriter, r *http.Request) {
	var req slugNameReq
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	team, err := s.as(r).UpsertTeam(r.Context(), r.PathValue("company"), req.UnitSlug, req.Slug, req.Name)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, team)
}

func (s *Server) handleListTeams(w http.ResponseWriter, r *http.Request) {
	teams, err := s.as(r).ListTeams(r.Context(), r.PathValue("company"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"teams": teams})
}

func (s *Server) handleUpsertFunction(w http.ResponseWriter, r *http.Request) {
	var req slugNameReq
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	fn, err := s.as(r).UpsertFunction(r.Context(), r.PathValue("company"), req.Slug, req.Name)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fn)
}

func (s *Server) handleListFunctions(w http.ResponseWriter, r *http.Request) {
	funcs, err := s.as(r).ListFunctions(r.Context(), r.PathValue("company"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"functions": funcs})
}

func (s *Server) handleGetOrgHierarchy(w http.ResponseWriter, r *http.Request) {
	org, err := s.as(r).GetOrgHierarchy(r.Context(), r.PathValue("company"))
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, org)
}

func (s *Server) handleStoreFact(w http.ResponseWriter, r *http.Request) {
	var req domain.StoreFactInput
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	req.Context = ContextFromHeaders(r).Merge(req.Context)
	res, err := s.as(r).StoreFact(r.Context(), req)
	if err != nil {
		s.respondError(w, r, err)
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
	if err := decodeJSON(w, r, &req); err != nil {
		s.respondError(w, r, err)
		return
	}
	req.Context = ContextFromHeaders(r).Merge(req.Context)
	results, err := s.as(r).SearchFacts(r.Context(), req)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
}

// pageParams reads the limit and offset query parameters, 0 if not given.
func pageParams(q url.Values) (limit, offset int, err error) {
	for name, dst := range map[string]*int{"limit": &limit, "offset": &offset} {
		if raw := q.Get(name); raw != "" {
			if *dst, err = strconv.Atoi(raw); err != nil {
				return 0, 0, domain.ErrInvalidInput
			}
		}
	}
	return limit, offset, nil
}

func (s *Server) handleListFacts(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	caller := ContextFromHeaders(r).Merge(domain.CallerContext{
		CompanySlug:  q.Get("company"),
		TeamSlug:     q.Get("team"),
		UnitSlug:     q.Get("unit"),
		FunctionSlug: q.Get("function"),
	})

	limit, offset, err := pageParams(q)
	if err != nil {
		s.respondError(w, r, err)
		return
	}

	facts, err := s.as(r).ListFacts(r.Context(), domain.ListFactsInput{
		Context:   caller,
		ScopeType: domain.ScopeType(q.Get("scope_type")),
		Tag:       q.Get("tag"),
		Limit:     limit,
		Offset:    offset,
	})
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"facts": facts})
}

func (s *Server) handleGetFact(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		s.respondError(w, r, domain.ErrInvalidInput)
		return
	}
	fact, err := s.as(r).GetFact(r.Context(), factCaller(r), id)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fact)
}

func (s *Server) handleArchiveFact(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		s.respondError(w, r, domain.ErrInvalidInput)
		return
	}
	if err := s.as(r).ArchiveFact(r.Context(), factCaller(r), id); err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "archived"})
}

func (s *Server) handleVerifyFact(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		s.respondError(w, r, domain.ErrInvalidInput)
		return
	}
	var req domain.VerifyFactInput
	// Everything in the body is optional, so an empty one is fine too.
	if err := decodeJSON(w, r, &req); err != nil && !errors.Is(err, io.EOF) {
		s.respondError(w, r, err)
		return
	}
	req.Context = factCaller(r).Merge(req.Context)
	fact, err := s.as(r).VerifyFact(r.Context(), id, req)
	if err != nil {
		s.respondError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, fact)
}

// factCaller is the caller context of a request for one fact by ID: the
// company comes from the `company` query parameter, else X-Punk-Company.
func factCaller(r *http.Request) domain.CallerContext {
	return ContextFromHeaders(r).Merge(domain.CallerContext{CompanySlug: r.URL.Query().Get("company")})
}

// SetContextHeaders writes non-empty fields of caller onto h as X-Punk-* HTTP
// headers, skipping any value that is not a valid header value.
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
		if v := strings.TrimSpace(kv.val); v != "" && validHeaderValue(v) {
			h.Set(kv.key, v)
		}
	}
}

// validHeaderValue reports whether net/http will send v as a header value: no
// control characters other than tab. A free-text field such as User may hold
// others (say, a newline); SetContextHeaders leaves it out rather than make
// the request fail before it is sent.
func validHeaderValue(v string) bool {
	for i := 0; i < len(v); i++ {
		if b := v[i]; (b < ' ' && b != '\t') || b == 0x7f {
			return false
		}
	}
	return true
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

type responseRecorder struct {
	http.ResponseWriter
	wroteHeader bool
}

func (rw *responseRecorder) WriteHeader(code int) {
	// 1xx informational responses (such as 103 Early Hints) do not commit the
	// response, except 101 Switching Protocols, after which the connection
	// belongs to another protocol.
	if code >= 200 || code == http.StatusSwitchingProtocols {
		rw.wroteHeader = true
	}
	rw.ResponseWriter.WriteHeader(code)
}

func (rw *responseRecorder) Write(p []byte) (int, error) {
	rw.wroteHeader = true
	return rw.ResponseWriter.Write(p)
}

func (rw *responseRecorder) Flush() {
	if fl, ok := rw.ResponseWriter.(http.Flusher); ok {
		rw.wroteHeader = true
		fl.Flush()
	}
}

func (rw *responseRecorder) Unwrap() http.ResponseWriter {
	return rw.ResponseWriter
}

// isAbortHandler reports whether a recovered panic value is http.ErrAbortHandler.
func isAbortHandler(v any) bool {
	err, ok := v.(error)
	return ok && errors.Is(err, http.ErrAbortHandler)
}

func (s *Server) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec := &responseRecorder{ResponseWriter: w}
		defer func() {
			if v := recover(); v != nil {
				// net/http uses ErrAbortHandler to abort a response silently.
				if isAbortHandler(v) {
					panic(v)
				}
				s.logger.ErrorContext(r.Context(), "http handler panic recovered",
					"method", r.Method,
					"path", r.URL.Path,
					"panic", v,
					"stack", string(debug.Stack()),
				)
				if rec.wroteHeader {
					// The response has started, so a 500 can no longer be sent.
					// Abort the connection rather than let net/http finish a
					// truncated response as if it were complete.
					panic(http.ErrAbortHandler)
				}
				writeJSON(rec, http.StatusInternalServerError, map[string]string{"error": "internal server error"})
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

func unwrapResponseWriter(w http.ResponseWriter) http.ResponseWriter {
	for {
		unwrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return w
		}
		w = unwrapper.Unwrap()
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(unwrapResponseWriter(w), r.Body, maxRequestBodyBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return fmt.Errorf("request body exceeds %d bytes: %w", maxErr.Limit, errRequestBodyTooLarge)
		}
		return errors.Join(domain.ErrInvalidInput, err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			return fmt.Errorf("request body exceeds %d bytes: %w", maxErr.Limit, errRequestBodyTooLarge)
		}
		return fmt.Errorf("request body must contain a single JSON value: %w", domain.ErrInvalidInput)
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func statusForError(err error) int {
	switch {
	case errors.Is(err, errRequestBodyTooLarge):
		return http.StatusRequestEntityTooLarge
	case errors.Is(err, domain.ErrInvalidInput):
		return http.StatusBadRequest
	case errors.Is(err, domain.ErrUnauthorized):
		return http.StatusUnauthorized
	case errors.Is(err, domain.ErrForbidden):
		return http.StatusForbidden
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrConflict):
		return http.StatusConflict
	case errors.Is(err, domain.ErrEmbeddingFailed):
		return http.StatusServiceUnavailable
	default:
		return http.StatusInternalServerError
	}
}

func (s *Server) respondError(w http.ResponseWriter, r *http.Request, err error) {
	s.logServerError(r, err)
	writeError(w, err)
}

// logServerError logs err if it is punkd's failure rather than the caller's.
func (s *Server) logServerError(r *http.Request, err error) {
	if statusForError(err) >= http.StatusInternalServerError && r.Context().Err() == nil && !errors.Is(err, context.Canceled) {
		s.logger.ErrorContext(r.Context(), "internal api error",
			"method", r.Method,
			"path", r.URL.Path,
			"error", err,
		)
	}
}

func writeError(w http.ResponseWriter, err error) {
	status, msg := PublicError(err)
	writeJSON(w, status, map[string]string{"error": msg})
}

// PublicError is the status and message a client gets for err.
func PublicError(err error) (status int, msg string) {
	status, msg = statusForError(err), err.Error()
	// The details of a server-side failure go to the log only.
	switch status {
	case http.StatusInternalServerError:
		msg = "internal server error"
	case http.StatusServiceUnavailable:
		msg = "the embedding provider can't be reached, refused the request, or returned an unusable vector; punkd's log says why"
	}
	return status, msg
}
