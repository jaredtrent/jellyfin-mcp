package tools

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

type validatedUserDataTarget struct {
	rawTargets    []string
	datePlayedISO string
	lastPlayedISO string
}

func parseUserDataTimestamp(fieldName, raw string) (string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if t, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	if t, err := time.ParseInLocation("2006-01-02T15:04:05", trimmed, time.Local); err == nil {
		return t.UTC().Format(time.RFC3339), nil
	}
	if t, err := time.ParseInLocation("2006-01-02", trimmed, time.Local); err == nil {
		// Noon in server local time keeps the calendar date intact across UTC conversion.
		noon := time.Date(t.Year(), t.Month(), t.Day(), 12, 0, 0, 0, time.Local)
		return noon.UTC().Format(time.RFC3339), nil
	}
	return "", jf.ErrResult("%s %q must be YYYY-MM-DD (such as 2026-11-28) or RFC 3339 (such as 2026-11-28T20:30:00Z). Nothing was changed.", fieldName, raw)
}

func validateUserDataInputs(args *jf.UserDataInput) (validatedUserDataTarget, *mcp.CallToolResult) {
	var out validatedUserDataTarget
	udActions := MultiActionCatalogs["jellyfin_user_data"]
	if !udActions.Has(args.Action) {
		return out, udActions.InvalidActionErr(args.Action)
	}

	confirmSupported := args.Action == "mark_unplayed" || args.Action == "set_user_data"
	if args.Confirm != nil && !confirmSupported {
		return out, jf.ErrResult("confirm is not supported for action '%s' (only mark_unplayed and set_user_data use confirm). Nothing was changed.", args.Action)
	}
	if args.Rating != nil && args.Action != "rate" && args.Action != "set_user_data" {
		return out, jf.ErrResult("rating is not supported for action '%s' (use action='rate' for a numeric rating alone, or action='set_user_data' to combine rating with played state). Nothing was changed.", args.Action)
	}
	if (args.Played != nil || args.PlayCount != nil || args.PositionTicks != nil || strings.TrimSpace(args.LastPlayedDate) != "") && args.Action != "set_user_data" {
		return out, jf.ErrResult("played, play_count, position_ticks, and last_played_date are only supported for action='set_user_data' (use set_user_data to combine played-state fields or rating in one update). Nothing was changed.")
	}
	if strings.TrimSpace(args.DatePlayed) != "" && args.Action != "mark_played" {
		return out, jf.ErrResult("date_played is only supported for action='mark_played' (use last_played_date on 'set_user_data'). Nothing was changed.")
	}
	if len(args.ItemIDs) > 0 && args.Action == "get_user_data" {
		return out, jf.ErrResult("item_ids is only supported on write actions; get_user_data reads one item_id per call.")
	}

	if args.Rating != nil && (*args.Rating < 0 || *args.Rating > 10) {
		return out, jf.ErrResult("rating must be between 0 and 10, got %g. Nothing was changed.", *args.Rating)
	}
	if args.PlayCount != nil && *args.PlayCount < 0 {
		return out, jf.ErrResult("play_count must be 0 or greater, got %d. Nothing was changed.", *args.PlayCount)
	}
	if args.PositionTicks != nil && *args.PositionTicks < 0 {
		return out, jf.ErrResult("position_ticks must be 0 or greater, got %d. Nothing was changed.", *args.PositionTicks)
	}

	datePlayedISO, errRes := parseUserDataTimestamp("date_played", args.DatePlayed)
	if errRes != nil {
		return out, errRes
	}
	lastPlayedISO, errRes := parseUserDataTimestamp("last_played_date", args.LastPlayedDate)
	if errRes != nil {
		return out, errRes
	}

	if args.Action == "rate" && args.Rating == nil {
		return out, jf.ErrResult("rating is required for 'rate' (0-10).")
	}
	if args.Action == "set_user_data" && args.Played == nil && args.PlayCount == nil && args.PositionTicks == nil && args.Rating == nil && lastPlayedISO == "" {
		return out, jf.ErrResult("Provide at least one field to update: played, play_count, position_ticks, rating, or last_played_date.")
	}

	seen := make(map[string]bool)
	addRaw := func(s string) {
		t := strings.TrimSpace(s)
		if t == "" {
			return
		}
		key := strings.ToLower(t)
		if keyKey := jf.NormalizeID(t); jf.IsJellyfinID(t) && keyKey != "" {
			key = keyKey
		}
		if !seen[key] {
			seen[key] = true
			out.rawTargets = append(out.rawTargets, t)
		}
	}
	addRaw(args.ItemID)
	for _, raw := range jf.SplitIDs(args.ItemIDs) {
		addRaw(raw)
	}
	if len(out.rawTargets) == 0 {
		return out, jf.ErrResult("item_id is required for %s.", args.Action)
	}
	if len(out.rawTargets) > 50 {
		return out, jf.ErrResult("%s supports at most 50 items per call (got %d).", args.Action, len(out.rawTargets))
	}
	out.datePlayedISO = datePlayedISO
	out.lastPlayedISO = lastPlayedISO
	return out, nil
}

func userDataLookupHint(enabled func(string, *mcp.ToolAnnotations) bool) string {
	if enabled != nil && enabled("jellyfin_search", AnnotReadOnly) {
		return "Pass a 32-character Jellyfin item GUID from jellyfin_search or jellyfin_browse, or an exact item title."
	}
	return "Pass a 32-character Jellyfin item GUID (from jellyfin_search on the find-media connection) or the exact library title."
}

