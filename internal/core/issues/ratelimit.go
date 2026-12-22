package issues

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
)

// RateLimit is how much of one of a service's request allowances is used.
type RateLimit struct {
	Name        string
	Used, Limit int
	Reset       time.Time // zero when the service does not say
}

// RateLimits asks the service of src what is left of its allowances.
func RateLimits(ctx context.Context, src SourceConfig, creds Credentials, opts ClientOptions) ([]RateLimit, error) {
	c, err := NewClient(src, creds, opts)
	if err != nil {
		return nil, err
	}
	switch c := c.(type) {
	case *GitHubClient:
		return c.rateLimits(ctx)
	case *GitLabClient:
		return c.rateLimits(ctx)
	}
	return nil, errors.New("这个平台不提供接口用量")
}

// Asking GitHub for it does not count against the allowance.
func (g *GitHubClient) rateLimits(ctx context.Context) ([]RateLimit, error) {
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	type bucket struct {
		Limit, Used int
		Reset       int64
	}
	var out struct {
		Resources struct {
			Core, Search, GraphQL *bucket
		}
	}
	if _, err := doJSON(ctx, g.hc, ProviderGitHub, http.MethodGet, g.apiBase()+"/rate_limit", hdrs, nil, &out); err != nil {
		var ae *APIError
		if errors.As(err, &ae) && ae.StatusCode == http.StatusNotFound {
			return nil, errors.New("这个服务没有限制接口用量")
		}
		return nil, err
	}
	var list []RateLimit
	for _, b := range []struct {
		name string
		*bucket
	}{{"REST", out.Resources.Core}, {"Search", out.Resources.Search}, {"GraphQL", out.Resources.GraphQL}} {
		if b.bucket != nil && b.Limit > 0 {
			list = append(list, RateLimit{Name: b.name, Used: b.Used, Limit: b.Limit, Reset: time.Unix(b.Reset, 0)})
		}
	}
	return list, nil
}

// GitLab says it only in the headers of an answer.
func (g *GitLabClient) rateLimits(ctx context.Context) ([]RateLimit, error) {
	hdrs, err := g.headers(ctx)
	if err != nil {
		return nil, err
	}
	h, err := doJSON(ctx, g.hc, ProviderGitLab, http.MethodGet, g.apiBase()+"/user", hdrs, nil, nil)
	if err != nil {
		return nil, err
	}
	limit, err := strconv.Atoi(h.Get("RateLimit-Limit"))
	if err != nil || limit <= 0 {
		return nil, errors.New("这个服务没有返回接口用量")
	}
	r := RateLimit{Name: "REST", Limit: limit}
	if left, err := strconv.Atoi(h.Get("RateLimit-Remaining")); err == nil {
		r.Used = max(0, limit-left)
	}
	if at, err := strconv.ParseInt(h.Get("RateLimit-Reset"), 10, 64); err == nil && at > 0 {
		r.Reset = time.Unix(at, 0)
	}
	return []RateLimit{r}, nil
}
