package tools_test

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// userDataCall is one write request the mock client received.
type userDataCall struct {
	method   string
	endpoint string
	params   url.Values
}

// recordUserDataCalls returns a mock client that appends every POST and
// DELETE it receives to calls.
func recordUserDataCalls(calls *[]userDataCall) *mockClient {
	return &mockClient{
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, _ any) error {
			*calls = append(*calls, userDataCall{"POST", endpoint, params})
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, params url.Values) error {
			*calls = append(*calls, userDataCall{"DELETE", endpoint, params})
			return nil
		},
	}
}

func TestUserData_SimpleActions(t *testing.T) {
	tests := []struct {
		action   string
		method   string
		endpoint string
		query    string
		message  string
	}{
		{"favorite", "POST", "/UserFavoriteItems/item-123", "UserId=test-user-id", "Item added to favorites."},
		{"unfavorite", "DELETE", "/UserFavoriteItems/item-123", "UserId=test-user-id", "Item removed from favorites."},
		{"like", "POST", "/UserItems/item-123/Rating", "UserId=test-user-id&likes=true", "Item rated: liked."},
		{"dislike", "POST", "/UserItems/item-123/Rating", "UserId=test-user-id&likes=false", "Item rated: disliked."},
		{"clear_rating", "DELETE", "/UserItems/item-123/Rating", "UserId=test-user-id", "Rating cleared."},
		{"mark_played", "POST", "/UserPlayedItems/item-123", "UserId=test-user-id", "Item marked as played."},
		{"mark_unplayed", "DELETE", "/UserPlayedItems/item-123", "UserId=test-user-id", "Item marked as unplayed."},
	}
	for _, tt := range tests {
		t.Run(tt.action, func(t *testing.T) {
			var calls []userDataCall
			args := map[string]any{
				"action":  tt.action,
				"item_id": "item-123",
			}
			if tt.action == "mark_unplayed" {
				args["confirm"] = true
			}
			result := callTool(t, recordUserDataCalls(&calls), "", "jellyfin_user_data", args)

			if text := resultText(t, result); result.IsError || text != tt.message {
				t.Fatalf("result = %q (error=%v), want %q", text, result.IsError, tt.message)
			}
			if len(calls) != 1 {
				t.Fatalf("got %d requests, want 1: %+v", len(calls), calls)
			}
			got := calls[0]
			if got.method != tt.method || got.endpoint != tt.endpoint {
				t.Errorf("request = %s %s, want %s %s", got.method, got.endpoint, tt.method, tt.endpoint)
			}
			if q := got.params.Encode(); q != tt.query {
				t.Errorf("query = %q, want %q", q, tt.query)
			}
		})
	}
}

// No request may carry the user or rating of an earlier call on the same
// server, wherever the action table and its template params are held.
func TestUserData_SimpleActionsDoNotShareParams(t *testing.T) {
	var calls []userDataCall
	mc := recordUserDataCalls(&calls)
	var currentUser string
	mc.getUserIDFunc = func(context.Context) (string, error) { return currentUser, nil }
	cs := newTestSession(t, mc, "")

	steps := []struct {
		user, action, itemID string
		method, endpoint     string
		query                string
	}{
		{"user-a", "like", "item-1", "POST", "/UserItems/item-1/Rating", "UserId=user-a&likes=true"},
		{"user-b", "favorite", "item-2", "POST", "/UserFavoriteItems/item-2", "UserId=user-b"},
		{"user-c", "dislike", "item-3", "POST", "/UserItems/item-3/Rating", "UserId=user-c&likes=false"},
		{"user-d", "mark_unplayed", "item-4", "DELETE", "/UserPlayedItems/item-4", "UserId=user-d"},
		{"user-e", "like", "item-5", "POST", "/UserItems/item-5/Rating", "UserId=user-e&likes=true"},
	}
	for _, s := range steps {
		currentUser = s.user
		args := map[string]any{"action": s.action, "item_id": s.itemID}
		if s.action == "mark_unplayed" {
			args["confirm"] = true
		}
		result, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "jellyfin_user_data",
			Arguments: args,
		})
		if err != nil {
			t.Fatalf("CallTool(%s): %v", s.action, err)
		}
		if result.IsError {
			t.Fatalf("%s: unexpected error: %s", s.action, resultText(t, result))
		}
	}

	// Every request is checked after the last call has run, so a later call
	// that mutated an earlier request's params fails here too.
	if len(calls) != len(steps) {
		t.Fatalf("got %d requests, want %d: %+v", len(calls), len(steps), calls)
	}
	for i, s := range steps {
		got := calls[i]
		if got.method != s.method || got.endpoint != s.endpoint {
			t.Errorf("request %d (%s) = %s %s, want %s %s", i, s.action, got.method, got.endpoint, s.method, s.endpoint)
		}
		if q := got.params.Encode(); q != s.query {
			t.Errorf("request %d (%s) query = %q, want %q", i, s.action, q, s.query)
		}
	}
}

