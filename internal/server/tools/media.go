package tools

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

type seriesSeasonsResult struct {
	items      []any
	seriesID   string
	seriesName string
}

func fetchSeriesSeasons(ctx context.Context, client jf.Client, userID, seriesID, fields string) (seriesSeasonsResult, error) {
	rawInput := strings.TrimSpace(seriesID)
	resolvedID, seriesItem, err := jf.ResolveSeries(ctx, client, userID, rawInput)
	if err != nil {
		return seriesSeasonsResult{}, err
	}
	seriesName := jf.GetString(seriesItem, "Name")
	if seriesName == "" {
		seriesName = rawInput
	}
	params := url.Values{
		"UserId":           {userID},
		"ParentId":         {resolvedID},
		"IncludeItemTypes": {"Season"},
	}
	if fields != "" {
		params.Set("Fields", fields)
	}
	var result map[string]any
	if err := client.Get(ctx, "/Items", params, &result); err != nil {
		return seriesSeasonsResult{}, err
	}
	return seriesSeasonsResult{
		items:      jf.ToSlice(result["Items"]),
		seriesID:   resolvedID,
		seriesName: seriesName,
	}, nil
}

func formatAvailableSeasonsSummary(seasonItems []any) string {
	if len(seasonItems) == 0 {
		return "none in library"
	}
	parts := make([]string, 0, len(seasonItems))
	for _, raw := range seasonItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		label := jf.GetString(m, "Name")
		if _, hasIdx := m["IndexNumber"]; hasIdx && m["IndexNumber"] != nil {
			num := jf.GetInt(m, "IndexNumber")
			if label == "" {
				label = fmt.Sprintf("Season %d", num)
			} else if !strings.Contains(strings.ToLower(label), fmt.Sprintf("%d", num)) && num >= 0 {
				label = fmt.Sprintf("%s (season_number=%d)", label, num)
			}
		}
		var meta []string
		if _, hasCount := m["ChildCount"]; hasCount && m["ChildCount"] != nil {
			c := jf.GetInt(m, "ChildCount")
			meta = append(meta, fmt.Sprintf("%d %s", c, plural(c, "episode", "episodes")))
		}
		if sid := strings.TrimSpace(jf.GetString(m, "Id")); sid != "" {
			meta = append(meta, "season_id="+sid)
		}
		if ud := jf.ToMap(m["UserData"]); ud != nil {
			if _, ok := ud["Played"]; ok && ud["Played"] != nil {
				if jf.GetBool(ud, "Played") {
					meta = append(meta, "played: true")
				} else if rawUnplayed, hasUnplayed := ud["UnplayedItemCount"]; hasUnplayed && rawUnplayed != nil {
					meta = append(meta, fmt.Sprintf("played: false, unplayed: %d", jf.GetInt(ud, "UnplayedItemCount")))
				} else {
					meta = append(meta, "played: false")
				}
			}
		}
		if len(meta) > 0 {
			label = fmt.Sprintf("%s (%s)", label, strings.Join(meta, ", "))
		}
		parts = append(parts, label)
	}
	if len(parts) == 0 {
		return "none in library"
	}
	return strings.Join(parts, "; ")
}

