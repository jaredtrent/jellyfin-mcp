package tools_test

import (
	"context"
	"crypto/subtle"
	"io"
	"net/url"
	"os"
	"strings"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// compile-time interface satisfaction check
var _ jf.Client = (*mockClient)(nil)

// mockClient implements jf.Client with configurable function fields.
type mockClient struct {
	getFunc            func(ctx context.Context, endpoint string, params url.Values, dest any) error
	getRawFunc         func(ctx context.Context, endpoint string, params url.Values) (string, error)
	postFunc           func(ctx context.Context, endpoint string, params url.Values, reqBody any, dest any) error
	postNoContentFunc  func(ctx context.Context, endpoint string, params url.Values, reqBody any) error
	postRawFunc        func(ctx context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string) error
	postRawJSONFunc    func(ctx context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string, dest any) error
	delFunc            func(ctx context.Context, endpoint string, params url.Values) error
	doRequestFunc      func(ctx context.Context, method, endpoint string, params url.Values, body any) ([]byte, error)
	getUserIDFunc      func(ctx context.Context) (string, error)
	cachedUserNameVal  string
	isCallerTokenFunc  func(token string) bool
	serverVersion      string // defaults to 12.1.0
	disableDestructive bool   // the test server runs with --disable-destructive
	baseURLVal         string
}

func (m *mockClient) Get(ctx context.Context, endpoint string, params url.Values, dest any) error {
	if m.getFunc != nil {
		return m.getFunc(ctx, endpoint, params, dest)
	}
	return nil
}

func (m *mockClient) GetRaw(ctx context.Context, endpoint string, params url.Values) (string, error) {
	if m.getRawFunc != nil {
		return m.getRawFunc(ctx, endpoint, params)
	}
	return "", nil
}

func (m *mockClient) Post(ctx context.Context, endpoint string, params url.Values, reqBody any, dest any) error {
	if m.postFunc != nil {
		return m.postFunc(ctx, endpoint, params, reqBody, dest)
	}
	if m.postNoContentFunc != nil {
		return m.postNoContentFunc(ctx, endpoint, params, reqBody)
	}
	return nil
}

func (m *mockClient) PostNoContent(ctx context.Context, endpoint string, params url.Values, reqBody any) error {
	if m.postNoContentFunc != nil {
		return m.postNoContentFunc(ctx, endpoint, params, reqBody)
	}
	return nil
}

func (m *mockClient) PostRaw(ctx context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string) error {
	if m.postRawFunc != nil {
		return m.postRawFunc(ctx, endpoint, params, body, size, contentType)
	}
	return nil
}

func (m *mockClient) PostRawJSON(ctx context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string, dest any) error {
	if m.postRawJSONFunc != nil {
		return m.postRawJSONFunc(ctx, endpoint, params, body, size, contentType, dest)
	}
	if m.postRawFunc != nil {
		return m.postRawFunc(ctx, endpoint, params, body, size, contentType)
	}
	return nil
}

func (m *mockClient) Del(ctx context.Context, endpoint string, params url.Values) error {
	if m.delFunc != nil {
		return m.delFunc(ctx, endpoint, params)
	}
	return nil
}

func (m *mockClient) DoRequest(ctx context.Context, method, endpoint string, params url.Values, body any) ([]byte, error) {
	if m.doRequestFunc != nil {
		return m.doRequestFunc(ctx, method, endpoint, params, body)
	}
	return nil, nil
}

func (m *mockClient) GetUserID(ctx context.Context) (string, error) {
	if m.getUserIDFunc != nil {
		return m.getUserIDFunc(ctx)
	}
	return "test-user-id", nil
}

func (m *mockClient) CachedUserName() string {
	return m.cachedUserNameVal
}

func (m *mockClient) IsCallerToken(token string) bool {
	if m.isCallerTokenFunc != nil {
		return m.isCallerTokenFunc(token)
	}
	regKey := strings.TrimSpace(os.Getenv("JELLYFIN_API_KEY"))
	return token != "" && regKey != "" && subtle.ConstantTimeCompare([]byte(token), []byte(regKey)) == 1
}

func (m *mockClient) ServerVersion(context.Context) (jf.ServerVersion, error) {
	if m.serverVersion != "" {
		return jf.ParseServerVersion(m.serverVersion)
	}
	return jf.ServerVersion{Major: 12, Minor: 1}, nil
}

func (m *mockClient) BaseURL() string {
	if m.baseURLVal != "" {
		return m.baseURLVal
	}
	return "http://localhost:8096"
}

// jsonInto marshals data to JSON then unmarshals into dest.
// Used to simulate API responses in the mock client.
func jsonInto(data any, dest any) error {
	return jf.JSONInto(data, dest)
}
