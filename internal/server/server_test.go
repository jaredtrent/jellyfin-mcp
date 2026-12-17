package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// fakeClient implements the jf.Client methods these tests exercise; calling
// any other method panics through the nil embedded interface.
type fakeClient struct {
	jf.Client
	get func(endpoint string, params url.Values, dest any) error
}

func (f fakeClient) Get(_ context.Context, endpoint string, params url.Values, dest any) error {
	if f.get == nil {
		return errors.New("unexpected endpoint " + endpoint)
	}
	return f.get(endpoint, params, dest)
}

func (f fakeClient) GetUserID(context.Context) (string, error) { return "user-1", nil }

func (f fakeClient) CachedUserName() string { return "" }

func (f fakeClient) IsCallerToken(string) bool { return false }

func (f fakeClient) PostRawJSON(context.Context, string, url.Values, io.Reader, int64, string, any) error {
	return errors.New("unexpected PostRawJSON")
}

func (f fakeClient) ServerVersion(context.Context) (jf.ServerVersion, error) {
	return jf.ServerVersion{Major: 10, Minor: 11}, nil
}

func (f fakeClient) BaseURL() string { return "http://jellyfin.example.com:8096" }

// TestMain runs the package's tests in UTC+9, a fixed zone away from UTC, so
// tests that go through the server's own clock see which zone it states
// whatever machine runs them. The zone is set before any server starts:
// changing time.Local while a server goroutine reads the clock is a data race.
func TestMain(m *testing.M) {
	time.Local = time.FixedZone("UTC+9", 9*60*60)
	os.Exit(m.Run())
}

func TestCompletionValuesAreNeverNull(t *testing.T) {
	failing := fakeClient{get: func(string, url.Values, any) error { return errors.New("unreachable") }}
	handler := completionHandler(failing, nil)

	tests := []struct {
		name   string
		params *mcp.CompleteParams
	}{
		{name: "no reference", params: &mcp.CompleteParams{Argument: mcp.CompleteParamsArgument{Name: "x"}}},
		{name: "library lookup fails", params: &mcp.CompleteParams{
			Ref:      &mcp.CompleteReference{Type: "ref/resource", URI: "jellyfin://libraries/{libraryId}/latest"},
			Argument: mcp.CompleteParamsArgument{Name: "libraryId"},
		}},
		{name: "unknown prompt", params: &mcp.CompleteParams{
			Ref:      &mcp.CompleteReference{Type: "ref/prompt", Name: "no-such-prompt"},
			Argument: mcp.CompleteParamsArgument{Name: "x"},
		}},
		{name: "no candidate matches", params: &mcp.CompleteParams{
			Ref:      &mcp.CompleteReference{Type: "ref/prompt", Name: "movie-night"},
			Argument: mcp.CompleteParamsArgument{Name: "genre", Value: "zzz"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := handler(context.Background(), &mcp.CompleteRequest{Params: tt.params})
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(res)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(b), `"values":[]`) {
				t.Errorf("result %s, want an empty values array", b)
			}
		})
	}
}

// The item and user resource lookups match names on the server and return
// IDs, so the typed text must not be applied to the IDs as a prefix.
func TestCompletionNameLookupsReturnIDs(t *testing.T) {
	client := fakeClient{get: func(endpoint string, params url.Values, dest any) error {
		switch endpoint {
		case "/Users":
			return jsonInto([]map[string]any{
				{"Id": "u-harper", "Name": "Harper"},
				{"Id": "u-mika", "Name": "Mika"},
			}, dest)
		case "/Items":
			if params.Get("searchTerm") != "neon" {
				t.Errorf("searchTerm = %q, want neon", params.Get("searchTerm"))
			}
			return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "i-neon-cascade"}}}, dest)
		case "/Library/VirtualFolders":
			return jsonInto([]map[string]any{
				{"ItemId": "lib-1", "Name": "Movies"},
				{"ItemId": "lib-2", "Name": "Shows"},
			}, dest)
		}
		return errors.New("unexpected endpoint " + endpoint)
	}}
	handler := completionHandler(client, nil)

	tests := []struct {
		name   string
		params *mcp.CompleteParams
		want   []string
	}{
		{"user by name", &mcp.CompleteParams{
			Ref:      &mcp.CompleteReference{Type: "ref/resource", URI: "jellyfin://users/{userId}"},
			Argument: mcp.CompleteParamsArgument{Name: "userId", Value: "har"},
		}, []string{"u-harper"}},
		{"item by name", &mcp.CompleteParams{
			Ref:      &mcp.CompleteReference{Type: "ref/resource", URI: "jellyfin://items/{itemId}"},
			Argument: mcp.CompleteParamsArgument{Name: "itemId", Value: "neon"},
		}, []string{"i-neon-cascade"}},
		{"library id by prefix", &mcp.CompleteParams{
			Ref:      &mcp.CompleteReference{Type: "ref/resource", URI: "jellyfin://libraries/{libraryId}/latest"},
			Argument: mcp.CompleteParamsArgument{Name: "libraryId", Value: "lib-2"},
		}, []string{"lib-2"}},
		{"prompt library by name", &mcp.CompleteParams{
			Ref:      &mcp.CompleteReference{Type: "ref/prompt", Name: "codec-optimize"},
			Argument: mcp.CompleteParamsArgument{Name: "library", Value: "sh"},
		}, []string{"Shows"}},
		{"prompt username", &mcp.CompleteParams{
			Ref:      &mcp.CompleteReference{Type: "ref/prompt", Name: "watch-history"},
			Argument: mcp.CompleteParamsArgument{Name: "user", Value: "mi"},
		}, []string{"Mika"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := handler(context.Background(), &mcp.CompleteRequest{Params: tt.params})
			if err != nil {
				t.Fatal(err)
			}
			if got := res.Completion.Values; !slices.Equal(got, tt.want) {
				t.Errorf("completion = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCompletionFiltersByPrefix(t *testing.T) {
	handler := completionHandler(fakeClient{}, nil)
	res, err := handler(context.Background(), &mcp.CompleteRequest{Params: &mcp.CompleteParams{
		Ref:      &mcp.CompleteReference{Type: "ref/prompt", Name: "movie-night"},
		Argument: mcp.CompleteParamsArgument{Name: "mood", Value: "ex"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Completion.Values; len(got) != 1 || got[0] != "exciting" || res.Completion.Total != 1 {
		t.Errorf("completion = %+v, want [exciting]", res.Completion)
	}
}

// initializeOfSize returns an initialize request of exactly size bytes, padded
// through the client name.
func initializeOfSize(id, size int) string {
	prefix := `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"version":"0","name":"`
	suffix := `"}}}`
	return prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
}

// discoverOfSize returns a server/discover request of the stateless protocol
// of exactly size bytes, padded through the client name.
func discoverOfSize(id, size int) string {
	prefix := `{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"server/discover","params":{"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"` + statelessProtocolVersion + `",` +
		`"io.modelcontextprotocol/clientCapabilities":{},"io.modelcontextprotocol/clientInfo":{"version":"0","name":"`
	suffix := `"}}}}`
	return prefix + strings.Repeat("x", size-len(prefix)-len(suffix)) + suffix
}

// postMCP sends body to handler as an MCP POST. When version is set, the
// request carries the headers of that protocol version for method.
func postMCP(handler http.Handler, version, method, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if version != "" {
		req.Header.Set("MCP-Protocol-Version", version)
		req.Header.Set("Mcp-Method", method)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

// The HTTP endpoint reads a request of up to jf.MaxMessageBytes, well past
// the SDK's 4 MiB default, and refuses a larger one with 413, in both
// protocol eras.
func TestHTTPHandlerRequestSizeLimit(t *testing.T) {
	handler := newHTTPHandler(mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil))
	eras := []struct {
		version, method string
		request         func(id, size int) string
	}{
		{"", "initialize", initializeOfSize},
		{statelessProtocolVersion, "server/discover", discoverOfSize},
	}
	for _, era := range eras {
		for _, tt := range []struct {
			size int
			want int
		}{
			{jf.MaxMessageBytes, http.StatusOK},
			{jf.MaxMessageBytes + 1, http.StatusRequestEntityTooLarge},
		} {
			body := era.request(1, tt.size)
			rec := postMCP(handler, era.version, era.method, body)
			if rec.Code != tt.want || (tt.want == http.StatusOK && !strings.Contains(rec.Body.String(), `"result"`)) {
				t.Errorf("%q: %d-byte request: status %d, want %d: %.200s", era.version, len(body), rec.Code, tt.want, rec.Body.String())
			}
		}
	}
}

// newGatedServer serves one tool that performs its work only after the
// confirmation gate lets it through.
func newGatedServer() *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil)
	type input struct {
		Confirm *bool `json:"confirm,omitempty"`
	}
	mcp.AddTool(srv, &mcp.Tool{Name: "gated"}, func(ctx context.Context, req *mcp.CallToolRequest, in input) (*mcp.CallToolResult, any, error) {
		if res := jf.ConfirmationGate(ctx, req, in.Confirm, "This will delete everything."); res != nil {
			return res, nil, nil
		}
		return jf.TextResult("done"), nil, nil
	})
	return srv
}

// Clients of both protocol eras share one endpoint: a current client is
// served without a session, and an older one gets the session it needs to be
// asked for confirmation.
func TestHTTPHandlerServesBothEras(t *testing.T) {
	ts := httptest.NewServer(newHTTPHandler(newGatedServer()))
	t.Cleanup(ts.Close)
	for _, version := range []string{statelessProtocolVersion, "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			var elicited atomic.Int32
			client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1"}, &mcp.ClientOptions{
				ElicitationHandler: func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
					elicited.Add(1)
					return &mcp.ElicitResult{Action: "accept", Content: map[string]any{"confirm": true}}, nil
				},
			})
			cs, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: ts.URL}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })
			if got := cs.InitializeResult().ProtocolVersion; got != version {
				t.Fatalf("negotiated %q, want %q", got, version)
			}
			if stateless := version >= statelessProtocolVersion; (cs.ID() == "") != stateless {
				t.Errorf("session ID %q; want a session only for an older client", cs.ID())
			}
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "gated", Arguments: map[string]any{}})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.Content) != 1 || res.Content[0].(*mcp.TextContent).Text != "done" || elicited.Load() != 1 {
				t.Errorf("result %+v after %d forms, want done after one", res.Content, elicited.Load())
			}
		})
	}
}

