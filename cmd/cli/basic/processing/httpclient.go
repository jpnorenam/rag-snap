package processing

import (
	"context"
	"net/http"
)

// httpClientKey is the context key carrying an injected HTTP client.
type httpClientKey struct{}

// WithHTTPClient returns ctx carrying client, which the source fetchers (URL
// crawl, GitHub and Gitea listing and downloads) use instead of their default
// client. The daemon uses it to apply an egress guard to fetches triggered by
// remote principals.
func WithHTTPClient(ctx context.Context, client *http.Client) context.Context {
	return context.WithValue(ctx, httpClientKey{}, client)
}

// HTTPClient returns the client injected into ctx with WithHTTPClient, or
// fallback when there is none.
func HTTPClient(ctx context.Context, fallback *http.Client) *http.Client {
	if c, ok := ctx.Value(httpClientKey{}).(*http.Client); ok && c != nil {
		return c
	}
	return fallback
}
