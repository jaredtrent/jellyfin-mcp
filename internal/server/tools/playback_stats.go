package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

var validPlaybackStatsTypes = []string{
	"Movie", "Series", "Episode", "Audio", "MusicVideo", "Video",
}

var validPlaybackStatsTypeEnums = []any{
	"Movie", "Series", "Episode", "Audio", "MusicVideo", "Video",
}

var validPlaybackHistoryTypes = []string{
	"Movie", "Episode", "Audio", "MusicVideo", "Video",
}

const (
	defaultPlaybackHistoryTypes = "Movie,Episode,Audio,MusicVideo,Video"
	excludedPlayedStatusTypes   = "Folder,CollectionFolder,AggregateFolder,UserRootFolder,UserView,BoxSet,Playlist,Person,MusicArtist,Studio,Genre,Photo,PhotoAlbum"
)

func playbackStatsType(raw, action string) (string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "Movie", nil
	}
	idx := slices.IndexFunc(validPlaybackStatsTypes, func(valid string) bool {
		return strings.EqualFold(valid, trimmed)
	})
	if idx < 0 {
		return "", jf.ErrResult("type for %s must be one of %s, not %q.", action, strings.Join(validPlaybackStatsTypes, ", "), raw)
	}
	return validPlaybackStatsTypes[idx], nil
}

func playbackHistoryType(raw string) (string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultPlaybackHistoryTypes, nil
	}
	if strings.EqualFold(trimmed, "Series") {
		return "", jf.ErrResult("type=Series is not supported for playback_history because playback events are recorded on individual episodes; use type=Episode or action=most_played/played_status.")
	}
	idx := slices.IndexFunc(validPlaybackHistoryTypes, func(valid string) bool {
		return strings.EqualFold(valid, trimmed)
	})
	if idx < 0 {
		return "", jf.ErrResult("type for playback_history must be one of %s, not %q.", strings.Join(validPlaybackHistoryTypes, ", "), raw)
	}
	return validPlaybackHistoryTypes[idx], nil
}

func RegisterPlaybackStatsTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_playback_stats", AnnotReadOnly) {
		return
	}
	statsActions := MultiActionCatalogs["jellyfin_playback_stats"]
	statsSchema := jf.WithEnums[jf.PlaybackStatsInput](map[string][]any{
		"action": statsActions.AllEnum(),
		"type":   validPlaybackStatsTypeEnums,
	})
	jf.WithPropBounds(statsSchema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_playback_stats",
		Title:        "Playback Statistics",
		InputSchema:  statsSchema,
		OutputSchema: jf.SchemaFor[jf.PlaybackStatsOutput](),
		Description: "Read user and household playback statistics (always state action_scope in replies). " +
			"For who watched a specific named title, play counts, actual_playback, or where someone left off, call played_status with item_id (omit user_id; reports all household users; for stop/leave-off questions also call jellyfin_sessions action=resume with search_term). " +
			"For device or play-time questions (even on one named title), dated watch windows (min_date/max_date), or household history, call playback_history (omit user_id for the connected user's own history; pass user_id='all' as admin ONLY when asked about everyone in the household; accepts optional item_id, min_date, max_date, type, parent_id; lists finished or marked-played items only, not unfinished items, which live in jellyfin_sessions action=resume). " +
			"Use most_played for all-time lifetime rankings by distinct users_played then total_plays (no date filter; accepts genres, is_4k, is_hd, and user_ids). " +
			"Use unwatched_by_all ONLY for items no scanned user has ever started or watched (accepts genres, is_4k, is_hd, user_ids, and sort_by such as CommunityRating; default DateCreated newest-added).",
		Annotations: AnnotReadOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.PlaybackStatsInput) (*mcp.CallToolResult, *jf.PlaybackStatsOutput, error) {
		switch args.Action {
		case "playback_history":
			return handleStatsPlaybackHistory(ctx, client, args, enabled)
		case "played_status":
			return handleStatsPlayedStatus(ctx, client, args, enabled)
		case "most_played":
			return handleStatsMostPlayed(ctx, req, client, args, enabled)
		case "unwatched_by_all":
			return handleStatsUnwatchedByAll(ctx, req, client, args, enabled)
		default:
			return statsActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

type historyDateWindow struct {
	minDate      time.Time
	maxDate      time.Time
	windowClause string
}

func parseHistoryDateWindow(minRaw, maxRaw string) (historyDateWindow, *mcp.CallToolResult) {
	minStr := strings.TrimSpace(minRaw)
	maxStr := strings.TrimSpace(maxRaw)
	var minT, maxT time.Time
	var clauses []string
	if minStr != "" {
		t, _, err := parseDateArg("min_date", minStr)
		if err != nil {
			return historyDateWindow{}, jf.ErrResult("%v", err)
		}
		minT = t
		clauses = append(clauses, "since "+minStr)
	}
	if maxStr != "" {
		t, err := parseMaxDateArg("max_date", maxStr)
		if err != nil {
			return historyDateWindow{}, jf.ErrResult("%v", err)
		}
		maxT = t
		clauses = append(clauses, "until "+maxStr)
	}
	if !minT.IsZero() && !maxT.IsZero() && minT.After(maxT) {
		return historyDateWindow{}, jf.ErrResult("min_date (%s) is later than max_date (%s).", minStr, maxStr)
	}
	return historyDateWindow{
		minDate:      minT,
		maxDate:      maxT,
		windowClause: strings.Join(clauses, " "),
	}, nil
}

func instantWithinBounds(raw string, minT, maxT time.Time) bool {
	if minT.IsZero() && maxT.IsZero() {
		return true
	}
	t, ok := jf.ParseTime(raw)
	if !ok {
		return false
	}
	if !minT.IsZero() && t.Before(minT) {
		return false
	}
	if !maxT.IsZero() && t.After(maxT) {
		return false
	}
	return true
}

func handleStatsPlaybackHistory(ctx context.Context, client jf.Client, args jf.PlaybackStatsInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.PlaybackStatsOutput, error) {
	if len(args.UserIDs) > 0 {
		return jf.ErrResult("user_ids is only supported for most_played and unwatched_by_all; pass user_id (or user_id='all' as an administrator) on playback_history."), nil, nil
	}
	if strings.TrimSpace(args.Genres) != "" || args.Is4K != nil || args.IsHD != nil {
		return jf.ErrResult("genres, is_4k, and is_hd are only supported for most_played and unwatched_by_all."), nil, nil
	}
	if strings.TrimSpace(args.SortBy) != "" {
		return jf.ErrResult("sort_by is only supported for unwatched_by_all."), nil, nil
	}
	includeTypes, errRes := playbackHistoryType(args.Type)
	if errRes != nil {
		return errRes, nil, nil
	}
	dateWin, errRes := parseHistoryDateWindow(args.MinDate, args.MaxDate)
	if errRes != nil {
		return errRes, nil, nil
	}
	hasWindow := !dateWin.minDate.IsZero() || !dateWin.maxDate.IsZero()
	verifiedOnly := args.VerifiedOnly == nil || *args.VerifiedOnly
	maxItems := jf.ClampInt(args.Limit, 50, jf.MaxLimitCap)

	if strings.EqualFold(strings.TrimSpace(args.UserID), "all") {
		return handleStatsHouseholdPlaybackHistory(ctx, client, args, includeTypes, dateWin, maxItems, verifiedOnly, enabled)
	}

	targetUser, targetUserName, errRes := resolveStatsTargetUser(ctx, client, args.UserID, enabled)
	if errRes != nil {
		return errRes, nil, nil
	}
	parentID := ""
	if strings.TrimSpace(args.ParentID) != "" {
		resolvedParent, parentErrRes := resolveStatsLibraryID(ctx, client, targetUser, args.ParentID, enabled)
		if parentErrRes != nil {
			return parentErrRes, nil, nil
		}
		parentID = resolvedParent
	}

	rawFilterItem := strings.TrimSpace(args.ItemID)
	resolvedFilterItemID := ""
	resolvedFilterItemName := ""
	if rawFilterItem != "" {
		searchEnabled := enabled != nil && enabled("jellyfin_search", AnnotReadOnly)
		wantItemType := ""
		if strings.TrimSpace(args.Type) != "" {
			wantItemType = includeTypes
		}
		resolvedItem, itemErrRes := resolvePlayedStatusItem(ctx, client, targetUser, rawFilterItem, wantItemType, searchEnabled)
		if itemErrRes != nil {
			return itemErrRes, nil, nil
		}
		resolvedFilterItemID = jf.GetString(resolvedItem.item, "Id")
		resolvedFilterItemName = jf.GetString(resolvedItem.item, "Name")
	}

	// Read the activity log before fetching /Items when verified_only=true so non-admin 403s fail fast with a clear admin message.
	var activityByItem map[string]jf.PlaybackActivityEvent
	var activityCapped bool
	var verifyErr error
	if verifiedOnly {
		activityByItem, activityCapped, verifyErr = jf.PlaybackActivityByItemWindow(ctx, client, targetUser, targetUserName, resolvedFilterItemID, dateWin.minDate, dateWin.maxDate)
		if verifyErr != nil {
			var apiErr *jf.APIError
			if errors.As(verifyErr, &apiErr) && apiErr.StatusCode == 403 {
				return jf.ErrResult("This token is not an administrator, so the Jellyfin activity log is unavailable (HTTP 403). Set verified_only=false to list items marked played without activity-log verification."), nil, nil
			}
			return jf.ErrResult("Jellyfin API error: %v. Set verified_only=false to list items marked played without activity-log verification.", verifyErr), nil, nil
		}
	}

	params := url.Values{
		"UserId":           {targetUser},
		"IncludeItemTypes": {includeTypes},
		"Recursive":        {"true"},
		"Filters":          {"IsPlayed"},
		"SortBy":           {"DatePlayed"},
		"SortOrder":        {"Descending"},
		"EnableImages":     {"false"},
	}
	if parentID != "" {
		params.Set("ParentId", parentID)
	}
	if resolvedFilterItemID != "" {
		params.Set("Ids", resolvedFilterItemID)
	}
	fetchLimit := maxItems
	if hasWindow {
		fetchLimit = jf.MaxLimitCap
	}
	rawItems, total, err := jf.FetchAllPages(ctx, client, "/Items", params, fetchLimit)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}

	if !verifiedOnly {
		activityByItem, activityCapped, verifyErr = jf.PlaybackActivityByItemWindow(ctx, client, targetUser, targetUserName, resolvedFilterItemID, dateWin.minDate, dateWin.maxDate)
	}

	entries := make([]jf.PlaybackHistoryEntry, 0, min(len(rawItems), maxItems))
	unverifiedExcluded := 0
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		mi := jf.MediaItemFrom(m)
		mi.Overview = ""
		entry := jf.PlaybackHistoryEntry{MediaItem: mi}
		rawLastPlayed := ""
		if ud := jf.ToMap(m["UserData"]); ud != nil {
			rawLastPlayed = jf.GetString(ud, "LastPlayedDate")
			if rawLastPlayed != "" {
				entry.LastPlayed = jf.LocalDateTime(rawLastPlayed)
			}
			if pc := jf.GetInt(ud, "PlayCount"); pc > 0 {
				entry.PlayCount = pc
			}
		}
		ev, actual := activityByItem[jf.NormalizeID(entry.ID)]
		if verifyErr == nil {
			entry.ActualPlayback = &actual
			if actual {
				if ev.PlayedAt != "" {
					entry.PlayedAt = jf.LocalDateTime(ev.PlayedAt)
				}
				entry.Device = extractPlaybackDevice(ev.EntryName, ev.ShortOverview, entry.Name, entry.SeriesName)
			}
		}
		if verifiedOnly && !actual {
			unverifiedExcluded++
			continue
		}
		if hasWindow {
			tsToCheck := rawLastPlayed
			if actual && ev.PlayedAt != "" {
				tsToCheck = ev.PlayedAt
			}
			if !instantWithinBounds(tsToCheck, dateWin.minDate, dateWin.maxDate) {
				continue
			}
		}
		entries = append(entries, entry)
		if len(entries) >= maxItems {
			break
		}
	}

	shown := len(entries)
	var notes []string
	userClause := "connected user"
	if targetUserName != "" {
		userClause = fmt.Sprintf("user '%s'", targetUserName)
	}
	if resolvedFilterItemName != "" {
		userClause += fmt.Sprintf(", item '%s'", resolvedFilterItemName)
	}
	verifyClause := "verified_only=false (includes items marked played without an activity-log stop event; items with actual_playback=false have no recorded device)"
	if verifiedOnly {
		verifyClause = "verified_only=true (completed or marked-played items with an activity-log stop event; includes played_at and device when recorded)"
	}
	dateScope := "no date filter"
	if dateWin.windowClause != "" {
		dateScope = "window: " + dateWin.windowClause
	}
	actionScope := fmt.Sprintf(
		"%s; %s; %s; sorted newest last_played first (showing %d of %d marked played, checked %d, limit=%d; for in-progress items with saved resume positions, use jellyfin_sessions action=resume)",
		userClause, verifyClause, dateScope, shown, total, len(rawItems), maxItems,
	)
	notes = append(notes, "Scope: "+actionScope+".")
	if verifiedOnly {
		if total > len(rawItems) {
			if maxItems < jf.MaxLimitCap && !hasWindow {
				notes = append(notes, fmt.Sprintf("Checked the %d most recently played items out of %d marked played against the activity log (%d lacked a playback event; set verified_only=false to include them). Increase limit (currently %d, at most %d) to check older items.", len(rawItems), total, unverifiedExcluded, maxItems, jf.MaxLimitCap))
			} else {
				notes = append(notes, fmt.Sprintf("Checked the %d most recently played items out of %d marked played against the activity log (%d lacked a playback event; limit is at its maximum of %d).", len(rawItems), total, unverifiedExcluded, jf.MaxLimitCap))
			}
		} else if unverifiedExcluded > 0 {
			notes = append(notes, fmt.Sprintf("Excluded %d marked-played %s with no activity-log playback event in range (total_count=%d counts all items marked played; older events past activity-log retention or manual marks have no event; set verified_only=false to include them).", unverifiedExcluded, plural(unverifiedExcluded, "item", "items"), total))
		}
	} else if !hasWindow {
		notes = append(notes, moreNote(shown, total, maxItems, "")...)
	}
	if verifyErr != nil {
		notes = append(notes, fmt.Sprintf("Playback could not be verified, so actual_playback is left out: %v", verifyErr))
	} else if activityCapped {
		notes = append(notes, fmt.Sprintf("Activity-log verification checked the %d most recent activity entries, so older plays may appear unverified.", jf.ActivityLogLookback))
	}

	return nil, &jf.PlaybackStatsOutput{
		ActionScope: actionScope,
		History:     &entries,
		TotalCount:  &total,
		Shown:       &shown,
		Notes:       notes,
	}, nil
}