// A current client's tool call stops when its HTTP request is abandoned.
func TestHTTPHandlerCancelsAnAbandonedCall(t *testing.T) {
	started, stopped, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil)
	mcp.AddTool(srv, &mcp.Tool{Name: "wait"}, func(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		close(started)
		select {
		case <-ctx.Done():
			close(stopped)
		case <-release:
		}
		return jf.TextResult("finished"), nil, nil
	})
	ts := httptest.NewServer(newHTTPHandler(srv))
	t.Cleanup(ts.Close)
	t.Cleanup(func() { close(release) })

	body := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait","arguments":{},"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"` + statelessProtocolVersion + `","io.modelcontextprotocol/clientCapabilities":{}}}}`
	ctx, cancel := context.WithCancel(t.Context())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ts.URL, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("MCP-Protocol-Version", statelessProtocolVersion)
	req.Header.Set("Mcp-Method", "tools/call")
	req.Header.Set("Mcp-Name", "wait")
	go func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the tool was not called")
	}
	cancel()
	select {
	case <-stopped:
	case <-time.After(10 * time.Second):
		t.Fatal("the tool kept running after its request was abandoned")
	}
}

// A request without the token is refused with the RFC 6750 challenge, which
// names the error only when a bearer token was presented and is wrong.
func TestBearerAuth(t *testing.T) {
	handler := bearerAuth(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}), "secret")
	for _, tt := range []struct {
		header    string
		want      int
		challenge string
	}{
		{"", http.StatusUnauthorized, `Bearer realm="jellyfin-mcp"`},
		{"Basic c2VjcmV0", http.StatusUnauthorized, `Bearer realm="jellyfin-mcp"`},
		{"Bearer wrong", http.StatusUnauthorized, `Bearer realm="jellyfin-mcp", error="invalid_token"`},
		{"Bearer secret", http.StatusOK, ""},
		{"bearer secret", http.StatusOK, ""},
	} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", nil)
		if tt.header != "" {
			req.Header.Set("Authorization", tt.header)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tt.want || rec.Header().Get("WWW-Authenticate") != tt.challenge {
			t.Errorf("Authorization %q: status %d with challenge %q, want %d with %q",
				tt.header, rec.Code, rec.Header().Get("WWW-Authenticate"), tt.want, tt.challenge)
		}
	}
}

// Both protocol eras reach the MCP endpoint only with the token and only from
// the same origin, while the health check needs neither.
func TestHTTPMux(t *testing.T) {
	mux := newHTTPMux(newGatedServer(), "secret")
	eras := []struct {
		version, method, body string
	}{
		{"", "initialize", initializeOfSize(1, 1024)},
		{statelessProtocolVersion, "server/discover", discoverOfSize(1, 1024)},
	}
	for _, era := range eras {
		for _, tt := range []struct {
			name      string
			token     string
			crossSite bool
			want      int
		}{
			{"no token", "", false, http.StatusUnauthorized},
			{"token", "secret", false, http.StatusOK},
			{"cross-site", "secret", true, http.StatusForbidden},
		} {
			req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(era.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if era.version != "" {
				req.Header.Set("MCP-Protocol-Version", era.version)
				req.Header.Set("Mcp-Method", era.method)
			}
			if tt.token != "" {
				req.Header.Set("Authorization", "Bearer "+tt.token)
			}
			if tt.crossSite {
				req.Header.Set("Sec-Fetch-Site", "cross-site")
				req.Header.Set("Origin", "https://attacker.example")
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Errorf("%s %q: status %d, want %d: %.200s", era.method, tt.name, rec.Code, tt.want, rec.Body.String())
			}
		}
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok"`) {
		t.Errorf("/health: status %d: %s", rec.Code, rec.Body.String())
	}
}

