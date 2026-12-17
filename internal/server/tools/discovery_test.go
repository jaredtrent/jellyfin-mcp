package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	_ "time/tzdata" // zone rules on machines without a zone database

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func TestSearch_HappyPath(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Items" {
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "item-1", "Name": "Neon Cascade", "Type": "Movie", "ProductionYear": 1997},
						{"Id": "item-2", "Name": "Neon Cascade: Afterglow", "Type": "Movie", "ProductionYear": 2004},
					},
					"TotalRecordCount": 2,
				}, dest)
			}
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_search", map[string]any{
		"query": "Neon",
	})

	out := structured[jf.ItemListOutput](t, result)
	if out.TotalCount != 2 || out.Shown != 2 || len(out.Items) != 2 {
		t.Errorf("total_count = %d, shown = %d, %d items, want 2 of each", out.TotalCount, out.Shown, len(out.Items))
	}
	if len(out.Items) > 0 && out.Items[0].Name != "Neon Cascade" {
		t.Errorf("items[0].name = %q, want Neon Cascade", out.Items[0].Name)
	}
}

func TestSearch_QueriesItemsWithUserIDParam(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gotEndpoint, gotParams = endpoint, params
			return jsonInto(map[string]any{
				"Items":            []map[string]any{{"Id": "m1", "Name": "Test Movie", "Type": "Movie", "Width": 1920, "Height": 800}},
				"TotalRecordCount": 1,
			}, dest)
		},
	}

	out := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_search", map[string]any{
		"query": "Test Movie",
		"type":  "Movie",
	}))

	if gotEndpoint != "/Items" {
		t.Errorf("endpoint = %q, want /Items", gotEndpoint)
	}
	if got := gotParams.Get("UserId"); got != "test-user-id" {
		t.Errorf("UserId = %q, want test-user-id", got)
	}
	if got := gotParams.Get("searchTerm"); got != "Test Movie" {
		t.Errorf("searchTerm = %q, want Test Movie", got)
	}
	if got := gotParams.Get("IncludeItemTypes"); got != "Movie" {
		t.Errorf("IncludeItemTypes = %q, want Movie", got)
	}
	if got := gotParams.Get("Fields"); got != "Overview,Width,Height" {
		t.Errorf("Fields = %q, want Overview,Width,Height", got)
	}
	if len(out.Items) != 1 || out.Items[0].Resolution != "1920x800" {
		t.Errorf("items = %+v, want resolution 1920x800", out.Items)
	}
	// Jellyfin 12 orders search results by relevance and ignores SortBy.
	if gotParams.Has("SortBy") || gotParams.Has("StartIndex") {
		t.Errorf("search must not send SortBy or StartIndex, got %v", gotParams)
	}
}

func TestSearch_MoreResultsSetsNextStartIndexAndMoreNote(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{
				"Items": []map[string]any{
					{"Id": "item-1", "Name": "Test Movie", "Type": "Movie"},
					{"Id": "item-2", "Name": "Test Movie 2", "Type": "Movie"},
				},
				"TotalRecordCount": 6,
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_search", map[string]any{
		"query": "Test",
		"limit": 2,
	})

	out := structured[jf.ItemListOutput](t, result)
	if out.NextStartIndex == nil || *out.NextStartIndex != 2 {
		t.Errorf("next_start_index = %v, want 2", out.NextStartIndex)
	}
	for _, want := range []string{"Showing 2 of 6", "start_index=2", "raise limit", "refine the query or narrow it with type"} {
		if !hasNote(out.Notes, want) {
			t.Errorf("expected a note containing %q, got: %v", want, out.Notes)
		}
	}
}

func TestSearch_TypesPagingFiltersAndPersonBounds(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		serverVersion: "12.1.0",
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "u-sam", "Name": "Sam"},
				}, dest)
			case "/Library/VirtualFolders":
				return jsonInto([]map[string]any{
					{"Name": "Movies", "ItemId": "lib-movies"},
				}, dest)
			default:
				gotEndpoint, gotParams = endpoint, maps.Clone(params)
				if endpoint == "/Persons" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "p-1", "Name": "Director One", "Type": "Person"},
							{"Id": "p-2", "Name": "Director Two", "Type": "Person"},
						},
						"TotalRecordCount": 2,
					}, dest)
				}
				return jsonInto(map[string]any{
					"Items":            []map[string]any{},
					"TotalRecordCount": 0,
				}, dest)
			}
		},
	}

	// 1. Reject unknown or mixed item+catalog types and invalid cross-type params.
	for _, bad := range []map[string]any{
		{"query": "Test", "type": "Movies"},
		{"query": "Test", "type": "Movie,Person"},
		{"query": "Test", "type": "Movie", "person_types": "Director"},
		{"type": "Person", "exclude_item_types": "Episode"},
	} {
		if res := callTool(t, mc, "", "jellyfin_search", bad); !res.IsError {
			t.Errorf("expected error for %v, got %s", bad, resultText(t, res))
		}
	}

	// 2. Comma-separated item types, exclude_item_types, parent_id, is_favorite, user_id, start_index, trimmed query, and 0-match echo note.
	emptyOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_search", map[string]any{
		"query":              "  Starlightr  ",
		"type":               "movie, series",
		"exclude_item_types": "episode",
		"parent_id":          "Movies",
		"is_favorite":        true,
		"user_id":            "Sam",
		"start_index":        30,
		"limit":              700,
	}))
	if gotEndpoint != "/Items" || gotParams.Get("searchTerm") != "Starlightr" || gotParams.Get("IncludeItemTypes") != "Movie,Series" || gotParams.Get("ExcludeItemTypes") != "Episode" || gotParams.Get("ParentId") != "lib-movies" || gotParams.Get("IsFavorite") != "true" || gotParams.Get("UserId") != "u-sam" || gotParams.Get("StartIndex") != "30" {
		t.Errorf("endpoint=%q params=%v", gotEndpoint, gotParams)
	}
	if !hasNote(emptyOut.Notes, "clamped from 700 to 500") || !hasNote(emptyOut.Notes, "Starlightr") || !hasNote(emptyOut.Notes, "Sam") {
		t.Errorf("empty notes = %v", emptyOut.Notes)
	}

	// 3. type=Person (case-insensitive) with person_types and /Persons page-size lower-bound disclosure.
	personOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_search", map[string]any{
		"type":         "person",
		"person_types": "director",
		"limit":        2,
	}))
	if gotEndpoint != "/Persons" || gotParams.Get("PersonTypes") != "Director" || gotParams.Has("ExcludePersonTypes") {
		t.Errorf("person endpoint=%q params=%v", gotEndpoint, gotParams)
	}
	if !personOut.TotalIsLowerBound || !hasNote(personOut.Notes, "lower bound") {
		t.Errorf("expected /Persons lower-bound flag and note, got %+v", personOut)
	}

	// 4. Whitespace query on Studio uses list-mode default (50) and does not send searchTerm; Studio with query trims searchTerm; note at limit=500 omits "raise limit".
	_ = structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_search", map[string]any{
		"type":  "Studio",
		"query": "   ",
	}))
	if gotEndpoint != "/Studios" || gotParams.Has("searchTerm") || gotParams.Get("Limit") != "50" {
		t.Errorf("studio whitespace query: endpoint=%q params=%v", gotEndpoint, gotParams)
	}
	_ = structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_search", map[string]any{
		"type":      "Studio",
		"query":     "  Beacon  ",
		"parent_id": "Movies",
	}))
	if gotEndpoint != "/Studios" || gotParams.Get("searchTerm") != "Beacon" || gotParams.Get("ParentId") != "lib-movies" {
		t.Errorf("studio query with parent_id: endpoint=%q params=%v", gotEndpoint, gotParams)
	}

	capClient := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{
				"Items":            []map[string]any{{"Id": "m-1", "Name": "Beacon", "Type": "Movie"}},
				"TotalRecordCount": 900,
			}, dest)
		},
	}
	capOut := structured[jf.ItemListOutput](t, callTool(t, capClient, "", "jellyfin_search", map[string]any{
		"query": "Beacon",
		"limit": 500,
	}))
	if !hasNote(capOut.Notes, "limit is at max 500") || hasNote(capOut.Notes, "raise limit") {
		t.Errorf("cap note = %v, want max-500 note without raise limit", capOut.Notes)
	}
}

func TestSearch_EmptyResults(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{
				"Items":            []map[string]any{},
				"TotalRecordCount": 0,
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_search", map[string]any{
		"query": "nonexistent",
	})

	out := structured[jf.ItemListOutput](t, result)
	if out.TotalCount != 0 || out.Shown != 0 || out.Items == nil || len(out.Items) != 0 {
		t.Errorf("want total_count 0, shown 0, and an empty items list, got %+v", out)
	}
	if text := resultText(t, result); !strings.Contains(text, `"items":[]`) {
		t.Errorf("want an empty items list in the text, got: %s", text)
	}
}

func TestSearch_APIError(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
			if strings.Contains(endpoint, "/Items") {
				return fmt.Errorf("API error 500: Internal Server Error")
			}
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_search", map[string]any{
		"query": "test",
	})

	text := resultText(t, result)
	if !strings.Contains(text, "error") && !strings.Contains(text, "Error") {
		t.Errorf("expected error message, got: %s", text)
	}
	if !result.IsError {
		t.Error("expected IsError to be true")
	}
}

func TestLibraries_HappyPath(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Library/VirtualFolders" {
				return jsonInto([]map[string]any{
					{
						"Name":           "Movies",
						"ItemId":         "lib-1",
						"CollectionType": "movies",
						"Locations":      []string{"/media/movies"},
						"RefreshStatus":  "Idle",
						"LibraryOptions": map[string]any{"Enabled": true},
					},
					{
						"Name":            "TV Shows",
						"ItemId":          "lib-2",
						"CollectionType":  "tvshows",
						"Locations":       []string{"/media/tv"},
						"RefreshStatus":   "Active",
						"RefreshProgress": 67.44,
						"LibraryOptions":  map[string]any{"Enabled": false},
					},
				}, dest)
			}
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_libraries", nil)

	out := structured[jf.LibraryListOutput](t, result)
	if out.Count != 2 || len(out.Libraries) != 2 {
		t.Fatalf("count = %d, %d libraries, want 2 of each", out.Count, len(out.Libraries))
	}
	if want := (jf.LibraryInfo{Name: "Movies", CollectionType: "movies", ItemID: "lib-1", Paths: []string{"/media/movies"}, Enabled: true, RefreshStatus: "Idle"}); out.Libraries[0].Name != want.Name || out.Libraries[0].CollectionType != want.CollectionType || out.Libraries[0].ItemID != want.ItemID || !slices.Equal(out.Libraries[0].Paths, want.Paths) || out.Libraries[0].Enabled != want.Enabled || out.Libraries[0].RefreshStatus != want.RefreshStatus || out.Libraries[0].RefreshProgress != nil {
		t.Errorf("libraries[0] = %+v, want %+v", out.Libraries[0], want)
	}
	if out.Libraries[1].Enabled || out.Libraries[1].RefreshStatus != "Active" || out.Libraries[1].RefreshProgress == nil || *out.Libraries[1].RefreshProgress != 67.4 {
		t.Errorf("libraries[1] = %+v, want enabled=false, refresh_status=Active, refresh_progress=67.4", out.Libraries[1])
	}
}

func TestLibraries_UserViewsFallbackPerUserErrorsMixedTypeAndResource(t *testing.T) {
	// 1. Missing CollectionType defaults to "mixed", boxsets emits a BoxSet routing note, and jellyfin://libraries matches LibraryListOutput.
	mixedClient := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Library/VirtualFolders" {
				return jsonInto([]map[string]any{
					{"Name": "Home Clips", "ItemId": "lib-mixed"},
					{"Name": "Collections", "ItemId": "lib-box", "CollectionType": "boxsets"},
				}, dest)
			}
			return nil
		},
	}
	mixedOut := structured[jf.LibraryListOutput](t, callTool(t, mixedClient, "find-media", "jellyfin_libraries", nil))
	if mixedOut.Count != 2 || mixedOut.Libraries[0].CollectionType != "mixed" {
		t.Fatalf("mixed libraries = %+v", mixedOut)
	}
	if !hasNote(mixedOut.Notes, "jellyfin_browse") || !hasNote(mixedOut.Notes, "BoxSet") {
		t.Errorf("expected boxsets note routing to jellyfin_browse type='BoxSet', got %v", mixedOut.Notes)
	}

	fullSess := newFullSession(t, mixedClient)
	resRead, err := fullSess.ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "jellyfin://libraries"})
	if err != nil || len(resRead.Contents) != 1 {
		t.Fatalf("ReadResource(jellyfin://libraries): err=%v contents=%v", err, resRead)
	}
	var resOut jf.LibraryListOutput
	if err := json.Unmarshal([]byte(resRead.Contents[0].Text), &resOut); err != nil {
		t.Fatalf("jellyfin://libraries did not decode as LibraryListOutput: %v (%s)", err, resRead.Contents[0].Text)
	}
	if resOut.Count != 2 || len(resOut.Libraries) != 2 || resOut.Libraries[0].CollectionType != "mixed" {
		t.Errorf("jellyfin://libraries resource = %+v", resOut)
	}

	// 2. Non-admin HTTP 403 on /Library/VirtualFolders falls back to GET /UserViews without paths and notes admin key requirement.
	nonAdminClient := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Library/VirtualFolders":
				return &jf.APIError{StatusCode: 403, Body: "Forbidden"}
			case "/Users/test-user-id":
				return jsonInto(map[string]any{"Id": "test-user-id", "Name": "reader"}, dest)
			case "/UserViews":
				if params.Get("userId") != "test-user-id" {
					t.Errorf("UserViews userId = %q, want test-user-id", params.Get("userId"))
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "lib-1", "Name": "Movies", "CollectionType": "movies"},
						{"Id": "lib-2", "Name": "Misc"},
					},
				}, dest)
			}
			return nil
		},
	}
	fallbackOut := structured[jf.LibraryListOutput](t, callTool(t, nonAdminClient, "find-media", "jellyfin_libraries", nil))
	if fallbackOut.Count != 2 || fallbackOut.User != "reader" || len(fallbackOut.Libraries[0].Paths) != 0 || fallbackOut.Libraries[1].CollectionType != "mixed" {
		t.Errorf("403 fallback output = %+v", fallbackOut)
	}
	if !hasNote(fallbackOut.Notes, "reader") || !hasNote(fallbackOut.Notes, "administrator API key") {
		t.Errorf("expected non-admin fallback note naming user and admin requirement, got %v", fallbackOut.Notes)
	}

	// 3. When /UserViews fallback also fails on 403, returns IsError naming the administrator API-key requirement without citing jellyfin_system_info.
	bothForbidden := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			return &jf.APIError{StatusCode: 403, Body: "Forbidden"}
		},
	}
	forbidRes := callTool(t, bothForbidden, "find-media", "jellyfin_libraries", nil)
	if !forbidRes.IsError {
		t.Fatal("expected IsError when both VirtualFolders and UserViews fail with 403")
	}
	forbidText := resultText(t, forbidRes)
	if !strings.Contains(forbidText, "administrator API key") || strings.Contains(forbidText, "jellyfin_system_info") {
		t.Errorf("403 error text = %q, want admin requirement and no absent tool reference", forbidText)
	}

	// 4. Explicit user_id resolves username and calls GET /UserViews?userId=.
	perUserClient := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": "88112233445566778899aabbccddeeff", "Name": "Sam"},
				}, dest)
			case "/UserViews":
				if params.Get("userId") != "88112233445566778899aabbccddeeff" {
					t.Errorf("UserViews userId = %q, want Sam's ID", params.Get("userId"))
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "lib-kids", "Name": "Kids Movies", "CollectionType": "movies"},
					},
				}, dest)
			case "/Library/VirtualFolders":
				t.Error("VirtualFolders must not be called when user_id is specified")
			}
			return nil
		},
	}
	userOut := structured[jf.LibraryListOutput](t, callTool(t, perUserClient, "find-media", "jellyfin_libraries", map[string]any{"user_id": "sam"}))
	if userOut.Count != 1 || userOut.User != "Sam" || userOut.Libraries[0].Name != "Kids Movies" || len(userOut.Libraries[0].Paths) != 0 {
		t.Errorf("per-user libraries = %+v", userOut)
	}
	if !hasNote(userOut.Notes, "Sam") || !hasNote(userOut.Notes, "paths") {
		t.Errorf("per-user notes = %v", userOut.Notes)
	}

	// 5. Transport/5xx errors carry a tool-free unreachable hint, whereas 401 errors carry no unreachable/ping hint.
	err503 := callTool(t, &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			return &jf.APIError{StatusCode: 503, Body: "Service Unavailable"}
		},
	}, "find-media", "jellyfin_libraries", nil)
	if !err503.IsError || !strings.Contains(resultText(t, err503), "unreachable") || strings.Contains(resultText(t, err503), "jellyfin_system_info") {
		t.Errorf("503 error = %q, want tool-free unreachable hint", resultText(t, err503))
	}

	err401 := callTool(t, &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			return &jf.APIError{StatusCode: 401, Body: "Unauthorized"}
		},
	}, "find-media", "jellyfin_libraries", nil)
	if !err401.IsError || strings.Contains(resultText(t, err401), "unreachable") || strings.Contains(resultText(t, err401), "jellyfin_system_info") {
		t.Errorf("401 error = %q, want no unreachable/ping hint", resultText(t, err401))
	}

	// 6. Stray argument rejected by schema validation before any Jellyfin request.
	calls := 0
	straySess := newTestSession(t, &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			calls++
			return nil
		},
	}, "find-media")
	strayRes, strayErr := straySess.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "jellyfin_libraries",
		Arguments: map[string]any{"unexpected_field": "x"},
	})
	if strayErr == nil && (strayRes == nil || !strayRes.IsError) {
		t.Error("expected schema rejection for unexpected_field on jellyfin_libraries")
	}
	if calls != 0 {
		t.Errorf("HTTP calls = %d, want 0 on schema violation", calls)
	}
}

func TestGetItem_HappyPath(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if strings.Contains(endpoint, "/Items/") {
				return jsonInto(map[string]any{
					"Id":              "item-1",
					"Name":            "Lucid Horizon",
					"Type":            "Movie",
					"ProductionYear":  2011,
					"Overview":        "A cartographer maps a city that rearranges itself every night.",
					"Genres":          []string{"Action", "Sci-Fi"},
					"CommunityRating": 7.3,
				}, dest)
			}
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_get_item", map[string]any{
		"item_id": "item-1",
	})

	out := structured[jf.DetailedItemOutput](t, result)
	if out.ID != "item-1" || out.Name != "Lucid Horizon" || out.Year != 2011 || out.CommunityRating != 7.3 || !slices.Equal(out.Genres, []string{"Action", "Sci-Fi"}) {
		t.Errorf("item = %+v, want Lucid Horizon (2011), rated 7.3, Action and Sci-Fi", out)
	}
}