func validateTVShowsParams(args jf.TVShowsInput) (*bool, *mcp.CallToolResult) {
	if args.Limit < 0 {
		return nil, jf.ErrResult("limit must be between 1 and %d (got %d).", jf.MaxLimitCap, args.Limit)
	}
	if args.StartIndex != nil && *args.StartIndex < 0 {
		return nil, jf.ErrResult("start_index must be 0 or greater (got %d).", *args.StartIndex)
	}
	if args.SeasonNumber != nil && *args.SeasonNumber < 0 {
		return nil, jf.ErrResult("season_number must be 0 or greater (0 for Specials, 1 for Season 1; got %d).", *args.SeasonNumber)
	}
	rewatch := args.EnableRewatching
	if rewatch == nil {
		rewatch = args.Rewatching
	} else if args.Rewatching != nil && *args.EnableRewatching != *args.Rewatching {
		return nil, jf.ErrResult("Conflicting enable_rewatching and rewatching values; pass enable_rewatching only.")
	}
	switch args.Action {
	case "seasons":
		var stray []string
		if args.SeasonNumber != nil {
			stray = append(stray, "season_number")
		}
		if strings.TrimSpace(args.SeasonID) != "" {
			stray = append(stray, "season_id")
		}
		if strings.TrimSpace(args.ParentID) != "" {
			stray = append(stray, "parent_id")
		}
		if rewatch != nil {
			stray = append(stray, "enable_rewatching")
		}
		if strings.TrimSpace(args.NextUpDateCutoff) != "" {
			stray = append(stray, "next_up_date_cutoff")
		}
		if args.EnableResumable != nil {
			stray = append(stray, "enable_resumable")
		}
		if args.StartIndex != nil || args.Limit != 0 {
			stray = append(stray, "limit/start_index")
		}
		if len(stray) > 0 {
			return nil, jf.ErrResult("Parameter(s) %s do not apply to action='seasons'; omit them.", strings.Join(stray, ", "))
		}
	case "episodes":
		var stray []string
		if strings.TrimSpace(args.ParentID) != "" {
			stray = append(stray, "parent_id")
		}
		if rewatch != nil {
			stray = append(stray, "enable_rewatching")
		}
		if strings.TrimSpace(args.NextUpDateCutoff) != "" {
			stray = append(stray, "next_up_date_cutoff")
		}
		if args.EnableResumable != nil {
			stray = append(stray, "enable_resumable")
		}
		if len(stray) > 0 {
			return nil, jf.ErrResult("Parameter(s) %s apply only to action='next_up', not action='episodes'.", strings.Join(stray, ", "))
		}
	case "next_up":
		if args.SeasonNumber != nil || strings.TrimSpace(args.SeasonID) != "" {
			return nil, jf.ErrResult("season_number and season_id apply only to action='episodes', not action='next_up'.")
		}
		if cutoff := strings.TrimSpace(args.NextUpDateCutoff); cutoff != "" {
			if len(cutoff) < 10 || cutoff[4] != '-' || cutoff[7] != '-' {
				return nil, jf.ErrResult("next_up_date_cutoff %q must start with YYYY-MM-DD.", args.NextUpDateCutoff)
			}
		}
	}
	return rewatch, nil
}

func RegisterMediaTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if enabled("jellyfin_tv_shows", AnnotReadOnly) {
		tvActions := MultiActionCatalogs["jellyfin_tv_shows"]
		tvSchema := jf.WithEnums[jf.TVShowsInput](map[string][]any{
			"action": tvActions.AllEnum(),
		})
		jf.WithPropBounds(tvSchema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
		for _, field := range []string{"start_index", "season_number"} {
			jf.WithPropBounds(tvSchema, field, jf.Ptr(0.0), nil)
		}
		mcp.AddTool(server, &mcp.Tool{
			Name:         "jellyfin_tv_shows",
			Title:        "TV Shows",
			InputSchema:  tvSchema,
			OutputSchema: jf.SchemaFor[jf.TVShowsOutput](),
			Description: "List library seasons of a TV series (with episode_count and per-user played/unplayed_count), episodes across all seasons or one season (with optional season_number [0 = Specials], season_id, limit/start_index paging, exact resume position, last_played, favorite, and multi-episode episode_number_end), or next-up TV episodes. " +
				"Pass a series title or 32-hex ID directly in series_id without calling jellyfin_search first. " +
				"Seasons and episodes reflect your Jellyfin library only (virtual placeholders carry missing=true; use jellyfin_browse with type='Episode' and is_missing=true for library-wide missing-episode checks, and for per-season disk usage pass a season's id as parent_id to jellyfin_analytics action='library_size' with type='Episode'). " +
				"next_up (also on jellyfin_recommendations action='next_up' with identical parent_id, enable_rewatching, next_up_date_cutoff, enable_resumable, and start_index options) covers TV episodes only in recent-activity order, includes resumable in-progress episodes (next_up_state='in_progress', 'unstarted', or 'rewatch'), and excludes movies (use jellyfin_recommendations action='resume', or jellyfin_sessions action='resume' if enabled, for in-progress movies) and unaired episodes (use jellyfin_recommendations action='upcoming').",
			Annotations: AnnotReadOnly,
		}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.TVShowsInput) (*mcp.CallToolResult, *jf.TVShowsOutput, error) {
			switch args.Action {
			case "seasons", "episodes", "next_up":
			default:
				return tvActions.InvalidActionErr(args.Action), nil, nil
			}
			rewatch, paramErr := validateTVShowsParams(args)
			if paramErr != nil {
				return paramErr, nil, nil
			}
			userID, err := jf.EffectiveUserID(ctx, client, args.UserID)
			if err != nil {
				return resolveUserErrResult(err, enabled), nil, nil
			}
			userSuffix := ""
			userLabel := strings.TrimSpace(args.UserID)
			if userLabel != "" {
				userSuffix = fmt.Sprintf(" (watch state for user '%s')", userLabel)
			} else {
				userLabel = jf.CallerUserName(client, userID)
			}
			scopeUserSuffix := fmt.Sprintf(" (watch state for user '%s'; pass user_id for another user)", userLabel)

			switch args.Action {
			case "seasons":
				return handleTVSeasons(ctx, client, args, userID, userSuffix, scopeUserSuffix)
			case "episodes":
				return handleTVEpisodes(ctx, req, client, args, userID, userSuffix, scopeUserSuffix)
			case "next_up":
				return handleTVNextUp(ctx, client, args, userID, rewatch, scopeUserSuffix)
			default:
				return tvActions.InvalidActionErr(args.Action), nil, nil
			}
		})
	}

	registerMusicTool(server, client, enabled)
}

func handleTVSeasons(ctx context.Context, client jf.Client, args jf.TVShowsInput, userID, userSuffix, scopeUserSuffix string) (*mcp.CallToolResult, *jf.TVShowsOutput, error) {
	if strings.TrimSpace(args.SeriesID) == "" {
		return jf.ErrResult("series_id is required for 'seasons' action. Pass a series name or ID directly, or use jellyfin_search with type 'Series'."), nil, nil
	}
	res, err := fetchSeriesSeasons(ctx, client, userID, args.SeriesID, "ChildCount,LocationType")
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	seasons := make([]jf.SeasonInfo, 0, len(res.items))
	for _, raw := range res.items {
		m := jf.ToMap(raw)
		s := jf.SeasonInfo{
			ID:           jf.GetString(m, "Id"),
			Name:         jf.GetString(m, "Name"),
			SeasonNumber: jf.GetInt(m, "IndexNumber"),
			EpisodeCount: jf.GetInt(m, "ChildCount"),
			Missing:      strings.EqualFold(jf.GetString(m, "LocationType"), "Virtual"),
		}
		if ud := jf.ToMap(m["UserData"]); ud != nil {
			if _, ok := ud["Played"]; ok && ud["Played"] != nil {
				played := jf.GetBool(ud, "Played")
				s.Played = &played
			}
			if _, ok := ud["UnplayedItemCount"]; ok && ud["UnplayedItemCount"] != nil {
				unplayed := jf.GetInt(ud, "UnplayedItemCount")
				s.UnplayedCount = &unplayed
			}
			if _, ok := ud["PlayedPercentage"]; ok && ud["PlayedPercentage"] != nil {
				pct := math.Round(jf.GetFloat(ud, "PlayedPercentage")*10) / 10
				s.PlayedPercent = &pct
			}
		}
		seasons = append(seasons, s)
	}
	total := len(seasons)
	notes := []string{
		fmt.Sprintf("Tool limitation: jellyfin_tv_shows does not expose Jellyfin's missing-season flag (isMissing); this is a limitation of this MCP tool, not Jellyfin (Jellyfin's web UI can show missing seasons when enabled). Lists only seasons present in your Jellyfin library for '%s'%s (virtual placeholders carry missing=true when present; for a season's disk usage, pass its id as parent_id to jellyfin_analytics action='library_size' with type='Episode'); do not guess missing seasons from numbering gaps or outside knowledge, and do not suggest external streaming sites.", res.seriesName, userSuffix),
	}
	return nil, &jf.TVShowsOutput{
		ActionScope: fmt.Sprintf("seasons in library for '%s' (%s)%s: %d", res.seriesName, res.seriesID, scopeUserSuffix, total),
		Series:      &jf.SeriesRef{ID: res.seriesID, Name: res.seriesName},
		TotalCount:  &total,
		Shown:       &total,
		Seasons:     &seasons,
		Notes:       notes,
	}, nil
}