func resolveUserDataTargetID(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, userID, raw string) (string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(raw)
	if jf.IsJellyfinID(trimmed) {
		return trimmed, nil
	}
	baseTitle, wantYear := jf.SplitTrailingYear(trimmed)
	params := url.Values{
		"Recursive":  {"true"},
		"SearchTerm": {baseTitle},
		"Limit":      {"100"},
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return "", jf.ErrResultWithHint(userDataLookupHint(enabled), "Item %q was not found.", trimmed)
		}
		return "", jf.ErrResult("Jellyfin API error resolving %q: %v", trimmed, err)
	}
	if resp == nil || resp["Items"] == nil {
		return trimmed, nil
	}
	var exactMatches, foldMatches []map[string]any
	for _, elem := range jf.ToSlice(resp["Items"]) {
		m := jf.ToMap(elem)
		if m == nil {
			continue
		}
		typ := jf.GetString(m, "Type")
		switch typ {
		case "Folder", "CollectionFolder", "AggregateFolder", "UserRootFolder", "UserView", "Genre", "Studio":
			continue
		}
		name := strings.TrimSpace(jf.GetString(m, "Name"))
		if name == "" {
			continue
		}
		if wantYear > 0 && jf.GetInt(m, "ProductionYear") != wantYear {
			continue
		}
		libBase := jf.StripTrailingYear(name)
		if name == baseTitle || name == trimmed || libBase == baseTitle {
			exactMatches = append(exactMatches, m)
		}
		if strings.EqualFold(name, baseTitle) || strings.EqualFold(name, trimmed) || strings.EqualFold(libBase, baseTitle) {
			foldMatches = append(foldMatches, m)
		}
	}
	candidates := exactMatches
	if len(candidates) == 0 {
		candidates = foldMatches
	}
	if len(candidates) == 1 {
		if id := strings.TrimSpace(jf.GetString(candidates[0], "Id")); id != "" {
			return id, nil
		}
	}
	if len(candidates) > 1 {
		labels := make([]string, 0, min(len(candidates), 8))
		for i, c := range candidates {
			if i >= 8 {
				break
			}
			lbl := fmt.Sprintf("'%s' (%s", jf.GetString(c, "Name"), jf.GetString(c, "Type"))
			if yr := jf.GetInt(c, "ProductionYear"); yr > 0 {
				lbl += fmt.Sprintf(", %d", yr)
			}
			lbl += fmt.Sprintf(", id=%s)", jf.GetString(c, "Id"))
			labels = append(labels, lbl)
		}
		return "", jf.ErrResult("Title %q matches %d items (%s); pass the specific 32-character item_id.", trimmed, len(candidates), strings.Join(labels, "; "))
	}
	if !strings.ContainsAny(trimmed, " \t\r\n") {
		var direct map[string]any
		if dErr := client.Get(ctx, "/Items/"+jf.SanitizeID(trimmed), nil, &direct); dErr == nil {
			return trimmed, nil
		}
	}
	return "", jf.ErrResultWithHint(userDataLookupHint(enabled), "No library item matched title %q.", trimmed)
}

func resolveUserDataTargets(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, userID string, rawTargets []string) ([]string, *mcp.CallToolResult) {
	resolved := make([]string, 0, len(rawTargets))
	seen := make(map[string]bool, len(rawTargets))
	for _, raw := range rawTargets {
		id, errRes := resolveUserDataTargetID(ctx, client, enabled, userID, raw)
		if errRes != nil {
			return nil, errRes
		}
		key := jf.NormalizeID(id)
		if key == "" {
			key = strings.ToLower(id)
		}
		if !seen[key] {
			seen[key] = true
			resolved = append(resolved, id)
		}
	}
	return resolved, nil
}

func userDataWriteAPIErr(actionVerb, rawID, targetUserLabel string, enabled func(string, *mcp.ToolAnnotations) bool, err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusForbidden:
			return jf.ErrResult("Failed to %s for user '%s': HTTP 403 Forbidden (modifying another user's item state requires an administrator Jellyfin token).", actionVerb, targetUserLabel)
		case http.StatusBadRequest, http.StatusNotFound:
			return jf.ErrResultWithHint(userDataLookupHint(enabled), "Failed to %s: item %q was not found (%v).", actionVerb, rawID, err)
		}
	}
	return jf.WriteErrResult("Failed to "+actionVerb, err, "Check item state with action='get_user_data' before retrying.")
}

type userDataItemSnapshot struct {
	id                 string
	name               string
	typ                string
	runTimeTicks       int64
	recursiveItemCount int
	childCount         int
	userData           map[string]any
}

func isContainerItemType(typ string) bool {
	switch strings.ToLower(strings.TrimSpace(typ)) {
	case "series", "season", "boxset", "musicalbum", "folder", "playlist":
		return true
	default:
		return false
	}
}

func containerChildLabel(snap userDataItemSnapshot) string {
	cnt := snap.recursiveItemCount
	if cnt <= 0 {
		cnt = snap.childCount
	}
	if cnt <= 0 {
		return ""
	}
	unit := "child items"
	switch strings.ToLower(snap.typ) {
	case "series", "season":
		unit = plural(cnt, "episode", "episodes")
	case "musicalbum":
		unit = plural(cnt, "track", "tracks")
	}
	return fmt.Sprintf("%d %s", cnt, unit)
}