func TestGetItem_NotFound(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
			if strings.Contains(endpoint, "/Items/") {
				return fmt.Errorf("API error 404: Not Found")
			}
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_get_item", map[string]any{
		"item_id": "nonexistent-id",
	})

	text := resultText(t, result)
	if !strings.Contains(text, "error") && !strings.Contains(text, "Error") {
		t.Errorf("expected error message, got: %s", text)
	}
	if !result.IsError {
		t.Error("expected IsError to be true")
	}
}

func TestGetItem_ValidationStatusBranchesAndEnrichment(t *testing.T) {
	const validHexID = "09f7e30077cfcdf4946eb565fe7c3fa1"

	for _, tc := range []struct {
		name        string
		itemID      string
		userIDErr   error
		getErr      error
		wantSub     string
		unwantedSub string
	}{
		{
			name:    "empty item_id",
			itemID:  "",
			wantSub: "item_id is required",
		},
		{
			name:    "whitespace item_id",
			itemID:  "   ",
			wantSub: "item_id is required",
		},
		{
			name:        "GetUserID failure",
			itemID:      validHexID,
			userIDErr:   fmt.Errorf("user resolution down"),
			wantSub:     "user resolution down",
			unwantedSub: "jellyfin_search",
		},
		{
			name:        "unmatched title passed as item_id returns not-found with search hint",
			itemID:      "Harbor Office",
			getErr:      &jf.APIError{StatusCode: 400, Body: `{"errors":{"itemId":["The value 'Harbor Office' is not valid."]}}`},
			wantSub:     "no exact title match for \"Harbor Office\"",
			unwantedSub: `"errors"`,
		},
		{
			name:    "unknown 32-hex item_id returning 404",
			itemID:  validHexID,
			getErr:  &jf.APIError{StatusCode: 404, Body: "Not Found"},
			wantSub: "no item found with item_id",
		},
		{
			name:        "forbidden 403 omits search hint",
			itemID:      validHexID,
			getErr:      &jf.APIError{StatusCode: 403, Body: "Forbidden"},
			wantSub:     "not visible to the connected user",
			unwantedSub: "jellyfin_search",
		},
		{
			name:        "server 500 omits search hint",
			itemID:      validHexID,
			getErr:      &jf.APIError{StatusCode: 500, Body: "Internal Server Error"},
			wantSub:     "API error 500",
			unwantedSub: "jellyfin_search",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mc := &mockClient{
				getUserIDFunc: func(context.Context) (string, error) {
					if tc.userIDErr != nil {
						return "", tc.userIDErr
					}
					return "test-user-id", nil
				},
				getFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
					if strings.HasPrefix(endpoint, "/Items/") {
						return tc.getErr
					}
					return nil
				},
			}
			res := callTool(t, mc, "", "jellyfin_get_item", map[string]any{"item_id": tc.itemID})
			if !res.IsError {
				t.Fatalf("expected IsError=true, got %s", resultText(t, res))
			}
			txt := resultText(t, res)
			if !strings.Contains(txt, tc.wantSub) {
				t.Errorf("got %q, want substring %q", txt, tc.wantSub)
			}
			if tc.unwantedSub != "" && strings.Contains(txt, tc.unwantedSub) {
				t.Errorf("got %q, unwanted substring %q", txt, tc.unwantedSub)
			}
		})
	}

	t.Run("enriches user_data.user and library_name from VirtualFolders", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				switch endpoint {
				case "/Items/" + validHexID:
					return jsonInto(map[string]any{
						"Id":   validHexID,
						"Name": "Night Ferry",
						"Type": "Movie",
						"Path": "/srv/media/films/Night Ferry (2023)/Night Ferry.mkv",
						"UserData": map[string]any{
							"Played":                true,
							"IsFavorite":            false,
							"PlayCount":             1,
							"PlaybackPositionTicks": 0,
						},
					}, dest)
				case "/Items/" + validHexID + "/Collections":
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				case "/Users/test-user-id":
					return jsonInto(map[string]any{"Id": "test-user-id", "Name": "mina"}, dest)
				case "/Library/VirtualFolders":
					return jsonInto([]map[string]any{
						{"Name": "Media Root", "ItemId": "lib-root", "Locations": []string{"/srv/media"}},
						{"Name": "Feature Films", "ItemId": "lib-films", "Locations": []string{"/srv/media/films"}},
					}, dest)
				default:
					return fmt.Errorf("unexpected endpoint %s", endpoint)
				}
			},
		}
		out := structured[jf.DetailedItemOutput](t, callTool(t, mc, "", "jellyfin_get_item", map[string]any{"item_id": validHexID}))
		if out.LibraryName != "Feature Films" || out.LibraryID != "lib-films" {
			t.Errorf("library = %q (%q), want Feature Films (lib-films)", out.LibraryName, out.LibraryID)
		}
		if out.UserData == nil || out.UserData.User != "mina" || out.UserData.ResumePosition != "none" || out.UserData.ResumeTicks == nil || *out.UserData.ResumeTicks != 0 {
			t.Errorf("user_data = %+v, want user=mina resume_position=none resume_ticks=0", out.UserData)
		}
	})

	t.Run("resolves exact title match, disambiguates duplicate titles, and supports user_id and people_limit", func(t *testing.T) {
		const annaID = "a1b2c3d4e5f60718293a4b5c6d7e8f90"
		people := make([]map[string]any, 0, 22)
		for i := 0; i < 20; i++ {
			people = append(people, map[string]any{"Id": fmt.Sprintf("actor-%d", i), "Name": fmt.Sprintf("Actor %d", i), "Type": "Actor", "Role": "Cast"})
		}
		people = append(people,
			map[string]any{"Id": "dir-1", "Name": "Mira Solis", "Type": "Director"},
			map[string]any{"Id": "wri-1", "Name": "Kenji Sato", "Type": "Writer"},
		)

		var detailUserID string
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
				switch endpoint {
				case "/Users":
					return jsonInto([]map[string]any{
						{"Id": "test-user-id", "Name": "mina"},
						{"Id": annaID, "Name": "anna"},
					}, dest)
				case "/Items/Signal Fires":
					return &jf.APIError{StatusCode: 400, Body: "invalid guid"}
				case "/Items/Harbor Lights":
					return &jf.APIError{StatusCode: 400, Body: "invalid guid"}
				case "/Items":
					term := params.Get("SearchTerm")
					switch term {
					case "Signal Fires":
						return jsonInto(map[string]any{
							"Items": []map[string]any{
								{"Id": validHexID, "Name": "Signal Fires", "Type": "Movie", "ProductionYear": 2023},
							},
							"TotalRecordCount": 1,
						}, dest)
					case "Harbor Lights":
						return jsonInto(map[string]any{
							"Items": []map[string]any{
								{"Id": "11111111111111111111111111111111", "Name": "Harbor Lights", "Type": "Movie", "ProductionYear": 1998},
								{"Id": "22222222222222222222222222222222", "Name": "Harbor Lights", "Type": "Movie", "ProductionYear": 2022},
							},
							"TotalRecordCount": 2,
						}, dest)
					default:
						return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
					}
				case "/Items/" + validHexID:
					detailUserID = params.Get("UserId")
					return jsonInto(map[string]any{
						"Id":     validHexID,
						"Name":   "Signal Fires",
						"Type":   "Movie",
						"People": people,
						"UserData": map[string]any{
							"Played":                false,
							"IsFavorite":            true,
							"PlayedPercentage":      25.0,
							"PlaybackPositionTicks": int64(18_000_000_000),
						},
					}, dest)
				case "/Items/" + validHexID + "/Collections":
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				default:
					return fmt.Errorf("unexpected endpoint %s", endpoint)
				}
			},
		}

		res := callTool(t, mc, "", "jellyfin_get_item", map[string]any{
			"item_id":      "Signal Fires (2023)",
			"user_id":      "anna",
			"people_limit": 25,
		})
		if res.IsError {
			t.Fatalf("unexpected error: %s", resultText(t, res))
		}
		out := structured[jf.DetailedItemOutput](t, res)
		if detailUserID != annaID {
			t.Errorf("detail UserId = %q, want %q", detailUserID, annaID)
		}
		if out.ID != validHexID || out.Name != "Signal Fires" {
			t.Errorf("resolved item = %s (%s), want Signal Fires (%s)", out.Name, out.ID, validHexID)
		}
		if out.UserData == nil || out.UserData.User != "anna" || out.UserData.ResumePosition != "0:30:00" {
			t.Errorf("user_data = %+v, want user=anna resume_position=0:30:00", out.UserData)
		}
		if len(out.People) != 22 || out.PeopleTruncated == nil || *out.PeopleTruncated {
			t.Errorf("people len=%d truncated=%v, want 22 and false", len(out.People), out.PeopleTruncated)
		}
		if rawText := resultText(t, res); strings.Contains(rawText, `"favorite":true,"genres"`) || strings.Contains(rawText, `"progress":"25%"`) {
			t.Errorf("top-level duplicate play state still present in JSON: %s", rawText)
		}

		ambig := callTool(t, mc, "", "jellyfin_get_item", map[string]any{"item_id": "Harbor Lights"})
		if !ambig.IsError {
			t.Fatalf("expected ambiguity error, got %s", resultText(t, ambig))
		}
		ambigTxt := resultText(t, ambig)
		if !strings.Contains(ambigTxt, "1998") || !strings.Contains(ambigTxt, "2022") || !strings.Contains(ambigTxt, "11111111111111111111111111111111") {
			t.Errorf("ambiguity error missing candidate years/IDs: %s", ambigTxt)
		}
	})
}

func TestBrowse_QueriesItemsWithUserIDParam(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gotEndpoint, gotParams = endpoint, params
			return jsonInto(map[string]any{
				"Items":            []map[string]any{{"Id": "m1", "Name": "Cropped 4K", "Type": "Movie", "Width": 3840, "Height": 1600}},
				"TotalRecordCount": 1,
			}, dest)
		},
	}

	out := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
		"genre": "Genre A",
	}))

	if gotEndpoint != "/Items" {
		t.Errorf("endpoint = %q, want /Items", gotEndpoint)
	}
	if got := gotParams.Get("UserId"); got != "test-user-id" {
		t.Errorf("UserId = %q, want test-user-id", got)
	}
	if got := gotParams.Get("Genres"); got != "Genre A" {
		t.Errorf("Genres = %q, want Genre A", got)
	}
	if got := gotParams.Get("Fields"); got != "Overview,Width,Height" {
		t.Errorf("Fields = %q, want Overview,Width,Height", got)
	}
	if len(out.Items) != 1 || out.Items[0].Resolution != "3840x1600" {
		t.Errorf("items = %+v, want resolution 3840x1600", out.Items)
	}
}

// A browse whose matches outrun its page says where the next page starts,
// and one that shows every match, or the last page of them, does not.
func TestBrowse_PagesWithNextStartIndex(t *testing.T) {
	for _, tt := range []struct {
		total    int
		args     map[string]any
		wantNext *int
	}{
		{7, map[string]any{"limit": 2, "start_index": 3}, ptr(5)},
		{7, map[string]any{"limit": 2, "start_index": -3}, ptr(2)},
		{5, map[string]any{"limit": 2, "start_index": 3}, nil},
		{2, map[string]any{"limit": 2}, nil},
	} {
		mc := &mockClient{getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{
				"Items":            []map[string]any{{"Id": "item-1", "Name": "Test Movie", "Type": "Movie"}, {"Id": "item-2", "Name": "Test Movie 2", "Type": "Movie"}},
				"TotalRecordCount": tt.total,
			}, dest)
		}}
		out := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", tt.args))
		if out.TotalCount != tt.total || out.Shown != 2 {
			t.Errorf("%v of %d: total_count = %d, shown = %d, want %d and 2", tt.args, tt.total, out.TotalCount, out.Shown, tt.total)
		}
		if (out.NextStartIndex == nil) != (tt.wantNext == nil) || (tt.wantNext != nil && *out.NextStartIndex != *tt.wantNext) {
			t.Errorf("%v of %d: next_start_index = %v, want %v", tt.args, tt.total, out.NextStartIndex, tt.wantNext)
		}
	}
}

// ptr returns a pointer to v.
func ptr[T any](v T) *T { return &v }

// A browse with no type leaves out the folders of the library's paths, which
// a recursive listing under a library includes; a typed browse asks for its
// type alone.
func TestBrowse_LeavesOutPathFolders(t *testing.T) {
	for _, tt := range []struct {
		args        map[string]any
		wantExclude string
	}{
		{map[string]any{"parent_id": "lib-1"}, "Folder"},
		{map[string]any{"parent_id": "lib-1", "type": "Folder"}, ""},
		{map[string]any{"min_date_created": "2026-01-01"}, "Folder"},
	} {
		var gotParams url.Values
		mc := &mockClient{getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
			gotParams = params
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		}}
		callTool(t, mc, "", "jellyfin_browse", tt.args)
		if got := gotParams.Get("ExcludeItemTypes"); got != tt.wantExclude {
			t.Errorf("%v: ExcludeItemTypes = %q, want %q", tt.args, got, tt.wantExclude)
		}
	}
}

func TestGetItem_QueriesItemWithUserIDParam(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint != "/Items/item-1/Collections" {
				gotEndpoint, gotParams = endpoint, params
			}
			return jsonInto(map[string]any{"Id": "item-1", "Name": "Test Movie", "Type": "Movie"}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_get_item", map[string]any{
		"item_id": "item-1",
	})

	if result.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, result))
	}
	if gotEndpoint != "/Items/item-1" {
		t.Errorf("endpoint = %q, want /Items/item-1", gotEndpoint)
	}
	if got := gotParams.Get("UserId"); got != "test-user-id" {
		t.Errorf("UserId = %q, want test-user-id", got)
	}
}

// getItemLibrary answers jellyfin_get_item for an item with an original
// language, two chapters, and one collection, and records the requests.
type getItemLibrary struct {
	requests      map[string]url.Values
	collectionErr error
	noCollections bool
}

func (l *getItemLibrary) client(version string) *mockClient {
	l.requests = map[string]url.Values{}
	return &mockClient{
		serverVersion: version,
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			l.requests[endpoint] = params
			switch endpoint {
			case "/Items/book-1":
				return jsonInto(map[string]any{
					"Id": "book-1", "Name": "Test Audiobook", "Type": "AudioBook",
					"OriginalLanguage": "fr",
					"Chapters": []map[string]any{
						{"Name": "Chapter 1", "StartPositionTicks": 0},
						{"Name": "Chapter 2", "StartPositionTicks": 37230000000},
					},
				}, dest)
			case "/Items/book-1/Collections":
				if l.collectionErr != nil {
					return l.collectionErr
				}
				if l.noCollections {
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "col-1", "Name": "Test Collection"}}, "TotalRecordCount": 1}, dest)
			}
			return fmt.Errorf("unexpected endpoint %s", endpoint)
		},
	}
}

// On Jellyfin 12, an item's details include its original language, its
// chapters with their start in ticks, and the collections that include it.
func TestGetItem_Jellyfin12Details(t *testing.T) {
	lib := &getItemLibrary{}
	out := structured[jf.DetailedItemOutput](t, callTool(t, lib.client("12.0.0"), "", "jellyfin_get_item", map[string]any{"item_id": "book-1"}))
	if out.OriginalLanguage != "fr" {
		t.Errorf("original_language = %q, want fr", out.OriginalLanguage)
	}
	wantChapters := []jf.ChapterInfo{{Name: "Chapter 1", Start: "0:00:00", StartTicks: 0}, {Name: "Chapter 2", Start: "1:02:03", StartTicks: 37230000000}}
	if !slices.Equal(out.Chapters, wantChapters) {
		t.Errorf("chapters = %+v, want %+v", out.Chapters, wantChapters)
	}
	if want := []jf.CollectionRef{{ID: "col-1", Name: "Test Collection"}}; out.IncludedInCollections == nil || !slices.Equal(*out.IncludedInCollections, want) {
		t.Errorf("included_in_collections = %+v, want %+v", out.IncludedInCollections, want)
	}
	if got := lib.requests["/Items/book-1/Collections"].Get("UserId"); got != "test-user-id" {
		t.Errorf("collections UserId = %q, want test-user-id", got)
	}
}

// Jellyfin 10.11 has no collections route, so none is requested; a failed
// request leaves the collections out, says so, and still returns the item.
func TestGetItem_CollectionsNeedJellyfin12(t *testing.T) {
	for _, tt := range []struct {
		name, version string
		err           error
		wantRequest   bool
		wantNote      bool
	}{
		{"10.11", "10.11.6", nil, false, false},
		{"a failed request", "12.1.0", fmt.Errorf("API error 500: failed"), true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lib := &getItemLibrary{collectionErr: tt.err}
			result := callTool(t, lib.client(tt.version), "", "jellyfin_get_item", map[string]any{"item_id": "book-1"})
			out := structured[jf.DetailedItemOutput](t, result)
			if _, requested := lib.requests["/Items/book-1/Collections"]; requested != tt.wantRequest {
				t.Errorf("collections requested = %v, want %v", requested, tt.wantRequest)
			}
			if out.IncludedInCollections != nil {
				t.Errorf("included_in_collections = %+v, want none", out.IncludedInCollections)
			}
			if got := hasNote(out.Notes, "The collections that include this item could not be listed") && hasNote(out.Notes, "API error 500"); got != tt.wantNote {
				t.Errorf("failure note present = %v, want %v: %v", got, tt.wantNote, out.Notes)
			}
			text := resultText(t, result)
			if strings.Contains(text, `"included_in_collections"`) {
				t.Errorf("the text lists collections that were not read: %s", text)
			}
			if got := strings.Contains(text, "The collections that include this item could not be listed") && strings.Contains(text, "API error 500"); got != tt.wantNote {
				t.Errorf("failure note shown = %v, want %v: %s", got, tt.wantNote, text)
			}
			if len(out.Chapters) != 2 || out.OriginalLanguage != "fr" {
				t.Errorf("the item's other details are missing: %+v", out)
			}
		})
	}
}

// On Jellyfin 12 an item in no collection says so with an empty list, and the
// item resource lists collections like the tool.
func TestGetItem_NoCollectionsIsAnEmptyList(t *testing.T) {
	lib := &getItemLibrary{noCollections: true}
	result := callTool(t, lib.client("12.1.0"), "", "jellyfin_get_item", map[string]any{"item_id": "book-1"})
	if out := structured[jf.DetailedItemOutput](t, result); out.IncludedInCollections == nil || len(*out.IncludedInCollections) != 0 {
		t.Errorf("included_in_collections = %v, want an empty list", out.IncludedInCollections)
	}
	if text := resultText(t, result); !strings.Contains(text, `"included_in_collections":[]`) {
		t.Errorf("want an empty list in the text: %s", text)
	}

	lib = &getItemLibrary{}
	read, err := newFullSession(t, lib.client("12.1.0")).ReadResource(t.Context(), &mcp.ReadResourceParams{URI: "jellyfin://items/book-1"})
	if err != nil {
		t.Fatal(err)
	}
	if text := read.Contents[0].Text; !strings.Contains(text, `"name":"Test Collection"`) {
		t.Errorf("the item resource does not list the collections: %s", text)
	}
}

