package tools_test

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func TestCollections_ValidationAndOrderingBeforeGetUserID(t *testing.T) {
	userIDCalls := 0
	mc := &mockClient{
		getUserIDFunc: func(_ context.Context) (string, error) {
			userIDCalls++
			return "", errors.New("GetUserID called unexpectedly")
		},
		postFunc: func(_ context.Context, _ string, _ url.Values, _ any, _ any) error {
			t.Fatal("unexpected POST")
			return nil
		},
	}

	badCalls := []struct {
		name string
		args map[string]any
		want string
	}{
		{
			name: "invalid action",
			args: map[string]any{"action": "list"},
			want: "does not equal any of",
		},
		{
			name: "create whitespace name",
			args: map[string]any{"action": "create", "name": "   "},
			want: "name is required",
		},
		{
			name: "create comma-only item_ids",
			args: map[string]any{"action": "create", "name": "Harbor Set", "item_ids": []any{" , , "}},
			want: "item_ids contains no valid item IDs",
		},
		{
			name: "create rejects collection_id with metadata hint",
			args: map[string]any{"action": "create", "name": "Harbor Set", "collection_id": "50000000000000000000000000000001"},
			want: "jellyfin_metadata",
		},
		{
			name: "create rejects confirm",
			args: map[string]any{"action": "create", "name": "Harbor Set", "confirm": false},
			want: "confirm is not allowed with action='create'",
		},
		{
			name: "add_items rejects name with metadata rename hint",
			args: map[string]any{"action": "add_items", "collection_id": "Harbor Set", "name": "New Name", "item_ids": []any{"10000000000000000000000000000001"}},
			want: "jellyfin_metadata",
		},
		{
			name: "add_items rejects parent_id",
			args: map[string]any{"action": "add_items", "collection_id": "Harbor Set", "parent_id": "Movies", "item_ids": []any{"10000000000000000000000000000001"}},
			want: "parent_id is only allowed with action='create'",
		},
		{
			name: "add_items rejects confirm",
			args: map[string]any{"action": "add_items", "collection_id": "Harbor Set", "confirm": true, "item_ids": []any{"10000000000000000000000000000001"}},
			want: "confirm is not allowed with action='add_items'",
		},
		{
			name: "add_items rejects comma-empty item_ids",
			args: map[string]any{"action": "add_items", "collection_id": "Harbor Set", "item_ids": []any{","}},
			want: "collection_id and item_ids are required",
		},
		{
			name: "remove_items rejects name with metadata rename hint",
			args: map[string]any{"action": "remove_items", "collection_id": "Harbor Set", "name": "New Name", "item_ids": []any{"10000000000000000000000000000001"}},
			want: "jellyfin_metadata",
		},
		{
			name: "remove_items rejects parent_id",
			args: map[string]any{"action": "remove_items", "collection_id": "Harbor Set", "parent_id": "Movies", "item_ids": []any{"10000000000000000000000000000001"}},
			want: "parent_id is only allowed with action='create'",
		},
		{
			name: "remove_items rejects whitespace collection_id",
			args: map[string]any{"action": "remove_items", "collection_id": "   ", "item_ids": []any{"10000000000000000000000000000001"}},
			want: "collection_id and item_ids are required",
		},
		{
			name: "delete rejects item_ids with remove_items guidance",
			args: map[string]any{"action": "delete", "collection_id": "Harbor Set", "item_ids": []any{"10000000000000000000000000000001"}},
			want: "item_ids is not allowed with action='delete'",
		},
		{
			name: "delete rejects missing collection_id",
			args: map[string]any{"action": "delete"},
			want: "collection_id is required",
		},
		{
			name: "item_collections rejects non-hex item_id",
			args: map[string]any{"action": "item_collections", "item_id": "Copper Tide"},
			want: "not a 32-hex Jellyfin item ID",
		},
		{
			name: "item_collections rejects collection_id",
			args: map[string]any{"action": "item_collections", "collection_id": "Harbor Set", "item_id": "10000000000000000000000000000001"},
			want: "collection_id is not allowed with action='item_collections'",
		},
	}

	for _, tc := range badCalls {
		t.Run(tc.name, func(t *testing.T) {
			res := callTool(t, mc, "", "jellyfin_collections", tc.args)
			txt := resultText(t, res)
			if !res.IsError || !strings.Contains(txt, tc.want) {
				t.Fatalf("got IsError=%v text=%q, want substring %q", res.IsError, txt, tc.want)
			}
			if userIDCalls != 0 {
				t.Fatalf("GetUserID called %d times, want 0", userIDCalls)
			}
		})
	}

	// remove_items under --disable-destructive also refuses before GetUserID.
	mcDisabled := *mc
	mcDisabled.disableDestructive = true
	res := callTool(t, &mcDisabled, "", "jellyfin_collections", map[string]any{
		"action":        "remove_items",
		"collection_id": "50000000000000000000000000000001",
		"item_ids":      []any{"10000000000000000000000000000001"},
	})
	if !res.IsError || !strings.Contains(resultText(t, res), "--disable-destructive") || userIDCalls != 0 {
		t.Fatalf("disable-destructive got IsError=%v userIDCalls=%d text=%s", res.IsError, userIDCalls, resultText(t, res))
	}
}