func handleStatsHouseholdPlaybackHistory(ctx context.Context, client jf.Client, args jf.PlaybackStatsInput, includeTypes string, dateWin historyDateWindow, maxItems int, verifiedOnly bool, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.PlaybackStatsOutput, error) {
	if !verifiedOnly {
		return jf.ErrResult("user_id='all' household playback_history reads the Jellyfin activity log, so verified_only=false is not supported with user_id='all' (omit verified_only or pass a single user_id)."), nil, nil
	}
	callerID, err := client.GetUserID(ctx)
	if err != nil {
		return apiErr("resolve user", err), nil, nil
	}
	parentID := ""
	if strings.TrimSpace(args.ParentID) != "" {
		resolvedParent, parentErrRes := resolveStatsLibraryID(ctx, client, callerID, args.ParentID, enabled)
		if parentErrRes != nil {
			return parentErrRes, nil, nil
		}
		parentID = resolvedParent
	}
	resolvedFilterItemID := ""
	if rawFilterItem := strings.TrimSpace(args.ItemID); rawFilterItem != "" {
		searchEnabled := enabled != nil && enabled("jellyfin_search", AnnotReadOnly)
		wantItemType := ""
		if strings.TrimSpace(args.Type) != "" {
			wantItemType = includeTypes
		}
		resolvedItem, itemErrRes := resolvePlayedStatusItem(ctx, client, callerID, rawFilterItem, wantItemType, searchEnabled)
		if itemErrRes != nil {
			return itemErrRes, nil, nil
		}
		resolvedFilterItemID = jf.GetString(resolvedItem.item, "Id")
	}
	hasUser := true
	actRes, err := jf.QueryActivity(ctx, client, jf.ActivityQuery{
		Type:      "PlaybackStopped",
		HasUserID: &hasUser,
		ItemID:    resolvedFilterItemID,
		MinDate:   dateWin.minDate,
		MaxDate:   dateWin.maxDate,
		Limit:     jf.ActivityLogLookback,
	})
	if err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 403 {
			return jf.ErrResult("This token is not an administrator, so household playback_history (user_id='all') is unavailable (HTTP 403). Omit user_id and pass verified_only=false to list the connected user's marked-played items."), nil, nil
		}
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}

	userNames := make(map[string]string)
	var rawUsers []map[string]any
	if err := client.Get(ctx, "/Users", nil, &rawUsers); err == nil {
		for _, u := range rawUsers {
			if uid := jf.NormalizeID(jf.GetString(u, "Id")); uid != "" {
				userNames[uid] = jf.GetString(u, "Name")
			}
		}
	}

	type userItemEvent struct {
		userID string
		itemID string
		ev     map[string]any
	}
	var uniqueEvents []userItemEvent
	seenPair := make(map[string]bool)
	uniqueItemIDs := make([]string, 0)
	seenItem := make(map[string]bool)
	for _, m := range actRes.Entries {
		iid := strings.TrimSpace(jf.GetString(m, "ItemId"))
		uid := strings.TrimSpace(jf.GetString(m, "UserId"))
		if iid == "" || uid == "" {
			continue
		}
		pairKey := jf.NormalizeID(uid) + ":" + jf.NormalizeID(iid)
		if seenPair[pairKey] {
			continue
		}
		seenPair[pairKey] = true
		uniqueEvents = append(uniqueEvents, userItemEvent{userID: uid, itemID: iid, ev: m})
		normItem := jf.NormalizeID(iid)
		if !seenItem[normItem] {
			seenItem[normItem] = true
			uniqueItemIDs = append(uniqueItemIDs, iid)
		}
	}

	itemByID := make(map[string]map[string]any, len(uniqueItemIDs))
	allowedTypes := strings.Split(includeTypes, ",")
	for start := 0; start < len(uniqueItemIDs); start += 100 {
		end := min(start+100, len(uniqueItemIDs))
		batchParams := url.Values{
			"UserId":           {callerID},
			"Ids":              {jf.JoinIDs(uniqueItemIDs[start:end])},
			"IncludeItemTypes": {includeTypes},
			"Recursive":        {"true"},
			"EnableImages":     {"false"},
		}
		if parentID != "" {
			batchParams.Set("ParentId", parentID)
		}
		var batchResp map[string]any
		if err := client.Get(ctx, "/Items", batchParams, &batchResp); err == nil {
			for _, elem := range jf.ToSlice(batchResp["Items"]) {
				if im := jf.ToMap(elem); im != nil {
					typ := jf.GetString(im, "Type")
					if typ != "" && !slices.ContainsFunc(allowedTypes, func(t string) bool { return strings.EqualFold(t, typ) }) {
						continue
					}
					itemByID[jf.NormalizeID(jf.GetString(im, "Id"))] = im
				}
			}
		}
	}

	entries := make([]jf.PlaybackHistoryEntry, 0, min(len(uniqueEvents), maxItems))
	totalMatched := 0
	for _, ue := range uniqueEvents {
		im, ok := itemByID[jf.NormalizeID(ue.itemID)]
		if !ok {
			continue
		}
		totalMatched++
		if len(entries) >= maxItems {
			continue
		}
		mi := jf.MediaItemFrom(im)
		mi.Overview = ""
		mi.Played = true
		uname := userNames[jf.NormalizeID(ue.userID)]
		if uname == "" {
			uname = extractActivityUsername(jf.GetString(ue.ev, "Name"))
		}
		if uname == "" {
			uname = ue.userID
		}
		mi.User = uname
		actual := true
		playedAt := ""
		if d := jf.GetString(ue.ev, "Date"); d != "" {
			playedAt = jf.LocalDateTime(d)
		}
		entry := jf.PlaybackHistoryEntry{
			MediaItem:      mi,
			ActualPlayback: &actual,
			PlayedAt:       playedAt,
			Device:         extractPlaybackDevice(jf.GetString(ue.ev, "Name"), jf.GetString(ue.ev, "ShortOverview"), mi.Name, mi.SeriesName),
		}
		entry.LastPlayed = playedAt
		entries = append(entries, entry)
	}

	shown := len(entries)
	dateScope := "no date filter"
	if dateWin.windowClause != "" {
		dateScope = "window: " + dateWin.windowClause
	}
	actionScope := fmt.Sprintf("household activity-log playback_history (user_id='all'); %s; sorted newest played_at first (showing %d of %d verified user-item plays, limit=%d)", dateScope, shown, totalMatched, maxItems)
	notes := []string{"Scope: " + actionScope + "."}
	if actRes.Capped {
		notes = append(notes, fmt.Sprintf("Activity-log scan checked the %d most recent activity entries; narrow with min_date/max_date for older windows.", jf.ActivityLogLookback))
	}
	return nil, &jf.PlaybackStatsOutput{
		ActionScope: actionScope,
		History:     &entries,
		TotalCount:  &totalMatched,
		Shown:       &shown,
		Notes:       notes,
	}, nil
}

