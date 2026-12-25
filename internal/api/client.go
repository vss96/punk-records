package api

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vss96/punk-records/internal/domain"
)

// Client is a typed HTTP client for the punkd REST API.
type Client struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client
}

// NewClient creates a new punkd HTTP API client.
func NewClient(baseURL, apiKey string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     strings.TrimSpace(apiKey),
		httpClient: httpClient,
	}
}

// Health checks punkd's GET /healthz liveness probe.
func (c *Client) Health(ctx context.Context) error {
	return c.checkProbe(ctx, "/healthz")
}

// Ready checks punkd's GET /readyz readiness probe.
func (c *Client) Ready(ctx context.Context) error {
	return c.checkProbe(ctx, "/readyz")
}

func (c *Client) checkProbe(ctx context.Context, path string) error {
	var resp struct {
		Status string `json:"status"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &resp); err != nil {
		return err
	}
	if resp.Status != "ok" {
		return fmt.Errorf("unexpected %s status %q", path, resp.Status)
	}
	return nil
}

func (c *Client) UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error) {
	var out domain.Company
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/companies", slugNameReq{Slug: slug, Name: name}, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListCompanies(ctx context.Context) ([]domain.Company, error) {
	var resp struct {
		Companies []domain.Company `json:"companies"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/companies", nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Companies, nil
}

func (c *Client) UpsertUnit(ctx context.Context, companySlug, slug, name string) (*domain.Unit, error) {
	path, err := companyPath(companySlug, "/units")
	if err != nil {
		return nil, err
	}
	var out domain.Unit
	if err := c.doJSON(ctx, http.MethodPost, path, slugNameReq{Slug: slug, Name: name}, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListUnits(ctx context.Context, companySlug string) ([]domain.Unit, error) {
	path, err := companyPath(companySlug, "/units")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Units []domain.Unit `json:"units"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Units, nil
}

func (c *Client) UpsertTeam(ctx context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error) {
	path, err := companyPath(companySlug, "/teams")
	if err != nil {
		return nil, err
	}
	var out domain.Team
	if err := c.doJSON(ctx, http.MethodPost, path, slugNameReq{Slug: slug, Name: name, UnitSlug: unitSlug}, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListTeams(ctx context.Context, companySlug string) ([]domain.Team, error) {
	path, err := companyPath(companySlug, "/teams")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Teams []domain.Team `json:"teams"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Teams, nil
}

func (c *Client) UpsertFunction(ctx context.Context, companySlug, slug, name string) (*domain.Function, error) {
	path, err := companyPath(companySlug, "/functions")
	if err != nil {
		return nil, err
	}
	var out domain.Function
	if err := c.doJSON(ctx, http.MethodPost, path, slugNameReq{Slug: slug, Name: name}, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) ListFunctions(ctx context.Context, companySlug string) ([]domain.Function, error) {
	path, err := companyPath(companySlug, "/functions")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Functions []domain.Function `json:"functions"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Functions, nil
}

func (c *Client) GetOrgHierarchy(ctx context.Context, companySlug string) (*domain.OrgHierarchy, error) {
	path, err := companyPath(companySlug, "/org")
	if err != nil {
		return nil, err
	}
	var out domain.OrgHierarchy
	if err := c.doJSON(ctx, http.MethodGet, path, nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) StoreFact(ctx context.Context, input domain.StoreFactInput) (*domain.StoreFactResult, error) {
	var out domain.StoreFactResult
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/facts", input, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) SearchFacts(ctx context.Context, input domain.SearchFactsInput) ([]domain.ScoredFact, error) {
	var resp struct {
		Results []domain.ScoredFact `json:"results"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/facts/search", input, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Results, nil
}

func (c *Client) ListFacts(ctx context.Context, input domain.ListFactsInput) ([]domain.Fact, error) {
	q := url.Values{}
	if input.Context.CompanySlug != "" {
		q.Set("company", input.Context.CompanySlug)
	}
	if input.Context.TeamSlug != "" {
		q.Set("team", input.Context.TeamSlug)
	}
	if input.Context.UnitSlug != "" {
		q.Set("unit", input.Context.UnitSlug)
	}
	if input.Context.FunctionSlug != "" {
		q.Set("function", input.Context.FunctionSlug)
	}
	if input.ScopeType != "" {
		q.Set("scope_type", string(input.ScopeType))
	}
	if input.Tag != "" {
		q.Set("tag", input.Tag)
	}
	if input.Limit > 0 {
		q.Set("limit", strconv.Itoa(input.Limit))
	}
	if input.Offset > 0 {
		q.Set("offset", strconv.Itoa(input.Offset))
	}
	path := "/api/v1/facts"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var resp struct {
		Facts []domain.Fact `json:"facts"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &input.Context, &resp); err != nil {
		return nil, err
	}
	return resp.Facts, nil
}

// GetFact fetches a fact of the caller's company by UUID.
func (c *Client) GetFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	var out domain.Fact
	path := factPath(caller, id, "")
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &caller, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ArchiveFact archives a fact of the caller's company by UUID.
func (c *Client) ArchiveFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) error {
	return c.doJSON(ctx, http.MethodPost, factPath(caller, id, "/archive"), nil, &caller, nil)
}

// VerifyFact records that a fact of the caller's company was checked and still holds.
func (c *Client) VerifyFact(ctx context.Context, id uuid.UUID, input domain.VerifyFactInput) (*domain.Fact, error) {
	var out domain.Fact
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/facts/"+id.String()+"/verify", input, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListProposals lists the facts of the caller's company that wait for review.
func (c *Client) ListProposals(ctx context.Context, input domain.ListProposalsInput) ([]domain.Fact, error) {
	q := url.Values{}
	if input.Limit > 0 {
		q.Set("limit", strconv.Itoa(input.Limit))
	}
	if input.Offset > 0 {
		q.Set("offset", strconv.Itoa(input.Offset))
	}
	var resp struct {
		Facts []domain.Fact `json:"facts"`
	}
	if err := c.doJSON(ctx, http.MethodGet, withCompany("/api/v1/proposals", input.Context, q), nil, &input.Context, &resp); err != nil {
		return nil, err
	}
	return resp.Facts, nil
}

// ApproveFact publishes a fact that waits for review.
func (c *Client) ApproveFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	return c.reviewFact(ctx, caller, id, "/approve")
}

// RejectFact archives a fact that waits for review.
func (c *Client) RejectFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	return c.reviewFact(ctx, caller, id, "/reject")
}

func (c *Client) reviewFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID, action string) (*domain.Fact, error) {
	var out domain.Fact
	path := withCompany("/api/v1/proposals/"+id.String()+action, caller, nil)
	if err := c.doJSON(ctx, http.MethodPost, path, nil, &caller, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// CreateKey creates a named API key and returns it with its secret.
func (c *Client) CreateKey(ctx context.Context, input domain.CreateKeyInput) (*domain.CreatedKey, error) {
	var out domain.CreatedKey
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/keys", input, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListKeys lists every named API key, revoked ones included.
func (c *Client) ListKeys(ctx context.Context) ([]domain.APIKey, error) {
	var resp struct {
		Keys []domain.APIKey `json:"keys"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/v1/keys", nil, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Keys, nil
}

// RevokeKey revokes a named API key.
func (c *Client) RevokeKey(ctx context.Context, name string) (*domain.APIKey, error) {
	name, err := domain.ParseKeyName(name)
	if err != nil {
		return nil, err
	}
	var out domain.APIKey
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/keys/"+name+"/revoke", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// companyPath builds /api/v1/companies/{company}<suffix>, rejecting a blank
// company slug as ErrInvalidInput so Client matches Service instead of sending
// /api/v1/companies//... (which ServeMux turns into a 404).
func companyPath(companySlug, suffix string) (string, error) {
	slug := strings.TrimSpace(companySlug)
	if slug == "" {
		return "", fmt.Errorf("company slug is required: %w", domain.ErrInvalidInput)
	}
	return "/api/v1/companies/" + url.PathEscape(slug) + suffix, nil
}

// factPath is the URL of one fact (plus suffix), naming the caller's company
// in the query so the server can confine the lookup to it.
func factPath(caller domain.CallerContext, id uuid.UUID, suffix string) string {
	return withCompany("/api/v1/facts/"+id.String()+suffix, caller, nil)
}

// withCompany adds a query of q and the caller's company, if any, to path.
func withCompany(path string, caller domain.CallerContext, q url.Values) string {
	if q == nil {
		q = url.Values{}
	}
	if company := strings.TrimSpace(caller.CompanySlug); company != "" {
		q.Set("company", company)
	}
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	return path
}

// doJSON sends a request and decodes the JSON response into out. caller, when
// set, goes in X-Punk-* headers; requests whose JSON body already carries the
// caller context pass nil, since the server prefers the body's fields anyway
// and headers cannot carry every value the body can.
func (c *Client) doJSON(ctx context.Context, method, path string, body any, caller *domain.CallerContext, out any) error {
	var bodyReader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if caller != nil {
		SetContextHeaders(req.Header, *caller)
	}
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}

	if resp.StatusCode >= 400 {
		var errResp struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(raw, &errResp)
		msg := errResp.Error
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
		}
		return statusError(resp.StatusCode, msg)
	}

	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}

// statusError is the error for a failed response, matching the domain error that caused it.
func statusError(status int, msg string) error {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return fmt.Errorf("%w: %s", domain.ErrInvalidInput, msg)
	case http.StatusUnauthorized:
		return fmt.Errorf("%w: %s", domain.ErrUnauthorized, msg)
	case http.StatusForbidden:
		return fmt.Errorf("%w: %s", domain.ErrForbidden, msg)
	case http.StatusNotFound:
		return fmt.Errorf("%w: %s", domain.ErrNotFound, msg)
	case http.StatusConflict:
		return fmt.Errorf("%w: %s", domain.ErrConflict, msg)
	default:
		return fmt.Errorf("punkd HTTP %d: %s", status, msg)
	}
}
