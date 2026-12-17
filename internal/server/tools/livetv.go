package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func RegisterLiveTVTools(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	ok, ro, annot := toolMode(enabled, "jellyfin_live_tv", AnnotDestructive, AnnotReadOnly)
	if !ok {
		return
	}
	liveTVActions := MultiActionCatalogs["jellyfin_live_tv"]
	roKeepProps := []string{
		"action", "channel_id", "channel_ids", "program_id", "recording_id",
		"timer_id", "series_timer_id", "user_id", "query", "type", "is_favorite",
		"is_airing", "has_aired", "min_start_date", "max_start_date", "min_end_date", "max_end_date",
		"is_movie", "is_series", "is_news", "is_sports", "is_in_progress",
		"start_index", "limit", "sort_by", "sort_order", "options",
	}
	schema := jf.WithEnums[jf.LiveTVInput](map[string][]any{"action": liveTVActions.AllEnum()})
	desc := "Browse Live TV channels, guide, service info, and redacted tuner/DVR config, or manage DVR recordings and timers. Get user agreement before create_timer or create_series_timer; update_*, delete_recording, and cancel_* are confirm-gated and refused under --disable-destructive. Hardware tuner discovery/resets, channel mappings, adding/removing tuners or providers, and provider secrets belong in the Jellyfin Dashboard (never collect secrets here). Jellyfin has no API to hide/renumber channels, pause a series timer (use cancel_timer per airing), move recordings, or restore deleted files; channel favorites use jellyfin_user_data (if my-media is enabled)."
	if ro {
		schema = jf.WithEnumsFiltered[jf.LiveTVInput](map[string][]any{"action": liveTVActions.ReadOnlyEnum()}, roKeepProps)
		desc = "Browse Live TV channels, guide, service info, redacted tuner/DVR config, DVR recordings, recording folders, and timers. Hardware tuner setup, channel mappings, and provider credentials belong in the Jellyfin Dashboard. Creating, updating, or canceling DVR timers and deleting recordings require write access on the live-tv toolset."
	}
	jf.WithPropBounds(schema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
	for _, k := range []string{"start_index", "post_padding_seconds", "keep_up_to"} {
		jf.WithPropBounds(schema, k, jf.Ptr(0.0), nil)
	}

	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_live_tv",
		Title:        "Live TV & DVR",
		InputSchema:  schema,
		OutputSchema: jf.SchemaFor[jf.LiveTVOutput](),
		Description:  desc,
		Annotations:  annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.LiveTVInput) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
		return handleJellyfinLiveTV(ctx, req, client, enabled, ro, args)
	})
}

func handleJellyfinLiveTV(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, ro bool, args jf.LiveTVInput) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	liveTVActions := MultiActionCatalogs["jellyfin_live_tv"]
	if ro {
		if res := liveTVActions.RequireReadOnly(args.Action); res != nil {
			return res, nil, nil
		}
	}
	opts, res := decodeLiveTVOptions(&args)
	if res != nil {
		return res, nil, nil
	}
	args.ChannelIDs = jf.SplitIDs(args.ChannelIDs)
	opts.Genres = jf.SplitIDs(opts.Genres)
	opts.Days = jf.SplitIDs(opts.Days)
	if args.Limit < 0 {
		return jf.ErrResult("limit must be between 1 and %d (got %d).", jf.MaxLimitCap, args.Limit), nil, nil
	}
	if args.StartIndex != nil && *args.StartIndex < 0 {
		return jf.ErrResult("start_index must be 0 or greater (got %d).", *args.StartIndex), nil, nil
	}

	switch args.Action {
	case "channels":
		return handleLiveTVChannels(ctx, client, enabled, args, opts)
	case "channel":
		return handleLiveTVChannel(ctx, client, enabled, args, opts)
	case "programs":
		return handleLiveTVPrograms(ctx, client, enabled, args, opts)
	case "program":
		return handleLiveTVProgram(ctx, client, enabled, args, opts)
	case "recommended":
		return handleLiveTVRecommended(ctx, client, enabled, args, opts)
	case "guide_info":
		return handleLiveTVGuideInfo(ctx, client, args, opts)
	case "info":
		return handleLiveTVInfo(ctx, client, args, opts)
	case "tuners":
		return handleLiveTVTuners(ctx, client, args, opts)
	case "recordings":
		return handleLiveTVRecordings(ctx, client, enabled, args, opts)
	case "recording":
		return handleLiveTVRecording(ctx, client, enabled, args, opts)
	case "recording_folders":
		return handleLiveTVRecordingFolders(ctx, client, enabled, args, opts)
	case "delete_recording":
		return handleLiveTVDeleteRecording(ctx, req, client, args, opts)
	case "timers":
		return handleLiveTVTimers(ctx, client, args, opts)
	case "timer":
		return handleLiveTVTimer(ctx, client, args, opts)
	case "create_timer":
		return handleLiveTVCreateTimer(ctx, client, args, opts)
	case "update_timer":
		return handleLiveTVUpdateTimer(ctx, req, client, args, opts)
	case "cancel_timer":
		return handleLiveTVCancelTimer(ctx, req, client, args, opts)
	case "series_timers":
		return handleLiveTVSeriesTimers(ctx, client, args, opts)
	case "series_timer":
		return handleLiveTVSeriesTimer(ctx, client, args, opts)
	case "create_series_timer":
		return handleLiveTVCreateSeriesTimer(ctx, client, args, opts)
	case "update_series_timer":
		return handleLiveTVUpdateSeriesTimer(ctx, req, client, args, opts)
	case "cancel_series_timer":
		return handleLiveTVCancelSeriesTimer(ctx, req, client, args, opts)
	default:
		return liveTVActions.InvalidActionErr(args.Action), nil, nil
	}
}

