package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/google/uuid"
	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/vss96/punk-records/internal/api"
	"github.com/vss96/punk-records/internal/domain"
	"github.com/vss96/punk-records/internal/service"
)

// NewHTTPHandler serves MCP over Streamable HTTP. It goes behind api.Server's
// authentication: each session acts for the caller that opened it, and requests
// from any other are refused (ADR-0021).
//
// defaults is the context of a session whose headers set none. A session of a
// member or maintainer key takes its company and team from the key instead.
func NewHTTPHandler(svc *service.Service, defaults domain.CallerContext) http.Handler {
	sessions := mcp.NewStreamableHTTPHandler(func(r *http.Request) *mcp.Server {
		p := api.PrincipalFromContext(r.Context())
		return NewServer(publicErrors{inner: svc.As(p)}, sessionContext(p, defaults, api.ContextFromHeaders(r)))
	}, nil)

	// The SDK ties a session to the user ID in its token info, which only its
	// own middleware can set.
	bound := auth.RequireBearerToken(func(ctx context.Context, _ string, _ *http.Request) (*auth.TokenInfo, error) {
		return &auth.TokenInfo{UserID: api.PrincipalFromContext(ctx).ID}, nil
	}, &auth.RequireBearerTokenOptions{AllowMissingExpiration: true})(sessions)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if api.PrincipalFromContext(r.Context()).ID == "" { // no authentication, so nothing to tie to
			sessions.ServeHTTP(w, r)
			return
		}
		// api.Server has checked the key. The middleware only accepts a token
		// without spaces, which PUNK_API_KEY may have.
		r = r.Clone(r.Context())
		r.Header.Set("Authorization", "Bearer checked")
		bound.ServeHTTP(w, r)
	})
}

// publicErrors keeps the details of a failure of punkd itself, such as the
// address of its embedding provider, in the log, as the REST API does. It wraps
// the service and not the tools, whose own errors tell an agent what is wrong
// with its call. The service is a named field, so that a new Backend method
// can't be left out unnoticed.
type publicErrors struct{ inner Backend }

func (b publicErrors) StoreFact(ctx context.Context, input domain.StoreFactInput) (*domain.StoreFactResult, error) {
	res, err := b.inner.StoreFact(ctx, input)
	return res, publicError(ctx, err)
}

func (b publicErrors) SearchFacts(ctx context.Context, input domain.SearchFactsInput) ([]domain.ScoredFact, error) {
	res, err := b.inner.SearchFacts(ctx, input)
	return res, publicError(ctx, err)
}

func (b publicErrors) ListFacts(ctx context.Context, input domain.ListFactsInput) ([]domain.Fact, error) {
	res, err := b.inner.ListFacts(ctx, input)
	return res, publicError(ctx, err)
}

func (b publicErrors) GetFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	res, err := b.inner.GetFact(ctx, caller, id)
	return res, publicError(ctx, err)
}

func (b publicErrors) ArchiveFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) error {
	return publicError(ctx, b.inner.ArchiveFact(ctx, caller, id))
}

func (b publicErrors) VerifyFact(ctx context.Context, id uuid.UUID, input domain.VerifyFactInput) (*domain.Fact, error) {
	res, err := b.inner.VerifyFact(ctx, id, input)
	return res, publicError(ctx, err)
}

func (b publicErrors) GetOrgHierarchy(ctx context.Context, companySlug string) (*domain.OrgHierarchy, error) {
	res, err := b.inner.GetOrgHierarchy(ctx, companySlug)
	return res, publicError(ctx, err)
}

// publicError logs a server-side failure and returns what the client may see.
func publicError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	status, msg := api.PublicError(err)
	if status < http.StatusInternalServerError {
		return err
	}
	if ctx.Err() == nil && !errors.Is(err, context.Canceled) {
		slog.ErrorContext(ctx, "mcp tool failed", "error", err)
	}
	return errors.New(msg)
}

// sessionContext is the default caller context of p's session.
func sessionContext(p domain.Principal, defaults, headers domain.CallerContext) domain.CallerContext {
	if p.Role != domain.RoleAdmin {
		// The server's own org defaults may name another company or team.
		defaults.CompanySlug, defaults.TeamSlug, defaults.UnitSlug, defaults.FunctionSlug = "", "", "", ""
	}
	merged := defaults.Merge(headers)
	if confined, err := p.Confine(merged); err == nil {
		return confined
	}
	return merged // each tool call reports what is wrong with it
}
