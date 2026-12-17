package tools

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

var unwatchedSortByMap = map[string]struct {
	apiField  string
	sortOrder string
	label     string
}{
	"datecreated":     {"DateCreated", "Descending", "newest-added first (DateCreated descending)"},
	"communityrating": {"CommunityRating", "Descending", "highest community_rating first (CommunityRating descending)"},
	"criticrating":    {"CriticRating", "Descending", "highest critic_rating first (CriticRating descending)"},
	"premieredate":    {"PremiereDate", "Descending", "newest premiere_date first (PremiereDate descending)"},
	"sortname":        {"SortName", "Ascending", "alphabetical by sort_name (SortName ascending)"},
}

type householdUsersScope struct {
	enabledIDs []string
	callerName string
	scopeLabel string
	notes      []string
}

func filterHouseholdUsersSubset(ctx context.Context, client jf.Client, fallbackUserID string, rawUserIDs []string, enabled func(string, *mcp.ToolAnnotations) bool) (householdUsersScope, *mcp.CallToolResult) {
	users, notes, err := fetchHouseholdUsers(ctx, client, fallbackUserID)
	if err != nil {
		return householdUsersScope{}, jf.ErrResult("Jellyfin API error: %v", err)
	}
	normFallback := jf.NormalizeID(fallbackUserID)
	callerName := ""
	for _, u := range users {
		uid := jf.GetString(u, "Id")
		if normFallback != "" && jf.NormalizeID(uid) == normFallback && callerName == "" {
			callerName = jf.GetString(u, "Name")
		}
	}
	wantedTokens := jf.SplitIDs(rawUserIDs)
	if len(wantedTokens) == 0 {
		ids := make([]string, 0, len(users))
		seen := make(map[string]bool, len(users))
		for _, u := range users {
			if policy := jf.ToMap(u["Policy"]); policy != nil && jf.GetBool(policy, "IsDisabled") {
				continue
			}
			uid := jf.GetString(u, "Id")
			norm := jf.NormalizeID(uid)
			if norm != "" && !seen[norm] {
				seen[norm] = true
				ids = append(ids, uid)
			}
		}
		return householdUsersScope{
			enabledIDs: ids,
			callerName: callerName,
			scopeLabel: fmt.Sprintf("%d enabled household %s", len(ids), plural(len(ids), "user", "users")),
			notes:      notes,
		}, nil
	}

	var availNames []string
	for _, u := range users {
		if policy := jf.ToMap(u["Policy"]); policy != nil && jf.GetBool(policy, "IsDisabled") {
			continue
		}
		if n := jf.GetString(u, "Name"); n != "" {
			availNames = append(availNames, n)
		}
	}
	selectedIDs := make([]string, 0, len(wantedTokens))
	selectedNames := make([]string, 0, len(wantedTokens))
	seen := make(map[string]bool, len(wantedTokens))
	for _, tok := range wantedTokens {
		var matched map[string]any
		normTok := jf.NormalizeID(tok)
		for _, u := range users {
			if policy := jf.ToMap(u["Policy"]); policy != nil && jf.GetBool(policy, "IsDisabled") {
				continue
			}
			uid := jf.GetString(u, "Id")
			uname := jf.GetString(u, "Name")
			if (uid != "" && (uid == tok || jf.NormalizeID(uid) == normTok)) || (uname != "" && strings.EqualFold(uname, tok)) {
				matched = u
				break
			}
		}
		if matched == nil {
			uid, uname, rErr := jf.ResolveUserWithName(ctx, client, tok)
			if rErr != nil {
				if len(availNames) > 0 {
					return householdUsersScope{}, jf.ErrResult("No enabled user matches '%s' in user_ids (available enabled users: %s).", tok, strings.Join(availNames, ", "))
				}
				return householdUsersScope{}, resolveUserErrResult(rErr, enabled)
			}
			norm := jf.NormalizeID(uid)
			if !seen[norm] {
				seen[norm] = true
				selectedIDs = append(selectedIDs, uid)
				if uname != "" {
					selectedNames = append(selectedNames, uname)
				} else {
					selectedNames = append(selectedNames, uid)
				}
			}
			continue
		}
		uid := jf.GetString(matched, "Id")
		uname := jf.GetString(matched, "Name")
		norm := jf.NormalizeID(uid)
		if !seen[norm] {
			seen[norm] = true
			selectedIDs = append(selectedIDs, uid)
			if uname != "" {
				selectedNames = append(selectedNames, uname)
			} else {
				selectedNames = append(selectedNames, uid)
			}
		}
	}
	label := fmt.Sprintf("%d selected %s (%s)", len(selectedIDs), plural(len(selectedIDs), "user", "users"), strings.Join(selectedNames, ", "))
	return householdUsersScope{
		enabledIDs: selectedIDs,
		callerName: callerName,
		scopeLabel: label,
		notes:      notes,
	}, nil
}