func handleLiveTVChannels(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	params := url.Values{"UserId": {userID}, "AddCurrentProgram": {"true"}}
	if ct := strings.TrimSpace(args.Type); ct != "" {
		switch strings.ToLower(ct) {
		case "tv":
			params.Set("Type", "TV")
		case "radio":
			params.Set("Type", "Radio")
		default:
			return jf.ErrResult("Invalid channel type %q for channels (valid values: TV, Radio).", args.Type), nil, nil
		}
	}
	if args.IsFavorite != nil {
		params.Set("IsFavorite", strconv.FormatBool(*args.IsFavorite))
	}
	if sb := strings.TrimSpace(args.SortBy); sb != "" {
		params.Set("SortBy", sb)
	}
	if so := strings.TrimSpace(args.SortOrder); so != "" {
		normSO, ok := normalizeSortOrder(so)
		if !ok {
			return jf.ErrResult("invalid sort_order %q (valid values: Ascending, Descending)", so), nil, nil
		}
		params.Set("SortOrder", normSO)
	}
	setBoolQuery(params, "IsMovie", args.IsMovie)
	setBoolQuery(params, "IsSeries", args.IsSeries)
	setBoolQuery(params, "IsNews", args.IsNews)
	setBoolQuery(params, "IsKids", opts.IsKids)
	setBoolQuery(params, "IsSports", args.IsSports)

	maxItems := jf.ClampInt(args.Limit, 100, jf.MaxLimitCap)
	startIdx := derefInt(args.StartIndex)
	query := strings.TrimSpace(args.Query)
	var rawItems []map[string]any
	var total int
	if query != "" {
		allRaw, _, fErr := fetchLiveTVAllPages(ctx, client, "/LiveTv/Channels", params, jf.MaxLimitCap)
		if fErr != nil {
			return liveTVAPIErr(fErr), nil, nil
		}
		matched := make([]map[string]any, 0, len(allRaw))
		qLower := strings.ToLower(query)
		for _, m := range allRaw {
			if strings.Contains(strings.ToLower(jf.GetString(m, "Name")), qLower) ||
				strings.Contains(strings.ToLower(jf.GetString(m, "Number")), qLower) ||
				strings.Contains(strings.ToLower(jf.GetString(m, "ChannelNumber")), qLower) {
				matched = append(matched, m)
			}
		}
		total = len(matched)
		rawItems = sliceMaps(matched, startIdx, maxItems)
	} else {
		var errRes *mcp.CallToolResult
		rawItems, total, errRes = fetchLiveTVPaged(ctx, client, "/LiveTv/Channels", params, startIdx, maxItems)
		if errRes != nil {
			return errRes, nil, nil
		}
	}
	items := make([]jf.LiveTVChannelInfo, 0, len(rawItems))
	for _, m := range rawItems {
		if args.IsFavorite != nil && jf.GetBool(jf.ToMap(m["UserData"]), "IsFavorite") != *args.IsFavorite {
			continue
		}
		if ct := params.Get("Type"); ct != "" && jf.GetString(m, "ChannelType") != "" && !strings.EqualFold(jf.GetString(m, "ChannelType"), ct) {
			continue
		}
		items = append(items, jf.LiveTVChannelFrom(m, false))
	}
	if (args.IsFavorite != nil || params.Get("Type") != "") && len(items) < len(rawItems) {
		total = len(items)
	}
	shown := len(items)
	return nil, &jf.LiveTVOutput{
		ActionScope:      fmt.Sprintf("Live TV channels (%d of %d) for user '%s'", shown, total, userLabel),
		EvaluatedForUser: userLabel,
		TotalCount:       &total,
		Shown:            &shown,
		NextStartIndex:   nextPageOffset(startIdx, shown, total),
		Channels:         &items,
		Notes:            moreNote(shown, total, maxItems, "pass start_index or query"),
	}, nil
}

