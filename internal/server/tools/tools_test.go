package tools_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
	"github.com/jaredtrent/jellyfin-mcp/internal/server/prompts"
	"github.com/jaredtrent/jellyfin-mcp/internal/server/resources"
	"github.com/jaredtrent/jellyfin-mcp/internal/server/tools"
)

// TestMain runs the package's tests in UTC, so results that depend on the
// server's time zone do not depend on the machine running them. Tests about
// the zone set their own with inZone.
func TestMain(m *testing.M) {
	time.Local = time.UTC
	os.Exit(m.Run())
}

func TestBuildToolFilter_AllToolsets(t *testing.T) {
	enabled := tools.BuildToolFilter("", false)
	// With no filters, all tools should be enabled
	if !enabled("jellyfin_search", tools.AnnotReadOnly) {
		t.Error("expected jellyfin_search to be enabled with no filters")
	}
	if !enabled("jellyfin_metadata", tools.AnnotWriteOp) {
		t.Error("expected jellyfin_metadata to be enabled with no filters")
	}
}

func TestBuildToolFilter_SpecificToolset(t *testing.T) {
	enabled := tools.BuildToolFilter("find-media", false)
	if !enabled("jellyfin_search", tools.AnnotReadOnly) {
		t.Error("expected jellyfin_search to be enabled in find-media toolset")
	}
	if !enabled("jellyfin_libraries", tools.AnnotReadOnly) {
		t.Error("expected jellyfin_libraries to be enabled in find-media toolset")
	}
	if !enabled("jellyfin_tv_shows", tools.AnnotReadOnly) {
		t.Error("expected jellyfin_tv_shows to be enabled in find-media toolset")
	}
	if !enabled("jellyfin_user_data", tools.AnnotReadOnly) {
		t.Error("expected RO projection of jellyfin_user_data to be enabled in find-media toolset")
	}
	if enabled("jellyfin_user_data", tools.AnnotWriteOp) {
		t.Error("expected write variant of jellyfin_user_data to be disabled in find-media toolset")
	}
	// A tool from a different toolset should be disabled
	if enabled("jellyfin_playback_stats", tools.AnnotReadOnly) {
		t.Error("expected jellyfin_playback_stats to be disabled when only find-media is enabled")
	}
}

func TestBuildToolFilter_MultipleToolsets(t *testing.T) {
	enabled := tools.BuildToolFilter("discovery,monitor-media", false)
	if !enabled("jellyfin_search", tools.AnnotReadOnly) {
		t.Error("expected jellyfin_search enabled via discovery alias")
	}
	if !enabled("jellyfin_playback_stats", tools.AnnotReadOnly) {
		t.Error("expected jellyfin_playback_stats enabled via monitor-media")
	}
	if enabled("jellyfin_user_data", tools.AnnotWriteOp) {
		t.Error("expected write variant of jellyfin_user_data disabled")
	}
	if enabled("jellyfin_server", tools.AnnotDestructive) {
		t.Error("expected jellyfin_server disabled")
	}
}

func TestBuildToolFilter_ReadOnly(t *testing.T) {
	enabled := tools.BuildToolFilter("", true)
	if !enabled("jellyfin_search", tools.AnnotReadOnly) {
		t.Error("expected read-only tool to be enabled in read-only mode")
	}
	if enabled("jellyfin_metadata", tools.AnnotDestructiveOpenWorld) {
		t.Error("expected write-annotated tool to be disabled by raw filter unless registered with read-only annotations")
	}
	if !enabled("jellyfin_metadata", tools.AnnotReadOnlyOpenWorld) {
		t.Error("expected read-only variant of mixed tool to be enabled in read-only mode")
	}
	if enabled("jellyfin_playback", tools.AnnotWriteOp) {
		t.Error("expected pure write tool to be disabled in read-only mode")
	}
}

func TestBuildToolFilter_NilAnnotations(t *testing.T) {
	enabled := tools.BuildToolFilter("", false)
	// Tools with nil annotations should be enabled when no filter is active
	if !enabled("some_tool", nil) {
		t.Error("expected tool with nil annotations to be enabled with no filters")
	}

	enabledReadOnly := tools.BuildToolFilter("", true)
	// Tools with nil annotations are not read-only, so should be disabled
	if enabledReadOnly("some_tool", nil) {
		t.Error("expected tool with nil annotations to be disabled in read-only mode")
	}
}

