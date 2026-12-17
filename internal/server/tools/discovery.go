package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func RegisterDiscoveryTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	registerLibrariesTool(server, client, enabled)
	registerSearchTool(server, client, enabled)
	registerBrowseTool(server, client, enabled)
	registerGetItemTool(server, client, enabled)
	registerRecommendationsTool(server, client, enabled)
	registerItemExtrasTool(server, client, enabled)
}

func registerLibrariesTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_libraries", AnnotReadOnly) {
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_libraries",
		Title:        "List Libraries",
		InputSchema:  jf.SchemaFor[jf.LibrariesInput](),
		OutputSchema: jf.SchemaFor[jf.LibraryListOutput](),
		Description: "List media libraries with library types (collection_type: movies, tvshows, music, musicvideos, homevideos, books, boxsets, or mixed), item_id (pass as parent_id in search, browse, recommendations, or analytics), server filesystem paths, enabled state, and scan status (refresh_status, plus refresh_progress only while a scan is queued or running). " +
			"Omit user_id for the full server list (needs an administrator API key for paths and scan state; falls back to the connected account's /UserViews without paths on HTTP 403), or pass user_id (username or 32-hex ID) to list libraries visible to one account (/UserViews, without paths). " +
			"count is the number of libraries; for media item counts or disk sizes use jellyfin_analytics, and for collections (BoxSets) themselves use jellyfin_browse with type='BoxSet' (a library of collection_type='boxsets' is Jellyfin's managed collections store, not a single collection).",
		Annotations: AnnotReadOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args jf.LibrariesInput) (*mcp.CallToolResult, *jf.LibraryListOutput, error) {
		return handleJellyfinLibraries(ctx, client, enabled, args)
	})
}

func handleJellyfinLibraries(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LibrariesInput) (*mcp.CallToolResult, *jf.LibraryListOutput, error) {
	if trimmedUser := strings.TrimSpace(args.UserID); trimmedUser != "" {
		return handleJellyfinLibrariesForUser(ctx, client, enabled, trimmedUser)
	}

	var libs []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
			return handleJellyfinLibrariesFallback(ctx, client, err)
		}
		return librariesAPIErrResult(err), nil, nil
	}

	items := jf.LibrariesFrom(libs)
	return nil, &jf.LibraryListOutput{
		ActionScope: "all configured server libraries",
		Count:       len(items),
		Libraries:   items,
		Notes:       buildLibraryNotes(items),
	}, nil
}

func handleJellyfinLibrariesForUser(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, trimmedUser string) (*mcp.CallToolResult, *jf.LibraryListOutput, error) {
	uid, uname, err := jf.EffectiveUserWithName(ctx, client, trimmedUser)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	var views map[string]any
	if err := client.Get(ctx, "/UserViews", url.Values{"userId": {uid}}, &views); err != nil {
		return librariesAPIErrResult(err), nil, nil
	}
	items := jf.LibrariesFromUserViews(views)
	userLabel := strings.TrimSpace(uname)
	if userLabel == "" {
		userLabel = uid
	}
	return nil, &jf.LibraryListOutput{
		ActionScope: fmt.Sprintf("libraries visible to user '%s' (/UserViews)", userLabel),
		User:        userLabel,
		Count:       len(items),
		Libraries:   items,
		Notes:       buildLibraryNotes(items, fmt.Sprintf("Libraries visible to '%s'; server filesystem paths and scan status require an administrator API key with user_id omitted.", userLabel)),
	}, nil
}

func handleJellyfinLibrariesFallback(ctx context.Context, client jf.Client, origErr error) (*mcp.CallToolResult, *jf.LibraryListOutput, error) {
	uid, uErr := client.GetUserID(ctx)
	if uErr != nil || uid == "" {
		return jf.ErrResult("Jellyfin API error: listing configured server libraries requires an administrator API key (HTTP 403): %v", origErr), nil, nil
	}
	var views map[string]any
	if vErr := client.Get(ctx, "/UserViews", url.Values{"userId": {uid}}, &views); vErr != nil {
		return jf.ErrResult("Jellyfin API error: listing configured server libraries requires an administrator API key (HTTP 403), and the /UserViews fallback also failed: %v", vErr), nil, nil
	}
	items := jf.LibrariesFromUserViews(views)
	displayUser := jf.CallerDisplayName(client)
	if displayUser == "" || displayUser == uid {
		var selfUser map[string]any
		if gErr := client.Get(ctx, "/Users/"+jf.SanitizeID(uid), nil, &selfUser); gErr == nil {
			displayUser = strings.TrimSpace(jf.GetString(selfUser, "Name"))
		}
	}
	userField := displayUser
	if displayUser == "" || displayUser == uid {
		displayUser = "connected user"
		userField = ""
	}
	return nil, &jf.LibraryListOutput{
		ActionScope: fmt.Sprintf("libraries visible to '%s' (/UserViews fallback; non-admin token)", displayUser),
		User:        userField,
		Count:       len(items),
		Libraries:   items,
		Notes:       buildLibraryNotes(items, fmt.Sprintf("Libraries visible to '%s' (/UserViews fallback); server filesystem paths and scan status require an administrator API key.", displayUser)),
	}, nil
}

