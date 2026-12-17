package tools

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

const defaultRecentlyAddedTypes = "Movie,Episode,Audio,MusicVideo,Video,Book,AudioBook"

func roundBytesUnit(bytes, unit int64) float64 {
	if bytes <= 0 || unit <= 0 {
		return 0
	}
	return math.Round(float64(bytes)/float64(unit)*100) / 100
}

func RegisterAnalyticsTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_analytics", AnnotReadOnly) {
		return
	}
	analyticsActions := MultiActionCatalogs["jellyfin_analytics"]
	inSchema := jf.WithEnums[jf.AnalyticsInput](map[string][]any{
		"action": analyticsActions.AllEnum(),
	})
	jf.WithPropBounds(inSchema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
	jf.WithPropBounds(inSchema, "days", jf.Ptr(1.0), jf.Ptr(3650.0))
	jf.WithPropBounds(inSchema, "min_width", jf.Ptr(1.0), nil)

	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_analytics",
		Title:        "Analytics",
		InputSchema:  inSchema,
		OutputSchema: jf.SchemaFor[jf.AnalyticsOutput](),
		Description:  "Read-only library reports (optional filters: is_4k, is_hd, min_width, years, genres, is_played, has_subtitles, subtitle_languages). Actions: library_stats (on-disk counts; check browse is_missing=true for missing episodes), library_size (media storage and runtime_hours by type, not free disk space; pass type='Movie,Episode' for movie+TV totals, never Series; pass is_4k=true for 4K space, is_played=false for unplayed space, or parent_id=<Season/Series ID> with type='Episode'), size_report (largest titles with video_codec, resolution, video_range, played; default Series, pass type='Movie', video_codec='h264', or video_range='HDR' with limit=500), codec_report (codec/HDR/resolution counts, plus title lists when video_codec or video_range is set; no TV device-profile check), never_played (unstarted items for one user_id, not household-wide; use jellyfin_browse for genre/decade/rating filters), recently_added (playable items since local midnight N days ago; use browse group_by_series=true for TV shows), duplicate_check (duplicates with path/size/resolution/library plus merged_versions).",
		Annotations:  AnnotReadOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.AnalyticsInput) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
		return handleJellyfinAnalytics(ctx, req, client, enabled, args)
	})
}

type analyticsContext struct {
	client                      jf.Client
	enabled                     func(string, *mcp.ToolAnnotations) bool
	args                        jf.AnalyticsInput
	userID, callerUser, libName string
	scopeWhere                  string
	codecTokens, rangeTokens    []string
	hasCodecOrRange             bool
	dedupStreamJoin             bool
	applyItemFilters            func(url.Values)
	filterLabels                []string
	codecType, sizeTypesCSV     string
	sizeTypes, catalogTypes     []string
	catalogCSV                  string
}

func (ac *analyticsContext) itemParams(userID, includeTypes, fields string, disableUserData bool) url.Values {
	p := url.Values{
		"UserId":           {userID},
		"IncludeItemTypes": {includeTypes},
		"IsMissing":        {"false"},
		"Recursive":        {"true"},
		"EnableImages":     {"false"},
	}
	if fields != "" {
		p.Set("Fields", fields)
	}
	if disableUserData {
		p.Set("EnableUserData", "false")
	}
	if ac.args.ParentID != "" {
		p.Set("ParentId", ac.args.ParentID)
	}
	ac.applyItemFilters(p)
	return p
}

func (ac *analyticsContext) eachItem(ctx context.Context, req *mcp.CallToolRequest, params url.Values, progressMsg func(int) string, fn func(map[string]any)) error {
	var seen map[string]bool
	if ac.dedupStreamJoin {
		seen = make(map[string]bool)
	}
	_, err := jf.EachPage(ctx, ac.client, "/Items", params, func(page int, items []map[string]any) {
		if progressMsg != nil {
			jf.ReportProgress(ctx, req, float64(page-1), 0, progressMsg(page))
		}
		for _, m := range items {
			if seen != nil {
				if id := jf.GetString(m, "Id"); id != "" {
					if seen[id] {
						continue
					}
					seen[id] = true
				}
			}
			fn(m)
		}
	})
	return err
}

type itemSourceSummary struct {
	matched, hasSources           bool
	bytes                         int64
	files, sizeless               int
	resList, codecList, rangeList []string
}

func (ac *analyticsContext) summarizeItemSources(m map[string]any, collectAttrs bool, onSource func(map[string]any)) itemSourceSummary {
	sources := jf.ToSlice(m["MediaSources"])
	out := itemSourceSummary{hasSources: len(sources) > 0}
	for _, src := range sources {
		sm := jf.ToMap(src)
		if sm == nil || !sourceMatchesAnalyticsStreamFilters(sm, m, ac.args.Is4K, ac.codecTokens, ac.rangeTokens) {
			continue
		}
		out.matched = true
		if sz := jf.GetInt64(sm, "Size"); sz > 0 {
			out.bytes += sz
			out.files++
		} else {
			out.sizeless++
		}
		if collectAttrs {
			res, vCodec, vRange := extractSourceStreamAttrs(sm, m)
			out.resList = appendUnique(out.resList, res)
			out.codecList = appendUnique(out.codecList, vCodec)
			out.rangeList = appendUnique(out.rangeList, vRange)
		}
		if onSource != nil {
			onSource(sm)
		}
	}
	return out
}

func handleJellyfinAnalytics(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.AnalyticsInput) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
	ac, errRes := prepareAnalyticsContext(ctx, client, enabled, args)
	if errRes != nil {
		return errRes, nil, nil
	}
	switch args.Action {
	case "library_stats":
		return handleAnalyticsLibraryStats(ctx, ac)
	case "library_size":
		return handleAnalyticsLibrarySize(ctx, req, ac)
	case "size_report":
		return handleAnalyticsSizeReport(ctx, req, ac)
	case "codec_report":
		return handleAnalyticsCodecReport(ctx, req, ac)
	case "never_played":
		return handleAnalyticsNeverPlayed(ctx, req, ac)
	case "recently_added":
		return handleAnalyticsRecentlyAdded(ctx, ac)
	case "duplicate_check":
		return handleAnalyticsDuplicateCheck(ctx, req, ac)
	default:
		return MultiActionCatalogs["jellyfin_analytics"].InvalidActionErr(args.Action), nil, nil
	}
}

