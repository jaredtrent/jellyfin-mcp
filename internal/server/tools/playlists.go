package tools

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func registerPlaylistsTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	ok, ro, annot := toolMode(enabled, "jellyfin_playlists", AnnotDestructive, AnnotReadOnly)
	if !ok {
		return
	}
	locks := newPlaylistLocks()
	plActions := MultiActionCatalogs["jellyfin_playlists"]
	schema := jf.WithEnums[jf.PlaylistsInput](map[string][]any{
		"action": plActions.AllEnum(),
	})
	for _, field := range []string{"position", "start_index"} {
		jf.WithPropBounds(schema, field, jf.Ptr(0.0), nil)
	}
	desc := "List (item_count, media_type, date_created, duration, can_edit, paging, sort_by), read (get: ordered entries with 0-based position, entry_id, exact total runtime), create (name required; user_id, is_public, media_type, and item_ids optional), rename or set visibility in place (update), share or unshare with users, insert or append items (add_items with optional position), or edit/delete playlists (remove_items by item_ids or entry_ids, move_item, deduplicate, delete). " +
		"move_item and deduplicate rewrite trailing entries through Jellyfin's remove-and-append API (gated when applied, refused under --disable-destructive; pass dry_run=true to preview). " +
		"Server API-key authentication omits playlist owner, is_public, and share-list metadata on list/get and rejects share, unshare, and is_public writes. " +
		"Jellyfin playlists are static (no smart/auto-adding rules, folders, server-side sort action, or undo after delete; entries omit artist on movies and TV)."
	if ro {
		schema = jf.WithEnumsFiltered[jf.PlaylistsInput](map[string][]any{"action": plActions.ReadOnlyEnum()}, []string{
			"action", "playlist_id", "user_id", "start_index", "limit", "sort_by", "sort_order",
		})
		jf.WithPropBounds(schema, "start_index", jf.Ptr(0.0), nil)
		desc = "List playlists (with item_count, media_type, date_created, duration, can_edit, paging, and sort_by) or read a playlist's ordered items (with 0-based position, entry_id, and exact total runtime; server API-key auth omits owner, is_public, and share lists). Creating, editing, sharing, or deleting playlists requires the my-media toolset."
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_playlists",
		Title:        "Playlists",
		InputSchema:  schema,
		OutputSchema: jf.SchemaFor[jf.PlaylistsOutput](),
		Description:  desc,
		Annotations:  annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
		return dispatchPlaylistsAction(ctx, req, client, enabled, locks, ro, args)
	})
}

func dispatchPlaylistsAction(
	ctx context.Context,
	req *mcp.CallToolRequest,
	client jf.Client,
	enabled func(string, *mcp.ToolAnnotations) bool,
	locks *playlistLocks,
	ro bool,
	args jf.PlaylistsInput,
) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	plActions := MultiActionCatalogs["jellyfin_playlists"]
	if ro {
		if res := plActions.RequireReadOnly(args.Action); res != nil {
			return res, nil, nil
		}
	}
	userID, err := client.GetUserID(ctx)
	if err != nil {
		return apiErr("resolve connected user", err), nil, nil
	}

	switch args.Action {
	case "list":
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistsList(ctx, client, enabled, userID, args)

	case "create":
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistsCreate(ctx, client, enabled, userID, args)

	case "delete":
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return res, nil, nil
		}
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistsDelete(ctx, req, client, userID, args)

	case "get":
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistsGet(ctx, client, enabled, userID, args)

	case "update":
		if args.IsPublic != nil && !*args.IsPublic {
			if res := jf.DestructiveDisabledError(ctx); res != nil {
				return res, nil, nil
			}
		}
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistsUpdate(ctx, req, client, userID, args)

	case "share":
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistsShare(ctx, client, enabled, userID, args)

	case "unshare":
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return res, nil, nil
		}
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistsUnshare(ctx, req, client, enabled, userID, args)

	case "add_items":
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistsAddItems(ctx, client, locks, userID, args)

	case "remove_items", "move_item", "deduplicate":
		if res := validatePlaylistActionParams(args); res != nil {
			return res, nil, nil
		}
		return handlePlaylistEdit(ctx, req, client, locks, userID, args)

	default:
		return plActions.InvalidActionErr(args.Action), nil, nil
	}
}