func TestRecommendationsRecentlyPlayed_QueriesItemsWithUserIDParam(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gotEndpoint, gotParams = endpoint, params
			return jsonInto(map[string]any{
				"Items": []map[string]any{
					{"Id": "item-1", "Name": "Test Movie", "Type": "Movie", "UserData": map[string]any{"LastPlayedDate": "2026-01-02T03:04:05Z"}},
				},
				"TotalRecordCount": 1,
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
		"action": "recently_played",
	})

	out := structured[jf.RecommendationsOutput](t, result)
	if gotEndpoint != "/Items" {
		t.Errorf("endpoint = %q, want /Items", gotEndpoint)
	}
	if got := gotParams.Get("UserId"); got != "test-user-id" {
		t.Errorf("UserId = %q, want test-user-id", got)
	}
	if got := gotParams.Get("IsPlayed"); got != "true" {
		t.Errorf("IsPlayed = %q, want true", got)
	}
	if out.TotalCount == nil || *out.TotalCount != 1 || out.Items == nil || len(*out.Items) != 1 {
		t.Fatalf("want total_count 1 and one item, got %+v", out)
	}
	if got := (*out.Items)[0].LastPlayed; got != "2026-01-02T03:04:05Z" {
		t.Errorf("items[0].last_played = %q, want 2026-01-02T03:04:05Z", got)
	}
	if !slices.ContainsFunc(out.Notes, func(n string) bool { return strings.Contains(n, "manually marked played") }) {
		t.Errorf("expected marked-played note in %v", out.Notes)
	}
}

func TestItemExtras_UserScopedExtrasQueryItemWithUserIDParam(t *testing.T) {
	tests := []struct {
		action       string
		wantEndpoint string
		wantText     string
	}{
		{"special_features", "/Items/item-1/SpecialFeatures", "Special features (1)"},
		{"local_trailers", "/Items/item-1/LocalTrailers", "Local trailers (1)"},
	}
	for _, tt := range tests {
		t.Run(tt.action, func(t *testing.T) {
			var gotEndpoint string
			var gotParams url.Values
			mc := &mockClient{
				getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
					gotEndpoint, gotParams = endpoint, params
					return jsonInto([]map[string]any{
						{"Id": "extra-1", "Name": "Test Extra", "Type": "Video"},
					}, dest)
				},
			}

			result := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{
				"action":  tt.action,
				"item_id": "item-1",
			})

			text := resultText(t, result)
			if result.IsError {
				t.Fatalf("unexpected error: %s", text)
			}
			if gotEndpoint != tt.wantEndpoint {
				t.Errorf("endpoint = %q, want %s", gotEndpoint, tt.wantEndpoint)
			}
			if got := gotParams.Get("UserId"); got != "test-user-id" {
				t.Errorf("UserId = %q, want test-user-id", got)
			}
			if !strings.Contains(text, tt.wantText) {
				t.Errorf("expected %q in result, got: %s", tt.wantText, text)
			}
		})
	}
}

// createdLibrary is a fake /Items endpoint over items stored newest first by
// DateCreated. Like Jellyfin, it ignores parameters it does not know, honors
// StartIndex and Limit, and returns DateCreated only when Fields asks for it.
// Unless the request sorts by DateCreated descending, it lists items oldest
// first.
type createdLibrary struct {
	items    []map[string]any
	requests []url.Values
}

func (l *createdLibrary) client() *mockClient {
	return &mockClient{getFunc: l.get}
}

func (l *createdLibrary) get(_ context.Context, endpoint string, params url.Values, dest any) error {
	if endpoint != "/Items" {
		return fmt.Errorf("unexpected endpoint %s", endpoint)
	}
	sent, _ := url.ParseQuery(params.Encode())
	l.requests = append(l.requests, sent)

	ordered := l.items
	if params.Get("SortBy") != "DateCreated" || params.Get("SortOrder") != "Descending" {
		ordered = make([]map[string]any, 0, len(l.items))
		for i := len(l.items) - 1; i >= 0; i-- {
			ordered = append(ordered, l.items[i])
		}
	}
	start, _ := strconv.Atoi(params.Get("StartIndex"))
	limit := len(ordered)
	if params.Has("Limit") {
		limit, _ = strconv.Atoi(params.Get("Limit"))
	}
	withDate := slices.Contains(strings.Split(params.Get("Fields"), ","), "DateCreated")
	page := []map[string]any{}
	for i := start; i < len(ordered) && i < start+limit; i++ {
		item := maps.Clone(ordered[i])
		if !withDate {
			delete(item, "DateCreated")
		}
		page = append(page, item)
	}
	return jsonInto(map[string]any{"Items": page, "TotalRecordCount": len(ordered)}, dest)
}

// browseLibrary holds six movies, newest first, with DateCreated written in
// the forms Jellyfin emits.
func browseLibrary() *createdLibrary {
	return &createdLibrary{items: []map[string]any{
		{"Id": "item-1", "Name": "Test Movie 1", "Type": "Movie", "DateCreated": "2026-03-10T12:00:00.1234567Z"},
		{"Id": "item-2", "Name": "Test Movie 2", "Type": "Movie", "DateCreated": "2026-03-05T00:00:00.0000000Z"},
		{"Id": "item-3", "Name": "Test Movie 3", "Type": "Movie", "DateCreated": "2026-02-20T08:00:00.5Z"},
		{"Id": "item-4", "Name": "Test Movie 4", "Type": "Movie", "DateCreated": "2026-02-01T10:00:00Z"},
		{"Id": "item-5", "Name": "Test Movie 5", "Type": "Movie", "DateCreated": "2026-01-15T23:59:59.9999999Z"},
		{"Id": "item-6", "Name": "Test Movie 6", "Type": "Movie", "DateCreated": "2025-12-31T23:59:59.9999999"},
	}}
}

// browseIDs returns the item IDs of a jellyfin_browse result in order.
func browseIDs(t *testing.T, result *mcp.CallToolResult) []string {
	t.Helper()
	out := structured[jf.ItemListOutput](t, result)
	ids := make([]string, 0, len(out.Items))
	for _, it := range out.Items {
		ids = append(ids, it.ID)
	}
	return ids
}

// inZone sets the server's time zone for the rest of the test.
func inZone(t *testing.T, loc *time.Location) {
	saved := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = saved })
}

func TestBrowse_DateCreatedWindow(t *testing.T) {
	tests := []struct {
		name    string
		zone    *time.Location // the server's time zone; nil means UTC
		args    map[string]any
		wantIDs []string
	}{
		{
			name:    "min only, a date starts at midnight",
			args:    map[string]any{"min_date_created": "2026-03-05"},
			wantIDs: []string{"item-1", "item-2"},
		},
		{
			name:    "max only, a date includes the whole day",
			args:    map[string]any{"max_date_created": "2026-01-15"},
			wantIDs: []string{"item-5", "item-6"},
		},
		{
			name:    "both, with an exact timestamp",
			args:    map[string]any{"min_date_created": "2026-02-01T12:00:00Z", "max_date_created": "2026-03-05"},
			wantIDs: []string{"item-2", "item-3"},
		},
		{
			name:    "timestamp with an offset",
			args:    map[string]any{"min_date_created": "2026-02-20T09:00:00+02:00", "max_date_created": "2026-02-20T09:00:01+01:00"},
			wantIDs: []string{"item-3"},
		},
		{
			name:    "a date starts at midnight in the server's time zone",
			zone:    time.FixedZone("UTC-7", -7*60*60),
			args:    map[string]any{"min_date_created": "2026-03-05"},
			wantIDs: []string{"item-1"},
		},
		{
			name:    "a date ends at midnight in the server's time zone",
			zone:    time.FixedZone("UTC+9", 9*60*60),
			args:    map[string]any{"max_date_created": "2026-01-15"},
			wantIDs: []string{"item-6"},
		},
		{
			name:    "sort_by DateCreated is allowed",
			args:    map[string]any{"min_date_created": "2026-02-01", "sort_by": "DateCreated", "sort_order": "descending"},
			wantIDs: []string{"item-1", "item-2", "item-3", "item-4"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.zone == nil {
				tt.zone = time.UTC
			}
			inZone(t, tt.zone)
			lib := browseLibrary()
			result := callTool(t, lib.client(), "", "jellyfin_browse", tt.args)
			if got := browseIDs(t, result); !slices.Equal(got, tt.wantIDs) {
				t.Errorf("items = %v, want %v", got, tt.wantIDs)
			}
			out := structured[jf.ItemListOutput](t, result)
			// Every case fits in one page, so the total is what is shown.
			if want := len(tt.wantIDs); out.TotalCount != want || out.Shown != want || out.NextStartIndex != nil {
				t.Errorf("total_count = %d, shown = %d, next_start_index = %v, want %d, %d, and none", out.TotalCount, out.Shown, out.NextStartIndex, want, want)
			}
			for _, item := range out.Items {
				if item.DateAdded == "" {
					t.Errorf("item %s has no date_added", item.ID)
				}
			}
			if out.TotalIsLowerBound {
				t.Errorf("total_is_lower_bound is set for a scan that reached the end of the list")
			}
			for _, q := range lib.requests {
				if q.Has("MinDateCreated") || q.Has("MaxDateCreated") {
					t.Errorf("sent a creation-date parameter /Items does not have: %v", q)
				}
				if q.Get("UserId") != "test-user-id" {
					t.Errorf("UserId = %q, want test-user-id", q.Get("UserId"))
				}
			}
		})
	}
}

// date_added is the day in the server's time zone, the zone the window is
// read in, so an item inside a one-day window is labeled with that day.
func TestBrowse_DateAddedIsTheDayOfTheWindow(t *testing.T) {
	inZone(t, time.FixedZone("UTC-7", -7*60*60))
	result := callTool(t, browseLibrary().client(), "", "jellyfin_browse", map[string]any{
		"min_date_created": "2026-03-04",
		"max_date_created": "2026-03-04",
	})
	if got, want := browseIDs(t, result), []string{"item-2"}; !slices.Equal(got, want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
	out := structured[jf.ItemListOutput](t, result)
	if got := out.Items[0].DateAdded; got != "2026-03-04" {
		t.Errorf("date_added = %q, want 2026-03-04", got)
	}
}

// Where daylight saving time starts at midnight, the day starts at 01:00. In
// Santiago on 2023-09-03 the clocks moved from 00:00 -04 to 01:00 -03, so the
// day before ends at 04:00 UTC.
func TestBrowse_DateWindowWhereClocksSkipMidnight(t *testing.T) {
	loc, err := time.LoadLocation("America/Santiago")
	if err != nil {
		t.Fatal(err)
	}
	inZone(t, loc)
	library := func() *createdLibrary {
		return &createdLibrary{items: []map[string]any{
			{"Id": "day-3", "Name": "Test Movie 1", "Type": "Movie", "DateCreated": "2023-09-03T04:30:00Z"}, // 01:30 -03
			{"Id": "day-2", "Name": "Test Movie 2", "Type": "Movie", "DateCreated": "2023-09-03T03:30:00Z"}, // 23:30 -04 the day before
		}}
	}
	for _, tt := range []struct {
		args    map[string]any
		wantIDs []string
	}{
		{map[string]any{"min_date_created": "2023-09-03"}, []string{"day-3"}},
		{map[string]any{"max_date_created": "2023-09-02"}, []string{"day-2"}},
	} {
		result := callTool(t, library().client(), "", "jellyfin_browse", tt.args)
		if got := browseIDs(t, result); !slices.Equal(got, tt.wantIDs) {
			t.Errorf("%v: items = %v, want %v", tt.args, got, tt.wantIDs)
		}
	}
}

// languageLibrary answers /Items with no items unless found is set, and
// /Items/Filters2 with the languages the library has. It records requests by
// endpoint.
type languageLibrary struct {
	found    bool
	requests map[string][]url.Values
}

func (l *languageLibrary) client(version string) *mockClient {
	l.requests = map[string][]url.Values{}
	return &mockClient{
		serverVersion: version,
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			sent, _ := url.ParseQuery(params.Encode())
			l.requests[endpoint] = append(l.requests[endpoint], sent)
			switch endpoint {
			case "/Items":
				items := []map[string]any{}
				if l.found {
					items = append(items, map[string]any{"Id": "item-1", "Name": "Test Movie", "Type": "Movie", "DateCreated": "2026-03-10T12:00:00Z"})
				}
				return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
			case "/Items/Filters2":
				return jsonInto(map[string]any{
					"AudioLanguages":    []map[string]any{{"Name": "English (eng)", "Value": "eng"}, {"Name": "Greek, Modern (1453-) (gre)", "Value": "gre"}, {"Name": "xyz", "Value": "xyz"}},
					"SubtitleLanguages": []map[string]any{{"Name": "Spanish (spa)", "Value": "spa"}},
				}, dest)
			}
			return fmt.Errorf("unexpected endpoint %s", endpoint)
		},
	}
}

// Language filters are sent to Jellyfin 12 as trimmed comma-separated codes.
func TestBrowse_LanguageFilters(t *testing.T) {
	lib := &languageLibrary{found: true}
	result := callTool(t, lib.client("12.0.0"), "", "jellyfin_browse", map[string]any{
		"audio_languages":    " eng, jpn ,",
		"subtitle_languages": "spa",
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, result))
	}
	q := lib.requests["/Items"][0]
	if q.Get("AudioLanguages") != "eng,jpn" || q.Get("SubtitleLanguages") != "spa" {
		t.Errorf("sent AudioLanguages %q and SubtitleLanguages %q, want eng,jpn and spa", q.Get("AudioLanguages"), q.Get("SubtitleLanguages"))
	}
	if _, asked := lib.requests["/Items/Filters2"]; asked {
		t.Error("asked for the library's languages although items matched")
	}
}

// The size filters reach Jellyfin as its pixel bounds, and a bound that is not
// a positive number is refused before any request is sent.
func TestBrowse_VideoSizeFilters(t *testing.T) {
	var got url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			got = params
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}
	result := callTool(t, mc, "", "jellyfin_browse", map[string]any{
		"type": "Movie", "min_height": 240, "max_height": 576, "min_width": 320, "max_width": 1024,
	})
	if result.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, result))
	}
	for param, want := range map[string]string{"MinHeight": "240", "MaxHeight": "576", "MinWidth": "320", "MaxWidth": "1024"} {
		if got.Get(param) != want {
			t.Errorf("%s = %q, want %q", param, got.Get(param), want)
		}
	}

	got = nil
	callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Movie"})
	for _, param := range []string{"MinHeight", "MaxHeight", "MinWidth", "MaxWidth"} {
		if got.Has(param) {
			t.Errorf("%s sent although no size filter was given", param)
		}
	}
}

func TestBrowse_HDAndFourKFilters(t *testing.T) {
	var got url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
			got = params
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}
	mustBrowse := func(args map[string]any) {
		t.Helper()
		got = nil
		if res := callTool(t, mc, "", "jellyfin_browse", args); res.IsError {
			t.Fatalf("%v: %s", args, resultText(t, res))
		}
		if got == nil {
			t.Fatalf("%v: /Items was not called", args)
		}
	}
	mustBrowse(map[string]any{"type": "Movie", "is_hd": false})
	if got.Get("IsHD") != "false" || got.Has("Is4K") {
		t.Errorf("sent IsHD %q and Is4K %q, want false and none", got.Get("IsHD"), got.Get("Is4K"))
	}
	mustBrowse(map[string]any{"type": "Movie", "is_4k": true})
	if got.Get("Is4K") != "true" || got.Has("IsHD") || got.Has("MinWidth") {
		t.Errorf("sent Is4K %q IsHD %q MinWidth %q, want true and none", got.Get("Is4K"), got.Get("IsHD"), got.Get("MinWidth"))
	}
	mustBrowse(map[string]any{"type": "Series", "is_hd": false})
	if got.Has("MinWidth") {
		t.Error("MinWidth sent for a series, which has no width of its own")
	}
	mustBrowse(map[string]any{"type": " Series ", "is_hd": false})
	if got.Has("MinWidth") || got.Get("IncludeItemTypes") != "Series" {
		t.Errorf("padded Series sent MinWidth=%v IncludeItemTypes=%q", got.Has("MinWidth"), got.Get("IncludeItemTypes"))
	}
	mustBrowse(map[string]any{"type": "Series, series", "is_hd": false})
	if got.Has("MinWidth") || got.Get("IncludeItemTypes") != "Series" {
		t.Errorf("repeated Series sent MinWidth=%v IncludeItemTypes=%q", got.Has("MinWidth"), got.Get("IncludeItemTypes"))
	}
	mustBrowse(map[string]any{"type": "Series", "is_hd": true, "is_4k": true})
	if got.Get("IsHD") != "true" || got.Get("Is4K") != "true" {
		t.Errorf("sent IsHD %q and Is4K %q, want true and true", got.Get("IsHD"), got.Get("Is4K"))
	}
	mustBrowse(map[string]any{"type": "Movie"})
	if got.Has("IsHD") || got.Has("Is4K") {
		t.Error("IsHD or Is4K sent although neither was given")
	}
}

func TestBrowse_VideoSizeFiltersRefuseNonPositiveBounds(t *testing.T) {
	for _, name := range []string{"min_height", "max_height", "min_width", "max_width"} {
		for _, val := range []int{0, -10} {
			t.Run(fmt.Sprintf("%s=%d", name, val), func(t *testing.T) {
				requests := 0
				mc := &mockClient{
					getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
						if endpoint == "/Items" {
							requests++
						}
						return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
					},
				}
				result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Movie", name: val})
				if text := resultText(t, result); !result.IsError || !strings.Contains(text, name+" must be a positive number") {
					t.Errorf("got %s", text)
				}
				if requests != 0 {
					t.Errorf("%d item requests were sent", requests)
				}
			})
		}
	}
}

func TestBrowse_VideoSizeFiltersRefuseInvertedBounds(t *testing.T) {
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"width":  {map[string]any{"type": "Movie", "min_width": 1920, "max_width": 720}, "min_width (1920) is greater than max_width (720)"},
		"height": {map[string]any{"type": "Movie", "min_height": 1080, "max_height": 576}, "min_height (1080) is greater than max_height (576)"},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			mc := &mockClient{
				getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
					if endpoint == "/Items" {
						requests++
					}
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				},
			}
			result := callTool(t, mc, "", "jellyfin_browse", tc.args)
			if text := resultText(t, result); !result.IsError || !strings.Contains(text, tc.want) {
				t.Errorf("got %s", text)
			}
			if requests != 0 {
				t.Errorf("%d item requests were sent", requests)
			}
		})
	}
	var got url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
			got = params
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}
	if result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Movie", "min_width": 1920, "max_width": 1920, "min_height": 1080, "max_height": 1080}); result.IsError {
		t.Errorf("equal bounds refused: %s", resultText(t, result))
	}
	for param, want := range map[string]string{"MinWidth": "1920", "MaxWidth": "1920", "MinHeight": "1080", "MaxHeight": "1080"} {
		if got.Get(param) != want {
			t.Errorf("%s = %q, want %q", param, got.Get(param), want)
		}
	}
}

