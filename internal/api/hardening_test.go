package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/embedder"
	"github.com/vss96/punk-records/internal/service"
	"github.com/vss96/punk-records/internal/store/memory"
)

type failingEmbedder struct{ err error }

// infoAwareWriter mirrors net/http's real response writer for 1xx informational
// headers: 1xx statuses do not commit finalStatus, while >= 200 commits it once.
type infoAwareWriter struct {
	header      http.Header
	finalStatus int
	body        bytes.Buffer
}

func (w *infoAwareWriter) Header() http.Header { return w.header }
func (w *infoAwareWriter) WriteHeader(code int) {
	if (code >= 200 || code == http.StatusSwitchingProtocols) && w.finalStatus == 0 {
		w.finalStatus = code
	}
}
func (w *infoAwareWriter) Write(p []byte) (int, error) {
	if w.finalStatus == 0 {
		w.finalStatus = http.StatusOK
	}
	return w.body.Write(p)
}

func (f failingEmbedder) Name() string     { return "failing" }
func (f failingEmbedder) Model() string    { return "failing-v1" }
func (f failingEmbedder) Dimensions() int  { return 4 }
func (f failingEmbedder) Concurrency() int { return 1 }
func (f failingEmbedder) Embed(context.Context, string, embedder.TaskType) (domain.Embedding, error) {
	return domain.Embedding{}, f.err
}

func TestRequestBodyLimitReturns413AndClientMapsToInvalidInput(t *testing.T) {
	svc := service.New(memory.New(), embedder.NewLocalHash(64))
	srv := NewServer(svc, "", nil)
	httpCli := newHandlerHTTPClient(srv.Handler())

	oversized := strings.Repeat("a", maxRequestBodyBytes+1024)
	body := `{"slug":"acme","name":"` + oversized + `"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/companies", strings.NewReader(body))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want %d (body=%s)", rec.Code, http.StatusRequestEntityTooLarge, rec.Body.String())
	}

	client := NewClient("http://punkd.local", "", httpCli)
	if _, err := client.UpsertCompany(context.Background(), "acme", oversized); !errors.Is(err, domain.ErrInvalidInput) {
		t.Fatalf("client.UpsertCompany oversized: want ErrInvalidInput, got %v", err)
	}
}

func TestStrictJSONDecoding(t *testing.T) {
	svc := service.New(memory.New(), embedder.NewLocalHash(64))
	srv := NewServer(svc, "", nil)

	cases := []struct {
		name   string
		path   string
		body   string
		status int
	}{
		{
			name:   "unknown field on upsert company",
			path:   "/api/v1/companies",
			body:   `{"slug":"acme","name":"Acme","extra":1}`,
			status: http.StatusBadRequest,
		},
		{
			name:   "misspelled field on store fact",
			path:   "/api/v1/facts",
			body:   `{"context":{"company":"acme"},"content":"hello","dedupMode":"skip"}`,
			status: http.StatusBadRequest,
		},
		{
			name:   "two concatenated json objects",
			path:   "/api/v1/companies",
			body:   `{"slug":"a","name":"A"}{"slug":"b","name":"B"}`,
			status: http.StatusBadRequest,
		},
		{
			name:   "trailing non-json token",
			path:   "/api/v1/companies",
			body:   `{"slug":"a","name":"A"} trailing`,
			status: http.StatusBadRequest,
		},
		{
			name:   "trailing whitespace and newline allowed",
			path:   "/api/v1/companies",
			body:   "{\"slug\":\"a\",\"name\":\"A\"}\n  \t",
			status: http.StatusOK,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			rec := httptest.NewRecorder()
			srv.Handler().ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (body=%s)", rec.Code, tc.status, rec.Body.String())
			}
		})
	}
}

func TestInternalErrorsAreSanitizedAndLogged(t *testing.T) {
	ctx := context.Background()
	st := memory.New()
	if _, err := st.UpsertCompany(ctx, "acme", "Acme"); err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	secretErr := errors.New("pgx dial tcp 10.0.0.42:5432: connection refused")
	svc := service.New(st, failingEmbedder{err: secretErr})
	srv := NewServer(svc, "", nil, WithLogger(logger))

	req := httptest.NewRequest(http.MethodPost, "/api/v1/facts", strings.NewReader(`{"context":{"company":"acme"},"scope_type":"company","content":"secret failure"}`))
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	var resp map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal error body: %v", err)
	}
	if resp["error"] != "internal server error" {
		t.Fatalf("error = %q, want %q", resp["error"], "internal server error")
	}
	if strings.Contains(rec.Body.String(), "10.0.0.42") {
		t.Fatalf("internal detail leaked to HTTP client: %s", rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "10.0.0.42:5432") {
		t.Fatalf("expected internal error details in server logs, got %s", logBuf.String())
	}

	// Client-canceled requests must not emit false ERROR logs.
	logBuf.Reset()
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledSvc := service.New(st, failingEmbedder{err: context.Canceled})
	canceledSrv := NewServer(canceledSvc, "", nil, WithLogger(logger))
	canceledReq := httptest.NewRequest(http.MethodPost, "/api/v1/facts", strings.NewReader(`{"context":{"company":"acme"},"scope_type":"company","content":"canceled"}`)).WithContext(cancelCtx)
	canceledSrv.Handler().ServeHTTP(httptest.NewRecorder(), canceledReq)
	if logBuf.Len() != 0 {
		t.Fatalf("expected no internal error log for canceled request, got %s", logBuf.String())
	}
}

func TestEmbeddingFailureIsNamedButNotDetailed(t *testing.T) {
	st := memory.New()
	if _, err := st.UpsertCompany(context.Background(), "acme", "Acme"); err != nil {
		t.Fatalf("UpsertCompany: %v", err)
	}
	var logBuf bytes.Buffer
	err := fmt.Errorf("ollama: %w: dial tcp 10.0.0.42:11434: connection refused", domain.ErrEmbeddingFailed)
	srv := NewServer(service.New(st, failingEmbedder{err: err}), "", nil, WithLogger(slog.New(slog.NewJSONHandler(&logBuf, nil))))

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/facts/search", strings.NewReader(`{"context":{"company":"acme"},"query":"x"}`)))
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "embedding provider") {
		t.Fatalf("got %d %s, want 503 naming the embedding provider", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "10.0.0.42") {
		t.Fatalf("internal detail leaked to HTTP client: %s", rec.Body)
	}
	if !strings.Contains(logBuf.String(), "10.0.0.42:11434") {
		t.Fatalf("expected the details in the server log, got %s", logBuf.String())
	}
}

func TestPanicRecoveryAndErrAbortHandler(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	svc := service.New(memory.New(), embedder.NewLocalHash(64))

	panicHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("abort") == "1" {
			panic(http.ErrAbortHandler)
		}
		if r.URL.Query().Get("early") == "1" {
			w.WriteHeader(http.StatusEarlyHints)
			panic("boom after 103")
		}
		panic("boom")
	})
	srv := NewServer(svc, "", panicHandler, WithLogger(logger))

	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("panic status = %d, want 500", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), `"internal server error"`) {
		t.Fatalf("unexpected panic body: %s", rec.Body.String())
	}
	if !strings.Contains(logBuf.String(), "http handler panic recovered") {
		t.Fatalf("expected panic log entry, got %s", logBuf.String())
	}

	// 1xx informational headers do not commit the final status code (unlike
	// httptest.ResponseRecorder, real net/http writers accept a final status after 1xx).
	earlyWriter := &infoAwareWriter{header: make(http.Header)}
	srv.Handler().ServeHTTP(earlyWriter, httptest.NewRequest(http.MethodGet, "/mcp?early=1", nil))
	if earlyWriter.finalStatus != http.StatusInternalServerError {
		t.Fatalf("103+panic finalStatus = %d, want 500", earlyWriter.finalStatus)
	}
	if !strings.Contains(earlyWriter.body.String(), `"internal server error"`) {
		t.Fatalf("103+panic body = %q, want internal server error JSON", earlyWriter.body.String())
	}

	defer func() {
		v := recover()
		if !isAbortHandler(v) {
			t.Fatalf("expected http.ErrAbortHandler to re-panic, got %v", v)
		}
	}()
	abortReq := httptest.NewRequest(http.MethodGet, "/mcp?abort=1", nil)
	srv.Handler().ServeHTTP(httptest.NewRecorder(), abortReq)
}

// TestPanicAfterResponseStartedAborts checks that a panic after the handler
// has written part of a response aborts it (http.ErrAbortHandler) instead of
// letting net/http finish it as if it were complete, and is still logged.
func TestPanicAfterResponseStartedAborts(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	svc := service.New(memory.New(), embedder.NewLocalHash(64))
	partial := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"partial":`))
		panic("boom mid-response")
	})
	srv := NewServer(svc, "", partial, WithLogger(logger))

	func() {
		defer func() {
			if v := recover(); !isAbortHandler(v) {
				t.Fatalf("panic after the response started: got %v, want http.ErrAbortHandler", v)
			}
		}()
		srv.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/mcp", nil))
	}()
	if !strings.Contains(logBuf.String(), "boom mid-response") {
		t.Fatalf("expected the original panic to be logged, got %s", logBuf.String())
	}

	// Over a real connection the client sees the response cut off, not a clean end.
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/mcp")
	if err == nil {
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Fatal("client read a complete response; want the connection aborted")
	}
}