func TestRegisterTools_AllRegistered(t *testing.T) {
	mc := &mockClient{}
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil)
	filter := tools.BuildToolFilter("", false)
	tools.RegisterTools(srv, mc, filter)

	// Connect and list tools
	ct, st := newTransports()
	_, err := srv.Connect(t.Context(), st, nil)
	if err != nil {
		t.Fatal("server connect:", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1"}, nil)
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal("client connect:", err)
	}
	defer func() { _ = cs.Close() }()

	result, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal("ListTools:", err)
	}

	// Count unique expected tools across ToolsetMap (25 total)
	uniqueTools := make(map[string]bool)
	for _, toolNames := range tools.ToolsetMap {
		for _, name := range toolNames {
			uniqueTools[name] = true
		}
	}
	expectedCount := len(uniqueTools)
	if expectedCount != 25 {
		t.Errorf("ToolsetMap has %d unique tools, want 25", expectedCount)
	}

	if len(result.Tools) != expectedCount {
		got := make([]string, len(result.Tools))
		for i, tool := range result.Tools {
			got[i] = tool.Name
		}
		t.Errorf("got %d tools, want %d. Tools: %v", len(result.Tools), expectedCount, got)
	}
}

// newTransports connects a client and a server in memory. Both read messages
// of up to jf.MaxMessageBytes, the limit the server applies in production.
func newTransports() (client, server mcp.Transport) {
	c, s := net.Pipe()
	return &mcp.IOTransport{Reader: c, Writer: c, MaxLineLength: jf.MaxMessageBytes},
		&mcp.IOTransport{Reader: s, Writer: s, MaxLineLength: jf.MaxMessageBytes}
}

// newTestSession registers the tools against mc and returns a connected
// client session, so successive calls reach the same server and handlers.
func newTestSession(t *testing.T, mc *mockClient, toolsets string) *mcp.ClientSession {
	t.Helper()
	return newClientSession(t, mc, toolsets, nil, nil)
}

// newClientSession is newTestSession for a client with the given options,
// such as the capabilities it declares or the protocol version it asks for.
func newClientSession(t *testing.T, mc *mockClient, toolsets string, opts *mcp.ClientOptions, sessOpts *mcp.ClientSessionOptions) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil)
	tools.RegisterTools(srv, mc, tools.WithoutDestructive(tools.BuildToolFilter(toolsets, false), mc.disableDestructive))
	srv.AddReceivingMiddleware(tools.DestructivePolicy(mc.disableDestructive), tools.ConfirmationNote())

	ct, st := newTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal("server connect:", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1"}, opts)
	cs, err := client.Connect(t.Context(), ct, sessOpts)
	if err != nil {
		t.Fatal("client connect:", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// newFullSession registers resources, prompts, and every tool against mc, as
// the server does at startup, and returns a connected client session.
func newFullSession(t *testing.T, mc *mockClient) *mcp.ClientSession {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "test", Version: "0.1"}, nil)
	resources.RegisterResources(srv, mc, nil)
	prompts.RegisterPrompts(srv, mc, nil, nil)
	tools.RegisterTools(srv, mc, tools.BuildToolFilter("", false))

	ct, st := newTransports()
	if _, err := srv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal("server connect:", err)
	}

	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0.1"}, nil)
	cs, err := client.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal("client connect:", err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

// callTool is a test helper that registers tools, connects client/server,
// and calls a specific tool with the given arguments.
func callTool(t *testing.T, mc *mockClient, toolsets string, toolName string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	cs := newTestSession(t, mc, toolsets)
	result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      toolName,
		Arguments: args,
	})
	if err != nil {
		t.Fatalf("CallTool(%s): %v", toolName, err)
	}
	return result
}