func prepareAnalyticsContext(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.AnalyticsInput) (*analyticsContext, *mcp.CallToolResult) {
	analyticsActions := MultiActionCatalogs["jellyfin_analytics"]
	if !analyticsActions.Has(args.Action) {
		return nil, analyticsActions.InvalidActionErr(args.Action)
	}
	if args.Action != "never_played" && strings.TrimSpace(args.UserID) != "" {
		return nil, jf.ErrResult("user_id is only supported for never_played; other jellyfin_analytics actions report catalog totals across libraries visible to the connected account (use jellyfin_browse with user_id for per-user library views).")
	}
	if args.Action != "recently_added" && args.Days != 0 {
		return nil, jf.ErrResult("days is only supported for recently_added; omit days for %s.", args.Action)
	}
	codecTokens := splitFilterTokens(args.VideoCodec)
	rangeTokens := splitFilterTokens(args.VideoRange)
	hasCodecOrRange := len(codecTokens) > 0 || len(rangeTokens) > 0
	if hasCodecOrRange && args.Action != "library_size" && args.Action != "size_report" && args.Action != "codec_report" {
		return nil, jf.ErrResult("video_codec and video_range are only supported for library_size, size_report, and codec_report, not %s.", args.Action)
	}
	if (args.Action == "library_stats" || args.Action == "library_size" || (args.Action == "codec_report" && !hasCodecOrRange)) && args.Limit != 0 {
		return nil, jf.ErrResult("limit is not supported for %s, which aggregates the whole library; omit limit.", args.Action)
	}
	applyItemFilters, filterLabels, filterErr := prepareAnalyticsItemFilters(ctx, client, args, codecTokens, rangeTokens)
	if filterErr != nil {
		return nil, filterErr
	}

	ac := &analyticsContext{
		client:           client,
		enabled:          enabled,
		args:             args,
		codecTokens:      codecTokens,
		rangeTokens:      rangeTokens,
		hasCodecOrRange:  hasCodecOrRange,
		dedupStreamJoin:  args.Is4K != nil || args.IsHD != nil || args.HasSubtitles != nil || strings.TrimSpace(args.SubtitleLanguages) != "",
		applyItemFilters: applyItemFilters,
		filterLabels:     filterLabels,
	}

	var errRes *mcp.CallToolResult
	switch args.Action {
	case "codec_report":
		ac.codecType, errRes = codecReportType(args.Type)
	case "library_size":
		ac.sizeTypes, errRes = librarySizeTypes(args.Type)
	case "size_report":
		ac.sizeTypes, ac.sizeTypesCSV, errRes = sizeReportTypes(args.Type)
	case "library_stats":
		ac.catalogTypes, _, errRes = analyticsCatalogTypes(args.Type, args.Action, []string{"Movie", "Series", "Episode", "Audio", "MusicAlbum", "MusicArtist", "MusicVideo", "Book", "BoxSet"})
	case "never_played":
		_, ac.catalogCSV, errRes = analyticsCatalogTypes(args.Type, args.Action, []string{"Movie", "Episode"})
	case "recently_added":
		_, ac.catalogCSV, errRes = analyticsCatalogTypes(args.Type, args.Action, strings.Split(defaultRecentlyAddedTypes, ","))
	case "duplicate_check":
		_, ac.catalogCSV, errRes = analyticsCatalogTypes(args.Type, args.Action, []string{"Movie"})
	}
	if errRes != nil {
		return nil, errRes
	}

	userID, err := client.GetUserID(ctx)
	if err != nil {
		return nil, apiErr("resolve connected user", err)
	}
	ac.userID = userID
	ac.callerUser = jf.CallerUserName(client, userID)

	if strings.TrimSpace(args.ParentID) != "" {
		resolvedParent, resolvedName, parentErr := resolveAnalyticsParent(ctx, client, userID, args.ParentID)
		if parentErr != nil {
			return nil, parentErr
		}
		ac.args.ParentID = resolvedParent
		ac.libName = resolvedName
	}

	ac.scopeWhere = fmt.Sprintf("libraries visible to '%s'", ac.callerUser)
	if ac.libName != "" {
		ac.scopeWhere = fmt.Sprintf("library '%s' (visible to '%s')", ac.libName, ac.callerUser)
	} else if ac.args.ParentID != "" {
		ac.scopeWhere = fmt.Sprintf("parent_id '%s' (visible to '%s')", ac.args.ParentID, ac.callerUser)
	}
	if len(filterLabels) > 0 {
		ac.scopeWhere += fmt.Sprintf(" filtered by %s", strings.Join(filterLabels, ", "))
	}
	return ac, nil
}

func handleAnalyticsLibraryStats(ctx context.Context, ac *analyticsContext) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
	stats := make([]jf.TypeCount, 0, len(ac.catalogTypes))
	var unread []string
	for _, t := range ac.catalogTypes {
		if err := ctx.Err(); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
		params := ac.itemParams(ac.userID, t, "", true)
		params.Set("Limit", "0")
		var result map[string]any
		if err := ac.client.Get(ctx, "/Items", params, &result); err != nil {
			if ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
			}
			unread = append(unread, fmt.Sprintf("%s (%v)", t, err))
			continue
		}
		if count := jf.GetInt(result, "TotalRecordCount"); count > 0 {
			stats = append(stats, jf.TypeCount{Type: t, Count: count})
		}
	}
	out := &jf.AnalyticsOutput{
		Action:      ac.args.Action,
		ActionScope: fmt.Sprintf("on-disk item counts by type across %s (IsMissing=false)", ac.scopeWhere),
		User:        ac.callerUser,
		Library:     ac.libName,
		Stats:       &stats,
		UnreadTypes: unread,
	}
	if len(unread) > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("Counts could not be read for: %s. They are missing from stats, not zero.", strings.Join(unread, "; ")))
	}
	out.Notes = append(out.Notes, fmt.Sprintf("Scope: %s. Container types (Series, Season, MusicAlbum, MusicArtist, BoxSet) group items that also appear under leaf types (Movie, Episode, Audio), so do not add container and leaf counts together into one combined item total. For summed runtime hours, call action=library_size.", ac.scopeWhere))
	if slices.ContainsFunc(stats, func(c jf.TypeCount) bool {
		return strings.EqualFold(c.Type, "Episode") || strings.EqualFold(c.Type, "Season")
	}) {
		out.Notes = append(out.Notes, "library_stats sets IsMissing=false, so counts cover on-disk library items only and exclude virtual missing-episode placeholders (call jellyfin_browse with type='Episode', is_missing=true, limit=1 to count virtual missing episodes).")
	}
	return nil, out, nil
}