// group_by_series lists each show once with the episodes that match and the
// episodes it has. A title that Jellyfin lists twice counts once, and the
// second scan for the totals leaves the size filters out.
func TestBrowse_GroupBySeries(t *testing.T) {
	ep := func(id, seriesID, series string) map[string]any {
		return map[string]any{"Id": id, "SeriesId": seriesID, "SeriesName": series, "Type": "Episode"}
	}
	var scans []url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint != "/Items" {
				return jsonInto(map[string]any{}, dest)
			}
			scans = append(scans, params)
			items := []map[string]any{
				ep("e1", "s-b", "Show B"), ep("e2", "s-b", "Show B"), ep("e2", "s-b", "Show B"),
				ep("e3", "s-a", "show A"),
			}
			if params.Get("MaxHeight") == "" {
				items = append(items, ep("e4", "s-a", "show A"), ep("e5", "s-a", "show A"), ep("e6", "s-c", "Show C"))
			}
			return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
		},
	}
	result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "max_height": 576, "group_by_series": true})
	if result.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, result))
	}
	out := structured[jf.ItemListOutput](t, result)
	if out.TotalCount != 2 || len(out.Items) != 2 {
		t.Fatalf("got %d series (%d listed), want 2: %+v", out.TotalCount, len(out.Items), out.Items)
	}
	a, b := out.Items[0], out.Items[1]
	if a.ID != "s-a" || a.Name != "show A" || a.Type != "Series" || a.MatchingEpisodes != 1 || a.TotalEpisodes != 3 {
		t.Errorf("first = %+v, want s-a, show A, Series, 1 of 3", a)
	}
	if b.ID != "s-b" || b.MatchingEpisodes != 2 || b.TotalEpisodes != 2 {
		t.Errorf("second = %+v, want s-b with 2 matching of 2 (the repeated e2 counts once)", b)
	}
	if !hasNote(out.Notes, "Each series appears once. matching_episodes counts") || !hasNote(out.Notes, "available episodes under the filters other than video resolution") {
		t.Errorf("notes = %q, want series count explanation", out.Notes)
	}
	if len(scans) != 2 || scans[0].Get("MaxHeight") != "576" || scans[0].Get("MinHeight") != "1" || scans[1].Has("MaxHeight") || scans[1].Has("MinHeight") {
		t.Errorf("scans = %v, want one with MaxHeight=576/MinHeight=1 and one without either", scans)
	}
}

func TestBrowse_GroupBySeriesPages(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			items := []map[string]any{
				{"Id": "e3", "SeriesId": "s-2", "SeriesName": "Show A"},
				{"Id": "e1", "SeriesId": "s-1", "SeriesName": "Show A"},
				{"Id": "e2", "SeriesId": "s-case", "SeriesName": "show A"},
				{"Id": "e4", "SeriesId": "s-b", "SeriesName": "Show B"},
			}
			return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
		},
	}
	p1 := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "group_by_series": true, "limit": 2, "start_index": -5}))
	if p1.TotalCount != 4 || p1.Shown != 2 || p1.NextStartIndex == nil || *p1.NextStartIndex != 2 {
		t.Fatalf("page 1: got %+v, want 4 series, 2 shown, next page at 2", p1)
	}
	if p1.Items[0].ID != "s-1" || p1.Items[1].ID != "s-2" {
		t.Errorf("tie-break on equal Name: got %+v, want s-1 then s-2 before lowercase show A", p1.Items)
	}

	p2 := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "group_by_series": true, "limit": 2, "start_index": 2}))
	if p2.TotalCount != 4 || p2.Shown != 2 || p2.NextStartIndex != nil || p2.Items[0].ID != "s-case" || p2.Items[1].ID != "s-b" {
		t.Errorf("page 2: got %+v, want s-case and s-b with no next page", p2)
	}

	past := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "group_by_series": true, "limit": 2, "start_index": 10}))
	if past.TotalCount != 4 || past.Shown != 0 || past.Items == nil || len(past.Items) != 0 || past.NextStartIndex != nil || !hasNote(past.Notes, "Each series appears once") {
		t.Errorf("past end: got %+v", past)
	}
}

// Without a size bound the matching episodes are all the episodes, so one
// scan serves both counts; with one, the totals scan keeps every filter except the size ones. A maximum
// also sends a minimum of 1, and the totals scan drops that too.
func TestBrowse_GroupBySeriesScans(t *testing.T) {
	run := func(args map[string]any) ([]url.Values, jf.ItemListOutput) {
		var scans []url.Values
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
				if endpoint != "/Items" {
					return nil
				}
				scans = append(scans, params)
				items := []map[string]any{
					{"Id": "e1", "SeriesId": "s1", "SeriesName": ""},
					{"Id": "e1b", "SeriesId": "s1", "SeriesName": "Show A"},
					{"Id": "e2", "Name": "No series"},
					{"SeriesId": "s1", "SeriesName": "Show A"},
				}
				return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
			},
		}
		result := callTool(t, mc, "", "jellyfin_browse", args)
		if result.IsError {
			t.Fatalf("unexpected error: %s", resultText(t, result))
		}
		return scans, structured[jf.ItemListOutput](t, result)
	}

	scans, out := run(map[string]any{"type": "Episode", "group_by_series": true})
	if len(scans) != 1 || scans[0].Get("IsMissing") != "false" || scans[0].Has("Fields") {
		t.Errorf("without a size bound: %d scans (%v), want 1 with IsMissing=false and no Fields", len(scans), scans)
	}
	if out.TotalCount != 1 || len(out.Items) != 1 || out.Items[0].Name != "Show A" || out.Items[0].MatchingEpisodes != 2 {
		t.Errorf("orphan/id-less handling and name backfill: got %+v, want 1 series 'Show A' with 2 episodes", out)
	}

	for _, soloSize := range []map[string]any{
		{"min_height": 720},
		{"min_width": 1280},
		{"is_4k": true},
	} {
		args := map[string]any{"type": "Episode", "group_by_series": true}
		maps.Copy(args, soloSize)
		if s, _ := run(args); len(s) != 2 || s[1].Has("MinHeight") || s[1].Has("MinWidth") || s[1].Has("Is4K") {
			t.Errorf("%v: scans = %v, want 2 scans with size param stripped on the second", soloSize, s)
		}
	}

	scans, _ = run(map[string]any{"type": "Episode", "group_by_series": true, "max_width": 720, "max_height": 576, "is_hd": false, "parent_id": "lib-1", "is_played": false})
	if len(scans) != 2 {
		t.Fatalf("%d scans with a size bound, want 2", len(scans))
	}
	for i, want := range []bool{true, false} {
		for _, param := range []string{"MaxWidth", "MinWidth", "MaxHeight", "MinHeight", "IsHD"} {
			if scans[i].Has(param) != want {
				t.Errorf("scan %d %s present = %v, want %v", i, param, scans[i].Has(param), want)
			}
		}
		if scans[i].Get("EnableImages") != "false" || scans[i].Get("EnableUserData") != "false" || scans[i].Get("IsMissing") != "false" || scans[i].Has("Fields") {
			t.Errorf("scan %d did not set IsMissing=false, drop Fields, and turn off images and user data: %v", i, scans[i])
		}
		if scans[i].Get("ParentId") != "lib-1" || scans[i].Get("IsPlayed") != "false" || scans[i].Get("IncludeItemTypes") != "Episode" {
			t.Errorf("scan %d lost a filter: %v", i, scans[i])
		}
	}
}

func TestBrowse_GroupBySeriesWithNoMatches(t *testing.T) {
	scans := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			scans++
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}
	result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "group_by_series": true, "max_width": 100})
	if result.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, result))
	}
	out := structured[jf.ItemListOutput](t, result)
	if out.TotalCount != 0 || len(out.Items) != 0 || len(out.Notes) != 0 {
		t.Errorf("got %+v, want no series and no notes", out)
	}
	if scans != 1 {
		t.Errorf("%d scans, want 1: with no matching series there are no totals to look up", scans)
	}

	lib := &languageLibrary{}
	langOut := structured[jf.ItemListOutput](t, callTool(t, lib.client("12.1.0"), "", "jellyfin_browse", map[string]any{
		"type": "Episode", "group_by_series": true, "audio_languages": "fre,fre",
	}))
	if !hasNote(langOut.Notes, "No item here has audio tracks in fre. The audio languages here are") || hasNote(langOut.Notes, "Each series appears once") {
		t.Errorf("empty language match notes = %q", langOut.Notes)
	}
}

// A failed scan, whichever one, is an error and not a list built from half
// the episodes.
func TestBrowse_GroupBySeriesScanFailure(t *testing.T) {
	for failOn := 1; failOn <= 2; failOn++ {
		t.Run(fmt.Sprintf("scan %d", failOn), func(t *testing.T) {
			scans := 0
			mc := &mockClient{
				getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
					scans++
					if scans == failOn {
						return errors.New("server unavailable")
					}
					items := []map[string]any{{"Id": "e1", "SeriesId": "s1", "SeriesName": "Show A"}}
					return jsonInto(map[string]any{"Items": items, "TotalRecordCount": 1}, dest)
				},
			}
			result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "group_by_series": true, "max_width": 720})
			if text := resultText(t, result); !result.IsError || !strings.Contains(text, "server unavailable") {
				t.Errorf("got %s", text)
			}
		})
	}
}

// A maximum alone would pass videos that Jellyfin could not measure, which it
// records as 0 wide and 0 tall, so the matching minimum of 1 goes with it. A
// minimum the caller gave stays.
func TestBrowse_MaximumComesWithMinimumOfOne(t *testing.T) {
	for name, tc := range map[string]struct {
		args                                     map[string]any
		minWidth, maxWidth, minHeight, maxHeight string
	}{
		"max width":                {map[string]any{"max_width": 720}, "1", "720", "", ""},
		"max height":               {map[string]any{"max_height": 576}, "", "", "1", "576"},
		"given minimums":           {map[string]any{"max_width": 720, "min_width": 300, "max_height": 576, "min_height": 200}, "300", "720", "200", "576"},
		"minimum only":             {map[string]any{"min_width": 1280}, "1280", "", "", ""},
		"standard definition":      {map[string]any{"is_hd": false}, "1", "", "", ""},
		"standard definition, min": {map[string]any{"is_hd": false, "min_width": 300}, "300", "", "", ""},
		"HD":                       {map[string]any{"is_hd": true}, "", "", "", ""},
		"4K":                       {map[string]any{"is_4k": true}, "", "", "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var got url.Values
			mc := &mockClient{
				getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
					got = params
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				},
			}
			args := map[string]any{"type": "Movie"}
			maps.Copy(args, tc.args)
			if res := callTool(t, mc, "", "jellyfin_browse", args); res.IsError {
				t.Fatalf("unexpected error: %s", resultText(t, res))
			}
			if got == nil {
				t.Fatal("/Items was not called")
			}
			for param, want := range map[string]string{"MinWidth": tc.minWidth, "MaxWidth": tc.maxWidth, "MinHeight": tc.minHeight, "MaxHeight": tc.maxHeight} {
				if got.Get(param) != want {
					t.Errorf("%s = %q, want %q", param, got.Get(param), want)
				}
			}
		})
	}
}

func TestBrowse_RefusesFourKFalse(t *testing.T) {
	requests := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Items" {
				requests++
			}
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}
	for _, args := range []map[string]any{
		{"type": "Movie", "is_4k": false},
		{"type": "Movie", "is_hd": true, "is_4k": false},
	} {
		result := callTool(t, mc, "", "jellyfin_browse", args)
		if text := resultText(t, result); !result.IsError || !strings.Contains(text, "is_4k=false matches nothing") || !strings.Contains(text, "is_hd=true") {
			t.Errorf("%v: got %s", args, text)
		}
	}
	if requests != 0 {
		t.Errorf("%d item requests were sent", requests)
	}
}

// Jellyfin records no video for songs, folders, seasons, and the like, so a
// size filter on them, or on no type at all, would count them all.
func TestBrowse_SizeFiltersNeedATypeWithVideo(t *testing.T) {
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"max width, no type":    {map[string]any{"max_width": 720}, "need type=Movie, Episode, MusicVideo, or Video"},
		"min height, no type":   {map[string]any{"min_height": 720}, "need type=Movie, Episode, MusicVideo, or Video"},
		"max height, no type":   {map[string]any{"max_height": 576}, "need type=Movie, Episode, MusicVideo, or Video"},
		"width on audio":        {map[string]any{"type": "Audio", "max_width": 720}, "need type=Movie, Episode, MusicVideo, or Video"},
		"width on a series":     {map[string]any{"type": "Series", "max_width": 720}, "group_by_series=true"},
		"width on movie+series": {map[string]any{"type": "Movie,Series", "max_width": 720}, "group_by_series=true"},
		"width on a season":     {map[string]any{"type": "Season", "min_width": 720}, "group_by_series=true"},
		"is_hd, no type":        {map[string]any{"is_hd": false}, "or type=Series on its own on Jellyfin 12 or later"},
		"is_4k, no type":        {map[string]any{"is_4k": true}, "or type=Series on its own on Jellyfin 12 or later"},
		"is_hd on a box set":    {map[string]any{"type": "BoxSet", "is_hd": true}, "or type=Series on its own on Jellyfin 12 or later"},
		"is_hd with a width":    {map[string]any{"type": "Series", "is_hd": true, "max_width": 720}, "group_by_series=true"},
		"video + audio types":   {map[string]any{"type": "Movie,Audio", "is_hd": false}, "or type=Series on its own on Jellyfin 12 or later"},
		"video + series":        {map[string]any{"type": "Movie,Series", "is_hd": false}, "type=Series cannot be combined with other types"},
		"empty comma list":      {map[string]any{"type": " , ", "is_hd": false}, `type has no item types: " , "`},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			mc := &mockClient{
				getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
					if endpoint == "/Items" {
						requests++
					}
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				},
			}
			result := callTool(t, mc, "", "jellyfin_browse", tc.args)
			if text := resultText(t, result); !result.IsError || !strings.Contains(text, tc.want) {
				t.Errorf("got %s", text)
			}
			if requests != 0 {
				t.Errorf("%d item requests were sent", requests)
			}
		})
	}
	for _, tc := range []struct{ given, want string }{
		{"Movie", "Movie"},
		{"Episode", "Episode"},
		{"MusicVideo", "MusicVideo"},
		{"Video", "Video"},
		{"movie", "movie"},
		{" Movie ", "Movie"},
		{"Movie,Episode", "Movie,Episode"},
		{"Movie, Episode, MusicVideo", "Movie,Episode,MusicVideo"},
	} {
		var gotTypes string
		mc := &mockClient{
			getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
				gotTypes = params.Get("IncludeItemTypes")
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
			},
		}
		if result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": tc.given, "max_width": 720, "is_hd": false}); result.IsError {
			t.Errorf("type %q refused: %s", tc.given, resultText(t, result))
		} else if gotTypes != tc.want {
			t.Errorf("type %q sent IncludeItemTypes=%q, want %q", tc.given, gotTypes, tc.want)
		}
	}
}

// Before Jellyfin 12 a series has a width of 0 of its own, so is_hd and
// is_4k on one would list every show as standard definition.
func TestBrowse_HDAndFourKOnSeriesNeedJellyfin12(t *testing.T) {
	for _, args := range []map[string]any{
		{"type": "Series", "is_hd": false},
		{"type": "Series", "is_4k": true},
	} {
		requests := 0
		mc := &mockClient{
			serverVersion: "10.11.6",
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if endpoint == "/Items" {
					requests++
				}
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
			},
		}
		result := callTool(t, mc, "", "jellyfin_browse", args)
		if text := resultText(t, result); !result.IsError || !strings.Contains(text, "need Jellyfin 12 or later. This server runs Jellyfin 10.11.6.") {
			t.Errorf("%v on 10.11: got %s", args, text)
		}
		if requests != 0 {
			t.Errorf("%v on 10.11 browsed anyway", args)
		}
	}
	// Episodes need no version: they have video of their own.
	mc := &mockClient{
		serverVersion: "10.11.6",
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}
	if result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "is_hd": false}); result.IsError {
		t.Errorf("episodes on 10.11: %s", resultText(t, result))
	}
}

// When the server's version cannot be read, a series filter is refused with
// the reason, and not sent to a server that may answer it wrongly.
func TestBrowse_HDOnSeriesRefusedWhenVersionUnreadable(t *testing.T) {
	requests := 0
	mc := &mockClient{
		serverVersion: "not a version",
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Items" {
				requests++
			}
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}
	result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Series", "is_hd": false})
	if text := resultText(t, result); !result.IsError || !strings.Contains(text, "need Jellyfin 12 or later, and the server's version could not be read") {
		t.Errorf("got %s", text)
	}
	if requests != 0 {
		t.Errorf("%d item requests were sent", requests)
	}
}

// When the filter is is_hd, the totals scan has to leave it out, or a show
// with three standard-definition episodes of 40 reports three of three.
func TestBrowse_GroupBySeriesTotalsIgnoreHD(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
			items := []map[string]any{{"Id": "e1", "SeriesId": "s1", "SeriesName": "Show A"}, {"Id": "e2", "SeriesId": "s1", "SeriesName": "Show A"}, {"Id": "e3", "SeriesId": "s1", "SeriesName": "Show A"}}
			if !params.Has("IsHD") {
				for i := 4; i <= 40; i++ {
					items = append(items, map[string]any{"Id": fmt.Sprintf("e%d", i), "SeriesId": "s1", "SeriesName": "Show A"})
				}
			}
			return jsonInto(map[string]any{"Items": items, "TotalRecordCount": len(items)}, dest)
		},
	}
	out := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "is_hd": false, "group_by_series": true}))
	if len(out.Items) != 1 || out.Items[0].MatchingEpisodes != 3 || out.Items[0].TotalEpisodes != 40 {
		t.Errorf("got %+v, want one series with 3 of 40 episodes", out.Items)
	}
}

// Progress notifications across both group_by_series scans strictly increase,
// as MCP's notifications/progress requires.
func TestBrowse_GroupBySeriesProgressStrictlyIncreases(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint != "/Items" {
				return jsonInto(map[string]any{}, dest)
			}
			start, _ := strconv.Atoi(params.Get("StartIndex"))
			id := fmt.Sprintf("e-%d", start)
			return jsonInto(map[string]any{
				"Items":            []map[string]any{{"Id": id, "SeriesId": "s1", "SeriesName": "Show A"}},
				"TotalRecordCount": 2,
			}, dest)
		},
	}
	var mu sync.Mutex
	var progress []float64
	var messages []string
	cs := newClientSession(t, mc, "discovery", &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			mu.Lock()
			defer mu.Unlock()
			progress = append(progress, req.Params.Progress)
			messages = append(messages, req.Params.Message)
		},
	}, nil)
	res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name:      "jellyfin_browse",
		Arguments: map[string]any{"type": "Episode", "is_hd": false, "group_by_series": true},
		Meta:      mcp.Meta{"progressToken": "scan-1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError {
		t.Fatalf("unexpected error: %s", resultText(t, res))
	}
	mu.Lock()
	gotProgress := slices.Clone(progress)
	gotMessages := slices.Clone(messages)
	mu.Unlock()
	if !slices.Equal(gotProgress, []float64{0, 1, 2, 3}) {
		t.Errorf("progress = %v (%v), want [0 1 2 3]", gotProgress, gotMessages)
	}
	if len(gotMessages) == 4 && (!strings.Contains(gotMessages[0], "matching episodes") || !strings.Contains(gotMessages[2], "all episodes")) {
		t.Errorf("messages = %q, want matching episodes then all episodes", gotMessages)
	}
}