// A request of a protocol version later than any the server knows reaches the
// stateless handler, whose refusal offers the current version, rather than the
// stateful one, which would steer the client to a legacy session.
func TestHTTPHandlerRoutesLaterVersionsToStateless(t *testing.T) {
	handler := newHTTPHandler(mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil))
	const later = "2099-01-01"
	body := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{"_meta":{` +
		`"io.modelcontextprotocol/protocolVersion":"` + later + `","io.modelcontextprotocol/clientCapabilities":{}}}}`
	rec := postMCP(handler, later, "tools/list", body)
	var resp struct {
		Error struct {
			Data struct{ Supported []string }
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil || !slices.Contains(resp.Error.Data.Supported, statelessProtocolVersion) {
		t.Errorf("response %d %s, want a refusal offering %s", rec.Code, rec.Body.String(), statelessProtocolVersion)
	}
}

// The stateful handler keeps an idle session for 30 minutes, and the
// stateless handler cancels a call its client abandons.
func TestHTTPOptions(t *testing.T) {
	if o := httpOptions(false); o.Stateless || o.SessionTimeout != 30*time.Minute || o.MaxRequestBodyBytes != jf.MaxMessageBytes {
		t.Errorf("stateful options = %+v", o)
	}
	if o := httpOptions(true); !o.Stateless || !o.PropagateRequestCancellation || o.MaxRequestBodyBytes != jf.MaxMessageBytes {
		t.Errorf("stateless options = %+v", o)
	}
}

// The stdio transport reads a message of up to jf.MaxMessageBytes, well past
// the SDK's 16 MiB default, and a larger one ends the session.
func TestStdioTransportMessageSizeLimit(t *testing.T) {
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, f := range []*os.File{stdinR, stdinW, stdoutR, stdoutW} {
			_ = f.Close()
		}
	})

	// A StdioTransport binds os.Stdin and os.Stdout when it connects, so the
	// process globals are swapped only around Connect.
	savedIn, savedOut := os.Stdin, os.Stdout
	os.Stdin, os.Stdout = stdinR, stdoutW
	ss, err := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil).Connect(t.Context(), newStdioTransport(), nil)
	os.Stdin, os.Stdout = savedIn, savedOut
	if err != nil {
		t.Fatal(err)
	}

	ended := make(chan error, 1)
	go func() { ended <- ss.Wait() }()
	responses := make(chan string, 2)
	go func() {
		r := bufio.NewReader(stdoutR)
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			responses <- line
		}
	}()
	// Writes run apart from the test because a pipe write blocks until the
	// server reads it, and the server stops reading a message over the limit.
	send := func(msg string) { go func() { _, _ = stdinW.WriteString(msg + "\n") }() }

	send(initializeOfSize(1, jf.MaxMessageBytes))
	select {
	case line := <-responses:
		if !strings.Contains(line, `"result"`) {
			t.Fatalf("response to a %d-byte message: %.200s", jf.MaxMessageBytes, line)
		}
	case err := <-ended:
		t.Fatalf("a %d-byte message ended the session: %v", jf.MaxMessageBytes, err)
	case <-time.After(time.Minute):
		t.Fatalf("no response to a %d-byte message", jf.MaxMessageBytes)
	}

	send(initializeOfSize(2, jf.MaxMessageBytes+1))
	select {
	case <-ended:
	case line := <-responses:
		t.Fatalf("a %d-byte message was read: %.200s", jf.MaxMessageBytes+1, line)
	case <-time.After(time.Minute):
		t.Fatalf("a %d-byte message did not end the session", jf.MaxMessageBytes+1)
	}
}

// countingTransport counts the log notifications a client reads. Frames are
// read in order, so every notification sent before a reply is counted by the
// time the call returns.
type countingTransport struct {
	mcp.Transport
	logs *atomic.Int32
}

func (t countingTransport) Connect(ctx context.Context) (mcp.Connection, error) {
	conn, err := t.Transport.Connect(ctx)
	return countingConn{conn, t.logs}, err
}

type countingConn struct {
	mcp.Connection
	logs *atomic.Int32
}

func (c countingConn) Read(ctx context.Context) (jsonrpc.Message, error) {
	msg, err := c.Connection.Read(ctx)
	if req, ok := msg.(*jsonrpc.Request); ok && req.Method == "notifications/message" {
		c.logs.Add(1)
	}
	return msg, err
}

// The server advertises what it registers and not logging, and sends no log
// notifications even to a client that asks for them at the debug level.
func TestServerAdvertisesNoLogging(t *testing.T) {
	for _, version := range []string{"2026-07-28", "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			srv := newServer(Config{}, fakeClient{}, &subscriptionTracker{})
			ct, st := mcp.NewInMemoryTransports()
			if _, err := srv.Connect(t.Context(), st, nil); err != nil {
				t.Fatal(err)
			}
			var logs atomic.Int32
			client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1"}, nil)
			cs, err := client.Connect(t.Context(), countingTransport{ct, &logs}, &mcp.ClientSessionOptions{ProtocolVersion: version})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })

			// This test uses the deprecated logging API on purpose: it checks
			// that the server does not offer the feature.
			caps := cs.InitializeResult().Capabilities
			if caps.Logging != nil { //nolint:staticcheck // checks the deprecated capability is absent
				t.Errorf("logging is advertised: %+v", caps.Logging) //nolint:staticcheck // as above
			}
			if caps.Tools == nil || caps.Prompts == nil || caps.Completions == nil || caps.Resources == nil || !caps.Resources.Subscribe {
				t.Errorf("capabilities = %+v, want tools, prompts, completions, and subscribable resources", caps)
			}

			// An older client sets the level for its session, and a current one
			// sends it with each request.
			call := &mcp.CallToolParams{Name: "no_such_tool", Meta: mcp.Meta{mcp.MetaKeyLogLevel: "debug"}} //nolint:staticcheck // asks for the deprecated notifications
			if version < statelessProtocolVersion {
				if err := cs.SetLoggingLevel(t.Context(), &mcp.SetLoggingLevelParams{Level: "debug"}); err != nil { //nolint:staticcheck // asks for the deprecated notifications
					t.Fatal(err)
				}
				call.Meta = nil
			}
			_, _ = cs.CallTool(t.Context(), call)
			if n := logs.Load(); n != 0 {
				t.Errorf("received %d log notifications", n)
			}
		})
	}
}

// Each client receives the instructions as of the moment it connects, in
// both protocol eras, with the zone stated by abbreviation and offset.
func TestInstructionsStateTheDateOfEachConnection(t *testing.T) {
	day := time.Date(2026, 3, 5, 9, 30, 0, 0, time.FixedZone("UTC+9", 9*60*60))
	for _, version := range []string{statelessProtocolVersion, "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			clock := day
			srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil)
			srv.AddReceivingMiddleware(instructionsMiddleware(func() time.Time { return clock }))
			first := connectClient(t, srv, version, nil)
			clock = clock.AddDate(0, 0, 40)
			second := connectClient(t, srv, version, nil)
			for cs, want := range map[*mcp.ClientSession]string{first: "2026-03-05 09:30 UTC+9 (UTC+09:00).", second: "2026-04-14 09:30 UTC+9 (UTC+09:00)."} {
				got := cs.InitializeResult().Instructions
				if !strings.Contains(got, "Server date/time when this connection began: "+want) {
					t.Errorf("instructions %.100q, want the date %s", got, want)
				}
				if !strings.Contains(got, "Dates such as 2024-01-31 in tool inputs are read in this time zone") {
					t.Errorf("instructions %.300q do not say which zone dates are read in", got)
				}
			}
		})
	}
}

// The server states the current date in its own time zone, the one
// parseDateArg reads dates in. TestMain sets that zone to UTC+9.
func TestServerInstructionsStateToday(t *testing.T) {
	before := time.Now().In(time.Local).Format(jf.DateOnlyFormat)
	cs := connectClient(t, newServer(Config{}, fakeClient{}, &subscriptionTracker{}), "2025-11-25", nil)
	after := time.Now().In(time.Local).Format(jf.DateOnlyFormat)
	got := cs.InitializeResult().Instructions
	const prefix = "Server date/time when this connection began: "
	if !strings.Contains(got, prefix+before) && !strings.Contains(got, prefix+after) {
		t.Errorf("instructions %.100q, want today's date", got)
	}
	if !strings.Contains(got, " UTC+9 (UTC+09:00). Dates such as 2024-01-31 in tool inputs are read in this time zone") {
		t.Errorf("instructions %.300q, want the server's zone UTC+9", got)
	}
}

// The startup log names the zone with its offset, and warns when TZ names a
// zone Go could not load and replaced with UTC.
func TestTimeZoneReport(t *testing.T) {
	now := time.Date(2026, 3, 5, 9, 30, 0, 0, time.UTC)
	named := func(name string, offset int) *time.Location { return time.FixedZone(name, offset) }
	for _, tt := range []struct {
		tz   string
		loc  *time.Location
		want []string
	}{
		{"", time.UTC, []string{"Time zone: UTC (UTC+00:00)"}},
		{"UTC", time.UTC, []string{"Time zone: UTC (UTC+00:00)"}},
		{"Asia/Tokyo", named("JST", 9*60*60), []string{"Time zone: JST (UTC+09:00)"}},
		{"America/New_Yrok", time.UTC, []string{`WARNING: TZ="America/New_Yrok" is not a time zone this system knows, so dates are read and shown in UTC.`, "Time zone: UTC (UTC+00:00)"}},
	} {
		if got := timeZoneReport(tt.tz, tt.loc, now); !slices.Equal(got, tt.want) {
			t.Errorf("TZ=%q: %q, want %q", tt.tz, got, tt.want)
		}
	}
}

// The server identifies itself, titles every prompt, and tells clients how
// long each list and resource may be cached.
func TestServerMetadataAndCacheHints(t *testing.T) {
	emptyList := fakeClient{get: func(_ string, _ url.Values, dest any) error { return json.Unmarshal([]byte(`[]`), dest) }}
	cs := connectClient(t, newServer(Config{}, emptyList, &subscriptionTracker{}), statelessProtocolVersion, nil)

	info := cs.InitializeResult().ServerInfo
	if info.Description == "" || info.WebsiteURL != "https://github.com/jaredtrent/jellyfin-mcp" {
		t.Errorf("server info = %+v, want a description and the project URL", info)
	}

	static := mcp.Cacheable{TTLMs: int(staticTTL.Milliseconds()), CacheScope: "public"}
	live := mcp.Cacheable{TTLMs: 0, CacheScope: "private"}
	tools, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	prompts, err := cs.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	resources, err := cs.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	templates, err := cs.ListResourceTemplates(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	guide, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "jellyfin://guides/docker"})
	if err != nil {
		t.Fatal(err)
	}
	libraries, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "jellyfin://libraries"})
	if err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct{ got, want mcp.Cacheable }{
		"tools/list":               {tools.Cacheable, static},
		"prompts/list":             {prompts.Cacheable, static},
		"resources/list":           {resources.Cacheable, static},
		"resources/templates/list": {templates.Cacheable, static},
		"a guide":                  {guide.Cacheable, static},
		"jellyfin://libraries":     {libraries.Cacheable, live},
	} {
		if tt.got != tt.want {
			t.Errorf("%s cache hints = %+v, want %+v", name, tt.got, tt.want)
		}
	}
	for _, p := range prompts.Prompts {
		if p.Title == "" {
			t.Errorf("prompt %s has no title", p.Name)
		}
	}
}

// Config.DisableDestructive reaches the tools as the policy that refuses
// destructive actions.
func TestDisableDestructiveRefusesAtTheTool(t *testing.T) {
	for _, disabled := range []bool{true, false} {
		cs := connectClient(t, newServer(Config{DisableDestructive: disabled}, fakeClient{}, &subscriptionTracker{}), statelessProtocolVersion, nil)
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_server", Arguments: map[string]any{"action": "restart"}})
		if err != nil {
			t.Fatal(err)
		}
		text := ""
		if len(res.Content) > 0 {
			if tc, ok := res.Content[0].(*mcp.TextContent); ok {
				text = tc.Text
			}
		}
		if refused := res.IsError && strings.Contains(text, "--disable-destructive"); refused != disabled {
			t.Errorf("disabled=%v: refused=%v, result %s", disabled, refused, text)
		}
		if !disabled && !strings.Contains(text, "CONFIRMATION REQUIRED") {
			t.Errorf("enabled: expected the confirmation warning, got %s", text)
		}
	}
}

// A failed call from a tool with an output type carries its error text and no
// structured content, so a client that prefers structured content still shows
// the error rather than an empty success.
func TestErrorResultsCarryNoStructuredContent(t *testing.T) {
	client := fakeClient{
		get: func(string, url.Values, any) error { return errors.New("API error 500: boom") },
	}
	cs := connectClient(t, newServer(Config{}, client, &subscriptionTracker{}), statelessProtocolVersion, nil)

	cases := []struct {
		name string
		tool string
		args map[string]any
		want string
	}{
		{"libraries_500", "jellyfin_libraries", map[string]any{}, "API error 500: boom"},
		{"playback_stats_history_500", "jellyfin_playback_stats", map[string]any{"action": "playback_history"}, "API error 500: boom"},
		{"playback_stats_played_status_missing_id", "jellyfin_playback_stats", map[string]any{"action": "played_status"}, "item_id is required"},
		{"playback_stats_most_played_500", "jellyfin_playback_stats", map[string]any{"action": "most_played"}, "API error 500: boom"},
		{"playback_stats_unwatched_500", "jellyfin_playback_stats", map[string]any{"action": "unwatched_by_all"}, "API error 500: boom"},
		{"search_missing_query", "jellyfin_search", map[string]any{}, "query is required"},
		{"browse_500", "jellyfin_browse", map[string]any{}, "API error 500: boom"},
		{"get_item_500", "jellyfin_get_item", map[string]any{"item_id": "0123456789abcdef0123456789abcdef"}, "API error 500: boom"},
		{"recommendations_500", "jellyfin_recommendations", map[string]any{"action": "next_up"}, "API error 500: boom"},
		{"analytics_500", "jellyfin_analytics", map[string]any{"action": "codec_report"}, "API error 500: boom"},
		{"tv_shows_missing_series", "jellyfin_tv_shows", map[string]any{"action": "seasons"}, "series_id is required"},
		{"music_500", "jellyfin_music", map[string]any{"action": "artists"}, "API error 500: boom"},
		{"sessions_500", "jellyfin_sessions", map[string]any{"action": "list"}, "API error 500: boom"},
		{"system_info_500", "jellyfin_system_info", map[string]any{"action": "info"}, "API error 500: boom"},
		{"item_extras_500", "jellyfin_item_extras", map[string]any{"action": "special_features", "item_id": "0123456789abcdef0123456789abcdef"}, "Jellyfin API error"},
		{"live_tv_500", "jellyfin_live_tv", map[string]any{"action": "channels"}, "API error 500: boom"},
		{"images_missing_id", "jellyfin_images", map[string]any{"action": "list", "item_id": " "}, "item_id is required"},
		{"playlists_500", "jellyfin_playlists", map[string]any{"action": "list"}, "API error 500: boom"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
			if err != nil {
				t.Fatal(err)
			}
			if !res.IsError {
				t.Fatalf("want an error result for %s, got %+v", tc.tool, res)
			}
			if res.StructuredContent != nil {
				t.Errorf("%s error result carries structured content: %v", tc.tool, res.StructuredContent)
			}
			if len(res.Content) != 1 {
				t.Fatalf("%s content = %+v", tc.tool, res.Content)
			}
			if text, ok := res.Content[0].(*mcp.TextContent); !ok || !strings.Contains(text.Text, tc.want) {
				t.Errorf("%s error text = %+v, want substring %q", tc.tool, res.Content[0], tc.want)
			}
		})
	}
}

func TestHTTPServerTimeouts(t *testing.T) {
	srv := newHTTPServer("127.0.0.1:0", http.NotFoundHandler())
	if srv.ReadHeaderTimeout != 10*time.Second || srv.ReadTimeout != 5*time.Minute || srv.IdleTimeout != 60*time.Second || srv.WriteTimeout != 0 {
		t.Errorf("timeouts = header %v read %v idle %v write %v", srv.ReadHeaderTimeout, srv.ReadTimeout, srv.IdleTimeout, srv.WriteTimeout)
	}
}

func TestIsLoopbackAddr(t *testing.T) {
	for addr, want := range map[string]bool{
		"127.0.0.1:8080": true, "localhost:8080": true, "[::1]:8080": true, "127.5.5.5:1": true, "LOCALHOST:8080": true,
		"0.0.0.0:8080": false, "192.168.1.2:8080": false, "localhost.example:8080": false, ":8080": false, "[::]:8080": false,
	} {
		if got := isLoopbackAddr(addr); got != want {
			t.Errorf("isLoopbackAddr(%q) = %v, want %v", addr, got, want)
		}
	}
}

// At most maxLargeRequests large bodies are in flight; the next gets 503.
func TestLimitLargeBodies(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	handler := limitLargeBodies(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		started <- struct{}{}
		<-release
	}), 2)
	ts := httptest.NewServer(handler)
	defer ts.Close()
	big := strings.Repeat("x", largeBodyBytes)
	codes := make(chan int, 3)
	for range 2 {
		go func() {
			resp, err := http.Post(ts.URL, "application/json", strings.NewReader(big))
			if err == nil {
				codes <- resp.StatusCode
				_ = resp.Body.Close()
			}
		}()
	}
	<-started
	<-started
	resp, err := http.Post(ts.URL, "application/json", strings.NewReader(big))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable || resp.Header.Get("Retry-After") == "" {
		t.Errorf("third large request: %d %v", resp.StatusCode, resp.Header)
	}
	_ = resp.Body.Close()
	// A small request is admitted while both slots are taken: it reaches
	// the handler, which is what the third arrival proves by unblocking.
	smallCode := make(chan int, 1)
	go func() {
		resp, err := http.Post(ts.URL, "application/json", strings.NewReader("{}"))
		if err == nil {
			smallCode <- resp.StatusCode
			_ = resp.Body.Close()
		}
	}()
	<-started
	close(release)
	for range 2 {
		if code := <-codes; code != http.StatusOK {
			t.Errorf("admitted request: %d", code)
		}
	}
	if code := <-smallCode; code != http.StatusOK {
		t.Errorf("small request while full: %d", code)
	}
}

// A legacy initialize past the session cap gets 503; requests on an existing
// session and stateless requests are not counted.
func TestLimitSessions(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil)
	for range 3 {
		ct, st := mcp.NewInMemoryTransports()
		if _, err := srv.Connect(t.Context(), st, nil); err != nil {
			t.Fatal(err)
		}
		cs, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0.1"}, nil).Connect(t.Context(), ct, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
	}
	handler := limitSessions(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) }), srv, 3)
	for name, tt := range map[string]struct {
		headers map[string]string
		want    int
	}{
		"legacy initialize":      {map[string]string{}, http.StatusServiceUnavailable},
		"existing session":       {map[string]string{"Mcp-Session-Id": "abc"}, http.StatusOK},
		"stateless protocol":     {map[string]string{"MCP-Protocol-Version": statelessProtocolVersion}, http.StatusOK},
		"older protocol no sess": {map[string]string{"MCP-Protocol-Version": "2025-11-25"}, http.StatusServiceUnavailable},
	} {
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader("{}"))
		for k, v := range tt.headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != tt.want {
			t.Errorf("%s: %d, want %d", name, rec.Code, tt.want)
		}
	}
	get := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, get)
	if rec.Code != http.StatusOK {
		t.Errorf("GET: %d", rec.Code)
	}
}

// jsonInto decodes v into dest through JSON, as the client would decode a
// server response.
func jsonInto(v any, dest any) error {
	return jf.JSONInto(v, dest)
}

type restartClient struct {
	fakeClient
	restarts atomic.Int32
}

func (r *restartClient) PostNoContent(_ context.Context, endpoint string, _ url.Values, _ any) error {
	if endpoint == "/System/Restart" {
		r.restarts.Add(1)
		return nil
	}
	return errors.New("unexpected endpoint " + endpoint)
}

func TestReadOnlyServerInstructions(t *testing.T) {
	defaultCS := connectClient(t, newServer(Config{}, fakeClient{}, &subscriptionTracker{}), "2025-11-25", nil)
	defaultInst := defaultCS.InitializeResult().Instructions
	if !strings.Contains(defaultInst, "Write safety:") || strings.Contains(defaultInst, "Read-only mode:") {
		t.Errorf("default instructions = %q, want Write safety without Read-only mode", defaultInst)
	}
	if !strings.Contains(defaultInst, "search/browse first; never guess IDs") || strings.Contains(defaultInst, "on the first turn") {
		t.Errorf("default instructions = %q, want search-before-gated-call guidance without 'on the first turn'", defaultInst)
	}
	if !strings.Contains(defaultInst, "jellyfin_playback_stats") {
		t.Errorf("default instructions = %q, want jellyfin_playback_stats guidance", defaultInst)
	}

	for _, cfg := range []Config{
		{ReadOnly: true},
		{Toolsets: "find-media"},
		{Toolsets: "monitor-media,monitor-server"},
	} {
		roCS := connectClient(t, newServer(cfg, fakeClient{}, &subscriptionTracker{}), "2025-11-25", nil)
		roInst := roCS.InitializeResult().Instructions
		if !strings.Contains(roInst, "Read-only mode:") || strings.Contains(roInst, "Write safety:") {
			t.Errorf("cfg=%+v instructions = %q, want Read-only mode without Write safety", cfg, roInst)
		}
	}
}

// A server started with --disable-destructive says so in its instructions, so
// a model can say up front which actions this connection refuses. A read-only
// connection already says that every write is off.
func TestDisableDestructiveServerInstructions(t *testing.T) {
	const line = "No destructive actions: jellyfin-mcp (this MCP server, not Jellyfin) runs with --disable-destructive"
	for _, tc := range []struct {
		cfg  Config
		want bool
	}{
		{Config{}, false},
		{Config{DisableDestructive: true}, true},
		{Config{DisableDestructive: true, ReadOnly: true}, false},
	} {
		cs := connectClient(t, newServer(tc.cfg, fakeClient{}, &subscriptionTracker{}), "2025-11-25", nil)
		inst := cs.InitializeResult().Instructions
		if got := strings.Contains(inst, line); got != tc.want {
			t.Errorf("cfg=%+v: instructions name the mode = %v, want %v", tc.cfg, got, tc.want)
		}
		if tc.want {
			for _, phrase := range []string{"authorize Quick Connect sign-ins", "create API keys"} {
				if !strings.Contains(inst, phrase) {
					t.Errorf("DisableDestructive instructions missing %q: %q", phrase, inst)
				}
			}
		}
	}
}

func TestScopedServerInstructionsOmitUnloadedToolsAndNameGaps(t *testing.T) {
	cases := []struct {
		toolsets string
		mustHave []string
		forbid   []string
	}{
		{
			toolsets: "manage-media",
			mustHave: []string{
				"scoped subset of tools",
				"control-playback (starting or controlling client playback",
				"find-media (catalog search",
				"collection_id",
			},
			forbid: []string{
				"never claim you lack access",
				"search/browse first",
				"remote playback commands",
				"jellyfin_get_item",
				"jellyfin_playback_stats",
				"—",
			},
		},
		{
			toolsets: "monitor-media",
			mustHave: []string{
				"jellyfin_playback_stats",
				"jellyfin_sessions",
				"excludes unstarted Next Up episodes",
				"find-media (catalog search",
			},
			forbid: []string{
				"never claim you lack access",
				"jellyfin_browse",
				"jellyfin_get_item",
				"jellyfin_system_info",
			},
		},
		{
			toolsets: "find-media",
			mustHave: []string{
				"jellyfin_search",
				"jellyfin_browse",
				"jellyfin_get_item",
				"type=Person/Studio/MusicArtist/Genre",
				"sort_by='PlayCount' counts only one user",
			},
			forbid: []string{
				"never claim you lack access",
				"Use jellyfin_playback_stats",
				"jellyfin_system_info",
			},
		},
		{
			toolsets: "my-media",
			mustHave: []string{
				"playlist_id",
				"marking favorites, ratings, or played state",
				"static lists only",
				"find-media (catalog search",
			},
			forbid: []string{
				"never claim you lack access",
				"search/browse first",
				"remote playback commands",
				"jellyfin_get_item",
				"jellyfin_system_info",
			},
		},
		{
			toolsets: "admin-server",
			mustHave: []string{
				"jellyfin_system_info",
				"jellyfin_server (list_tasks)",
				"live active sessions require jellyfin_sessions",
			},
			forbid: []string{
				"search/browse first",
				"jellyfin_get_item",
				"jellyfin_playback_stats",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.toolsets, func(t *testing.T) {
			cs := connectClient(t, newServer(Config{Toolsets: tc.toolsets}, fakeClient{}, &subscriptionTracker{}), "2025-11-25", nil)
			inst := cs.InitializeResult().Instructions
			for _, want := range tc.mustHave {
				if !strings.Contains(inst, want) {
					t.Errorf("toolsets=%s instructions missing %q:\n%s", tc.toolsets, want, inst)
				}
			}
			for _, bad := range tc.forbid {
				if strings.Contains(inst, bad) {
					t.Errorf("toolsets=%s instructions unexpectedly contain %q:\n%s", tc.toolsets, bad, inst)
				}
			}
		})
	}
}

func TestNewServerRequiresPreviewBeforeConfirm(t *testing.T) {
	for _, version := range []string{statelessProtocolVersion, "2025-11-25"} {
		t.Run(version, func(t *testing.T) {
			rc := &restartClient{}
			ts := httptest.NewServer(newHTTPHandler(newServer(Config{}, rc, &subscriptionTracker{})))
			t.Cleanup(ts.Close)

			cs, err := mcp.NewClient(&mcp.Implementation{Name: "no-elicit", Version: "0.1"}, nil).Connect(
				t.Context(),
				&mcp.StreamableClientTransport{Endpoint: ts.URL},
				&mcp.ClientSessionOptions{ProtocolVersion: version},
			)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cs.Close() })

			// Premature confirm=true on turn 1 must return CONFIRMATION REQUIRED without restarting.
			first, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
				Name:      "jellyfin_server",
				Arguments: map[string]any{"action": "restart", "confirm": true},
			})
			if err != nil {
				t.Fatal(err)
			}
			firstText := first.Content[0].(*mcp.TextContent).Text
			if !strings.Contains(firstText, "CONFIRMATION REQUIRED") || rc.restarts.Load() != 0 {
				t.Fatalf("turn 1 result = %q (restarts=%d), want CONFIRMATION REQUIRED and 0 restarts", firstText, rc.restarts.Load())
			}

			// Follow-up confirm=true on turn 2 after seeing the preview executes the restart.
			second, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
				Name:      "jellyfin_server",
				Arguments: map[string]any{"action": "restart", "confirm": true},
			})
			if err != nil {
				t.Fatal(err)
			}
			secondText := second.Content[0].(*mcp.TextContent).Text
			if strings.Contains(secondText, "CONFIRMATION REQUIRED") || rc.restarts.Load() != 1 {
				t.Fatalf("turn 2 result = %q (restarts=%d), want restart executed once", secondText, rc.restarts.Load())
			}
		})
	}
}

func connectPoolClient(t *testing.T, endpoint, version string, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "pool-client", Version: "0.1"}, opts).Connect(
		t.Context(),
		&mcp.StreamableClientTransport{Endpoint: endpoint},
		&mcp.ClientSessionOptions{ProtocolVersion: version},
	)
	if err != nil {
		t.Fatalf("connect(%s, %s): %v", endpoint, version, err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func TestHTTPPoolQueryScoping_NarrowingInstructionsAndBothEras(t *testing.T) {
	pool := newServerPool(Config{}, fakeClient{}, &subscriptionTracker{})
	ts := httptest.NewServer(newHTTPPoolMux(pool, ""))
	t.Cleanup(ts.Close)

	cases := []struct {
		query     string
		wantCount int
		wantRO    bool
	}{
		{"", 25, false},
		{"?toolsets=find-media", 14, true},
		{"?toolsets=monitor-media,monitor-server", 8, true},
		{"?read_only=true", 24, true},
		{"?read_only=1", 24, true},
		{"?read_only=false", 25, false},
		{"?read_only=0", 25, false},
		{"?toolsets=control-playback", 2, false},
		{"?toolsets=control-playback&read_only=true", 1, true},
	}

	for _, version := range []string{statelessProtocolVersion, "2025-11-25"} {
		for _, tc := range cases {
			t.Run(version+tc.query, func(t *testing.T) {
				cs := connectPoolClient(t, ts.URL+"/mcp"+tc.query, version, nil)
				inst := cs.InitializeResult().Instructions
				if tc.wantRO {
					if !strings.Contains(inst, "Read-only mode:") || strings.Contains(inst, "Write safety:") {
						t.Errorf("instructions = %q, want Read-only mode", inst)
					}
				} else {
					if !strings.Contains(inst, "Write safety:") || strings.Contains(inst, "Read-only mode:") {
						t.Errorf("instructions = %q, want Write safety", inst)
					}
				}

				list, err := cs.ListTools(t.Context(), nil)
				if err != nil {
					t.Fatal(err)
				}
				if len(list.Tools) != tc.wantCount {
					t.Errorf("len(Tools) = %d, want %d", len(list.Tools), tc.wantCount)
				}
				if tc.wantRO {
					for _, tl := range list.Tools {
						if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint || tl.Annotations.DestructiveHint == nil || *tl.Annotations.DestructiveHint {
							t.Errorf("tool %s in RO query %q has write/destructive annotations: %+v", tl.Name, tc.query, tl.Annotations)
						}
					}
				}
			})
		}
	}
}

func TestHTTPPoolQueryScoping_StrictNarrowingInvariants(t *testing.T) {
	// 1. Base ReadOnly=true cannot be widened by ?read_only=false or ?toolsets=admin-server.
	roPool := newServerPool(Config{ReadOnly: true}, &restartClient{}, &subscriptionTracker{})
	roTS := httptest.NewServer(newHTTPPoolMux(roPool, ""))
	t.Cleanup(roTS.Close)

	for _, q := range []string{"?read_only=false", "?toolsets=admin-server&read_only=0"} {
		cs := connectPoolClient(t, roTS.URL+"/mcp"+q, "2025-11-25", nil)
		if !strings.Contains(cs.InitializeResult().Instructions, "Read-only mode:") {
			t.Errorf("base ReadOnly=true + %s lost Read-only mode instructions", q)
		}
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "jellyfin_server",
			Arguments: map[string]any{"action": "restart"},
		})
		if err == nil && (res == nil || !res.IsError) {
			t.Errorf("base ReadOnly=true + %s allowed restart!", q)
		}
	}

	// 2. Base Toolsets="find-media" + ?toolsets=admin-server yields 0 tools.
	fmPool := newServerPool(Config{Toolsets: "find-media"}, fakeClient{}, &subscriptionTracker{})
	fmTS := httptest.NewServer(newHTTPPoolMux(fmPool, ""))
	t.Cleanup(fmTS.Close)
	csEmpty := connectPoolClient(t, fmTS.URL+"/mcp?toolsets=admin-server", "2025-11-25", nil)
	emptyTools, err := csEmpty.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(emptyTools.Tools) != 0 {
		t.Errorf("find-media narrowed by admin-server returned %d tools, want 0", len(emptyTools.Tools))
	}

	// 3. Base Toolsets="manage-media" + ?toolsets=monitor-server or ?read_only=true must NOT unlock browse_drives.
	mgPool := newServerPool(Config{Toolsets: "manage-media"}, fakeClient{}, &subscriptionTracker{})
	mgTS := httptest.NewServer(newHTTPPoolMux(mgPool, ""))
	t.Cleanup(mgTS.Close)
	for _, q := range []string{"?toolsets=monitor-server", "?read_only=true"} {
		cs := connectPoolClient(t, mgTS.URL+"/mcp"+q, "2025-11-25", nil)
		list, listErr := cs.ListTools(t.Context(), nil)
		if listErr != nil {
			t.Fatal(listErr)
		}
		for _, tl := range list.Tools {
			if tl.Name == "jellyfin_library_manage" {
				t.Errorf("base manage-media + %s exposed jellyfin_library_manage (would leak browse_drives)", q)
			}
		}
	}

	// 4. Base Toolsets="admin-server" + ?toolsets=manage-media narrows jellyfin_library_manage to curator tier only.
	asPool := newServerPool(Config{Toolsets: "admin-server"}, fakeClient{}, &subscriptionTracker{})
	asTS := httptest.NewServer(newHTTPPoolMux(asPool, ""))
	t.Cleanup(asTS.Close)
	csCurate := connectPoolClient(t, asTS.URL+"/mcp?toolsets=manage-media", "2025-11-25", nil)
	curateTools, err := csCurate.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(curateTools.Tools) != 1 || curateTools.Tools[0].Name != "jellyfin_library_manage" {
		t.Fatalf("admin-server narrowed by manage-media = %v, want only jellyfin_library_manage", curateTools.Tools)
	}
	b, _ := json.Marshal(curateTools.Tools[0].InputSchema)
	var schema struct {
		Properties map[string]struct {
			Enum []string `json:"enum"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(b, &schema); err != nil {
		t.Fatal(err)
	}
	wantCurateEnum := []string{"list_folders", "scan", "refresh_item"}
	if !slices.Equal(schema.Properties["action"].Enum, wantCurateEnum) {
		t.Errorf("narrowed jellyfin_library_manage action enum = %v, want %v", schema.Properties["action"].Enum, wantCurateEnum)
	}
}