func extractActivityUsername(entryName string) string {
	for _, marker := range []string{" has finished playing ", " played "} {
		if idx := strings.Index(entryName, marker); idx > 0 {
			return strings.TrimSpace(entryName[:idx])
		}
	}
	return ""
}

func handleStatsPlayedStatus(ctx context.Context, client jf.Client, args jf.PlaybackStatsInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.PlaybackStatsOutput, error) {
	if strings.TrimSpace(args.UserID) != "" {
		if enabled != nil && enabled("jellyfin_user_data", AnnotReadOnly) {
			return jf.ErrResult("user_id is not supported for played_status, which already reports all enabled household users in one call (omit user_id, or use jellyfin_user_data action=get_user_data with user_id for a single user)."), nil, nil
		}
		return jf.ErrResult("user_id is not supported for played_status because played_status always reports all enabled household users in one call; omit user_id and read that user's entry from users."), nil, nil
	}
	if len(args.UserIDs) > 0 {
		return jf.ErrResult("user_ids is not supported for played_status, which already reports all enabled household users in one call; omit user_ids."), nil, nil
	}
	if strings.TrimSpace(args.MinDate) != "" || strings.TrimSpace(args.MaxDate) != "" {
		return jf.ErrResult("min_date and max_date are only supported for playback_history."), nil, nil
	}
	if strings.TrimSpace(args.Genres) != "" || args.Is4K != nil || args.IsHD != nil {
		return jf.ErrResult("genres, is_4k, and is_hd are only supported for most_played and unwatched_by_all."), nil, nil
	}
	if strings.TrimSpace(args.SortBy) != "" {
		return jf.ErrResult("sort_by is only supported for unwatched_by_all."), nil, nil
	}
	if strings.TrimSpace(args.ParentID) != "" {
		return jf.ErrResult("parent_id is not supported for played_status, which inspects a single item_id."), nil, nil
	}
	if args.VerifiedOnly != nil {
		return jf.ErrResult("verified_only is only supported for playback_history."), nil, nil
	}
	if args.Limit != 0 {
		return jf.ErrResult("limit is not supported for played_status, which reports every enabled household user for one item."), nil, nil
	}
	itemID := strings.TrimSpace(args.ItemID)
	if itemID == "" {
		return jf.ErrResult("item_id is required for played_status."), nil, nil
	}
	wantType := ""
	if strings.TrimSpace(args.Type) != "" {
		var errRes *mcp.CallToolResult
		wantType, errRes = playbackStatsType(args.Type, args.Action)
		if errRes != nil {
			return errRes, nil, nil
		}
	}

	userID, err := client.GetUserID(ctx)
	if err != nil {
		return apiErr("resolve user", err), nil, nil
	}

	users, userNotes, err := fetchHouseholdUsers(ctx, client, userID)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}

	rawRequested := itemID
	searchEnabled := enabled != nil && enabled("jellyfin_search", AnnotReadOnly)
	resolvedItem, errRes := resolvePlayedStatusItem(ctx, client, userID, itemID, wantType, searchEnabled)
	if errRes != nil {
		return errRes, nil, nil
	}
	item := resolvedItem.item
	solePartialMatch := resolvedItem.solePartialMatch
	notes := append([]string{}, resolvedItem.notes...)
	notes = append(notes, userNotes...)

	if actualID := jf.GetString(item, "Id"); actualID != "" {
		itemID = actualID
	}
	itemEndpoint := fmt.Sprintf("/Items/%s", jf.SanitizeID(itemID))

	itemName := jf.GetString(item, "Name")
	itemType := jf.GetString(item, "Type")
	itemYear := jf.GetInt(item, "ProductionYear")
	itemRunTimeTicks := jf.GetInt64(item, "RunTimeTicks")
	if wantType != "" && itemType != "" && !strings.EqualFold(itemType, wantType) {
		return jf.ErrResult("Item '%s' (%s) has type %s, which does not match type=%s.", itemName, itemID, itemType, wantType), nil, nil
	}

	totalEpisodes := 0
	if itemType == "Series" {
		epParams := url.Values{
			"UserId":           {userID},
			"ParentId":         {itemID},
			"IncludeItemTypes": {"Episode"},
			"Recursive":        {"true"},
			"Limit":            {"0"},
			"IsMissing":        {"false"},
		}
		var epResult map[string]any
		if err := client.Get(ctx, "/Items", epParams, &epResult); err == nil {
			totalEpisodes = jf.GetInt(epResult, "TotalRecordCount")
		} else {
			notes = append(notes, fmt.Sprintf("Could not count episodes for series '%s' (%v), so total_episodes is omitted.", itemName, err))
		}
	}

	var activityUsers map[string]bool
	var activityCapped bool
	var activityErr error
	if itemType != "Series" {
		activityUsers, activityCapped, activityErr = jf.PlaybackActivityUsersForItem(ctx, client, itemID)
	}

	userResults := make([]jf.PlayedStatusUser, 0, len(users))
	var unread []string
	var callerName string
	normCallerID := jf.NormalizeID(userID)
	for _, u := range users {
		if err := ctx.Err(); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
		if policy := jf.ToMap(u["Policy"]); policy != nil && jf.GetBool(policy, "IsDisabled") {
			continue
		}
		uid := jf.GetString(u, "Id")
		name := jf.GetString(u, "Name")

		var userItem map[string]any
		if err := client.Get(ctx, itemEndpoint, url.Values{"UserId": {uid}}, &userItem); err != nil {
			if ctx.Err() == nil && jf.HasHTTPStatus(err, http.StatusForbidden, http.StatusNotFound) {
				unread = append(unread, name)
				continue
			}
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}

		userRunTime := jf.GetInt64(userItem, "RunTimeTicks")
		if userRunTime <= 0 {
			userRunTime = itemRunTimeTicks
		}
		isCaller := normCallerID != "" && jf.NormalizeID(uid) == normCallerID
		if isCaller && name != "" {
			callerName = name
		}
		entry := jf.PlayedStatusUser{Name: name, IsCaller: isCaller}
		if itemType != "Series" && activityErr == nil {
			actual := activityUsers[jf.NormalizeID(uid)]
			entry.ActualPlayback = &actual
		}
		if ud := jf.ToMap(userItem["UserData"]); ud != nil {
			entry.Played = jf.GetBool(ud, "Played")
			entry.Progress = formatResumeProgress(ud, userRunTime, entry.Played)
			if pc := jf.GetInt(ud, "PlayCount"); pc > 0 {
				entry.PlayCount = pc
			}
			if lp := jf.GetString(ud, "LastPlayedDate"); lp != "" {
				entry.LastPlayed = jf.LocalDateTime(lp)
			}
			epTotal := totalEpisodes
			if userTotal := jf.GetInt(userItem, "RecursiveItemCount"); userTotal > 0 {
				epTotal = userTotal
			}
			if itemType == "Series" && epTotal > 0 {
				if rawUnplayed, hasUnplayed := ud["UnplayedItemCount"]; hasUnplayed && rawUnplayed != nil {
					unplayed := jf.GetNum[int](ud, "UnplayedItemCount")
					played := max(0, min(epTotal, epTotal-unplayed))
					entry.EpisodesPlayed = &played
					entry.TotalEpisodes = epTotal
				} else if entry.Played {
					played := epTotal
					entry.EpisodesPlayed = &played
					entry.TotalEpisodes = epTotal
				}
			}
		}
		userResults = append(userResults, entry)
	}
	notes = append(notes, unreadUsersNote(unread)...)
	if itemType != "Series" && activityErr == nil && activityCapped {
		notes = append(notes, fmt.Sprintf("actual_playback checked the %d most recent activity-log entries; older playback events may appear false.", jf.ActivityLogLookback))
	}

	summary := &jf.PlayedStatusItem{
		ID:            itemID,
		Name:          itemName,
		Type:          itemType,
		Year:          itemYear,
		TotalEpisodes: totalEpisodes,
	}
	actionScope := ""
	if solePartialMatch {
		summary.RequestedTitle = rawRequested
		summary.MatchType = "sole_partial_match"
		if itemYear > 0 {
			actionScope = fmt.Sprintf("exact title '%s' is not in the library (watch state of '%s' itself is unknown); showing sole partial match '%s' (%d) across %d enabled household %s (state that exact '%s' was not found)", rawRequested, rawRequested, itemName, itemYear, len(userResults), plural(len(userResults), "user", "users"), rawRequested)
		} else {
			actionScope = fmt.Sprintf("exact title '%s' is not in the library (watch state of '%s' itself is unknown); showing sole partial match '%s' across %d enabled household %s (state that exact '%s' was not found)", rawRequested, rawRequested, itemName, len(userResults), plural(len(userResults), "user", "users"), rawRequested)
		}
	} else if len(userResults) > 0 {
		actionScope = fmt.Sprintf("item '%s' across %d enabled household %s", itemName, len(userResults), plural(len(userResults), "user", "users"))
	}
	if callerName != "" && actionScope != "" {
		actionScope += fmt.Sprintf(" (connected user: '%s')", callerName)
	}

	return nil, &jf.PlaybackStatsOutput{
		ActionScope: actionScope,
		ItemSummary: summary,
		Users:       &userResults,
		Notes:       notes,
	}, nil
}