func validatePlaylistActionParams(args jf.PlaylistsInput) *mcp.CallToolResult {
	dryRunSupported := args.Action == "remove_items" || args.Action == "move_item" || args.Action == "deduplicate"
	if args.DryRun != nil && !dryRunSupported {
		return jf.ErrResult("dry_run is not supported for action '%s'; only remove_items, move_item, and deduplicate accept dry_run. Nothing was changed.", args.Action)
	}

	confirmSupported := args.Action == "delete" ||
		args.Action == "remove_items" ||
		args.Action == "move_item" ||
		args.Action == "deduplicate" ||
		args.Action == "unshare" ||
		(args.Action == "update" && args.IsPublic != nil && !*args.IsPublic)
	if args.Confirm != nil && !confirmSupported {
		return jf.ErrResult("confirm is not supported for action '%s' (only delete, remove_items, move_item, deduplicate, unshare, and update with is_public=false use confirm). Nothing was changed.", args.Action)
	}

	userIDSupported := args.Action == "list" || args.Action == "get" || args.Action == "create" || args.Action == "share" || args.Action == "unshare"
	if strings.TrimSpace(args.UserID) != "" && !userIDSupported {
		return jf.ErrResult("user_id is only supported for list, get, create, share, and unshare; playlist '%s' acts as the configured user (omit user_id).", args.Action)
	}

	if args.StartIndex != nil && *args.StartIndex < 0 {
		return jf.ErrResult("start_index must be 0 or greater (got %d).", *args.StartIndex)
	}
	if args.Position != nil && *args.Position < 0 {
		return jf.ErrResult("position must be 0 or greater (got %d).", *args.Position)
	}
	if args.NewIndex != nil && *args.NewIndex < 0 {
		return jf.ErrResult("new_index must be 0 or greater (got %d).", *args.NewIndex)
	}
	if args.Limit < 0 {
		return jf.ErrResult("limit must be 1 or greater (got %d).", args.Limit)
	}
	if args.Position != nil && args.Action != "add_items" {
		return jf.ErrResult("position is only supported for add_items.")
	}
	if (args.StartIndex != nil || args.Limit > 0) && args.Action != "list" && args.Action != "get" {
		return jf.ErrResult("start_index and limit are only supported for list and get.")
	}
	if (strings.TrimSpace(args.SortBy) != "" || strings.TrimSpace(args.SortOrder) != "") && args.Action != "list" {
		return jf.ErrResult("sort_by and sort_order are only supported for list.")
	}
	if args.CanEdit != nil && args.Action != "share" {
		return jf.ErrResult("can_edit is only supported for share.")
	}
	if args.IsPublic != nil && args.Action != "create" && args.Action != "update" {
		return jf.ErrResult("is_public is only supported for create and update.")
	}
	if args.Action == "list" && strings.TrimSpace(args.Name) != "" {
		return jf.ErrResult("name is not supported for 'list' (list has no name filter). To inspect a named playlist's items, call action='get' with playlist_id=%q; to see all playlists, call action='list' without name.", strings.TrimSpace(args.Name))
	}

	needsPlaylistID := args.Action != "list" && args.Action != "create"
	if needsPlaylistID && strings.TrimSpace(args.PlaylistID) == "" {
		if args.Action != "update" && strings.TrimSpace(args.Name) != "" {
			return jf.ErrResult("playlist_id is required for '%s' action (pass the playlist name or ID in playlist_id, not name).", args.Action)
		}
		if args.Action == "remove_items" {
			return jf.ErrResult("playlist_id and item_ids (or entry_ids) are required for 'remove_items' action.")
		}
		if args.Action == "move_item" {
			return jf.ErrResult("playlist_id, item_id (or entry_id), and new_index are required for 'move_item' action.")
		}
		if args.Action == "add_items" {
			return jf.ErrResult("playlist_id and item_ids are required for 'add_items' action.")
		}
		return jf.ErrResult("playlist_id is required for '%s' action.", args.Action)
	}
	return nil
}

func normalizePlaylistSortBy(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	switch strings.ToLower(trimmed) {
	case "sortname", "name":
		return "SortName", nil
	case "datecreated", "date_created", "created", "dateadded", "date_added":
		return "DateCreated", nil
	case "runtime", "duration", "cumulativeruntimeticks":
		return "Runtime", nil
	case "dateplayed", "date_played", "lastplayed", "last_played":
		return "DatePlayed", nil
	case "premieredate", "premiere_date":
		return "PremiereDate", nil
	default:
		return "", fmt.Errorf("invalid sort_by %q for playlist list; valid values: SortName, DateCreated, PremiereDate, Runtime, DatePlayed", raw)
	}
}

func normalizePlaylistMediaType(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	switch strings.ToLower(trimmed) {
	case "audio":
		return "Audio", nil
	case "video":
		return "Video", nil
	case "photo":
		return "Photo", nil
	case "book":
		return "Book", nil
	case "unknown":
		return "Unknown", nil
	default:
		return "", fmt.Errorf("invalid media_type %q for create; valid values: Audio, Video, Photo, Book, Unknown", raw)
	}
}

func fetchPagedSlice(ctx context.Context, client jf.Client, endpoint string, baseParams url.Values, startIndex, maxItems int) ([]any, int, error) {
	if startIndex == 0 {
		return jf.FetchAllPages(ctx, client, endpoint, baseParams, maxItems)
	}
	const pageCap = 200
	var all []any
	total := 0
	offset := startIndex
	for len(all) < maxItems {
		want := min(maxItems-len(all), pageCap)
		p := make(url.Values, len(baseParams)+2)
		maps.Copy(p, baseParams)
		p.Set("StartIndex", strconv.Itoa(offset))
		p.Set("Limit", strconv.Itoa(want))
		var page map[string]any
		if err := client.Get(ctx, endpoint, p, &page); err != nil {
			return nil, 0, err
		}
		batch := jf.ToSlice(page["Items"])
		total = jf.GetInt(page, "TotalRecordCount")
		all = append(all, batch...)
		if len(batch) == 0 || (total > 0 && offset+len(batch) >= total) || len(batch) < want {
			break
		}
		offset += len(batch)
	}
	if len(all) > maxItems {
		all = all[:maxItems]
	}
	return all, total, nil
}