func fetchUserDataItemSnapshot(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, itemID, userID string) (userDataItemSnapshot, *mcp.CallToolResult) {
	snap := userDataItemSnapshot{id: itemID}
	params := url.Values{"Fields": {"RecursiveItemCount,ChildCount"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var item map[string]any
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), params, &item); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound {
				return snap, jf.ErrResultWithHint(userDataLookupHint(enabled), "Item %q was not found: %v", itemID, err)
			}
			if apiErr.StatusCode == http.StatusForbidden {
				return snap, jf.ErrResult("Jellyfin API error: HTTP 403 Forbidden accessing item %q for user %q.", itemID, userID)
			}
		}
		return snap, jf.ErrResult("Jellyfin API error: %v", err)
	}
	if len(item) > 0 {
		snap.name = jf.GetString(item, "Name")
		snap.typ = jf.GetString(item, "Type")
		snap.runTimeTicks = jf.GetInt64(item, "RunTimeTicks")
		snap.recursiveItemCount = jf.GetInt(item, "RecursiveItemCount")
		snap.childCount = jf.GetInt(item, "ChildCount")
		if ud := jf.ToMap(item["UserData"]); len(ud) > 0 {
			snap.userData = ud
		}
	}
	if len(snap.userData) == 0 {
		var ud map[string]any
		if err := client.Get(ctx, fmt.Sprintf("/UserItems/%s/UserData", jf.SanitizeID(itemID)), url.Values{"UserId": {userID}}, &ud); err == nil && len(ud) > 0 {
			snap.userData = ud
		}
	}
	return snap, nil
}

func formatPriorRating(ud map[string]any) string {
	if len(ud) == 0 {
		return ""
	}
	if raw, ok := ud["Rating"]; ok && raw != nil {
		return fmt.Sprintf("%g", jf.GetFloat(ud, "Rating"))
	}
	return "unrated"
}

func formatUserScopeSuffix(explicitUserID, resolvedLabel, resolvedID string) string {
	if strings.TrimSpace(explicitUserID) == "" && (resolvedLabel == "" || resolvedLabel == resolvedID) {
		return ""
	}
	if resolvedLabel != "" {
		return fmt.Sprintf(" for user '%s'", resolvedLabel)
	}
	return fmt.Sprintf(" for user '%s'", resolvedID)
}

func RegisterUserTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if ok, ro, annot := toolMode(enabled, "jellyfin_user_data", AnnotDestructive, AnnotReadOnly); ok {
		udActions := MultiActionCatalogs["jellyfin_user_data"]
		schema := jf.WithEnums[jf.UserDataInput](map[string][]any{
			"action": udActions.AllEnum(),
		})
		jf.WithPropBounds(schema, "rating", jf.Ptr(0.0), jf.Ptr(10.0))
		for _, nonNeg := range []string{"play_count", "position_ticks"} {
			jf.WithPropBounds(schema, nonNeg, jf.Ptr(0.0), nil)
		}
		desc := "Read or update per-user item state (all actions accept user_id, omitting it for the connected user; item_id and item_ids accept 32-hex GUIDs or exact library titles; describe ungated writes and get explicit user agreement before calling favorite/unfavorite, like/dislike/rate/clear_rating, or mark_played): get_user_data (item_name, type, played, play_count, position, last_played, favorite, rating, likes, and unplayed_item_count for remaining unwatched episodes on Series/Seasons), favorite/unfavorite (movies, series, episodes, albums, tracks, people, and artists), like/dislike/rate/clear_rating (likes and 0-10 rating share one stored field: like sets rating=10 and likes=true, dislike sets rating=1 and likes=false, rate stores the exact 0-10 number and derives likes without marking a dislike, and clear_rating clears both), mark_played (optional date_played; cascades across all child episodes or tracks on a Series, Season, Album, or BoxSet), mark_unplayed (gated, refused under --disable-destructive; resets played, play_count, and position across all children on containers), or set_user_data (gated partial update of played, play_count, position_ticks, rating, or last_played_date). On ambiguous 'save for later' or watchlist phrasing, ask whether the user wants favorite or a playlist before writing."
		if ro {
			schema = jf.WithEnumsFiltered[jf.UserDataInput](map[string][]any{"action": udActions.ReadOnlyEnum()}, []string{"action", "item_id", "user_id"})
			desc = "Read per-user item state (item_name, type, played status, play count, 0-10 rating and derived likes flag, favorite flag, saved resume position, last_played, and container unplayed_item_count; accepts user_id for any user and 32-hex GUID or exact title in item_id). Marking favorites, ratings, or played state requires the my-media toolset."
		}
		mcp.AddTool(server, &mcp.Tool{
			Name:        "jellyfin_user_data",
			Title:       "User Interactions",
			InputSchema: schema,
			Description: desc,
			Annotations: annot,
		}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.UserDataInput) (*mcp.CallToolResult, any, error) {
			return dispatchUserDataAction(ctx, req, client, enabled, ro, args), nil, nil
		})
	}

	registerPlaylistsTool(server, client, enabled)
}