// On Jellyfin 12, is_hd and is_4k can return alternate versions and additional
// parts under their own IDs while the unfiltered totals scan returns only
// primary episodes: total_episodes neither drops below matching_episodes when
// one episode returns several versions nor double-counts when a 4K primary and
// its HD alternate have distinct IDs.
func TestBrowse_GroupBySeriesAlternateVersionsOnJellyfin12(t *testing.T) {
	items := func(_ context.Context, _ string, params url.Values, dest any) error {
		var rows []map[string]any
		if params.Has("IsHD") || params.Has("Is4K") {
			// Show A: 1 episode with two matching HD versions (e1, e1-alt).
			// Show B: 2 episodes with 4K primaries (b1, b2); b1 has an HD alternate (b1-hd).
			rows = []map[string]any{
				{"Id": "e1", "SeriesId": "s1", "SeriesName": "Show A"},
				{"Id": "e1-alt", "SeriesId": "s1", "SeriesName": "Show A"},
				{"Id": "b1-hd", "SeriesId": "s2", "SeriesName": "Show B"},
			}
		} else {
			rows = []map[string]any{
				{"Id": "e1", "SeriesId": "s1", "SeriesName": "Show A"},
				{"Id": "b1", "SeriesId": "s2", "SeriesName": "Show B"},
				{"Id": "b2", "SeriesId": "s2", "SeriesName": "Show B"},
			}
		}
		return jsonInto(map[string]any{"Items": rows, "TotalRecordCount": len(rows)}, dest)
	}
	out := structured[jf.ItemListOutput](t, callTool(t, &mockClient{serverVersion: "12.2.0", getFunc: items}, "", "jellyfin_browse", map[string]any{
		"type": "Episode", "is_hd": true, "group_by_series": true,
	}))
	if len(out.Items) != 2 ||
		out.Items[0].MatchingEpisodes != 2 || out.Items[0].TotalEpisodes != 2 ||
		out.Items[1].MatchingEpisodes != 1 || out.Items[1].TotalEpisodes != 2 {
		t.Errorf("got %+v, want Show A (2/2) and Show B (1/2, not 1/3)", out.Items)
	}
	if !hasNote(out.Notes, "counts once per matching version or part") {
		t.Errorf("notes = %q, want Jellyfin 12 per-version episode note", out.Notes)
	}

	for _, extra := range []map[string]any{
		{"has_subtitles": true},
		{"audio_languages": "eng"},
		{"subtitle_languages": "eng"},
		{"is_4k": true},
	} {
		args := map[string]any{"type": "Episode", "group_by_series": true}
		maps.Copy(args, extra)
		got := structured[jf.ItemListOutput](t, callTool(t, &mockClient{serverVersion: "12.2.0", getFunc: items}, "", "jellyfin_browse", args))
		if !hasNote(got.Notes, "counts once per matching version or part") {
			t.Errorf("%v: notes = %q, want Jellyfin 12 per-version episode note", extra, got.Notes)
		}
	}

	out10 := structured[jf.ItemListOutput](t, callTool(t, &mockClient{serverVersion: "10.11.6", getFunc: items}, "", "jellyfin_browse", map[string]any{
		"type": "Episode", "is_hd": false, "group_by_series": true,
	}))
	if hasNote(out10.Notes, "counts once per matching version or part") {
		t.Errorf("10.11 notes = %q, want no Jellyfin 12 note", out10.Notes)
	}

	outWidth := structured[jf.ItemListOutput](t, callTool(t, &mockClient{serverVersion: "12.2.0", getFunc: items}, "", "jellyfin_browse", map[string]any{
		"type": "Episode", "max_width": 720, "group_by_series": true,
	}))
	if hasNote(outWidth.Notes, "counts once per matching version or part") {
		t.Errorf("max_width notes = %q, want no per-version note", outWidth.Notes)
	}
}

func TestBrowse_GroupBySeriesRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		args map[string]any
		want string
	}{
		"not episodes":    {map[string]any{"type": "Movie", "group_by_series": true}, "needs type=Episode"},
		"multiple types":  {map[string]any{"type": "Movie,Episode", "group_by_series": true}, "needs type=Episode"},
		"no type":         {map[string]any{"group_by_series": true}, "needs type=Episode"},
		"no type + is_hd": {map[string]any{"is_hd": false, "group_by_series": true}, "needs type=Episode"},
		"series + is_hd":  {map[string]any{"type": "Series", "is_hd": false, "group_by_series": true}, "needs type=Episode"},
		"sort by":         {map[string]any{"type": "Episode", "group_by_series": true, "sort_by": "DateCreated"}, "sort_by and sort_order must be omitted"},
		"sort order":      {map[string]any{"type": "Episode", "group_by_series": true, "sort_order": "Descending"}, "sort_by and sort_order must be omitted"},
	} {
		t.Run(name, func(t *testing.T) {
			requests := 0
			mc := &mockClient{
				serverVersion: "10.11.6",
				getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
					requests++
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				},
			}
			result := callTool(t, mc, "", "jellyfin_browse", tc.args)
			if text := resultText(t, result); !result.IsError || !strings.Contains(text, tc.want) {
				t.Errorf("got %s", text)
			}
			if requests != 0 {
				t.Errorf("%d client requests were sent", requests)
			}
		})
	}
	mc := &mockClient{
		getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
			return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
		},
	}
	if result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Movie", "group_by_series": false, "sort_by": "Runtime"}); result.IsError {
		t.Errorf("group_by_series=false refused: %s", resultText(t, result))
	}
	if result := callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": " Episode , episode ", "group_by_series": true}); result.IsError {
		t.Errorf("padded/repeated Episode refused: %s", resultText(t, result))
	}
}

// Jellyfin 10.11 ignores the language parameters, so the browse is refused
// rather than answered unfiltered.
func TestBrowse_LanguageFiltersNeedJellyfin12(t *testing.T) {
	for _, arg := range []string{"audio_languages", "subtitle_languages"} {
		lib := &languageLibrary{found: true}
		result := callTool(t, lib.client("10.11.6"), "", "jellyfin_browse", map[string]any{arg: "eng"})
		if text := resultText(t, result); !result.IsError || !strings.Contains(text, "need Jellyfin 12 or later. This server runs Jellyfin 10.11.6.") || !strings.Contains(text, "jellyfin_get_item") {
			t.Errorf("%s on 10.11: %s", arg, text)
		}
		if len(lib.requests["/Items"]) != 0 {
			t.Errorf("%s on 10.11 browsed anyway", arg)
		}
	}
}

// When a language filter matches nothing because a requested code does not
// occur in the part of the library browsed, the result names that code and
// lists the codes that do occur. Jellyfin lists stream languages only for
// video types, so a browse names one, or asks about movies, series, and
// episodes.
func TestBrowse_LanguageFilterMatchingNothingListsLanguages(t *testing.T) {
	const audioHint = "No item here has audio tracks in fre. The audio languages here are eng (English), gre (Greek, Modern (1453-)), xyz."
	for _, tt := range []struct {
		name      string
		args      map[string]any
		wantTypes string // the Filters2 query's types; empty means no query
		want      []string
		notWant   []string
	}{
		{"no type", map[string]any{"audio_languages": "fre", "parent_id": "lib-1"}, "Movie,Series,Episode", []string{audioHint}, nil},
		{"a video type", map[string]any{"audio_languages": "eng,fre", "type": "Episode"}, "Episode", []string{audioHint}, nil},
		{"several video types", map[string]any{"audio_languages": "eng,fre", "type": "Movie, Episode"}, "Movie,Episode", []string{audioHint}, nil},
		{"a season", map[string]any{"subtitle_languages": "fre", "type": "Season"}, "Season", []string{"No item here has subtitle tracks in fre. The subtitle languages here are spa (Spanish)."}, []string{"audio tracks"}},
		{"by date added", map[string]any{"audio_languages": "fre", "min_date_created": "2026-01-01"}, "Movie,Series,Episode", []string{audioHint}, nil},
		{"every code occurs", map[string]any{"audio_languages": "eng", "genre": "Genre A"}, "Movie,Series,Episode", nil, []string{"No item here"}},
		{"not a video type", map[string]any{"audio_languages": "fre", "type": "Audio"}, "", nil, []string{"No item here"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			lib := &languageLibrary{}
			out := structured[jf.ItemListOutput](t, callTool(t, lib.client("12.1.0"), "", "jellyfin_browse", tt.args))
			if out.TotalCount != 0 || out.Shown != 0 || out.Items == nil || len(out.Items) != 0 {
				t.Errorf("want total_count 0, shown 0, and an empty items list, got %+v", out)
			}
			for _, want := range tt.want {
				if !hasNote(out.Notes, want) {
					t.Errorf("want a note containing %q in: %v", want, out.Notes)
				}
			}
			for _, notWant := range tt.notWant {
				if hasNote(out.Notes, notWant) {
					t.Errorf("want no note containing %q in: %v", notWant, out.Notes)
				}
			}
			asked := lib.requests["/Items/Filters2"]
			if tt.wantTypes == "" {
				if len(asked) != 0 {
					t.Errorf("asked Filters2 %v for a type it has no languages for", asked)
				}
				return
			}
			if len(asked) == 0 {
				t.Fatal("did not ask for the library's languages")
			}
			if q := asked[0]; q.Get("IncludeItemTypes") != tt.wantTypes || q.Get("UserId") != "test-user-id" || q.Get("ParentId") != jf.GetString(tt.args, "parent_id") {
				t.Errorf("Filters2 query %v, want types %s", q, tt.wantTypes)
			}
		})
	}
	lib := &languageLibrary{}
	callTool(t, lib.client("12.1.0"), "", "jellyfin_browse", map[string]any{"year": 1999})
	if _, asked := lib.requests["/Items/Filters2"]; asked {
		t.Error("asked Filters2 without a language, genre, or tag filter")
	}
}

// A language list with no codes, and subtitle languages with
// has_subtitles=false, which Jellyfin would ignore, are refused rather than
// answered unfiltered.
func TestBrowse_LanguageFiltersRefuseWhatJellyfinWouldIgnore(t *testing.T) {
	for _, tt := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"audio_languages": " , "}, `audio_languages has no language codes: " , "`},
		{map[string]any{"subtitle_languages": ","}, `subtitle_languages has no language codes: ","`},
		{map[string]any{"subtitle_languages": "eng", "has_subtitles": false}, "subtitle_languages cannot be combined with has_subtitles=false"},
	} {
		lib := &languageLibrary{found: true}
		result := callTool(t, lib.client("12.1.0"), "", "jellyfin_browse", tt.args)
		if !result.IsError || !strings.Contains(resultText(t, result), tt.want) {
			t.Errorf("%v: %s", tt.args, resultText(t, result))
		}
		if len(lib.requests["/Items"]) != 0 {
			t.Errorf("%v browsed anyway", tt.args)
		}
	}
}

func TestBrowse_DateCreatedPagesTheFilteredList(t *testing.T) {
	lib := browseLibrary()
	result := callTool(t, lib.client(), "", "jellyfin_browse", map[string]any{
		"min_date_created": "2026-01-01",
		"max_date_created": "2026-03-06",
		"start_index":      1,
		"limit":            2,
	})
	if got, want := browseIDs(t, result), []string{"item-3", "item-4"}; !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
	out := structured[jf.ItemListOutput](t, result)
	if out.TotalCount != 4 || out.Shown != 2 {
		t.Errorf("total_count = %d, shown = %d, want 4 and 2", out.TotalCount, out.Shown)
	}
	if out.NextStartIndex == nil || *out.NextStartIndex != 3 {
		t.Errorf("next_start_index = %v, want 3", out.NextStartIndex)
	}
	for _, q := range lib.requests {
		if q.Get("StartIndex") != "0" {
			t.Errorf("start_index must page the filtered list, not the server's: sent StartIndex=%s", q.Get("StartIndex"))
		}
	}
}

func TestBrowse_DateCreatedRejectsOtherOrders(t *testing.T) {
	tests := []struct {
		name string
		args map[string]any
		want string
	}{
		{"invalid sort_by", map[string]any{"min_date_created": "2026-01-01", "sort_by": "BadSortKey"}, "invalid sort_by"},
		{"invalid sort_order", map[string]any{"max_date_created": "2026-01-01", "sort_order": "Sideways"}, "invalid sort_order"},
		{"malformed date", map[string]any{"min_date_created": "last week"}, "min_date_created must be a date"},
		{"reversed window", map[string]any{"min_date_created": "2026-02-01", "max_date_created": "2026-01-01"}, "is later than max_date_created"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			lib := browseLibrary()
			result := callTool(t, lib.client(), "", "jellyfin_browse", tt.args)
			text := resultText(t, result)
			if !result.IsError || !strings.Contains(text, tt.want) {
				t.Errorf("expected an error containing %q, got: %s", tt.want, text)
			}
			if len(lib.requests) != 0 {
				t.Errorf("made %d requests for an invalid request", len(lib.requests))
			}
		})
	}
}

func TestBrowse_DateCreatedLeavesOutUndatedItems(t *testing.T) {
	lib := browseLibrary()
	lib.items[1] = map[string]any{"Id": "item-undated", "Name": "Test Movie 7", "Type": "Movie"}
	result := callTool(t, lib.client(), "", "jellyfin_browse", map[string]any{"min_date_created": "2026-02-01"})
	if got, want := browseIDs(t, result), []string{"item-1", "item-3", "item-4"}; !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
	if out := structured[jf.ItemListOutput](t, result); out.UndatedCount != 1 {
		t.Errorf("undated_count = %d, want 1", out.UndatedCount)
	}
}

func TestBrowse_DateCreatedReportsTheScanBound(t *testing.T) {
	newest := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	lib := &createdLibrary{}
	for i := range jf.DefaultMaxItems + 100 {
		lib.items = append(lib.items, map[string]any{
			"Id":          fmt.Sprintf("item-%d", i),
			"Name":        fmt.Sprintf("Test Movie %d", i),
			"Type":        "Movie",
			"DateCreated": newest.Add(-time.Duration(i) * time.Minute).Format("2006-01-02T15:04:05.0000000Z"),
		})
	}
	result := callTool(t, lib.client(), "", "jellyfin_browse", map[string]any{"max_date_created": "2026-03-01"})
	out := structured[jf.ItemListOutput](t, result)
	if out.TotalCount != jf.DefaultMaxItems || !out.TotalIsLowerBound || out.Shown != 50 {
		t.Errorf("total_count = %d, total_is_lower_bound = %v, shown = %d, want %d, true, and 50", out.TotalCount, out.TotalIsLowerBound, out.Shown, jf.DefaultMaxItems)
	}
	if out.NextStartIndex == nil || *out.NextStartIndex != 50 {
		t.Errorf("next_start_index = %v, want 50", out.NextStartIndex)
	}
	if want := fmt.Sprintf("Only the %d oldest items were examined", jf.DefaultMaxItems); !hasNote(out.Notes, want) {
		t.Errorf("expected a note containing %q, got: %v", want, out.Notes)
	}
	scanned := 0
	for _, q := range lib.requests {
		n, _ := strconv.Atoi(q.Get("Limit"))
		scanned += n
	}
	if scanned != jf.DefaultMaxItems {
		t.Errorf("requested %d items in total, want the scan bound %d", scanned, jf.DefaultMaxItems)
	}
}

// An item added while the scan pages through the list pushes the previous
// page's last item onto the next page, so the server can return it twice.
func TestBrowse_DateCreatedCountsEachItemOnce(t *testing.T) {
	lib := browseLibrary()
	lib.items = append(lib.items[:2], append([]map[string]any{lib.items[1]}, lib.items[2:]...)...)

	result := callTool(t, lib.client(), "", "jellyfin_browse", map[string]any{
		"min_date_created": "2026-02-01",
	})
	got := browseIDs(t, result)
	want := []string{"item-1", "item-2", "item-3", "item-4"}
	if !slices.Equal(got, want) {
		t.Errorf("items = %v, want %v", got, want)
	}
}

// Jellyfin 12 reports the size of its ranked candidate window, at most three
// times the limit, as the search total, so a full window is a lower bound.
func TestSearch_FullCandidateWindowIsLowerBound(t *testing.T) {
	for _, tt := range []struct {
		version string
		total   int
		want    bool
	}{
		{"12.1.0", 6, true},
		{"12.1.0", 5, false},
		{"10.11.6", 6, false},
	} {
		mc := &mockClient{
			serverVersion: tt.version,
			getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
				return jsonInto(map[string]any{
					"Items":            []map[string]any{{"Id": "item-1", "Name": "Test Movie", "Type": "Movie"}, {"Id": "item-2", "Name": "Test Movie 2", "Type": "Movie"}},
					"TotalRecordCount": tt.total,
				}, dest)
			},
		}
		out := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_search", map[string]any{"query": "Test", "limit": 2}))
		if out.TotalIsLowerBound != tt.want || out.TotalCount != tt.total {
			t.Errorf("%s total %d: structured %+v", tt.version, tt.total, out)
		}
	}
}

// Jellyfin 12 matches stream filters against each version and part of a
// title, so a browse using them says that a title can appear more than once.
func TestBrowse_StreamFiltersNotePerVersionMatchesOnJellyfin12(t *testing.T) {
	items := func(_ context.Context, _ string, _ url.Values, dest any) error {
		return jsonInto(map[string]any{
			"Items":            []map[string]any{{"Id": "item-1", "Name": "Test Movie", "Type": "Movie", "DateCreated": "2026-02-01T00:00:00Z"}},
			"TotalRecordCount": 1,
		}, dest)
	}
	for _, tt := range []struct {
		version string
		args    map[string]any
		want    bool
	}{
		{"12.1.0", map[string]any{"has_subtitles": false}, true},
		{"12.1.0", map[string]any{"audio_languages": "jpn"}, true},
		{"12.1.0", map[string]any{"subtitle_languages": "eng"}, true},
		{"12.1.0", map[string]any{"type": "Movie", "is_hd": false}, true},
		{"12.1.0", map[string]any{"type": "Movie", "is_hd": true}, true},
		{"12.1.0", map[string]any{"type": "Movie", "is_hd": true, "min_date_created": "2026-01-01"}, true},
		{"12.1.0", map[string]any{"type": "Episode", "is_4k": true}, true},
		{"12.1.0", map[string]any{"type": "Series", "is_hd": true}, false},
		{"12.1.0", map[string]any{"type": "Series", "has_subtitles": true}, false},
		{"12.1.0", map[string]any{"type": "Audio", "has_subtitles": false}, false},
		{"12.1.0", map[string]any{"type": "Movie", "max_width": 720}, false},
		{"12.1.0", map[string]any{"genre": "Genre A"}, false},
		{"10.11.6", map[string]any{"has_subtitles": true}, false},
		{"10.11.6", map[string]any{"type": "Movie", "is_hd": false}, false},
	} {
		out := structured[jf.ItemListOutput](t, callTool(t, &mockClient{serverVersion: tt.version, getFunc: items}, "", "jellyfin_browse", tt.args))
		if got := hasNote(out.Notes, "can appear more than once"); got != tt.want {
			t.Errorf("%s %v: note present = %v, want %v: %v", tt.version, tt.args, got, tt.want, out.Notes)
		}
	}
}

