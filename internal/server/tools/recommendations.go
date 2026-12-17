package tools

import (
	"context"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func registerRecommendationsTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_recommendations", AnnotReadOnly) {
		return
	}
	recActions := MultiActionCatalogs["jellyfin_recommendations"]
	recSchema := jf.WithEnums[jf.RecommendationsInput](map[string][]any{
		"action": recActions.AllEnum(),
	})
	jf.WithPropBounds(recSchema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
	jf.WithPropBounds(recSchema, "start_index", jf.Ptr(0.0), nil)
	jf.WithPropBounds(recSchema, "category_limit", jf.Ptr(1.0), jf.Ptr(50.0))
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_recommendations",
		Title:        "Recommendations",
		InputSchema:  recSchema,
		OutputSchema: jf.SchemaFor[jf.RecommendationsOutput](),
		Description:  "Get Jellyfin watch-next queues and recommendations: next_up (use for 'what should I watch next': next TV episode per series in recent-activity order; TV only, includes resumable episodes, excludes movies [use resume] and unaired episodes [use upcoming]; also on jellyfin_tv_shows next_up; accepts parent_id, series_id, enable_rewatching/rewatching, next_up_date_cutoff/cutoff_date, enable_resumable, start_index), resume (Continue Watching in-progress movies and episodes; accepts parent_id, type), upcoming (scheduled/unaired TV episodes with premiere_date and 1-day lookback; accepts parent_id), movie_recs (movie groups with baseline reason; accepts parent_id, category_limit, limit), latest (use for 'what is new': newest additions with date_added, episodes grouped by series unless group_items=false; accepts parent_id, type, is_played; use jellyfin_browse min_date_created or jellyfin_analytics recently_added only for date windows or counts), suggestions (open-ended 'recommend something to watch' asks, NOT 'watch next'; accepts type, media_type, may include played items, no parent_id), similar (requires item_id, no parent_id), or recently_played (played or marked-played items; accepts parent_id, start_index).",
		Annotations:  AnnotReadOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
		return handleJellyfinRecommendations(ctx, client, enabled, args)
	})
}

type recommendationsScope struct {
	userID    string
	userLabel string
	libID     string
	libName   string
	libLabel  string
}

func handleJellyfinRecommendations(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	if errRes := validateRecommendationsParams(args); errRes != nil {
		return errRes, nil, nil
	}

	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}

	scope := recommendationsScope{
		userID:    userID,
		userLabel: userLabel,
		libLabel:  "all libraries",
	}
	if strings.TrimSpace(args.ParentID) != "" {
		libID, libName, err := resolveLibraryOrParent(ctx, client, userID, args.ParentID)
		if err != nil {
			return jf.ErrResult("Invalid parent_id: %v", err), nil, nil
		}
		if libName == "" && libID != "" {
			libName = strings.TrimSpace(args.ParentID)
		}
		scope.libID = libID
		scope.libName = libName
		if libName != "" {
			scope.libLabel = fmt.Sprintf("library '%s'", libName)
		}
	}

	switch args.Action {
	case "next_up":
		return handleRecommendationsNextUp(ctx, client, scope, args)
	case "resume":
		return handleRecommendationsResume(ctx, client, scope, args)
	case "suggestions":
		return handleRecommendationsSuggestions(ctx, client, scope, args)
	case "latest":
		return handleRecommendationsLatest(ctx, client, scope, args)
	case "similar":
		return handleRecommendationsSimilar(ctx, client, scope, args)
	case "movie_recs":
		return handleRecommendationsMovieRecs(ctx, client, scope, args)
	case "upcoming":
		return handleRecommendationsUpcoming(ctx, client, scope, args)
	case "recently_played":
		return handleRecommendationsRecentlyPlayed(ctx, client, scope, args)
	default:
		return MultiActionCatalogs["jellyfin_recommendations"].InvalidActionErr(args.Action), nil, nil
	}
}