func TestReadinessEndpoint(t *testing.T) {
	svc := service.New(memory.New(), embedder.NewLocalHash(64))

	// Nil readiness check reports 200 OK.
	srvNil := NewServer(svc, "secret", nil)
	rec := httptest.NewRecorder()
	srvNil.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("nil readyCheck status = %d, want 200", rec.Code)
	}

	// Succeeding check reports 200 OK without auth.
	srvOK := NewServer(svc, "secret", nil, WithReadinessCheck(func(context.Context) error { return nil }))
	rec = httptest.NewRecorder()
	srvOK.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("ok readyCheck status = %d, want 200", rec.Code)
	}

	// Failing check reports 503 Service Unavailable and logs failure.
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logBuf, nil))
	srvFail := NewServer(svc, "secret", nil,
		WithLogger(logger),
		WithReadinessCheck(func(context.Context) error { return errors.New("db unreachable") }),
	)
	rec = httptest.NewRecorder()
	srvFail.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("failing readyCheck status = %d, want 503", rec.Code)
	}
	if !strings.Contains(logBuf.String(), "readiness check failed") {
		t.Fatalf("expected readiness failure log, got %s", logBuf.String())
	}
}

func TestResponseRecorderImplementsFlusherAndUnwrap(t *testing.T) {
	base := httptest.NewRecorder()
	rec := &responseRecorder{ResponseWriter: base}

	if rec.Unwrap() != base {
		t.Fatalf("Unwrap() did not return underlying writer")
	}
	flusher, ok := any(rec).(http.Flusher)
	if !ok {
		t.Fatalf("responseRecorder does not implement http.Flusher")
	}
	flusher.Flush()
	if !base.Flushed || !rec.wroteHeader {
		t.Fatalf("Flush() did not flush underlying writer or mark wroteHeader")
	}
}