func TestCollections_CreateSkipsGetUserIDWhenEmptyAndChecksDuplicates(t *testing.T) {
	const existingID = "50000000000000000000000000000099"
	const newID = "50000000000000000000000000000100"
	var gotParentParam string
	var returnEmptyID bool

	mc := &mockClient{
		getUserIDFunc: func(_ context.Context) (string, error) {
			t.Fatal("create without item_ids should not call GetUserID")
			return "", nil
		},
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Library/VirtualFolders":
				return jsonInto([]map[string]any{{"Name": "Classic Films", "ItemId": "lib-classic"}}, dest)
			case endpoint == "/Items" && params.Get("IncludeItemTypes") == "BoxSet":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": existingID, "Name": "Maritime Classics", "Type": "BoxSet"},
					},
				}, dest)
			}
			return nil
		},
		postFunc: func(_ context.Context, endpoint string, params url.Values, _ any, dest any) error {
			if endpoint == "/Collections" {
				gotParentParam = params.Get("parentId")
				if params.Get("ParentId") != "" {
					t.Errorf("unexpected PascalCase ParentId=%q", params.Get("ParentId"))
				}
				if returnEmptyID {
					return jsonInto(map[string]any{}, dest)
				}
				return jsonInto(map[string]any{"Id": newID}, dest)
			}
			return nil
		},
	}

	// Duplicate name (case-insensitive) is rejected before POST /Collections.
	dupRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action": "create",
		"name":   "maritime classics",
	})
	dupText := resultText(t, dupRes)
	if !dupRes.IsError || !strings.Contains(dupText, existingID) || !strings.Contains(dupText, "already exists") {
		t.Fatalf("duplicate create = IsError:%v text:%s", dupRes.IsError, dupText)
	}

	// Distinct name sends camelCase parentId and succeeds without GetUserID.
	okRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":    "create",
		"name":      "Desert Horizons",
		"parent_id": "Classic Films",
	})
	okText := resultText(t, okRes)
	if okRes.IsError || gotParentParam != "lib-classic" || !strings.Contains(okText, newID) {
		t.Fatalf("create ok = IsError:%v parentId:%q text:%s", okRes.IsError, gotParentParam, okText)
	}

	// Empty Id on 200 OK fails cleanly.
	returnEmptyID = true
	emptyIDRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action": "create",
		"name":   "Northern Tales",
	})
	if !emptyIDRes.IsError || !strings.Contains(resultText(t, emptyIDRes), "empty collection ID") {
		t.Fatalf("empty ID create = IsError:%v text:%s", emptyIDRes.IsError, resultText(t, emptyIDRes))
	}
}