// resultText extracts text content from a CallToolResult.
func resultText(t *testing.T, result *mcp.CallToolResult) string {
	t.Helper()
	if len(result.Content) == 0 {
		t.Fatal("no content in result")
	}
	tc, ok := result.Content[0].(*mcp.TextContent)
	if !ok {
		t.Fatalf("expected TextContent, got %T", result.Content[0])
	}
	return tc.Text
}

// structured is a successful result's structured content decoded into T,
// the output struct of the tool that produced it. It fails the test on an
// error result, so a caller reads facts from the struct and never from the
// result's text.
func structured[T any](t *testing.T, result *mcp.CallToolResult) T {
	t.Helper()
	if result.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, result))
	}
	if result.StructuredContent == nil {
		t.Fatal("result has no structured content")
	}
	var out T
	if err := jsonInto(result.StructuredContent, &out); err != nil {
		t.Fatalf("decoding structured output: %v", err)
	}
	return out
}

// hasNote reports whether one of a result's notes contains substr.
func hasNote(notes []string, substr string) bool {
	for _, n := range notes {
		if strings.Contains(n, substr) {
			return true
		}
	}
	return false
}

// Destructive actions confirm through the confirmation gate, which asks the
// user when the call leaves confirm unset. No tool text may tell the model to
// set confirm=true up front, and every confirm input says to leave it unset.
func TestToolTextsLeaveConfirmationToTheGate(t *testing.T) {
	cs := newTestSession(t, &mockClient{}, "")
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		b, err := json.Marshal(tool)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "confirm=true") {
			t.Errorf("%s tells the model to set confirm=true: %s", tool.Name, b)
		}
		var schema struct {
			Properties map[string]struct{ Description string }
		}
		b, _ = json.Marshal(tool.InputSchema)
		if err := json.Unmarshal(b, &schema); err != nil {
			t.Fatal(err)
		}
		if c, ok := schema.Properties["confirm"]; ok && !strings.HasPrefix(c.Description, "Leave unset so the user is asked to confirm") {
			t.Errorf("%s confirm description = %q", tool.Name, c.Description)
		}
	}
}