func handleRecommendationsNextUp(ctx context.Context, client jf.Client, scope recommendationsScope, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	rewatch := args.EnableRewatching
	if rewatch == nil {
		rewatch = args.Rewatching
	}
	cutoff := strings.TrimSpace(args.NextUpDateCutoff)
	if cutoff == "" {
		cutoff = strings.TrimSpace(args.CutoffDate)
	}
	var resolvedSeries, seriesLabel string
	if strings.TrimSpace(args.SeriesID) != "" {
		var seriesItem map[string]any
		var err error
		resolvedSeries, seriesItem, err = jf.ResolveSeries(ctx, client, scope.userID, args.SeriesID)
		if err != nil {
			return jf.ResolveErrResult(err), nil, nil
		}
		seriesLabel = jf.GetString(seriesItem, "Name")
		if seriesLabel == "" {
			seriesLabel = strings.TrimSpace(args.SeriesID)
		}
	}
	items, total, err := jf.FetchNextUp(ctx, client, jf.NextUpOptions{
		UserID:           scope.userID,
		SeriesID:         resolvedSeries,
		ParentID:         scope.libID,
		StartIndex:       args.StartIndex,
		Limit:            maxItems,
		EnableRewatching: rewatch,
		EnableResumable:  args.EnableResumable,
		NextUpDateCutoff: cutoff,
		IncludeOverview:  false,
	})
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	notes := []string{recommendationsScopeNote(scope.libID, scope.libName)}
	if seriesLabel != "" {
		notes = append(notes, fmt.Sprintf("Filtered to series '%s' (series_id=%s).", seriesLabel, resolvedSeries))
	}
	if rewatch != nil && *rewatch {
		notes = append(notes, "enable_rewatching=true: includes completed series eligible for rewatching (rows with played=true / next_up_state='rewatch' are rewatch episodes of previously watched series, not unstarted episodes; keep items in returned recent-activity order without regrouping).")
	}
	notes = append(notes, nextUpScopeAndProgressNote(items))
	notes = append(notes, moreNote(len(items), total, maxItems, "pass series_id or call jellyfin_tv_shows next_up")...)
	var nextStart *int
	startIdx := 0
	if args.StartIndex != nil {
		startIdx = *args.StartIndex
	}
	if next := startIdx + len(items); next < total && len(items) > 0 {
		nextStart = &next
	}
	rewatchClause := ""
	if rewatch != nil && *rewatch {
		rewatchClause = ", rewatching=true (played=true rows are rewatches)"
	}
	actionScope := fmt.Sprintf("next_up for %s (%s%s): showing %d of %d TV episodes (excludes movies)", scope.userLabel, scope.libLabel, rewatchClause, len(items), total)
	return nil, &jf.RecommendationsOutput{ActionScope: actionScope, TotalCount: &total, NextStartIndex: nextStart, Items: &items, Notes: notes}, nil
}

func handleRecommendationsResume(ctx context.Context, client jf.Client, scope recommendationsScope, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	itemTypes, typeErr := normalizeResumeItemTypes(args.Type)
	if typeErr != nil {
		return jf.ErrResult("%v.", typeErr), nil, nil
	}
	if itemTypes == "" {
		itemTypes = "Movie,Episode,Video,MusicVideo,Audio,Book,AudioBook"
	}
	params := url.Values{
		"UserId":           {scope.userID},
		"EnableImages":     {"false"},
		"EnableUserData":   {"true"},
		"IncludeItemTypes": {itemTypes},
	}
	if scope.libID != "" {
		params.Set("ParentId", scope.libID)
	}
	rawItems, total, err := jf.FetchAllPages(ctx, client, "/UserItems/Resume", params, maxItems)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	items := make([]jf.MediaItem, 0, len(rawItems))
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		it, _ := buildResumeMediaItem(m, "")
		items = append(items, it)
	}
	typeLabel := "playable items (excludes Series/Season containers)"
	if strings.TrimSpace(args.Type) != "" {
		typeLabel = "type=" + itemTypes
	}
	notes := []string{
		recommendationsScopeNote(scope.libID, scope.libName),
		fmt.Sprintf("Continue Watching for %s (%s): started in-progress items ordered by last_played newest first; unstarted next episodes of followed shows live in action='next_up'.", scope.userLabel, typeLabel),
	}
	notes = append(notes, moreNote(len(items), total, maxItems, "")...)
	actionScope := fmt.Sprintf("resume for %s (%s, %s): showing %d of %d in-progress items", scope.userLabel, scope.libLabel, typeLabel, len(items), total)
	return nil, &jf.RecommendationsOutput{ActionScope: actionScope, TotalCount: &total, Items: &items, Notes: notes}, nil
}