func handleAnalyticsCodecReport(ctx context.Context, req *mcp.CallToolRequest, ac *analyticsContext) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
	params := ac.itemParams(ac.userID, ac.codecType, "MediaSources,Width,Height", !ac.hasCodecOrRange)
	dist := &jf.CodecDistribution{
		ItemType:    ac.codecType,
		VideoCodecs: make(map[string]int),
		AudioCodecs: make(map[string]int),
		Containers:  make(map[string]int),
		Resolutions: make(map[string]int),
		VideoRanges: make(map[string]int),
		BitDepths:   make(map[string]int),
	}
	type matchedItem struct {
		entry jf.SizeEntry
		bytes int64
	}
	var matched []matchedItem
	scannedAny := 0

	err := ac.eachItem(ctx, req, params, func(page int) string {
		return fmt.Sprintf("Scanning page %d...", page)
	}, func(m map[string]any) {
		scannedAny++
		sum := ac.summarizeItemSources(m, ac.hasCodecOrRange, func(sm map[string]any) {
			dist.TotalMediaSources++
			if c := jf.GetString(sm, "Container"); c != "" {
				dist.Containers[strings.ToLower(c)]++
			}
			tallySourceStreamCodecs(sm, ac.codecTokens, ac.rangeTokens, dist)
		})
		if sum.matched || (!ac.hasCodecOrRange && !sum.hasSources) {
			dist.TotalItems++
		}
		if ac.hasCodecOrRange && sum.matched {
			played, inProg := extractItemPlayFlags(m)
			matched = append(matched, matchedItem{
				bytes: sum.bytes,
				entry: buildSizeEntry(jf.GetString(m, "Name"), jf.GetString(m, "Id"), firstText(strings.TrimSpace(jf.GetString(m, "Type")), ac.codecType), sum.files, sum.bytes, sum.resList, sum.codecList, sum.rangeList, played, inProg),
			})
		}
	})
	if err != nil {
		if ac.args.ParentID != "" && jf.HasHTTPStatus(err, http.StatusBadRequest, http.StatusNotFound) {
			return jf.ErrResult("No library or folder with ID '%s' was found on this server. Use jellyfin_libraries to list valid library names and IDs.", ac.args.ParentID), nil, nil
		}
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	if scannedAny == 0 && ac.args.ParentID != "" {
		var parentItem map[string]any
		if pErr := ac.client.Get(ctx, fmt.Sprintf("/Items/%s", jf.SanitizeID(ac.args.ParentID)), url.Values{"UserId": {ac.userID}}, &parentItem); pErr != nil && jf.HasHTTPStatus(pErr, http.StatusBadRequest, http.StatusNotFound) {
			return jf.ErrResult("No library or folder with ID '%s' was found on this server. Use jellyfin_libraries to list valid library names and IDs.", ac.args.ParentID), nil, nil
		}
	}

	out := &jf.AnalyticsOutput{
		Action: ac.args.Action,
		ActionScope: fmt.Sprintf(
			"aggregate format counts for type=%s across %s (%d items, %d media source files, %d video streams, %d audio tracks; evaluates no TV or client device profile)",
			ac.codecType, ac.scopeWhere, dist.TotalItems, dist.TotalMediaSources, dist.TotalVideoStreams, dist.TotalAudioStreams,
		),
		User:        ac.callerUser,
		Library:     ac.libName,
		ItemType:    ac.codecType,
		CodecReport: dist,
	}
	if ac.hasCodecOrRange {
		sort.Slice(matched, func(i, j int) bool {
			if matched[i].bytes != matched[j].bytes {
				return matched[i].bytes > matched[j].bytes
			}
			return matched[i].entry.Name < matched[j].entry.Name
		})
		totalMatched := len(matched)
		limit := jf.ClampInt(ac.args.Limit, jf.MaxLimitCap, jf.MaxLimitCap)
		if len(matched) > limit {
			matched = matched[:limit]
		}
		matchedEntries := make([]jf.SizeEntry, len(matched))
		for i, mi := range matched {
			matchedEntries[i] = mi.entry
		}
		shown := len(matchedEntries)
		out.TotalCount, out.Shown, out.SizeReport = &totalMatched, &shown, &matchedEntries
		out.ActionScope = fmt.Sprintf(
			"filtered format counts and matching titles for type=%s across %s (%d matching items, showing %d; %d media source files, %d video streams, %d audio tracks; evaluates no TV or client device profile)",
			ac.codecType, ac.scopeWhere, totalMatched, shown, dist.TotalMediaSources, dist.TotalVideoStreams, dist.TotalAudioStreams,
		)
	}
	populateCodecReportNotes(out, ac, dist.TotalMediaSources)
	return nil, out, nil
}

func tallySourceStreamCodecs(sm map[string]any, codecTokens, rangeTokens []string, dist *jf.CodecDistribution) {
	for _, st := range jf.ToSlice(sm["MediaStreams"]) {
		stm := jf.ToMap(st)
		if stm == nil {
			continue
		}
		switch jf.GetString(stm, "Type") {
		case "Video":
			if len(codecTokens) > 0 && !matchesCodecTokens(jf.GetString(stm, "Codec"), codecTokens) {
				continue
			}
			if len(rangeTokens) > 0 && !matchesRangeTokens(jf.GetString(stm, "VideoRange"), jf.GetString(stm, "VideoRangeType"), rangeTokens) {
				continue
			}
			dist.TotalVideoStreams++
			if codec := jf.GetString(stm, "Codec"); codec != "" {
				dist.VideoCodecs[strings.ToLower(codec)]++
			}
			if w, h := jf.GetInt(stm, "Width"), jf.GetInt(stm, "Height"); w > 0 || h > 0 {
				dist.Resolutions[videoResolutionClass(w, h)]++
			}
			if vr := videoStreamRange(stm); vr != "" {
				dist.VideoRanges[vr]++
			}
			if bd := jf.GetInt(stm, "BitDepth"); bd > 0 {
				dist.BitDepths[fmt.Sprintf("%d-bit", bd)]++
			}
		case "Audio":
			dist.TotalAudioStreams++
			if codec := jf.GetString(stm, "Codec"); codec != "" {
				dist.AudioCodecs[strings.ToLower(codec)]++
			}
		}
	}
}