func TestCollections_UUIDTypeCheckSingleFetchAnd403PolicyHints(t *testing.T) {
	const (
		boxSetID = "50000000000000000000000000000010"
		movieID  = "60000000000000000000000000000020"
		memberID = "10000000000000000000000000000001"
	)
	colItemFetches := 0
	policyDenied := false

	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Users/test-user-id":
				if policyDenied {
					return jsonInto(map[string]any{
						"Id":     "test-user-id",
						"Policy": map[string]any{"EnableCollectionManagement": false, "IsAdministrator": false},
					}, dest)
				}
				return jsonInto(map[string]any{
					"Id":     "test-user-id",
					"Policy": map[string]any{"EnableCollectionManagement": true, "IsAdministrator": false},
				}, dest)
			case endpoint == "/Items/"+movieID:
				return jsonInto(map[string]any{"Id": movieID, "Name": "Copper Tide", "Type": "Movie"}, dest)
			case endpoint == "/Items/"+boxSetID:
				colItemFetches++
				return jsonInto(map[string]any{"Id": boxSetID, "Name": "Coastal Set", "Type": "BoxSet"}, dest)
			case endpoint == "/Items" && params.Get("IncludeItemTypes") == "BoxSet":
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": boxSetID, "Name": "Coastal Set", "Type": "BoxSet"}}}, dest)
			case endpoint == "/Items" && params.Get("Ids") != "":
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": memberID, "Name": "Glass Meridian", "Type": "Movie"}}}, dest)
			case endpoint == "/Items" && params.Get("ParentId") == boxSetID:
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": memberID, "Name": "Glass Meridian", "Type": "Movie"}}}, dest)
			}
			return nil
		},
		postNoContentFunc: func(_ context.Context, _ string, _ url.Values, _ any) error {
			return &jf.APIError{StatusCode: http.StatusForbidden}
		},
	}

	// Non-BoxSet Movie UUID fails before any membership or gate prompt.
	movieRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":        "remove_items",
		"collection_id": movieID,
		"item_ids":      []any{memberID},
	})
	movieTxt := resultText(t, movieRes)
	if !movieRes.IsError || strings.Contains(movieTxt, "CONFIRMATION REQUIRED") || !strings.Contains(movieTxt, "is a Movie, not a BoxSet collection") {
		t.Fatalf("movie UUID remove_items = IsError:%v text:%s", movieRes.IsError, movieTxt)
	}

	// Name-based lookup reuses Name from ResolveCollection without calling GET /Items/{boxSetID}.
	colItemFetches = 0
	previewRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":        "remove_items",
		"collection_id": "Coastal Set",
		"item_ids":      []any{memberID},
	})
	previewTxt := resultText(t, previewRes)
	if colItemFetches != 0 {
		t.Errorf("GET /Items/%s called %d times on name lookup, want 0", boxSetID, colItemFetches)
	}
	if !strings.Contains(previewTxt, "0 items remain in 'Coastal Set' afterward") {
		t.Errorf("preview missing remaining-items note: %s", previewTxt)
	}

	// Policy EnableCollectionManagement=false fails before CONFIRMATION REQUIRED on remove_items.
	policyDenied = true
	polRes := callTool(t, mc, "", "jellyfin_collections", map[string]any{
		"action":        "remove_items",
		"collection_id": boxSetID,
		"item_ids":      []any{memberID},
	})
	polTxt := resultText(t, polRes)
	if !polRes.IsError || strings.Contains(polTxt, "CONFIRMATION REQUIRED") || !strings.Contains(polTxt, "EnableCollectionManagement") {
		t.Fatalf("policy-denied remove_items = IsError:%v text:%s", polRes.IsError, polTxt)
	}

	// HTTP 403 on add_items surfaces EnableCollectionManagement hint.
	policyDenied = false
	mc403 := *mc
	mc403.getFunc = func(ctx context.Context, endpoint string, params url.Values, dest any) error {
		if endpoint == "/Items" && params.Get("ParentId") == boxSetID {
			return jsonInto(map[string]any{"Items": []map[string]any{}}, dest)
		}
		return mc.getFunc(ctx, endpoint, params, dest)
	}
	add403 := callTool(t, &mc403, "", "jellyfin_collections", map[string]any{
		"action":        "add_items",
		"collection_id": boxSetID,
		"item_ids":      []any{memberID},
	})
	if !add403.IsError || !strings.Contains(resultText(t, add403), "EnableCollectionManagement") {
		t.Fatalf("403 add_items = IsError:%v text:%s", add403.IsError, resultText(t, add403))
	}
}

func TestDeleteItem_ExemptsBoxSetFromChildDiskDeletion(t *testing.T) {
	const boxSetID = "50000000000000000000000000000077"
	deleted := false
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, _ url.Values, dest any) error {
			if endpoint == "/Items/"+boxSetID {
				return jsonInto(map[string]any{
					"Id":       boxSetID,
					"Name":     "Harbor Anthology",
					"Type":     "BoxSet",
					"Path":     "/var/lib/jellyfin/data/collections/Harbor Anthology [boxset]",
					"IsFolder": true,
				}, dest)
			}
			return nil
		},
		delFunc: func(_ context.Context, _ string, _ url.Values) error {
			deleted = true
			return nil
		},
	}

	preview := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":  "delete_item",
		"item_id": boxSetID,
	})
	warn := resultText(t, preview)
	if strings.Contains(warn, "files on disk are deleted") || !strings.Contains(warn, "Member items and their files on disk stay in the library") {
		t.Fatalf("unexpected BoxSet delete warning: %s", warn)
	}

	done := callTool(t, mc, "admin-server", "jellyfin_library_manage", map[string]any{
		"action":  "delete_item",
		"item_id": boxSetID,
		"confirm": true,
	})
	if done.IsError || !deleted || !strings.Contains(resultText(t, done), "member items remain in the library") {
		t.Fatalf("confirmed BoxSet delete = IsError:%v deleted:%v text:%s", done.IsError, deleted, resultText(t, done))
	}
}