// Filtering type=Series by is_hd or is_4k on Jellyfin 12 warns at call time
// that Jellyfin reads the series' ancestor index, whether or not any series
// matched, so static tool schemas do not have to carry that caveat on every
// session.
func TestBrowse_SeriesResolutionNote(t *testing.T) {
	for _, total := range []int{0, 1} {
		mc := &mockClient{
			serverVersion: "12.1.0",
			getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
				var list []map[string]any
				if total > 0 {
					list = []map[string]any{{"Id": "s1", "Name": "Show A", "Type": "Series"}}
				}
				return jsonInto(map[string]any{"Items": list, "TotalRecordCount": total}, dest)
			},
		}
		for _, args := range []map[string]any{
			{"type": "Series", "is_hd": false},
			{"type": "Series", "is_4k": true},
		} {
			out := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", args))
			if !hasNote(out.Notes, "ancestor index") || !hasNote(out.Notes, "group_by_series=true") {
				t.Errorf("total=%d %v: notes = %v, want ancestor-index note", total, args, out.Notes)
			}
		}
		plain := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Series"}))
		if hasNote(plain.Notes, "ancestor index") {
			t.Errorf("total=%d untyped-resolution Series: unexpected ancestor note in %v", total, plain.Notes)
		}
	}
}

// The download link never carries the API key. It points at the item's page in
// the Jellyfin web app, where the signed-in user downloads with their own account.
func TestDownloadLink_CarriesNoKey(t *testing.T) {
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			if endpoint != "/Items/item-1" || params.Get("UserId") != "test-user-id" {
				t.Errorf("GET %s %v", endpoint, params)
			}
			return jsonInto(map[string]any{
				"Id": "item-1", "Name": "Test Movie", "Path": "/media/movies/test-movie.mkv",
				"MediaSources": []map[string]any{{"Size": 1500}},
			}, dest)
		},
	}
	result := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "download_link", "item_id": "item-1"})
	text := resultText(t, result)
	if result.IsError {
		t.Fatal(text)
	}
	for _, banned := range []string{"ApiKey", "api_key", "/Download"} {
		if strings.Contains(text, banned) {
			t.Errorf("result contains %q: %s", banned, text)
		}
	}
	for _, want := range []string{`"web_page":"http://localhost:8096/web/#/details?id=item-1"`, `"file_path":"/media/movies/test-movie.mkv"`, `"file_size_bytes":1500`, "Download button"} {
		if !strings.Contains(text, want) {
			t.Errorf("expected %q in result, got: %s", want, text)
		}
	}
}

// People, studios, artists, and genres are not library items, so a search for one of
// those types goes to the endpoint that lists them by name.
func TestSearch_NameTypesUseTheirOwnEndpoints(t *testing.T) {
	for typ, endpoint := range map[string]string{"Person": "/Persons", "Studio": "/Studios", "MusicArtist": "/Artists", "Genre": "/Genres", "Movie": "/Items"} {
		var gotEndpoint string
		var gotParams url.Values
		mc := &mockClient{getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gotEndpoint, gotParams = endpoint, params
			return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "x-1", "Name": "Person A", "Type": typ}}, "TotalRecordCount": 1}, dest)
		}}
		result := callTool(t, mc, "", "jellyfin_search", map[string]any{"query": "Person", "type": typ})
		if result.IsError || gotEndpoint != endpoint || gotParams.Get("searchTerm") != "Person" {
			t.Errorf("%s: endpoint %q params %v: %s", typ, gotEndpoint, gotParams, resultText(t, result))
		}
		if typ == "Movie" && gotParams.Get("IncludeItemTypes") != "Movie" {
			t.Errorf("Movie: IncludeItemTypes = %q", gotParams.Get("IncludeItemTypes"))
		}
		if typ != "Movie" && gotParams.Has("IncludeItemTypes") {
			t.Errorf("%s: IncludeItemTypes sent to %s", typ, endpoint)
		}
	}
}

// With user_id, browse queries as that user and says whose play state the
// results show, including through the date-added path.
func TestBrowse_AnotherUsersView(t *testing.T) {
	for _, args := range []map[string]any{
		{"user_id": "user-b", "is_played": true, "sort_by": "DatePlayed"},
		{"user_id": "user-b", "min_date_created": "2026-01-01"},
		{"user_id": "user-b", "type": "Episode", "group_by_series": true},
	} {
		var itemsUser string
		mc := &mockClient{getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users/user-b":
				return jsonInto(map[string]any{"Id": "user-b-id", "Name": "Sam"}, dest)
			case "/Items":
				itemsUser = params.Get("UserId")
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": "m1", "Name": "Test Movie", "Type": "Episode", "SeriesId": "s1", "SeriesName": "Show A", "DateCreated": "2026-02-01T00:00:00Z"}}, "TotalRecordCount": 1}, dest)
			}
			return fmt.Errorf("unexpected endpoint %s", endpoint)
		}}
		out := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", args))
		if itemsUser != "user-b-id" {
			t.Errorf("%v: /Items UserId = %q, want user-b-id", args, itemsUser)
		}
		if len(out.Notes) == 0 || !strings.Contains(out.Notes[0], "user 'Sam'") {
			t.Errorf("%v: notes = %q, want the first to name user 'Sam'", args, out.Notes)
		}
	}
}

// An unknown user_id is refused with the way to find IDs, before any item
// query.
func TestBrowse_UnknownUserID(t *testing.T) {
	queried := false
	mc := &mockClient{getFunc: func(_ context.Context, endpoint string, _ url.Values, _ any) error {
		if endpoint == "/Items" {
			queried = true
		}
		return &jf.APIError{StatusCode: 404}
	}}
	res := callTool(t, mc, "", "jellyfin_browse", map[string]any{"user_id": "nobody"})
	if text := resultText(t, res); !res.IsError || !strings.Contains(text, "No user named 'nobody'") || !strings.Contains(text, "jellyfin_users") {
		t.Errorf("result = %q (error %v)", text, res.IsError)
	}
	if queried {
		t.Error("items were queried for an unknown user")
	}
}

func TestPlaybackInfo_StreamsProfileNoteErrorCodeAndNoApiKey(t *testing.T) {
	t.Run("includes streams, profile note, and strips token-bearing transcoding URL", func(t *testing.T) {
		mc := &mockClient{
			postFunc: func(_ context.Context, endpoint string, _ url.Values, _ any, dest any) error {
				if endpoint != "/Items/movie-1/PlaybackInfo" {
					t.Errorf("POST %s", endpoint)
				}
				return jsonInto(map[string]any{
					"MediaSources": []map[string]any{{
						"Id":                         "src-1",
						"Name":                       "Test Movie 2160p",
						"Container":                  "mkv",
						"VideoType":                  "VideoFile",
						"Size":                       20_000_000_000,
						"Bitrate":                    18_000_000,
						"SupportsDirectPlay":         true,
						"SupportsDirectStream":       true,
						"SupportsTranscoding":        true,
						"TranscodingContainer":       "ts",
						"TranscodingUrl":             "/Videos/src-1/main.m3u8?ApiKey=secret-token&api_key=secret-token&TranscodeReasons=AudioCodecNotSupported",
						"DefaultAudioStreamIndex":    1,
						"DefaultSubtitleStreamIndex": 2,
						"MediaStreams": []map[string]any{
							{"Index": 0, "Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160, "BitDepth": 10, "VideoRange": "HDR", "VideoRangeType": "HDR10", "DisplayTitle": "4K HEVC HDR10"},
							{"Index": 1, "Type": "Audio", "Codec": "eac3", "Channels": 6, "Language": "eng", "IsDefault": true, "DisplayTitle": "English 5.1"},
							{"Index": 2, "Type": "Subtitle", "Codec": "subrip", "Language": "eng", "DisplayTitle": "English"},
						},
					}},
				}, dest)
			},
		}
		res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "playback_info", "item_id": "movie-1"})
		text := resultText(t, res)
		if res.IsError {
			t.Fatal(text)
		}
		for _, banned := range []string{"ApiKey", "api_key", "secret-token", "transcoding_url"} {
			if strings.Contains(text, banned) {
				t.Errorf("result leaked %q: %s", banned, text)
			}
		}
		for _, want := range []string{
			`"client_profile_evaluated":false`,
			`"transcode_reasons_evaluated":true`,
			"no client DeviceProfile or server TranscodeReasons evaluated",
			`"video_codec":"hevc"`,
			`"resolution":"3840x2160"`,
			`"will_transcode":true`,
			`"AudioCodecNotSupported"`,
			`"default_audio_stream_index":1`,
			`"default_subtitle_stream_index":2`,
		} {
			if !strings.Contains(text, want) {
				t.Errorf("expected %q in result, got: %s", want, text)
			}
		}
	})

	t.Run("surfaces PlaybackInfo ErrorCode as isError", func(t *testing.T) {
		mc := &mockClient{
			postFunc: func(_ context.Context, _ string, _ url.Values, _ any, dest any) error {
				return jsonInto(map[string]any{"ErrorCode": "NoCompatibleStream"}, dest)
			},
		}
		res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "playback_info", "item_id": "movie-1"})
		if !res.IsError || !strings.Contains(resultText(t, res), "NoCompatibleStream") {
			t.Errorf("got %q (isError=%v), want NoCompatibleStream error", resultText(t, res), res.IsError)
		}
	})

	t.Run("rejects Series container when MediaSources is empty", func(t *testing.T) {
		mc := &mockClient{
			postFunc: func(_ context.Context, _ string, _ url.Values, _ any, dest any) error {
				return jsonInto(map[string]any{"MediaSources": []any{}}, dest)
			},
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if endpoint == "/Items/series-1" {
					return jsonInto(map[string]any{"Id": "series-1", "Name": "Signal Harbor", "Type": "Series", "IsFolder": true}, dest)
				}
				return nil
			},
		}
		res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "playback_info", "item_id": "series-1"})
		if !res.IsError || !strings.Contains(resultText(t, res), "Series container") {
			t.Errorf("got %q (isError=%v), want Series container error", resultText(t, res), res.IsError)
		}
	})
}

func TestDownloadLink_MultiVersionFolderAndCanDownload(t *testing.T) {
	t.Run("multi-version item lists per-version sizes without summing", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if endpoint != "/Items/movie-multi" {
					t.Errorf("GET %s", endpoint)
				}
				return jsonInto(map[string]any{
					"Id":          "movie-multi",
					"Name":        "Harbor Crossing",
					"Type":        "Movie",
					"IsFolder":    false,
					"CanDownload": true,
					"Path":        "/media/movies/Harbor Crossing - 2160p.mkv",
					"MediaSources": []map[string]any{
						{
							"Id":        "src-4k",
							"Name":      "2160p Remux",
							"Container": "mkv",
							"Path":      "/media/movies/Harbor Crossing - 2160p.mkv",
							"Size":      72_000_000_000,
							"MediaStreams": []map[string]any{
								{"Index": 0, "Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160},
							},
						},
						{
							"Id":        "src-1080p",
							"Name":      "1080p BluRay",
							"Container": "mp4",
							"Path":      "/media/movies/Harbor Crossing - 1080p.mp4",
							"Size":      14_000_000_000,
							"MediaStreams": []map[string]any{
								{"Index": 0, "Type": "Video", "Codec": "h264", "Width": 1920, "Height": 1080},
							},
						},
					},
				}, dest)
			},
		}
		res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "download_link", "item_id": "movie-multi"})
		text := resultText(t, res)
		if res.IsError {
			t.Fatal(text)
		}
		for _, banned := range []string{"ApiKey", "api_key", "/Download", "86000000000", `"file_size_bytes":`} {
			if strings.Contains(text, banned) {
				t.Errorf("result contains banned %q: %s", banned, text)
			}
		}
		for _, want := range []string{
			`"version_count":2`,
			`"can_download":true`,
			`"72.00 GB (67.06 GiB)"`,
			`"14.00 GB (13.04 GiB)"`,
			`"3840x2160"`,
			`"1920x1080"`,
			`"is_primary":true`,
			"Allow media downloading",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("expected %q in result, got: %s", want, text)
			}
		}
	})

	t.Run("series and album folders return isError naming child items", func(t *testing.T) {
		for _, tc := range []struct {
			itemType string
			wantHint string
		}{
			{"Series", "jellyfin_tv_shows"},
			{"Season", "jellyfin_tv_shows"},
			{"MusicAlbum", "jellyfin_browse"},
		} {
			mc := &mockClient{
				getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
					return jsonInto(map[string]any{
						"Id":       "folder-1",
						"Name":     "Signal Harbor",
						"Type":     tc.itemType,
						"IsFolder": true,
						"Path":     "/media/shows/Signal Harbor",
					}, dest)
				},
			}
			res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "download_link", "item_id": "folder-1"})
			text := resultText(t, res)
			if !res.IsError || !strings.Contains(text, tc.wantHint) {
				t.Errorf("%s: got %q (isError=%v), want error containing %q", tc.itemType, text, res.IsError, tc.wantHint)
			}
		}
	})

	t.Run("CanDownload false surfaces permission warning", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
				return jsonInto(map[string]any{
					"Id":          "movie-locked",
					"Name":        "Locked Film",
					"Type":        "Movie",
					"CanDownload": false,
					"Path":        "/media/movies/locked.mkv",
					"MediaSources": []map[string]any{
						{"Id": "s1", "Size": 5_000_000_000},
					},
				}, dest)
			},
		}
		res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "download_link", "item_id": "movie-locked"})
		text := resultText(t, res)
		if res.IsError {
			t.Fatal(text)
		}
		if !strings.Contains(text, `"can_download":false`) || !strings.Contains(text, "CanDownload is false") {
			t.Errorf("expected can_download:false warning, got: %s", text)
		}
	})
}

func TestItemExtras_LocalTrailersIncludesRemoteAndItemIDHint(t *testing.T) {
	t.Run("returns remote_trailers alongside zero local trailers and strips trailer overview", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				switch endpoint {
				case "/Items/movie-1":
					return jsonInto(map[string]any{
						"Id":   "movie-1",
						"Name": "Harbor Lights",
						"Type": "Movie",
						"RemoteTrailers": []map[string]any{
							{"Name": "Theatrical Trailer", "Url": "https://www.youtube.com/watch?v=example123"},
						},
					}, dest)
				case "/Items/movie-1/LocalTrailers":
					return jsonInto([]map[string]any{
						{"Id": "lt-1", "Name": "Teaser", "Type": "Trailer", "Overview": "Long repeated movie overview that should be omitted"},
					}, dest)
				default:
					return fmt.Errorf("unexpected endpoint %s", endpoint)
				}
			},
		}
		res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "local_trailers", "item_id": "movie-1"})
		text := resultText(t, res)
		if res.IsError {
			t.Fatal(text)
		}
		for _, want := range []string{
			"Local trailers (1), remote trailers (1):",
			`"local_count":1`,
			`"remote_count":1`,
			`"https://www.youtube.com/watch?v=example123"`,
			"Checked both local trailer files",
		} {
			if !strings.Contains(text, want) {
				t.Errorf("expected %q in result, got: %s", want, text)
			}
		}
		if strings.Contains(text, "Long repeated movie overview") {
			t.Errorf("expected trailer overview to be omitted, got: %s", text)
		}
	})

	t.Run("empty local and remote trailers explicitly states both were checked", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				switch endpoint {
				case "/Items/movie-empty":
					return jsonInto(map[string]any{"Id": "movie-empty", "Name": "Quiet Dusk", "Type": "Movie"}, dest)
				case "/Items/movie-empty/LocalTrailers":
					return jsonInto([]map[string]any{}, dest)
				default:
					return fmt.Errorf("unexpected endpoint %s", endpoint)
				}
			},
		}
		res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "local_trailers", "item_id": "movie-empty"})
		text := resultText(t, res)
		if res.IsError {
			t.Fatal(text)
		}
		if !strings.Contains(text, "Local trailers (0), remote trailers (0):") || !strings.Contains(text, "both local trailer files and remote trailer metadata were checked") {
			t.Errorf("unexpected empty trailers text: %s", text)
		}
	})

	t.Run("400 or 404 on title passed as item_id returns jellyfin_search hint", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
				return &jf.APIError{StatusCode: 400, Body: "Error processing request"}
			},
		}
		res := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "theme_songs", "item_id": "Harbor Lights"})
		text := resultText(t, res)
		if !res.IsError || !strings.Contains(text, "jellyfin_search") {
			t.Errorf("expected isError with jellyfin_search hint, got (isError=%v): %s", res.IsError, text)
		}
	})
}