func TestUserData_GetUserData(t *testing.T) {
	tests := []struct {
		name    string
		payload map[string]any
		want    []string
	}{
		{
			name: "liked with positive rating",
			payload: map[string]any{
				"PlayCount":             3,
				"IsFavorite":            true,
				"Played":                true,
				"Rating":                8.5,
				"Likes":                 true,
				"PlaybackPositionTicks": 0,
			},
			want: []string{`"play_count":3`, `"rating":8.5`, `"likes":true`},
		},
		{
			name: "disliked reports likes false alongside rating 1",
			payload: map[string]any{
				"PlayCount":  0,
				"IsFavorite": false,
				"Played":     false,
				"Rating":     1,
				"Likes":      false,
			},
			want: []string{`"rating":1`, `"likes":false`},
		},
		{
			name: "zero rating preserved instead of omitted",
			payload: map[string]any{
				"PlayCount":  0,
				"IsFavorite": false,
				"Played":     false,
				"Rating":     0,
				"Likes":      false,
			},
			want: []string{`"rating":0`, `"likes":false`},
		},
		{
			name: "unrated reports null rating and null likes",
			payload: map[string]any{
				"PlayCount":  0,
				"IsFavorite": false,
				"Played":     false,
			},
			want: []string{`"rating":null`, `"likes":null`},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var gotEndpoint string
			var gotParams url.Values
			mc := &mockClient{
				getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
					gotEndpoint, gotParams = endpoint, params
					return jsonInto(tt.payload, dest)
				},
			}

			result := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
				"action":  "get_user_data",
				"item_id": "item-123",
			})

			text := resultText(t, result)
			if result.IsError {
				t.Fatalf("unexpected error: %s", text)
			}
			if gotEndpoint != "/UserItems/item-123/UserData" {
				t.Errorf("endpoint = %q, want /UserItems/item-123/UserData", gotEndpoint)
			}
			if q := gotParams.Encode(); q != "UserId=test-user-id" {
				t.Errorf("query = %q, want UserId=test-user-id", q)
			}
			for _, sub := range tt.want {
				if !strings.Contains(text, sub) {
					t.Errorf("expected %s in result, got: %s", sub, text)
				}
			}
		})
	}
}

func TestUserData_Rate(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	var capturedBody any
	mc := &mockClient{
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			gotEndpoint, gotParams, capturedBody = endpoint, params, body
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
		"action":  "rate",
		"item_id": "item-123",
		"rating":  8.5,
	})

	text := resultText(t, result)
	if !strings.Contains(text, "8.5") {
		t.Errorf("expected rating value in result, got: %s", text)
	}
	if gotEndpoint != "/UserItems/item-123/UserData" {
		t.Errorf("endpoint = %q, want /UserItems/item-123/UserData", gotEndpoint)
	}
	if q := gotParams.Encode(); q != "UserId=test-user-id" {
		t.Errorf("query = %q, want UserId=test-user-id", q)
	}
	if capturedBody == nil {
		t.Error("expected body to be sent")
	}
}

func TestUserData_SetUserData(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	var gotBody map[string]any
	mc := &mockClient{
		postNoContentFunc: func(_ context.Context, endpoint string, params url.Values, body any) error {
			gotEndpoint, gotParams = endpoint, params
			gotBody, _ = body.(map[string]any)
			return nil
		},
	}

	result := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
		"action":  "set_user_data",
		"item_id": "item-123",
		"played":  true,
		"confirm": true,
	})

	if text := resultText(t, result); result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if gotEndpoint != "/UserItems/item-123/UserData" {
		t.Errorf("endpoint = %q, want /UserItems/item-123/UserData", gotEndpoint)
	}
	if q := gotParams.Encode(); q != "UserId=test-user-id" {
		t.Errorf("query = %q, want UserId=test-user-id", q)
	}
	if played, _ := gotBody["Played"].(bool); !played {
		t.Errorf("body = %v, want Played=true", gotBody)
	}
}