func handleRecommendationsSuggestions(ctx context.Context, client jf.Client, scope recommendationsScope, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	maxItems := jf.ClampInt(args.Limit, 10, jf.MaxLimitCap)
	params := url.Values{
		"Limit":  {fmt.Sprintf("%d", maxItems)},
		"UserId": {scope.userID},
		"Fields": {"Overview"},
	}
	typeClause := "type=all"
	if t := strings.TrimSpace(args.Type); t != "" {
		params.Set("type", t)
		typeClause = "type=" + t
	}
	if mt := strings.TrimSpace(args.MediaType); mt != "" {
		params.Set("mediaType", mt)
		typeClause += ", media_type=" + mt
	}
	var result map[string]any
	if err := client.Get(ctx, "/Items/Suggestions", params, &result); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	items := jf.ItemsFrom(result)
	total := max(jf.GetInt(result, "TotalRecordCount"), len(items))
	playedCount := 0
	for _, it := range items {
		if it.Played {
			playedCount++
		}
	}
	notes := []string{
		fmt.Sprintf("Source: Jellyfin library suggestions for %s (%s; all libraries; %d of %d returned items have played=true — always disclose when a suggested item is already played).", scope.userLabel, typeClause, playedCount, len(items)),
	}
	notes = append(notes, moreNote(len(items), total, maxItems, "")...)
	actionScope := fmt.Sprintf("suggestions for %s (%s, all libraries; %d of %d already played): showing %d of %d", scope.userLabel, typeClause, playedCount, len(items), len(items), total)
	return nil, &jf.RecommendationsOutput{ActionScope: actionScope, TotalCount: &total, Items: &items, Notes: notes}, nil
}

func handleRecommendationsLatest(ctx context.Context, client jf.Client, scope recommendationsScope, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	opts := jf.LatestOptions{
		ParentID:         scope.libID,
		IncludeItemTypes: args.Type,
		IsPlayed:         args.IsPlayed,
		GroupItems:       args.GroupItems,
	}
	items, err := jf.FetchLatestWithOptions(ctx, client, scope.userID, opts, maxItems)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	groupClause := "episodes grouped by series (pass group_items=false for individual episodes)"
	if args.GroupItems != nil && !*args.GroupItems {
		groupClause = "group_items=false (individual items ungrouped)"
	}
	notes := []string{
		recommendationsScopeNote(scope.libID, scope.libName),
		fmt.Sprintf("Newest %d additions (%s; /Items/Latest reports no total_count — use jellyfin_browse with min_date_created or jellyfin_analytics action='recently_added' for date windows and exact totals).", len(items), groupClause),
	}
	actionScope := fmt.Sprintf("latest for %s (%s, %s): %d returned (no server total_count)", scope.userLabel, scope.libLabel, groupClause, len(items))
	return nil, &jf.RecommendationsOutput{ActionScope: actionScope, Items: &items, Notes: notes}, nil
}

func handleRecommendationsSimilar(ctx context.Context, client jf.Client, scope recommendationsScope, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	rawSeed := strings.TrimSpace(args.ItemID)
	params := url.Values{
		"Limit":  {fmt.Sprintf("%d", maxItems)},
		"UserId": {scope.userID},
		"Fields": {"Overview"},
	}
	endpoint := fmt.Sprintf("/Items/%s/Similar", jf.SanitizeID(rawSeed))
	var result map[string]any
	if err := client.Get(ctx, endpoint, params, &result); err != nil {
		return getItemAPIErr(rawSeed, err), nil, nil
	}
	items := jf.ItemsFrom(result)
	total := max(jf.GetInt(result, "TotalRecordCount"), len(items))
	notes := moreNote(len(items), total, maxItems, "")
	actionScope := fmt.Sprintf("similar to %s for %s (all libraries): showing %d of %d", rawSeed, scope.userLabel, len(items), total)
	return nil, &jf.RecommendationsOutput{ActionScope: actionScope, TotalCount: &total, Items: &items, Notes: notes}, nil
}