// Every tool's name, description, and input schema are sent on every session,
// so no single tool may grow into a multi-kilobyte manual by repeating rules
// across its description and sibling properties.
func TestToolInputContextBudget(t *testing.T) {
	const maxPerToolBytes = 3500
	cs := newTestSession(t, &mockClient{}, "")
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		b, err := json.Marshal(struct {
			Name        string `json:"name"`
			Title       string `json:"title,omitempty"`
			Description string `json:"description,omitempty"`
			InputSchema any    `json:"inputSchema"`
		}{
			Name:        tool.Name,
			Title:       tool.Title,
			Description: tool.Description,
			InputSchema: tool.InputSchema,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(b) > maxPerToolBytes {
			t.Errorf("%s input definition is %d bytes (max %d); deduplicate cross-field rules or move post-call caveats to runtime Notes", tool.Name, len(b), maxPerToolBytes)
		}
	}
}

// Every write tool explicitly sets DestructiveHint and OpenWorldHint, and
// tools containing DestructiveGate actions declare DestructiveHint=true.
func TestToolAnnotationsExplicitAndConsistent(t *testing.T) {
	cs := newTestSession(t, &mockClient{}, "")
	res, err := cs.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	wantDestructive := map[string]bool{
		"jellyfin_user_data":        true,
		"jellyfin_playlists":        true,
		"jellyfin_collections":      true,
		"jellyfin_users":            true,
		"jellyfin_library_manage":   true,
		"jellyfin_plugins":          true,
		"jellyfin_server":           true,
		"jellyfin_devices":          true,
		"jellyfin_live_tv":          true,
		"jellyfin_metadata":         true,
		"jellyfin_subtitles_lyrics": true,
		"jellyfin_images":           true,
	}
	wantOpenWorld := map[string]bool{
		"jellyfin_library_manage":   true,
		"jellyfin_plugins":          true,
		"jellyfin_metadata":         true,
		"jellyfin_subtitles_lyrics": true,
		"jellyfin_images":           true,
	}
	for _, tool := range res.Tools {
		ann := tool.Annotations
		if ann == nil {
			t.Fatalf("%s has nil Annotations", tool.Name)
		}
		if ann.OpenWorldHint == nil {
			t.Errorf("%s leaves OpenWorldHint unset", tool.Name)
		} else if *ann.OpenWorldHint != wantOpenWorld[tool.Name] {
			t.Errorf("%s OpenWorldHint = %v, want %v", tool.Name, *ann.OpenWorldHint, wantOpenWorld[tool.Name])
		}
		if ann.DestructiveHint == nil {
			t.Errorf("%s has nil DestructiveHint (MCP defaults nil to true)", tool.Name)
		} else if *ann.DestructiveHint != wantDestructive[tool.Name] {
			t.Errorf("%s DestructiveHint = %v, want %v", tool.Name, *ann.DestructiveHint, wantDestructive[tool.Name])
		}
	}

	// Curate mode (manage-media) keeps OpenWorldHint=true on jellyfin_library_manage,
	// whereas read-only mode (monitor-server) sets OpenWorldHint=false.
	curateCS := newTestSession(t, &mockClient{}, "manage-media")
	curateList, err := curateCS.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range curateList.Tools {
		if tl.Name == "jellyfin_library_manage" {
			if tl.Annotations == nil || tl.Annotations.OpenWorldHint == nil || !*tl.Annotations.OpenWorldHint {
				t.Errorf("curate jellyfin_library_manage OpenWorldHint = %+v, want true", tl.Annotations)
			}
		}
	}
	roCS := newTestSession(t, &mockClient{}, "monitor-server")
	roList, err := roCS.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range roList.Tools {
		if tl.Name == "jellyfin_library_manage" {
			if tl.Annotations == nil || tl.Annotations.OpenWorldHint == nil || *tl.Annotations.OpenWorldHint {
				t.Errorf("read-only jellyfin_library_manage OpenWorldHint = %+v, want false", tl.Annotations)
			}
		}
	}

	// Under --disable-destructive, every registered tool downgrades DestructiveHint to false.
	safeCS := newTestSession(t, &mockClient{disableDestructive: true}, "")
	safeList, err := safeCS.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range safeList.Tools {
		if tl.Annotations == nil || tl.Annotations.DestructiveHint == nil || *tl.Annotations.DestructiveHint {
			t.Errorf("--disable-destructive %s DestructiveHint = %+v, want false", tl.Name, tl.Annotations)
		}
		if tl.Annotations != nil && tl.Annotations.OpenWorldHint != nil && *tl.Annotations.OpenWorldHint != wantOpenWorld[tl.Name] {
			t.Errorf("--disable-destructive %s OpenWorldHint = %v, want %v", tl.Name, *tl.Annotations.OpenWorldHint, wantOpenWorld[tl.Name])
		}
	}
}

func TestToolInputSchemas_RejectStringifiedOrMistypedFreeformFields(t *testing.T) {
	httpCalls := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			httpCalls++
			return nil
		},
		postNoContentFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			httpCalls++
			return nil
		},
	}
	cs := newTestSession(t, mc, "")

	badCalls := []struct {
		tool string
		args map[string]any
	}{
		{"jellyfin_server", map[string]any{"action": "update_config_section", "key": "branding", "config": `{"LoginDisclaimer":"Notice"}`}},
		{"jellyfin_server", map[string]any{"action": "set_task_triggers", "task_id": "t1", "triggers": `[{"Type":"DailyTrigger"}]`}},
		{"jellyfin_server", map[string]any{"action": "set_task_triggers", "task_id": "t1", "triggers": []any{"DailyTrigger"}}},
		{"jellyfin_users", map[string]any{"action": "update_config", "user_id": "u1", "config": `{"AudioLanguagePreference":"eng"}`}},
		{"jellyfin_library_manage", map[string]any{"action": "update_options", "folder_name": "Movies", "library_options": `{"EnableRealtimeMonitor":true}`}},
		{"jellyfin_plugins", map[string]any{"action": "update_config", "plugin_id": "p1", "config": `{"AutoSkip":true}`}},
		{"jellyfin_plugins", map[string]any{"action": "set_repos", "repos": `[{"Name":"Example"}]`}},
		{"jellyfin_plugins", map[string]any{"action": "set_repos", "repos": []any{"https://example.invalid/manifest.json"}}},
	}

	for _, tc := range badCalls {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if err == nil && (res == nil || !res.IsError) {
			t.Errorf("%s(%v): expected schema validation error, got success", tc.tool, tc.args)
		}
	}
	if httpCalls != 0 {
		t.Errorf("httpCalls = %d, want 0 (schema validation must reject before Jellyfin calls)", httpCalls)
	}
}