func TestUserData_SetUserDataPromptNamesItemUserAndFormattedFields(t *testing.T) {
	posts := 0
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			switch endpoint {
			case "/Items/item-123":
				return jsonInto(map[string]any{"Name": "Test Movie"}, dest)
			case "/Users/test-user-id":
				return jsonInto(map[string]any{"Name": "User A"}, dest)
			}
			return nil
		},
		postNoContentFunc: func(context.Context, string, url.Values, any) error {
			posts++
			return nil
		},
	}

	res := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
		"action":         "set_user_data",
		"item_id":        "item-123",
		"played":         false,
		"position_ticks": int64(600 * 10_000_000),
	})
	text := resultText(t, res)
	for _, want := range []string{
		"CONFIRMATION REQUIRED",
		"Update play state of 'Test Movie' for user 'User A' (played=false, position=00:10:00)?",
		"Other play state fields stay unchanged.",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	}
	if posts != 0 {
		t.Errorf("posts = %d, want 0 without confirmation", posts)
	}
}

func TestPlaylists_List(t *testing.T) {
	var gotEndpoint string
	var gotParams url.Values
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			gotEndpoint, gotParams = endpoint, params
			return jsonInto(map[string]any{
				"Items": []map[string]any{
					{"Id": "playlist-1", "Name": "Playlist A", "ChildCount": 4},
				},
				"TotalRecordCount": 1,
			}, dest)
		},
	}

	result := callTool(t, mc, "", "jellyfin_playlists", map[string]any{
		"action": "list",
	})

	text := resultText(t, result)
	if result.IsError {
		t.Fatalf("unexpected error: %s", text)
	}
	if gotEndpoint != "/Items" {
		t.Errorf("endpoint = %q, want /Items", gotEndpoint)
	}
	for key, want := range map[string]string{
		"UserId":           "test-user-id",
		"IncludeItemTypes": "Playlist",
		"Recursive":        "true",
	} {
		if got := gotParams.Get(key); got != want {
			t.Errorf("param %s = %q, want %q", key, got, want)
		}
	}
	if !strings.Contains(text, "Playlist A") {
		t.Errorf("expected playlist name in result, got: %s", text)
	}
}

func TestPlaylists_Get_ReportsExactTotalRuntime(t *testing.T) {
	const sec = int64(10_000_000)
	t.Run("movies sum exact ticks and note floored per-item minutes", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if endpoint == "/Playlists/0123456789abcdef0123456789abcdef/Items" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "m-1", "Name": "Harbor Lights", "Type": "Movie", "RunTimeTicks": float64((108*60 + 35) * sec)},
							{"Id": "m-2", "Name": "Copper Tide", "Type": "Movie", "RunTimeTicks": float64((109*60 + 15) * sec)},
							{"Id": "m-3", "Name": "Unmeasured Short", "Type": "Movie"},
						},
						"TotalRecordCount": 3,
					}, dest)
				}
				return nil
			},
		}
		res := callTool(t, mc, "", "jellyfin_playlists", map[string]any{
			"action":      "get",
			"playlist_id": "0123456789abcdef0123456789abcdef",
		})
		text := resultText(t, res)
		if res.IsError {
			t.Fatalf("unexpected error: %s", text)
		}
		for _, want := range []string{
			"Playlist items (3; total runtime 3h 37m 50s, or 217m 50s; 1 entry without runtime excluded; per-item runtime_minutes values are rounded down)",
			`"runtime_minutes":108`,
			`"runtime_minutes":109`,
		} {
			if !strings.Contains(text, want) {
				t.Errorf("missing %q in %s", want, text)
			}
		}
	})

	t.Run("audio tracks sum sub-minute lengths without floored-minutes note", func(t *testing.T) {
		mc := &mockClient{
			getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
				if endpoint == "/Playlists/fedcba9876543210fedcba9876543210/Items" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": "a-1", "Name": "Overture", "Type": "Audio", "RunTimeTicks": float64(45 * sec)},
							{"Id": "a-2", "Name": "Harbor Song", "Type": "Audio", "RunTimeTicks": float64((3*60 + 45) * sec)},
						},
						"TotalRecordCount": 2,
					}, dest)
				}
				return nil
			},
		}
		res := callTool(t, mc, "", "jellyfin_playlists", map[string]any{
			"action":      "get",
			"playlist_id": "fedcba9876543210fedcba9876543210",
		})
		text := resultText(t, res)
		if res.IsError {
			t.Fatalf("unexpected error: %s", text)
		}
		want := "Playlist items (2; total runtime 4m 30s)"
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in %s", want, text)
		}
	})
}

