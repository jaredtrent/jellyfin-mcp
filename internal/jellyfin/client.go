package jellyfin

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type JellyfinClient struct {
	baseURL    string
	apiKey     string
	httpClient *http.Client

	// configuredUser is JELLYFIN_USER_ID as given: a user ID or a username.
	configuredUser string

	mu       sync.Mutex
	userID   string // resolved user ID; empty until the first successful resolution
	userName string // resolved display name for userID when available

	versionMu      sync.Mutex
	version        ServerVersion
	versionFetched time.Time // zero until the version has been read once
}

func (c *JellyfinClient) BaseURL() string { return c.baseURL }

// IsCallerToken reports whether token matches the API key or access token configured on c.
func (c *JellyfinClient) IsCallerToken(token string) bool {
	return token != "" && c.apiKey != "" && subtle.ConstantTimeCompare([]byte(token), []byte(c.apiKey)) == 1
}

// NewJellyfinClient creates a client from environment variables.
// Exits if JELLYFIN_API_KEY is not set.
func NewJellyfinClient() *JellyfinClient {
	baseURL := os.Getenv("JELLYFIN_URL")
	if baseURL == "" {
		baseURL = "https://jellyfin_host:8920"
	}
	apiKey := os.Getenv("JELLYFIN_API_KEY")
	if apiKey == "" {
		log.Fatalf("JELLYFIN_API_KEY environment variable must be set")
	}
	return &JellyfinClient{
		baseURL:        baseURL,
		apiKey:         apiKey,
		httpClient:     &http.Client{Timeout: 30 * time.Second},
		configuredUser: strings.TrimSpace(os.Getenv("JELLYFIN_USER_ID")),
	}
}

// authorizationHeader is the value of the Authorization header that carries
// the API key. Jellyfin 12 honors only this header and the ApiKey query
// parameter unless the administrator re-enables legacy authorization, and
// every supported version parses it. For an API key the server fills in the
// client, device, and version fields itself, so the header sends only the
// token. The server URL-decodes each value, so the token is URL-encoded.
func (c *JellyfinClient) authorizationHeader() string {
	return `MediaBrowser Token="` + url.QueryEscape(c.apiKey) + `"`
}

// send is the single request path for every verb: it builds the URL,
// authenticates, and turns a non-2xx status into an error. The response body
// is returned for the caller to decode.
func (c *JellyfinClient) send(ctx context.Context, method, endpoint string, params url.Values, body io.Reader, size int64, contentType string) ([]byte, error) {
	u, err := url.JoinPath(c.baseURL, endpoint)
	if err != nil {
		return nil, fmt.Errorf("building URL: %w", err)
	}
	if len(params) > 0 {
		u += "?" + params.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	if body != nil {
		req.ContentLength = size
	}
	req.Header.Set("Authorization", c.authorizationHeader())
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}

	httpClient := c.httpClient
	if endpoint == "/Backup/Create" && httpClient != nil && httpClient.Timeout > 0 && httpClient.Timeout < 15*time.Minute {
		copied := *httpClient
		copied.Timeout = 15 * time.Minute
		httpClient = &copied
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, noResponseError{err}
	}
	defer func() { _ = resp.Body.Close() }()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, MaxResponseBodyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("reading response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &APIError{StatusCode: resp.StatusCode, Body: Truncate(string(respBody), ErrorBodyMaxLen)}
	}

	if int64(len(respBody)) > MaxResponseBodyBytes {
		return nil, fmt.Errorf("response body exceeds %d MiB limit (%d bytes)", MaxResponseBodyBytes/BytesPerMiB, MaxResponseBodyBytes)
	}

	return respBody, nil
}

// APIError is a response with a status outside 2xx, from Jellyfin or from a
// proxy in front of it.
type APIError struct {
	StatusCode int
	Body       string
}

func (e *APIError) Error() string {
	if e.StatusCode == http.StatusUnauthorized {
		return fmt.Sprintf("API error 401 (Jellyfin rejected the API key; check JELLYFIN_API_KEY): %s", e.Body)
	}
	if e.StatusCode == http.StatusForbidden {
		return fmt.Sprintf("API error 403 (forbidden; this action requires an administrator API key or elevated account permissions): %s", e.Body)
	}
	return fmt.Sprintf("API error %d: %s", e.StatusCode, e.Body)
}