func populateCodecReportNotes(out *jf.AnalyticsOutput, ac *analyticsContext, totalSources int) {
	if totalSources == 0 && !ac.hasCodecOrRange && len(ac.filterLabels) == 0 && strings.TrimSpace(ac.args.Type) == "" {
		if ac.args.ParentID != "" {
			out.Notes = []string{"No Movie media files were found in this library (codec_report defaults to type=Movie). Pass type=Episode for a TV library or type=Audio for a music library."}
		} else {
			out.Notes = []string{"codec_report defaults to type=Movie, and no Movie media files were found. Pass type=Episode for TV episodes or type=Audio for music tracks."}
		}
		return
	}
	if totalSources <= 0 {
		return
	}
	if ac.hasCodecOrRange {
		out.Notes = append(out.Notes, "Matching items are listed in size_report sorted by file size descending (decimal size_mb and size_gb). containers counts matching media source files; video_codecs, resolutions, video_ranges, and bit_depths count matching video streams; audio_codecs counts audio tracks on matching sources. No tool evaluates transcoding compatibility against a specific TV or client device profile.")
		if out.Shown != nil && out.TotalCount != nil {
			out.Notes = append(out.Notes, moreNote(*out.Shown, *out.TotalCount, jf.ClampInt(ac.args.Limit, jf.MaxLimitCap, jf.MaxLimitCap), "narrow with parent_id, video_codec, or video_range")...)
		}
		return
	}
	out.Notes = []string{fmt.Sprintf(
		"containers counts media source files; video_codecs, resolutions, video_ranges, and bit_depths count video streams; audio_codecs counts every audio track across sources (not item count). Pass video_range (such as 'HDR' or 'DOVI') or video_codec (such as 'h264' or 'hevc') on codec_report or size_report (up to limit=%d) to list matching titles with video_range, video_codec, resolution, and size. No tool evaluates transcoding compatibility against a specific TV or client device profile.",
		jf.MaxLimitCap,
	)}
}

func handleAnalyticsNeverPlayed(ctx context.Context, req *mcp.CallToolRequest, ac *analyticsContext) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
	targetUser, targetUserName, err := jf.EffectiveUserWithName(ctx, ac.client, ac.args.UserID)
	if err != nil {
		return resolveUserErrResult(err, ac.enabled), nil, nil
	}
	maxItems := jf.ClampInt(ac.args.Limit, 50, jf.MaxLimitCap)
	includeTypes := ac.catalogCSV
	includesSeries := slices.ContainsFunc(strings.Split(includeTypes, ","), func(part string) bool {
		return strings.EqualFold(strings.TrimSpace(part), "Series")
	})
	var resumableSeries map[string]bool
	if includesSeries {
		resumableSeries = make(map[string]bool)
		resParams := url.Values{
			"UserId": {targetUser}, "IncludeItemTypes": {"Episode"}, "Filters": {"IsResumable"},
			"IsMissing": {"false"}, "Recursive": {"true"}, "EnableImages": {"false"},
		}
		if ac.args.ParentID != "" {
			resParams.Set("ParentId", ac.args.ParentID)
		}
		if _, err := jf.EachPage(ctx, ac.client, "/Items", resParams, func(_ int, eps []map[string]any) {
			for _, ep := range eps {
				if sid := jf.NormalizeID(jf.GetString(ep, "SeriesId")); sid != "" {
					resumableSeries[sid] = true
				}
			}
		}); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
	}

	params := ac.itemParams(targetUser, includeTypes, "DateCreated,Width,Height,RecursiveItemCount", false)
	params.Set("SortBy", "DateCreated")
	params.Set("SortOrder", "Descending")
	params.Set("IsPlayed", "false")

	var keptMaps []map[string]any
	total, excludedStarted := 0, 0
	if err := ac.eachItem(ctx, req, params, nil, func(m map[string]any) {
		if isStartedNeverPlayedCandidate(m, resumableSeries) {
			excludedStarted++
			return
		}
		total++
		if len(keptMaps) < maxItems {
			keptMaps = append(keptMaps, m)
		}
	}); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}

	items := make([]jf.MediaItem, 0, len(keptMaps))
	for _, m := range keptMaps {
		it := jf.MediaItemFrom(m)
		it.Overview = ""
		if dc := jf.GetString(m, "DateCreated"); dc != "" {
			it.DateAdded = jf.LocalDate(dc)
		}
		items = append(items, it)
	}
	shown := len(items)
	itemNoun := plural(excludedStarted, "item", "items")
	filterSuffix := ""
	if len(ac.filterLabels) > 0 {
		filterSuffix = fmt.Sprintf(" filtered by %s", strings.Join(ac.filterLabels, ", "))
	}
	var scopeNote string
	if includesSeries {
		scopeNote = fmt.Sprintf("Single-user scope for '%s' only (does not check other household users; household-wide unwatched across all users is not available here): returns unstarted items sorted by date added newest first (0%% progress and, for Series, 0 played or in-progress episodes; excluded %d started or in-progress %s). Pass action=library_size with is_played=false to sum disk space of unplayed media for the connected user.", targetUserName, excludedStarted, itemNoun)
	} else {
		scopeNote = fmt.Sprintf("Single-user scope for '%s' only (does not check other household users; household-wide unwatched across all users is not available here): returns unstarted items sorted by date added newest first (0%% progress and 0 plays; excluded %d in-progress %s). Pass action=library_size with is_played=false to sum disk space of unplayed media for the connected user.", targetUserName, excludedStarted, itemNoun)
	}
	notes := append([]string{scopeNote}, moreAnalyticsLimitNote(shown, total, maxItems, "is_played=false")...)
	return nil, &jf.AnalyticsOutput{
		Action:             ac.args.Action,
		ActionScope:        fmt.Sprintf("single-user unstarted %s items for user '%s' only%s (not household-wide across all users); sorted by date added newest first; showing %d of %d", includeTypes, targetUserName, filterSuffix, shown, total),
		User:               targetUserName,
		Library:            ac.libName,
		ItemType:           includeTypes,
		Items:              &items,
		TotalCount:         &total,
		Shown:              &shown,
		ExcludedInProgress: &excludedStarted,
		Notes:              notes,
	}, nil
}