func handlePlaylistsList(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, defaultUID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	sortBy, err := normalizePlaylistSortBy(args.SortBy)
	if err != nil {
		return jf.ErrResult("%v.", err), nil, nil
	}
	sortOrder, ok := normalizeSortOrder(args.SortOrder)
	if !ok {
		return jf.ErrResult("invalid sort_order %q for playlist list; valid values: Ascending, Descending.", args.SortOrder), nil, nil
	}
	targetUser := defaultUID
	targetUserLabel := jf.CallerDisplayName(client)
	if strings.TrimSpace(args.UserID) != "" {
		resolvedUser, resolvedName, uErr := jf.EffectiveUserWithName(ctx, client, args.UserID)
		if uErr != nil {
			return resolveUserErrResult(uErr, enabled), nil, nil
		}
		targetUser = resolvedUser
		targetUserLabel = strings.TrimSpace(resolvedName)
	}
	params := url.Values{
		"UserId":           {targetUser},
		"IncludeItemTypes": {"Playlist"},
		"Recursive":        {"true"},
		"Fields":           {"ChildCount,DateCreated,MediaType,CumulativeRunTimeTicks,CanDelete"},
	}
	if sortBy != "" {
		params.Set("SortBy", sortBy)
	}
	if sortOrder != "" {
		params.Set("SortOrder", sortOrder)
	}
	startIndex := 0
	if args.StartIndex != nil {
		startIndex = *args.StartIndex
	}
	maxItems := jf.DefaultMaxItems
	if args.Limit > 0 {
		maxItems = min(args.Limit, jf.MaxLimitCap)
	}
	rawItems, total, err := fetchPagedSlice(ctx, client, "/Items", params, startIndex, maxItems)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	items := make([]jf.PlaylistSummary, 0, len(rawItems))
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		row := jf.PlaylistSummary{
			ID:        jf.GetString(m, "Id"),
			Name:      jf.GetString(m, "Name"),
			ItemCount: jf.GetInt(m, "ChildCount"),
			MediaType: strings.TrimSpace(jf.GetString(m, "MediaType")),
		}
		if dc := jf.LocalDateTimePtr(jf.GetString(m, "DateCreated")); dc != nil {
			row.DateCreated = *dc
		}
		if ticks := jf.GetInt64(m, "CumulativeRunTimeTicks"); ticks > 0 {
			row.Duration = formatPlaylistRuntime(ticks)
		}
		if _, hasCanDel := m["CanDelete"]; hasCanDel && m["CanDelete"] != nil {
			canEdit := jf.GetBool(m, "CanDelete")
			row.CanEdit = &canEdit
		}
		items = append(items, row)
	}

	shown := len(items)
	effectiveTotal := total
	if effectiveTotal < startIndex+shown {
		effectiveTotal = startIndex + shown
	}
	var nextStart *int
	if shown > 0 && startIndex+shown < effectiveTotal {
		n := startIndex + shown
		nextStart = &n
	}
	scopeSuffix := ""
	userOut := ""
	if targetUserLabel != "" && targetUserLabel != targetUser {
		scopeSuffix = fmt.Sprintf(" visible to user '%s' (private playlists owned by other users are omitted; pass user_id to inspect another user)", targetUserLabel)
		userOut = targetUserLabel
	}
	metaNote := " (can_edit indicates edit permission, not ownership; owner and public/shared status are not exposed by Jellyfin here)"
	var found string
	switch {
	case startIndex > 0:
		found = fmt.Sprintf("Found %d %s%s%s; showing %d from start_index=%d", effectiveTotal, plural(effectiveTotal, "playlist", "playlists"), scopeSuffix, metaNote, shown, startIndex)
	case effectiveTotal > shown:
		found = fmt.Sprintf("Found %d playlists%s%s; showing the first %d", effectiveTotal, scopeSuffix, metaNote, shown)
	default:
		found = fmt.Sprintf("Found %d %s%s%s", shown, plural(shown, "playlist", "playlists"), scopeSuffix, metaNote)
	}
	return nil, &jf.PlaylistsOutput{
		Action:         "list",
		ActionScope:    found,
		User:           userOut,
		TotalCount:     &effectiveTotal,
		Shown:          &shown,
		NextStartIndex: nextStart,
		Playlists:      &items,
	}, nil
}

func playlistItemIDSearchHint(enabled func(string, *mcp.ToolAnnotations) bool) string {
	hasSearch := enabled != nil && enabled("jellyfin_search", AnnotReadOnly)
	hasBrowse := enabled != nil && enabled("jellyfin_browse", AnnotReadOnly)
	switch {
	case hasSearch && hasBrowse:
		return "Pass 32-character hex item IDs from jellyfin_search or jellyfin_browse, not item titles."
	case hasSearch:
		return "Pass 32-character hex item IDs from jellyfin_search, not item titles."
	default:
		return "Pass 32-character hex Jellyfin item IDs rather than item titles."
	}
}

