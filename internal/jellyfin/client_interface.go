package jellyfin

import (
	"context"
	"io"
	"net/url"
)

// Client is the HTTP client interface for talking to a Jellyfin server.
type Client interface {
	Get(ctx context.Context, endpoint string, params url.Values, dest any) error
	GetRaw(ctx context.Context, endpoint string, params url.Values) (string, error)
	Post(ctx context.Context, endpoint string, params url.Values, reqBody any, dest any) error
	PostNoContent(ctx context.Context, endpoint string, params url.Values, reqBody any) error
	PostRaw(ctx context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string) error
	PostRawJSON(ctx context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string, dest any) error
	Del(ctx context.Context, endpoint string, params url.Values) error
	DoRequest(ctx context.Context, method, endpoint string, params url.Values, body any) ([]byte, error)
	GetUserID(ctx context.Context) (string, error)
	CachedUserName() string
	IsCallerToken(token string) bool
	ServerVersion(ctx context.Context) (ServerVersion, error)
	BaseURL() string
}

var _ Client = (*JellyfinClient)(nil)