func handleAnalyticsRecentlyAdded(ctx context.Context, ac *analyticsContext) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
	days := ac.args.Days
	if days <= 0 {
		days = 30
	}
	maxItems := jf.ClampInt(ac.args.Limit, 50, jf.MaxLimitCap)
	now := time.Now().In(time.Local)
	y, mo, d := now.Date()
	windowMin := startOfDay(y, mo, d-days, time.Local)
	windowStart := windowMin.Format(jf.DateOnlyFormat)

	params := ac.itemParams(ac.userID, ac.catalogCSV, "Width,Height", false)
	scan, err := scanCreated(ctx, ac.client, params, createdWindow{min: windowMin})
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	total := len(scan.items)
	items := scan.page(0, min(maxItems, total))
	for i := range items {
		items[i].Overview = ""
	}
	shown := len(items)
	notes := []string{fmt.Sprintf("Scope: non-missing %s items added on or after %s (%d-day window from local midnight) across %s, newest first.", ac.catalogCSV, windowStart, days, ac.scopeWhere)}
	notes = append(notes, moreAnalyticsLimitNote(shown, total, maxItems, "min_date_created")...)
	notes = append(notes, scan.notes()...)
	return nil, &jf.AnalyticsOutput{
		Action:            ac.args.Action,
		ActionScope:       fmt.Sprintf("non-missing %s items added since %s (local midnight %d days ago) across %s; newest first; showing %d of %d", ac.catalogCSV, windowStart, days, ac.scopeWhere, shown, total),
		User:              ac.callerUser,
		Library:           ac.libName,
		ItemType:          ac.catalogCSV,
		Items:             &items,
		TotalCount:        &total,
		TotalIsLowerBound: scan.capped,
		Shown:             &shown,
		Days:              days,
		WindowStart:       windowStart,
		UndatedCount:      scan.undated,
		Notes:             notes,
	}, nil
}

func moreAnalyticsLimitNote(shown, total, maxItems int, browseParam string) []string {
	if shown >= total {
		return nil
	}
	if maxItems < jf.MaxLimitCap {
		return []string{fmt.Sprintf("More results available. Increase limit (currently %d, at most %d) to see more.", maxItems, jf.MaxLimitCap)}
	}
	return []string{fmt.Sprintf("More results available. The limit is at its maximum of %d, so narrow with type or parent_id, or page through them with jellyfin_browse using %s and start_index.", jf.MaxLimitCap, browseParam)}
}

func handleAnalyticsLibrarySize(ctx context.Context, req *mcp.CallToolRequest, ac *analyticsContext) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
	var totalBytes, totalTicks int64
	totalFiles, itemsScanned, sizelessSources := 0, 0, 0
	var countedTypes, emptyTypes, unreadSizes []string
	typeSizes := make([]jf.TypeSize, 0, len(ac.sizeTypes))

	totalSteps := float64(len(ac.sizeTypes))
	for i, t := range ac.sizeTypes {
		if err := ctx.Err(); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
		jf.ReportProgress(ctx, req, float64(i), totalSteps, fmt.Sprintf("Calculating %s sizes...", t))
		var typeBytes, typeTicks int64
		typeCount, typeScanned, typeSizeless := 0, 0, 0
		params := ac.itemParams(ac.userID, t, "MediaSources", true)
		pageErr := ac.eachItem(ctx, req, params, nil, func(m map[string]any) {
			sum := ac.summarizeItemSources(m, false, nil)
			typeBytes += sum.bytes
			typeCount += sum.files
			typeSizeless += sum.sizeless
			if sum.matched || (!ac.hasCodecOrRange && !sum.hasSources) {
				typeScanned++
				if rt := itemRunTimeTicks(m); rt > 0 {
					typeTicks += rt
				}
			}
		})
		if pageErr != nil {
			if ctx.Err() != nil || errors.Is(pageErr, context.Canceled) || errors.Is(pageErr, context.DeadlineExceeded) {
				return jf.ErrResult("Jellyfin API error: %v", pageErr), nil, nil
			}
			unreadSizes = append(unreadSizes, fmt.Sprintf("%s (%v)", t, pageErr))
			continue
		}
		countedTypes = append(countedTypes, t)
		itemsScanned += typeScanned
		sizelessSources += typeSizeless
		totalTicks += typeTicks
		if typeBytes == 0 {
			emptyTypes = append(emptyTypes, t)
			continue
		}
		totalBytes += typeBytes
		totalFiles += typeCount
		typeSizes = append(typeSizes, jf.TypeSize{
			Type:         t,
			Items:        typeScanned,
			Files:        typeCount,
			SizeGB:       roundBytesUnit(typeBytes, jf.BytesPerDecimalGB),
			SizeTB:       roundBytesUnit(typeBytes, jf.BytesPerDecimalTB),
			SizeTiB:      roundBytesUnit(typeBytes, jf.BytesPerTiB),
			SizeMB:       typeBytes / jf.BytesPerDecimalMB,
			RuntimeHours: ticksToHours(typeTicks),
		})
	}
	jf.ReportProgress(ctx, req, totalSteps, totalSteps, "Size calculation complete")
	totalMB := totalBytes / jf.BytesPerDecimalMB
	totalGB := roundBytesUnit(totalBytes, jf.BytesPerDecimalGB)
	totalTB := roundBytesUnit(totalBytes, jf.BytesPerDecimalTB)
	totalTiB := roundBytesUnit(totalBytes, jf.BytesPerTiB)
	var totalHoursPtr *float64
	if totalTicks > 0 || len(typeSizes) > 0 {
		h := ticksToHours(totalTicks)
		totalHoursPtr = &h
	}
	return nil, &jf.AnalyticsOutput{
		Action:            ac.args.Action,
		ActionScope:       fmt.Sprintf("media file storage and runtime totals across %s (%d items scanned, %d sized files, %d sizeless sources)", ac.scopeWhere, itemsScanned, totalFiles, sizelessSources),
		User:              ac.callerUser,
		Library:           ac.libName,
		ItemsScanned:      &itemsScanned,
		SizelessSources:   &sizelessSources,
		TotalFiles:        &totalFiles,
		TotalSizeGB:       &totalGB,
		TotalSizeTB:       &totalTB,
		TotalSizeTiB:      &totalTiB,
		TotalSizeMB:       &totalMB,
		TotalRuntimeHours: totalHoursPtr,
		ByType:            &typeSizes,
		UnreadTypes:       unreadSizes,
		Notes:             buildLibrarySizeNotes(ac, countedTypes, emptyTypes, unreadSizes, itemsScanned, totalFiles, sizelessSources),
	}, nil
}