func TestWriteTools_ReportOutcomeUnknownBeforeRetrying(t *testing.T) {
	const (
		itemID = "00000000000000000000000000000001"
		colID  = "00000000000000000000000000000002"
		userID = "00000000000000000000000000000003"
		pngB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNk+A8AAQUBAScY42YAAAAASUVORK5CYII="
		srtB64 = "MQ0KMDA6MDA6MDEsMDAwIC0tPiAwMDowMDowMywwMDANCkxpbmUgQQ0K"
	)

	var writeErr error = &jf.APIError{StatusCode: http.StatusGatewayTimeout, Body: "gateway timeout"}
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{{"Id": userID, "Name": "reader", "Configuration": map[string]any{}, "Policy": map[string]any{}}}, dest)
			case "/Sessions":
				return jsonInto([]map[string]any{{"Id": "sess-1", "DeviceName": "Living Room TV", "Client": "Jellyfin TV", "Capabilities": map[string]any{"SupportsMediaControl": true}}}, dest)
			case "/Items/" + itemID:
				return jsonInto(map[string]any{"Id": itemID, "Name": "Signal Harbor", "Type": "Movie", "MediaStreams": []map[string]any{}}, dest)
			case "/Items/00000000000000000000000000000009":
				return jsonInto(map[string]any{"Id": "00000000000000000000000000000009", "Name": "Harbor Hymn", "Type": "Audio", "HasLyrics": false, "MediaStreams": []map[string]any{}}, dest)
			case "/Items/" + colID:
				return jsonInto(map[string]any{"Id": colID, "Name": "Weekend Picks", "Type": "BoxSet"}, dest)
			case "/Items":
				if params.Get("IncludeItemTypes") == "BoxSet" {
					return jsonInto(map[string]any{"Items": []map[string]any{{"Id": colID, "Name": "Weekend Picks", "Type": "BoxSet"}}, "TotalRecordCount": 1}, dest)
				}
				if params.Get("Ids") != "" {
					return jsonInto(map[string]any{"Items": []map[string]any{{"Id": itemID, "Name": "Signal Harbor", "Type": "Movie"}}, "TotalRecordCount": 1}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
			case "/Items/" + itemID + "/Images":
				return jsonInto([]map[string]any{}, dest)
			case "/Items/" + itemID + "/RemoteSearch/Subtitles/en":
				return jsonInto([]map[string]any{{"Id": "sub-1", "Name": "Signal.Harbor.en.srt", "ProviderName": "ExampleSubs"}}, dest)
			case "/LiveTv/Timers/Defaults":
				return jsonInto(map[string]any{"ProgramId": "prog-1", "Name": "Evening News"}, dest)
			case "/Devices/Info":
				return jsonInto(map[string]any{"Id": "dev-1", "Name": "Stream Box", "AppName": "Jellyfin TV", "LastUserName": "reader"}, dest)
			case "/Auth/Keys":
				return jsonInto(map[string]any{"Items": []map[string]any{{"AccessToken": "0123456789abcdef0123456789ab0001", "AppName": "Sample Integration"}}}, dest)
			}
			return nil
		},
		postFunc: func(_ context.Context, _ string, _ url.Values, _ any, _ any) error {
			return writeErr
		},
		postNoContentFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			return writeErr
		},
		postRawFunc: func(_ context.Context, _ string, _ url.Values, _ io.Reader, _ int64, _ string) error {
			return writeErr
		},
		delFunc: func(_ context.Context, _ string, _ url.Values) error {
			return writeErr
		},
	}

	cs := newTestSession(t, mc, "")
	call := func(tool string, args map[string]any, gated bool) string {
		t.Helper()
		if gated {
			preview, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
			if err != nil || preview.IsError {
				t.Fatalf("%s preview failed: err=%v text=%v", tool, err, preview)
			}
			confirmed := make(map[string]any, len(args)+1)
			for k, v := range args {
				confirmed[k] = v
			}
			confirmed["confirm"] = true
			args = confirmed
		}
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s call error: %v", tool, err)
		}
		if !res.IsError {
			t.Fatalf("%s expected IsError=true, got text=%s", tool, resultText(t, res))
		}
		return resultText(t, res)
	}

	cases := []struct {
		name     string
		tool     string
		args     map[string]any
		gated    bool
		wantHint string
	}{
		{"users.create", "jellyfin_users", map[string]any{"action": "create", "username": "guest_reader"}, false, "Check 'list'"},
		{"users.delete", "jellyfin_users", map[string]any{"action": "delete", "user_id": userID}, true, "Check 'list'"},
		{"library_manage.add_folder", "jellyfin_library_manage", map[string]any{"action": "add_folder", "folder_name": "Test Archive"}, false, "Check 'list_folders'"},
		{"playback.PlayNow", "jellyfin_playback", map[string]any{"action": "PlayNow", "session_id": "sess-1", "item_ids": []string{itemID}}, false, "jellyfin_sessions list"},
		{"collections.create", "jellyfin_collections", map[string]any{"action": "create", "name": "Sunday Picks"}, false, "jellyfin_browse"},
		{"collections.add_items", "jellyfin_collections", map[string]any{"action": "add_items", "collection_id": colID, "item_ids": []string{itemID}}, false, "jellyfin_browse"},
		{"metadata.update", "jellyfin_metadata", map[string]any{"action": "update", "item_id": itemID, "tags": []string{"Archive"}}, true, "jellyfin_get_item"},
		{"metadata.batch_update", "jellyfin_metadata", map[string]any{"action": "batch_update", "item_ids": []string{itemID}, "tags": []string{"Archive"}, "dry_run": false}, true, "jellyfin_get_item"},
		{"subtitles.upload_subtitle", "jellyfin_subtitles_lyrics", map[string]any{"action": "upload_subtitle", "item_id": itemID, "subtitle_format": "srt", "subtitle_data": srtB64}, false, "jellyfin_get_item"},
		{"subtitles.download_subtitle", "jellyfin_subtitles_lyrics", map[string]any{"action": "download_subtitle", "item_id": itemID, "subtitle_id": "sub-1"}, false, "jellyfin_get_item"},
		{"subtitles.upload_lyrics", "jellyfin_subtitles_lyrics", map[string]any{"action": "upload_lyrics", "item_id": "00000000000000000000000000000009", "file_name": "Harbor Hymn.lrc", "lyric_data": "[00:01.00] Line A"}, false, "Check 'get_lyrics'"},
		{"subtitles.batch_download", "jellyfin_subtitles_lyrics", map[string]any{"action": "batch_download_subtitles", "item_ids": []string{itemID}, "language": "en"}, true, "jellyfin_get_item"},
		{"images.upload", "jellyfin_images", map[string]any{"action": "upload", "item_id": itemID, "image_type": "Primary", "image_data": pngB64}, false, "Check 'list'"},
		{"live_tv.create_timer", "jellyfin_live_tv", map[string]any{"action": "create_timer", "program_id": "prog-1"}, false, "Check 'timers'"},
		{"devices.rename", "jellyfin_devices", map[string]any{"action": "rename", "device_id": "dev-1", "new_name": "Living Room Box"}, true, "Check action='get'"},
		{"devices.delete", "jellyfin_devices", map[string]any{"action": "delete", "device_id": "dev-1"}, true, "Check action='list'"},
		{"devices.create_api_key", "jellyfin_devices", map[string]any{"action": "create_api_key", "app_name": "New Integration"}, true, "Check 'api_keys'"},
		{"devices.revoke_api_key", "jellyfin_devices", map[string]any{"action": "revoke_api_key", "app_name": "Sample Integration"}, true, "Check 'api_keys'"},
	}

	for _, tc := range cases {
		text := call(tc.tool, tc.args, tc.gated)
		if !strings.Contains(strings.ToLower(text), "unknown") || !strings.Contains(text, "Jellyfin may have applied or may still apply") {
			t.Errorf("%s: missing unknown-outcome warning in %q", tc.name, text)
		}
		if !strings.Contains(text, tc.wantHint) || !strings.Contains(text, "before retrying") {
			t.Errorf("%s: missing %q / before retrying in %q", tc.name, tc.wantHint, text)
		}
	}

	// Non-ambiguous 500 responses must keep normal error reporting without unknown-outcome text.
	writeErr = &jf.APIError{StatusCode: http.StatusInternalServerError, Body: "disk full"}
	definite := call("jellyfin_users", map[string]any{"action": "create", "username": "guest_reader"}, false)
	if strings.Contains(definite, "outcome is unknown") {
		t.Errorf("500 failure must not claim outcome is unknown: %q", definite)
	}
}