func dispatchUserDataAction(
	ctx context.Context,
	req *mcp.CallToolRequest,
	client jf.Client,
	enabled func(string, *mcp.ToolAnnotations) bool,
	ro bool,
	args jf.UserDataInput,
) *mcp.CallToolResult {
	udActions := MultiActionCatalogs["jellyfin_user_data"]
	if ro {
		if res := udActions.RequireReadOnly(args.Action); res != nil {
			return res
		}
	}

	switch args.Action {
	case "mark_unplayed":
		return handleUserDataMarkUnplayed(ctx, req, client, enabled, args)
	case "set_user_data":
		return handleUserDataSet(ctx, req, client, enabled, args)
	case "favorite", "unfavorite":
		return handleUserDataFavorite(ctx, client, enabled, args)
	case "like", "dislike", "clear_rating":
		return handleUserDataRatingFlag(ctx, client, enabled, args)
	case "mark_played":
		return handleUserDataMarkPlayed(ctx, client, enabled, args)
	case "rate":
		return handleUserDataRate(ctx, client, enabled, args)
	case "get_user_data":
		return handleUserDataGet(ctx, client, enabled, args)
	default:
		return udActions.InvalidActionErr(args.Action)
	}
}

func handleUserDataMarkUnplayed(
	ctx context.Context,
	req *mcp.CallToolRequest,
	client jf.Client,
	enabled func(string, *mcp.ToolAnnotations) bool,
	args jf.UserDataInput,
) *mcp.CallToolResult {
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res
	}
	v, errRes := validateUserDataInputs(&args)
	if errRes != nil {
		return errRes
	}
	targetUser, targetUserLabel, uErr := jf.EffectiveUserWithName(ctx, client, args.UserID)
	if uErr != nil {
		return resolveUserErrResult(uErr, enabled)
	}
	if targetUserLabel == "" || targetUserLabel == targetUser {
		if lookedUp := userName(ctx, client, targetUser); lookedUp != "" {
			targetUserLabel = lookedUp
		}
	}
	ids, errRes := resolveUserDataTargets(ctx, client, enabled, targetUser, v.rawTargets)
	if errRes != nil {
		return errRes
	}
	snaps := make([]userDataItemSnapshot, 0, len(ids))
	for _, id := range ids {
		snap, sErr := fetchUserDataItemSnapshot(ctx, client, enabled, id, targetUser)
		if sErr != nil {
			return sErr
		}
		snaps = append(snaps, snap)
	}
	var previewParts []string
	for _, snap := range snaps {
		lbl := snap.name
		if lbl == "" {
			lbl = snap.id
		}
		var details []string
		if snap.typ != "" {
			details = append(details, snap.typ)
		}
		if childStr := containerChildLabel(snap); childStr != "" {
			details = append(details, childStr)
		}
		if len(snap.userData) > 0 {
			if isContainerItemType(snap.typ) {
				details = append(details, fmt.Sprintf("played=%t", jf.GetBool(snap.userData, "Played")))
			} else {
				details = append(details, fmt.Sprintf("played=%t, play_count=%d, position=%s",
					jf.GetBool(snap.userData, "Played"),
					jf.GetInt(snap.userData, "PlayCount"),
					jf.FormatClockTicksPadded(jf.GetInt64(snap.userData, "PlaybackPositionTicks"))))
			}
		}
		if len(details) > 0 {
			previewParts = append(previewParts, fmt.Sprintf("'%s' (%s)", lbl, strings.Join(details, ", ")))
		} else {
			previewParts = append(previewParts, fmt.Sprintf("'%s'", lbl))
		}
	}
	uDisplay := targetUserLabel
	if uDisplay == "" {
		uDisplay = targetUser
	}
	cascadeWarn := "This resets played status, play count, and saved resume position."
	for _, snap := range snaps {
		if isContainerItemType(snap.typ) {
			if childStr := containerChildLabel(snap); childStr != "" {
				cascadeWarn = fmt.Sprintf("This resets played status, play count, and saved resume position across all %s.", childStr)
			} else {
				cascadeWarn = "This resets played status, play count, and saved resume position across all child items."
			}
			break
		}
	}
	warning := fmt.Sprintf("Mark %s as unplayed for user '%s'? %s", strings.Join(previewParts, ", "), uDisplay, cascadeWarn)
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}
	var results []string
	for _, snap := range snaps {
		params := url.Values{"UserId": {targetUser}}
		if err := client.Del(ctx, fmt.Sprintf("/UserPlayedItems/%s", jf.SanitizeID(snap.id)), params); err != nil {
			return userDataWriteAPIErr("mark as unplayed", snap.id, uDisplay, enabled, err)
		}
		var afterUD map[string]any
		_ = client.Get(ctx, fmt.Sprintf("/UserItems/%s/UserData", jf.SanitizeID(snap.id)), url.Values{"UserId": {targetUser}}, &afterUD)
		if snap.name == "" && len(snap.userData) == 0 && len(afterUD) == 0 && strings.TrimSpace(args.UserID) == "" && len(snaps) == 1 {
			return jf.TextResult("Item marked as unplayed.")
		}
		lbl := snap.name
		if lbl == "" {
			lbl = snap.id
		}
		if isContainerItemType(snap.typ) {
			resetSummary := "marked unplayed"
			if childStr := containerChildLabel(snap); childStr != "" {
				resetSummary += fmt.Sprintf(", affecting %s", childStr)
			}
			if unp := jf.GetIntPtr(afterUD, "UnplayedItemCount"); unp != nil {
				resetSummary += fmt.Sprintf(" (unplayed_item_count=%d)", *unp)
			}
			results = append(results, fmt.Sprintf("'%s'%s: %s", lbl, formatUserScopeSuffix(args.UserID, targetUserLabel, targetUser), resetSummary))
		} else {
			priorCount := jf.GetInt(snap.userData, "PlayCount")
			results = append(results, fmt.Sprintf("'%s'%s: marked unplayed (play_count %d -> 0, position -> 00:00:00)", lbl, formatUserScopeSuffix(args.UserID, targetUserLabel, targetUser), priorCount))
		}
	}
	return jf.TextResult(strings.Join(results, "\n") + ".")
}