func buildLibrarySizeNotes(ac *analyticsContext, countedTypes, emptyTypes, unreadSizes []string, itemsScanned, totalFiles, sizelessSources int) []string {
	var notes []string
	if len(countedTypes) > 0 {
		zeroClause := ""
		if len(emptyTypes) > 0 && len(emptyTypes) < len(countedTypes) {
			zeroClause = fmt.Sprintf(" (0 files in %s)", serialJoin(emptyTypes))
		} else if len(emptyTypes) == len(countedTypes) {
			zeroClause = " (0 media files found)"
		}
		filesVsItems := fmt.Sprintf(" (%d items scanned)", itemsScanned)
		if totalFiles != itemsScanned {
			filesVsItems = fmt.Sprintf(" (%d items hold %d media files because multi-version items store more than one file)", itemsScanned, totalFiles)
		}
		notes = append(notes, fmt.Sprintf(
			"Sums media file sizes and item runtimes across %s items in %s%s%s. Excludes metadata, cache, and free drive space. size_mb, size_gb, and size_tb use decimal units (1,000 MB = 1 GB, 1,000 GB = 1 TB); size_tib uses binary TiB.",
			serialJoin(countedTypes), ac.scopeWhere, zeroClause, filesVsItems,
		))
	}
	if ac.args.IsPlayed != nil && !*ac.args.IsPlayed {
		notes = append(notes, fmt.Sprintf("is_played=false sums items not marked played for '%s' (Jellyfin's IsPlayed=false includes partway-watched in-progress items as well as unstarted items).", ac.callerUser))
	}
	if sizelessSources > 0 {
		notes = append(notes, fmt.Sprintf("%d media %s had no recorded byte size (such as unprobed or .strm items) and could not be added to byte totals.", sizelessSources, plural(sizelessSources, "source", "sources")))
	}
	if len(unreadSizes) > 0 {
		notes = append(notes, fmt.Sprintf("Sizes could not be fully read for: %s. The totals leave out what was not read.", strings.Join(unreadSizes, "; ")))
	}
	return notes
}

type sizeAccum struct {
	Name, ID, Type                string
	Bytes                         int64
	Files                         int
	ResList, CodecList, RangeList []string
	Played                        *bool
	InProgress                    bool
}

func handleAnalyticsSizeReport(ctx context.Context, req *mcp.CallToolRequest, ac *analyticsContext) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
	limit := jf.ClampInt(ac.args.Limit, 25, jf.MaxLimitCap)
	wantSeries := slices.Contains(ac.sizeTypes, "Series")
	wantEpisodeLeaf := slices.Contains(ac.sizeTypes, "Episode")
	var fetchSet []string
	for _, st := range ac.sizeTypes {
		if st == "Series" {
			st = "Episode"
		}
		fetchSet = appendUnique(fetchSet, st)
	}
	fetchCSV := strings.Join(fetchSet, ",")

	entries := make(map[string]*sizeAccum)
	itemsScanned, sizelessSources := 0, 0
	params := ac.itemParams(ac.userID, fetchCSV, "MediaSources,Width,Height", false)
	err := ac.eachItem(ctx, req, params, func(page int) string {
		return fmt.Sprintf("Scanning %s page %d...", fetchCSV, page)
	}, func(m map[string]any) {
		rawType := strings.TrimSpace(jf.GetString(m, "Type"))
		sum := ac.summarizeItemSources(m, true, nil)
		sizelessSources += sum.sizeless
		if sum.matched || (!ac.hasCodecOrRange && sum.hasSources) {
			itemsScanned++
		}
		if sum.bytes <= 0 {
			return
		}

		isEp := strings.EqualFold(rawType, "Episode") || (rawType == "" && wantSeries && !wantEpisodeLeaf && len(ac.sizeTypes) == 1)
		if wantSeries && isEp {
			if sid := jf.GetString(m, "SeriesId"); sid != "" {
				key := "Series:" + sid
				e, ok := entries[key]
				if !ok {
					e = &sizeAccum{Name: jf.GetString(m, "SeriesName"), ID: sid, Type: "Series"}
					entries[key] = e
				}
				e.Bytes += sum.bytes
				e.Files += sum.files
				e.ResList = appendUnique(e.ResList, sum.resList...)
				e.CodecList = appendUnique(e.CodecList, sum.codecList...)
				e.RangeList = appendUnique(e.RangeList, sum.rangeList...)
			}
		}
		if !isEp || wantEpisodeLeaf {
			id := jf.GetString(m, "Id")
			if id == "" {
				return
			}
			entryType := firstText(rawType, ac.sizeTypes[0])
			key := entryType + ":" + id
			e, ok := entries[key]
			if !ok {
				played, inProg := extractItemPlayFlags(m)
				e = &sizeAccum{
					Name: jf.GetString(m, "Name"), ID: id, Type: entryType,
					ResList: sum.resList, CodecList: sum.codecList, RangeList: sum.rangeList,
					Played: played, InProgress: inProg,
				}
				entries[key] = e
			}
			e.Bytes += sum.bytes
			e.Files += sum.files
		}
	})
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}

	sorted := make([]*sizeAccum, 0, len(entries))
	for _, e := range entries {
		sorted = append(sorted, e)
	}
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Bytes != sorted[j].Bytes {
			return sorted[i].Bytes > sorted[j].Bytes
		}
		return sorted[i].Name < sorted[j].Name
	})

	totalEntries := len(sorted)
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}
	sizeEntries := make([]jf.SizeEntry, 0, len(sorted))
	for _, e := range sorted {
		sizeEntries = append(sizeEntries, buildSizeEntry(e.Name, e.ID, e.Type, e.Files, e.Bytes, e.ResList, e.CodecList, e.RangeList, e.Played, e.InProgress))
	}
	shown := len(sizeEntries)
	out := &jf.AnalyticsOutput{
		Action:          ac.args.Action,
		ActionScope:     fmt.Sprintf("largest %s titles across %s (%d ranked entries from %d scanned items, showing %d; decimal size_mb and size_gb)", ac.sizeTypesCSV, ac.scopeWhere, totalEntries, itemsScanned, shown),
		User:            ac.callerUser,
		Library:         ac.libName,
		ItemsScanned:    &itemsScanned,
		SizelessSources: &sizelessSources,
		SizeReportType:  ac.sizeTypesCSV,
		SizeReport:      &sizeEntries,
		Notes:           moreNote(shown, totalEntries, limit, "narrow with parent_id"),
	}
	if wantSeries {
		if shown == 0 && !ac.hasCodecOrRange && len(ac.filterLabels) == 0 && strings.TrimSpace(ac.args.Type) == "" {
			out.Notes = append(out.Notes, "Each series' size is the sum of its episodes' file sizes in decimal MB/GB (size_report defaults to type=Series, and 0 Series with episode files were found; pass type=Movie to rank largest movies or type=Movie,Series to rank both together).")
		} else if strings.TrimSpace(ac.args.Type) == "" {
			out.Notes = append(out.Notes, "Each series' size is the sum of its episodes' file sizes in decimal MB/GB (1,000 MB = 1 GB; size_report defaults to type=Series, pass type=Movie to rank largest movies with video_codec, resolution, video_range, and played state, or type=Movie,Series to rank both together).")
		} else {
			out.Notes = append(out.Notes, "Each series' size is the sum of its episodes' file sizes in decimal MB/GB (1,000 MB = 1 GB).")
		}
	} else {
		out.Notes = append(out.Notes, fmt.Sprintf("Ranked %d %s items across %s (showing top %d; size_mb and size_gb use decimal units, 1,000 MB = 1 GB). Supports video_codec, video_range, is_4k, is_hd, min_width, is_played, genres, and years filters; raise limit up to %d to inspect more ranked items.", totalEntries, ac.sizeTypesCSV, ac.scopeWhere, shown, jf.MaxLimitCap))
	}
	if ac.args.IsPlayed != nil && !*ac.args.IsPlayed {
		out.Notes = append(out.Notes, fmt.Sprintf("is_played=false filters to items not marked played for '%s' (including partway-watched items with in_progress=true).", ac.callerUser))
	}
	if sizelessSources > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("%d media %s had no recorded byte size and could not be included in size rankings.", sizelessSources, plural(sizelessSources, "source", "sources")))
	}
	return nil, out, nil
}