func librariesAPIErrResult(err error) *mcp.CallToolResult {
	if jf.IsServerOrTransportError(err) {
		return jf.ErrResultWithHint("Jellyfin server unreachable or returned a server error; check that Jellyfin is running and reachable.", "Jellyfin API error: %v", err)
	}
	return jf.ErrResult("Jellyfin API error: %v", err)
}

func buildLibraryNotes(items []jf.LibraryInfo, extra ...string) []string {
	var notes []string
	for _, n := range extra {
		if strings.TrimSpace(n) != "" {
			notes = append(notes, n)
		}
	}
	for _, lib := range items {
		if strings.EqualFold(lib.CollectionType, "boxsets") {
			notes = append(notes, "Library with collection_type='boxsets' is Jellyfin's managed BoxSet collections store, not a media folder or a single collection; list individual collections with jellyfin_browse type='BoxSet'.")
			break
		}
	}
	return notes
}

func registerGetItemTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_get_item", AnnotReadOnly) {
		return
	}
	getItemSchema := jf.SchemaFor[jf.GetItemInput]()
	jf.WithPropBounds(getItemSchema, "people_limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_get_item",
		Title:        "Item Details",
		InputSchema:  getItemSchema,
		OutputSchema: jf.SchemaFor[jf.DetailedItemOutput](),
		Description:  "Reads full details for one Jellyfin item per call by 32-hex ID or exact item title (such as 'Night Ferry' or 'Night Ferry (2023)'; auto-resolves a single exact title match, lists candidate IDs when two or more items share that title, and points to jellyfin_search when absent; call on 'tell me about' or item-detail questions because search and browse omit full overview, genres, studios, cast, critic_rating, and external_urls). Returns overview, original_title, date_added, premiere_date, genres, studios, tags, lock_data, locked_fields, library_name, parent/series/season IDs, cast and crew (people with people_total; all Director and Writer credits plus up to people_limit other entries, default 15, max 500), ratings, provider_ids, external_urls, local_trailer_count, remote_trailers (for local trailer files also check jellyfin_item_extras action=local_trailers), chapters, included_in_collections (Jellyfin 12.0+), file_path, and media_sources (each version's source id, name, size_mb, overall bitrate_kbps, video_codec, video_bitrate_kbps, resolution, HDR/dv_profile, audio_streams with bitrate_kbps, spatial_format, and channel_layout, and subtitle_streams). Also returns user_data for user_id or the connected user (user, played, favorite, play_count, played_percentage, resume_position, resume_ticks, last_played; always pass user_id when asked about another household user's watch state, and name user_data.user in your answer). Series and Season items carry no media streams of their own; list Season 1 episodes with jellyfin_tv_shows action=episodes and season_number=1, then inspect an episode ID. For TV or client transcoding questions, inspect media_sources here (and jellyfin_item_extras action=playback_info) and state that direct play versus transcoding depends on the client device because neither tool evaluates a client DeviceProfile. Do not loop this tool across a library for stream or subtitle questions; filter with jellyfin_browse (has_subtitles, subtitle_languages, audio_languages) instead.",
		Annotations:  AnnotReadOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args jf.GetItemInput) (*mcp.CallToolResult, *jf.DetailedItemOutput, error) {
		return handleJellyfinGetItem(ctx, client, enabled, args)
	})
}