func TestItemExtras_PlaybackInfoParamsThemeInheritanceSegmentsAndExtraType(t *testing.T) {
	const (
		taroID   = "dddd1111dddd1111dddd1111dddd1111"
		movieID  = "aaaa1111aaaa1111aaaa1111aaaa1111"
		seriesID = "bbbb2222bbbb2222bbbb2222bbbb2222"
		epID     = "cccc3333cccc3333cccc3333cccc3333"
	)
	var lastPostParams url.Values
	var lastPostBody map[string]any
	var lastGetParams url.Values

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			lastGetParams = params
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": taroID, "Name": "taro"},
				}, dest)
			case "/Items/" + movieID + "/SpecialFeatures":
				return jsonInto([]map[string]any{
					{"Id": "sf-1", "Name": "Harbor Outtake", "Type": "Video", "ExtraType": "DeletedScene"},
					{"Id": "sf-2", "Name": "Making of the Pier", "Type": "Video", "ExtraType": "BehindTheScenes"},
				}, dest)
			case "/Items/" + epID + "/ThemeSongs":
				if params.Get("InheritFromParent") == "true" {
					return jsonInto(map[string]any{
						"OwnerId": seriesID,
						"Items": []map[string]any{
							{"Id": "th-1", "Name": "Main Title", "Type": "Audio"},
						},
					}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{}}, dest)
			case "/Items/" + epID + "/ThemeVideos":
				return jsonInto(map[string]any{"Items": []map[string]any{}}, dest)
			case "/Items/" + epID:
				return jsonInto(map[string]any{"Id": epID, "Name": "Pilot", "Type": "Episode", "SeriesId": seriesID}, dest)
			case "/Items/" + seriesID:
				return jsonInto(map[string]any{"Id": seriesID, "Name": "Signal Fires", "Type": "Series", "IsFolder": true}, dest)
			case "/MediaSegments/" + epID:
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Type": "Intro", "StartTicks": int64(300_000_000), "EndTicks": int64(1_050_000_000)},
					},
				}, dest)
			case "/MediaSegments/" + seriesID:
				return jsonInto(map[string]any{"Items": []map[string]any{}}, dest)
			default:
				return &jf.APIError{StatusCode: 404, Body: "not found"}
			}
		},
		postFunc: func(_ context.Context, endpoint string, params url.Values, body any, dest any) error {
			lastPostParams = params
			lastPostBody, _ = body.(map[string]any)
			if endpoint != "/Items/"+movieID+"/PlaybackInfo" {
				return &jf.APIError{StatusCode: 404, Body: "not found"}
			}
			return jsonInto(map[string]any{
				"MediaSources": []map[string]any{{
					"Id":                   "src-1",
					"Container":            "mkv",
					"Bitrate":              int64(24_000_000),
					"SupportsDirectPlay":   true,
					"SupportsDirectStream": false,
					"SupportsTranscoding":  false,
					"MediaStreams": []map[string]any{
						{"Index": 0, "Type": "Video", "Codec": "hevc", "Width": 3840, "Height": 2160},
						{"Index": 1, "Type": "Audio", "Codec": "eac3", "Channels": 6},
						{"Index": 2, "Type": "Subtitle", "Codec": "pgssub", "Language": "eng"},
					},
				}},
			}, dest)
		},
	}

	// playback_info forwards user_id, max_streaming_bitrate, subtitle_stream_index, and switches.
	pbOut := structured[jf.ItemExtrasOutput](t, callTool(t, mc, "", "jellyfin_item_extras", map[string]any{
		"action":                "playback_info",
		"item_id":               movieID,
		"user_id":               "taro",
		"max_streaming_bitrate": 8_000_000,
		"subtitle_stream_index": 2,
		"enable_direct_stream":  false,
		"enable_transcoding":    false,
	}))
	if pbOut.EvaluatedForUser != "taro" || pbOut.EvaluatedForUserID != taroID {
		t.Errorf("evaluated user = %q (%q), want taro (%s)", pbOut.EvaluatedForUser, pbOut.EvaluatedForUserID, taroID)
	}
	if lastPostBody["MaxStreamingBitrate"] != int64(8_000_000) || lastPostParams.Get("subtitleStreamIndex") != "2" || lastPostParams.Get("enableTranscoding") != "false" {
		t.Errorf("unexpected PlaybackInfo post body=%v params=%v", lastPostBody, lastPostParams)
	}
	if pbOut.Sources == nil || len(*pbOut.Sources) != 1 || (*pbOut.Sources)[0].ClientNeeds == "" {
		t.Errorf("expected ClientNeeds on PlaybackSourceInfo, got: %+v", pbOut.Sources)
	}
	if !hasNote(pbOut.Notes, "exceeds requested max_streaming_bitrate") || !hasNote(pbOut.Notes, "pgssub") {
		t.Errorf("expected bitrate-cap and PGS subtitle notes, got: %v", pbOut.Notes)
	}

	// special_features exposes extra_type and filters by extra_type for user_id.
	sfOut := structured[jf.ItemExtrasOutput](t, callTool(t, mc, "", "jellyfin_item_extras", map[string]any{
		"action":     "special_features",
		"item_id":    movieID,
		"user_id":    "taro",
		"extra_type": "deletedscene",
	}))
	if lastGetParams.Get("UserId") != taroID || sfOut.Items == nil || len(*sfOut.Items) != 1 || (*sfOut.Items)[0].ExtraType != "DeletedScene" {
		t.Errorf("special_features filter/user failed: items=%+v params=%v", sfOut.Items, lastGetParams)
	}

	// theme_songs without inherit_from_parent hints inherit_from_parent=true on empty Episode; with inherit_from_parent=true returns inherited theme and OwnerID.
	emptyTheme := structured[jf.ItemExtrasOutput](t, callTool(t, mc, "", "jellyfin_item_extras", map[string]any{
		"action":  "theme_songs",
		"item_id": epID,
	}))
	if !hasNote(emptyTheme.Notes, "inherit_from_parent=true") {
		t.Errorf("expected inherit_from_parent hint on empty episode theme_songs, got: %v", emptyTheme.Notes)
	}
	inhTheme := structured[jf.ItemExtrasOutput](t, callTool(t, mc, "", "jellyfin_item_extras", map[string]any{
		"action":              "theme_songs",
		"item_id":             epID,
		"inherit_from_parent": true,
	}))
	if inhTheme.OwnerID != seriesID || inhTheme.Items == nil || len(*inhTheme.Items) != 1 {
		t.Errorf("expected inherited theme song with OwnerID=%s, got: %+v", seriesID, inhTheme)
	}

	// segments formats h:mm:ss clock times, forwards includeSegmentTypes, and returns isError on Series containers.
	segOut := structured[jf.ItemExtrasOutput](t, callTool(t, mc, "", "jellyfin_item_extras", map[string]any{
		"action":        "segments",
		"item_id":       epID,
		"segment_types": []any{"intro"},
	}))
	if lastGetParams.Get("includeSegmentTypes") != "Intro" || segOut.Segments == nil || len(*segOut.Segments) != 1 || (*segOut.Segments)[0].Start != "0:00:30" || (*segOut.Segments)[0].End != "0:01:45" || (*segOut.Segments)[0].DurationSeconds != 75 {
		t.Errorf("unexpected segments output: %+v (params=%v)", segOut.Segments, lastGetParams)
	}
	seriesSeg := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "segments", "item_id": seriesID})
	if !seriesSeg.IsError || !strings.Contains(resultText(t, seriesSeg), "Series container") {
		t.Errorf("expected Series container isError on segments, got: %s", resultText(t, seriesSeg))
	}

	// Stray cross-action param and 404 error handling.
	strayRes := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "download_link", "item_id": movieID, "inherit_from_parent": true})
	if !strayRes.IsError || !strings.Contains(resultText(t, strayRes), "inherit_from_parent") {
		t.Errorf("expected stray param rejection, got: %s", resultText(t, strayRes))
	}
	notFound := callTool(t, mc, "", "jellyfin_item_extras", map[string]any{"action": "theme_videos", "item_id": "000000000000000000000000deadbeef"})
	if !notFound.IsError {
		t.Errorf("expected 404 isError on unknown item_id, got: %s", resultText(t, notFound))
	}
}

func TestRecommendations_MovieRecsParentIDAndPremiereDate(t *testing.T) {
	t.Run("movie_recs keeps separate baseline groups, dedupes within group only, drops empty groups, and passes ParentId", func(t *testing.T) {
		var gotParams url.Values
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
				switch endpoint {
				case "/Library/VirtualFolders":
					return jsonInto([]map[string]any{
						{"Name": "Movies", "ItemId": "lib-movies-1", "CollectionType": "movies"},
					}, dest)
				case "/Movies/Recommendations":
					gotParams = params
					return jsonInto([]map[string]any{
						{
							"RecommendationType": "SimilarToRecentlyPlayed",
							"BaselineItemName":   "Sunward Drift",
							"CategoryId":         "base-1",
							"Items": []map[string]any{
								{"Id": "m-shared", "Name": "Amber Horizon", "Type": "Movie"},
								{"Id": "m-shared", "Name": "Amber Horizon", "Type": "Movie"},
							},
						},
						{
							"RecommendationType": "SimilarToRecentlyPlayed",
							"BaselineItemName":   "Cobalt Harbor",
							"CategoryId":         "base-2",
							"Items": []map[string]any{
								{"Id": "m-shared", "Name": "Amber Horizon", "Type": "Movie"},
								{"Id": "m-2", "Name": "Quiet Tide", "Type": "Movie"},
							},
						},
						{
							"RecommendationType": "HasDirectorFromRecentlyPlayed",
							"BaselineItemName":   "Elena Vance",
							"CategoryId":         "dir-1",
							"Items":              []map[string]any{},
						},
					}, dest)
				default:
					return fmt.Errorf("unexpected endpoint %s", endpoint)
				}
			},
		}

		res := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
			"action":    "movie_recs",
			"parent_id": "Movies",
			"limit":     5,
		})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		if got := gotParams.Get("ParentId"); got != "lib-movies-1" {
			t.Errorf("ParentId = %q, want lib-movies-1", got)
		}
		out := structured[jf.RecommendationsOutput](t, res)
		if out.Categories == nil || len(*out.Categories) != 2 {
			t.Fatalf("categories = %+v, want 2 non-empty categories", out.Categories)
		}
		c0, c1 := (*out.Categories)[0], (*out.Categories)[1]
		if c0.BaselineItemName != "Sunward Drift" || c0.CategoryID != "base-1" || len(c0.Items) != 1 || !strings.Contains(c0.Reason, "Sunward Drift") {
			t.Errorf("category 0 = %+v", c0)
		}
		if c1.BaselineItemName != "Cobalt Harbor" || c1.CategoryID != "base-2" || len(c1.Items) != 2 || !strings.Contains(c1.Reason, "Cobalt Harbor") {
			t.Errorf("category 1 = %+v", c1)
		}
		if !slices.ContainsFunc(out.Notes, func(n string) bool { return strings.Contains(n, "Movies") }) {
			t.Errorf("expected library filter note in %v", out.Notes)
		}
	})

	t.Run("upcoming and next_up pass ParentId and include premiere_date", func(t *testing.T) {
		seen := make(map[string]string)
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
				switch endpoint {
				case "/Library/VirtualFolders":
					return jsonInto([]map[string]any{
						{"Name": "TV Shows", "ItemId": "lib-tv-1", "CollectionType": "tvshows"},
					}, dest)
				case "/Shows/Upcoming", "/Shows/NextUp":
					seen[endpoint] = params.Get("ParentId")
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{
								"Id":                "ep-1",
								"Name":              "Pilot",
								"Type":              "Episode",
								"SeriesName":        "Signal Fires",
								"ParentIndexNumber": 1,
								"IndexNumber":       2,
								"PremiereDate":      "2026-12-15T00:00:00.0000000Z",
							},
						},
						"TotalRecordCount": 1,
					}, dest)
				default:
					return fmt.Errorf("unexpected endpoint %s", endpoint)
				}
			},
		}

		for _, act := range []string{"upcoming", "next_up"} {
			res := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
				"action":    act,
				"parent_id": "TV Shows",
			})
			if res.IsError {
				t.Fatalf("%s: %s", act, resultText(t, res))
			}
			out := structured[jf.RecommendationsOutput](t, res)
			if out.Items == nil || len(*out.Items) != 1 || (*out.Items)[0].PremiereDate != "2026-12-15" {
				t.Errorf("%s items = %+v, want premiere_date 2026-12-15", act, out.Items)
			}
		}
		if seen["/Shows/Upcoming"] != "lib-tv-1" || seen["/Shows/NextUp"] != "lib-tv-1" {
			t.Errorf("seen ParentId = %v, want lib-tv-1 on both", seen)
		}
	})

	t.Run("upcoming flags episodes from Jellyfin 1-day lookback window", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "ep-past", "Name": "Yesterday Episode", "Type": "Episode", "SeriesName": "Signal Fires", "PremiereDate": "2020-01-01T00:00:00.0000000Z"},
					},
					"TotalRecordCount": 1,
				}, dest)
			},
		}
		res := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{"action": "upcoming"})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		out := structured[jf.RecommendationsOutput](t, res)
		if !slices.ContainsFunc(out.Notes, func(n string) bool { return strings.Contains(n, "1-day lookback") }) {
			t.Errorf("expected 1-day lookback note in %v", out.Notes)
		}
		if !slices.ContainsFunc(out.Notes, func(n string) bool { return strings.Contains(n, "all libraries") }) {
			t.Errorf("expected all-libraries scope note in %v", out.Notes)
		}
	})

	t.Run("parent_id on suggestions or similar returns isError naming supported actions", func(t *testing.T) {
		mc := &mockClient{}
		for _, act := range []string{"suggestions", "similar"} {
			args := map[string]any{
				"action":    act,
				"parent_id": "Movies",
			}
			if act == "similar" {
				args["item_id"] = "00000000000000000000000000000001"
			}
			res := callTool(t, mc, "", "jellyfin_recommendations", args)
			text := resultText(t, res)
			if !res.IsError || !strings.Contains(text, "latest, next_up, resume, upcoming, movie_recs, recently_played") {
				t.Errorf("%s: got isError=%v %q", act, res.IsError, text)
			}
		}
	})
}

func TestRecommendations_ResumeLatestSuggestionsSimilarMovieRecsNextUpAndPaging(t *testing.T) {
	var (
		lastEndpoint string
		lastParams   url.Values
	)
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			lastEndpoint = endpoint
			lastParams = maps.Clone(params)
			switch endpoint {
			case "/Library/VirtualFolders":
				return jsonInto([]map[string]any{
					{"Name": "Movies", "ItemId": "00000000000000000000000000000010", "CollectionType": "movies"},
					{"Name": "TV Shows", "ItemId": "00000000000000000000000000000020", "CollectionType": "tvshows"},
				}, dest)
			case "/UserItems/Resume":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id":           "00000000000000000000000000000091",
							"Name":         "Sunward Drift",
							"Type":         "Movie",
							"RunTimeTicks": int64(7200) * jf.TicksPerSecond,
							"UserData": map[string]any{
								"PlaybackPositionTicks": int64(1800) * jf.TicksPerSecond,
								"PlayedPercentage":      25.0,
								"LastPlayedDate":        "2026-05-01T21:15:00Z",
							},
						},
					},
					"TotalRecordCount": 1,
				}, dest)
			case "/Items/Latest":
				return jsonInto([]map[string]any{
					{"Id": "00000000000000000000000000000092", "Name": "Pilot", "Type": "Episode", "SeriesName": "Signal Fires", "DateCreated": "2026-05-02T14:00:00Z"},
				}, dest)
			case "/Items/Suggestions":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "00000000000000000000000000000093", "Name": "Cobalt Harbor", "Type": "Movie", "UserData": map[string]any{"Played": true}},
					},
					"TotalRecordCount": 12,
				}, dest)
			case "/Items/00000000000000000000000000000099/Similar":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "00000000000000000000000000000094", "Name": "Crimson Harbor", "Type": "Movie"},
					},
					"TotalRecordCount": 5,
				}, dest)
			case "/Movies/Recommendations":
				return jsonInto([]map[string]any{
					{
						"RecommendationType": "SimilarToRecentlyPlayed",
						"BaselineItemName":   "Sunward Drift",
						"CategoryId":         "cat-1",
						"Items": []map[string]any{
							{"Id": "dup-1", "Name": "Shared Pick", "Type": "Movie"},
						},
					},
					{
						"RecommendationType": "SimilarToLikedItem",
						"BaselineItemName":   "Cobalt Harbor",
						"CategoryId":         "cat-2",
						"Items": []map[string]any{
							{"Id": "dup-1", "Name": "Shared Pick", "Type": "Movie"},
						},
					},
				}, dest)
			case "/Shows/NextUp":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "ep-1", "Name": "Episode One", "Type": "Episode", "SeriesId": "00000000000000000000000000000055", "SeriesName": "Signal Fires", "Overview": "Long overview that should be omitted"},
					},
					"TotalRecordCount": 1,
				}, dest)
			case "/Items":
				if params.Get("IncludeItemTypes") == "Series" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "00000000000000000000000000000055", "Name": "Signal Fires", "Type": "Series"},
						},
						"TotalRecordCount": 1,
					}, dest)
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "rp-3", "Name": "Third Movie", "Type": "Movie", "Overview": "Should be omitted", "UserData": map[string]any{"LastPlayedDate": "2026-04-10T19:30:00Z"}},
					},
					"TotalRecordCount": 10,
				}, dest)
			default:
				return fmt.Errorf("unexpected endpoint %s", endpoint)
			}
		},
	}

	t.Run("resume returns progress, remaining_minutes, and type/library filters", func(t *testing.T) {
		res := callTool(t, mc, "find-media", "jellyfin_recommendations", map[string]any{
			"action":    "resume",
			"parent_id": "Movies",
			"type":      "Movie",
		})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		if lastEndpoint != "/UserItems/Resume" || lastParams.Get("IncludeItemTypes") != "Movie" || lastParams.Get("ParentId") != "00000000000000000000000000000010" {
			t.Errorf("unexpected resume query: endpoint=%s params=%v", lastEndpoint, lastParams)
		}
		out := structured[jf.RecommendationsOutput](t, res)
		if out.Items == nil || len(*out.Items) != 1 || (*out.Items)[0].RemainingMinutes == nil || *(*out.Items)[0].RemainingMinutes != 90 {
			t.Errorf("unexpected resume items: %+v", out.Items)
		}
	})

	t.Run("latest forwards type, is_played, group_items, and populates date_added", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
			"action":      "latest",
			"type":        "Episode",
			"is_played":   false,
			"group_items": false,
		})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		if lastEndpoint != "/Items/Latest" || lastParams.Get("IncludeItemTypes") != "Episode" || lastParams.Get("IsPlayed") != "false" || lastParams.Get("GroupItems") != "false" {
			t.Errorf("unexpected latest query: endpoint=%s params=%v", lastEndpoint, lastParams)
		}
		out := structured[jf.RecommendationsOutput](t, res)
		if out.Items == nil || len(*out.Items) != 1 || (*out.Items)[0].DateAdded != "2026-05-02" {
			t.Errorf("expected date_added 2026-05-02, got %+v", out.Items)
		}
	})

	t.Run("suggestions forwards type and media_type and reports total_count and played note", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
			"action":     "suggestions",
			"type":       "Movie",
			"media_type": "Video",
			"limit":      5,
		})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		if lastEndpoint != "/Items/Suggestions" || lastParams.Get("type") != "Movie" || lastParams.Get("mediaType") != "Video" {
			t.Errorf("unexpected suggestions query: endpoint=%s params=%v", lastEndpoint, lastParams)
		}
		out := structured[jf.RecommendationsOutput](t, res)
		if out.TotalCount == nil || *out.TotalCount != 12 {
			t.Errorf("expected total_count=12, got %v", out.TotalCount)
		}
	})

	t.Run("similar rejects non-GUID title with search hint and succeeds on 32-hex ID", func(t *testing.T) {
		bad := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
			"action":  "similar",
			"item_id": "Sunward Drift",
		})
		if !bad.IsError || !strings.Contains(resultText(t, bad), "jellyfin_search") {
			t.Errorf("expected title rejection with jellyfin_search hint, got: %s", resultText(t, bad))
		}

		ok := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
			"action":  "similar",
			"item_id": "00000000000000000000000000000099",
			"limit":   2,
		})
		if ok.IsError {
			t.Fatal(resultText(t, ok))
		}
		out := structured[jf.RecommendationsOutput](t, ok)
		if out.TotalCount == nil || *out.TotalCount != 5 {
			t.Errorf("expected total_count=5, got %v", out.TotalCount)
		}
	})

	t.Run("movie_recs defaults limit to 8, honors category_limit, and notes cross-category repeats", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
			"action":         "movie_recs",
			"category_limit": 3,
		})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		if lastParams.Get("ItemLimit") != "8" || lastParams.Get("CategoryLimit") != "3" {
			t.Errorf("expected ItemLimit=8 CategoryLimit=3, got %v", lastParams)
		}
		out := structured[jf.RecommendationsOutput](t, res)
		if !slices.ContainsFunc(out.Notes, func(n string) bool { return strings.Contains(n, "Shared Pick") }) {
			t.Errorf("expected cross-category repeat note for Shared Pick, got %v", out.Notes)
		}
	})

	t.Run("next_up resolves series_id, passes rewatching and cutoff_date, and trims overview", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
			"action":      "next_up",
			"series_id":   "Signal Fires",
			"rewatching":  true,
			"cutoff_date": "2026-01-15",
		})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		if lastEndpoint != "/Shows/NextUp" || lastParams.Get("SeriesId") != "00000000000000000000000000000055" || lastParams.Get("EnableRewatching") != "true" || lastParams.Get("NextUpDateCutoff") != "2026-01-15" {
			t.Errorf("unexpected next_up params: endpoint=%s params=%v", lastEndpoint, lastParams)
		}
		out := structured[jf.RecommendationsOutput](t, res)
		if out.Items == nil || len(*out.Items) != 1 || (*out.Items)[0].Overview != "" {
			t.Errorf("expected compact next_up row without overview, got %+v", out.Items)
		}
	})

	t.Run("recently_played pages with start_index and next_start_index", func(t *testing.T) {
		res := callTool(t, mc, "", "jellyfin_recommendations", map[string]any{
			"action":      "recently_played",
			"start_index": 2,
			"limit":       1,
		})
		if res.IsError {
			t.Fatal(resultText(t, res))
		}
		if lastParams.Get("StartIndex") != "2" || lastParams.Get("Limit") != "1" {
			t.Errorf("unexpected recently_played paging params: %v", lastParams)
		}
		out := structured[jf.RecommendationsOutput](t, res)
		if out.NextStartIndex == nil || *out.NextStartIndex != 3 || (*out.Items)[0].Overview != "" {
			t.Errorf("expected next_start_index=3 and empty overview, got %+v", out)
		}
	})
}