func handleRecommendationsMovieRecs(ctx context.Context, client jf.Client, scope recommendationsScope, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	perCatLimit := jf.ClampInt(args.Limit, 8, jf.MaxLimitCap)
	catLimit := 5
	if args.CategoryLimit != nil {
		catLimit = *args.CategoryLimit
	}
	params := url.Values{
		"ItemLimit":     {fmt.Sprintf("%d", perCatLimit)},
		"CategoryLimit": {fmt.Sprintf("%d", catLimit)},
		"UserId":        {scope.userID},
	}
	if scope.libID != "" {
		params.Set("ParentId", scope.libID)
	}
	var result []map[string]any
	if err := client.Get(ctx, "/Movies/Recommendations", params, &result); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	categories, repeatedTitles, totalReturnedItems := buildRecommendationCategories(result)
	groupSizes := make([]string, 0, len(categories))
	for i, c := range categories {
		groupSizes = append(groupSizes, fmt.Sprintf("group %d=%d", i+1, len(c.Items)))
	}
	sizeSummary := strings.Join(groupSizes, ", ")
	notes := []string{
		recommendationsScopeNote(scope.libID, scope.libName),
		fmt.Sprintf("Returned %d categories (%d movie entries total; per-group counts: %s; category_limit=%d, limit=up to %d per category — state exact per-group item counts when any group has fewer than %d items). Report only each category's recommendation_type, baseline_item_name, and reason without inventing genre, tone, or watch-history links.", len(categories), totalReturnedItems, sizeSummary, catLimit, perCatLimit, perCatLimit),
	}
	if len(repeatedTitles) > 0 {
		notes = append(notes, fmt.Sprintf("Cross-category overlap: %d %s in more than one recommendation group (%s); note or deduplicate repeats when summarizing.", len(repeatedTitles), plural(len(repeatedTitles), "movie appears", "movies appear"), strings.Join(repeatedTitles, ", ")))
	}
	actionScope := fmt.Sprintf("movie_recs for %s (%s): %d categories (%s; category_limit=%d, up to %d per category, %d entries)", scope.userLabel, scope.libLabel, len(categories), sizeSummary, catLimit, perCatLimit, totalReturnedItems)
	return nil, &jf.RecommendationsOutput{ActionScope: actionScope, Categories: &categories, Notes: notes}, nil
}

func buildRecommendationCategories(result []map[string]any) ([]jf.RecommendationCategory, []string, int) {
	categories := make([]jf.RecommendationCategory, 0, len(result))
	titleGroups := make(map[string]int)
	var repeatedTitles []string
	totalReturnedItems := 0
	for _, cat := range result {
		recType := jf.GetString(cat, "RecommendationType")
		baseline := jf.GetString(cat, "BaselineItemName")
		catID := jf.GetString(cat, "CategoryId")
		seenInCat := make(map[string]bool)
		catItems := make([]jf.MediaItem, 0)
		for _, raw := range jf.ToSlice(cat["Items"]) {
			m := jf.ToMap(raw)
			if m == nil {
				continue
			}
			id := jf.GetString(m, "Id")
			if id != "" && seenInCat[id] {
				continue
			}
			if id != "" {
				seenInCat[id] = true
			}
			mi := jf.MediaItemFrom(m)
			mi.Overview = ""
			key := id
			if key == "" {
				key = mi.Name
			}
			titleGroups[key]++
			if titleGroups[key] == 2 && mi.Name != "" {
				repeatedTitles = append(repeatedTitles, mi.Name)
			}
			catItems = append(catItems, mi)
		}
		if len(catItems) == 0 {
			continue
		}
		totalReturnedItems += len(catItems)
		categories = append(categories, jf.RecommendationCategory{
			Type:             recType,
			BaselineItemName: baseline,
			CategoryID:       catID,
			Reason:           recommendationReason(recType, baseline),
			Items:            catItems,
		})
	}
	return categories, repeatedTitles, totalReturnedItems
}