func applyStatsCatalogFilters(params url.Values, genresRaw string, is4K, isHD *bool) []string {
	var clauses []string
	if g := pipeList(genresRaw); g != "" {
		params.Set("Genres", g)
		clauses = append(clauses, "genres="+strings.ReplaceAll(g, "|", ","))
	}
	if is4K != nil {
		params.Set("Is4K", strconv.FormatBool(*is4K))
		clauses = append(clauses, fmt.Sprintf("is_4k=%t", *is4K))
	}
	if isHD != nil {
		params.Set("IsHD", strconv.FormatBool(*isHD))
		clauses = append(clauses, fmt.Sprintf("is_hd=%t", *isHD))
	}
	return clauses
}

func handleStatsMostPlayed(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.PlaybackStatsInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.PlaybackStatsOutput, error) {
	if strings.TrimSpace(args.UserID) != "" {
		if enabled != nil && enabled("jellyfin_browse", AnnotReadOnly) {
			return jf.ErrResult("user_id is not supported for most_played (pass user_ids with one or more usernames to rank over a subset of accounts, use jellyfin_browse with user_id, is_played=true, and sort_by=PlayCount, or use action=playback_history for one user)."), nil, nil
		}
		return jf.ErrResult("user_id is not supported for most_played (pass user_ids with one or more usernames to rank over a subset of accounts, or use action=playback_history with user_id for one user's watch history)."), nil, nil
	}
	if strings.TrimSpace(args.MinDate) != "" || strings.TrimSpace(args.MaxDate) != "" {
		return jf.ErrResult("min_date and max_date are not supported for most_played because Jellyfin stores only lifetime PlayCount totals per item with no per-play date filter; use action=playback_history with user_id='all' and min_date/max_date for dated household plays."), nil, nil
	}
	if strings.TrimSpace(args.SortBy) != "" {
		return jf.ErrResult("sort_by is only supported for unwatched_by_all (most_played always ranks by distinct users_played first and total_plays second)."), nil, nil
	}
	if strings.TrimSpace(args.ItemID) != "" {
		return jf.ErrResult("item_id is not supported for most_played (use action=played_status to check a specific item)."), nil, nil
	}
	if args.VerifiedOnly != nil {
		return jf.ErrResult("verified_only is only supported for playback_history."), nil, nil
	}
	itemType, errRes := playbackStatsType(args.Type, args.Action)
	if errRes != nil {
		return errRes, nil, nil
	}

	userID, err := client.GetUserID(ctx)
	if err != nil {
		return apiErr("resolve user", err), nil, nil
	}

	parentID := ""
	if strings.TrimSpace(args.ParentID) != "" {
		resolvedParent, parentErrRes := resolveStatsLibraryID(ctx, client, userID, args.ParentID, enabled)
		if parentErrRes != nil {
			return parentErrRes, nil, nil
		}
		parentID = resolvedParent
	}

	limit := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	userScope, userErrRes := filterHouseholdUsersSubset(ctx, client, userID, args.UserIDs, enabled)
	if userErrRes != nil {
		return userErrRes, nil, nil
	}
	if len(userScope.enabledIDs) == 0 {
		empty := []jf.PopularItemEntry{}
		zero := 0
		return nil, &jf.PlaybackStatsOutput{
			MostPlayed: &empty,
			TotalCount: &zero,
			Shown:      &zero,
			Notes:      userScope.notes,
		}, nil
	}

	type popularAccum struct {
		id              string
		name            string
		typ             string
		year            int
		seriesName      string
		genres          []string
		users           map[string]bool
		markedOnlyUsers map[string]bool
		totalPlays      int
		rawLast         string
	}
	byID := make(map[string]*popularAccum)
	hadMarkedOnly := false

	isSeries := strings.EqualFold(itemType, "Series")
	fetchType := itemType
	if isSeries {
		fetchType = "Episode"
	}
	hasGenresFilter := strings.TrimSpace(args.Genres) != ""
	var filterClauses []string

	for idx, uid := range userScope.enabledIDs {
		jf.ReportProgress(ctx, req, float64(idx), float64(len(userScope.enabledIDs)), fmt.Sprintf("Scanning played %s items (%d/%d users)...", fetchType, idx+1, len(userScope.enabledIDs)))
		params := url.Values{
			"UserId":           {uid},
			"IncludeItemTypes": {fetchType},
			"IsPlayed":         {"true"},
			"Recursive":        {"true"},
			"EnableImages":     {"false"},
		}
		if hasGenresFilter {
			params.Set("Fields", "Genres")
		}
		if parentID != "" {
			params.Set("ParentId", parentID)
		}
		clauses := applyStatsCatalogFilters(params, args.Genres, args.Is4K, args.IsHD)
		if idx == 0 {
			filterClauses = clauses
		}
		normUID := jf.NormalizeID(uid)
		seenInUser := make(map[string]bool)
		if _, err := jf.EachPage(ctx, client, "/Items", params, func(_ int, items []map[string]any) {
			for _, m := range items {
				if rawID := jf.NormalizeID(jf.GetString(m, "Id")); rawID != "" {
					if seenInUser[rawID] {
						continue
					}
					seenInUser[rawID] = true
				}
				var entryID, entryName, entryType, seriesName string
				var year int
				if isSeries {
					entryID = jf.GetString(m, "SeriesId")
					entryName = jf.GetString(m, "SeriesName")
					entryType = "Series"
				} else {
					entryID = jf.GetString(m, "Id")
					entryName = jf.GetString(m, "Name")
					entryType = jf.GetString(m, "Type")
					if entryType == "" {
						entryType = itemType
					}
					year = jf.GetInt(m, "ProductionYear")
					seriesName = jf.GetString(m, "SeriesName")
				}
				if entryID == "" {
					continue
				}
				itemGenres := jf.ToStringSlice(m["Genres"])
				key := jf.NormalizeID(entryID)
				acc, ok := byID[key]
				if !ok {
					acc = &popularAccum{
						id:              entryID,
						name:            entryName,
						typ:             entryType,
						year:            year,
						seriesName:      seriesName,
						genres:          itemGenres,
						users:           make(map[string]bool),
						markedOnlyUsers: make(map[string]bool),
					}
					byID[key] = acc
				} else {
					if acc.name == "" && entryName != "" {
						acc.name = entryName
					}
					if acc.year == 0 && year > 0 {
						acc.year = year
					}
					if acc.seriesName == "" && seriesName != "" {
						acc.seriesName = seriesName
					}
					if len(acc.genres) == 0 && len(itemGenres) > 0 {
						acc.genres = itemGenres
					}
				}
				plays := 0
				if ud := jf.ToMap(m["UserData"]); ud != nil {
					if pc := jf.GetInt(ud, "PlayCount"); pc > 0 {
						plays = pc
					}
					if lp := jf.GetString(ud, "LastPlayedDate"); lp != "" && (acc.rawLast == "" || jf.NewerFirst(lp, acc.rawLast)) {
						acc.rawLast = lp
					}
				}
				if plays > 0 {
					acc.users[normUID] = true
					delete(acc.markedOnlyUsers, normUID)
					acc.totalPlays += plays
				} else {
					hadMarkedOnly = true
					if !acc.users[normUID] {
						acc.markedOnlyUsers[normUID] = true
					}
				}
			}
		}); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
	}

	sorted := make([]*popularAccum, 0, len(byID))
	for _, acc := range byID {
		sorted = append(sorted, acc)
	}
	sort.Slice(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if len(a.users) != len(b.users) {
			return len(a.users) > len(b.users)
		}
		if a.totalPlays != b.totalPlays {
			return a.totalPlays > b.totalPlays
		}
		if len(a.markedOnlyUsers) != len(b.markedOnlyUsers) {
			return len(a.markedOnlyUsers) > len(b.markedOnlyUsers)
		}
		if a.rawLast != b.rawLast {
			if a.rawLast == "" {
				return false
			}
			if b.rawLast == "" {
				return true
			}
			if jf.NewerFirst(a.rawLast, b.rawLast) {
				return true
			}
			if jf.NewerFirst(b.rawLast, a.rawLast) {
				return false
			}
		}
		if a.name != b.name {
			return a.name < b.name
		}
		return a.id < b.id
	})

	total := len(sorted)
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}

	mostPlayed := make([]jf.PopularItemEntry, 0, len(sorted))
	for _, acc := range sorted {
		entry := jf.PopularItemEntry{
			ID:              acc.id,
			Name:            acc.name,
			Type:            acc.typ,
			Year:            acc.year,
			SeriesName:      acc.seriesName,
			Genres:          acc.genres,
			UsersPlayed:     len(acc.users),
			MarkedOnlyUsers: len(acc.markedOnlyUsers),
			TotalPlays:      acc.totalPlays,
		}
		if acc.rawLast != "" {
			entry.LastPlayed = jf.LocalDate(acc.rawLast)
		}
		mostPlayed = append(mostPlayed, entry)
	}

	shown := len(mostPlayed)
	typeNote := fmt.Sprintf("type=%s", itemType)
	if strings.TrimSpace(args.Type) == "" {
		typeNote = "type=Movie (default; pass type=Series or Episode for TV)"
	}
	if len(filterClauses) > 0 {
		typeNote += "; " + strings.Join(filterClauses, ", ")
	}
	actionScope := fmt.Sprintf(
		"all-time lifetime play counts (no date filter); %s; across %s; ranked by distinct users_played first and total_plays second; showing %d of %d played %s items",
		typeNote, userScope.scopeLabel, shown, total, itemType,
	)
	notes := []string{"Scope (all-time lifetime counters, not limited to a single year or date window): " + actionScope + "."}
	notes = append(notes, userScope.notes...)
	notes = append(notes, moreNote(shown, total, limit, "narrow with parent_id, type, genres, or user_ids")...)
	if isSeries {
		notes = append(notes, "For Series, users_played counts enabled users in scope who finished at least one episode, and total_plays sums lifetime episode play counts across scanned users.")
	}
	if hadMarkedOnly {
		notes = append(notes, "Items marked played by hand with PlayCount=0 add 0 to total_plays and are counted in marked_only_users rather than users_played.")
	}

	return nil, &jf.PlaybackStatsOutput{
		ActionScope: actionScope,
		MostPlayed:  &mostPlayed,
		TotalCount:  &total,
		Shown:       &shown,
		Notes:       notes,
	}, nil
}