func TestBrowse_PipeNormalizationScopeNotesSortFieldsAndValidation(t *testing.T) {
	t.Run("normalizes comma-separated genre/tags/official_rating to pipes, returns genres on multi-genre queries, and echoes OR scope", func(t *testing.T) {
		var gotParams url.Values
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
				if endpoint != "/Items" {
					t.Errorf("unexpected endpoint %s", endpoint)
				}
				gotParams = maps.Clone(params)
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": "m-1", "Name": "Crimson Harbor", "Type": "Movie", "Genres": []string{"Horror", "Comedy"}},
						{"Id": "m-2", "Name": "Sunward Drift", "Type": "Movie", "Genres": []string{"Comedy"}},
					},
					"TotalRecordCount": 2,
				}, dest)
			},
		}
		res := callTool(t, mc, "", "jellyfin_browse", map[string]any{
			"type":            "Movie",
			"genre":           "Horror, Comedy, horror",
			"tags":            "cult, classic",
			"official_rating": "PG-13, R",
		})
		out := structured[jf.ItemListOutput](t, res)
		if gotParams.Get("Genres") != "Horror|Comedy" {
			t.Errorf("Genres = %q, want Horror|Comedy", gotParams.Get("Genres"))
		}
		if gotParams.Get("Tags") != "cult|classic" {
			t.Errorf("Tags = %q, want cult|classic", gotParams.Get("Tags"))
		}
		if gotParams.Get("OfficialRatings") != "PG-13|R" {
			t.Errorf("OfficialRatings = %q, want PG-13|R", gotParams.Get("OfficialRatings"))
		}
		if !strings.Contains(gotParams.Get("Fields"), "Genres") {
			t.Errorf("Fields = %q, want Genres included on multi-genre query", gotParams.Get("Fields"))
		}
		if len(out.Items) != 2 || !slices.Equal(out.Items[0].Genres, []string{"Horror", "Comedy"}) {
			t.Errorf("items[0].genres = %v, want [Horror Comedy]", out.Items)
		}
		if !hasNote(out.Notes, "ANY listed genre (OR, not AND)") || !hasNote(out.Notes, "Scope: type=Movie, genre=Horror|Comedy") {
			t.Errorf("notes = %v, want OR note and scope echo", out.Notes)
		}
	})

	t.Run("states missing-episode IsMissing scope on Episode and untyped queries, and has_subtitles=false scope", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, _ string, _ url.Values, dest any) error {
				return jsonInto(map[string]any{
					"Items":            []map[string]any{{"Id": "ep-1", "Name": "Pilot", "Type": "Episode"}},
					"TotalRecordCount": 42,
				}, dest)
			},
		}
		epOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Episode", "limit": 1}))
		if !hasNote(epOut.Notes, "do not send IsMissing") || !hasNote(epOut.Notes, "library_stats") {
			t.Errorf("Episode notes = %v, want IsMissing scope note", epOut.Notes)
		}

		untypedOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"has_subtitles": false}))
		if !hasNote(untypedOut.Notes, "Untyped scope") || !hasNote(untypedOut.Notes, "no subtitle tracks in any language") {
			t.Errorf("untyped + has_subtitles=false notes = %v, want untyped and subtitle scope notes", untypedOut.Notes)
		}
	})

	t.Run("populates sort keys for DateCreated, PremiereDate, and PlayCount, and Recursive=true on Filters2", func(t *testing.T) {
		var seenFields []string
		mc := &mockClient{
			getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
				seenFields = append(seenFields, params.Get("Fields"))
				return jsonInto(map[string]any{
					"Items": []map[string]any{{
						"Id":           "m-1",
						"Name":         "Crimson Harbor",
						"Type":         "Movie",
						"DateCreated":  "2026-04-10T12:00:00Z",
						"PremiereDate": "2024-11-15T00:00:00Z",
						"UserData":     map[string]any{"PlayCount": 0, "Played": false},
					}},
					"TotalRecordCount": 1,
				}, dest)
			},
		}

		dcOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Movie", "sort_by": "DateCreated"}))
		if dcOut.Items[0].DateAdded != "2026-04-10" || !strings.Contains(seenFields[0], "DateCreated") {
			t.Errorf("DateCreated sort: item=%+v fields=%q", dcOut.Items[0], seenFields[0])
		}

		pdOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Movie", "sort_by": "PremiereDate"}))
		if pdOut.Items[0].PremiereDate != "2024-11-15" || !strings.Contains(seenFields[1], "PremiereDate") {
			t.Errorf("PremiereDate sort: item=%+v fields=%q", pdOut.Items[0], seenFields[1])
		}

		pcOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"type": "Movie", "sort_by": "PlayCount"}))
		if pcOut.Items[0].PlayCount == nil || *pcOut.Items[0].PlayCount != 0 || !hasNote(pcOut.Notes, "single user's play_count") {
			t.Errorf("PlayCount sort: item=%+v notes=%v", pcOut.Items[0], pcOut.Notes)
		}

		lib := &languageLibrary{}
		_ = structured[jf.ItemListOutput](t, callTool(t, lib.client("12.1.0"), "", "jellyfin_browse", map[string]any{"audio_languages": "fre", "type": "Episode"}))
		if q := lib.requests["/Items/Filters2"]; len(q) != 1 || q[0].Get("Recursive") != "true" {
			t.Errorf("Filters2 query = %v, want Recursive=true", q)
		}
	})

	t.Run("validates premiere dates, min_community_rating bounds, and zero-match catalog hints", func(t *testing.T) {
		var gotParams url.Values
		mc := &mockClient{
			getFunc: func(_ context.Context, _ string, params url.Values, dest any) error {
				gotParams = maps.Clone(params)
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
			},
		}

		for _, bad := range []struct {
			args map[string]any
			want string
		}{
			{map[string]any{"min_premiere_date": "1980s"}, "min_premiere_date must be a date"},
			{map[string]any{"min_premiere_date": "2025-05-02", "max_premiere_date": "2025-05-01"}, "is later than max_premiere_date"},
			{map[string]any{"min_community_rating": 11}, "between 0 and 10"},
			{map[string]any{"min_community_rating": -0.5}, "between 0 and 10"},
			{map[string]any{"genre": " , | "}, "genre has no values"},
		} {
			res := callTool(t, mc, "", "jellyfin_browse", bad.args)
			if !res.IsError || !strings.Contains(resultText(t, res), bad.want) {
				t.Errorf("%v: got isError=%v %q, want %q", bad.args, res.IsError, resultText(t, res), bad.want)
			}
		}

		zeroOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
			"type":                 "Movie",
			"studio":               "Studio Horizon",
			"person":               "Elena Vance",
			"min_premiere_date":    "2020-01-01",
			"max_premiere_date":    "2020-01-01",
			"min_community_rating": 7.75,
			"limit":                900,
		}))
		if gotParams.Get("MinCommunityRating") != "7.75" {
			t.Errorf("MinCommunityRating = %q, want unrounded 7.75", gotParams.Get("MinCommunityRating"))
		}
		if gotParams.Get("MinPremiereDate") != "2020-01-01T00:00:00Z" || gotParams.Get("MaxPremiereDate") != "2020-01-01T23:59:59Z" {
			t.Errorf("premiere window = %q..%q", gotParams.Get("MinPremiereDate"), gotParams.Get("MaxPremiereDate"))
		}
		if !hasNote(zeroOut.Notes, "type='Studio'") || !hasNote(zeroOut.Notes, "type='Person'") || !hasNote(zeroOut.Notes, "clamped from 900 to 500") {
			t.Errorf("zero-match notes = %v", zeroOut.Notes)
		}
	})
}

func TestBrowse_ExtendedFiltersDateGroupingZeroHintsAndSearchTypedZeroNote(t *testing.T) {
	var lastItemsParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Artists":
				if params.Get("searchTerm") == "Sample Quartet" {
					return jsonInto(map[string]any{"Items": []map[string]any{
						{"Id": "aaaa1111aaaa1111aaaa1111aaaa1111", "Name": "Sample Quartet"},
					}}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{}}, dest)
			case "/Items/Filters2":
				if params.Get("ParentId") == "empty-genres-lib" {
					return jsonInto(map[string]any{"Genres": []string{}, "Tags": []string{}}, dest)
				}
				return jsonInto(map[string]any{
					"Genres": []string{"Science Fiction", "Drama"},
					"Tags":   []string{"4k-remaster", "festival"},
				}, dest)
			case "/Library/VirtualFolders":
				return jsonInto([]map[string]any{
					{"Name": "EmptyLib", "ItemId": "empty-genres-lib"},
				}, dest)
			case "/Genres":
				return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
			case "/Items":
				lastItemsParams = maps.Clone(params)
				if params.Get("Genres") != "" || params.Get("Tags") != "" || params.Get("searchTerm") != "" {
					return jsonInto(map[string]any{"Items": []map[string]any{}, "TotalRecordCount": 0}, dest)
				}
				if params.Get("IncludeItemTypes") == "Series" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{
								"Id":     "series-1",
								"Name":   "Signal Fires",
								"Type":   "Series",
								"Status": "Continuing",
								"UserData": map[string]any{
									"Played":            false,
									"PlayedPercentage":  50.0,
									"UnplayedItemCount": 3,
								},
							},
						},
						"TotalRecordCount": 1,
					}, dest)
				}
				if params.Get("IncludeItemTypes") == "Episode" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "ep-1", "Name": "Pilot", "Type": "Episode", "SeriesId": "s-1", "SeriesName": "Signal Fires", "DateCreated": "2026-03-10T12:00:00Z", "LocationType": "Virtual"},
						},
						"TotalRecordCount": 1,
					}, dest)
				}
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{
							"Id":              "m-1",
							"Name":            "Alpha Harbor",
							"Type":            "Movie",
							"CriticRating":    94.0,
							"CommunityRating": 8.8,
							"DateCreated":     "2026-03-10T12:00:00Z",
							"UserData":        map[string]any{"Likes": true},
						},
						{
							"Id":              "m-2",
							"Name":            "Beta Harbor",
							"Type":            "Movie",
							"CriticRating":    72.0,
							"CommunityRating": 9.5,
							"DateCreated":     "2026-03-12T12:00:00Z",
						},
					},
					"TotalRecordCount": 2,
				}, dest)
			}
			return nil
		},
	}

	t.Run("pass-through filters, artist lookup, person_types, min_resolution, critic_rating, liked, series_status, and is_missing", func(t *testing.T) {
		out := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
			"type":                "Movie",
			"name_starts_with":    "Al",
			"person":              "Avery Vance",
			"person_types":        "Director",
			"is_liked":            true,
			"is_resumable":        true,
			"has_tmdb_id":         false,
			"has_imdb_id":         true,
			"has_overview":        false,
			"min_critic_rating":   80,
			"max_official_rating": "PG-13",
			"min_resolution":      "1080p",
			"sort_by":             "CriticRating",
		}))
		for k, want := range map[string]string{
			"EnableImages":      "false",
			"NameStartsWith":    "Al",
			"Person":            "Avery Vance",
			"PersonTypes":       "Director",
			"Filters":           "Likes,IsResumable",
			"HasTmdbId":         "false",
			"HasImdbId":         "true",
			"HasOverview":       "false",
			"MinCriticRating":   "80",
			"MaxOfficialRating": "PG-13",
			"MinWidth":          "1400",
			"SortBy":            "CriticRating",
		} {
			if got := lastItemsParams.Get(k); got != want {
				t.Errorf("param %s = %q, want %q", k, got, want)
			}
		}
		if len(out.Items) == 0 || out.Items[0].CriticRating != 94 || out.Items[0].Liked == nil || !*out.Items[0].Liked {
			t.Errorf("unexpected movie item fields: %+v", out.Items)
		}

		_ = structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
			"type":   "Audio",
			"artist": "Sample Quartet",
		}))
		if got := lastItemsParams.Get("ArtistIds"); got != "aaaa1111aaaa1111aaaa1111aaaa1111" {
			t.Errorf("ArtistIds = %q", got)
		}

		sOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
			"series_status": "continuing",
			"is_played":     false,
		}))
		if lastItemsParams.Get("SeriesStatus") != "Continuing" || len(sOut.Items) != 1 || sOut.Items[0].Status != "Continuing" || sOut.Items[0].UnplayedCount == nil || *sOut.Items[0].UnplayedCount != 3 || sOut.Items[0].Progress != "" {
			t.Errorf("series browse = %+v (params=%v)", sOut.Items, lastItemsParams)
		}
		if !hasNote(sOut.Notes, "partially watched shows") {
			t.Errorf("missing partial-series played note: %v", sOut.Notes)
		}
	})

	t.Run("date-created window supports custom sort_by in memory and group_by_series", func(t *testing.T) {
		sorted := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
			"type":             "Movie",
			"min_date_created": "2026-03-01",
			"sort_by":          "CommunityRating",
			"sort_order":       "Descending",
		}))
		if len(sorted.Items) != 2 || sorted.Items[0].ID != "m-2" {
			t.Errorf("expected m-2 (rating 9.5) first on in-memory CommunityRating sort, got %+v", sorted.Items)
		}

		grouped := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
			"type":             "Episode",
			"group_by_series":  true,
			"min_date_created": "2026-03-01",
			"is_missing":       true,
		}))
		if lastItemsParams.Get("IsMissing") != "true" || len(grouped.Items) != 1 || grouped.Items[0].Name != "Signal Fires" {
			t.Errorf("group_by_series + min_date_created + is_missing = %+v (params=%v)", grouped, lastItemsParams)
		}
	})

	t.Run("zero-match genre/tags list Filters2 values or untagged note, validation rejects bad enums, and search typed 0-hit prompts retry without type", func(t *testing.T) {
		zGenre := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"genre": "Sci-Fi", "tags": "hdr"}))
		if !hasNote(zGenre.Notes, "Science Fiction, Drama") || !hasNote(zGenre.Notes, "4k-remaster, festival") {
			t.Errorf("expected Filters2 genres and tags in zero-match notes, got: %v", zGenre.Notes)
		}

		zUntagged := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{"parent_id": "EmptyLib", "genre": "Sci-Fi"}))
		if !hasNote(zUntagged.Notes, "No items in this scope have genre tags assigned") {
			t.Errorf("expected untagged library genre note, got: %v", zUntagged.Notes)
		}

		for _, bad := range []map[string]any{
			{"type": "MadeUpType"},
			{"sort_by": "MadeUpSort"},
			{"sort_order": "Diagonal"},
			{"min_critic_rating": 120},
			{"person": "0123456789abcdef0123456789abcdef,Avery Vance"},
			{"person_types": "Director"},
			{"series_status": "Hiatus"},
			{"is_resumable": false},
		} {
			res := callTool(t, mc, "", "jellyfin_browse", bad)
			if !res.IsError {
				t.Errorf("expected IsError=true for %v, got: %s", bad, resultText(t, res))
			}
		}

		sTyped := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_search", map[string]any{"query": "Signal Fires", "type": "Movie"}))
		if !hasNote(sTyped.Notes, "retry without type") {
			t.Errorf("expected retry-without-type note on 0-hit typed search, got: %v", sTyped.Notes)
		}

		sGenre := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_search", map[string]any{"type": "Genre"}))
		if !hasNote(sGenre.Notes, "no items in this scope have genre tags assigned") {
			t.Errorf("expected untagged-genre note on 0-hit Genre search, got: %v", sGenre.Notes)
		}

		// type='Genre,Movie' scopes /Genres by IncludeItemTypes=Movie.
		var gotGenreItemTypes string
		var gotBrowseArtistIDs, gotBrowseTypes string
		sMC := &mockClient{
			getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
				switch endpoint {
				case "/Genres":
					gotGenreItemTypes = params.Get("IncludeItemTypes")
					return jsonInto(map[string]any{
						"Items":            []map[string]any{{"Id": "g-thriller", "Name": "Thriller", "Type": "Genre"}},
						"TotalRecordCount": 1,
					}, dest)
				case "/Artists":
					return jsonInto(map[string]any{
						"Items":            []map[string]any{{"Id": "0123456789abcdef0123456789abcdef", "Name": "Cinder Harbor", "Type": "MusicArtist"}},
						"TotalRecordCount": 1,
					}, dest)
				case "/Items":
					gotBrowseArtistIDs = params.Get("ArtistIds")
					gotBrowseTypes = params.Get("IncludeItemTypes")
					return jsonInto(map[string]any{
						"Items":            []map[string]any{{"Id": "alb-1", "Name": "Open Road", "Type": "MusicAlbum"}},
						"TotalRecordCount": 1,
					}, dest)
				default:
					return jsonInto(map[string]any{"Items": []any{}, "TotalRecordCount": 0}, dest)
				}
			},
		}
		gmOut := structured[jf.ItemListOutput](t, callTool(t, sMC, "find-media", "jellyfin_search", map[string]any{"type": "Genre,Movie"}))
		if gotGenreItemTypes != "Movie" || gmOut.Shown != 1 || !strings.Contains(gmOut.ActionScope, "Genre (items=Movie)") {
			t.Errorf("expected Genre,Movie IncludeItemTypes=Movie, got param=%q scope=%q shown=%d", gotGenreItemTypes, gmOut.ActionScope, gmOut.Shown)
		}
		albOut := structured[jf.ItemListOutput](t, callTool(t, sMC, "find-media", "jellyfin_browse", map[string]any{"artist": "Cinder Harbor", "type": "MusicAlbum"}))
		if gotBrowseArtistIDs != "0123456789abcdef0123456789abcdef" || gotBrowseTypes != "MusicAlbum" || albOut.Shown != 1 {
			t.Errorf("expected browse artist+MusicAlbum resolution, got artistIDs=%q types=%q shown=%d", gotBrowseArtistIDs, gotBrowseTypes, albOut.Shown)
		}
	})
}
