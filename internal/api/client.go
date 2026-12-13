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

func (c *Client) UpsertCompany(ctx context.Context, slug, name string) (*domain.Company, error) {
	var out domain.Company
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/companies", slugNameReq{Slug: slug, Name: name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpsertUnit(ctx context.Context, companySlug, slug, name string) (*domain.Unit, error) {
	var out domain.Unit
	path := fmt.Sprintf("/api/v1/companies/%s/units", url.PathEscape(companySlug))
	if err := c.doJSON(ctx, http.MethodPost, path, slugNameReq{Slug: slug, Name: name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpsertTeam(ctx context.Context, companySlug, unitSlug, slug, name string) (*domain.Team, error) {
	var out domain.Team
	path := fmt.Sprintf("/api/v1/companies/%s/teams", url.PathEscape(companySlug))
	if err := c.doJSON(ctx, http.MethodPost, path, slugNameReq{Slug: slug, Name: name, UnitSlug: unitSlug}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) UpsertFunction(ctx context.Context, companySlug, slug, name string) (*domain.Function, error) {
	var out domain.Function
	path := fmt.Sprintf("/api/v1/companies/%s/functions", url.PathEscape(companySlug))
	if err := c.doJSON(ctx, http.MethodPost, path, slugNameReq{Slug: slug, Name: name}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) GetOrgHierarchy(ctx context.Context, companySlug string) (*domain.OrgHierarchy, error) {
	var out domain.OrgHierarchy
	path := fmt.Sprintf("/api/v1/companies/%s/org", url.PathEscape(companySlug))
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) StoreFact(ctx context.Context, input domain.StoreFactInput) (*domain.StoreFactResult, error) {
	var out domain.StoreFactResult
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/facts", input, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) SearchFacts(ctx context.Context, input domain.SearchFactsInput) ([]domain.ScoredFact, error) {
	var resp struct {
		Results []domain.ScoredFact `json:"results"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/v1/facts/search", input, &resp); err != nil {
		return nil, err
	}
	return resp.Results, nil
}

func (c *Client) ListFacts(ctx context.Context, input domain.ListFactsInput) ([]domain.Fact, error) {
	q := callerQuery(input.Context)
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
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Facts, nil
}

// GetFact fetches a fact on the caller's path by UUID.
func (c *Client) GetFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) (*domain.Fact, error) {
	var out domain.Fact
	path := factPath(caller, id, "")
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ArchiveFact archives a fact on the caller's path by UUID.
func (c *Client) ArchiveFact(ctx context.Context, caller domain.CallerContext, id uuid.UUID) error {
	return c.doJSON(ctx, http.MethodPost, factPath(caller, id, "/archive"), nil, nil)
}

// factPath is the URL of one fact (plus suffix), naming the caller's org
// context in the query so the server can confine the lookup to its path.
func factPath(caller domain.CallerContext, id uuid.UUID, suffix string) string {
	path := "/api/v1/facts/" + id.String() + suffix
	if q := callerQuery(caller).Encode(); q != "" {
		path += "?" + q
	}
	return path
}

// callerQuery encodes the org slugs of caller as query parameters, the form
// the server's queryCaller reads.
func callerQuery(caller domain.CallerContext) url.Values {
	q := url.Values{}
	for key, v := range map[string]string{
		"company":  caller.CompanySlug,
		"team":     caller.TeamSlug,
		"unit":     caller.UnitSlug,
		"function": caller.FunctionSlug,
	} {
		if v = strings.TrimSpace(v); v != "" {
			q.Set(key, v)
		}
	}
	return q
}

func (c *Client) doJSON(ctx context.Context, method, path string, body any, out any) error {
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
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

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
		switch resp.StatusCode {
		case http.StatusBadRequest:
			return fmt.Errorf("%w: %s", domain.ErrInvalidInput, msg)
		case http.StatusUnauthorized:
			return fmt.Errorf("%w: %s", domain.ErrUnauthorized, msg)
		case http.StatusNotFound:
			return fmt.Errorf("%w: %s", domain.ErrNotFound, msg)
		case http.StatusConflict:
			return fmt.Errorf("%w: %s", domain.ErrConflict, msg)
		default:
			return fmt.Errorf("punkd HTTP %d: %s", resp.StatusCode, msg)
		}
	}

	if out != nil && len(raw) > 0 {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("decode response: %w", err)
		}
	}
	return nil
}