func resolveStatsTargetUser(ctx context.Context, client jf.Client, raw string, enabled func(string, *mcp.ToolAnnotations) bool) (string, string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(raw)
	if trimmed != "" {
		uid, uname, err := jf.ResolveUserWithName(ctx, client, trimmed)
		if err != nil {
			return "", "", resolveUserErrResult(err, enabled)
		}
		return uid, uname, nil
	}
	uid, err := client.GetUserID(ctx)
	if err != nil {
		return "", "", apiErr("resolve user", err)
	}
	var self map[string]any
	if err := client.Get(ctx, "/Users/"+jf.SanitizeID(uid), nil, &self); err == nil {
		return uid, jf.GetString(self, "Name"), nil
	}
	return uid, "", nil
}

func resolveStatsLibraryID(ctx context.Context, client jf.Client, userID, raw string, enabled func(string, *mcp.ToolAnnotations) bool) (string, *mcp.CallToolResult) {
	resolved, _, err := resolveLibraryOrParent(ctx, client, userID, raw)
	if err == nil {
		return resolved, nil
	}
	if jf.IsLibraryNotFoundError(err) {
		suffix := " parent_id selects a top-level library only (pass genres, is_4k, or is_hd on most_played/unwatched_by_all for genre or resolution filters)."
		if enabled != nil && enabled("jellyfin_browse", AnnotReadOnly) {
			suffix += " Use jellyfin_browse for broader catalog browsing."
		}
		return "", jf.ResolveErrResult(fmt.Errorf("%w.%s", err, suffix))
	}
	return "", jf.ResolveErrResult(err)
}