func handlePlaylistsCreate(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, defaultUID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	name := strings.TrimSpace(args.Name)
	if name == "" {
		return jf.ErrResult("name is required to create a playlist (cannot be empty or whitespace)."), nil, nil
	}
	mediaType, err := normalizePlaylistMediaType(args.MediaType)
	if err != nil {
		return jf.ErrResult("%v.", err), nil, nil
	}
	ownerID := defaultUID
	ownerLabel := strings.TrimSpace(jf.CallerUserName(client, defaultUID))
	userOut := ""
	if strings.TrimSpace(args.UserID) != "" {
		resolvedUID, resolvedName, uErr := jf.EffectiveUserWithName(ctx, client, args.UserID)
		if uErr != nil {
			return resolveUserErrResult(uErr, enabled), nil, nil
		}
		ownerID = resolvedUID
		ownerLabel = strings.TrimSpace(resolvedName)
		if ownerLabel != "" && ownerLabel != ownerID {
			userOut = ownerLabel
		}
	}
	if ownerLabel == "" {
		ownerLabel = ownerID
	}

	ids := jf.SplitIDs(args.ItemIDs)
	for _, id := range ids {
		if !jf.IsJellyfinID(id) {
			return jf.ErrResultWithHint(playlistItemIDSearchHint(enabled), "Invalid item ID %q in item_ids for create (expected a 32-character hex item ID).", id), nil, nil
		}
	}

	body := map[string]any{
		"Name":   name,
		"UserId": ownerID,
	}
	if len(ids) > 0 {
		body["Ids"] = ids
	}
	if mediaType != "" {
		body["MediaType"] = mediaType
	}
	if args.IsPublic != nil {
		body["IsPublic"] = *args.IsPublic
	}

	var result map[string]any
	if err := client.Post(ctx, "/Playlists", nil, body, &result); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden, http.StatusUnauthorized) {
			return jf.ErrResult("Jellyfin refused creating playlist '%s' for user '%s': %v.", name, ownerLabel, err), nil, nil
		}
		if jf.HasHTTPStatus(err, http.StatusBadRequest) && len(ids) > 0 {
			return jf.ErrResultWithHint(playlistItemIDSearchHint(enabled), "Failed to create playlist '%s': %v", name, err), nil, nil
		}
		return apiErr("create playlist", err), nil, nil
	}
	createdID := jf.GetString(result, "Id")
	metaParts := []string{fmt.Sprintf("owner='%s'", ownerLabel)}
	if mediaType != "" {
		metaParts = append(metaParts, fmt.Sprintf("media_type=%s", mediaType))
	}
	if args.IsPublic != nil {
		metaParts = append(metaParts, fmt.Sprintf("is_public=%t", *args.IsPublic))
	}
	if len(ids) == 0 || createdID == "" {
		return nil, &jf.PlaylistsOutput{
			Action:       "create",
			PlaylistID:   createdID,
			PlaylistName: name,
			User:         userOut,
			Message:      fmt.Sprintf("Playlist created: %s (ID: %s; %s; 0 initial items requested).", name, createdID, strings.Join(metaParts, ", ")),
		}, nil
	}
	landed, countErr := jf.CountPlaylistEntries(ctx, client, createdID, ownerID)
	if countErr != nil {
		return nil, &jf.PlaylistsOutput{
			Action:       "create",
			PlaylistID:   createdID,
			PlaylistName: name,
			User:         userOut,
			Message:      fmt.Sprintf("Playlist created: %s (ID: %s; %s; sent %d item_ids, entry count could not be read back: %v).", name, createdID, strings.Join(metaParts, ", "), len(ids), countErr),
		}, nil
	}
	if landed == 0 {
		return jf.ErrResult("Playlist '%s' (ID: %s; %s) was created, but 0 of %d requested item_ids landed in it (Jellyfin skips unknown IDs or items hidden from '%s').", name, createdID, strings.Join(metaParts, ", "), len(ids), ownerLabel), nil, nil
	}
	note := ""
	if landed != len(ids) {
		note = fmt.Sprintf(" (%d item %s sent: Jellyfin expands folders into child items and skips unknown or hidden IDs)", len(ids), plural(len(ids), "ID was", "IDs were"))
	}
	return nil, &jf.PlaylistsOutput{
		Action:       "create",
		PlaylistID:   createdID,
		PlaylistName: name,
		User:         userOut,
		Message:      fmt.Sprintf("Playlist created: %s (ID: %s; %s; %d %s landed%s).", name, createdID, strings.Join(metaParts, ", "), landed, plural(landed, "entry", "entries"), note),
	}, nil
}

func handlePlaylistsDelete(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, userID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	args.PlaylistID = strings.TrimSpace(args.PlaylistID)
	resolvedID, name, err := jf.ResolvePlaylist(ctx, client, userID, args.PlaylistID)
	if err != nil {
		return playlistDeleteResolveErr(err), nil, nil
	}
	args.PlaylistID = resolvedID

	// Inspect /Items/{id} for name, Type == Playlist, CanDelete, and ChildCount before the gate.
	itemMeta, metaName, errRes := inspectPlaylistForDelete(ctx, client, args.PlaylistID, userID)
	if errRes != nil {
		return errRes, nil, nil
	}
	if name == "" {
		name = metaName
	}
	if err := jf.CheckPlaylistEditable(ctx, client, args.PlaylistID, userID); err != nil {
		return jf.ErrResult("Nothing was changed: user '%s' may not delete playlist '%s' (%v). Playlist deletion requires owning or having edit access to the playlist.", userName(ctx, client, userID), name, err), nil, nil
	}

	entries, entriesErr := jf.FetchPlaylistEntries(ctx, client, args.PlaylistID, userID)
	entryCount := jf.GetInt(itemMeta, "ChildCount")
	if entriesErr == nil && len(entries) > 0 {
		entryCount = len(entries)
	}
	uLabel := userName(ctx, client, userID)
	warning := fmt.Sprintf("Delete playlist '%s'? Acting as user '%s' (%d %s): deletion is permanent and cannot be restored (recreate only with create and item_ids); the playlist's entries are dropped while library media items stay untouched.", name, uLabel, entryCount, plural(entryCount, "entry", "entries"))
	if pass, gated, status, msg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, warning)); gated {
		if pass != nil {
			return pass, nil, nil
		}
		return nil, &jf.PlaylistsOutput{
			Action:       "delete",
			Status:       status,
			PlaylistID:   args.PlaylistID,
			PlaylistName: name,
			Message:      msg,
		}, nil
	}
	if err := client.Del(ctx, "/Items/"+jf.SanitizeID(args.PlaylistID), nil); err != nil {
		if jf.HasHTTPStatus(err, http.StatusNotFound) {
			return jf.ErrResult("No playlist has ID '%s'; another client may already have deleted it.", args.PlaylistID), nil, nil
		}
		return apiErr("delete playlist", err), nil, nil
	}
	msg := fmt.Sprintf("Playlist '%s' deleted.", name)
	if entriesErr == nil && len(entries) > 0 {
		deletedIDs := jf.PlaylistEntryItemIDs(entries)
		msg = fmt.Sprintf("Playlist '%s' deleted. Deletion is permanent (cannot be restored); previous item_ids (%d): %s", name, len(deletedIDs), jf.FormatJSON(deletedIDs))
	}
	return nil, &jf.PlaylistsOutput{
		Action:       "delete",
		PlaylistID:   args.PlaylistID,
		PlaylistName: name,
		Message:      msg,
	}, nil
}