func handleUserDataSet(
	ctx context.Context,
	req *mcp.CallToolRequest,
	client jf.Client,
	enabled func(string, *mcp.ToolAnnotations) bool,
	args jf.UserDataInput,
) *mcp.CallToolResult {
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res
	}
	v, errRes := validateUserDataInputs(&args)
	if errRes != nil {
		return errRes
	}
	targetUser, targetUserLabel, uErr := jf.EffectiveUserWithName(ctx, client, args.UserID)
	if uErr != nil {
		return resolveUserErrResult(uErr, enabled)
	}
	if targetUserLabel == "" || targetUserLabel == targetUser {
		if lookedUp := userName(ctx, client, targetUser); lookedUp != "" {
			targetUserLabel = lookedUp
		}
	}
	ids, errRes := resolveUserDataTargets(ctx, client, enabled, targetUser, v.rawTargets)
	if errRes != nil {
		return errRes
	}
	body := make(map[string]any)
	var fields []string
	if args.Played != nil {
		body["Played"] = *args.Played
		fields = append(fields, fmt.Sprintf("played=%v", *args.Played))
	}
	if args.PlayCount != nil {
		body["PlayCount"] = *args.PlayCount
		fields = append(fields, fmt.Sprintf("play_count=%d", *args.PlayCount))
	}
	if args.PositionTicks != nil {
		body["PlaybackPositionTicks"] = *args.PositionTicks
		fields = append(fields, fmt.Sprintf("position=%s", jf.FormatClockTicksPadded(*args.PositionTicks)))
	}
	if args.Rating != nil {
		body["Rating"] = *args.Rating
		fields = append(fields, fmt.Sprintf("rating=%g", *args.Rating))
	}
	if v.lastPlayedISO != "" {
		body["LastPlayedDate"] = v.lastPlayedISO
		fields = append(fields, fmt.Sprintf("last_played_date=%s", strings.TrimSpace(args.LastPlayedDate)))
	}

	snaps := make([]userDataItemSnapshot, 0, len(ids))
	needPreflight := jf.ConfirmationNeededIn(ctx, req, args.Confirm) || args.PositionTicks != nil
	if needPreflight {
		for _, id := range ids {
			snap, sErr := fetchUserDataItemSnapshot(ctx, client, enabled, id, targetUser)
			if sErr != nil {
				return sErr
			}
			if args.PositionTicks != nil && snap.runTimeTicks > 0 && *args.PositionTicks > snap.runTimeTicks {
				lbl := snap.name
				if lbl == "" {
					lbl = snap.id
				}
				return jf.ErrResult("position_ticks (%s, %d ticks) exceeds '%s' runtime (%s, %d ticks). Nothing was changed.", jf.FormatClockTicksPadded(*args.PositionTicks), *args.PositionTicks, lbl, jf.FormatClockTicksPadded(snap.runTimeTicks), snap.runTimeTicks)
			}
			snaps = append(snaps, snap)
		}
	} else {
		for _, id := range ids {
			snaps = append(snaps, userDataItemSnapshot{id: id})
		}
	}

	var warning string
	if jf.ConfirmationNeededIn(ctx, req, args.Confirm) {
		uName := targetUserLabel
		if uName == "" {
			uName = userName(ctx, client, targetUser)
		}
		if len(snaps) == 1 {
			itemLabel := snaps[0].name
			if itemLabel == "" {
				itemLabel = snaps[0].id
			}
			priorClause := ""
			if len(snaps[0].userData) > 0 {
				priorClause = fmt.Sprintf(" Current state: played=%t, play_count=%d, position=%s, rating=%s.",
					jf.GetBool(snaps[0].userData, "Played"),
					jf.GetInt(snaps[0].userData, "PlayCount"),
					jf.FormatClockTicksPadded(jf.GetInt64(snaps[0].userData, "PlaybackPositionTicks")),
					formatPriorRating(snaps[0].userData))
			}
			if childStr := containerChildLabel(snaps[0]); childStr != "" {
				priorClause += fmt.Sprintf(" Container scope: %s.", childStr)
			}
			warning = fmt.Sprintf("Update play state of '%s' for user '%s' (%s)?%s Other play state fields stay unchanged.", itemLabel, uName, strings.Join(fields, ", "), priorClause)
		} else {
			var labels []string
			for _, s := range snaps {
				if s.name != "" {
					labels = append(labels, fmt.Sprintf("'%s'", s.name))
				} else {
					labels = append(labels, fmt.Sprintf("'%s'", s.id))
				}
			}
			warning = fmt.Sprintf("Update play state of %d items (%s) for user '%s' (%s)? Other play state fields stay unchanged.", len(snaps), strings.Join(labels, ", "), uName, strings.Join(fields, ", "))
		}
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, warning); result != nil {
		return result
	}

	var summaries []string
	for _, snap := range snaps {
		endpoint := fmt.Sprintf("/UserItems/%s/UserData", jf.SanitizeID(snap.id))
		params := url.Values{"UserId": {targetUser}}
		var afterUD map[string]any
		if err := client.Post(ctx, endpoint, params, body, &afterUD); err != nil {
			return userDataWriteAPIErr("set user data", snap.id, targetUserLabel, enabled, err)
		}
		if snap.name == "" && len(afterUD) == 0 && strings.TrimSpace(args.UserID) == "" && len(snaps) == 1 {
			return jf.TextResult("User data updated.")
		}
		lbl := snap.name
		if lbl == "" {
			lbl = snap.id
		}
		extra := ""
		if unp := jf.GetIntPtr(afterUD, "UnplayedItemCount"); unp != nil {
			extra = fmt.Sprintf(" (unplayed_item_count=%d)", *unp)
		}
		summaries = append(summaries, fmt.Sprintf("'%s'%s: updated (%s)%s", lbl, formatUserScopeSuffix(args.UserID, targetUserLabel, targetUser), strings.Join(fields, ", "), extra))
	}
	return jf.TextResult("User data updated: " + strings.Join(summaries, "; ") + ".")
}