func handleRecommendationsUpcoming(ctx context.Context, client jf.Client, scope recommendationsScope, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	params := url.Values{"UserId": {scope.userID}}
	if scope.libID != "" {
		params.Set("ParentId", scope.libID)
	}
	rawItems, total, err := jf.FetchAllPages(ctx, client, "/Shows/Upcoming", params, maxItems)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	items := mediaItemsWithPremiereFrom(rawItems)
	notes := []string{recommendationsScopeNote(scope.libID, scope.libName)}
	today := time.Now().Format("2006-01-02")
	pastCount := 0
	for _, it := range items {
		if it.PremiereDate != "" && it.PremiereDate < today {
			pastCount++
		}
	}
	if pastCount > 0 {
		notes = append(notes, fmt.Sprintf("Jellyfin's /Shows/Upcoming schedule includes a 1-day lookback: %d of %d returned episodes have premiere_date before today (%s) and already aired; distinguish already-aired episodes from future air dates.", pastCount, len(items), today))
	}
	notes = append(notes, moreNote(len(items), total, maxItems, "")...)
	actionScope := fmt.Sprintf("upcoming for %s (%s): showing %d of %d scheduled episodes", scope.userLabel, scope.libLabel, len(items), total)
	return nil, &jf.RecommendationsOutput{ActionScope: actionScope, TotalCount: &total, Items: &items, Notes: notes}, nil
}

func handleRecommendationsRecentlyPlayed(ctx context.Context, client jf.Client, scope recommendationsScope, args jf.RecommendationsInput) (*mcp.CallToolResult, *jf.RecommendationsOutput, error) {
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	startIdx := 0
	if args.StartIndex != nil {
		startIdx = *args.StartIndex
	}
	params := url.Values{
		"UserId":    {scope.userID},
		"Recursive": {"true"},
		"IsPlayed":  {"true"},
		"SortBy":    {"DatePlayed"},
		"SortOrder": {"Descending"},
	}
	if scope.libID != "" {
		params.Set("ParentId", scope.libID)
	}
	var rawItems []any
	var total int
	if startIdx > 0 {
		params.Set("StartIndex", strconv.Itoa(startIdx))
		params.Set("Limit", strconv.Itoa(maxItems))
		var result map[string]any
		if err := client.Get(ctx, "/Items", params, &result); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
		rawItems = jf.ToSlice(result["Items"])
		total = jf.GetInt(result, "TotalRecordCount")
	} else {
		var err error
		rawItems, total, err = jf.FetchAllPages(ctx, client, "/Items", params, maxItems)
		if err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
	}
	items := mediaItemsWithLastPlayedFrom(rawItems)
	notes := []string{
		recommendationsScopeNote(scope.libID, scope.libName),
		"Includes both completed plays and items manually marked played (not verified playback sessions; verified activity-log play history lives in monitor-media jellyfin_playback_stats action='playback_history').",
	}
	var nextStart *int
	if next := startIdx + len(items); next < total && len(items) > 0 {
		nextStart = &next
		notes = append(notes, fmt.Sprintf("Showing %d items starting at start_index=%d of %d total; pass start_index=%d (or use jellyfin_browse with is_played=true, sort_by='DatePlayed', and start_index=%d) for the next page.", len(items), startIdx, total, next, next))
	} else {
		notes = append(notes, moreNote(len(items), total, maxItems, "pass start_index or use jellyfin_browse with is_played=true and sort_by='DatePlayed'")...)
	}
	actionScope := fmt.Sprintf("recently_played for %s (%s): showing %d from start_index=%d of %d played/marked-played items", scope.userLabel, scope.libLabel, len(items), startIdx, total)
	return nil, &jf.RecommendationsOutput{ActionScope: actionScope, TotalCount: &total, NextStartIndex: nextStart, Items: &items, Notes: notes}, nil
}