// An item_ids element holding a comma-separated list counts each ID, so the
// confirmation names as many items as the request removes.
func TestCollections_RemoveItemsCountsEveryID(t *testing.T) {
	var sent string
	mc := &mockClient{delFunc: func(_ context.Context, _ string, params url.Values) error { sent = params.Get("ids"); return nil }}
	result := callTool(t, mc, "", "jellyfin_collections", map[string]any{"action": "remove_items", "collection_id": "col-1", "item_ids": []string{"a,b", "c"}})
	if text := resultText(t, result); !strings.Contains(text, "Remove 'a', 'b', 'c' from collection") {
		t.Errorf("got %s", text)
	}
	callTool(t, mc, "", "jellyfin_collections", map[string]any{"action": "remove_items", "collection_id": "col-1", "item_ids": []string{"a,b", "c"}, "confirm": true})
	if sent != "a,b,c" {
		t.Errorf("ids = %q, want a,b,c", sent)
	}
}

func TestCollections_VerifiesMembershipAndDeduplicatesIDs(t *testing.T) {
	const (
		colID = "50000000000000000000000000000010"
		m1    = "10000000000000000000000000000001"
		m2    = "10000000000000000000000000000002"
		m3    = "10000000000000000000000000000003"
	)
	catalog := map[string]map[string]any{
		m1: {"Id": m1, "Name": "Film One", "Type": "Movie"},
		m2: {"Id": m2, "Name": "Film Two", "Type": "Movie"},
		m3: {"Id": m3, "Name": "Film Three", "Type": "Movie"},
	}
	var members []string
	var created bool
	var lastPostIDs, lastDelIDs string

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Items/"+colID:
				return jsonInto(map[string]any{"Id": colID, "Name": "Sample Anthology", "Type": "BoxSet"}, dest)
			case endpoint == "/Items" && params.Get("IncludeItemTypes") == "BoxSet":
				if !created {
					return jsonInto(map[string]any{"Items": []map[string]any{}}, dest)
				}
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": colID, "Name": "Sample Anthology", "Type": "BoxSet"}}}, dest)
			case endpoint == "/Items" && params.Get("ParentId") == colID:
				items := make([]map[string]any, 0, len(members))
				for _, id := range members {
					if it, ok := catalog[id]; ok {
						items = append(items, it)
					}
				}
				return jsonInto(map[string]any{"Items": items}, dest)
			case endpoint == "/Items" && params.Get("Ids") != "":
				items := []map[string]any{}
				for _, id := range strings.Split(params.Get("Ids"), ",") {
					if it, ok := catalog[id]; ok {
						items = append(items, it)
					}
				}
				return jsonInto(map[string]any{"Items": items}, dest)
			}
			return nil
		},
		postFunc: func(_ context.Context, endpoint string, params url.Values, _ any, dest any) error {
			if endpoint == "/Collections" {
				created = true
				if raw := params.Get("ids"); raw != "" {
					members = strings.Split(raw, ",")
				}
				return jsonInto(map[string]any{"Id": colID}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, _ string, params url.Values, _ any) error {
			lastPostIDs = params.Get("ids")
			for _, id := range strings.Split(lastPostIDs, ",") {
				if id != "" {
					members = append(members, id)
				}
			}
			return nil
		},
		delFunc: func(_ context.Context, _ string, params url.Values) error {
			lastDelIDs = params.Get("ids")
			drop := map[string]bool{}
			for _, id := range strings.Split(lastDelIDs, ",") {
				drop[id] = true
			}
			kept := members[:0]
			for _, id := range members {
				if !drop[id] {
					kept = append(kept, id)
				}
			}
			members = kept
			return nil
		},
	}

	// create deduplicates initial item_ids and reports verified count + names.
	createRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":   "create",
		"name":     "Sample Anthology",
		"item_ids": []any{m1, m1},
	})
	if createText := resultText(t, createRes); createRes.IsError || !strings.Contains(createText, "with 1 item ('Film One'") {
		t.Fatalf("create output = %s", createText)
	}

	// add_items deduplicates input, skips already-present m1, posts only m2, and reports exact counts.
	addRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":        "add_items",
		"collection_id": colID,
		"item_ids":      []any{m1, m1, m2},
	})
	addText := resultText(t, addRes)
	if addRes.IsError || lastPostIDs != m2 {
		t.Fatalf("add_items err=%v lastPostIDs=%q text=%s", addRes.IsError, lastPostIDs, addText)
	}
	for _, want := range []string{"Added 1 new item ('Film Two')", "collection now has 2 items", "Skipped 1 item already in the collection ('Film One')", "removed 1 duplicate entry from item_ids before sending"} {
		if !strings.Contains(addText, want) {
			t.Errorf("add_items output missing %q: %s", want, addText)
		}
	}

	// remove_items on non-member m3 fails before CONFIRMATION REQUIRED with 0 DELETE calls.
	nonMemRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":        "remove_items",
		"collection_id": colID,
		"item_ids":      []any{m3},
	})
	nonMemText := resultText(t, nonMemRes)
	if !nonMemRes.IsError || strings.Contains(nonMemText, "CONFIRMATION REQUIRED") || !strings.Contains(nonMemText, "is not a member of collection 'Sample Anthology'") {
		t.Fatalf("expected non-member error before gate, got IsError=%v text=%s", nonMemRes.IsError, nonMemText)
	}
	if lastDelIDs != "" {
		t.Fatalf("unexpected DELETE on non-member: %q", lastDelIDs)
	}

	// remove_items on real member m2 previews, then removes and echoes remaining member m1.
	remPreview := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":        "remove_items",
		"collection_id": colID,
		"item_ids":      []any{m2},
	})
	if !strings.Contains(resultText(t, remPreview), "CONFIRMATION REQUIRED") {
		t.Fatalf("expected confirmation prompt, got: %s", resultText(t, remPreview))
	}
	remConfirm := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":        "remove_items",
		"collection_id": colID,
		"item_ids":      []any{m2},
		"confirm":       true,
	})
	remConfirmText := resultText(t, remConfirm)
	if remConfirm.IsError || lastDelIDs != m2 {
		t.Fatalf("confirmed remove_items err=%v lastDelIDs=%q text=%s", remConfirm.IsError, lastDelIDs, remConfirmText)
	}
	for _, want := range []string{"Removed 1 item ('Film Two')", "1 item remaining: 'Film One'"} {
		if !strings.Contains(remConfirmText, want) {
			t.Errorf("remove_items output missing %q: %s", want, remConfirmText)
		}
	}
}