type userDataEndpointSpec struct {
	pathFmt    string
	isDelete   bool
	params     url.Values
	legacyMsg  string
	errorVerb  string
	readsPrior bool
}

var userDataEndpointSpecs = map[string]userDataEndpointSpec{
	"favorite":     {"/UserFavoriteItems/%s", false, nil, "Item added to favorites.", "add favorite", false},
	"unfavorite":   {"/UserFavoriteItems/%s", true, nil, "Item removed from favorites.", "remove favorite", false},
	"like":         {"/UserItems/%s/Rating", false, url.Values{"likes": {"true"}}, "Item rated: liked.", "set rating", true},
	"dislike":      {"/UserItems/%s/Rating", false, url.Values{"likes": {"false"}}, "Item rated: disliked.", "set rating", true},
	"clear_rating": {"/UserItems/%s/Rating", true, nil, "Rating cleared.", "clear rating", true},
	"mark_played":  {"/UserPlayedItems/%s", false, nil, "Item marked as played.", "mark as played", false},
}

func handleUserDataFavorite(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.UserDataInput) *mcp.CallToolResult {
	return applyUserDataEndpointWrite(ctx, client, enabled, args)
}

func handleUserDataRatingFlag(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.UserDataInput) *mcp.CallToolResult {
	return applyUserDataEndpointWrite(ctx, client, enabled, args)
}

func handleUserDataMarkPlayed(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.UserDataInput) *mcp.CallToolResult {
	return applyUserDataEndpointWrite(ctx, client, enabled, args)
}

func applyUserDataEndpointWrite(
	ctx context.Context,
	client jf.Client,
	enabled func(string, *mcp.ToolAnnotations) bool,
	args jf.UserDataInput,
) *mcp.CallToolResult {
	v, errRes := validateUserDataInputs(&args)
	if errRes != nil {
		return errRes
	}
	targetUser, targetUserLabel, uErr := jf.EffectiveUserWithName(ctx, client, args.UserID)
	if uErr != nil {
		return resolveUserErrResult(uErr, enabled)
	}
	ids, errRes := resolveUserDataTargets(ctx, client, enabled, targetUser, v.rawTargets)
	if errRes != nil {
		return errRes
	}

	spec := userDataEndpointSpecs[args.Action]
	scopeSuffix := formatUserScopeSuffix(args.UserID, targetUserLabel, targetUser)

	var lines []string
	for _, id := range ids {
		var snap userDataItemSnapshot
		snap.id = id
		var itemMap map[string]any
		itemParams := url.Values{"Fields": {"RecursiveItemCount,ChildCount"}}
		if targetUser != "" {
			itemParams.Set("UserId", targetUser)
		}
		if getErr := client.Get(ctx, "/Items/"+jf.SanitizeID(id), itemParams, &itemMap); getErr == nil && len(itemMap) > 0 {
			snap.name = jf.GetString(itemMap, "Name")
			snap.typ = jf.GetString(itemMap, "Type")
			snap.recursiveItemCount = jf.GetInt(itemMap, "RecursiveItemCount")
			snap.childCount = jf.GetInt(itemMap, "ChildCount")
			snap.userData = jf.ToMap(itemMap["UserData"])
		}
		if spec.readsPrior && len(snap.userData) == 0 {
			var priorUD map[string]any
			if getErr := client.Get(ctx, fmt.Sprintf("/UserItems/%s/UserData", jf.SanitizeID(id)), url.Values{"UserId": {targetUser}}, &priorUD); getErr == nil && len(priorUD) > 0 {
				snap.userData = priorUD
			}
		}

		endpoint := fmt.Sprintf(spec.pathFmt, jf.SanitizeID(id))
		params := make(url.Values, len(spec.params)+2)
		maps.Copy(params, spec.params)
		params.Set("UserId", targetUser)
		if args.Action == "mark_played" && v.datePlayedISO != "" {
			params.Set("datePlayed", v.datePlayedISO)
		}

		var afterUD map[string]any
		var writeErr error
		if spec.isDelete {
			writeErr = client.Del(ctx, endpoint, params)
		} else {
			writeErr = client.Post(ctx, endpoint, params, nil, &afterUD)
		}
		if writeErr != nil {
			return userDataWriteAPIErr(spec.errorVerb, id, targetUserLabel, enabled, writeErr)
		}

		if snap.name == "" && len(snap.userData) == 0 && len(afterUD) == 0 && strings.TrimSpace(args.UserID) == "" && v.datePlayedISO == "" && len(ids) == 1 {
			return jf.TextResult(spec.legacyMsg)
		}
		lines = append(lines, formatUserDataWriteLine(args, v.datePlayedISO, snap, afterUD, scopeSuffix))
	}
	return jf.TextResult(strings.Join(lines, "\n") + ".")
}