func handleLiveTVChannel(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	rawCh := strings.TrimSpace(args.ChannelID)
	if rawCh == "" {
		return jf.ErrResult("channel_id is required for action 'channel' (pass a channel ID, number such as '7.1', or station name)."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	chID, _, resErr := resolveLiveTVChannelID(ctx, client, userID, rawCh)
	if resErr != nil {
		return jf.ErrResult("%s", resErr), nil, nil
	}
	var channel map[string]any
	endpoint := fmt.Sprintf("/LiveTv/Channels/%s", jf.SanitizeID(chID))
	if err := client.Get(ctx, endpoint, url.Values{"UserId": {userID}}, &channel); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	chInfo := jf.LiveTVChannelFrom(channel, true)
	scope := fmt.Sprintf("Live TV channel '%s'", chInfo.Name)
	if chInfo.Number != "" {
		scope = fmt.Sprintf("Live TV channel %s '%s'", chInfo.Number, chInfo.Name)
	}
	return nil, &jf.LiveTVOutput{
		ActionScope:      scope,
		EvaluatedForUser: userLabel,
		Channel:          &chInfo,
	}, nil
}

func handleLiveTVPrograms(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	params, resolvedChIDs, errRes := buildLiveTVProgramsParams(ctx, client, userID, args, opts)
	if errRes != nil {
		return errRes, nil, nil
	}

	maxItems := jf.ClampInt(args.Limit, 50, jf.MaxLimitCap)
	startIdx := derefInt(args.StartIndex)
	query := strings.TrimSpace(args.Query)
	var rawItems []map[string]any
	var total int
	if query != "" {
		rawAll, _, fErr := fetchProgramsForSearch(ctx, client, params, 2000)
		if fErr != nil {
			return liveTVAPIErr(fErr), nil, nil
		}
		qLower := strings.ToLower(query)
		matched := make([]map[string]any, 0, 32)
		for _, m := range rawAll {
			if strings.Contains(strings.ToLower(jf.GetString(m, "Name")), qLower) ||
				strings.Contains(strings.ToLower(jf.GetString(m, "EpisodeTitle")), qLower) {
				matched = append(matched, m)
			}
		}
		total = len(matched)
		rawItems = sliceMaps(matched, startIdx, maxItems)
	} else {
		rawItems, total, errRes = fetchLiveTVPaged(ctx, client, "/LiveTv/Programs", params, startIdx, maxItems)
		if errRes != nil {
			return errRes, nil, nil
		}
	}
	if len(rawItems) == 0 && len(resolvedChIDs) == 1 && jf.IsJellyfinID(resolvedChIDs[0]) {
		var chCheck map[string]any
		if cErr := client.Get(ctx, "/LiveTv/Channels/"+jf.SanitizeID(resolvedChIDs[0]), url.Values{"UserId": {userID}}, &chCheck); cErr != nil {
			var apiErr *jf.APIError
			if errors.As(cErr, &apiErr) && (apiErr.StatusCode == http.StatusNotFound || apiErr.StatusCode == http.StatusBadRequest) {
				return jf.ErrResult("No Live TV channel has ID '%s'. Call action='channels' to list valid channel numbers and IDs.", resolvedChIDs[0]), nil, nil
			}
		}
	}
	items := projectLiveTVPrograms(ctx, client, userID, rawItems)
	shown := len(items)
	narrowHint := "pass channel_id, query, min_start_date/max_start_date, or start_index"
	if len(resolvedChIDs) > 0 {
		narrowHint = "pass min_start_date/max_start_date, query, or start_index"
	}
	return nil, &jf.LiveTVOutput{
		ActionScope:      fmt.Sprintf("Programs (%d of %d) for user '%s'", shown, total, userLabel),
		EvaluatedForUser: userLabel,
		TotalCount:       &total,
		Shown:            &shown,
		NextStartIndex:   nextPageOffset(startIdx, shown, total),
		Programs:         &items,
		Notes:            moreNote(shown, total, maxItems, narrowHint),
	}, nil
}

func buildLiveTVProgramsParams(ctx context.Context, client jf.Client, userID string, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (url.Values, []string, *mcp.CallToolResult) {
	params := url.Values{"UserId": {userID}}
	hasAired := false
	if args.HasAired != nil {
		hasAired = *args.HasAired
	}
	params.Set("HasAired", strconv.FormatBool(hasAired))

	rawChInputs := make([]string, 0, 1+len(args.ChannelIDs))
	if strings.TrimSpace(args.ChannelID) != "" {
		rawChInputs = append(rawChInputs, strings.TrimSpace(args.ChannelID))
	}
	rawChInputs = append(rawChInputs, args.ChannelIDs...)
	var resolvedChIDs []string
	if len(rawChInputs) > 0 {
		var resErr error
		resolvedChIDs, resErr = resolveLiveTVChannelIDs(ctx, client, userID, rawChInputs)
		if resErr != nil {
			return nil, nil, jf.ErrResult("%s", resErr)
		}
		params.Set("ChannelIds", strings.Join(resolvedChIDs, ","))
	}

	for _, dp := range []struct{ param, field, val string }{
		{"MinStartDate", "min_start_date", args.MinStartDate},
		{"MaxStartDate", "max_start_date", args.MaxStartDate},
		{"MinEndDate", "min_end_date", args.MinEndDate},
		{"MaxEndDate", "max_end_date", args.MaxEndDate},
	} {
		if strings.TrimSpace(dp.val) != "" {
			utcStr, dErr := parseLiveTVInstantUTC(dp.val, dp.field)
			if dErr != nil {
				return nil, nil, jf.ErrResult("%s", dErr)
			}
			params.Set(dp.param, utcStr)
		}
	}
	setBoolQuery(params, "IsAiring", args.IsAiring)
	setBoolQuery(params, "IsMovie", args.IsMovie)
	setBoolQuery(params, "IsSeries", args.IsSeries)
	setBoolQuery(params, "IsNews", args.IsNews)
	setBoolQuery(params, "IsKids", opts.IsKids)
	setBoolQuery(params, "IsSports", args.IsSports)
	if len(opts.Genres) > 0 {
		params.Set("Genres", strings.Join(opts.Genres, ","))
	}
	if stID := strings.TrimSpace(args.SeriesTimerID); stID != "" {
		params.Set("SeriesTimerId", stID)
	}
	if sb := strings.TrimSpace(args.SortBy); sb != "" {
		params.Set("SortBy", sb)
	}
	if so := strings.TrimSpace(args.SortOrder); so != "" {
		normSO, ok := normalizeSortOrder(so)
		if !ok {
			return nil, nil, jf.ErrResult("invalid sort_order %q (valid values: Ascending, Descending)", so)
		}
		params.Set("SortOrder", normSO)
	}
	return params, resolvedChIDs, nil
}

func projectLiveTVPrograms(ctx context.Context, client jf.Client, userID string, rawItems []map[string]any) []jf.LiveTVProgramInfo {
	chNumByID := lookupChannelNumbers(ctx, client, userID, rawItems)
	items := make([]jf.LiveTVProgramInfo, 0, len(rawItems))
	for _, m := range rawItems {
		p := jf.LiveTVProgramFrom(m, false)
		if p.ChannelNumber == "" && p.ChannelID != "" {
			p.ChannelNumber = chNumByID[jf.NormalizeID(p.ChannelID)]
		}
		items = append(items, p)
	}
	return items
}

func handleLiveTVProgram(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	progID := strings.TrimSpace(args.ProgramID)
	if progID == "" {
		return jf.ErrResult("program_id is required for action 'program'. Use action='programs' to find program IDs."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	var prog map[string]any
	endpoint := fmt.Sprintf("/LiveTv/Programs/%s", jf.SanitizeID(progID))
	if err := client.Get(ctx, endpoint, url.Values{"UserId": {userID}}, &prog); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	info := jf.LiveTVProgramFrom(prog, true)
	var notes []string
	if info.People != nil && len(*info.People) == 0 {
		notes = append(notes, "This EPG guide entry carries no cast or director credits in Jellyfin (people is empty); is_repeat reports guide repeat status.")
	}
	return nil, &jf.LiveTVOutput{
		ActionScope:      fmt.Sprintf("Live TV program '%s'", info.Name),
		EvaluatedForUser: userLabel,
		Program:          &info,
		Notes:            notes,
	}, nil
}

func handleLiveTVRecommended(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	startIdx := derefInt(args.StartIndex)
	params := url.Values{"UserId": {userID}}
	setBoolQuery(params, "IsAiring", args.IsAiring)
	setBoolQuery(params, "HasAired", args.HasAired)
	setBoolQuery(params, "IsMovie", args.IsMovie)
	setBoolQuery(params, "IsSeries", args.IsSeries)
	setBoolQuery(params, "IsNews", args.IsNews)
	setBoolQuery(params, "IsKids", opts.IsKids)
	setBoolQuery(params, "IsSports", args.IsSports)

	rawItems, total, errRes := fetchLiveTVPaged(ctx, client, "/LiveTv/Programs/Recommended", params, startIdx, maxItems)
	if errRes != nil {
		return errRes, nil, nil
	}
	items := projectLiveTVPrograms(ctx, client, userID, rawItems)
	shown := len(items)
	return nil, &jf.LiveTVOutput{
		ActionScope:      fmt.Sprintf("Recommended programs (%d of %d, start_index=%d) for user '%s'", shown, total, startIdx, userLabel),
		EvaluatedForUser: userLabel,
		TotalCount:       &total,
		Shown:            &shown,
		NextStartIndex:   nextPageOffset(startIdx, shown, total),
		Programs:         &items,
		Notes:            moreNote(shown, total, maxItems, "pass start_index"),
	}, nil
}

func handleLiveTVGuideInfo(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	var info map[string]any
	if err := client.Get(ctx, "/LiveTv/GuideInfo", nil, &info); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	gi := jf.LiveTVGuideInfo{
		StartDate: jf.LocalDateTime(jf.GetString(info, "StartDate")),
		EndDate:   jf.LocalDateTime(jf.GetString(info, "EndDate")),
	}
	return nil, &jf.LiveTVOutput{
		ActionScope: "Live TV guide date horizon",
		GuideInfo:   &gi,
	}, nil
}

func handleLiveTVInfo(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	var raw map[string]any
	if err := client.Get(ctx, "/LiveTv/Info", nil, &raw); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	services := mapsFromSlice(jf.ToSlice(raw["Services"]))
	si := jf.LiveTVServiceInfo{
		IsEnabled:    jf.GetBool(raw, "IsEnabled"),
		EnabledUsers: jf.NonNilSlice(jf.ToStringSlice(raw["EnabledUsers"])),
		Services:     services,
	}
	return nil, &jf.LiveTVOutput{
		ActionScope: fmt.Sprintf("Live TV service status (is_enabled=%t, %d services)", si.IsEnabled, len(si.Services)),
		ServiceInfo: &si,
	}, nil
}

func handleLiveTVTuners(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	var rawCfg map[string]any
	if err := client.Get(ctx, "/System/Configuration/livetv", nil, &rawCfg); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	redactLiveTVConfig(rawCfg)
	hosts := mapsFromSlice(jf.ToSlice(rawCfg["TunerHosts"]))
	providers := mapsFromSlice(jf.ToSlice(rawCfg["ListingProviders"]))
	tc := jf.LiveTVTunersConfig{
		TunerHosts:                               hosts,
		ListingProviders:                         providers,
		RecordingPath:                            jf.GetString(rawCfg, "RecordingPath"),
		MovieRecordingPath:                       jf.GetString(rawCfg, "MovieRecordingPath"),
		SeriesRecordingPath:                      jf.GetString(rawCfg, "SeriesRecordingPath"),
		PrePaddingSeconds:                        jf.GetInt(rawCfg, "PrePaddingSeconds"),
		PostPaddingSeconds:                       jf.GetInt(rawCfg, "PostPaddingSeconds"),
		GuideDays:                                jf.GetIntPtr(rawCfg, "GuideDays"),
		EnableRecordingSubfolders:                jf.GetBool(rawCfg, "EnableRecordingSubfolders"),
		EnableOriginalAudioWithEncodedRecordings: jf.GetBool(rawCfg, "EnableOriginalAudioWithEncodedRecordings"),
		SaveRecordingNFO:                         jf.GetBool(rawCfg, "SaveRecordingNFO"),
		SaveRecordingImages:                      jf.GetBool(rawCfg, "SaveRecordingImages"),
		RecordingPostProcessor:                   jf.GetString(rawCfg, "RecordingPostProcessor"),
		MediaLocationsCreated:                    jf.ToStringSlice(rawCfg["MediaLocationsCreated"]),
	}
	if tc.RecordingPostProcessor != "" {
		tc.RecordingPostProcessorArguments = jf.GetString(rawCfg, "RecordingPostProcessorArguments")
	}
	var notes []string
	scope := fmt.Sprintf("Configured tuner hosts (%d) and guide providers (%d)", len(hosts), len(providers))
	if len(hosts) == 0 {
		scope = "No tuner hosts are configured."
		notes = append(notes, "No tuner hosts are configured. Hardware tuner setup, network discovery, channel mapping, and guide-provider credentials are managed in the Jellyfin Dashboard.")
	} else {
		notes = append(notes, "Provider credentials and URLs in listing_providers and tuner_hosts are redacted (local filesystem paths stay intact). Hardware tuner discovery, resets, channel mapping edits, and adding/removing tuners or providers are managed in the Jellyfin Dashboard.")
	}
	return nil, &jf.LiveTVOutput{
		ActionScope:  scope,
		TunersConfig: &tc,
		Notes:        notes,
	}, nil
}

func resolveLiveTVChannelID(ctx context.Context, client jf.Client, userID, raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", fmt.Errorf("channel_id is required")
	}
	if jf.IsJellyfinID(trimmed) {
		return trimmed, "", nil
	}
	params := url.Values{}
	if userID != "" {
		params.Set("UserId", userID)
	}
	rawChannels, _, err := fetchLiveTVAllPages(ctx, client, "/LiveTv/Channels", params, jf.MaxLimitCap)
	if err != nil || len(rawChannels) == 0 {
		return trimmed, "", nil
	}
	return matchLiveTVChannel(trimmed, rawChannels)
}

func resolveLiveTVChannelIDs(ctx context.Context, client jf.Client, userID string, raws []string) ([]string, error) {
	var cached []map[string]any
	loaded := false
	out := make([]string, 0, len(raws))
	seen := make(map[string]bool, len(raws))
	for _, r := range raws {
		trimmed := strings.TrimSpace(r)
		if trimmed == "" {
			continue
		}
		var id string
		if jf.IsJellyfinID(trimmed) {
			id = trimmed
		} else {
			if !loaded {
				params := url.Values{}
				if userID != "" {
					params.Set("UserId", userID)
				}
				cached, _, _ = fetchLiveTVAllPages(ctx, client, "/LiveTv/Channels", params, jf.MaxLimitCap)
				loaded = true
			}
			if len(cached) == 0 {
				id = trimmed
			} else {
				var mErr error
				id, _, mErr = matchLiveTVChannel(trimmed, cached)
				if mErr != nil {
					return nil, mErr
				}
			}
		}
		norm := jf.NormalizeID(id)
		if !seen[norm] {
			seen[norm] = true
			out = append(out, id)
		}
	}
	return out, nil
}

func matchLiveTVChannel(target string, channels []map[string]any) (string, string, error) {
	for _, ch := range channels {
		id := jf.GetString(ch, "Id")
		if id != "" && strings.EqualFold(id, target) {
			return id, jf.GetString(ch, "Name"), nil
		}
	}
	var numMatches, exactName, foldName []map[string]any
	var samples []string
	for _, ch := range channels {
		id := jf.GetString(ch, "Id")
		name := jf.GetString(ch, "Name")
		num := strings.TrimSpace(jf.GetString(ch, "Number"))
		if num == "" {
			num = strings.TrimSpace(jf.GetString(ch, "ChannelNumber"))
		}
		if len(samples) < 10 {
			if num != "" && name != "" {
				samples = append(samples, fmt.Sprintf("%s %s", num, name))
			} else if name != "" {
				samples = append(samples, name)
			}
		}
		if id == "" {
			continue
		}
		if num != "" && strings.EqualFold(num, target) {
			numMatches = append(numMatches, ch)
		}
		if name == target {
			exactName = append(exactName, ch)
		} else if name != "" && strings.EqualFold(name, target) {
			foldName = append(foldName, ch)
		}
	}
	pick := func(list []map[string]any, kind string) (string, string, error) {
		if len(list) == 1 {
			return jf.GetString(list[0], "Id"), jf.GetString(list[0], "Name"), nil
		}
		opts := make([]string, 0, len(list))
		for _, c := range list {
			opts = append(opts, fmt.Sprintf("'%s' (ID: %s)", jf.GetString(c, "Name"), jf.GetString(c, "Id")))
		}
		return "", "", fmt.Errorf("channel %s %q matches %d stations (%s); pass the exact 32-character channel_id", kind, target, len(list), strings.Join(opts, ", "))
	}
	if len(numMatches) > 0 {
		return pick(numMatches, "number")
	}
	if len(exactName) > 0 {
		return pick(exactName, "name")
	}
	if len(foldName) > 0 {
		return pick(foldName, "name")
	}
	if len(samples) > 0 {
		return "", "", fmt.Errorf("no Live TV channel matches %q (available stations include: %s); call action='channels' to list channel numbers and IDs", target, strings.Join(samples, ", "))
	}
	return "", "", fmt.Errorf("no Live TV channel matches %q; call action='channels' to list channel numbers and IDs", target)
}

func lookupChannelNumbers(ctx context.Context, client jf.Client, userID string, items []map[string]any) map[string]string {
	needLookup := false
	for _, m := range items {
		if jf.GetString(m, "ChannelNumber") == "" && jf.GetString(m, "ChannelId") != "" {
			needLookup = true
			break
		}
	}
	if !needLookup {
		return nil
	}
	params := url.Values{}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var chRes map[string]any
	if err := client.Get(ctx, "/LiveTv/Channels", params, &chRes); err != nil {
		return nil
	}
	rawCh := mapsFromSlice(jf.ToSlice(chRes["Items"]))
	out := make(map[string]string, len(rawCh))
	for _, c := range rawCh {
		id := jf.NormalizeID(jf.GetString(c, "Id"))
		num := firstText(jf.GetString(c, "Number"), jf.GetString(c, "ChannelNumber"))
		if id != "" && num != "" {
			out[id] = num
		}
	}
	return out
}

func fetchProgramsForSearch(ctx context.Context, client jf.Client, baseParams url.Values, capItems int) ([]map[string]any, int, error) {
	const pageSize = 500
	var all []map[string]any
	total := 0
	for offset := 0; offset < capItems; offset += pageSize {
		p := cloneValues(baseParams)
		p.Set("StartIndex", strconv.Itoa(offset))
		p.Set("Limit", strconv.Itoa(min(pageSize, capItems-offset)))
		var page map[string]any
		if err := client.Get(ctx, "/LiveTv/Programs", p, &page); err != nil {
			return nil, 0, err
		}
		items := mapsFromSlice(jf.ToSlice(page["Items"]))
		if offset == 0 {
			total = jf.GetInt(page, "TotalRecordCount")
		}
		all = append(all, items...)
		if len(items) == 0 || (total > 0 && len(all) >= total) {
			break
		}
	}
	return all, max(total, len(all)), nil
}

func parseLiveTVInstantUTC(raw, fieldName string) (string, error) {
	s := strings.TrimSpace(raw)
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC().Format(time.RFC3339), nil
		}
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
		"2006-01-02",
	} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.UTC().Format(time.RFC3339), nil
		}
	}
	return "", fmt.Errorf("invalid %s %q: pass an RFC 3339 timestamp or 'YYYY-MM-DD HH:MM' in the server time zone; nothing changed", fieldName, raw)
}

