package mcpserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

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
		server := NewServer(svc.As(p), sessionContext(p, defaults, api.ContextFromHeaders(r)))
		server.AddReceivingMiddleware(hideServerErrors)
		return server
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

// hideServerErrors keeps the details of a failure of punkd itself, such as the
// address of its embedding provider, in the log, as the REST API does.
func hideServerErrors(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		tool, ok := res.(*mcp.CallToolResult)
		if err != nil || !ok || tool == nil || tool.GetError() == nil {
			return res, err
		}
		status, msg := api.PublicError(tool.GetError())
		if status < http.StatusInternalServerError {
			return res, nil
		}
		if ctx.Err() == nil {
			slog.ErrorContext(ctx, "mcp tool failed", "error", tool.GetError())
		}
		var public mcp.CallToolResult
		public.SetError(errors.New(msg))
		return &public, nil
	}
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