func formatUserDataWriteLine(args jf.UserDataInput, datePlayedISO string, snap userDataItemSnapshot, afterUD map[string]any, scopeSuffix string) string {
	lbl := snap.name
	if lbl == "" {
		lbl = snap.id
	}
	priorRating := formatPriorRating(snap.userData)
	switch args.Action {
	case "favorite":
		return fmt.Sprintf("'%s'%s: added to favorites (favorite=true)", lbl, scopeSuffix)
	case "unfavorite":
		return fmt.Sprintf("'%s'%s: removed from favorites (favorite=false)", lbl, scopeSuffix)
	case "like":
		if priorRating != "" {
			return fmt.Sprintf("'%s'%s: liked (likes=true, rating %s -> 10)", lbl, scopeSuffix, priorRating)
		}
		return fmt.Sprintf("'%s'%s: liked (likes=true, rating set to 10)", lbl, scopeSuffix)
	case "dislike":
		if priorRating != "" {
			return fmt.Sprintf("'%s'%s: disliked (likes=false, rating %s -> 1; Jellyfin stores dislike as rating=1)", lbl, scopeSuffix, priorRating)
		}
		return fmt.Sprintf("'%s'%s: disliked (likes=false, rating set to 1; Jellyfin stores dislike as rating=1)", lbl, scopeSuffix)
	case "clear_rating":
		if priorRating != "" {
			return fmt.Sprintf("'%s'%s: cleared rating and like/dislike flag (rating %s -> null, likes -> null)", lbl, scopeSuffix, priorRating)
		}
		return fmt.Sprintf("'%s'%s: cleared rating and like/dislike flag (rating -> null, likes -> null)", lbl, scopeSuffix)
	default: // "mark_played"
		extra := ""
		if childStr := containerChildLabel(snap); childStr != "" {
			extra += fmt.Sprintf(", marking all %s played", childStr)
		}
		if datePlayedISO != "" {
			extra += fmt.Sprintf(" (date_played=%s)", strings.TrimSpace(args.DatePlayed))
		}
		if pc := jf.GetInt(afterUD, "PlayCount"); pc > 0 {
			extra += fmt.Sprintf(" (play_count=%d)", pc)
		}
		return fmt.Sprintf("'%s'%s: marked played%s", lbl, scopeSuffix, extra)
	}
}

func handleUserDataRate(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.UserDataInput) *mcp.CallToolResult {
	v, errRes := validateUserDataInputs(&args)
	if errRes != nil {
		return errRes
	}
	targetUser, targetUserLabel, uErr := jf.EffectiveUserWithName(ctx, client, args.UserID)
	if uErr != nil {
		return resolveUserErrResult(uErr, enabled)
	}
	ids, errRes := resolveUserDataTargets(ctx, client, enabled, targetUser, v.rawTargets)
	if errRes != nil {
		return errRes
	}
	scopeSuffix := formatUserScopeSuffix(args.UserID, targetUserLabel, targetUser)
	body := map[string]any{"Rating": *args.Rating}

	var lines []string
	for _, id := range ids {
		var itemMap map[string]any
		itemName := ""
		var priorUD map[string]any
		if err := client.Get(ctx, "/Items/"+jf.SanitizeID(id), url.Values{"UserId": {targetUser}}, &itemMap); err == nil && len(itemMap) > 0 {
			itemName = jf.GetString(itemMap, "Name")
			priorUD = jf.ToMap(itemMap["UserData"])
		}
		if len(priorUD) == 0 {
			_ = client.Get(ctx, fmt.Sprintf("/UserItems/%s/UserData", jf.SanitizeID(id)), url.Values{"UserId": {targetUser}}, &priorUD)
		}
		priorRating := formatPriorRating(priorUD)

		endpoint := fmt.Sprintf("/UserItems/%s/UserData", jf.SanitizeID(id))
		params := url.Values{"UserId": {targetUser}}
		var afterUD map[string]any
		if err := client.Post(ctx, endpoint, params, body, &afterUD); err != nil {
			return userDataWriteAPIErr("set rating", id, targetUserLabel, enabled, err)
		}
		likesNote := "likes is derived from the stored numeric rating, not a separate thumbs-down/dislike"
		if rawLikes, hasLikes := afterUD["Likes"]; hasLikes && rawLikes != nil {
			if b, ok := rawLikes.(bool); ok {
				likesNote = fmt.Sprintf("likes=%t, derived automatically from the stored numeric rating rather than a separate thumbs-down/dislike", b)
			}
		}
		lbl := itemName
		if lbl == "" {
			if len(afterUD) == 0 && len(priorUD) == 0 && strings.TrimSpace(args.UserID) == "" && len(ids) == 1 {
				return jf.TextResult(fmt.Sprintf("Rating set to %g (%s).", *args.Rating, likesNote))
			}
			lbl = id
		}
		if priorRating != "" {
			lines = append(lines, fmt.Sprintf("'%s'%s: rating %s -> %g (%s)", lbl, scopeSuffix, priorRating, *args.Rating, likesNote))
		} else {
			lines = append(lines, fmt.Sprintf("'%s'%s: rating set to %g (%s)", lbl, scopeSuffix, *args.Rating, likesNote))
		}
	}
	return jf.TextResult(strings.Join(lines, "\n") + ".")
}