func buildSizeEntry(name, id, typ string, files int, bytes int64, res, codec, vRange []string, played *bool, inProg bool) jf.SizeEntry {
	return jf.SizeEntry{
		Name: name, ID: id, Type: typ, Files: files,
		SizeGB: roundBytesUnit(bytes, jf.BytesPerDecimalGB), SizeMB: bytes / jf.BytesPerDecimalMB,
		Resolution: strings.Join(res, ", "), VideoCodec: strings.Join(codec, ", "), VideoRange: strings.Join(vRange, ", "),
		Played: played, InProgress: inProg,
	}
}

// unreadUsersNote names the users whose play state of an item could not be
// read, usually because the item is in a library they cannot see, so they are
// missing from the result rather than unplayed. It is nil when there are none.
func unreadUsersNote(names []string) []string {
	if len(names) == 0 {
		return nil
	}
	return []string{fmt.Sprintf("The play state of %s could not be read, usually because the item is in a library they can't see, so %s left out.", strings.Join(names, ", "), plural(len(names), "that user is", "those users are"))}
}

var codecBearerTypes = []string{"Movie", "Episode", "Audio", "MusicVideo", "Video"}

var sizeBearerTypes = []string{"Movie", "Episode", "Audio", "MusicVideo", "Video", "AudioBook", "Book"}

func codecReportType(raw string) (string, *mcp.CallToolResult) {
	if strings.TrimSpace(raw) == "" {
		return "Movie", nil
	}
	cleaned := commaList(raw)
	if cleaned == "" {
		return "", jf.ErrResult("type must name at least one file-bearing item type (Movie, Episode, Audio, MusicVideo, or Video).")
	}
	out, errRes := parseCanonicalTypes(cleaned, codecBearerTypes, func(e string) *mcp.CallToolResult {
		if slices.ContainsFunc(containerItemTypes, func(c string) bool { return strings.EqualFold(e, c) }) {
			return jf.ErrResult("codec_report needs a file-bearing type (Movie, Episode, Audio, MusicVideo, or Video), not %q, which has no media files of its own. Use type=Movie for movies, type=Episode for TV shows, or type=Audio for music.", e)
		}
		return jf.ErrResult("codec_report type must be Movie, Episode, Audio, MusicVideo, or Video (got %q).", e)
	})
	if errRes != nil {
		return "", errRes
	}
	return strings.Join(out, ","), nil
}

func librarySizeTypes(raw string) ([]string, *mcp.CallToolResult) {
	if strings.TrimSpace(raw) == "" {
		return slices.Clone(sizeBearerTypes), nil
	}
	cleaned := commaList(raw)
	if cleaned == "" {
		return nil, jf.ErrResult("type for library_size must name at least one file-bearing item type (%s).", strings.Join(sizeBearerTypes, ", "))
	}
	return parseCanonicalTypes(cleaned, sizeBearerTypes, func(e string) *mcp.CallToolResult {
		if slices.ContainsFunc(containerItemTypes, func(c string) bool { return strings.EqualFold(e, c) }) {
			return jf.ErrResult("library_size needs a file-bearing type (%s), not %q, which holds no media files of its own. Use type=Episode for TV episode storage, or action=size_report with type=Series to rank shows by summed episode sizes.", strings.Join(sizeBearerTypes, ", "), e)
		}
		return jf.ErrResult("library_size type must be one of %s (got %q).", strings.Join(sizeBearerTypes, ", "), e)
	})
}

func sizeReportTypes(raw string) ([]string, string, *mcp.CallToolResult) {
	if strings.TrimSpace(raw) == "" {
		return []string{"Series"}, "Series", nil
	}
	cleaned := commaList(raw)
	if cleaned == "" {
		return nil, "", jf.ErrResult("type for size_report must name Series or a file-bearing type (%s).", strings.Join(sizeBearerTypes, ", "))
	}
	allowed := append([]string{"Series"}, sizeBearerTypes...)
	out, errRes := parseCanonicalTypes(cleaned, allowed, func(e string) *mcp.CallToolResult {
		if slices.ContainsFunc(containerItemTypes, func(c string) bool { return strings.EqualFold(e, c) }) {
			return jf.ErrResult("size_report supports Series (summed from episodes) and file-bearing types (%s), not %q.", strings.Join(sizeBearerTypes, ", "), e)
		}
		return jf.ErrResult("size_report type must be Series or one of %s (got %q).", strings.Join(sizeBearerTypes, ", "), e)
	})
	if errRes != nil {
		return nil, "", errRes
	}
	return out, strings.Join(out, ","), nil
}

func extractItemPlayFlags(m map[string]any) (*bool, bool) {
	ud := jf.ToMap(m["UserData"])
	if ud == nil {
		return nil, false
	}
	played := jf.GetBool(ud, "Played")
	inProg := !played && (jf.GetInt64(ud, "PlaybackPositionTicks") > 0 || jf.GetFloat(ud, "PlayedPercentage") > 0)
	return &played, inProg
}