func validateRecommendationsParams(args jf.RecommendationsInput) *mcp.CallToolResult {
	recActions := MultiActionCatalogs["jellyfin_recommendations"]
	if !recActions.Has(args.Action) {
		return recActions.InvalidActionErr(args.Action)
	}
	if args.Limit < 0 {
		return jf.ErrResult("limit must be between 1 and %d (got %d).", jf.MaxLimitCap, args.Limit)
	}
	if (args.Action == "suggestions" || args.Action == "similar") && strings.TrimSpace(args.ParentID) != "" {
		return jf.ErrResult("parent_id is not supported for action '%s'. Actions that accept parent_id: latest, next_up, resume, upcoming, movie_recs, recently_played.", args.Action)
	}
	rawItemID := strings.TrimSpace(args.ItemID)
	if args.Action == "similar" {
		if rawItemID == "" {
			return jf.ErrResultWithHint("Use jellyfin_search or jellyfin_browse to find the seed item ID.", "item_id is required for 'similar' recommendations.")
		}
		if !jf.IsJellyfinID(rawItemID) {
			return jf.ErrResultWithHint(
				fmt.Sprintf("Call jellyfin_search with query=%q first to get its 32-character item ID.", rawItemID),
				"Invalid item_id %q: 'similar' requires a 32-character Jellyfin item ID, not a title.", rawItemID,
			)
		}
	} else if rawItemID != "" {
		return jf.ErrResult("item_id is only supported for action='similar', not '%s'.", args.Action)
	}
	if errRes := validateNextUpParams(args); errRes != nil {
		return errRes
	}
	if args.CategoryLimit != nil {
		if args.Action != "movie_recs" {
			return jf.ErrResult("category_limit is only supported for action='movie_recs', not '%s'.", args.Action)
		}
		if *args.CategoryLimit < 1 || *args.CategoryLimit > 50 {
			return jf.ErrResult("category_limit must be between 1 and 50 (got %d).", *args.CategoryLimit)
		}
	}
	if args.StartIndex != nil {
		if args.Action != "recently_played" && args.Action != "next_up" {
			return jf.ErrResult("start_index is only supported for action='next_up' or 'recently_played', not '%s'.", args.Action)
		}
		if *args.StartIndex < 0 {
			return jf.ErrResult("start_index must be 0 or greater (got %d).", *args.StartIndex)
		}
	}
	if strings.TrimSpace(args.Type) != "" && args.Action != "latest" && args.Action != "resume" && args.Action != "suggestions" {
		return jf.ErrResult("type is only supported for action='latest', 'resume', or 'suggestions', not '%s'.", args.Action)
	}
	if strings.TrimSpace(args.MediaType) != "" && args.Action != "suggestions" {
		return jf.ErrResult("media_type is only supported for action='suggestions', not '%s'.", args.Action)
	}
	if (args.IsPlayed != nil || args.GroupItems != nil) && args.Action != "latest" {
		return jf.ErrResult("is_played and group_items are only supported for action='latest', not '%s'.", args.Action)
	}
	return nil
}

func validateNextUpParams(args jf.RecommendationsInput) *mcp.CallToolResult {
	if args.Action != "next_up" {
		if strings.TrimSpace(args.SeriesID) != "" {
			return jf.ErrResult("series_id is only supported for action='next_up', not '%s'.", args.Action)
		}
		if args.Rewatching != nil || args.EnableRewatching != nil {
			return jf.ErrResult("enable_rewatching/rewatching is only supported for action='next_up', not '%s'.", args.Action)
		}
		if strings.TrimSpace(args.CutoffDate) != "" || strings.TrimSpace(args.NextUpDateCutoff) != "" {
			return jf.ErrResult("next_up_date_cutoff/cutoff_date is only supported for action='next_up', not '%s'.", args.Action)
		}
		if args.EnableResumable != nil {
			return jf.ErrResult("enable_resumable is only supported for action='next_up', not '%s'.", args.Action)
		}
		return nil
	}
	if args.EnableRewatching != nil && args.Rewatching != nil && *args.EnableRewatching != *args.Rewatching {
		return jf.ErrResult("Conflicting enable_rewatching and rewatching values; pass enable_rewatching only.")
	}
	c1 := strings.TrimSpace(args.NextUpDateCutoff)
	c2 := strings.TrimSpace(args.CutoffDate)
	if c1 != "" && c2 != "" && c1 != c2 {
		return jf.ErrResult("Conflicting next_up_date_cutoff and cutoff_date values; pass next_up_date_cutoff only.")
	}
	cutoff := c1
	if cutoff == "" {
		cutoff = c2
	}
	if cutoff != "" {
		if _, err := time.Parse("2006-01-02", cutoff); err != nil {
			return jf.ErrResult("cutoff_date %q must be YYYY-MM-DD.", cutoff)
		}
	}
	return nil
}

func recommendationsScopeNote(libID, libName string) string {
	if libID != "" {
		return fmt.Sprintf("Scope: filtered to library '%s' (parent_id=%s).", libName, libID)
	}
	return "Scope: all libraries (no parent_id library filter was passed; pass parent_id to filter to a single library)."
}

