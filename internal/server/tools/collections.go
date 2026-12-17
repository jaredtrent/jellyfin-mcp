package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

const collectionPolicyHint = "Turn on collection management (EnableCollectionManagement) for this Jellyfin account in Dashboard > Users, or connect with an administrator token."

func RegisterCollectionsTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	ok, ro, annot := toolMode(enabled, "jellyfin_collections", AnnotDestructive, AnnotReadOnly)
	if !ok {
		return
	}
	colActions := MultiActionCatalogs["jellyfin_collections"]
	schema := jf.WithEnums[jf.CollectionsInput](map[string][]any{
		"action": colActions.AllEnum(),
	})
	desc := "Manage static BoxSet collections: create (ungated write: describe the new collection and get explicit user agreement before calling unless the user explicitly names jellyfin_collections create; accepts optional initial item_ids and is_locked=true, and automatically checks existing BoxSet names to reject duplicates with the existing ID), add_items (ungated write: ask user agreement first), remove_items (refused under --disable-destructive; otherwise confirm-gated, unlinking items while keeping items and the BoxSet in the library), delete (refused under --disable-destructive; otherwise confirm-gated, removing only the BoxSet container while keeping all member items and disk files in the library), or item_collections (read-only lookup of which BoxSets contain an item_id). " +
		"On ambiguous asks to 'combine' distinct movies, ask first whether the user wants a BoxSet collection and what to name it (never call merge_versions on separate films). " +
		"BoxSets are static (no dynamic smart auto-rules; playlists are static too, so offer a one-time static BoxSet only after asking) and shared across library users (suggest my-media jellyfin_playlists or a private playlist in Jellyfin's web app for private lists or manual item ordering, as Jellyfin BoxSets have no manual entry order). " +
		"Rename a BoxSet or set BoxSet-level display_order ('PremiereDate' or 'SortName') with single-item jellyfin_metadata update (refused under --disable-destructive); general BoxSet listing and child browsing live on find-media jellyfin_browse, and client playback lives on control-playback jellyfin_playback. " +
		"Override the ask-first prompt only when the user explicitly names jellyfin_collections and an action with test arguments: call that exact action passing every given argument (leaving confirm unset on the first remove_items or delete call to preview) and report the server response."
	if ro {
		schema = jf.WithEnumsFiltered[jf.CollectionsInput](map[string][]any{"action": colActions.ReadOnlyEnum()}, []string{
			"action", "item_id",
		})
		desc = "List the BoxSet collections that contain a specific library item (item_collections, read-only; general BoxSet catalog listing and child browsing live on find-media jellyfin_browse). Creating, editing, or deleting BoxSet collections requires write access on the manage-media toolset."
	}

	mcp.AddTool(server, &mcp.Tool{
		Name:        "jellyfin_collections",
		Title:       "Collections",
		InputSchema: schema,
		Description: desc,
		Annotations: annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.CollectionsInput) (*mcp.CallToolResult, any, error) {
		if ro {
			if res := colActions.RequireReadOnly(args.Action); res != nil {
				return res, nil, nil
			}
		}
		name := strings.TrimSpace(args.Name)
		colInput := strings.TrimSpace(args.CollectionID)
		parentRaw := strings.TrimSpace(args.ParentID)
		itemID := strings.TrimSpace(args.ItemID)
		rawSplit := jf.SplitIDs(args.ItemIDs)
		ids := deduplicateIDs(rawSplit)
		dupCount := len(rawSplit) - len(ids)

		switch args.Action {
		case "create":
			if colInput != "" {
				return jf.ErrResult("Request rejected (no collection was created): collection_id is not allowed with action='create'. Omit collection_id to create a new collection, or use jellyfin_metadata with action='update' and item_id='%s' to rename or edit an existing collection.", colInput), nil, nil
			}
			if itemID != "" {
				return jf.ErrResult("Request rejected (no collection was created): item_id is not allowed with action='create' (pass item_ids for initial members, or use action='item_collections' to check an item's collections)."), nil, nil
			}
			if args.Confirm != nil {
				return jf.ErrResult("Request rejected (no collection was created): confirm is not allowed with action='create' (only action='remove_items' and action='delete' use confirmation)."), nil, nil
			}
			if name == "" {
				return jf.ErrResult("name is required to create a collection."), nil, nil
			}
			if len(args.ItemIDs) > 0 && len(ids) == 0 {
				return jf.ErrResult("item_ids contains no valid item IDs; omit item_ids to create an empty collection, or pass one or more item IDs."), nil, nil
			}

			var userID string
			var itemNames map[string]string
			if len(ids) > 0 {
				var err error
				userID, err = client.GetUserID(ctx)
				if err != nil {
					return apiErr("resolve connected user", err), nil, nil
				}
				var errRes *mcp.CallToolResult
				itemNames, errRes = requireItemNames(ctx, client, ids, userID)
				if errRes != nil {
					return errRes, nil, nil
				}
			}

			var resolvedParentID string
			if parentRaw != "" {
				var err error
				if jf.IsJellyfinID(parentRaw) {
					resolvedParentID, _, err = jf.VerifyParentID(ctx, client, userID, parentRaw)
				} else {
					resolvedParentID, err = jf.ResolveLibraryID(ctx, client, parentRaw)
				}
				if err != nil {
					return jf.ResolveErrResult(err), nil, nil
				}
			}

			if existingID, existingName, errRes := findExistingBoxSet(ctx, client, userID, name); errRes != nil {
				return errRes, nil, nil
			} else if existingID != "" {
				return jf.ErrResultWithHint(
					fmt.Sprintf("Use action='add_items' with collection_id='%s' to add items to the existing collection, or choose a distinct collection name.", existingID),
					"Collection '%s' already exists (ID: %s). No duplicate collection was created.", existingName, existingID,
				), nil, nil
			}

			params := url.Values{"name": {name}}
			if len(ids) > 0 {
				params.Set("ids", jf.JoinIDs(ids))
			}
			if resolvedParentID != "" {
				params.Set("parentId", resolvedParentID)
			}
			if args.IsLocked != nil {
				params.Set("isLocked", strconv.FormatBool(*args.IsLocked))
			}
			createRetryHint := "Check existing collections in Jellyfin before retrying."
			emptyIDHint := "check existing collections in Jellyfin before retrying"
			if enabled("jellyfin_browse", AnnotReadOnly) {
				createRetryHint = "Check existing collections with jellyfin_browse (type='BoxSet') before retrying."
				emptyIDHint = "check jellyfin_browse (type='BoxSet') before retrying"
			}
			var result map[string]any
			if err := client.Post(ctx, "/Collections", params, nil, &result); err != nil {
				return collectionWriteErrResult("Failed to create collection", err, createRetryHint), nil, nil
			}
			colID := strings.TrimSpace(jf.GetString(result, "Id"))
			if colID == "" {
				return jf.ErrResult("Jellyfin returned an empty collection ID from POST /Collections; %s.", emptyIDHint), nil, nil
			}
			lockNote := ""
			if args.IsLocked != nil && *args.IsLocked {
				lockNote = "metadata locked; "
			}
			const visNote = "shared across users with access to this library; collapses into one browse card when 'Group items into collections' is turned on"
			if len(ids) == 0 {
				return jf.TextResult(fmt.Sprintf("Collection '%s' created (ID: %s, 0 items; %s%s).", name, colID, lockNote, visNote)), nil, nil
			}
			if members, memberIDs, hasEnv, err := readCollectionMembers(ctx, client, colID, userID); err == nil && hasEnv {
				msg := fmt.Sprintf("Collection '%s' created (ID: %s) with %d %s (%s; %s%s).", name, colID, len(memberIDs), plural(len(memberIDs), "item", "items"), nameList(memberIDs, members), lockNote, visNote)
				if dupCount > 0 {
					msg += fmt.Sprintf(" Removed %d duplicate %s from item_ids before sending.", dupCount, plural(dupCount, "entry", "entries"))
				}
				return jf.TextResult(msg), nil, nil
			}
			msg := fmt.Sprintf("Collection '%s' created (ID: %s) with %d %s (%s; %s%s).", name, colID, len(ids), plural(len(ids), "item", "items"), nameList(ids, itemNames), lockNote, visNote)
			if dupCount > 0 {
				msg += fmt.Sprintf(" Removed %d duplicate %s from item_ids before sending.", dupCount, plural(dupCount, "entry", "entries"))
			}
			return jf.TextResult(msg), nil, nil

		case "add_items":
			if name != "" {
				return jf.ErrResult("Request rejected (no items were added and the collection was not renamed): name is not allowed with action='add_items'. To rename a collection, use jellyfin_metadata with action='update' and name='%s'.", name), nil, nil
			}
			if parentRaw != "" {
				return jf.ErrResult("Request rejected (no items were added): parent_id is only allowed with action='create', not 'add_items'."), nil, nil
			}
			if itemID != "" {
				return jf.ErrResult("Request rejected (no items were added): item_id is not allowed with action='add_items' (pass item_ids as an array instead)."), nil, nil
			}
			if args.IsLocked != nil {
				return jf.ErrResult("Request rejected (no items were added): is_locked is only allowed with action='create' (use jellyfin_metadata action='update' with lock_data to change locks on an existing collection)."), nil, nil
			}
			if args.Confirm != nil {
				return jf.ErrResult("Request rejected (no items were added): confirm is not allowed with action='add_items' (only action='remove_items' and action='delete' use confirmation)."), nil, nil
			}
			if colInput == "" || len(ids) == 0 {
				return jf.ErrResult("collection_id and item_ids are required for 'add_items' action."), nil, nil
			}
			userID, err := client.GetUserID(ctx)
			if err != nil {
				return apiErr("resolve connected user", err), nil, nil
			}
			colID, colName, err := jf.ResolveCollection(ctx, client, userID, colInput)
			if err != nil {
				return jf.ResolveErrResult(err), nil, nil
			}
			if colName == "" {
				colName = colID
			}
			itemNames, errRes := requireItemNames(ctx, client, ids, userID)
			if errRes != nil {
				return errRes, nil, nil
			}
			beforeMembers, beforeIDs, hasBefore, beforeErr := readCollectionMembers(ctx, client, colID, userID)
			if beforeErr != nil {
				return jf.ErrResult("Jellyfin API error: %v", beforeErr), nil, nil
			}
			newIDs := ids
			var alreadyIDs []string
			if hasBefore {
				newIDs = make([]string, 0, len(ids))
				for _, id := range ids {
					if _, ok := beforeMembers[jf.NormalizeID(id)]; ok {
						alreadyIDs = append(alreadyIDs, id)
					} else {
						newIDs = append(newIDs, id)
					}
				}
				if len(newIDs) == 0 {
					msg := fmt.Sprintf("Added 0 new items to collection '%s': all %d requested %s %s already in the collection (%s; collection still has %d %s).", colName, len(alreadyIDs), plural(len(alreadyIDs), "item", "items"), plural(len(alreadyIDs), "is", "are"), nameList(alreadyIDs, itemNames), len(beforeIDs), plural(len(beforeIDs), "item", "items"))
					if dupCount > 0 {
						msg += fmt.Sprintf(" Removed %d duplicate %s from item_ids before sending.", dupCount, plural(dupCount, "entry", "entries"))
					}
					return jf.TextResult(msg), nil, nil
				}
			}
			membersRetryHint := "Check the collection's items in Jellyfin before retrying."
			if enabled("jellyfin_browse", AnnotReadOnly) {
				membersRetryHint = "Check the collection's items with jellyfin_browse (parent_id) before retrying."
			}
			params := url.Values{"ids": {jf.JoinIDs(newIDs)}}
			endpoint := fmt.Sprintf("/Collections/%s/Items", jf.SanitizeID(colID))
			if err := client.PostNoContent(ctx, endpoint, params, nil); err != nil {
				return collectionWriteErrResult("Failed to add items to collection", err, membersRetryHint), nil, nil
			}
			if hasBefore {
				addedCount := len(newIDs)
				totalCount := len(beforeIDs) + len(newIDs)
				if _, afterIDs, hasAfter, err := readCollectionMembers(ctx, client, colID, userID); err == nil && hasAfter {
					addedCount = max(0, len(afterIDs)-len(beforeIDs))
					totalCount = len(afterIDs)
				}
				msg := fmt.Sprintf("Added %d new %s (%s) to collection '%s' (collection now has %d %s).", addedCount, plural(addedCount, "item", "items"), nameList(newIDs, itemNames), colName, totalCount, plural(totalCount, "item", "items"))
				switch {
				case len(alreadyIDs) > 0 && dupCount > 0:
					msg += fmt.Sprintf(" Skipped %d %s already in the collection (%s) and removed %d duplicate %s from item_ids before sending.", len(alreadyIDs), plural(len(alreadyIDs), "item", "items"), nameList(alreadyIDs, itemNames), dupCount, plural(dupCount, "entry", "entries"))
				case len(alreadyIDs) > 0:
					msg += fmt.Sprintf(" Skipped %d %s already in the collection (%s).", len(alreadyIDs), plural(len(alreadyIDs), "item", "items"), nameList(alreadyIDs, itemNames))
				case dupCount > 0:
					msg += fmt.Sprintf(" Removed %d duplicate %s from item_ids before sending.", dupCount, plural(dupCount, "entry", "entries"))
				}
				return jf.TextResult(msg), nil, nil
			}
			return jf.TextResult(fmt.Sprintf("Added %d %s to collection '%s'.", len(newIDs), plural(len(newIDs), "item", "items"), colName)), nil, nil

		case "remove_items":
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
			if name != "" {
				return jf.ErrResult("Request rejected (no items were removed and the collection was not renamed): name is not allowed with action='remove_items'. To rename a collection, use jellyfin_metadata with action='update' and name='%s'.", name), nil, nil
			}
			if parentRaw != "" {
				return jf.ErrResult("Request rejected (no items were removed): parent_id is only allowed with action='create', not 'remove_items'."), nil, nil
			}
			if itemID != "" {
				return jf.ErrResult("Request rejected (no items were removed): item_id is not allowed with action='remove_items' (pass item_ids as an array instead)."), nil, nil
			}
			if args.IsLocked != nil {
				return jf.ErrResult("Request rejected (no items were removed): is_locked is only allowed with action='create', not 'remove_items'."), nil, nil
			}
			if colInput == "" || len(ids) == 0 {
				return jf.ErrResult("collection_id and item_ids are required for 'remove_items' action."), nil, nil
			}
			userID, err := client.GetUserID(ctx)
			if err != nil {
				return apiErr("resolve connected user", err), nil, nil
			}
			if errRes := checkCollectionManagementPolicy(ctx, client, userID); errRes != nil {
				return errRes, nil, nil
			}
			colID, colName, err := jf.ResolveCollection(ctx, client, userID, colInput)
			if err != nil {
				return jf.ResolveErrResult(err), nil, nil
			}
			if colName == "" {
				colName = colID
			}
			itemNames, errRes := requireItemNames(ctx, client, ids, userID)
			if errRes != nil {
				return errRes, nil, nil
			}
			beforeMembers, beforeIDs, hasBefore, beforeErr := readCollectionMembers(ctx, client, colID, userID)
			if beforeErr != nil {
				return jf.ErrResult("Jellyfin API error: %v", beforeErr), nil, nil
			}
			removeTargetIDs := ids
			var nonMemberIDs []string
			var remainingPreviewIDs []string
			if hasBefore {
				removeTargetIDs = make([]string, 0, len(ids))
				removingSet := make(map[string]bool, len(ids))
				for _, id := range ids {
					norm := jf.NormalizeID(id)
					if _, ok := beforeMembers[norm]; ok {
						removeTargetIDs = append(removeTargetIDs, id)
						removingSet[norm] = true
					} else {
						nonMemberIDs = append(nonMemberIDs, id)
					}
				}
				if len(removeTargetIDs) == 0 {
					if len(nonMemberIDs) == 1 {
						return jf.ErrResult("Item %s (%s) is not a member of collection '%s'. No collection items changed.", nameList(nonMemberIDs, itemNames), nonMemberIDs[0], colName), nil, nil
					}
					return jf.ErrResult("None of the requested items (%s) are members of collection '%s'. No collection items changed.", nameList(nonMemberIDs, itemNames), colName), nil, nil
				}
				for _, id := range beforeIDs {
					if !removingSet[jf.NormalizeID(id)] {
						remainingPreviewIDs = append(remainingPreviewIDs, id)
					}
				}
			}
			warning := fmt.Sprintf("Remove %s from collection '%s'? The %s in the library.", nameList(removeTargetIDs, itemNames), colName, plural(len(removeTargetIDs), "item stays", "items stay"))
			if hasBefore {
				if len(remainingPreviewIDs) == 0 {
					warning += fmt.Sprintf(" 0 items remain in '%s' afterward (the empty collection stays in Jellyfin).", colName)
				} else {
					warning += fmt.Sprintf(" %d %s in '%s' afterward: %s.", len(remainingPreviewIDs), plural(len(remainingPreviewIDs), "item remains", "items remain"), colName, nameList(remainingPreviewIDs, beforeMembers))
				}
			}
			if len(nonMemberIDs) > 0 {
				warning += fmt.Sprintf(" (%d requested %s not in '%s' will be skipped: %s.)", len(nonMemberIDs), plural(len(nonMemberIDs), "item", "items"), colName, nameList(nonMemberIDs, itemNames))
			}
			if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
				return result, nil, nil
			}
			membersRetryHint := "Check the collection's items in Jellyfin before retrying."
			if enabled("jellyfin_browse", AnnotReadOnly) {
				membersRetryHint = "Check the collection's items with jellyfin_browse (parent_id) before retrying."
			}
			params := url.Values{"ids": {jf.JoinIDs(removeTargetIDs)}}
			endpoint := fmt.Sprintf("/Collections/%s/Items", jf.SanitizeID(colID))
			if err := client.Del(ctx, endpoint, params); err != nil {
				return collectionWriteErrResult("Failed to remove items from collection", err, membersRetryHint), nil, nil
			}
			if hasBefore {
				removedCount := len(removeTargetIDs)
				remIDs := remainingPreviewIDs
				remNames := beforeMembers
				if afterMembers, afterIDs, hasAfter, err := readCollectionMembers(ctx, client, colID, userID); err == nil && hasAfter {
					removedCount = max(0, len(beforeIDs)-len(afterIDs))
					remIDs = afterIDs
					remNames = afterMembers
				}
				var msg string
				if len(remIDs) == 0 {
					msg = fmt.Sprintf("Removed %d %s (%s) from collection '%s' (collection now has 0 items; removed items remain in the library).", removedCount, plural(removedCount, "item", "items"), nameList(removeTargetIDs, itemNames), colName)
				} else {
					msg = fmt.Sprintf("Removed %d %s (%s) from collection '%s' (%d %s remaining: %s; removed items remain in the library).", removedCount, plural(removedCount, "item", "items"), nameList(removeTargetIDs, itemNames), colName, len(remIDs), plural(len(remIDs), "item", "items"), nameList(remIDs, remNames))
				}
				if len(nonMemberIDs) > 0 {
					msg += fmt.Sprintf(" Skipped %d %s not in '%s' (%s).", len(nonMemberIDs), plural(len(nonMemberIDs), "item", "items"), colName, nameList(nonMemberIDs, itemNames))
				}
				return jf.TextResult(msg), nil, nil
			}
			return jf.TextResult(fmt.Sprintf("Removed %d %s from collection '%s'.", len(removeTargetIDs), plural(len(removeTargetIDs), "item", "items"), colName)), nil, nil

		case "delete":
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
			if name != "" {
				return jf.ErrResult("Request rejected (no collection was deleted): name is not allowed with action='delete' (pass collection_id by name or ID)."), nil, nil
			}
			if parentRaw != "" {
				return jf.ErrResult("Request rejected (no collection was deleted): parent_id is only allowed with action='create', not 'delete'."), nil, nil
			}
			if len(args.ItemIDs) > 0 {
				return jf.ErrResult("Request rejected (no collection was deleted): item_ids is not allowed with action='delete' (use action='remove_items' to unlink items while keeping the collection, or omit item_ids to delete the collection container)."), nil, nil
			}
			if itemID != "" {
				return jf.ErrResult("Request rejected (no collection was deleted): item_id is not allowed with action='delete' (pass collection_id instead)."), nil, nil
			}
			if args.IsLocked != nil {
				return jf.ErrResult("Request rejected (no collection was deleted): is_locked is only allowed with action='create', not 'delete'."), nil, nil
			}
			if colInput == "" {
				return jf.ErrResult("collection_id is required for 'delete' action."), nil, nil
			}
			userID, err := client.GetUserID(ctx)
			if err != nil {
				return apiErr("resolve connected user", err), nil, nil
			}
			if errRes := checkCollectionManagementPolicy(ctx, client, userID); errRes != nil {
				return errRes, nil, nil
			}
			colID, colName, err := jf.ResolveCollection(ctx, client, userID, colInput)
			if err != nil {
				return jf.ResolveErrResult(err), nil, nil
			}
			if colName == "" {
				colName = colID
			}
			beforeMembers, beforeIDs, hasBefore, beforeErr := readCollectionMembers(ctx, client, colID, userID)
			if beforeErr != nil {
				return jf.ErrResult("Jellyfin API error: %v", beforeErr), nil, nil
			}
			warning := fmt.Sprintf("Delete BoxSet collection '%s' (ID: %s) permanently? Only the collection container is removed; all member items and media files on disk stay in the library.", colName, colID)
			if hasBefore {
				if len(beforeIDs) == 0 {
					warning = fmt.Sprintf("Delete empty BoxSet collection '%s' (ID: %s, 0 items) permanently? Only the collection container is removed; media files on disk are untouched.", colName, colID)
				} else {
					warning = fmt.Sprintf("Delete BoxSet collection '%s' (ID: %s, %d linked %s: %s) permanently? Only the collection container is removed; all member items and media files on disk stay in the library.", colName, colID, len(beforeIDs), plural(len(beforeIDs), "item", "items"), nameList(beforeIDs, beforeMembers))
				}
			}
			if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
				return result, nil, nil
			}
			delRetryHint := "Check whether the collection still exists in Jellyfin before retrying."
			if enabled("jellyfin_browse", AnnotReadOnly) {
				delRetryHint = "Check whether the collection still exists with jellyfin_browse (type='BoxSet') before retrying."
			}
			if err := client.Del(ctx, "/Items/"+jf.SanitizeID(colID), nil); err != nil {
				var apiErr *jf.APIError
				if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusNotFound {
					return jf.ErrResult("Collection '%s' (ID: %s) was not found (it may have been deleted already).", colName, colID), nil, nil
				}
				return collectionWriteErrResult("Failed to delete collection", err, delRetryHint), nil, nil
			}
			return jf.TextResult(fmt.Sprintf("Collection '%s' (ID: %s) deleted permanently. Only the BoxSet container was removed; all member items and media files on disk remain in the library.", colName, colID)), nil, nil

		case "item_collections":
			if name != "" {
				return jf.ErrResult("Request rejected: name is not allowed with action='item_collections' (pass item_id instead)."), nil, nil
			}
			if colInput != "" {
				return jf.ErrResult("Request rejected: collection_id is not allowed with action='item_collections' (pass item_id to list the BoxSet collections containing that item)."), nil, nil
			}
			if parentRaw != "" {
				return jf.ErrResult("Request rejected: parent_id is not allowed with action='item_collections'."), nil, nil
			}
			if len(args.ItemIDs) > 0 {
				return jf.ErrResult("Request rejected: item_ids is not allowed with action='item_collections' (pass a single 32-hex item_id)."), nil, nil
			}
			if args.IsLocked != nil {
				return jf.ErrResult("Request rejected: is_locked is not allowed with action='item_collections'."), nil, nil
			}
			if args.Confirm != nil {
				return jf.ErrResult("Request rejected: confirm is not allowed with action='item_collections' (item_collections is read-only)."), nil, nil
			}
			if itemID == "" {
				return jf.ErrResult("item_id is required for 'item_collections' action."), nil, nil
			}
			if !jf.IsJellyfinID(itemID) {
				hint := "Pass a 32-hex Jellyfin item ID."
				if enabled("jellyfin_search", AnnotReadOnly) {
					hint = "Look up the 32-hex item ID first with jellyfin_search."
				}
				return jf.ErrResultWithHint(hint, "item_id %q is not a 32-hex Jellyfin item ID.", itemID), nil, nil
			}
			userID, err := client.GetUserID(ctx)
			if err != nil {
				return apiErr("resolve connected user", err), nil, nil
			}
			return lookupItemCollections(ctx, client, itemID, userID, enabled)

		default:
			return colActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func lookupItemCollections(ctx context.Context, client jf.Client, itemID, userID string, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, any, error) {
	itemParams := url.Values{}
	if userID != "" {
		itemParams.Set("UserId", userID)
	}
	var item map[string]any
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), itemParams, &item); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusBadRequest) {
			hint := "Check the 32-hex item ID in Jellyfin."
			if enabled("jellyfin_search", AnnotReadOnly) {
				hint = "Search for the item first with jellyfin_search to verify its 32-hex item ID."
			}
			return jf.ErrResultWithHint(hint, "Item %q was not found.", itemID), nil, nil
		}
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	itemName := strings.TrimSpace(jf.GetString(item, "Name"))
	if itemName == "" {
		itemName = itemID
	}

	var cols []jf.CollectionRef
	usedDirect := false
	if v, vErr := client.ServerVersion(ctx); vErr == nil && v.AtLeast(12, 0) {
		var resp map[string]any
		if err := client.Get(ctx, fmt.Sprintf("/Items/%s/Collections", jf.SanitizeID(itemID)), itemParams, &resp); err == nil {
			usedDirect = true
			for _, raw := range jf.ToSlice(resp["Items"]) {
				m := jf.ToMap(raw)
				if m == nil {
					continue
				}
				id := strings.TrimSpace(jf.GetString(m, "Id"))
				n := strings.TrimSpace(jf.GetString(m, "Name"))
				if id != "" || n != "" {
					cols = append(cols, jf.CollectionRef{ID: id, Name: n})
				}
			}
		} else {
			var apiErr *jf.APIError
			if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound {
				return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
			}
		}
	}

	if !usedDirect {
		// On Jellyfin 10.11, scan visible BoxSets and check member items.
		boxParams := url.Values{
			"IncludeItemTypes": {"BoxSet"},
			"Recursive":        {"true"},
			"Limit":            {"200"},
		}
		if userID != "" {
			boxParams.Set("UserId", userID)
		}
		var boxResp map[string]any
		if err := client.Get(ctx, "/Items", boxParams, &boxResp); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
		normTarget := jf.NormalizeID(itemID)
		for _, raw := range jf.ToSlice(boxResp["Items"]) {
			m := jf.ToMap(raw)
			bID := strings.TrimSpace(jf.GetString(m, "Id"))
			bName := strings.TrimSpace(jf.GetString(m, "Name"))
			if bID == "" {
				continue
			}
			members, _, hasEnv, mErr := readCollectionMembers(ctx, client, bID, userID)
			if mErr != nil || !hasEnv {
				continue
			}
			if _, ok := members[normTarget]; ok {
				cols = append(cols, jf.CollectionRef{ID: bID, Name: bName})
			}
		}
	}

	if cols == nil {
		cols = []jf.CollectionRef{}
	}
	payload := map[string]any{
		"item_id":     itemID,
		"item_name":   itemName,
		"count":       len(cols),
		"collections": cols,
	}
	if len(cols) == 0 {
		return jf.TextResult(fmt.Sprintf("Item '%s' (%s) is in 0 BoxSet collections:\n%s", itemName, itemID, jf.FormatJSON(payload))), nil, nil
	}
	names := make([]string, 0, len(cols))
	for _, c := range cols {
		if c.Name != "" && c.ID != "" {
			names = append(names, fmt.Sprintf("'%s' (%s)", c.Name, c.ID))
		} else if c.Name != "" {
			names = append(names, fmt.Sprintf("'%s'", c.Name))
		} else {
			names = append(names, c.ID)
		}
	}
	return jf.TextResult(fmt.Sprintf("Item '%s' (%s) is in %d BoxSet %s (%s):\n%s", itemName, itemID, len(cols), plural(len(cols), "collection", "collections"), strings.Join(names, ", "), jf.FormatJSON(payload))), nil, nil
}