func TestBrowse_BoxSetChildCountAndCollectionNameParentID(t *testing.T) {
	const boxSetID = "50000000000000000000000000000042"
	var lastFields, lastParentID string
	mc := &mockClient{
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Library/VirtualFolders":
				return jsonInto([]map[string]any{{"Name": "Movies", "ItemId": "lib-movies"}}, dest)
			case endpoint == "/Items" && params.Get("IncludeItemTypes") == "BoxSet" && params.Get("Fields") == "":
				return jsonInto(map[string]any{
					"Items":            []map[string]any{{"Id": boxSetID, "Name": "Archival Picks", "Type": "BoxSet"}},
					"TotalRecordCount": 1,
				}, dest)
			case endpoint == "/Items":
				lastFields = params.Get("Fields")
				lastParentID = params.Get("ParentId")
				if params.Get("IncludeItemTypes") == "BoxSet" {
					return jsonInto(map[string]any{
						"Items": []map[string]any{
							{"Id": boxSetID, "Name": "Archival Picks", "Type": "BoxSet", "ChildCount": 0},
						},
						"TotalRecordCount": 1,
					}, dest)
				}
				return jsonInto(map[string]any{
					"Items":            []map[string]any{{"Id": "m-1", "Name": "Copper Tide", "Type": "Movie"}},
					"TotalRecordCount": 1,
				}, dest)
			}
			return nil
		},
	}

	boxOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
		"type": "BoxSet",
	}))
	if !strings.Contains(lastFields, "ChildCount") {
		t.Errorf("Fields on BoxSet browse = %q, want ChildCount", lastFields)
	}
	if len(boxOut.Items) != 1 || boxOut.Items[0].ChildCount == nil || *boxOut.Items[0].ChildCount != 0 {
		t.Fatalf("BoxSet ChildCount = %+v, want 0", boxOut.Items)
	}

	memberOut := structured[jf.ItemListOutput](t, callTool(t, mc, "", "jellyfin_browse", map[string]any{
		"parent_id": "Archival Picks",
	}))
	if lastParentID != boxSetID || len(memberOut.Items) != 1 {
		t.Fatalf("parent_id BoxSet name browse = parentID:%q items:%+v", lastParentID, memberOut.Items)
	}
}