var liveTVAllowedParamsByAction = map[string][]string{
	"channels":            {"user_id", "query", "type", "is_favorite", "is_movie", "is_series", "is_news", "is_kids", "is_sports", "start_index", "limit", "sort_by", "sort_order"},
	"channel":             {"channel_id", "user_id"},
	"programs":            {"channel_id", "channel_ids", "series_timer_id", "user_id", "query", "is_airing", "has_aired", "min_start_date", "max_start_date", "min_end_date", "max_end_date", "is_movie", "is_series", "is_news", "is_kids", "is_sports", "genres", "start_index", "limit", "sort_by", "sort_order"},
	"program":             {"program_id", "user_id"},
	"recommended":         {"user_id", "is_airing", "has_aired", "is_movie", "is_series", "is_news", "is_kids", "is_sports", "start_index", "limit"},
	"guide_info":          {},
	"info":                {},
	"tuners":              {},
	"recordings":          {"channel_id", "series_timer_id", "user_id", "query", "status", "is_in_progress", "is_movie", "is_series", "is_news", "is_kids", "is_sports", "start_index", "limit"},
	"recording":           {"recording_id", "user_id"},
	"recording_folders":   {"user_id"},
	"delete_recording":    {"recording_id", "confirm"},
	"timers":              {"channel_id", "series_timer_id", "user_id", "is_active", "is_scheduled", "start_index", "limit"},
	"timer":               {"timer_id"},
	"create_timer":        {"program_id", "channel_id", "user_id", "name", "start_date", "end_date", "pre_padding_seconds", "post_padding_seconds", "is_pre_padding_required", "is_post_padding_required", "priority", "keep_until"},
	"update_timer":        {"timer_id", "channel_id", "user_id", "name", "start_date", "end_date", "pre_padding_seconds", "post_padding_seconds", "is_pre_padding_required", "is_post_padding_required", "priority", "keep_until", "confirm"},
	"cancel_timer":        {"timer_id", "confirm"},
	"cancel_series_timer": {"timer_id", "series_timer_id", "confirm"},
	"series_timers":       {"start_index", "limit", "sort_by", "sort_order"},
	"series_timer":        {"timer_id", "series_timer_id"},
	"create_series_timer": {"program_id", "name", "pre_padding_seconds", "post_padding_seconds", "is_pre_padding_required", "is_post_padding_required", "priority", "keep_until", "keep_up_to", "record_new_only", "record_any_time", "record_any_channel", "skip_episodes_in_library", "days", "day_pattern"},
	"update_series_timer": {"timer_id", "series_timer_id", "channel_id", "user_id", "name", "start_date", "end_date", "pre_padding_seconds", "post_padding_seconds", "is_pre_padding_required", "is_post_padding_required", "priority", "keep_until", "keep_up_to", "record_new_only", "record_any_time", "record_any_channel", "skip_episodes_in_library", "days", "day_pattern", "confirm"},
}