func handlePlaylistsGet(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, defaultUID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	args.PlaylistID = strings.TrimSpace(args.PlaylistID)
	targetUser := defaultUID
	userOut := ""
	if strings.TrimSpace(args.UserID) != "" {
		resolvedUser, resolvedName, err := jf.EffectiveUserWithName(ctx, client, args.UserID)
		if err != nil {
			return resolveUserErrResult(err, enabled), nil, nil
		}
		targetUser = resolvedUser
		if rn := strings.TrimSpace(resolvedName); rn != "" && rn != resolvedUser {
			userOut = rn
		}
	}
	resolvedID, resolvedName, err := jf.ResolvePlaylist(ctx, client, targetUser, args.PlaylistID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	args.PlaylistID = resolvedID

	startIndex := 0
	if args.StartIndex != nil {
		startIndex = *args.StartIndex
	}
	maxItems := 1000
	if args.Limit > 0 {
		maxItems = min(args.Limit, 1000)
	}
	params := url.Values{
		"UserId": {targetUser},
	}
	endpoint := fmt.Sprintf("/Playlists/%s/Items", jf.SanitizeID(args.PlaylistID))
	rawItems, total, err := fetchPagedSlice(ctx, client, endpoint, params, startIndex, maxItems)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	mediaItems := jf.MediaItemsFrom(rawItems)

	// Count raw PlaylistItemId occurrences across the page so duplicate entries
	// receive distinct positional entry_id tokens (<id>@<position>) when Jellyfin
	// repeats PlaylistItemId across duplicate copies.
	entryIDCounts := make(map[string]int, len(rawItems))
	rawEntryIDs := make([]string, len(rawItems))
	var totalTicks int64
	missingRuntime := 0
	for i, raw := range rawItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		eid := strings.TrimSpace(jf.GetString(m, "PlaylistItemId"))
		if eid == "" {
			eid = strings.TrimSpace(jf.GetString(m, "Id"))
		}
		rawEntryIDs[i] = eid
		if eid != "" {
			entryIDCounts[jf.NormalizeID(eid)]++
		}
		if rt := jf.GetInt64(m, "RunTimeTicks"); rt > 0 {
			totalTicks += rt
		} else {
			missingRuntime++
		}
	}

	items := make([]jf.PlaylistItemEntry, 0, len(mediaItems))
	hasFlooredMinutes := false
	for i, it := range mediaItems {
		if it.RuntimeMinutes > 0 {
			hasFlooredMinutes = true
		}
		pos := startIndex + i
		eid := ""
		if i < len(rawEntryIDs) && rawEntryIDs[i] != "" {
			eid = rawEntryIDs[i]
			if entryIDCounts[jf.NormalizeID(eid)] > 1 {
				eid = fmt.Sprintf("%s@%d", eid, pos)
			}
		}
		items = append(items, jf.PlaylistItemEntry{
			Position:  pos,
			EntryID:   eid,
			MediaItem: it,
		})
	}

	shown := len(items)
	effectiveTotal := total
	if effectiveTotal < startIndex+shown {
		effectiveTotal = startIndex + shown
	}
	var nextStart *int
	if shown > 0 && startIndex+shown < effectiveTotal {
		n := startIndex + shown
		nextStart = &n
	}
	countPart := fmt.Sprintf("%d", shown)
	runtimeLabel := "total runtime"
	switch {
	case startIndex > 0:
		countPart = fmt.Sprintf("showing %d entries from start_index=%d of %d", shown, startIndex, effectiveTotal)
		runtimeLabel = "shown runtime"
	case effectiveTotal > shown:
		countPart = fmt.Sprintf("showing the first %d of %d", shown, effectiveTotal)
		runtimeLabel = "shown runtime"
	}
	runtimeStr := formatPlaylistRuntime(totalTicks)
	details := []string{countPart, fmt.Sprintf("%s %s", runtimeLabel, runtimeStr)}
	if missingRuntime > 0 && shown > 0 {
		details = append(details, fmt.Sprintf("%d %s without runtime excluded", missingRuntime, plural(missingRuntime, "entry", "entries")))
	}
	if hasFlooredMinutes {
		details = append(details, "per-item runtime_minutes values are rounded down")
	}

	header := fmt.Sprintf("Playlist items (%s)", strings.Join(details, "; "))
	if resolvedName != "" {
		metaNote := describePlaylistAccessMetadata(ctx, client, args.PlaylistID)
		if metaNote != "" {
			header = fmt.Sprintf("Playlist '%s' (id=%s; %s), %s", resolvedName, args.PlaylistID, metaNote, header)
		} else {
			header = fmt.Sprintf("Playlist '%s' (id=%s), %s", resolvedName, args.PlaylistID, header)
		}
	}
	return nil, &jf.PlaylistsOutput{
		Action:         "get",
		ActionScope:    header,
		PlaylistID:     args.PlaylistID,
		PlaylistName:   resolvedName,
		User:           userOut,
		TotalCount:     &effectiveTotal,
		Shown:          &shown,
		NextStartIndex: nextStart,
		TotalRuntime:   runtimeStr,
		Items:          &items,
	}, nil
}