func TestHTTPPoolQueryScoping_InvalidParamsReturn400(t *testing.T) {
	pool := newServerPool(Config{}, fakeClient{}, &subscriptionTracker{})
	handler := newHTTPPoolMux(pool, "")

	badQueries := []string{
		"?toolsets=unknown",
		"?toolsets=find-media,bogus",
		"?toolsets=",
		"?toolsets=,,,",
		"?read_only=maybe",
		"?read_only=",
		"?read_only=true&read_only=false",
		"?read_only=true%2",
		"?toolsets=find-media%2",
		"?read_only=true;foo=1",
		"?toolsets=find-media;extra=1",
		"?readonly=true",
		"?read-only=true",
		"?toolset=find-media",
		"?toolsets=live-tv&read-only=true",
		"?foo=bar",
	}

	for _, version := range []string{"", statelessProtocolVersion} {
		method := "initialize"
		body := initializeOfSize(1, 256)
		if version != "" {
			method = "server/discover"
			body = discoverOfSize(1, 320)
		}
		for _, q := range badQueries {
			req := httptest.NewRequest(http.MethodPost, "/mcp"+q, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json, text/event-stream")
			if version != "" {
				req.Header.Set("MCP-Protocol-Version", version)
				req.Header.Set("Mcp-Method", method)
			}
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("version=%q query=%q: status %d, want 400: %s", version, q, rec.Code, rec.Body.String())
			}
		}
	}
}