var liveTVWriteActions = map[string]bool{
	"delete_recording": true, "create_timer": true, "update_timer": true, "cancel_timer": true,
	"create_series_timer": true, "update_series_timer": true, "cancel_series_timer": true,
}

func validateLiveTVParams(args jf.LiveTVInput, opts jf.LiveTVTimerOptions) *mcp.CallToolResult {
	allowedList, ok := liveTVAllowedParamsByAction[args.Action]
	if !ok {
		return nil
	}
	allow := make(map[string]bool, len(allowedList))
	for _, k := range allowedList {
		allow[k] = true
	}

	checks := []struct {
		name string
		set  bool
	}{
		{"channel_id", strings.TrimSpace(args.ChannelID) != ""},
		{"channel_ids", len(args.ChannelIDs) > 0},
		{"program_id", strings.TrimSpace(args.ProgramID) != ""},
		{"recording_id", strings.TrimSpace(args.RecordingID) != ""},
		{"timer_id", strings.TrimSpace(args.TimerID) != ""},
		{"series_timer_id", strings.TrimSpace(args.SeriesTimerID) != ""},
		{"user_id", strings.TrimSpace(args.UserID) != ""},
		{"query", strings.TrimSpace(args.Query) != ""},
		{"type", strings.TrimSpace(args.Type) != ""},
		{"is_favorite", args.IsFavorite != nil},
		{"is_airing", args.IsAiring != nil},
		{"has_aired", args.HasAired != nil},
		{"min_start_date", strings.TrimSpace(args.MinStartDate) != ""},
		{"max_start_date", strings.TrimSpace(args.MaxStartDate) != ""},
		{"min_end_date", strings.TrimSpace(args.MinEndDate) != ""},
		{"max_end_date", strings.TrimSpace(args.MaxEndDate) != ""},
		{"is_movie", args.IsMovie != nil},
		{"is_series", args.IsSeries != nil},
		{"is_news", args.IsNews != nil},
		{"is_kids", opts.IsKids != nil},
		{"is_sports", args.IsSports != nil},
		{"genres", len(opts.Genres) > 0},
		{"status", strings.TrimSpace(opts.Status) != ""},
		{"is_in_progress", args.IsInProgress != nil},
		{"is_active", opts.IsActive != nil},
		{"is_scheduled", opts.IsScheduled != nil},
		{"start_index", args.StartIndex != nil},
		{"limit", args.Limit > 0},
		{"sort_by", strings.TrimSpace(args.SortBy) != ""},
		{"sort_order", strings.TrimSpace(args.SortOrder) != ""},
		{"name", strings.TrimSpace(args.Name) != ""},
		{"start_date", strings.TrimSpace(args.StartDate) != ""},
		{"end_date", strings.TrimSpace(args.EndDate) != ""},
		{"pre_padding_seconds", opts.PrePaddingSeconds != nil},
		{"post_padding_seconds", args.PostPaddingSeconds != nil},
		{"is_pre_padding_required", opts.IsPrePaddingRequired != nil},
		{"is_post_padding_required", opts.IsPostPaddingRequired != nil},
		{"priority", args.Priority != nil},
		{"keep_until", strings.TrimSpace(opts.KeepUntil) != ""},
		{"keep_up_to", args.KeepUpTo != nil},
		{"record_new_only", args.RecordNewOnly != nil},
		{"record_any_time", opts.RecordAnyTime != nil},
		{"record_any_channel", opts.RecordAnyChannel != nil},
		{"skip_episodes_in_library", args.SkipEpisodesInLibrary != nil},
		{"days", len(opts.Days) > 0},
		{"day_pattern", strings.TrimSpace(opts.DayPattern) != ""},
		{"confirm", args.Confirm != nil},
	}

	var stray []string
	for _, c := range checks {
		if c.set && !allow[c.name] {
			stray = append(stray, c.name)
		}
	}
	if len(stray) == 0 {
		return nil
	}
	suffix := ""
	if liveTVWriteActions[args.Action] {
		suffix = "; nothing changed"
	}
	if len(stray) == 1 {
		return jf.ErrResult("Parameter '%s' is not supported for action '%s'%s.", stray[0], args.Action, suffix)
	}
	return jf.ErrResult("Parameters %s are not supported for action '%s'%s.", strings.Join(stray, ", "), args.Action, suffix)
}

