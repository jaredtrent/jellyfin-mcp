package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// libraryManagePosts records every PostNoContent request and fails the test
// on any Get or Del, so a test sees exactly the requests a tool sends.
func libraryManagePosts(t *testing.T, posts *[]postCall) *mockClient {
	t.Helper()
	return &mockClient{
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, reqBody any) error {
			*posts = append(*posts, postCall{endpoint: endpoint, params: maps.Clone(params), body: reqBody})
			return nil
		},
		getFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
			t.Errorf("unexpected GET %s", endpoint)
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			t.Errorf("unexpected DELETE %s", endpoint)
			return nil
		},
	}
}

// bodyShape returns v as it is encoded on the wire, decoded into generic JSON
// values so request bodies compare by shape rather than by Go type.
func bodyShape(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

func TestLibraryManage_AddFolder_PathInLibraryOptions(t *testing.T) {
	var posts []postCall
	mc := libraryManagePosts(t, &posts)

	result := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action":          "add_folder",
		"folder_name":     "Library A",
		"collection_type": "movies",
		"path":            "/media/library-a",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if len(posts) != 1 {
		t.Fatalf("got %d POST requests, want 1", len(posts))
	}
	got := posts[0]
	if got.endpoint != "/Library/VirtualFolders" {
		t.Errorf("endpoint = %q, want /Library/VirtualFolders", got.endpoint)
	}
	wantParams := url.Values{
		"name":           {"Library A"},
		"collectionType": {"movies"},
		"refreshLibrary": {"true"},
	}
	if !reflect.DeepEqual(got.params, wantParams) {
		t.Errorf("params = %v, want %v", got.params, wantParams)
	}
	wantBody := bodyShape(t, map[string]any{
		"LibraryOptions": map[string]any{
			"PathInfos": []any{map[string]any{"Path": "/media/library-a"}},
		},
	})
	if gotBody := bodyShape(t, got.body); !reflect.DeepEqual(gotBody, wantBody) {
		t.Errorf("body = %v, want %v", gotBody, wantBody)
	}
	if !strings.Contains(text, "scan was requested") {
		t.Errorf("expected the result to report the scan, got: %s", text)
	}
}

func TestLibraryManage_AddFolder_WithoutPathSendsNoOptionsOrScan(t *testing.T) {
	var posts []postCall
	mc := libraryManagePosts(t, &posts)

	result := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action":      "add_folder",
		"folder_name": "Library A",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if len(posts) != 1 {
		t.Fatalf("got %d POST requests, want 1", len(posts))
	}
	wantParams := url.Values{"name": {"Library A"}}
	if !reflect.DeepEqual(posts[0].params, wantParams) {
		t.Errorf("params = %v, want %v", posts[0].params, wantParams)
	}
	if gotBody := bodyShape(t, posts[0].body); !reflect.DeepEqual(gotBody, map[string]any{}) {
		t.Errorf("body = %v, want an empty object", gotBody)
	}
	if !strings.Contains(text, "add_path") {
		t.Errorf("expected the result to point at add_path, got: %s", text)
	}
}

func TestLibraryManage_AddFolder_TrimsName(t *testing.T) {
	var posts []postCall
	mc := libraryManagePosts(t, &posts)

	result := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action":      "add_folder",
		"folder_name": "  Library A\t",
	})

	if result.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, result))
	}
	if len(posts) != 1 {
		t.Fatalf("got %d POST requests, want 1", len(posts))
	}
	if got := posts[0].params.Get("name"); got != "Library A" {
		t.Errorf("name = %q, want %q", got, "Library A")
	}
}

func TestLibraryManage_AddFolder_RejectsBlankName(t *testing.T) {
	var posts []postCall
	mc := libraryManagePosts(t, &posts)

	result := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action":      "add_folder",
		"folder_name": "   ",
		"path":        "/media/library-a",
	})

	if !result.IsError {
		t.Fatalf("expected an error for a blank name, got: %s", resultText(t, result))
	}
	if len(posts) != 0 {
		t.Errorf("got %d POST requests, want none", len(posts))
	}
}

// refresh_item asks Jellyfin to run its metadata and image providers; without
// a refresh mode the server would only rescan the file. Overwriting existing
// metadata or images asks for confirmation first.
func TestLibraryManage_RefreshItemSendsRefreshModes(t *testing.T) {
	var got url.Values
	posts := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Items/item-1" {
				return jsonInto(map[string]any{"Name": "TV Shows", "Type": "CollectionFolder", "IsFolder": true}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, _ any) error {
			if endpoint != "/Items/item-1/Refresh" {
				t.Errorf("POST %s", endpoint)
			}
			posts++
			got = params
			return nil
		},
	}
	callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "refresh_item", "item_id": "item-1"})
	for key, want := range map[string]string{"MetadataRefreshMode": "FullRefresh", "ImageRefreshMode": "FullRefresh", "ReplaceAllMetadata": "", "ReplaceAllImages": ""} {
		if got.Get(key) != want {
			t.Errorf("%s = %q, want %q", key, got.Get(key), want)
		}
	}

	unconfirmed := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "refresh_item", "item_id": "item-1", "replace_all_metadata": true})
	if text := resultText(t, unconfirmed); !strings.Contains(text, "CONFIRMATION REQUIRED") || !strings.Contains(text, "library 'TV Shows' and every item in it") || !strings.Contains(text, "including custom edits") {
		t.Errorf("expected scope and custom-edits warning, got: %s", text)
	}
	if posts != 1 {
		t.Fatalf("posts = %d, want no POST before confirmation", posts)
	}

	imgUnconfirmed := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "refresh_item", "item_id": "item-1", "replace_all_images": true})
	if text := resultText(t, imgUnconfirmed); !strings.Contains(text, "CONFIRMATION REQUIRED") || !strings.Contains(text, "all existing images") {
		t.Errorf("expected image-overwrite warning, got: %s", text)
	}

	callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "refresh_item", "item_id": "item-1", "replace_all_metadata": true, "confirm": true})
	if got.Get("ReplaceAllMetadata") != "true" || got.Get("MetadataRefreshMode") != "FullRefresh" {
		t.Errorf("replace: %v", got)
	}
}