func findExistingBoxSet(ctx context.Context, client jf.Client, userID, targetName string) (string, string, *mcp.CallToolResult) {
	params := url.Values{
		"IncludeItemTypes": {"BoxSet"},
		"Recursive":        {"true"},
		"Limit":            {"200"},
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
			return "", "", jf.ErrResultWithHint(collectionPolicyHint, "Failed to check existing collections: %v", err)
		}
		if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return "", "", jf.ErrResult("Jellyfin API error: %v", err)
		}
		return "", "", nil
	}
	if resp == nil || resp["Items"] == nil {
		return "", "", nil
	}
	for _, raw := range jf.ToSlice(resp["Items"]) {
		m := jf.ToMap(raw)
		n := strings.TrimSpace(jf.GetString(m, "Name"))
		id := strings.TrimSpace(jf.GetString(m, "Id"))
		if n != "" && id != "" && strings.EqualFold(n, targetName) {
			return id, n, nil
		}
	}
	return "", "", nil
}

func checkCollectionManagementPolicy(ctx context.Context, client jf.Client, userID string) *mcp.CallToolResult {
	if strings.TrimSpace(userID) == "" {
		return nil
	}
	var user map[string]any
	if err := client.Get(ctx, "/Users/"+jf.SanitizeID(userID), nil, &user); err != nil {
		return nil
	}
	policy := jf.ToMap(user["Policy"])
	if len(policy) == 0 {
		return nil
	}
	manageVal, hasManage := policy["EnableCollectionManagement"]
	adminVal, _ := policy["IsAdministrator"]
	if hasManage && manageVal == false && adminVal != true {
		return jf.ErrResultWithHint(collectionPolicyHint, "The connected Jellyfin user does not have collection management permission (EnableCollectionManagement is false). No collection items changed.")
	}
	return nil
}

func collectionWriteErrResult(prefix string, err error, retryHint string) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
		return jf.ErrResultWithHint(collectionPolicyHint, "%s: %v", prefix, err)
	}
	return jf.WriteErrResult(prefix, err, retryHint)
}

func readCollectionMembers(ctx context.Context, client jf.Client, colID, userID string) (map[string]string, []string, bool, error) {
	if strings.TrimSpace(colID) == "" {
		return nil, nil, false, nil
	}
	params := url.Values{"ParentId": {colID}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var out struct {
		Items []map[string]any `json:"Items"`
	}
	if err := client.Get(ctx, "/Items", params, &out); err != nil {
		return nil, nil, false, err
	}
	if out.Items == nil {
		return nil, nil, false, nil
	}
	members := make(map[string]string, len(out.Items))
	orderedIDs := make([]string, 0, len(out.Items))
	for _, it := range out.Items {
		rawID := jf.GetString(it, "Id")
		norm := jf.NormalizeID(rawID)
		if norm == "" {
			continue
		}
		if _, seen := members[norm]; !seen {
			orderedIDs = append(orderedIDs, rawID)
		}
		members[norm] = jf.GetString(it, "Name")
	}
	return members, orderedIDs, true, nil
}