func liveTVAPIErr(err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
		return jf.ErrResult("Jellyfin returned 403 Forbidden: this account lacks EnableLiveTvAccess or EnableLiveTvManagement permission on its UserPolicy (%v).", err)
	}
	return jf.ErrResult("Jellyfin API error: %v", err)
}

func fetchLiveTVPaged(ctx context.Context, client jf.Client, endpoint string, params url.Values, startIdx, maxItems int) ([]map[string]any, int, *mcp.CallToolResult) {
	if startIdx > 0 {
		params.Set("StartIndex", strconv.Itoa(startIdx))
		params.Set("Limit", strconv.Itoa(maxItems))
		var page map[string]any
		if err := client.Get(ctx, endpoint, params, &page); err != nil {
			return nil, 0, liveTVAPIErr(err)
		}
		rawItems := mapsFromSlice(jf.ToSlice(page["Items"]))
		return rawItems, max(jf.GetInt(page, "TotalRecordCount"), startIdx+len(rawItems)), nil
	}
	rawItems, total, err := fetchLiveTVAllPages(ctx, client, endpoint, params, maxItems)
	if err != nil {
		return nil, 0, liveTVAPIErr(err)
	}
	return rawItems, total, nil
}

func setBoolQuery(params url.Values, key string, v *bool) {
	if v != nil {
		params.Set(key, strconv.FormatBool(*v))
	}
}