// noResponseError is a request that got no response, such as one that could
// not connect or that ran past the client's timeout.
type noResponseError struct{ err error }

func (e noResponseError) Error() string { return "connection error: " + e.err.Error() }
func (e noResponseError) Unwrap() error { return e.err }

// OutcomeUnknown reports whether err leaves it unknown whether Jellyfin
// carried out the request. That is the case when no response arrived, and
// when a gateway answered in Jellyfin's place with 502 Bad Gateway or 504
// Gateway Timeout: Jellyfin may have applied the request, or may still apply
// it, because its handlers keep running after the client goes away. Any other
// status comes after the request has finished, so what the server shows
// afterward is its result.
func OutcomeUnknown(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusBadGateway || apiErr.StatusCode == http.StatusGatewayTimeout
	}
	return errors.As(err, new(noResponseError))
}

// APIStatusOf extracts an HTTP status code from err when err wraps *APIError
// or carries a formatted "API error NNN" / " NNN:" status marker, returning 0
// when err is nil or carries no HTTP status code.
func APIStatusOf(err error) int {
	if err == nil {
		return 0
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode
	}
	msg := err.Error()
	if idx := strings.Index(msg, "API error "); idx >= 0 && len(msg) >= idx+13 {
		if code, convErr := strconv.Atoi(msg[idx+10 : idx+13]); convErr == nil && code >= 100 && code <= 599 {
			return code
		}
	}
	switch {
	case strings.Contains(msg, " 400:"):
		return http.StatusBadRequest
	case strings.Contains(msg, " 401:"):
		return http.StatusUnauthorized
	case strings.Contains(msg, " 403:"):
		return http.StatusForbidden
	case strings.Contains(msg, " 404:"):
		return http.StatusNotFound
	default:
		return 0
	}
}

// HasHTTPStatus reports whether err represents an HTTP response whose status
// code matches any of codes.
func HasHTTPStatus(err error, codes ...int) bool {
	status := APIStatusOf(err)
	return status != 0 && slices.Contains(codes, status)
}

// IsServerOrTransportError reports whether err is a transport/connection failure
// (no HTTP response received) or an HTTP 5xx server error.
func IsServerOrTransportError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode >= http.StatusInternalServerError
	}
	var netErr net.Error
	return errors.As(err, new(noResponseError)) || errors.As(err, &netErr)
}

// DoRequest sends a request whose body, when present, is encoded as JSON.
func (c *JellyfinClient) DoRequest(ctx context.Context, method, endpoint string, params url.Values, body any) ([]byte, error) {
	if body == nil {
		return c.send(ctx, method, endpoint, params, nil, 0, "")
	}
	b, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("marshaling request body: %w", err)
	}
	return c.send(ctx, method, endpoint, params, bytes.NewReader(b), int64(len(b)), "application/json")
}

func (c *JellyfinClient) Get(ctx context.Context, endpoint string, params url.Values, dest any) error {
	body, err := c.DoRequest(ctx, "GET", endpoint, params, nil)
	if err != nil {
		return err
	}
	if dest != nil && len(body) > 0 {
		if err := json.Unmarshal(body, dest); err != nil {
			return err
		}
		trimToLimit(params, dest)
	}
	return nil
}

// trimToLimit cuts a list result's Items to the Limit the request asked for,
// so that a server that ignores Limit, or one that answers in Jellyfin's
// place, cannot make a tool result many times larger than requested.
func trimToLimit(params url.Values, dest any) {
	limit, err := strconv.Atoi(params.Get("Limit"))
	if err != nil || limit <= 0 {
		return
	}
	m, ok := dest.(*map[string]any)
	if !ok || m == nil {
		return
	}
	if items, ok := (*m)["Items"].([]any); ok && len(items) > limit {
		(*m)["Items"] = items[:limit]
	}
}

func (c *JellyfinClient) GetRaw(ctx context.Context, endpoint string, params url.Values) (string, error) {
	body, err := c.DoRequest(ctx, "GET", endpoint, params, nil)
	if err != nil {
		return "", err
	}
	return string(body), nil
}

func (c *JellyfinClient) Post(ctx context.Context, endpoint string, params url.Values, reqBody any, dest any) error {
	body, err := c.DoRequest(ctx, "POST", endpoint, params, reqBody)
	if err != nil {
		return err
	}
	if dest != nil && len(body) > 0 {
		return json.Unmarshal(body, dest)
	}
	return nil
}