func handleStatsUnwatchedByAll(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.PlaybackStatsInput, enabled func(string, *mcp.ToolAnnotations) bool) (*mcp.CallToolResult, *jf.PlaybackStatsOutput, error) {
	if strings.TrimSpace(args.UserID) != "" {
		if enabled != nil && enabled("jellyfin_analytics", AnnotReadOnly) {
			return jf.ErrResult("user_id is not supported for unwatched_by_all (pass user_ids with one or more usernames to check a subset of accounts, or use jellyfin_analytics action=never_played with user_id for one user)."), nil, nil
		}
		return jf.ErrResult("user_id is not supported for unwatched_by_all (pass user_ids with one or more usernames to check a subset of accounts, or omit user_id for all enabled household users)."), nil, nil
	}
	if strings.TrimSpace(args.MinDate) != "" || strings.TrimSpace(args.MaxDate) != "" {
		return jf.ErrResult("min_date and max_date are only supported for playback_history."), nil, nil
	}
	if strings.TrimSpace(args.ItemID) != "" {
		return jf.ErrResult("item_id is not supported for unwatched_by_all (use action=played_status to check a specific item)."), nil, nil
	}
	if args.VerifiedOnly != nil {
		return jf.ErrResult("verified_only is only supported for playback_history."), nil, nil
	}
	itemType, errRes := playbackStatsType(args.Type, args.Action)
	if errRes != nil {
		return errRes, nil, nil
	}
	rawSort := strings.TrimSpace(args.SortBy)
	if rawSort == "" {
		rawSort = "DateCreated"
	}
	sortSpec, ok := unwatchedSortByMap[strings.ToLower(strings.ReplaceAll(rawSort, "_", ""))]
	if !ok {
		return jf.ErrResult("sort_by for unwatched_by_all must be DateCreated, CommunityRating, CriticRating, PremiereDate, or SortName, not %q.", args.SortBy), nil, nil
	}

	userID, err := client.GetUserID(ctx)
	if err != nil {
		return apiErr("resolve user", err), nil, nil
	}

	parentID := ""
	if strings.TrimSpace(args.ParentID) != "" {
		resolvedParent, parentErrRes := resolveStatsLibraryID(ctx, client, userID, args.ParentID, enabled)
		if parentErrRes != nil {
			return parentErrRes, nil, nil
		}
		parentID = resolvedParent
	}

	limit := jf.ClampInt(args.Limit, 50, jf.MaxLimitCap)
	userScope, userErrRes := filterHouseholdUsersSubset(ctx, client, userID, args.UserIDs, enabled)
	if userErrRes != nil {
		return userErrRes, nil, nil
	}
	if len(userScope.enabledIDs) == 0 {
		empty := []jf.MediaItem{}
		zero := 0
		return nil, &jf.PlaybackStatsOutput{
			Unwatched:  &empty,
			TotalCount: &zero,
			Shown:      &zero,
			Notes:      userScope.notes,
		}, nil
	}

	playedByAny := make(map[string]bool)
	inProgressByAny := make(map[string]bool)
	isSeries := strings.EqualFold(itemType, "Series")

	for idx, uid := range userScope.enabledIDs {
		jf.ReportProgress(ctx, req, float64(idx), float64(len(userScope.enabledIDs)+1), fmt.Sprintf("Checking played items (%d/%d users)...", idx+1, len(userScope.enabledIDs)))
		if isSeries {
			epParams := url.Values{
				"UserId":           {uid},
				"IncludeItemTypes": {"Episode"},
				"IsPlayed":         {"true"},
				"Recursive":        {"true"},
				"EnableImages":     {"false"},
			}
			if parentID != "" {
				epParams.Set("ParentId", parentID)
			}
			if _, err := jf.EachPage(ctx, client, "/Items", epParams, func(_ int, items []map[string]any) {
				for _, m := range items {
					if sid := jf.GetString(m, "SeriesId"); sid != "" {
						playedByAny[jf.NormalizeID(sid)] = true
					}
				}
			}); err != nil {
				return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
			}
		}

		params := url.Values{
			"UserId":           {uid},
			"IncludeItemTypes": {itemType},
			"IsPlayed":         {"true"},
			"Recursive":        {"true"},
			"EnableImages":     {"false"},
		}
		if parentID != "" {
			params.Set("ParentId", parentID)
		}
		applyStatsCatalogFilters(params, args.Genres, args.Is4K, args.IsHD)
		if _, err := jf.EachPage(ctx, client, "/Items", params, func(_ int, items []map[string]any) {
			for _, m := range items {
				if id := jf.GetString(m, "Id"); id != "" {
					playedByAny[jf.NormalizeID(id)] = true
				}
			}
		}); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}

		resumeParams := url.Values{
			"UserId":         {uid},
			"EnableImages":   {"false"},
			"EnableUserData": {"true"},
		}
		if parentID != "" {
			resumeParams.Set("ParentId", parentID)
		}
		if isSeries {
			resumeParams.Set("IncludeItemTypes", "Episode")
		} else {
			resumeParams.Set("IncludeItemTypes", itemType)
		}
		if _, err := jf.EachPage(ctx, client, "/UserItems/Resume", resumeParams, func(_ int, items []map[string]any) {
			for _, m := range items {
				if !hasSavedResumeState(m) {
					continue
				}
				if isSeries {
					if sid := jf.GetString(m, "SeriesId"); sid != "" {
						inProgressByAny[jf.NormalizeID(sid)] = true
					}
				} else if id := jf.GetString(m, "Id"); id != "" {
					inProgressByAny[jf.NormalizeID(id)] = true
				}
			}
		}); err != nil {
			var apiErr *jf.APIError
			if ctx.Err() != nil || !errors.As(err, &apiErr) || (apiErr.StatusCode != 403 && apiErr.StatusCode != 404) {
				return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
			}
		}
	}

	jf.ReportProgress(ctx, req, float64(len(userScope.enabledIDs)), float64(len(userScope.enabledIDs)+1), fmt.Sprintf("Scanning %s catalog...", itemType))
	catalogFields := "DateCreated"
	if strings.TrimSpace(args.Genres) != "" {
		catalogFields = "DateCreated,Genres"
	}
	catalogParams := url.Values{
		"UserId":           {userID},
		"IncludeItemTypes": {itemType},
		"IsMissing":        {"false"},
		"Recursive":        {"true"},
		"SortBy":           {sortSpec.apiField},
		"SortOrder":        {sortSpec.sortOrder},
		"Fields":           {catalogFields},
		"EnableImages":     {"false"},
	}
	if parentID != "" {
		catalogParams.Set("ParentId", parentID)
	}
	filterClauses := applyStatsCatalogFilters(catalogParams, args.Genres, args.Is4K, args.IsHD)

	unwatched := make([]jf.MediaItem, 0, min(limit, 50))
	seen := make(map[string]bool)
	total := 0
	excludedInProgress := 0
	if _, err := jf.EachPage(ctx, client, "/Items", catalogParams, func(_ int, items []map[string]any) {
		for _, m := range items {
			id := jf.GetString(m, "Id")
			norm := jf.NormalizeID(id)
			if norm == "" || seen[norm] {
				continue
			}
			seen[norm] = true
			if playedByAny[norm] {
				continue
			}
			if inProgressByAny[norm] {
				excludedInProgress++
				continue
			}
			total++
			if len(unwatched) < limit {
				mi := jf.MediaItemFrom(m)
				mi.Overview = ""
				mi.Played = false
				mi.Progress = ""
				mi.Favorite = false
				if strings.TrimSpace(args.Genres) != "" {
					mi.Genres = jf.ToStringSlice(m["Genres"])
				}
				if dc := jf.GetString(m, "DateCreated"); dc != "" {
					mi.DateAdded = jf.LocalDate(dc)
				}
				unwatched = append(unwatched, mi)
			}
		}
	}); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}

	shown := len(unwatched)
	typeNote := fmt.Sprintf("type=%s", itemType)
	if strings.TrimSpace(args.Type) == "" {
		typeNote = "type=Movie (default; pass type=Series or Episode for TV)"
	}
	if len(filterClauses) > 0 {
		typeNote += "; " + strings.Join(filterClauses, ", ")
	}
	visibilityClause := "catalog limited to libraries visible to the connected user"
	if userScope.callerName != "" {
		visibilityClause = fmt.Sprintf("catalog limited to libraries visible to '%s'", userScope.callerName)
	}
	capClause := fmt.Sprintf("showing all %d", total)
	if total > shown {
		fetchCap := min(total, jf.MaxLimitCap)
		if limit < fetchCap {
			capClause = fmt.Sprintf("showing %d of %d (capped at limit=%d; pass limit=%d to inspect up to %d items, or pass sort_by='CommunityRating' to sort server-side)", shown, total, limit, fetchCap, fetchCap)
		} else {
			capClause = fmt.Sprintf("showing %d of %d (capped at limit=%d)", shown, total, limit)
		}
	}
	actionScope := fmt.Sprintf(
		"%s; across %s (%s; excludes played and in-progress items); sorted %s; %s",
		typeNote, userScope.scopeLabel, visibilityClause, sortSpec.label, capClause,
	)
	notes := []string{"Scope: " + actionScope + "."}
	notes = append(notes, userScope.notes...)
	if excludedInProgress > 0 {
		notes = append(notes, fmt.Sprintf("Excluded %d in-progress %s with a saved resume position.", excludedInProgress, plural(excludedInProgress, "item", "items")))
	}
	notes = append(notes, moreNote(shown, total, limit, "narrow with parent_id, type, genres, is_4k, or user_ids")...)

	return nil, &jf.PlaybackStatsOutput{
		ActionScope: actionScope,
		Unwatched:   &unwatched,
		TotalCount:  &total,
		Shown:       &shown,
		Notes:       notes,
	}, nil
}

func fetchHouseholdUsers(ctx context.Context, client jf.Client, fallbackUserID string) ([]map[string]any, []string, error) {
	var users []map[string]any
	if err := client.Get(ctx, "/Users", url.Values{"isDisabled": {"false"}}, &users); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == 403 {
			name := "current user"
			var self map[string]any
			if err := client.Get(ctx, "/Users/"+jf.SanitizeID(fallbackUserID), nil, &self); err == nil {
				if n := jf.GetString(self, "Name"); n != "" {
					name = n
				}
			}
			return []map[string]any{{"Id": fallbackUserID, "Name": name}},
				[]string{"/Users returned 403 Forbidden, so results reflect only the current user."},
				nil
		}
		return nil, nil, err
	}
	return users, nil, nil
}

func hasSavedResumeState(m map[string]any) bool {
	ud := jf.ToMap(m["UserData"])
	if ud == nil {
		return false
	}
	return jf.GetInt64(ud, "PlaybackPositionTicks") > 0 || (!jf.GetBool(ud, "Played") && jf.GetFloat(ud, "PlayedPercentage") > 0)
}