func derefInt(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

func nextPageOffset(startIdx, shown, total int) *int {
	if shown > 0 && startIdx+shown < total {
		next := startIdx + shown
		return &next
	}
	return nil
}

func fetchLiveTVAllPages(ctx context.Context, client jf.Client, endpoint string, params url.Values, maxItems int) ([]map[string]any, int, error) {
	raw, total, err := jf.FetchAllPages(ctx, client, endpoint, params, maxItems)
	if err != nil {
		return nil, 0, err
	}
	return mapsFromSlice(raw), total, nil
}

func mapsFromSlice(raw []any) []map[string]any {
	out := make([]map[string]any, 0, len(raw))
	for _, r := range raw {
		if m := jf.ToMap(r); m != nil {
			out = append(out, m)
		}
	}
	return out
}

func sliceMaps(items []map[string]any, startIdx, limit int) []map[string]any {
	return sliceGeneric(items, startIdx, limit)
}

func sliceGeneric[T any](items []T, startIdx, limit int) []T {
	if startIdx >= len(items) {
		return []T{}
	}
	if startIdx < 0 {
		startIdx = 0
	}
	end := len(items)
	if limit > 0 && startIdx+limit < end {
		end = startIdx + limit
	}
	return items[startIdx:end]
}

func firstText(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func cloneValues(v url.Values) url.Values {
	out := make(url.Values, len(v))
	for k, vals := range v {
		out[k] = slices.Clone(vals)
	}
	return out
}

// redactionMarkers are the strings redaction writes in place of a value. A
// configuration that carries one was built from redacted output.
var redactionMarkers = []string{jf.RedactedValue, "(path, credentials, and query removed)", "(URL withheld: it could not be parsed for redaction)"}

// containsRedaction reports whether any string in v, at any depth, carries a
// redaction marker.
func containsRedaction(v any) bool {
	switch val := v.(type) {
	case string:
		for _, m := range redactionMarkers {
			if strings.Contains(val, m) {
				return true
			}
		}
	case map[string]any:
		for _, item := range val {
			if containsRedaction(item) {
				return true
			}
		}
	case []any:
		for _, item := range val {
			if containsRedaction(item) {
				return true
			}
		}
	}
	return false
}

// redactLiveTVConfig redacts credentials in a livetv configuration section:
// tuner URLs and XMLTV provider URLs through jf.SanitizeURLCredentials, and listing providers'
// usernames and passwords.
func redactLiveTVConfig(config any) {
	m := jf.ToMap(config)
	for _, h := range jf.ToSlice(m["TunerHosts"]) {
		if hm := jf.ToMap(h); hm != nil {
			if u := jf.GetString(hm, "Url"); u != "" {
				hm["Url"] = jf.SanitizeURLCredentials(u)
			}
		}
	}
	for _, p := range jf.ToSlice(m["ListingProviders"]) {
		if pm := jf.ToMap(p); pm != nil {
			for _, k := range []string{"Username", "Password"} {
				if jf.GetString(pm, k) != "" {
					pm[k] = jf.RedactedValue
				}
			}
			if pathVal := jf.GetString(pm, "Path"); pathVal != "" {
				pm["Path"] = jf.SanitizeURLCredentials(pathVal)
			}
		}
	}
}