func TestUserData_HardeningGatingCrossUserBatchTitlesAndValidation(t *testing.T) {
	const (
		movieHex  = "11111111111111111111111111111111"
		movie2Hex = "22222222222222222222222222222222"
		seriesHex = "33333333333333333333333333333333"
		userAHex  = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		userBHex  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	)
	var (
		userGets      int
		lastPostPath  string
		lastPostQuery url.Values
		lastPostBody  map[string]any
		delPaths      []string
		forbidWrites  bool
		seriesUnp     = 0
	)

	mc := &mockClient{
		getUserIDFunc: func(context.Context) (string, error) {
			userGets++
			return userAHex, nil
		},
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch endpoint {
			case "/Users":
				return jsonInto([]map[string]any{
					{"Id": userAHex, "Name": "CallerA", "Policy": map[string]any{"IsAdministrator": true}},
					{"Id": userBHex, "Name": "ViewerB", "Policy": map[string]any{"IsAdministrator": false}},
				}, dest)
			case "/Users/" + userAHex:
				return jsonInto(map[string]any{"Id": userAHex, "Name": "CallerA"}, dest)
			case "/Users/" + userBHex:
				return jsonInto(map[string]any{"Id": userBHex, "Name": "ViewerB"}, dest)
			case "/Items":
				st := params.Get("SearchTerm")
				switch st {
				case "Harbor Lantern":
					return jsonInto(map[string]any{"Items": []map[string]any{
						{"Id": movieHex, "Name": "Harbor Lantern", "Type": "Movie", "ProductionYear": 2020},
					}}, dest)
				case "Twin Horizon":
					return jsonInto(map[string]any{"Items": []map[string]any{
						{"Id": movieHex, "Name": "Twin Horizon", "Type": "Movie", "ProductionYear": 1998},
						{"Id": movie2Hex, "Name": "Twin Horizon", "Type": "Movie", "ProductionYear": 2022},
					}}, dest)
				default:
					return jsonInto(map[string]any{"Items": []map[string]any{}}, dest)
				}
			case "/Items/" + movieHex:
				return jsonInto(map[string]any{
					"Id":           movieHex,
					"Name":         "Harbor Lantern",
					"Type":         "Movie",
					"RunTimeTicks": int64(3600 * 10_000_000),
					"UserData": map[string]any{
						"Played":                true,
						"PlayCount":             2,
						"IsFavorite":            false,
						"Rating":                7.0,
						"Likes":                 true,
						"PlaybackPositionTicks": int64(300 * 10_000_000),
					},
				}, dest)
			case "/Items/" + movie2Hex:
				return jsonInto(map[string]any{
					"Id":   movie2Hex,
					"Name": "Copper Horizon",
					"Type": "Movie",
				}, dest)
			case "/Items/" + seriesHex:
				return jsonInto(map[string]any{
					"Id":                 seriesHex,
					"Name":               "Signal Fires",
					"Type":               "Series",
					"RecursiveItemCount": 6,
					"UserData": map[string]any{
						"Played":            true,
						"PlayCount":         1,
						"UnplayedItemCount": seriesUnp,
					},
				}, dest)
			case "/UserItems/" + seriesHex + "/UserData":
				return jsonInto(map[string]any{
					"Played":            seriesUnp == 0,
					"PlayCount":         1,
					"UnplayedItemCount": seriesUnp,
				}, dest)
			case "/UserItems/" + movieHex + "/UserData":
				return jsonInto(map[string]any{
					"Played":                true,
					"PlayCount":             2,
					"IsFavorite":            false,
					"Rating":                1.0,
					"Likes":                 false,
					"PlaybackPositionTicks": int64(0),
					"LastPlayedDate":        "2026-11-28T20:15:00Z",
				}, dest)
			}
			return nil
		},
		postFunc: func(_ context.Context, endpoint string, params url.Values, reqBody any, dest any) error {
			if forbidWrites {
				return &jf.APIError{StatusCode: 403, Body: "Forbidden"}
			}
			lastPostPath = endpoint
			lastPostQuery = params
			lastPostBody, _ = reqBody.(map[string]any)
			return jsonInto(map[string]any{"Played": true, "PlayCount": 3, "Likes": false}, dest)
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			if forbidWrites {
				return &jf.APIError{StatusCode: 403, Body: "Forbidden"}
			}
			delPaths = append(delPaths, endpoint)
			if strings.HasSuffix(endpoint, seriesHex) {
				seriesUnp = 6
			}
			return nil
		},
	}

	t.Run("mark_unplayed gates with series episode count and reports affected episodes after confirm", func(t *testing.T) {
		delPaths = nil
		seriesUnp = 0
		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		prev, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "jellyfin_user_data",
			Arguments: map[string]any{"action": "mark_unplayed", "item_id": seriesHex},
		})
		prevText := resultText(t, prev)
		if err != nil || !strings.Contains(prevText, "CONFIRMATION REQUIRED") || !strings.Contains(prevText, "6 episodes") {
			t.Fatalf("mark_unplayed preview = %s (err=%v)", prevText, err)
		}
		if len(delPaths) != 0 {
			t.Fatalf("unexpected DELETE before confirm: %v", delPaths)
		}
		done, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
			Name:      "jellyfin_user_data",
			Arguments: map[string]any{"action": "mark_unplayed", "item_id": seriesHex, "confirm": true},
		})
		doneText := resultText(t, done)
		if err != nil || done.IsError || len(delPaths) != 1 {
			t.Fatalf("mark_unplayed confirm = %s (err=%v, dels=%v)", doneText, err, delPaths)
		}
		for _, want := range []string{"'Signal Fires'", "affecting 6 episodes", "unplayed_item_count=6"} {
			if !strings.Contains(doneText, want) {
				t.Errorf("mark_unplayed output missing %q: %s", want, doneText)
			}
		}
	})

	t.Run("user_id, date_played, last_played_date, title resolution, item_ids batching, and old->new rating replies", func(t *testing.T) {
		mpRes := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
			"action":      "mark_played",
			"item_id":     "Harbor Lantern",
			"user_id":     "ViewerB",
			"date_played": "2026-11-28",
		})
		mpText := resultText(t, mpRes)
		if mpRes.IsError || lastPostPath != "/UserPlayedItems/"+movieHex || lastPostQuery.Get("UserId") != userBHex || lastPostQuery.Get("datePlayed") == "" {
			t.Fatalf("mark_played title+user+date = %s (path=%s query=%v)", mpText, lastPostPath, lastPostQuery)
		}
		for _, want := range []string{"'Harbor Lantern' for user 'ViewerB'", "date_played=2026-11-28"} {
			if !strings.Contains(mpText, want) {
				t.Errorf("mark_played output missing %q: %s", want, mpText)
			}
		}

		meRes := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
			"action":  "mark_played",
			"item_id": movieHex,
			"user_id": "me",
		})
		if meRes.IsError || lastPostQuery.Get("UserId") != userAHex {
			t.Fatalf("mark_played user_id=me = %s (query=%v)", resultText(t, meRes), lastPostQuery)
		}

		rateRes := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
			"action": "rate", "item_id": movieHex, "rating": 7.25,
		})
		rateText := resultText(t, rateRes)
		if rateRes.IsError || !strings.Contains(rateText, "rating 7 -> 7.25") || !strings.Contains(rateText, "thumbs-down/dislike") {
			t.Errorf("rate output = %s", rateText)
		}

		dislikeRes := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
			"action": "dislike", "item_id": movieHex,
		})
		if dislikeRes.IsError || !strings.Contains(resultText(t, dislikeRes), "rating 7 -> 1; Jellyfin stores dislike as rating=1") {
			t.Errorf("dislike output = %s", resultText(t, dislikeRes))
		}

		batchFav := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
			"action":   "favorite",
			"item_ids": []any{movieHex, movie2Hex},
		})
		if batchFav.IsError || !strings.Contains(resultText(t, batchFav), "'Harbor Lantern'") || !strings.Contains(resultText(t, batchFav), "'Copper Horizon'") {
			t.Errorf("batch favorite = %s", resultText(t, batchFav))
		}

		cs := newClientSession(t, mc, "", &mcp.ClientOptions{}, nil)
		setArgs := map[string]any{
			"action":           "set_user_data",
			"item_id":          movieHex,
			"user_id":          "ViewerB",
			"play_count":       4,
			"last_played_date": "2026-11-29T21:00:00Z",
		}
		setPrev, _ := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_user_data", Arguments: setArgs})
		if !strings.Contains(resultText(t, setPrev), "Current state: played=true, play_count=2") {
			t.Fatalf("set_user_data preview = %s", resultText(t, setPrev))
		}
		setArgs["confirm"] = true
		setDone, _ := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: "jellyfin_user_data", Arguments: setArgs})
		if setDone.IsError || lastPostBody["LastPlayedDate"] == nil {
			t.Fatalf("set_user_data confirm = %s (body=%v)", resultText(t, setDone), lastPostBody)
		}
	})

	t.Run("get_user_data includes item_name, type, position, local date-time, unplayed_item_count, and dislike note", func(t *testing.T) {
		seriesUnp = 4
		sRes := callTool(t, mc, "find-media", "jellyfin_user_data", map[string]any{
			"action": "get_user_data", "item_id": seriesHex,
		})
		sText := resultText(t, sRes)
		for _, want := range []string{`"item_name":"Signal Fires"`, `"type":"Series"`, `"unplayed_item_count":4`, `"last_played":null`} {
			if !strings.Contains(sText, want) {
				t.Errorf("series get_user_data missing %q: %s", want, sText)
			}
		}
		if strings.Contains(sText, `"position":`) {
			t.Errorf("series container get_user_data should omit position noise: %s", sText)
		}

		mRes := callTool(t, mc, "find-media", "jellyfin_user_data", map[string]any{
			"action": "get_user_data", "item_id": movieHex,
		})
		mText := resultText(t, mRes)
		for _, want := range []string{`"item_name":"Harbor Lantern"`, `"last_played":"2026-11-28T20:15:00Z"`, `"rating_note"`} {
			if !strings.Contains(mText, want) {
				t.Errorf("movie get_user_data missing %q: %s", want, mText)
			}
		}
	})

	t.Run("validation errors fail before GetUserID, runtime overflow fails before gate, and ambiguous/missing titles guide caller", func(t *testing.T) {
		userGets = 0
		for _, bad := range []map[string]any{
			{"action": "favorite"},
			{"action": "rate", "item_id": movieHex},
			{"action": "rate", "item_id": movieHex, "rating": 12},
			{"action": "rate", "item_id": movieHex, "rating": -1},
			{"action": "rate", "item_id": movieHex, "rating": 8, "played": true},
			{"action": "favorite", "item_id": movieHex, "confirm": true},
			{"action": "mark_played", "item_id": movieHex, "date_played": "not-a-date"},
			{"action": "set_user_data", "item_id": movieHex},
			{"action": "set_user_data", "item_id": movieHex, "play_count": -1},
			{"action": "set_user_data", "item_id": movieHex, "position_ticks": int64(-100)},
		} {
			res := callTool(t, mc, "", "jellyfin_user_data", bad)
			if !res.IsError {
				t.Errorf("expected IsError=true for %v, got: %s", bad, resultText(t, res))
			}
		}
		if userGets != 0 {
			t.Errorf("expected local validation to fail before GetUserID, got %d calls", userGets)
		}

		overRuntime := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
			"action": "set_user_data", "item_id": movieHex, "position_ticks": int64(9999 * 10_000_000),
		})
		if !overRuntime.IsError || !strings.Contains(resultText(t, overRuntime), "exceeds 'Harbor Lantern' runtime") || strings.Contains(resultText(t, overRuntime), "CONFIRMATION REQUIRED") {
			t.Errorf("expected runtime overflow error before gate, got: %s", resultText(t, overRuntime))
		}

		ambig := callTool(t, mc, "my-media", "jellyfin_user_data", map[string]any{
			"action": "favorite", "item_id": "Twin Horizon",
		})
		if !ambig.IsError || !strings.Contains(resultText(t, ambig), "matches 2 items") {
			t.Errorf("expected ambiguous title error, got: %s", resultText(t, ambig))
		}

		missing := callTool(t, mc, "my-media", "jellyfin_user_data", map[string]any{
			"action": "favorite", "item_id": "Nonexistent Film",
		})
		if !missing.IsError || !strings.Contains(resultText(t, missing), "find-media") {
			t.Errorf("expected my-media search hint on missing title, got: %s", resultText(t, missing))
		}

		roBlocked := callTool(t, mc, "find-media", "jellyfin_user_data", map[string]any{
			"action": "favorite", "item_id": movieHex,
		})
		if !roBlocked.IsError {
			t.Errorf("expected RO mode refusal of favorite, got: %s", resultText(t, roBlocked))
		}

		forbidWrites = true
		defer func() { forbidWrites = false }()
		forbidRes := callTool(t, mc, "", "jellyfin_user_data", map[string]any{
			"action": "favorite", "item_id": movieHex, "user_id": "ViewerB",
		})
		if !forbidRes.IsError || !strings.Contains(resultText(t, forbidRes), "403 Forbidden") {
			t.Errorf("expected named 403 error on cross-user write, got: %s", resultText(t, forbidRes))
		}

		badSort := callTool(t, mc, "", "jellyfin_playlists", map[string]any{
			"action":  "list",
			"sort_by": "NotASortField",
		})
		if !badSort.IsError || !strings.Contains(resultText(t, badSort), "PremiereDate") {
			t.Errorf("expected playlist sort_by error to list PremiereDate, got: %s", resultText(t, badSort))
		}
	})
}