func (c *JellyfinClient) PostNoContent(ctx context.Context, endpoint string, params url.Values, reqBody any) error {
	_, err := c.DoRequest(ctx, "POST", endpoint, params, reqBody)
	return err
}

// PostRaw performs a POST request whose body is streamed from body as-is,
// with size as its Content-Length and the given content type, for endpoints
// that do not take JSON and for bodies too large to build in memory.
func (c *JellyfinClient) PostRaw(ctx context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string) error {
	_, err := c.send(ctx, http.MethodPost, endpoint, params, body, size, contentType)
	return err
}

// PostRawJSON performs a streamed POST request and JSON-decodes any non-empty
// 2xx response body into dest (used by endpoints such as POST /Audio/{id}/Lyrics).
func (c *JellyfinClient) PostRawJSON(ctx context.Context, endpoint string, params url.Values, body io.Reader, size int64, contentType string, dest any) error {
	respBody, err := c.send(ctx, http.MethodPost, endpoint, params, body, size, contentType)
	if err != nil {
		return err
	}
	if dest != nil && len(respBody) > 0 {
		return json.Unmarshal(respBody, dest)
	}
	return nil
}

func (c *JellyfinClient) Del(ctx context.Context, endpoint string, params url.Values) error {
	_, err := c.DoRequest(ctx, "DELETE", endpoint, params, nil)
	return err
}

// FetchAllPages pages through a Jellyfin list endpoint and collects every
// item up to maxItems. It is FetchAllPagesUntil without a stop condition.
func FetchAllPages(ctx context.Context, client Client, endpoint string, params url.Values, maxItems int) ([]any, int, error) {
	return FetchAllPagesUntil(ctx, client, endpoint, params, maxItems, nil)
}

// FetchAllPagesUntil pages through a Jellyfin list endpoint (setting Limit and
// StartIndex on non-nil params) up to maxItems, defaulting to DefaultMaxItems.
// When stop returns true for an item, that item and later pages are omitted.
// It returns the collected items and the server's unfiltered TotalRecordCount.
func FetchAllPagesUntil(ctx context.Context, client Client, endpoint string, params url.Values, maxItems int, stop func(item map[string]any) bool) ([]any, int, error) {
	if maxItems <= 0 {
		maxItems = DefaultMaxItems
	}
	var allItems []any
	startIndex := 0
	totalRecords := 0
	for {
		fetchSize := DefaultPageSize
		if remaining := maxItems - len(allItems); remaining < fetchSize {
			fetchSize = remaining
		}
		params.Set("Limit", fmt.Sprintf("%d", fetchSize))
		params.Set("StartIndex", fmt.Sprintf("%d", startIndex))

		var result map[string]any
		if err := client.Get(ctx, endpoint, params, &result); err != nil {
			return nil, 0, err
		}
		rawItems := ToSlice(result["Items"])
		totalRecords = GetInt(result, "TotalRecordCount")
		if len(rawItems) == 0 {
			break
		}
		keep, stopped := len(rawItems), false
		if stop != nil {
			for i, raw := range rawItems {
				if stop(ToMap(raw)) {
					keep, stopped = i, true
					break
				}
			}
		}
		allItems = append(allItems, rawItems[:keep]...)
		startIndex += len(rawItems)
		if stopped || startIndex >= totalRecords || len(allItems) >= maxItems {
			break
		}
	}
	if len(allItems) > maxItems {
		allItems = allItems[:maxItems]
	}
	return allItems, totalRecords, nil
}

// EachPage pages through every item of a Jellyfin list endpoint and passes
// each page to fn with its 1-based page number, keeping no items itself, so a
// report over a whole library holds only what fn keeps. It sets Limit and
// StartIndex in params, which must be non-nil, and returns the server's
// TotalRecordCount. An error on any page ends the walk and is returned.
func EachPage(ctx context.Context, client Client, endpoint string, params url.Values, fn func(page int, items []map[string]any)) (int, error) {
	startIndex, total := 0, 0
	for page := 1; ; page++ {
		params.Set("Limit", fmt.Sprintf("%d", DefaultPageSize))
		params.Set("StartIndex", fmt.Sprintf("%d", startIndex))
		var result map[string]any
		if err := client.Get(ctx, endpoint, params, &result); err != nil {
			return 0, err
		}
		raw := ToSlice(result["Items"])
		total = GetInt(result, "TotalRecordCount")
		if len(raw) == 0 {
			return total, nil
		}
		items := make([]map[string]any, 0, len(raw))
		for _, r := range raw {
			if m := ToMap(r); m != nil {
				items = append(items, m)
			}
		}
		fn(page, items)
		startIndex += len(raw)
		if startIndex >= total {
			return total, nil
		}
	}
}