func TestHTTPPoolQueryScoping_CacheReuseIsolationSessionCapAndPoller(t *testing.T) {
	pc := newPollClient()
	pc.set("/Sessions", `[]`)
	tracker := &subscriptionTracker{}
	pool := newServerPool(Config{}, pc, tracker)

	// 1. Equivalent query strings reuse the exact same cached *mcp.Server pointer.
	r1 := httptest.NewRequest(http.MethodPost, "/mcp?toolsets=find-media,monitor-media", nil)
	r2 := httptest.NewRequest(http.MethodPost, "/mcp?toolsets=monitor-media,find-media", nil)
	r3 := httptest.NewRequest(http.MethodPost, "/mcp?toolsets=DISCOVERY,monitor-media", nil)
	s1 := pool.forRequest(r1)
	s2 := pool.forRequest(r2)
	s3 := pool.forRequest(r3)
	if s1 == nil || s1 != s2 || s1 != s3 {
		t.Fatalf("expected identical cached *mcp.Server pointers, got %p %p %p", s1, s2, s3)
	}

	// 2. Cap pool sessions at 2 and verify sessions across distinct profiles share the limit,
	// and stateful Mcp-Session-Id cannot cross profiles.
	cappedHandler := limitPoolSessions(newHTTPPoolHandler(pool), pool, 2)
	ts := httptest.NewServer(cappedHandler)
	t.Cleanup(ts.Close)

	var updated atomic.Int32
	csFull := connectPoolClient(t, ts.URL+"/mcp", "2025-11-25", nil)
	csScoped := connectPoolClient(t, ts.URL+"/mcp?toolsets=find-media", "2025-11-25", &mcp.ClientOptions{
		ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
			if req.Params.URI == "jellyfin://sessions" {
				updated.Add(1)
			}
		},
	})

	// 3rd stateful session on yet another profile exceeds limit=2 -> 503 Service Unavailable.
	req3, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp?read_only=true", strings.NewReader(initializeOfSize(9, 256)))
	req3.Header.Set("Content-Type", "application/json")
	req3.Header.Set("Accept", "application/json, text/event-stream")
	resp3, err := http.DefaultClient.Do(req3)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("3rd session across pool: status %d, want 503", resp3.StatusCode)
	}

	// Cross-profile Mcp-Session-Id reuse is rejected with 404 Not Found in both directions
	// (full -> narrowed and narrowed -> full).
	fullSessionID := csFull.ID()
	if fullSessionID == "" {
		t.Fatal("expected non-empty stateful session ID")
	}
	crossReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp?read_only=true", strings.NewReader(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`))
	crossReq.Header.Set("Content-Type", "application/json")
	crossReq.Header.Set("Accept", "application/json, text/event-stream")
	crossReq.Header.Set("Mcp-Session-Id", fullSessionID)
	crossResp, err := http.DefaultClient.Do(crossReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = crossResp.Body.Close()
	if crossResp.StatusCode != http.StatusNotFound {
		t.Errorf("cross-profile session reuse (full -> narrowed): status %d, want 404", crossResp.StatusCode)
	}

	scopedSessionID := csScoped.ID()
	if scopedSessionID == "" {
		t.Fatal("expected non-empty scoped stateful session ID")
	}
	escalateReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{}}`))
	escalateReq.Header.Set("Content-Type", "application/json")
	escalateReq.Header.Set("Accept", "application/json, text/event-stream")
	escalateReq.Header.Set("Mcp-Session-Id", scopedSessionID)
	escalateResp, err := http.DefaultClient.Do(escalateReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = escalateResp.Body.Close()
	if escalateResp.StatusCode != http.StatusNotFound {
		t.Errorf("cross-profile session reuse (narrowed -> full): status %d, want 404", escalateResp.StatusCode)
	}

	// 3. startPoolResourcePoller delivers ResourceUpdated to subscribers on narrowed pooled servers.
	if err := csScoped.Subscribe(t.Context(), &mcp.SubscribeParams{URI: "jellyfin://sessions"}); err != nil {
		t.Fatal("Subscribe:", err)
	}
	pollCtx, pollCancel := context.WithCancel(t.Context())
	defer pollCancel()
	startPoolResourcePoller(pollCtx, pool, pc, tracker, 15*time.Millisecond, time.Hour)

	deadline := time.Now().Add(2 * time.Second)
	for pc.count("/Sessions") == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	pc.set("/Sessions", `[{"Id":"s-1"}]`)
	for updated.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if updated.Load() == 0 {
		t.Error("subscriber on /mcp?toolsets=find-media did not receive ResourceUpdated from startPoolResourcePoller")
	}
}

func TestServeHTTPWithGracefulShutdown_WaitsForInFlightHandler(t *testing.T) {
	inHandler := make(chan struct{})
	releaseHandler := make(chan struct{})
	var handlerCompleted atomic.Bool

	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(w http.ResponseWriter, _ *http.Request) {
		close(inHandler)
		<-releaseHandler
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("drained"))
		handlerCompleted.Store(true)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newHTTPServer(ln.Addr().String(), mux)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	serveReturned := make(chan error, 1)
	go func() {
		serveReturned <- serveHTTPWithGracefulShutdown(ctx, srv, func() error {
			return srv.Serve(ln)
		})
	}()

	reqDone := make(chan error, 1)
	go func() {
		resp, reqErr := http.Get("http://" + ln.Addr().String() + "/slow")
		if reqErr != nil {
			reqDone <- reqErr
			return
		}
		defer func() { _ = resp.Body.Close() }()
		body, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			reqDone <- readErr
			return
		}
		if string(body) != "drained" {
			reqDone <- errors.New("unexpected body: " + string(body))
			return
		}
		reqDone <- nil
	}()

	<-inHandler
	// Trigger shutdown while /slow is actively executing.
	cancel()

	select {
	case err := <-serveReturned:
		t.Fatalf("serveHTTPWithGracefulShutdown returned early (%v) before in-flight request finished", err)
	case <-time.After(60 * time.Millisecond):
	}

	close(releaseHandler)

	select {
	case err := <-reqDone:
		if err != nil {
			t.Fatalf("in-flight HTTP request failed during graceful shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for in-flight HTTP request")
	}

	select {
	case err := <-serveReturned:
		if err != nil {
			t.Fatalf("serveHTTPWithGracefulShutdown returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for serveHTTPWithGracefulShutdown to return")
	}

	if !handlerCompleted.Load() {
		t.Error("handlerCompleted = false after serveHTTPWithGracefulShutdown returned")
	}
}

func TestResourceTemplateNotFoundAndSubscriptionInvalidParamsCodes(t *testing.T) {
	fc := fakeClient{
		get: func(_ string, _ url.Values, _ any) error {
			return &jf.APIError{StatusCode: http.StatusNotFound, Body: "not found"}
		},
	}
	srv := newServer(Config{}, fc, &subscriptionTracker{})
	cs := connectClient(t, srv, "2025-11-25", nil)

	for _, uri := range []string{
		"jellyfin://items/00000000000000000000000000000404",
		"jellyfin://users/00000000000000000000000000000404",
		"jellyfin://libraries/00000000000000000000000000000404/latest",
	} {
		_, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: uri})
		if err == nil {
			t.Fatalf("ReadResource(%s) succeeded, want ResourceNotFoundError", uri)
		}
		var wireErr *jsonrpc.Error
		if !errors.As(err, &wireErr) {
			t.Fatalf("ReadResource(%s) error %T (%v), want *jsonrpc.Error", uri, err, err)
		}
		if wireErr.Code == jsonrpc.CodeInternalError {
			t.Errorf("ReadResource(%s) code = %d (InternalError), want ResourceNotFoundError (-32602 or -32002)", uri, wireErr.Code)
		}
	}

	for _, op := range []struct {
		name string
		call func() error
	}{
		{"subscribe", func() error {
			return cs.Subscribe(t.Context(), &mcp.SubscribeParams{URI: "jellyfin://libraries"})
		}},
		{"unsubscribe", func() error {
			return cs.Unsubscribe(t.Context(), &mcp.UnsubscribeParams{URI: "jellyfin://libraries"})
		}},
	} {
		err := op.call()
		if err == nil {
			t.Fatalf("%s on unsubscribable resource succeeded", op.name)
		}
		var wireErr *jsonrpc.Error
		if !errors.As(err, &wireErr) {
			t.Fatalf("%s error %T (%v), want *jsonrpc.Error", op.name, err, err)
		}
		if wireErr.Code != jsonrpc.CodeInvalidParams {
			t.Errorf("%s code = %d, want %d (CodeInvalidParams)", op.name, wireErr.Code, jsonrpc.CodeInvalidParams)
		}
	}
}

func TestScopedConnection_ResourcesPromptsCompletionsAndDestructiveAnnotations(t *testing.T) {
	var usersCalls atomic.Int32
	fc := fakeClient{
		get: func(endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				usersCalls.Add(1)
				return jsonInto([]map[string]any{{"Id": "u-1", "Name": "Alice"}}, dest)
			case "/Library/VirtualFolders":
				return jsonInto([]map[string]any{{"ItemId": "lib-1", "Name": "Movies"}}, dest)
			}
			return nil
		},
	}

	tracker := &subscriptionTracker{}
	pool := newServerPool(Config{DisableDestructive: true}, fc, tracker)
	ts := httptest.NewServer(newHTTPPoolMux(pool, ""))
	t.Cleanup(ts.Close)

	// 1. Default full pool entry with DisableDestructive=true downgrades DestructiveHint to false on all tools.
	csFull, err := mcp.NewClient(&mcp.Implementation{Name: "full-client", Version: "1.0"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = csFull.Close() })
	fullTools, err := csFull.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range fullTools.Tools {
		if tl.Annotations == nil || tl.Annotations.DestructiveHint == nil || *tl.Annotations.DestructiveHint {
			t.Errorf("DisableDestructive=true tool %s has DestructiveHint=%+v, want false", tl.Name, tl.Annotations)
		}
	}

	// 2. Scoped /mcp?toolsets=find-media&read_only=true hides admin/user/session resources,
	// admin/write prompts, and /Users completions while keeping discovery resources & prompts.
	csScoped, err := mcp.NewClient(&mcp.Implementation{Name: "scoped-client", Version: "1.0"}, nil).
		Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp?toolsets=find-media&read_only=true"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = csScoped.Close() })

	scopedTools, err := csScoped.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	registeredTools := make(map[string]bool, len(scopedTools.Tools))
	for _, tl := range scopedTools.Tools {
		registeredTools[tl.Name] = true
	}

	resList, err := csScoped.ListResources(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	gotURIs := make(map[string]bool, len(resList.Resources))
	for _, r := range resList.Resources {
		gotURIs[r.URI] = true
	}
	for _, hiddenURI := range []string{"jellyfin://users", "jellyfin://server/info", "jellyfin://sessions", "jellyfin://sessions/now-playing"} {
		if gotURIs[hiddenURI] {
			t.Errorf("scoped find-media connection exposed hidden resource %s", hiddenURI)
		}
	}
	for _, keptURI := range []string{"jellyfin://libraries", "jellyfin://latest", "jellyfin://resume", "jellyfin://next-up", "jellyfin://favorites", "jellyfin://guides/docker"} {
		if !gotURIs[keptURI] {
			t.Errorf("scoped find-media connection hid expected discovery resource %s", keptURI)
		}
	}

	tmplList, err := csScoped.ListResourceTemplates(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	gotTmpls := make(map[string]bool, len(tmplList.ResourceTemplates))
	for _, rt := range tmplList.ResourceTemplates {
		gotTmpls[rt.URITemplate] = true
	}
	if gotTmpls["jellyfin://users/{userId}"] {
		t.Error("scoped find-media connection exposed jellyfin://users/{userId} template")
	}
	for _, keptTmpl := range []string{"jellyfin://items/{itemId}", "jellyfin://libraries/{libraryId}/latest"} {
		if !gotTmpls[keptTmpl] {
			t.Errorf("scoped find-media connection hid expected template %s", keptTmpl)
		}
	}

	promptList, err := csScoped.ListPrompts(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	gotPrompts := make(map[string]bool, len(promptList.Prompts))
	for _, p := range promptList.Prompts {
		gotPrompts[p.Name] = true
	}
	for _, hiddenPrompt := range []string{
		"parental-controls", "server-setup", "troubleshoot", "library-health", "syncplay-help",
		"codec-optimize", "find-and-play", "music-listen", "bulk-metadata-fix", "subtitle-audit",
		"fix-subtitles", "watch-history", "who-is-watching",
	} {
		if gotPrompts[hiddenPrompt] {
			t.Errorf("scoped find-media&read_only=true exposed admin/write prompt %s", hiddenPrompt)
		}
	}
	for _, keptPrompt := range []string{"movie-night", "whats-new", "resume-watching", "binge-watch", "library-report", "duplicate-finder"} {
		if !gotPrompts[keptPrompt] {
			t.Errorf("scoped find-media&read_only=true hid discovery prompt %s", keptPrompt)
		}
	}

	// Every prompt registered on the scoped connection must only mention tools registered on that connection.
	for _, p := range promptList.Prompts {
		args := map[string]string{}
		for _, a := range p.Arguments {
			args[a.Name] = "Movies"
		}
		pr, pErr := csScoped.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: p.Name, Arguments: args})
		if pErr != nil {
			t.Fatalf("GetPrompt(%s): %v", p.Name, pErr)
		}
		txt := pr.Messages[0].Content.(*mcp.TextContent).Text
		for _, tok := range strings.FieldsFunc(txt, func(r rune) bool {
			return (r < 'a' || r > 'z') && r != '_'
		}) {
			if strings.HasPrefix(tok, "jellyfin_") && !registeredTools[tok] {
				t.Errorf("scoped prompt %s referenced unregistered tool %s:\n%s", p.Name, tok, txt)
			}
		}
	}

	// User completions on find-media do not enumerate /Users, whereas library completions work.
	compUser, err := csScoped.Complete(t.Context(), &mcp.CompleteParams{
		Ref:      &mcp.CompleteReference{Type: "ref/resource", URI: "jellyfin://users/{userId}"},
		Argument: mcp.CompleteParamsArgument{Name: "userId", Value: "al"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(compUser.Completion.Values) != 0 || usersCalls.Load() != 0 {
		t.Errorf("scoped user completion = %v (usersCalls=%d), want empty with 0 /Users calls", compUser.Completion.Values, usersCalls.Load())
	}

	compLib, err := csScoped.Complete(t.Context(), &mcp.CompleteParams{
		Ref:      &mcp.CompleteReference{Type: "ref/prompt", Name: "whats-new"},
		Argument: mcp.CompleteParamsArgument{Name: "library", Value: "Mo"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(compLib.Completion.Values, []string{"Movies"}) {
		t.Errorf("scoped library completion = %v, want [Movies]", compLib.Completion.Values)
	}
}

func TestPromptsAndGuidesReflectCurrentToolCapabilities(t *testing.T) {
	cs := connectClient(t, newServer(Config{}, fakeClient{}, &subscriptionTracker{}), statelessProtocolVersion, nil)

	promptChecks := []struct {
		name   string
		args   map[string]string
		want   []string
		forbid []string
	}{
		{
			name:   "bulk-metadata-fix",
			args:   map[string]string{"library": "Movies", "issue": "missing_overview"},
			want:   []string{"has_overview=false", "jellyfin_browse"},
			forbid: []string{"genuinely lack one"},
		},
		{
			name:   "parental-controls",
			args:   map[string]string{"username": "Mika", "max_rating": "PG"},
			want:   []string{"MaxParentalRating", "BlockUnratedItems", "BlockedTags", "AllowedTags", "AccessSchedules"},
			forbid: []string{"cannot set a content rating limit", "cannot set it"},
		},
		{
			name:   "server-setup",
			want:   []string{"update_config_section", `key="root"`},
			forbid: []string{"cannot write the main configuration"},
		},
		{
			name:   "syncplay-help",
			want:   []string{"sync_play_access", "allowed_tags", "block_unrated_items", "SyncPlayAccess", "update_policy"},
			forbid: []string{"cannot be read or changed with these tools"},
		},
		{
			name:   "duplicate-finder",
			args:   map[string]string{"library": "Movies"},
			want:   []string{"provider ID", "possible_title_year"},
			forbid: []string{"groups items by name and year only"},
		},
		{
			name: "watch-history",
			args: map[string]string{"days": "14"},
			want: []string{"min_date", "limit=200"},
		},
	}
	for _, tc := range promptChecks {
		t.Run("prompt/"+tc.name, func(t *testing.T) {
			res, err := cs.GetPrompt(t.Context(), &mcp.GetPromptParams{Name: tc.name, Arguments: tc.args})
			if err != nil {
				t.Fatalf("GetPrompt(%s): %v", tc.name, err)
			}
			txt := res.Messages[0].Content.(*mcp.TextContent).Text
			for _, w := range tc.want {
				if !strings.Contains(txt, w) {
					t.Errorf("prompt %s missing %q:\n%s", tc.name, w, txt)
				}
			}
			for _, f := range tc.forbid {
				if strings.Contains(txt, f) {
					t.Errorf("prompt %s still contains stale text %q:\n%s", tc.name, f, txt)
				}
			}
		})
	}

	guideChecks := []struct {
		uri    string
		want   []string
		forbid []string
	}{
		{
			uri:    "jellyfin://guides/users-and-access",
			want:   []string{"MaxParentalRating", "BlockUnratedItems", "BlockedTags", "AllowedTags", "AccessSchedules"},
			forbid: []string{"The tools don't set them"},
		},
		{
			uri:    "jellyfin://guides/syncplay",
			want:   []string{"sync_play_access", "allowed_tags", "block_unrated_items", `"SyncPlayAccess"`},
			forbid: []string{"does not show or change this setting"},
		},
		{
			uri:    "jellyfin://guides/performance",
			want:   []string{"transcoding_info.hw_accel", `"software"`},
			forbid: []string{"doesn't show whether the transcode runs on the CPU or GPU"},
		},
		{
			uri:    "jellyfin://guides/migration",
			want:   []string{"item_ids", "50 items per call"},
			forbid: []string{"both change one item per call"},
		},
	}
	for _, gc := range guideChecks {
		t.Run("guide/"+gc.uri, func(t *testing.T) {
			res, err := cs.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: gc.uri})
			if err != nil {
				t.Fatalf("ReadResource(%s): %v", gc.uri, err)
			}
			txt := res.Contents[0].Text
			for _, w := range gc.want {
				if !strings.Contains(txt, w) {
					t.Errorf("guide %s missing %q", gc.uri, w)
				}
			}
			for _, f := range gc.forbid {
				if strings.Contains(txt, f) {
					t.Errorf("guide %s still contains stale text %q", gc.uri, f)
				}
			}
		})
	}
}