func handleTVEpisodes(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.TVShowsInput, userID, userSuffix, scopeUserSuffix string) (*mcp.CallToolResult, *jf.TVShowsOutput, error) {
	if strings.TrimSpace(args.SeriesID) == "" {
		return jf.ErrResult("series_id is required for 'episodes' action. Pass a series name or ID directly, or use jellyfin_search with type 'Series'."), nil, nil
	}

	jf.ReportProgress(ctx, req, 0, 2, "Resolving series...")
	resolvedID, seriesItem, err := jf.ResolveSeries(ctx, client, userID, strings.TrimSpace(args.SeriesID))
	if err != nil {
		return jf.ResolveErrResult(err), nil, nil
	}
	seriesName := jf.GetString(seriesItem, "Name")
	if seriesName == "" {
		seriesName = strings.TrimSpace(args.SeriesID)
	}

	rawSeasonID := strings.TrimSpace(args.SeasonID)
	var targetSeasonID string
	var matchedSeasonNum *int
	seasonScope := "all library seasons"
	if args.SeasonNumber != nil || rawSeasonID != "" {
		seasonRes, sErr := fetchSeriesSeasons(ctx, client, userID, resolvedID, "ChildCount")
		if sErr != nil {
			return jf.ResolveErrResult(sErr), nil, nil
		}
		seasonItems := seasonRes.items
		if rawSeasonID != "" {
			normTarget := jf.NormalizeID(rawSeasonID)
			for _, s := range seasonItems {
				m := jf.ToMap(s)
				sid := strings.TrimSpace(jf.GetString(m, "Id"))
				if sid != "" && (strings.EqualFold(sid, rawSeasonID) || (normTarget != "" && jf.NormalizeID(sid) == normTarget)) {
					targetSeasonID = sid
					if _, hasIdx := m["IndexNumber"]; hasIdx && m["IndexNumber"] != nil {
						n := jf.GetInt(m, "IndexNumber")
						matchedSeasonNum = &n
					}
					break
				}
			}
			if targetSeasonID == "" {
				return jf.ErrResult("season_id %q does not match any season in your Jellyfin library for '%s' (seasons in library: %s). Call action='seasons' to inspect valid season IDs and numbers.", rawSeasonID, seriesName, formatAvailableSeasonsSummary(seasonItems)), nil, nil
			}
			if args.SeasonNumber != nil && matchedSeasonNum != nil && *args.SeasonNumber != *matchedSeasonNum {
				return jf.ErrResult("Conflicting season_id %q (Season %d) and season_number=%d for '%s'; pass only one or ensure they match.", rawSeasonID, *matchedSeasonNum, *args.SeasonNumber, seriesName), nil, nil
			}
		} else if args.SeasonNumber != nil {
			for _, s := range seasonItems {
				m := jf.ToMap(s)
				if _, hasIdx := m["IndexNumber"]; hasIdx && m["IndexNumber"] != nil && jf.GetInt(m, "IndexNumber") == *args.SeasonNumber {
					targetSeasonID = jf.GetString(m, "Id")
					n := *args.SeasonNumber
					matchedSeasonNum = &n
					break
				}
			}
			if targetSeasonID == "" {
				return jf.ErrResult("Season %d is not in your Jellyfin library for '%s'%s (seasons in library: %s). Tool limitation: jellyfin_tv_shows does not expose Jellyfin's missing-episode or missing-season flag (isMissing); state plainly in your answer that this MCP tool (not Jellyfin) cannot check Jellyfin's missing-episode metadata. Because Season %d is absent from the library, watch completion for Season %d cannot be determined (state that completion cannot be verified because Season %d is not in the library rather than saying the user has not finished it), and do not guess missing episode counts or offer to add files or start playback.", *args.SeasonNumber, seriesName, userSuffix, formatAvailableSeasonsSummary(seasonItems), *args.SeasonNumber, *args.SeasonNumber, *args.SeasonNumber), nil, nil
			}
		}
		if matchedSeasonNum != nil {
			seasonScope = fmt.Sprintf("Season %d", *matchedSeasonNum)
		} else {
			seasonScope = fmt.Sprintf("season_id %s", targetSeasonID)
		}
	}

	jf.ReportProgress(ctx, req, 1, 2, "Fetching episodes...")
	params := url.Values{
		"UserId": {userID},
		"Fields": {"Overview,LocationType"},
	}
	if targetSeasonID != "" {
		params.Set("SeasonId", targetSeasonID)
	} else if args.SeasonNumber != nil {
		params.Set("Season", strconv.Itoa(*args.SeasonNumber))
	}

	startIdx := 0
	if args.StartIndex != nil {
		startIdx = *args.StartIndex
	}
	maxItems := jf.MaxLimitCap
	if args.Limit > 0 {
		maxItems = min(args.Limit, jf.MaxLimitCap)
	}

	endpoint := fmt.Sprintf("/Shows/%s/Episodes", jf.SanitizeID(resolvedID))
	var rawItems []any
	var total int
	if startIdx > 0 || args.Limit > 0 {
		if startIdx > 0 {
			params.Set("StartIndex", strconv.Itoa(startIdx))
		}
		params.Set("Limit", strconv.Itoa(maxItems))
		var result map[string]any
		if err := client.Get(ctx, endpoint, params, &result); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
		rawItems = jf.ToSlice(result["Items"])
		total = jf.GetInt(result, "TotalRecordCount")
		if total < startIdx+len(rawItems) {
			total = startIdx + len(rawItems)
		}
	} else {
		rawItems, total, err = jf.FetchAllPages(ctx, client, endpoint, params, maxItems)
		if err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
	}

	episodes := make([]jf.EpisodeInfo, 0, len(rawItems))
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		item := jf.MediaItemFrom(m)
		seasonNum := 0
		if item.ParentIndexNumber != nil {
			seasonNum = *item.ParentIndexNumber
		} else if matchedSeasonNum != nil {
			seasonNum = *matchedSeasonNum
		}
		var epNumPtr *int
		if item.IndexNumber != nil {
			v := *item.IndexNumber
			epNumPtr = &v
		}
		var epEndPtr *int
		if _, hasEnd := m["IndexNumberEnd"]; hasEnd && m["IndexNumberEnd"] != nil {
			endNum := jf.GetInt(m, "IndexNumberEnd")
			epEndPtr = &endNum
		}
		epCode := item.EpisodeCode
		if epCode == "" && epNumPtr != nil && *epNumPtr >= 0 && seasonNum >= 0 {
			epCode = fmt.Sprintf("S%02dE%02d", seasonNum, *epNumPtr)
		}
		if epCode != "" && epEndPtr != nil && epNumPtr != nil && *epEndPtr > *epNumPtr {
			epCode = fmt.Sprintf("%s-E%02d", epCode, *epEndPtr)
		}
		var pos, lastPlayed string
		if ud := jf.ToMap(m["UserData"]); ud != nil {
			if posTicks := jf.GetInt64(ud, "PlaybackPositionTicks"); posTicks > 0 {
				pos = jf.FormatClockTicks(posTicks)
			}
		}
		if lp := jf.LastPlayedOf(m); lp != "" {
			lastPlayed = jf.LocalDateTime(lp)
		}
		episodes = append(episodes, jf.EpisodeInfo{
			ID:                item.ID,
			Name:              item.Name,
			SeasonNumber:      seasonNum,
			EpisodeNumber:     epNumPtr,
			EpisodeNumberEnd:  epEndPtr,
			EpisodeCode:       epCode,
			AirsBeforeSeason:  jf.GetIntPtr(m, "AirsBeforeSeasonNumber"),
			AirsBeforeEpisode: jf.GetIntPtr(m, "AirsBeforeEpisodeNumber"),
			AirsAfterSeason:   jf.GetIntPtr(m, "AirsAfterSeasonNumber"),
			Missing:           strings.EqualFold(jf.GetString(m, "LocationType"), "Virtual"),
			Overview:          jf.Truncate(item.Overview, jf.SummaryMaxLen),
			CommunityRating:   item.CommunityRating,
			RuntimeMinutes:    item.RuntimeMinutes,
			Played:            item.Played,
			Favorite:          item.Favorite,
			Progress:          item.Progress,
			Position:          pos,
			LastPlayed:        lastPlayed,
			PremiereDate:      jf.Truncate(jf.GetString(m, "PremiereDate"), jf.DateOnlyLen),
		})
	}
	shown := len(episodes)
	var nextStart *int
	if next := startIdx + shown; next < total && shown > 0 {
		nextStart = &next
	}
	notes := []string{
		fmt.Sprintf("Tool limitation: jellyfin_tv_shows does not expose Jellyfin's missing-episode flag (isMissing); this is a limitation of this MCP tool, not Jellyfin. Lists %s episodes present in your Jellyfin library for '%s'%s (showing %d of %d from start_index=%d; virtual placeholders carry missing=true when present); episodes missing after the last library episode cannot be verified here.", seasonScope, seriesName, userSuffix, shown, total, startIdx),
	}
	if startIdx == 0 {
		notes = append(notes, moreNote(shown, total, maxItems, "increase limit or pass start_index")...)
	} else if nextStart != nil {
		notes = append(notes, fmt.Sprintf("Showing %d episodes from start_index=%d of %d total; pass start_index=%d for the next page.", shown, startIdx, total, *nextStart))
	}
	if args.Limit > jf.MaxLimitCap {
		notes = append(notes, fmt.Sprintf("limit was clamped from %d to %d.", args.Limit, jf.MaxLimitCap))
	}
	return nil, &jf.TVShowsOutput{
		ActionScope:    fmt.Sprintf("episodes (%s) for '%s' (%s)%s: showing %d of %d (start_index=%d)", seasonScope, seriesName, resolvedID, scopeUserSuffix, shown, total, startIdx),
		Series:         &jf.SeriesRef{ID: resolvedID, Name: seriesName},
		TotalCount:     &total,
		Shown:          &shown,
		NextStartIndex: nextStart,
		Episodes:       &episodes,
		Notes:          notes,
	}, nil
}