func TestLibraryManage_ScanAllLibraries(t *testing.T) {
	var posts []postCall
	result := callTool(t, libraryManagePosts(t, &posts), "", "jellyfin_library_manage", map[string]any{"action": "scan"})
	if len(posts) != 1 || posts[0].endpoint != "/Library/Refresh" || len(posts[0].params) != 0 {
		t.Fatalf("posts = %+v, want one POST /Library/Refresh without parameters", posts)
	}
	if text := resultText(t, result); !strings.Contains(text, "Library scan started") {
		t.Errorf("got %s", text)
	}
}

// A scan by item_id sends what the dashboard's Scan Library sends, and the
// result says where Jellyfin lists a library's scan state, because it isn't a
// scheduled task.
func TestLibraryManage_ScanItemSendsDefaultModes(t *testing.T) {
	const itemGUID = "0123456789abcdef0123456789abcdef"
	var posts []postCall
	result := callTool(t, libraryManagePosts(t, &posts), "", "jellyfin_library_manage", map[string]any{"action": "scan", "item_id": itemGUID})
	if len(posts) != 1 {
		t.Fatalf("%d requests, want 1", len(posts))
	}
	if posts[0].endpoint != "/Items/"+itemGUID+"/Refresh" {
		t.Errorf("POST %s", posts[0].endpoint)
	}
	want := url.Values{"MetadataRefreshMode": {"Default"}, "ImageRefreshMode": {"Default"}}
	if !reflect.DeepEqual(posts[0].params, want) {
		t.Errorf("params = %v, want %v", posts[0].params, want)
	}
	if text := resultText(t, result); !strings.Contains(text, "Scan started") || !strings.Contains(text, "RefreshStatus") {
		t.Errorf("got %s", text)
	}
}

// The replace flags belong to refresh_item, and replace_all_metadata would make
// every provider run on every item even in a scan, so every scope of scan
// refuses them before it sends anything.
func TestLibraryManage_ScanRefusesReplaceFlags(t *testing.T) {
	for _, args := range []map[string]any{
		{"action": "scan", "replace_all_metadata": true},
		{"action": "scan", "item_id": "lib-1", "replace_all_metadata": true},
		{"action": "scan", "path": "/media/tv/Show A", "replace_all_images": true},
	} {
		var posts []postCall
		result := callTool(t, libraryManagePosts(t, &posts), "", "jellyfin_library_manage", args)
		if text := resultText(t, result); !result.IsError || !strings.Contains(text, "refresh_item") {
			t.Errorf("%v: got %s", args, text)
		}
		if len(posts) != 0 {
			t.Errorf("%v: %d requests for a refused scan", args, len(posts))
		}
	}
}

func TestLibraryManage_ScanRefusesItemAndPathTogether(t *testing.T) {
	var posts []postCall
	result := callTool(t, libraryManagePosts(t, &posts), "", "jellyfin_library_manage", map[string]any{"action": "scan", "item_id": "lib-1", "path": "/media/tv"})
	if text := resultText(t, result); !result.IsError || !strings.Contains(text, "either item_id or path") {
		t.Errorf("got %s", text)
	}
	if len(posts) != 0 {
		t.Errorf("%d requests for a refused scan", len(posts))
	}
}

// tvLibrary is one library, TV, with the given folders.
func tvLibrary(folders ...string) []map[string]any {
	return []map[string]any{{"Name": "TV", "ItemId": "lib-1", "Locations": folders}}
}

// scanPathClient serves libs and a server configuration whose library monitor
// delay is delay; a nil delay makes the configuration unreadable. It records
// every POST.
func scanPathClient(t *testing.T, posts *[]postCall, libs []map[string]any, delay *int) *mockClient {
	t.Helper()
	return &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Library/VirtualFolders":
				return jsonInto(libs, dest)
			case "/System/Configuration":
				if delay == nil {
					return errors.New("configuration unavailable")
				}
				return jsonInto(map[string]any{"ServerName": "Server A", "LibraryMonitorDelay": *delay}, dest)
			}
			t.Errorf("unexpected GET %s", endpoint)
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, reqBody any) error {
			*posts = append(*posts, postCall{endpoint: endpoint, params: maps.Clone(params), body: reqBody})
			return nil
		},
	}
}