func handleJellyfinGetItem(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.GetItemInput) (*mcp.CallToolResult, *jf.DetailedItemOutput, error) {
	rawID := strings.TrimSpace(args.ItemID)
	if rawID == "" {
		return jf.ErrResultWithHint("Pass a 32-hex item ID or exact title, or use jellyfin_search to find items.", "Jellyfin error: item_id is required."), nil, nil
	}
	peopleLimit := jf.MaxPeopleInDetail
	if args.PeopleLimit != nil {
		if *args.PeopleLimit < 1 {
			return jf.ErrResult("people_limit must be between 1 and %d (got %d).", jf.MaxLimitCap, *args.PeopleLimit), nil, nil
		}
		peopleLimit = min(*args.PeopleLimit, jf.MaxLimitCap)
	}
	userID, userName, errRes := resolveGetItemUser(ctx, client, args.UserID, enabled)
	if errRes != nil {
		return errRes, nil, nil
	}
	resolved, errRes := resolveGetItemTarget(ctx, client, userID, rawID, enabled)
	if errRes != nil {
		return errRes, nil, nil
	}
	var item jf.DetailedItemOutput
	if len(resolved.directRaw) > 0 {
		item = jf.EnrichDetailedItem(ctx, client, resolved.directRaw, resolved.targetID, userID, peopleLimit)
	} else {
		var err error
		item, err = jf.FetchItemDetailsWithPeopleLimit(ctx, client, resolved.targetID, userID, peopleLimit)
		if err != nil {
			return getItemAPIErr(resolved.targetID, err), nil, nil
		}
	}
	if len(resolved.titleNotes) > 0 {
		item.Notes = append(resolved.titleNotes, item.Notes...)
	}
	if args.PeopleLimit != nil && *args.PeopleLimit > jf.MaxLimitCap {
		item.Notes = append(item.Notes, fmt.Sprintf("people_limit was clamped from %d to %d.", *args.PeopleLimit, jf.MaxLimitCap))
	}
	populateGetItemUserName(ctx, client, &item, userID, userName)
	if item.FilePath != "" {
		var libs []map[string]any
		if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err == nil && len(libs) > 0 {
			item.LibraryID, item.LibraryName = matchItemLibrary(item.FilePath, item.ParentID, libs)
		}
	}
	return nil, &item, nil
}

func resolveGetItemUser(ctx context.Context, client jf.Client, rawUserID string, enabled func(string, *mcp.ToolAnnotations) bool) (string, string, *mcp.CallToolResult) {
	if strings.TrimSpace(rawUserID) == "" {
		uid, err := client.GetUserID(ctx)
		if err != nil {
			return "", "", jf.ErrResult("Jellyfin error: %v", err)
		}
		return uid, strings.TrimSpace(jf.CallerUserName(client, uid)), nil
	}
	uid, uname, err := jf.EffectiveUserWithName(ctx, client, rawUserID)
	if err != nil {
		return "", "", resolveUserErrResult(err, enabled)
	}
	return uid, strings.TrimSpace(uname), nil
}

func populateGetItemUserName(ctx context.Context, client jf.Client, item *jf.DetailedItemOutput, userID, userName string) {
	if item.UserData == nil || userID == "" {
		return
	}
	if userName != "" && !strings.EqualFold(userName, userID) {
		item.UserData.User = userName
		return
	}
	var u map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Users/%s", jf.SanitizeID(userID)), nil, &u); err == nil {
		if name := strings.TrimSpace(jf.GetString(u, "Name")); name != "" {
			item.UserData.User = name
		}
	}
	if item.UserData.User == "" && userName != "" {
		item.UserData.User = userName
	}
}

type resolvedGetItemTarget struct {
	targetID   string
	directRaw  map[string]any
	titleNotes []string
}