type resolvedPlayedStatusItem struct {
	item             map[string]any
	solePartialMatch bool
	notes            []string
}

func resolvePlayedStatusItem(ctx context.Context, client jf.Client, userID, rawItemID, wantType string, searchEnabled bool) (resolvedPlayedStatusItem, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(rawItemID)
	if jf.IsJellyfinID(trimmed) {
		var direct map[string]any
		directErr := client.Get(ctx, "/Items/"+jf.SanitizeID(trimmed), url.Values{"UserId": {userID}}, &direct)
		if directErr != nil {
			var apiErr *jf.APIError
			if ctx.Err() == nil && errors.As(directErr, &apiErr) && (apiErr.StatusCode == 400 || apiErr.StatusCode == 404) {
				if searchEnabled {
					return resolvedPlayedStatusItem{}, jf.ErrResult("No item has ID '%s'; pass a valid item title or use jellyfin_search to find item IDs.", trimmed)
				}
				return resolvedPlayedStatusItem{}, jf.ErrResult("No item has ID '%s'; pass a valid item title or item ID.", trimmed)
			}
			return resolvedPlayedStatusItem{}, jf.ErrResult("Jellyfin API error: %v", directErr)
		}
		return resolvedPlayedStatusItem{item: direct}, nil
	}
	if !strings.ContainsAny(trimmed, " \t()") {
		var direct map[string]any
		directErr := client.Get(ctx, "/Items/"+jf.SanitizeID(trimmed), url.Values{"UserId": {userID}}, &direct)
		directTypeMismatch := directErr == nil && len(direct) > 0 && wantType != "" && jf.GetString(direct, "Type") != "" && !strings.EqualFold(jf.GetString(direct, "Type"), wantType)
		if directErr == nil && len(direct) > 0 && !directTypeMismatch {
			return resolvedPlayedStatusItem{item: direct}, nil
		}
		if directErr != nil {
			var apiErr *jf.APIError
			if ctx.Err() != nil || !errors.As(directErr, &apiErr) || (apiErr.StatusCode != 400 && apiErr.StatusCode != 404) {
				return resolvedPlayedStatusItem{}, jf.ErrResult("Jellyfin API error: %v", directErr)
			}
		}
	}

	params := url.Values{
		"Recursive":  {"true"},
		"SearchTerm": {jf.StripTrailingYear(trimmed)},
		"Limit":      {"100"},
	}
	if wantType != "" {
		params.Set("IncludeItemTypes", wantType)
	} else {
		params.Set("ExcludeItemTypes", excludedPlayedStatusTypes)
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil {
		return resolvedPlayedStatusItem{}, jf.ErrResult("Jellyfin API error: %v", err)
	}

	var filtered []map[string]any
	for _, elem := range jf.ToSlice(resp["Items"]) {
		m := jf.ToMap(elem)
		if m == nil {
			continue
		}
		typ := jf.GetString(m, "Type")
		if wantType != "" {
			if typ != "" && !strings.EqualFold(typ, wantType) {
				continue
			}
		} else {
			switch typ {
			case "Folder", "CollectionFolder", "AggregateFolder", "UserRootFolder", "UserView",
				"BoxSet", "Playlist", "Person", "MusicArtist", "Studio", "Genre", "Photo", "PhotoAlbum":
				continue
			}
		}
		filtered = append(filtered, m)
	}

	var exactIDs, exactLabels []string
	var foldIDs, foldLabels []string
	var yearExactIDs, yearExactLabels []string
	var yearFoldIDs, yearFoldLabels []string
	var available []string
	byID := make(map[string]map[string]any, len(filtered))

	for _, m := range filtered {
		id := jf.GetString(m, "Id")
		name := jf.GetString(m, "Name")
		if name == "" {
			continue
		}
		year := jf.GetInt(m, "ProductionYear")
		availLabel := name
		if year > 0 {
			availLabel = fmt.Sprintf("%s (%d)", name, year)
		}
		typeDesc := jf.GetString(m, "Type")
		if typeDesc == "Episode" {
			if series := jf.GetString(m, "SeriesName"); series != "" {
				typeDesc = fmt.Sprintf("Episode of %s", series)
			}
		}
		var disambigParts []string
		if typeDesc != "" {
			disambigParts = append(disambigParts, typeDesc)
		}
		if year > 0 {
			disambigParts = append(disambigParts, fmt.Sprintf("%d", year))
		}
		disambigParts = append(disambigParts, fmt.Sprintf("id=%s", id))
		disambigLabel := fmt.Sprintf("%s (%s)", name, strings.Join(disambigParts, ", "))
		available = append(available, availLabel)
		if id == "" {
			continue
		}
		byID[id] = m
		if name == trimmed {
			exactIDs = append(exactIDs, id)
			exactLabels = append(exactLabels, disambigLabel)
		}
		if strings.EqualFold(name, trimmed) {
			foldIDs = append(foldIDs, id)
			foldLabels = append(foldLabels, disambigLabel)
		}
		if year > 0 {
			if availLabel == trimmed {
				yearExactIDs = append(yearExactIDs, id)
				yearExactLabels = append(yearExactLabels, disambigLabel)
			}
			if strings.EqualFold(availLabel, trimmed) {
				yearFoldIDs = append(yearFoldIDs, id)
				yearFoldLabels = append(yearFoldLabels, disambigLabel)
			}
		}
	}

	ambigHint := "pass one of the listed titles (with year) or item IDs"
	if wantType == "" {
		ambigHint = "pass type (such as Movie or Series) or pass one of the listed titles (with year) or item IDs"
	}
	if searchEnabled {
		ambigHint += ", or use jellyfin_search to find the exact item_id"
	}

	matchedID := ""
	switch {
	case len(exactIDs) == 1:
		matchedID = exactIDs[0]
	case len(exactIDs) > 1:
		return resolvedPlayedStatusItem{}, jf.ErrResult("Multiple items are named '%s' (%s); %s.", trimmed, strings.Join(exactLabels, ", "), ambigHint)
	case len(foldIDs) == 1:
		matchedID = foldIDs[0]
	case len(foldIDs) > 1:
		return resolvedPlayedStatusItem{}, jf.ErrResult("Item name '%s' matches multiple items (%s); %s.", trimmed, strings.Join(foldLabels, ", "), ambigHint)
	case len(yearExactIDs) == 1:
		matchedID = yearExactIDs[0]
	case len(yearExactIDs) > 1:
		return resolvedPlayedStatusItem{}, jf.ErrResult("Multiple items match '%s' (%s); %s.", trimmed, strings.Join(yearExactLabels, ", "), ambigHint)
	case len(yearFoldIDs) == 1:
		matchedID = yearFoldIDs[0]
	case len(yearFoldIDs) > 1:
		return resolvedPlayedStatusItem{}, jf.ErrResult("Item name '%s' matches multiple items (%s); %s.", trimmed, strings.Join(yearFoldLabels, ", "), ambigHint)
	}

	solePartial := false
	var notes []string
	if matchedID == "" && len(filtered) == 1 {
		sole := filtered[0]
		soleID := jf.GetString(sole, "Id")
		soleName := jf.GetString(sole, "Name")
		soleYear := jf.GetInt(sole, "ProductionYear")
		if soleID != "" && soleName != "" {
			matchedID = soleID
			solePartial = true
			if soleYear > 0 {
				notes = append(notes, fmt.Sprintf("No exact title match for '%s'; resolved sole partial match in the library: '%s' (%d).", trimmed, soleName, soleYear))
			} else {
				notes = append(notes, fmt.Sprintf("No exact title match for '%s'; resolved sole partial match in the library: '%s'.", trimmed, soleName))
			}
		}
	}

	if matchedID != "" {
		var fetched map[string]any
		if err := client.Get(ctx, "/Items/"+jf.SanitizeID(matchedID), url.Values{"UserId": {userID}}, &fetched); err != nil {
			return resolvedPlayedStatusItem{}, jf.ErrResult("Jellyfin API error: %v", err)
		}
		if len(fetched) > 0 {
			return resolvedPlayedStatusItem{item: fetched, solePartialMatch: solePartial, notes: notes}, nil
		}
		return resolvedPlayedStatusItem{item: byID[matchedID], solePartialMatch: solePartial, notes: notes}, nil
	}

	if len(available) > 0 {
		shownAvail := available
		availStr := strings.Join(shownAvail, ", ")
		if len(shownAvail) > 20 {
			availStr = fmt.Sprintf("%s, and %d more", strings.Join(shownAvail[:20], ", "), len(shownAvail)-20)
		}
		retryHint := "retry played_status with one of the available titles (including its year when needed)"
		if searchEnabled {
			retryHint += " or use jellyfin_search to find the exact item_id"
		}
		return resolvedPlayedStatusItem{}, jf.ErrResult("No item matches '%s' (available items: %s); %s.", trimmed, availStr, retryHint)
	}
	noMatchHint := "check the spelling or title in the library"
	if wantType != "" {
		noMatchHint = fmt.Sprintf("check the spelling or omit type=%s", wantType)
	}
	if searchEnabled {
		noMatchHint += ", or use jellyfin_search to browse matching items"
	}
	return resolvedPlayedStatusItem{}, jf.ErrResult("No item matches '%s'; %s.", trimmed, noMatchHint)
}

func formatResumeProgress(ud map[string]any, runTimeTicks int64, played bool) string {
	posTicks := jf.GetInt64(ud, "PlaybackPositionTicks")
	pct := jf.GetFloat(ud, "PlayedPercentage")
	if posTicks > 0 {
		posStr := jf.FormatTrackTicks(posTicks)
		if pct <= 0 && runTimeTicks > 0 {
			pct = float64(posTicks) * 100 / float64(runTimeTicks)
		}
		if pct > 0 {
			return fmt.Sprintf("%.0f%% (%s)", pct, posStr)
		}
		return posStr
	}
	if !played && pct > 0 {
		return fmt.Sprintf("%.0f%%", pct)
	}
	return ""
}

func extractPlaybackDevice(entryName, shortOverview, itemName, seriesName string) string {
	name := strings.TrimSpace(entryName)
	for _, marker := range []string{" has finished playing ", " played "} {
		idx := strings.Index(name, marker)
		if idx <= 0 {
			continue
		}
		rest := name[idx+len(marker):]
		if seriesName != "" && itemName != "" {
			prefix := seriesName + " - " + itemName + " on "
			if strings.HasPrefix(rest, prefix) {
				return strings.TrimSpace(rest[len(prefix):])
			}
		}
		if itemName != "" {
			prefix := itemName + " on "
			if strings.HasPrefix(rest, prefix) {
				return strings.TrimSpace(rest[len(prefix):])
			}
		}
		if onIdx := strings.LastIndex(rest, " on "); onIdx > 0 {
			return strings.TrimSpace(rest[onIdx+4:])
		}
	}
	short := strings.TrimSpace(shortOverview)
	lowerShort := strings.ToLower(short)
	if short != "" && !strings.Contains(lowerShort, "ip ") && !strings.HasPrefix(lowerShort, "ip:") && !strings.Contains(lowerShort, "address") {
		return short
	}
	return ""
}