// A path goes to Jellyfin's library monitor, which reads the nearest item at
// or above it once the server's delay runs out, so the result states the delay
// the server has.
func TestLibraryManage_ScanPathReportsThePath(t *testing.T) {
	path := "/media/tv/Show A/Season 01"
	for delay, want := range map[int]string{15: "delay of 15 seconds", 1: "delay of 1 second,"} {
		var posts []postCall
		result := callTool(t, scanPathClient(t, &posts, tvLibrary("/media/tv"), &delay), "", "jellyfin_library_manage", map[string]any{"action": "scan", "path": path})
		text := resultText(t, result)
		if result.IsError {
			t.Fatalf("unexpected error: %s", text)
		}
		if len(posts) != 1 {
			t.Fatalf("%d requests, want 1", len(posts))
		}
		if posts[0].endpoint != "/Library/Media/Updated" || len(posts[0].params) != 0 {
			t.Errorf("POST %s with %v, want /Library/Media/Updated without parameters", posts[0].endpoint, posts[0].params)
		}
		wantBody := bodyShape(t, map[string]any{"Updates": []any{map[string]any{"Path": path}}})
		if got := bodyShape(t, posts[0].body); !reflect.DeepEqual(got, wantBody) {
			t.Errorf("body = %v, want %v", got, wantBody)
		}
		for _, s := range []string{"TV library", want} {
			if !strings.Contains(text, s) {
				t.Errorf("result lacks %q: %s", s, text)
			}
		}
	}
}

func TestLibraryManage_ScanPathStatesTheDefaultDelayWhenTheConfigurationIsUnreadable(t *testing.T) {
	var posts []postCall
	result := callTool(t, scanPathClient(t, &posts, tvLibrary("/media/tv"), nil), "", "jellyfin_library_manage", map[string]any{"action": "scan", "path": "/media/tv/Show A"})
	text := resultText(t, result)
	if result.IsError || len(posts) != 1 {
		t.Fatalf("%d requests, result %s", len(posts), text)
	}
	if !strings.Contains(text, "60 seconds by default") {
		t.Errorf("got %s", text)
	}
}

func TestLibraryManage_ScanPathSendsNothingWhenTheLibrariesAreUnreadable(t *testing.T) {
	posts := 0
	mc := &mockClient{
		getFunc:           func(context.Context, string, url.Values, any) error { return errors.New("server unavailable") },
		postNoContentFunc: func(context.Context, string, url.Values, any) error { posts++; return nil },
	}
	result := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "scan", "path": "/media/tv/Show A"})
	if !result.IsError || posts != 0 {
		t.Errorf("%d requests, result %s", posts, resultText(t, result))
	}
}

// Jellyfin accepts any path, looks it up letter for letter, and ignores one
// that resolves to no item, so a path no library folder holds is refused
// before anything is sent, and the error names the folders that work.
func TestLibraryManage_ScanPathOutsideTheLibrariesIsRefused(t *testing.T) {
	delay := 15
	for _, c := range []struct {
		path    string
		folders []string
		want    string
	}{
		{"/downloads/tv/Show A", []string{"/media/tv"}, "'/media/tv' (TV)"},
		{"/media", []string{"/media/tv"}, "'/media/tv' (TV)"},
		{"/media/tv-archive/Show A", []string{"/media/tv"}, "'/media/tv' (TV)"},
		{"/media/tv2/Show A", []string{"/media/tv"}, "'/media/tv' (TV)"},
		{"/media/tv/../../etc/passwd", []string{"/media/tv"}, "'/media/tv' (TV)"},
		{"/media/tv/../movies/Film", []string{"/media/tv"}, "'/media/tv' (TV)"},
		{"/media/tv/../../../etc/shadow", []string{"/media/tv"}, "'/media/tv' (TV)"},
		{"/Media/TV/Show A", []string{"/media/tv"}, "same letter case"},
		{`\media\tv\Show A`, []string{"/media/tv"}, "'/media/tv' (TV)"},
		{`e:\media\tv\Show A`, []string{`D:\Media\TV`}, `'D:\Media\TV' (TV)`},
		{`C:\Media\Movies\..\..\Windows\System32`, []string{`C:\Media\Movies`}, `'C:\Media\Movies' (TV)`},
		{`C:\Media\Movies\..\Movies2\Film`, []string{`C:\Media\Movies`}, `'C:\Media\Movies' (TV)`},
		{`\\nas\media\TV\..\Movies\Film`, []string{`\\nas\media\TV`}, `'\\nas\media\TV' (TV)`},
		{`\\nas\media\..`, []string{`\\nas\media\TV`}, `'\\nas\media\TV' (TV)`},
		{"/media/tv/Show A", []string{""}, "isn't inside a library folder"},
		{"/media/tv/Show A", nil, "no library on the server has a folder"},
	} {
		var posts []postCall
		result := callTool(t, scanPathClient(t, &posts, tvLibrary(c.folders...), &delay), "", "jellyfin_library_manage", map[string]any{"action": "scan", "path": c.path})
		if text := resultText(t, result); !result.IsError || !strings.Contains(text, c.want) {
			t.Errorf("%s in %q: got %s", c.path, c.folders, text)
		}
		if len(posts) != 0 {
			t.Errorf("%s in %q: %d requests for a refused path", c.path, c.folders, len(posts))
		}
	}
}