// GetUserID resolves and caches the user ID for user-scoped requests. It uses
// JELLYFIN_USER_ID (by ID or username) when set, /Users/Me for user tokens, or
// the first administrator (falling back to the first user) for API keys.
func (c *JellyfinClient) GetUserID(ctx context.Context) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.userID != "" {
		return c.userID, nil
	}

	id, name, err := c.resolveUserID(ctx)
	if err != nil {
		return "", err
	}
	c.userID = id
	c.userName = name
	return id, nil
}

// CachedUserName returns the display name recorded when GetUserID resolved the
// active account, or "" if no display name has been cached yet.
func (c *JellyfinClient) CachedUserName() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.userName
}

// CallerDisplayName returns the client's cached display name when one has been
// resolved, or "" when no display name is known (unlike CallerUserName, it does
// not fall back to a raw user ID).
func CallerDisplayName(client Client) string {
	if client == nil {
		return ""
	}
	return strings.TrimSpace(client.CachedUserName())
}

// CallerUserName returns the client's cached display name when available, or
// fallbackID otherwise, without making any network requests.
func CallerUserName(client Client, fallbackID string) string {
	if name := CallerDisplayName(client); name != "" {
		return name
	}
	return fallbackID
}

func (c *JellyfinClient) resolveUserID(ctx context.Context) (string, string, error) {
	if c.configuredUser == "" {
		// /Users/Me fails for API keys, which have no user; that is expected.
		var me map[string]any
		if err := c.Get(ctx, "/Users/Me", nil, &me); err == nil {
			if id := GetString(me, "Id"); id != "" {
				name := GetString(me, "Name")
				log.Printf("acting as the token's user %q (%s)", name, id)
				return id, name, nil
			}
		}
	}

	var users []map[string]any
	if err := c.Get(ctx, "/Users", nil, &users); err != nil {
		return "", "", fmt.Errorf("fetching users: %w", err)
	}

	if c.configuredUser != "" {
		return matchConfiguredUser(users, c.configuredUser)
	}

	var first map[string]any
	for _, u := range users {
		if GetString(u, "Id") == "" {
			continue
		}
		if first == nil {
			first = u
		}
		if GetBool(ToMap(u["Policy"]), "IsAdministrator") {
			name := GetString(u, "Name")
			log.Printf("acting as administrator %q (%s); set JELLYFIN_USER_ID to choose another user", name, GetString(u, "Id"))
			return GetString(u, "Id"), name, nil
		}
	}
	if first == nil {
		return "", "", fmt.Errorf("no users found on the Jellyfin server")
	}
	name := GetString(first, "Name")
	log.Printf("WARNING: no administrator found; acting as %q (%s). Set JELLYFIN_USER_ID to choose a user.", name, GetString(first, "Id"))
	return GetString(first, "Id"), name, nil
}

// matchConfiguredUser finds the user named by JELLYFIN_USER_ID. An ID match
// takes precedence over a name match. Jellyfin writes IDs as 32 hex digits
// without dashes, so both sides are compared in that form.
func matchConfiguredUser(users []map[string]any, configured string) (string, string, error) {
	wantID := NormalizeID(configured)
	for _, u := range users {
		if id := GetString(u, "Id"); id != "" && NormalizeID(id) == wantID {
			return id, GetString(u, "Name"), nil
		}
	}
	for _, u := range users {
		if id := GetString(u, "Id"); id != "" && strings.EqualFold(GetString(u, "Name"), configured) {
			log.Printf("JELLYFIN_USER_ID %q resolved to user ID %s", configured, id)
			return id, GetString(u, "Name"), nil
		}
	}
	return "", "", fmt.Errorf("JELLYFIN_USER_ID %q does not match any user ID or username on the Jellyfin server", configured)
}