func itemRunTimeTicks(m map[string]any) int64 {
	if rt := jf.GetInt64(m, "RunTimeTicks"); rt > 0 {
		return rt
	}
	if sources := jf.ToSlice(m["MediaSources"]); len(sources) > 0 {
		if sm := jf.ToMap(sources[0]); sm != nil {
			return jf.GetInt64(sm, "RunTimeTicks")
		}
	}
	return 0
}

func ticksToHours(ticks int64) float64 {
	if ticks <= 0 {
		return 0
	}
	return math.Round(float64(ticks)/float64(jf.TicksPerSecond*3600)*10) / 10
}

// videoResolutionClass maps stream pixel dimensions to a resolution class,
// normalizing portrait videos so horizontal videos check (width, height) and
// vertical videos check (height, width). Each class uses simple width or
// height ranges so cropped widescreen encodes and 4:3 transfers stay in their
// class; the 4K (3800/2100), 1080p (1800/1000), and 720p (1200/700) floors
// match Jellyfin's web badge and Radarr/Sonarr quality tiers.
func videoResolutionClass(w, h int) string {
	if w > 0 && h > w {
		w, h = h, w
	}
	switch {
	case w >= 7600 || h >= 4200:
		return "8K (4320p)"
	case w >= 3800 || h >= 2100:
		return "4K (2160p)"
	case w >= 2500 || h >= 1400:
		return "1440p"
	case w >= 1800 || h >= 1000:
		return "1080p"
	case w >= 1200 || h >= 700:
		return "720p"
	case w >= 1000 || h >= 550:
		return "576p"
	case w >= 700 || h >= 460:
		return "480p"
	default:
		return "SD (<480p)"
	}
}

func isStartedNeverPlayedCandidate(m map[string]any, resumableSeries map[string]bool) bool {
	ud := jf.ToMap(m["UserData"])
	if ud != nil && (jf.GetBool(ud, "Played") || jf.GetInt(ud, "PlayCount") > 0 || jf.GetInt64(ud, "PlaybackPositionTicks") > 0 || jf.GetFloat(ud, "PlayedPercentage") > 0) {
		return true
	}
	if strings.EqualFold(jf.GetString(m, "Type"), "Series") {
		if resumableSeries[jf.NormalizeID(jf.GetString(m, "Id"))] {
			return true
		}
		if rec, unp := jf.GetIntPtr(m, "RecursiveItemCount"), jf.GetIntPtr(ud, "UnplayedItemCount"); rec != nil && unp != nil && *unp < *rec {
			return true
		}
	}
	return false
}

func serialJoin(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	case 2:
		return items[0] + " and " + items[1]
	default:
		return strings.Join(items[:len(items)-1], ", ") + ", and " + items[len(items)-1]
	}
}

func normalizeCodecAlias(raw string) string {
	s := strings.NewReplacer(".", "", "-", "", "_", "", " ", "").Replace(strings.ToLower(strings.TrimSpace(raw)))
	switch s {
	case "h264", "avc", "avc1", "x264":
		return "h264"
	case "h265", "hevc", "hev1", "hvc1", "x265":
		return "hevc"
	case "mpeg2", "mpeg2video":
		return "mpeg2video"
	default:
		return s
	}
}

func matchesCodecTokens(streamCodec string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	normStream := normalizeCodecAlias(streamCodec)
	if normStream == "" {
		return false
	}
	for _, tok := range tokens {
		if normStream == normalizeCodecAlias(tok) {
			return true
		}
	}
	return false
}

func matchesRangeTokens(streamRange, streamRangeType string, tokens []string) bool {
	if len(tokens) == 0 {
		return true
	}
	ur, ut := strings.ToUpper(strings.TrimSpace(streamRange)), strings.ToUpper(strings.TrimSpace(streamRangeType))
	isDOVI := strings.Contains(ut, "DOVI") || strings.Contains(ur, "DOVI")
	isHLG := strings.Contains(ut, "HLG") || strings.Contains(ur, "HLG")
	isHDR10Plus := strings.Contains(ut, "HDR10PLUS") || strings.Contains(ut, "HDR10+")
	isHDR10 := strings.Contains(ut, "HDR10")
	isAnyHDR := ur == "HDR" || isDOVI || isHLG || isHDR10 || isHDR10Plus || strings.Contains(ut, "HDR")
	flags := map[string]bool{
		"hdr": isAnyHDR, "dovi": isDOVI, "dolbyvision": isDOVI, "dv": isDOVI,
		"hdr10plus": isHDR10Plus, "hdr10+": isHDR10Plus, "hdr10": isHDR10,
		"hlg": isHLG, "sdr": (ur == "SDR" || ut == "SDR") && !isAnyHDR,
	}
	for _, tok := range tokens {
		norm := strings.NewReplacer(" ", "", "-", "", "_", "").Replace(strings.ToLower(strings.TrimSpace(tok)))
		if matched, known := flags[norm]; (known && matched) || (!known && (strings.EqualFold(ut, strings.TrimSpace(tok)) || strings.EqualFold(ur, strings.TrimSpace(tok)))) {
			return true
		}
	}
	return false
}

func sourceMatchesAnalyticsStreamFilters(sm, item map[string]any, is4K *bool, codecTokens, rangeTokens []string) bool {
	want4K := is4K != nil && *is4K
	if !want4K && len(codecTokens) == 0 && len(rangeTokens) == 0 {
		return true
	}
	hasVideoStream, hasMeasuredVideo := false, false
	for _, st := range jf.ToSlice(sm["MediaStreams"]) {
		stm := jf.ToMap(st)
		if stm == nil || jf.GetString(stm, "Type") != "Video" {
			continue
		}
		hasVideoStream = true
		w, h := jf.GetInt(stm, "Width"), jf.GetInt(stm, "Height")
		if w > 0 || h > 0 {
			hasMeasuredVideo = true
		}
		if want4K && (w > 0 || h > 0) && videoResolutionClass(w, h) != "4K (2160p)" {
			continue
		}
		if matchesCodecTokens(jf.GetString(stm, "Codec"), codecTokens) && matchesRangeTokens(jf.GetString(stm, "VideoRange"), jf.GetString(stm, "VideoRangeType"), rangeTokens) {
			return true
		}
	}
	if !hasVideoStream {
		if len(codecTokens) > 0 || len(rangeTokens) > 0 {
			return false
		}
		if want4K {
			if w, h := jf.GetInt(item, "Width"), jf.GetInt(item, "Height"); w > 0 || h > 0 {
				return videoResolutionClass(w, h) == "4K (2160p)"
			}
			return true
		}
	}
	return want4K && !hasMeasuredVideo && len(codecTokens) == 0 && len(rangeTokens) == 0
}