// A Windows server stores paths with backslashes and reads either separator,
// so a path under a Windows folder is sent with backslashes. A folder can end
// in a separator, and a folder at the root holds every path.
func TestLibraryManage_ScanPathMatchesTheWayJellyfinDoes(t *testing.T) {
	delay := 15
	for _, c := range []struct{ folder, path, sent string }{
		{`D:\Media\TV`, `D:\Media\TV\Show A`, `D:\Media\TV\Show A`},
		{`D:\Media\TV`, "D:/Media/TV/Show A", `D:\Media\TV\Show A`},
		{`D:\Media\TV`, `d:\media\tv\Show A`, `D:\Media\TV\Show A`},
		{`C:\Media\Movies`, `c:\Media\Movies\Film`, `C:\Media\Movies\Film`},
		{`C:\Media\Movies`, `c:/media/movies/sub/../Film`, `C:\Media\Movies\Film`},
		{`C:\`, `c:\Media\Film`, `C:\Media\Film`},
		{`D:\Media\TV\`, `D:\Media\TV`, `D:\Media\TV`},
		{`\\nas\media\TV`, `\\nas\media\TV\Show A`, `\\nas\media\TV\Show A`},
		{`\\nas\media\TV`, `\\NAS\MEDIA\tv\Show A`, `\\nas\media\TV\Show A`},
		{"/media/tv/", "/media/tv", "/media/tv"},
		{"/media/tv", "/media/tv/./Show A//Season 1", "/media/tv/Show A/Season 1"},
		{"/media/tv", "/media/tv/sub/../Show A", "/media/tv/Show A"},
		{"/", "/media/tv/Show A", "/media/tv/Show A"},
	} {
		var posts []postCall
		result := callTool(t, scanPathClient(t, &posts, tvLibrary(c.folder), &delay), "", "jellyfin_library_manage", map[string]any{"action": "scan", "path": c.path})
		if result.IsError || len(posts) != 1 {
			t.Errorf("%q in %q: %d requests, result %s", c.path, c.folder, len(posts), resultText(t, result))
			continue
		}
		want := bodyShape(t, map[string]any{"Updates": []any{map[string]any{"Path": c.sent}}})
		if got := bodyShape(t, posts[0].body); !reflect.DeepEqual(got, want) {
			t.Errorf("%q in %q: body = %v, want %v", c.path, c.folder, got, want)
		}
	}
}

// One library's folder can sit inside another's, and the deepest folder that
// holds the path names the library, whichever library is listed first.
func TestLibraryManage_ScanPathNamesTheLibraryWithTheDeepestFolder(t *testing.T) {
	delay := 15
	outer := map[string]any{"Name": "Home Videos", "ItemId": "lib-2", "Locations": []string{"/media"}}
	inner := tvLibrary("/media/tv")[0]
	for _, libs := range [][]map[string]any{{outer, inner}, {inner, outer}} {
		var posts []postCall
		result := callTool(t, scanPathClient(t, &posts, libs, &delay), "", "jellyfin_library_manage", map[string]any{"action": "scan", "path": "/media/tv/Show A"})
		if text := resultText(t, result); result.IsError || !strings.Contains(text, "in the TV library") {
			t.Errorf("got %s", text)
		}
	}
}

func TestLibraryManage_UpdateOptionsAsksConfirmation(t *testing.T) {
	writes := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto([]map[string]any{{
				"Name":           "Library A",
				"ItemId":         "lib-1",
				"LibraryOptions": map[string]any{"EnableRealtimeMonitor": false},
			}}, dest)
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error { writes++; return nil },
	}
	result := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "update_options", "folder_name": "Library A", "library_options": map[string]any{"EnableRealtimeMonitor": true}})
	text := resultText(t, result)
	for _, want := range []string{"CONFIRMATION REQUIRED", "Update options for library 'Library A'?", "EnableRealtimeMonitor: false -> true"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	if writes != 0 {
		t.Errorf("%d writes without confirmation", writes)
	}
}

func TestLibraryManage_UpdateOptionsMergesAndDiffs(t *testing.T) {
	var posts []postCall
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint != "/Library/VirtualFolders" {
				t.Errorf("unexpected GET %s", endpoint)
			}
			return jsonInto([]map[string]any{{
				"Name":   "TV Shows",
				"ItemId": "lib-tv",
				"LibraryOptions": map[string]any{
					"EnableEmbeddedTitles":  false,
					"EnableRealtimeMonitor": true,
				},
			}}, dest)
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: params, body: body})
			return nil
		},
	}

	promptRes := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action":          "update_options",
		"folder_name":     "TV Shows",
		"library_options": map[string]any{"EnableEmbeddedTitles": true},
	})
	promptText := resultText(t, promptRes)
	for _, want := range []string{
		"CONFIRMATION REQUIRED",
		"Update options for library 'TV Shows'?",
		"Changes: EnableEmbeddedTitles: false -> true.",
		"Other library options stay unchanged.",
	} {
		if !strings.Contains(promptText, want) {
			t.Errorf("missing %q in %s", want, promptText)
		}
	}
	if len(posts) != 0 {
		t.Fatalf("posts before confirmation = %d, want 0", len(posts))
	}

	unchangedRes := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action":          "update_options",
		"folder_name":     "TV Shows",
		"library_options": map[string]any{"EnableEmbeddedTitles": false},
	})
	if text := resultText(t, unchangedRes); unchangedRes.IsError || !strings.Contains(text, "already has those options; nothing changed") {
		t.Errorf("expected no-op message, got: %s", text)
	}

	applyRes := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action":          "update_options",
		"folder_name":     "TV Shows",
		"library_options": map[string]any{"EnableEmbeddedTitles": true},
		"confirm":         true,
	})
	if applyRes.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, applyRes))
	}
	if len(posts) != 1 {
		t.Fatalf("posts = %d, want 1", len(posts))
	}
	wantBody := bodyShape(t, map[string]any{
		"Id": "lib-tv",
		"LibraryOptions": map[string]any{
			"EnableEmbeddedTitles":  true,
			"EnableRealtimeMonitor": true,
		},
	})
	if got := bodyShape(t, posts[0].body); !reflect.DeepEqual(got, wantBody) {
		t.Errorf("body = %v, want %v", got, wantBody)
	}
}

func TestLibraryManage_DeleteItemDescribesScopeAndPath(t *testing.T) {
	dels := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Items/series-1":
				return jsonInto(map[string]any{
					"Name":     "Test Series",
					"Type":     "Series",
					"Path":     "/media/tv/Test Series",
					"IsFolder": true,
				}, dest)
			case "/Items/missing-1":
				return &jf.APIError{StatusCode: 404}
			}
			return nil
		},
		delFunc: func(context.Context, string, url.Values) error {
			dels++
			return nil
		},
	}

	res := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "delete_item", "item_id": "series-1"})
	text := resultText(t, res)
	for _, want := range []string{"CONFIRMATION REQUIRED", "Delete series 'Test Series' and all media files under '/media/tv/Test Series' permanently?", "Every child item and its files on disk are deleted"} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	if dels != 0 {
		t.Errorf("dels = %d, want 0 without confirmation", dels)
	}

	missingDel := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "delete_item", "item_id": "missing-1"})
	if !missingDel.IsError || !strings.Contains(resultText(t, missingDel), "was not found") {
		t.Errorf("expected 404 refusal before gating on delete_item, got: %s", resultText(t, missingDel))
	}

	missingRefresh := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "refresh_item", "item_id": "missing-1", "replace_all_metadata": true})
	if !missingRefresh.IsError || !strings.Contains(resultText(t, missingRefresh), "was not found") {
		t.Errorf("expected 404 refusal before gating on refresh_item, got: %s", resultText(t, missingRefresh))
	}
}

func TestLibraryManage_UpdateOptionsRejectsUnknownKeysAndTypeMismatch(t *testing.T) {
	posts := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto([]map[string]any{{
				"Name":           "Movies",
				"ItemId":         "lib-movies",
				"LibraryOptions": map[string]any{"EnableRealtimeMonitor": false, "AutomaticRefreshIntervalDays": float64(0)},
			}}, dest)
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error { posts++; return nil },
	}

	typo := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action": "update_options", "folder_name": "Movies", "library_options": map[string]any{"EnableRealTimeMonitoring": true}, "confirm": true,
	})
	if txt := resultText(t, typo); !typo.IsError || !strings.Contains(txt, "Did you mean 'EnableRealtimeMonitor'?") {
		t.Errorf("typo in update_options = %s", txt)
	}

	badType := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action": "update_options", "folder_name": "Movies", "library_options": map[string]any{"AutomaticRefreshIntervalDays": "thirty"}, "confirm": true,
	})
	if txt := resultText(t, badType); !badType.IsError || !strings.Contains(txt, "expects an integer") {
		t.Errorf("bad type in update_options = %s", txt)
	}

	if posts != 0 {
		t.Errorf("posts = %d, want 0 for invalid library_options", posts)
	}
}

func TestLibraryManage_ValidationReadbackCompactListAndBrowseErrors(t *testing.T) {
	rtMonitor := false
	libs := func() []map[string]any {
		return []map[string]any{
			{
				"Name":           "Movies",
				"ItemId":         "11111111111111111111111111111111",
				"CollectionType": "movies",
				"Locations":      []string{"/media/movies"},
				"RefreshStatus":  "Idle",
				"LibraryOptions": map[string]any{
					"EnableRealtimeMonitor":        rtMonitor,
					"AutomaticRefreshIntervalDays": float64(30),
				},
			},
			{
				"Name":           "Shows",
				"ItemId":         "22222222222222222222222222222222",
				"CollectionType": "tvshows",
				"Locations":      []string{"/media/shows"},
				"RefreshStatus":  "Idle",
				"LibraryOptions": map[string]any{"EnableRealtimeMonitor": true},
			},
		}
	}
	var posts []postCall
	var dels []string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Library/VirtualFolders":
				return jsonInto(libs(), dest)
			case "/Items/broken-500":
				return &jf.APIError{StatusCode: 500, Body: "db locked"}
			case "/Environment/Drives":
				return jsonInto([]map[string]any{{"Name": "/media", "Path": "/media", "Type": "Directory"}}, dest)
			case "/Environment/DirectoryContents":
				if params.Get("path") == "/media/missing" {
					return &jf.APIError{StatusCode: 404, Body: "not found"}
				}
				if params.Get("path") == "/root" {
					return &jf.APIError{StatusCode: 403, Body: "forbidden"}
				}
				return jsonInto([]map[string]any{
					{"Name": "Copper Tide (2022)", "Path": "/media/movies/Copper Tide (2022)", "Type": "Directory"},
					{"Name": "notes.txt", "Path": "/media/movies/notes.txt", "Type": "File"},
				}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: maps.Clone(params), body: body})
			if endpoint == "/Library/VirtualFolders/LibraryOptions" {
				rtMonitor = true
			}
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, params url.Values) error {
			dels = append(dels, endpoint+"?"+params.Encode())
			return nil
		},
	}

	// non-404 lookup failure refuses instead of gating on raw ID.
	brokenDel := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "delete_item", "item_id": "broken-500"})
	if !brokenDel.IsError || strings.Contains(resultText(t, brokenDel), "CONFIRMATION REQUIRED") {
		t.Errorf("delete_item on 500 lookup must fail pre-gate: %s", resultText(t, brokenDel))
	}
	brokenRef := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "refresh_item", "item_id": "broken-500", "replace_all_metadata": true})
	if !brokenRef.IsError || strings.Contains(resultText(t, brokenRef), "CONFIRMATION REQUIRED") {
		t.Errorf("refresh_item replace on 500 lookup must fail pre-gate: %s", resultText(t, brokenRef))
	}

	// compact list_folders omits LibraryOptions unless folder_name is passed.
	listAll := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "list_folders"})
	if listAll.IsError || strings.Contains(resultText(t, listAll), "AutomaticRefreshIntervalDays") || !strings.Contains(resultText(t, listAll), "/media/movies") {
		t.Errorf("compact list_folders unexpected output: %s", resultText(t, listAll))
	}
	listOne := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "list_folders", "folder_name": "movies"})
	if listOne.IsError || !strings.Contains(resultText(t, listOne), "AutomaticRefreshIntervalDays") {
		t.Errorf("filtered list_folders missing LibraryOptions: %s", resultText(t, listOne))
	}

	// remove_path rejects nonexistent path before confirmation gate and names actual paths.
	badPath := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action": "remove_path", "folder_name": "Movies", "path": "/media/nonexistent",
	})
	if !badPath.IsError || strings.Contains(resultText(t, badPath), "CONFIRMATION REQUIRED") || !strings.Contains(resultText(t, badPath), "/media/movies") {
		t.Errorf("remove_path must reject unknown path pre-gate: %s", resultText(t, badPath))
	}

	// rename_folder trims names and rejects target collision.
	collision := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action": "rename_folder", "folder_name": " Movies ", "new_name": "shows",
	})
	if !collision.IsError || !strings.Contains(resultText(t, collision), "already exists") {
		t.Errorf("expected rename collision error, got: %s", resultText(t, collision))
	}

	// add_folder rejects unknown collection_type and treats whitespace-only path as empty.
	badType := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action": "add_folder", "folder_name": "Archive", "collection_type": "tv",
	})
	if !badType.IsError || !strings.Contains(resultText(t, badType), "tvshows") {
		t.Errorf("expected collection_type validation error, got: %s", resultText(t, badType))
	}
	wsPath := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action": "add_folder", "folder_name": "Archive", "path": "   ",
	})
	if wsPath.IsError || !strings.Contains(resultText(t, wsPath), "no media paths") {
		t.Errorf("expected whitespace path treated as empty, got: %s", resultText(t, wsPath))
	}

	// browse_directory reports 404 as missing directory, and 403 as admin privileges.
	dir404 := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "browse_directory", "path": "/media/missing"})
	if !dir404.IsError || strings.Contains(resultText(t, dir404), "privileges") || !strings.Contains(resultText(t, dir404), "was not found") {
		t.Errorf("browse_directory 404 mislabeled: %s", resultText(t, dir404))
	}
	dir403 := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "browse_directory", "path": "/root"})
	if !dir403.IsError || !strings.Contains(resultText(t, dir403), "administrator privileges") {
		t.Errorf("browse_directory 403 missing admin hint: %s", resultText(t, dir403))
	}
	dirOK := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{"action": "browse_directory", "path": "/media/movies"})
	if dirOK.IsError || !strings.Contains(resultText(t, dirOK), "2 entries: 1 directories, 1 files") {
		t.Errorf("browse_directory missing counts: %s", resultText(t, dirOK))
	}

	// update_options matches lowercase 'movies' and reads back stored EnableRealtimeMonitor=true.
	preview := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action": "update_options", "folder_name": "movies", "library_options": map[string]any{"EnableRealtimeMonitor": true},
	})
	if preview.IsError || !strings.Contains(resultText(t, preview), "CONFIRMATION REQUIRED") {
		t.Fatalf("expected preview on lowercase 'movies', got: %s", resultText(t, preview))
	}
	applied := callTool(t, mc, "", "jellyfin_library_manage", map[string]any{
		"action": "update_options", "folder_name": "movies", "library_options": map[string]any{"EnableRealtimeMonitor": true}, "confirm": true,
	})
	if applied.IsError || !strings.Contains(resultText(t, applied), "stored EnableRealtimeMonitor=true") {
		t.Errorf("expected post-write readback in update_options, got: %s", resultText(t, applied))
	}
	_ = dels
}

func TestLibraryManage_RefreshModesBatchDeleteTypeOptionsMergeAndAvailableOptions(t *testing.T) {
	const (
		filmA = "10000000000000000000000000000001"
		filmB = "20000000000000000000000000000002"
	)

	storedTypeOpts := []any{
		map[string]any{"Type": "Series", "MetadataFetchers": []any{"TheMovieDb", "TheTVDB"}},
		map[string]any{"Type": "Season", "MetadataFetchers": []any{"TheMovieDb"}},
		map[string]any{"Type": "Episode", "MetadataFetchers": []any{"TheTVDB"}},
	}
	var posts []postCall
	var delCalls []struct {
		endpoint string
		params   url.Values
	}
	var lastDirParams url.Values

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Library/VirtualFolders":
				return jsonInto([]map[string]any{
					{
						"Name":           "Shows",
						"ItemId":         "22222222222222222222222222222222",
						"CollectionType": "tvshows",
						"Locations":      []string{"/media/shows"},
						"LibraryOptions": map[string]any{
							"EnableRealtimeMonitor": true,
							"TypeOptions":           storedTypeOpts,
						},
					},
					{
						"Name":           "BrokenLib",
						"ItemId":         "33333333333333333333333333333333",
						"CollectionType": "movies",
						"Locations":      []string{"/media/broken"},
					},
				}, dest)
			case "/Libraries/AvailableOptions":
				return jsonInto(map[string]any{
					"MetadataSavers": []any{map[string]any{"Name": "Nfo"}},
					"TypeOptions": []any{
						map[string]any{
							"Type":             "Movie",
							"MetadataFetchers": []any{map[string]any{"Name": "TheMovieDb"}, map[string]any{"Name": "The Open Movie Database"}},
							"ImageFetchers":    []any{map[string]any{"Name": "TheMovieDb"}, map[string]any{"Name": "FanArt"}},
						},
					},
				}, dest)
			case "/Items/" + filmA:
				return jsonInto(map[string]any{
					"Id":           filmA,
					"Name":         "Copper Tide",
					"Type":         "Movie",
					"Path":         "/media/movies/Copper Tide (2022)/Copper Tide.mkv",
					"MediaSources": []any{map[string]any{"Size": int64(2_500_000_000)}},
				}, dest)
			case "/Items/" + filmB:
				return jsonInto(map[string]any{
					"Id":           filmB,
					"Name":         "Glass Meridian",
					"Type":         "Movie",
					"Path":         "/media/movies/Glass Meridian (2023)/Glass Meridian.mkv",
					"MediaSources": []any{map[string]any{"Size": int64(3_500_000_000)}},
				}, dest)
			case "/Items":
				if params.Get("ParentId") == "22222222222222222222222222222222" {
					return jsonInto(map[string]any{
						"Items":            []any{map[string]any{"Id": "ep-1", "Path": "/media/shows/Show1/ep1.mkv"}},
						"TotalRecordCount": 14,
					}, dest)
				}
				return jsonInto(map[string]any{
					"Items": []any{
						map[string]any{
							"Id":             filmA,
							"Name":           "Copper Tide",
							"Type":           "Movie",
							"ProductionYear": 2022,
							"Path":           "/media/movies/Copper Tide (2022)/Copper Tide.mkv",
							"MediaSources":   []any{map[string]any{"Size": int64(2_500_000_000)}},
						},
					},
					"TotalRecordCount": 1,
				}, dest)
			case "/Environment/DirectoryContents":
				lastDirParams = maps.Clone(params)
				return jsonInto([]map[string]any{
					{"Name": "Season 1", "Path": "/media/shows/Season 1", "Type": "Directory"},
				}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: maps.Clone(params), body: body})
			if endpoint == "/Library/VirtualFolders/LibraryOptions" {
				if m, ok := body.(map[string]any); ok {
					if lo, ok := m["LibraryOptions"].(map[string]any); ok {
						if to, ok := lo["TypeOptions"].([]any); ok {
							storedTypeOpts = to
						}
					}
				}
			}
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, params url.Values) error {
			delCalls = append(delCalls, struct {
				endpoint string
				params   url.Values
			}{endpoint, maps.Clone(params)})
			return nil
		},
	}

	// refresh_item with metadata_refresh_mode=None, image_refresh_mode=Default, regenerate_trickplay=true runs ungated and under --disable-destructive.
	mc.disableDestructive = true
	refRes := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":                "refresh_item",
		"item_id":               "Copper Tide",
		"metadata_refresh_mode": "None",
		"image_refresh_mode":    "Default",
		"regenerate_trickplay":  true,
	})
	mc.disableDestructive = false
	if refRes.IsError || len(posts) != 1 {
		t.Fatalf("refresh_item modes failed: %s (posts=%d)", resultText(t, refRes), len(posts))
	}
	if posts[0].params.Get("MetadataRefreshMode") != "None" || posts[0].params.Get("ImageRefreshMode") != "Default" || posts[0].params.Get("RegenerateTrickplay") != "true" {
		t.Errorf("refresh_item params = %v", posts[0].params)
	}

	// available_options works in admin-server and read-only mode.
	availRes := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":          "available_options",
		"collection_type": "movies",
	})
	if availRes.IsError || !strings.Contains(resultText(t, availRes), "TheMovieDb") || !strings.Contains(resultText(t, availRes), "FanArt") {
		t.Errorf("available_options = %s", resultText(t, availRes))
	}

	// batch delete_item previews both items + total disk size and calls DELETE /Items?ids=... echoing freed size.
	delPrev := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":   "delete_item",
		"item_ids": []any{filmA, filmB},
	})
	delPrevText := resultText(t, delPrev)
	if !strings.Contains(delPrevText, "CONFIRMATION REQUIRED") || !strings.Contains(delPrevText, "Copper Tide") || !strings.Contains(delPrevText, "Glass Meridian") || !strings.Contains(delPrevText, "6.00 GB") {
		t.Fatalf("batch delete_item preview = %s", delPrevText)
	}
	delDone := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":   "delete_item",
		"item_ids": []any{filmA, filmB},
		"confirm":  true,
	})
	delDoneText := resultText(t, delDone)
	if delDone.IsError || len(delCalls) != 1 || delCalls[0].endpoint != "/Items" || delCalls[0].params.Get("ids") != filmA+","+filmB {
		t.Fatalf("batch delete_item confirm = %s (delCalls=%+v)", delDoneText, delCalls)
	}
	if !strings.Contains(delDoneText, "freed 6.00 GB") || !strings.Contains(delDoneText, "Copper Tide.mkv") {
		t.Errorf("batch delete_item reply missing paths/size: %s", delDoneText)
	}

	// remove_folder preview includes indexed count + metadata/watch state warning, and passes refreshLibrary=true when set.
	remPrev := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":          "remove_folder",
		"folder_name":     "Shows",
		"refresh_library": true,
	})
	if !strings.Contains(resultText(t, remPrev), "14 indexed items") || !strings.Contains(resultText(t, remPrev), "watch state") {
		t.Errorf("remove_folder preview = %s", resultText(t, remPrev))
	}

	// update_options refuses when LibraryOptions is missing/unreadable.
	unreadableOpts := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":          "update_options",
		"folder_name":     "BrokenLib",
		"library_options": map[string]any{"EnableRealtimeMonitor": true},
	})
	if !unreadableOpts.IsError || !strings.Contains(resultText(t, unreadableOpts), "could not be read") {
		t.Errorf("expected unreadable LibraryOptions refusal, got: %s", resultText(t, unreadableOpts))
	}

	// update_options merges TypeOptions by Type, preserving Series and Episode when updating Season.
	toPrev := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":      "update_options",
		"folder_name": "Shows",
		"library_options": map[string]any{
			"TypeOptions": []any{map[string]any{"Type": "Season", "MetadataFetchers": []any{}}},
		},
	})
	if !strings.Contains(resultText(t, toPrev), "existing Series, Episode entries preserved") {
		t.Fatalf("TypeOptions merge preview = %s", resultText(t, toPrev))
	}
	toDone := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":      "update_options",
		"folder_name": "Shows",
		"library_options": map[string]any{
			"TypeOptions": []any{map[string]any{"Type": "Season", "MetadataFetchers": []any{}}},
		},
		"confirm": true,
	})
	if toDone.IsError || len(storedTypeOpts) != 3 {
		t.Fatalf("TypeOptions merge confirm = %s (stored=%v)", resultText(t, toDone), storedTypeOpts)
	}

	// add_folder accepts multiple paths + library_options + refresh_library=false.
	posts = nil
	addMulti := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":          "add_folder",
		"folder_name":     "Documentaries",
		"collection_type": "movies",
		"paths":           []any{"/media/docs1", "/media/docs2"},
		"library_options": map[string]any{"SaveLocalMetadata": true},
		"refresh_library": false,
	})
	if addMulti.IsError || len(posts) != 1 || posts[0].params.Get("refreshLibrary") != "false" {
		t.Fatalf("add_folder multi = %s (posts=%+v)", resultText(t, addMulti), posts)
	}

	// browse_directory forwards include_files=false.
	dirDirsOnly := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":        "browse_directory",
		"path":          "/media/shows",
		"include_files": false,
	})
	if dirDirsOnly.IsError || lastDirParams.Get("includeFiles") != "false" || lastDirParams.Get("includeDirectories") != "true" {
		t.Errorf("browse_directory include_files=false: params=%v res=%s", lastDirParams, resultText(t, dirDirsOnly))
	}
}

func TestLibraryManage_RenameFolderDestructiveGateAndDeleteItemBatchCap(t *testing.T) {
	var posts []postCall
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Library/VirtualFolders" {
				return jsonInto([]map[string]any{
					{"Name": "Movies", "ItemId": "11111111111111111111111111111111", "Locations": []string{"/media/movies"}},
					{"Name": "Shows", "ItemId": "22222222222222222222222222222222", "Locations": []string{"/media/shows"}},
				}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			posts = append(posts, postCall{endpoint: endpoint, params: params, body: body})
			return nil
		},
	}

	cs := newTestSession(t, mc, "")
	preview, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "jellyfin_library_manage",
		Arguments: map[string]any{
			"action":          "rename_folder",
			"folder_name":     "movies",
			"new_name":        "Feature Films",
			"refresh_library": true,
		},
	})
	if err != nil {
		t.Fatalf("CallTool preview: %v", err)
	}
	prevTxt := resultText(t, preview)
	if preview.IsError || !strings.Contains(prevTxt, "CONFIRMATION REQUIRED") ||
		!strings.Contains(prevTxt, "'Movies'") || !strings.Contains(prevTxt, "'Feature Films'") ||
		!strings.Contains(prevTxt, "library scan will start") {
		t.Fatalf("expected rename_folder CONFIRMATION REQUIRED preview with names and scan status, got: %s", prevTxt)
	}
	if len(posts) != 0 {
		t.Fatalf("unconfirmed rename_folder sent %d posts, want 0", len(posts))
	}

	confirmed, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "jellyfin_library_manage",
		Arguments: map[string]any{
			"action":          "rename_folder",
			"folder_name":     "movies",
			"new_name":        "Feature Films",
			"refresh_library": true,
			"confirm":         true,
		},
	})
	if err != nil || confirmed.IsError || len(posts) != 1 {
		t.Fatalf("confirmed rename_folder = %s (err=%v, posts=%d)", resultText(t, confirmed), err, len(posts))
	}
	if posts[0].endpoint != "/Library/VirtualFolders/Name" ||
		posts[0].params.Get("name") != "Movies" ||
		posts[0].params.Get("newName") != "Feature Films" ||
		posts[0].params.Get("refreshLibrary") != "true" {
		t.Errorf("rename_folder post = %+v", posts[0])
	}

	// delete_item rejects batches larger than 50 items before making any API calls.
	tooMany := make([]any, 51)
	for i := range tooMany {
		tooMany[i] = fmt.Sprintf("%032x", i+1)
	}
	apiCalls := 0
	capMC := &mockClient{
		getFunc: func(context.Context, string, url.Values, any) error {
			apiCalls++
			return nil
		},
	}
	capRes := callTool(t, capMC, "", "jellyfin_library_manage", map[string]any{
		"action":   "delete_item",
		"item_ids": tooMany,
	})
	if !capRes.IsError || !strings.Contains(resultText(t, capRes), "maximum 50") || apiCalls != 0 {
		t.Errorf("delete_item >50 cap = %s (apiCalls=%d)", resultText(t, capRes), apiCalls)
	}
}