func describePlaylistAccessMetadata(ctx context.Context, client jf.Client, playlistID string) string {
	var dto map[string]any
	err := client.Get(ctx, "/Playlists/"+jf.SanitizeID(playlistID), nil, &dto)
	if err != nil {
		if jf.HasHTTPStatus(err, http.StatusBadRequest) {
			return "owner/share metadata requires a user session token rather than a server API key"
		}
		return ""
	}
	if len(dto) == 0 {
		return ""
	}
	var parts []string
	if ownerID := strings.TrimSpace(jf.GetString(dto, "OwnerUserId")); ownerID != "" {
		parts = append(parts, fmt.Sprintf("owner=%s", userName(ctx, client, ownerID)))
	}
	if _, hasOpen := dto["OpenAccess"]; hasOpen && dto["OpenAccess"] != nil {
		parts = append(parts, fmt.Sprintf("is_public=%t", jf.GetBool(dto, "OpenAccess")))
	}
	if rawShares, hasShares := dto["Shares"]; hasShares {
		shares := jf.ToSlice(rawShares)
		if len(shares) == 0 {
			parts = append(parts, "shares=none")
		} else {
			labels := make([]string, 0, len(shares))
			for _, rs := range shares {
				sm := jf.ToMap(rs)
				uid := jf.GetString(sm, "UserId")
				mode := "view"
				if jf.GetBool(sm, "CanEdit") {
					mode = "edit"
				}
				labels = append(labels, fmt.Sprintf("%s (%s)", userName(ctx, client, uid), mode))
			}
			parts = append(parts, fmt.Sprintf("shares=[%s]", strings.Join(labels, ", ")))
		}
	}
	return strings.Join(parts, ", ")
}

func handlePlaylistsUpdate(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, userID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	args.PlaylistID = strings.TrimSpace(args.PlaylistID)
	newName := strings.TrimSpace(args.Name)
	if args.Name != "" && newName == "" {
		return jf.ErrResult("name cannot be whitespace-only on update."), nil, nil
	}
	if newName == "" && args.IsPublic == nil {
		return jf.ErrResult("Provide at least one field to update on playlist: name or is_public."), nil, nil
	}

	resolvedID, currentName, err := jf.ResolvePlaylist(ctx, client, userID, args.PlaylistID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	if currentName == "" {
		var errRes *mcp.CallToolResult
		currentName, errRes = requirePlaylistName(ctx, client, resolvedID, userID)
		if errRes != nil {
			return errRes, nil, nil
		}
	}
	if err := jf.CheckPlaylistEditable(ctx, client, resolvedID, userID); err != nil {
		return jf.ErrResult("Nothing was changed: user '%s' may not edit playlist '%s' (%v).", userName(ctx, client, userID), currentName, err), nil, nil
	}

	if args.IsPublic != nil && !*args.IsPublic {
		warning := fmt.Sprintf("Set playlist '%s' (ID '%s') to private (is_public=false)? Users without explicit share access will lose access to this playlist.", currentName, resolvedID)
		if newName != "" && newName != currentName {
			warning = fmt.Sprintf("Rename playlist '%s' to '%s' and set is_public=false? Users without explicit share access will lose access to this playlist.", currentName, newName)
		}
		if pass, gated, status, msg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, warning)); gated {
			if pass != nil {
				return pass, nil, nil
			}
			return nil, &jf.PlaylistsOutput{
				Action:       "update",
				Status:       status,
				PlaylistID:   resolvedID,
				PlaylistName: currentName,
				Message:      msg,
			}, nil
		}
	}

	finalName := currentName
	if newName != "" {
		finalName = newName
	}

	dto := map[string]any{}
	if newName != "" {
		dto["Name"] = newName
	}
	if args.IsPublic != nil {
		dto["IsPublic"] = *args.IsPublic
	}
	postErr := client.PostNoContent(ctx, "/Playlists/"+jf.SanitizeID(resolvedID), nil, dto)
	if postErr != nil {
		if jf.HasHTTPStatus(postErr, http.StatusBadRequest) {
			if args.IsPublic != nil {
				return jf.ErrResult("Jellyfin rejected updating is_public on playlist '%s' because POST /Playlists/{id} requires a user session token rather than a server API key. Change public visibility in the Jellyfin web client. Nothing was changed.", currentName), nil, nil
			}
			// In-place rename fallback via GET + POST /Items/{id} for server API keys.
			var cur map[string]any
			if getErr := client.Get(ctx, "/Items/"+jf.SanitizeID(resolvedID), url.Values{"UserId": {userID}}, &cur); getErr != nil {
				return jf.ErrResult("Failed to read playlist '%s' for in-place rename: %v", currentName, getErr), nil, nil
			}
			if cur == nil {
				cur = map[string]any{"Id": resolvedID, "Type": "Playlist"}
			}
			cur["Name"] = newName
			if itemErr := client.PostNoContent(ctx, "/Items/"+jf.SanitizeID(resolvedID), nil, cur); itemErr != nil {
				return jf.ErrResult("Failed to rename playlist '%s': %v", currentName, itemErr), nil, nil
			}
			return nil, &jf.PlaylistsOutput{
				Action:       "update",
				PlaylistID:   resolvedID,
				PlaylistName: finalName,
				Message:      fmt.Sprintf("Playlist '%s' renamed in place to '%s' (ID: %s; playlist ID and entries preserved).", currentName, newName, resolvedID),
			}, nil
		}
		return jf.ErrResult("Failed to update playlist '%s': %v", currentName, postErr), nil, nil
	}

	var changes []string
	if newName != "" {
		changes = append(changes, fmt.Sprintf("name='%s'", newName))
	}
	if args.IsPublic != nil {
		changes = append(changes, fmt.Sprintf("is_public=%t", *args.IsPublic))
	}
	return nil, &jf.PlaylistsOutput{
		Action:       "update",
		PlaylistID:   resolvedID,
		PlaylistName: finalName,
		Message:      fmt.Sprintf("Playlist '%s' updated in place (%s; ID: %s; entries preserved).", currentName, strings.Join(changes, ", "), resolvedID),
	}, nil
}