func TestCrossCutting_ActionCatalogsNarrowedProjectionsAndErrorConsistency(t *testing.T) {
	// 1. Single-source action catalogs match full and RO schemas across all 21 multi-action tools.
	if got := len(tools.MultiActionCatalogs); got != 21 {
		t.Fatalf("len(MultiActionCatalogs) = %d, want 21", got)
	}
	fullCS := newTestSession(t, &mockClient{}, "")
	fullList, err := fullCS.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	fullByName := make(map[string]*mcp.Tool, len(fullList.Tools))
	for _, tl := range fullList.Tools {
		fullByName[tl.Name] = tl
	}
	for _, name := range tools.SortedMultiActionToolNames() {
		cat := tools.MultiActionCatalogs[name]
		tl := fullByName[name]
		if tl == nil {
			t.Fatalf("missing tool %s in full registration", name)
		}
		b, _ := json.Marshal(tl.InputSchema)
		var schema struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(b, &schema); err != nil {
			t.Fatal(err)
		}
		gotEnum := schema.Properties["action"].Enum
		if len(gotEnum) == 0 || len(gotEnum) != len(cat.Names()) {
			t.Errorf("%s full action enum = %v, want %v", name, gotEnum, cat.Names())
		}
		for i, want := range cat.Names() {
			if i < len(gotEnum) && gotEnum[i] != want {
				t.Errorf("%s action enum[%d] = %q, want %q", name, i, gotEnum[i], want)
			}
		}
		invTxt := resultText(t, cat.InvalidActionErr("__bogus__"))
		for _, act := range cat.Names() {
			if !strings.Contains(invTxt, act) {
				t.Errorf("%s InvalidActionErr missing action %q in %q", name, act, invTxt)
			}
		}
	}

	// 2. Narrowed RO projections set ReadOnlyHint=true, DestructiveHint=false,
	// match cat.ReadOnlyNames(), and name the owning write toolset in narrowed descriptions.
	roSrv := mcp.NewServer(&mcp.Implementation{Name: "test-ro", Version: "0.1"}, nil)
	tools.RegisterTools(roSrv, &mockClient{}, tools.BuildToolFilter("", true))
	ct, st := newTransports()
	if _, err := roSrv.Connect(t.Context(), st, nil); err != nil {
		t.Fatal(err)
	}
	roClient := mcp.NewClient(&mcp.Implementation{Name: "ro-client", Version: "0.1"}, nil)
	roCS, err := roClient.Connect(t.Context(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = roCS.Close() }()
	roList, err := roCS.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range roList.Tools {
		if tl.Annotations == nil || !tl.Annotations.ReadOnlyHint || tl.Annotations.DestructiveHint == nil || *tl.Annotations.DestructiveHint {
			t.Errorf("RO tool %s annotations = %+v, want ReadOnlyHint=true DestructiveHint=false", tl.Name, tl.Annotations)
		}
		cat, isMulti := tools.MultiActionCatalogs[tl.Name]
		if !isMulti {
			continue
		}
		b, _ := json.Marshal(tl.InputSchema)
		var schema struct {
			Properties map[string]struct {
				Enum []string `json:"enum"`
			} `json:"properties"`
		}
		_ = json.Unmarshal(b, &schema)
		wantRO := cat.ReadOnlyNames()
		if len(schema.Properties["action"].Enum) != len(wantRO) {
			t.Errorf("RO %s action enum = %v, want %v", tl.Name, schema.Properties["action"].Enum, wantRO)
		}
		if wt := cat.WriteToolset(); wt != "" && !strings.Contains(tl.Description, "toolset") {
			t.Errorf("RO %s description does not name write toolset (%s): %s", tl.Name, wt, tl.Description)
		}
	}

	// 3. Uniform "Jellyfin API error:" prefix and 403 administrator hint across tools.
	err403Client := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			return &jf.APIError{StatusCode: http.StatusForbidden, Body: "Forbidden"}
		},
		postNoContentFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			return &jf.APIError{StatusCode: http.StatusInternalServerError, Body: "boom"}
		},
	}
	errCS := newTestSession(t, err403Client, "")
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"jellyfin_server", map[string]any{"action": "get_config"}},
		{"jellyfin_server", map[string]any{"action": "list_backups"}},
		{"jellyfin_server", map[string]any{"action": "list_tasks"}},
		{"jellyfin_system_info", map[string]any{"action": "ping"}},
		{"jellyfin_playlists", map[string]any{"action": "list"}},
	} {
		res, callErr := errCS.CallTool(t.Context(), &mcp.CallToolParams{Name: tc.tool, Arguments: tc.args})
		if callErr != nil || !res.IsError {
			t.Fatalf("%s(%v) expected IsError, got err=%v res=%v", tc.tool, tc.args, callErr, res)
		}
		txt := resultText(t, res)
		if !strings.HasPrefix(txt, "Jellyfin API error:") {
			t.Errorf("%s(%v) error = %q, want uniform 'Jellyfin API error:' prefix", tc.tool, tc.args, txt)
		}
	}
	backupsRes, _ := errCS.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_server", Arguments: map[string]any{"action": "list_backups"}})
	if txt := resultText(t, backupsRes); !strings.Contains(txt, "administrator API key") {
		t.Errorf("403 error missing administrator API key hint: %q", txt)
	}

	// 4. Scoped connections omit unqualified references to absent tools in error hints.
	monMediaCS := newTestSession(t, &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Users" {
				return jsonInto([]map[string]any{{"Id": "00000000000000000000000000000001", "Name": "ReaderA"}}, dest)
			}
			return nil
		},
	}, "monitor-media")
	for _, badArgs := range []map[string]any{
		{"action": "played_status", "item_id": "Film", "user_id": "ReaderA"},
		{"action": "most_played", "user_id": "ReaderA"},
		{"action": "unwatched_by_all", "user_id": "ReaderA"},
		{"action": "playback_history", "user_id": "NonexistentUser"},
	} {
		res, _ := monMediaCS.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_playback_stats", Arguments: badArgs})
		txt := resultText(t, res)
		for _, absent := range []string{"jellyfin_users", "jellyfin_user_data", "jellyfin_browse", "jellyfin_analytics"} {
			if strings.Contains(txt, absent) {
				t.Errorf("monitor-media jellyfin_playback_stats(%v) leaked unloaded tool %s in %q", badArgs, absent, txt)
			}
		}
	}

	// 5. jellyfin_music past-end start_index on empty library keeps total_count=0.
	emptyMusicCS := newTestSession(t, &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}, "find-media")
	mRes, mErr := emptyMusicCS.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "jellyfin_music",
		Arguments: map[string]any{"action": "artists", "start_index": 50},
	})
	if mErr != nil || mRes.IsError {
		t.Fatalf("jellyfin_music empty start_index=50 failed: err=%v res=%v", mErr, mRes)
	}
	mOut := structured[jf.MusicOutput](t, mRes)
	if mOut.TotalCount == nil || *mOut.TotalCount != 0 {
		t.Errorf("empty music start_index=50 total_count = %v, want 0", mOut.TotalCount)
	}
}