func TestCollections_CreateIsLockedItemCollectionsAndDeleteBoxSetOnly(t *testing.T) {
	const (
		boxSetID = "50000000000000000000000000000123"
		movieID  = "60000000000000000000000000000456"
	)
	var (
		gotIsLocked     string
		deletedEndpoint string
	)
	mc := &mockClient{
		serverVersion: "12.4.0",
		getFunc: func(_ context.Context, endpoint string, params url.Values, dest any) error {
			switch {
			case endpoint == "/Users/test-user-id":
				return jsonInto(map[string]any{
					"Id":     "test-user-id",
					"Policy": map[string]any{"EnableCollectionManagement": true, "IsAdministrator": false},
				}, dest)
			case endpoint == "/Items/"+movieID:
				return jsonInto(map[string]any{"Id": movieID, "Name": "Copper Tide", "Type": "Movie"}, dest)
			case endpoint == "/Items/"+movieID+"/Collections":
				return jsonInto(map[string]any{
					"Items": []map[string]any{
						{"Id": boxSetID, "Name": "Harbor Double Bill"},
					},
				}, dest)
			case endpoint == "/Items/"+boxSetID:
				return jsonInto(map[string]any{"Id": boxSetID, "Name": "Harbor Double Bill", "Type": "BoxSet"}, dest)
			case endpoint == "/Items" && params.Get("Ids") != "":
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": movieID, "Name": "Copper Tide", "Type": "Movie"}}}, dest)
			case endpoint == "/Items" && params.Get("IncludeItemTypes") == "BoxSet":
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": boxSetID, "Name": "Harbor Double Bill", "Type": "BoxSet"}}}, dest)
			case endpoint == "/Items" && params.Get("ParentId") == boxSetID:
				return jsonInto(map[string]any{"Items": []map[string]any{{"Id": movieID, "Name": "Copper Tide", "Type": "Movie"}}}, dest)
			}
			return nil
		},
		postFunc: func(_ context.Context, endpoint string, params url.Values, _ any, dest any) error {
			if endpoint == "/Collections" {
				gotIsLocked = params.Get("isLocked")
				return jsonInto(map[string]any{"Id": boxSetID}, dest)
			}
			return nil
		},
		delFunc: func(_ context.Context, endpoint string, _ url.Values) error {
			deletedEndpoint = endpoint
			return nil
		},
	}

	// 1. create with is_locked=true forwards isLocked=true and notes metadata locked.
	createRes := callTool(t, mc, "manage-media", "jellyfin_collections", map[string]any{
		"action":    "create",
		"name":      "Locked Anthology",
		"is_locked": true,
		"item_ids":  []any{movieID},
	})
	createTxt := resultText(t, createRes)
	if createRes.IsError || gotIsLocked != "true" || !strings.Contains(createTxt, "metadata locked") {
		t.Fatalf("create is_locked = IsError:%v isLocked:%q text:%s", createRes.IsError, gotIsLocked, createTxt)
	}

	// 2. item_collections on Jellyfin 12+ reads GET /Items/{id}/Collections.
	icRes := callTool(t, mc, "manage-media", "jellyfin_collections", map[string]any{
		"action":  "item_collections",
		"item_id": movieID,
	})
	icTxt := resultText(t, icRes)
	if icRes.IsError || !strings.Contains(icTxt, "Harbor Double Bill") || !strings.Contains(icTxt, "1 BoxSet collection") {
		t.Fatalf("item_collections 12+ = IsError:%v text:%s", icRes.IsError, icTxt)
	}

	// 3. item_collections falls back cleanly on Jellyfin < 12.0.
	mc.serverVersion = "10.11.0"
	icFallback := callTool(t, mc, "manage-media", "jellyfin_collections", map[string]any{
		"action":  "item_collections",
		"item_id": movieID,
	})
	if icFallback.IsError || !strings.Contains(resultText(t, icFallback), "Harbor Double Bill") {
		t.Fatalf("item_collections <12 fallback = IsError:%v text:%s", icFallback.IsError, resultText(t, icFallback))
	}
	mc.serverVersion = "12.4.0"

	// 4. delete rejects a Movie UUID pre-gate rather than deleting media files.
	badDel := callTool(t, mc, "manage-media", "jellyfin_collections", map[string]any{
		"action":        "delete",
		"collection_id": movieID,
	})
	badDelTxt := resultText(t, badDel)
	if !badDel.IsError || strings.Contains(badDelTxt, "CONFIRMATION REQUIRED") || !strings.Contains(badDelTxt, "is a Movie, not a BoxSet collection") || deletedEndpoint != "" {
		t.Fatalf("movie UUID delete = IsError:%v deleted:%q text:%s", badDel.IsError, deletedEndpoint, badDelTxt)
	}

	// 5. delete previews container-only removal and deletes BoxSet on confirmation.
	cs := newTestSession(t, mc, "manage-media")
	previewDel, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "jellyfin_collections",
		Arguments: map[string]any{
			"action":        "delete",
			"collection_id": "Harbor Double Bill",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	previewDelTxt := resultText(t, previewDel)
	if previewDel.IsError || !strings.Contains(previewDelTxt, "CONFIRMATION REQUIRED") || !strings.Contains(previewDelTxt, "Only the collection container is removed") || deletedEndpoint != "" {
		t.Fatalf("delete preview = IsError:%v deleted:%q text:%s", previewDel.IsError, deletedEndpoint, previewDelTxt)
	}
	confirmDel, err := cs.CallTool(t.Context(), &mcp.CallToolParams{
		Name: "jellyfin_collections",
		Arguments: map[string]any{
			"action":        "delete",
			"collection_id": "Harbor Double Bill",
			"confirm":       true,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	confirmDelTxt := resultText(t, confirmDel)
	if confirmDel.IsError || deletedEndpoint != "/Items/"+boxSetID || !strings.Contains(confirmDelTxt, "Only the BoxSet container was removed") {
		t.Fatalf("delete confirmed = IsError:%v deleted:%q text:%s", confirmDel.IsError, deletedEndpoint, confirmDelTxt)
	}
}