func resolveGetItemTarget(ctx context.Context, client jf.Client, userID, rawID string, enabled func(string, *mcp.ToolAnnotations) bool) (resolvedGetItemTarget, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(rawID)
	if jf.IsJellyfinID(trimmed) {
		return resolvedGetItemTarget{targetID: trimmed}, nil
	}
	searchHint := "Use jellyfin_search to find matching items and their 32-hex IDs."
	if enabled != nil && !enabled("jellyfin_search", AnnotReadOnly) {
		searchHint = "Pass a valid 32-hex item ID or exact item title."
	}

	// Single-token identifiers without spaces or parentheses try /Items/{id}
	// before falling back to catalog title resolution.
	if !strings.ContainsAny(trimmed, " \t()") {
		var direct map[string]any
		directErr := client.Get(ctx, "/Items/"+jf.SanitizeID(trimmed), url.Values{"UserId": {userID}}, &direct)
		if directErr == nil && len(direct) > 0 {
			return resolvedGetItemTarget{targetID: trimmed, directRaw: direct}, nil
		}
		if directErr != nil {
			status := jf.APIStatusOf(directErr)
			if ctx.Err() != nil || (status != http.StatusBadRequest && status != http.StatusNotFound) {
				return resolvedGetItemTarget{}, getItemAPIErr(trimmed, directErr)
			}
		}
	}

	resolvedID, resolveErr := jf.ResolveItemByTitle(ctx, client, userID, trimmed)
	if resolveErr == nil && resolvedID != "" && resolvedID != trimmed {
		return resolvedGetItemTarget{
			targetID:   resolvedID,
			titleNotes: []string{fmt.Sprintf("Resolved exact title %q to item ID %s.", trimmed, resolvedID)},
		}, nil
	}
	if resolveErr != nil {
		msg := strings.TrimSpace(resolveErr.Error())
		if strings.HasPrefix(msg, "multiple ") || strings.Contains(msg, "matches multiple ") {
			return resolvedGetItemTarget{}, jf.ErrResult("Multiple items match title %q: %s.", trimmed, msg)
		}
		if strings.HasPrefix(msg, "no item matches ") {
			msg = strings.TrimSuffix(msg, "; use jellyfin_search to find the exact item_id")
			return resolvedGetItemTarget{}, jf.ErrResultWithHint(searchHint, "Jellyfin error: no exact title match for %q (%s).", trimmed, msg)
		}
		return resolvedGetItemTarget{}, jf.ErrResultWithHint(searchHint, "Jellyfin error: could not resolve title %q: %v", trimmed, resolveErr)
	}
	return resolvedGetItemTarget{}, jf.ErrResultWithHint(searchHint, "Jellyfin error: no exact title match for %q.", trimmed)
}

func getItemAPIErr(rawID string, err error) *mcp.CallToolResult {
	status := 0
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) {
		status = apiErr.StatusCode
	} else {
		msg := err.Error()
		switch {
		case strings.Contains(msg, "API error 400"):
			status = http.StatusBadRequest
		case strings.Contains(msg, "API error 403"):
			status = http.StatusForbidden
		case strings.Contains(msg, "API error 404"):
			status = http.StatusNotFound
		}
	}
	switch status {
	case http.StatusBadRequest:
		if !jf.IsJellyfinID(rawID) {
			return jf.ErrResultWithHint(
				fmt.Sprintf("Call jellyfin_search with query=%q and omit type so all item types are searched; if that untyped search returns 0 items, the title is not in the library.", rawID),
				"Invalid item_id %q: validation error (jellyfin_get_item requires a 32-character item ID, not a title).", rawID,
			)
		}
		return jf.ErrResultWithHint("Use jellyfin_search or jellyfin_browse to find a valid item ID.", "Jellyfin error: invalid item_id %q (%v).", rawID, err)
	case http.StatusNotFound:
		if !jf.IsJellyfinID(rawID) {
			return jf.ErrResultWithHint(
				fmt.Sprintf("Call jellyfin_search with query=%q and omit type so all item types are searched; if that untyped search returns 0 items, the title is not in the library.", rawID),
				"Invalid item_id %q: no item found (pass a 32-character Jellyfin item ID, not a title); error 404.", rawID,
			)
		}
		return jf.ErrResultWithHint("Use jellyfin_search or jellyfin_browse to find a valid item ID.", "Jellyfin error: no item found with item_id %q.", rawID)
	case http.StatusForbidden:
		return jf.ErrResult("Jellyfin error: item %q is not visible to the connected user.", rawID)
	default:
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
}

func matchItemLibrary(filePath, parentID string, libs []map[string]any) (string, string) {
	cleanFile := strings.TrimRight(filePath, `/\`)
	bestLen := 0
	var bestID, bestName, fallbackID, fallbackName string
	normParent := jf.NormalizeID(parentID)
	for _, lib := range libs {
		id := jf.GetString(lib, "ItemId")
		name := jf.GetString(lib, "Name")
		if normParent != "" && id != "" && jf.NormalizeID(id) == normParent && fallbackName == "" {
			fallbackID, fallbackName = id, name
		}
		for _, rawLoc := range jf.ToStringSlice(lib["Locations"]) {
			loc := strings.TrimRight(strings.TrimSpace(rawLoc), `/\`)
			if loc == "" {
				continue
			}
			if cleanFile == loc || strings.HasPrefix(cleanFile, loc+"/") || strings.HasPrefix(cleanFile, loc+`\`) {
				if len(loc) > bestLen {
					bestLen = len(loc)
					bestID = id
					bestName = name
				}
			}
		}
	}
	if bestName != "" || bestID != "" {
		return bestID, bestName
	}
	return fallbackID, fallbackName
}