func handleTVNextUp(ctx context.Context, client jf.Client, args jf.TVShowsInput, userID string, rewatch *bool, scopeUserSuffix string) (*mcp.CallToolResult, *jf.TVShowsOutput, error) {
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	var libID, libName string
	if strings.TrimSpace(args.ParentID) != "" {
		var pErr error
		libID, libName, pErr = resolveLibraryOrParent(ctx, client, userID, args.ParentID)
		if pErr != nil {
			return jf.ErrResult("Invalid parent_id: %v", pErr), nil, nil
		}
		if libName == "" && libID != "" {
			libName = strings.TrimSpace(args.ParentID)
		}
	}
	var resolvedSeries string
	var seriesItem map[string]any
	var seriesRef *jf.SeriesRef
	if strings.TrimSpace(args.SeriesID) != "" {
		var err error
		resolvedSeries, seriesItem, err = jf.ResolveSeries(ctx, client, userID, args.SeriesID)
		if err != nil {
			return jf.ResolveErrResult(err), nil, nil
		}
		sName := jf.GetString(seriesItem, "Name")
		if sName == "" {
			sName = strings.TrimSpace(args.SeriesID)
		}
		seriesRef = &jf.SeriesRef{ID: resolvedSeries, Name: sName}
	}
	items, total, err := jf.FetchNextUp(ctx, client, jf.NextUpOptions{
		UserID:           userID,
		SeriesID:         resolvedSeries,
		ParentID:         libID,
		StartIndex:       args.StartIndex,
		Limit:            maxItems,
		EnableRewatching: rewatch,
		EnableResumable:  args.EnableResumable,
		NextUpDateCutoff: args.NextUpDateCutoff,
		IncludeOverview:  true,
	})
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	shown := len(items)
	startIdx := 0
	if args.StartIndex != nil {
		startIdx = *args.StartIndex
	}
	var nextStart *int
	if next := startIdx + shown; next < total && shown > 0 {
		nextStart = &next
	}
	notes := moreNote(shown, total, maxItems, "pass a series_id")
	if args.Limit > jf.MaxLimitCap {
		notes = append(notes, fmt.Sprintf("limit was clamped from %d to %d.", args.Limit, jf.MaxLimitCap))
	}
	if libName != "" {
		notes = append(notes, fmt.Sprintf("Scoped to library '%s' (%s).", libName, libID))
	}
	if rewatch != nil && *rewatch {
		notes = append(notes, "enable_rewatching=true: includes completed series eligible for rewatching (rows with next_up_state='rewatch' are rewatch episodes; keep returned recent-activity order).")
	}
	if cutoff := strings.TrimSpace(args.NextUpDateCutoff); cutoff != "" {
		notes = append(notes, fmt.Sprintf("Filtered by next_up_date_cutoff=%s.", cutoff))
	}
	if resolvedSeries != "" {
		seriesLabel := seriesRef.Name
		var remaining *int
		if ud := jf.ToMap(seriesItem["UserData"]); ud != nil {
			if rawUnplayed, ok := ud["UnplayedItemCount"]; ok && rawUnplayed != nil {
				n := jf.GetInt(ud, "UnplayedItemCount")
				remaining = &n
			}
		}
		if len(items) == 0 {
			notes = append(notes, fmt.Sprintf("No unplayed or in-progress episodes remain in your Jellyfin library for '%s' (caught up on library episodes; check jellyfin_recommendations action='upcoming' for unaired episodes).", seriesLabel))
		} else {
			ep := items[0]
			epDesc := fmt.Sprintf("'%s'", ep.Name)
			if ep.ParentIndexNumber != nil && ep.IndexNumber != nil {
				epDesc = fmt.Sprintf("Season %d, Episode %d (S%02dE%02d) '%s'", *ep.ParentIndexNumber, *ep.IndexNumber, *ep.ParentIndexNumber, *ep.IndexNumber, ep.Name)
			}
			if remaining != nil {
				notes = append(notes, fmt.Sprintf("next_up returns only the single next episode per series: %s. %d unplayed library %s in '%s'.", epDesc, *remaining, plural(*remaining, "episode remains", "episodes remain"), seriesLabel))
			} else {
				notes = append(notes, fmt.Sprintf("next_up returns only the single next episode per series: %s (total remaining unplayed count is not included here).", epDesc))
			}
		}
	}
	libScope := "all libraries"
	if libName != "" {
		libScope = fmt.Sprintf("library '%s'", libName)
	}
	return nil, &jf.TVShowsOutput{
		ActionScope:    fmt.Sprintf("TV next_up (%s)%s: showing %d of %d episodes in recent-activity order (TV only; excludes movies and unaired episodes)", libScope, scopeUserSuffix, shown, total),
		Series:         seriesRef,
		TotalCount:     &total,
		Shown:          &shown,
		NextStartIndex: nextStart,
		NextUp:         &items,
		Notes:          notes,
	}, nil
}