func handlePlaylistsShare(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, callerUID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	if strings.TrimSpace(args.UserID) == "" {
		return jf.ErrResult("user_id is required for 'share' (specify the username or user ID to share the playlist with)."), nil, nil
	}
	targetUID, targetLabel, uErr := jf.ResolveUserWithName(ctx, client, args.UserID)
	if uErr != nil {
		return resolveUserErrResult(uErr, enabled), nil, nil
	}
	if targetLabel == "" {
		targetLabel = targetUID
	}
	resolvedID, plName, err := jf.ResolvePlaylist(ctx, client, callerUID, args.PlaylistID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	if plName == "" {
		plName = resolvedID
	}
	if err := jf.CheckPlaylistEditable(ctx, client, resolvedID, callerUID); err != nil {
		return jf.ErrResult("Nothing was changed: user '%s' may not share playlist '%s' (%v).", userName(ctx, client, callerUID), plName, err), nil, nil
	}
	canEdit := args.CanEdit != nil && *args.CanEdit
	endpoint := fmt.Sprintf("/Playlists/%s/Users/%s", jf.SanitizeID(resolvedID), jf.SanitizeID(targetUID))
	body := map[string]any{"UserId": targetUID, "CanEdit": canEdit}
	if err := client.PostNoContent(ctx, endpoint, nil, body); err != nil {
		if jf.HasHTTPStatus(err, http.StatusBadRequest) {
			return jf.ErrResult("Jellyfin rejected sharing playlist '%s' because /Playlists/{id}/Users requires a user session token rather than a server API key. Manage playlist sharing in the Jellyfin web client. Nothing was changed.", plName), nil, nil
		}
		return jf.ErrResult("Failed to share playlist '%s' with '%s': %v", plName, targetLabel, err), nil, nil
	}
	accessLabel := "view-only"
	if canEdit {
		accessLabel = "can_edit=true"
	}
	return nil, &jf.PlaylistsOutput{
		Action:       "share",
		PlaylistID:   resolvedID,
		PlaylistName: plName,
		User:         targetLabel,
		Message:      fmt.Sprintf("Shared playlist '%s' (ID: %s) with user '%s' (%s).", plName, resolvedID, targetLabel, accessLabel),
	}, nil
}

func handlePlaylistsUnshare(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, callerUID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	if strings.TrimSpace(args.UserID) == "" {
		return jf.ErrResult("user_id is required for 'unshare' (specify the username or user ID whose access to remove)."), nil, nil
	}
	targetUID, targetLabel, uErr := jf.ResolveUserWithName(ctx, client, args.UserID)
	if uErr != nil {
		return resolveUserErrResult(uErr, enabled), nil, nil
	}
	if targetLabel == "" {
		targetLabel = targetUID
	}
	resolvedID, plName, err := jf.ResolvePlaylist(ctx, client, callerUID, args.PlaylistID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	if plName == "" {
		plName = resolvedID
	}
	if err := jf.CheckPlaylistEditable(ctx, client, resolvedID, callerUID); err != nil {
		return jf.ErrResult("Nothing was changed: user '%s' may not modify sharing on playlist '%s' (%v).", userName(ctx, client, callerUID), plName, err), nil, nil
	}
	warning := fmt.Sprintf("Remove user '%s' from playlist '%s' (ID '%s')? '%s' will lose shared access to this playlist.", targetLabel, plName, resolvedID, targetLabel)
	if pass, gated, status, msg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, warning)); gated {
		if pass != nil {
			return pass, nil, nil
		}
		return nil, &jf.PlaylistsOutput{
			Action:       "unshare",
			Status:       status,
			PlaylistID:   resolvedID,
			PlaylistName: plName,
			User:         targetLabel,
			Message:      msg,
		}, nil
	}
	endpoint := fmt.Sprintf("/Playlists/%s/Users/%s", jf.SanitizeID(resolvedID), jf.SanitizeID(targetUID))
	if err := client.Del(ctx, endpoint, nil); err != nil {
		if jf.HasHTTPStatus(err, http.StatusBadRequest) {
			return jf.ErrResult("Jellyfin rejected unsharing playlist '%s' because /Playlists/{id}/Users requires a user session token rather than a server API key. Manage playlist sharing in the Jellyfin web client. Nothing was changed.", plName), nil, nil
		}
		return jf.ErrResult("Failed to remove '%s' from playlist '%s': %v", targetLabel, plName, err), nil, nil
	}
	return nil, &jf.PlaylistsOutput{
		Action:       "unshare",
		PlaylistID:   resolvedID,
		PlaylistName: plName,
		User:         targetLabel,
		Message:      fmt.Sprintf("Removed user '%s' from playlist '%s' (ID: %s).", targetLabel, plName, resolvedID),
	}, nil
}