func nextUpScopeAndProgressNote(items []jf.MediaItem) string {
	var inProgress []string
	var rewatchCount int
	for _, it := range items {
		if it.Progress != "" {
			var label string
			if it.SeriesName != "" && it.EpisodeCode != "" {
				label = fmt.Sprintf("%s %s '%s' (%s)", it.SeriesName, it.EpisodeCode, it.Name, it.Progress)
			} else if it.EpisodeCode != "" {
				label = fmt.Sprintf("%s '%s' (%s)", it.EpisodeCode, it.Name, it.Progress)
			} else {
				label = fmt.Sprintf("'%s' (%s)", it.Name, it.Progress)
			}
			inProgress = append(inProgress, label)
		} else if it.NextUpState == "rewatch" || it.Played {
			rewatchCount++
		}
	}
	unstarted := len(items) - len(inProgress) - rewatchCount
	var progressSummary string
	switch {
	case len(inProgress) == 0 && rewatchCount == 0:
		progressSummary = fmt.Sprintf("0 of %d returned episodes are partially watched (all %d are unstarted next episodes at 0%%).", len(items), unstarted)
	case len(inProgress) == 0:
		progressSummary = fmt.Sprintf("0 of %d returned episodes are partially watched (%d rewatch episodes from completed series with played=true, and %d unstarted next episodes at 0%%).", len(items), rewatchCount, unstarted)
	case rewatchCount > 0:
		progressSummary = fmt.Sprintf("%d of %d returned episodes have saved mid-episode progress (%s), %d are rewatch episodes from completed series (played=true), and %d are unstarted next episodes (0%% watched, not in progress).", len(inProgress), len(items), strings.Join(inProgress, "; "), rewatchCount, unstarted)
	default:
		progressSummary = fmt.Sprintf("%d of %d returned episodes have saved mid-episode progress (%s); the remaining %d are unstarted next episodes (0%% watched, not in progress).", len(inProgress), len(items), strings.Join(inProgress, "; "), unstarted)
	}
	return "TV-only scope: next_up covers TV series episodes only (1 episode per started, unfinished series in recent-activity order) and excludes movies (always state in your answer that next_up covers TV episodes only and does not include movies; call action='resume' for Continue Watching in-progress movies and episodes, and action='upcoming' for scheduled airings). On general 'watch next' asks, keep items in this exact recent-activity order without regrouping or re-sorting; on 'in the middle of watching' asks, call action='resume' or present only items with progress > 0% as in progress. " + progressSummary
}

func recommendationReason(recType, baseline string) string {
	switch recType {
	case "SimilarToRecentlyPlayed":
		if baseline != "" {
			return fmt.Sprintf("Similar to recently played item '%s'", baseline)
		}
		return "Similar to a recently played item"
	case "SimilarToLikedItem":
		if baseline != "" {
			return fmt.Sprintf("Similar to liked item '%s'", baseline)
		}
		return "Similar to a liked item"
	case "HasDirectorFromRecentlyPlayed":
		if baseline != "" {
			return fmt.Sprintf("Directed by %s (from a recently played item)", baseline)
		}
		return "Shares a director with a recently played item"
	case "HasActorFromRecentlyPlayed":
		if baseline != "" {
			return fmt.Sprintf("Features %s (from a recently played item)", baseline)
		}
		return "Shares an actor with a recently played item"
	case "HasLikedDirector":
		if baseline != "" {
			return fmt.Sprintf("Directed by liked director %s", baseline)
		}
		return "Directed by a liked director"
	case "HasLikedActor":
		if baseline != "" {
			return fmt.Sprintf("Features liked actor %s", baseline)
		}
		return "Features a liked actor"
	default:
		if baseline != "" {
			return fmt.Sprintf("%s: %s", recType, baseline)
		}
		return recType
	}
}

func mediaItemsWithPremiereFrom(rawItems []any) []jf.MediaItem {
	out := make([]jf.MediaItem, 0, len(rawItems))
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		it := jf.MediaItemFrom(m)
		if pd := jf.GetString(m, "PremiereDate"); pd != "" {
			it.PremiereDate = jf.Truncate(pd, jf.DateOnlyLen)
		}
		out = append(out, it)
	}
	return out
}

func mediaItemsWithLastPlayedFrom(rawItems []any) []jf.MediaItem {
	out := make([]jf.MediaItem, 0, len(rawItems))
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		it := jf.MediaItemFrom(m)
		it.Overview = ""
		if lp := jf.LastPlayedOf(m); lp != "" {
			it.LastPlayed = jf.LocalDateTime(lp)
		}
		out = append(out, it)
	}
	return out
}