func handleUserDataGet(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.UserDataInput) *mcp.CallToolResult {
	v, errRes := validateUserDataInputs(&args)
	if errRes != nil {
		return errRes
	}
	targetUser, targetUserLabel, uErr := jf.EffectiveUserWithName(ctx, client, args.UserID)
	if uErr != nil {
		return resolveUserErrResult(uErr, enabled)
	}
	ids, errRes := resolveUserDataTargets(ctx, client, enabled, targetUser, v.rawTargets)
	if errRes != nil {
		return errRes
	}
	resolvedID := ids[0]

	// Read /Items/{id} for item_name, type, and container counts.
	var itemInfo map[string]any
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(resolvedID), url.Values{"UserId": {targetUser}}, &itemInfo); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound {
				return jf.ErrResultWithHint(userDataLookupHint(enabled), "Item %q was not found: %v", resolvedID, err)
			}
			if apiErr.StatusCode == http.StatusForbidden {
				return jf.ErrResult("Jellyfin API error: HTTP 403 Forbidden reading item %q for user %q.", resolvedID, targetUserLabel)
			}
		}
	}

	endpoint := fmt.Sprintf("/UserItems/%s/UserData", jf.SanitizeID(resolvedID))
	params := url.Values{"UserId": {targetUser}}
	var data map[string]any
	if err := client.Get(ctx, endpoint, params, &data); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound {
				return jf.ErrResultWithHint(userDataLookupHint(enabled), "Item %q was not found: %v", resolvedID, err)
			}
			if apiErr.StatusCode == http.StatusForbidden {
				return jf.ErrResult("Jellyfin API error: HTTP 403 Forbidden reading user data for user '%s'.", targetUserLabel)
			}
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}

	var ratingVal any
	hasRating := false
	var ratingNum float64
	if rawRating, ok := data["Rating"]; ok && rawRating != nil {
		ratingNum = jf.GetNum[float64](data, "Rating")
		ratingVal = ratingNum
		hasRating = true
	}
	var likesVal any
	var likesBool *bool
	if rawLikes, ok := data["Likes"]; ok && rawLikes != nil {
		if b, ok := rawLikes.(bool); ok {
			likesVal = b
			likesBool = &b
		}
	}
	pos := jf.GetInt64(data, "PlaybackPositionTicks")
	var lastPlayedVal any
	if lp := jf.GetString(data, "LastPlayedDate"); lp != "" {
		lastPlayedVal = jf.LocalDateTime(lp)
	}

	itemName := jf.GetString(itemInfo, "Name")
	itemType := jf.GetString(itemInfo, "Type")
	result := map[string]any{
		"item_id":     resolvedID,
		"played":      jf.GetBool(data, "Played"),
		"favorite":    jf.GetBool(data, "IsFavorite"),
		"rating":      ratingVal,
		"likes":       likesVal,
		"last_played": lastPlayedVal,
	}
	if !isContainerItemType(itemType) {
		result["play_count"] = jf.GetInt(data, "PlayCount")
		result["position"] = jf.FormatClockTicksPadded(pos)
		result["position_ticks"] = pos
		result["position_seconds"] = pos / jf.TicksPerSecond
	}
	if itemName != "" {
		result["item_name"] = itemName
	}
	if itemType != "" {
		result["type"] = itemType
	}
	if targetUserLabel != "" && (targetUserLabel != targetUser || strings.TrimSpace(args.UserID) != "") {
		result["user"] = targetUserLabel
	}
	if pct := jf.GetFloat(data, "PlayedPercentage"); pct > 0 {
		result["played_percentage"] = pct
	}
	if unp := jf.GetIntPtr(data, "UnplayedItemCount"); unp != nil {
		result["unplayed_item_count"] = *unp
	} else if itemUD := jf.ToMap(itemInfo["UserData"]); itemUD != nil {
		if unp2 := jf.GetIntPtr(itemUD, "UnplayedItemCount"); unp2 != nil {
			result["unplayed_item_count"] = *unp2
		}
	}
	if hasRating && likesBool != nil && !*likesBool {
		if ratingNum == 1 {
			result["rating_note"] = "rating=1 with likes=false is also the value Jellyfin stores for action='dislike' (thumbs down)."
		} else {
			result["rating_note"] = "likes=false is derived automatically by Jellyfin from the stored numeric rating, not a separate dislike."
		}
	}
	header := "User data"
	if itemName != "" {
		if itemType != "" {
			header = fmt.Sprintf("User data for '%s' (%s)", itemName, itemType)
		} else {
			header = fmt.Sprintf("User data for '%s'", itemName)
		}
	}
	return jf.TextResult(fmt.Sprintf("%s:\n\n%s", header, jf.FormatJSON(result)))
}