func handlePlaylistsAddItems(ctx context.Context, client jf.Client, locks *playlistLocks, userID string, args jf.PlaylistsInput) (*mcp.CallToolResult, *jf.PlaylistsOutput, error) {
	args.PlaylistID = strings.TrimSpace(args.PlaylistID)
	args.ItemIDs = jf.SplitIDs(args.ItemIDs)
	if args.PlaylistID == "" || len(args.ItemIDs) == 0 {
		return jf.ErrResult("playlist_id and item_ids are required for 'add_items' action."), nil, nil
	}
	for _, id := range args.ItemIDs {
		if strings.ContainsAny(id, " \t\r\n") {
			return jf.ErrResult("Invalid item ID %q in item_ids (looks like a title rather than an item ID; pass 32-character hex item IDs).", id), nil, nil
		}
	}
	resolvedID, resolvedName, err := jf.ResolvePlaylist(ctx, client, userID, args.PlaylistID)
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	args.PlaylistID = resolvedID
	unlock, err := locks.lock(ctx, args.PlaylistID)
	if err != nil {
		return jf.ErrResult("Stopped while waiting for another change to this playlist to finish: %v", err), nil, nil
	}
	defer unlock()
	// The server can add more or fewer entries than the IDs sent, so
	// the result reports the change in the playlist's entry count.
	before, err := jf.CountPlaylistEntries(ctx, client, args.PlaylistID, userID)
	if err != nil {
		if jf.HasHTTPStatus(err, http.StatusNotFound) {
			return jf.ErrResult("No playlist has ID '%s'; use jellyfin_playlists action='list' to find playlists.", args.PlaylistID), nil, nil
		}
		return apiErr("read playlist", err), nil, nil
	}
	sent, err := jf.AppendPlaylistItemsAt(ctx, client, args.PlaylistID, userID, args.ItemIDs, args.Position)
	if err != nil {
		return addItemsFailure(ctx, client, args, userID, before, sent, err), nil, nil
	}
	after, err := jf.CountPlaylistEntries(ctx, client, args.PlaylistID, userID)
	if err != nil {
		return nil, &jf.PlaylistsOutput{
			Action:       "add_items",
			PlaylistID:   args.PlaylistID,
			PlaylistName: resolvedName,
			Message:      fmt.Sprintf("Sent %d items to the playlist, but it could not be read back to count the new entries: %v", len(args.ItemIDs), err),
		}, nil
	}
	added := after - before
	if added <= 0 {
		return jf.ErrResult("Added 0 entries to the playlist from %d item %s (playlist still has %d %s). Jellyfin skips IDs it cannot find or the user cannot see, and before Jellyfin 12 skips items already in the playlist; pass 32-character hex item IDs.", len(args.ItemIDs), plural(len(args.ItemIDs), "ID", "IDs"), after, plural(after, "entry", "entries")), nil, nil
	}
	posClause := ""
	if args.Position != nil {
		posClause = fmt.Sprintf(" starting at position %d", min(*args.Position, before))
	}
	msg := fmt.Sprintf("Added %d %s%s to the playlist, which now has %d.", added, plural(added, "entry", "entries"), posClause, after)
	if added != len(args.ItemIDs) {
		msg += fmt.Sprintf(" %d item %s sent: Jellyfin adds an album, series, or other folder as the items inside it, skips IDs it cannot find or the user cannot see, and before Jellyfin 12 skips items already in the playlist.", len(args.ItemIDs), plural(len(args.ItemIDs), "ID was", "IDs were"))
	}
	return nil, &jf.PlaylistsOutput{
		Action:       "add_items",
		PlaylistID:   args.PlaylistID,
		PlaylistName: resolvedName,
		Message:      msg,
	}, nil
}

func formatPlaylistRuntime(ticks int64) string {
	if ticks <= 0 {
		return "0s"
	}
	sec := (ticks + jf.TicksPerSecond/2) / jf.TicksPerSecond
	if sec >= 3600 {
		h := sec / 3600
		m := (sec % 3600) / 60
		s := sec % 60
		totalMin := sec / 60
		return fmt.Sprintf("%dh %02dm %02ds, or %dm %02ds", h, m, s, totalMin, s)
	}
	if sec >= 60 {
		return fmt.Sprintf("%dm %02ds", sec/60, sec%60)
	}
	return fmt.Sprintf("%ds", sec)
}
