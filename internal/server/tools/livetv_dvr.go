package tools

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func handleLiveTVRecordings(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	params := url.Values{
		"UserId":         {userID},
		"EnableUserData": {"true"},
		"Fields":         {"MediaSources,MediaStreams,Path,Genres,Overview"},
	}
	if rawCh := strings.TrimSpace(args.ChannelID); rawCh != "" {
		chID, _, resErr := resolveLiveTVChannelID(ctx, client, userID, rawCh)
		if resErr != nil {
			return jf.ErrResult("%s", resErr), nil, nil
		}
		params.Set("ChannelId", chID)
	}
	if st := strings.TrimSpace(opts.Status); st != "" {
		params.Set("Status", st)
	}
	setBoolQuery(params, "IsInProgress", args.IsInProgress)
	if stID := strings.TrimSpace(args.SeriesTimerID); stID != "" {
		params.Set("SeriesTimerId", stID)
	}
	setBoolQuery(params, "IsMovie", args.IsMovie)
	setBoolQuery(params, "IsSeries", args.IsSeries)
	setBoolQuery(params, "IsKids", opts.IsKids)
	setBoolQuery(params, "IsSports", args.IsSports)
	setBoolQuery(params, "IsNews", args.IsNews)

	maxItems := jf.ClampInt(args.Limit, 25, jf.MaxLimitCap)
	startIdx := derefInt(args.StartIndex)
	needsPostFilter := strings.TrimSpace(args.Query) != "" || strings.TrimSpace(opts.Status) != "" ||
		args.IsInProgress != nil || strings.TrimSpace(args.SeriesTimerID) != "" ||
		args.IsMovie != nil || args.IsSeries != nil || args.IsNews != nil || args.IsSports != nil || opts.IsKids != nil

	if needsPostFilter {
		allRaw, _, fErr := fetchLiveTVAllPages(ctx, client, "/LiveTv/Recordings", params, jf.MaxLimitCap)
		if fErr != nil {
			return liveTVAPIErr(fErr), nil, nil
		}
		allProjected := make([]jf.LiveTVRecordingInfo, 0, len(allRaw))
		for _, m := range allRaw {
			rec := jf.LiveTVRecordingFrom(m, false)
			if matchesRecordingFilters(rec, args, opts) {
				allProjected = append(allProjected, rec)
			}
		}
		total := len(allProjected)
		sliced := sliceGeneric(allProjected, startIdx, maxItems)
		shown := len(sliced)
		return nil, &jf.LiveTVOutput{
			ActionScope:      fmt.Sprintf("Recordings (%d of %d) for user '%s'", shown, total, userLabel),
			EvaluatedForUser: userLabel,
			TotalCount:       &total,
			Shown:            &shown,
			NextStartIndex:   nextPageOffset(startIdx, shown, total),
			Recordings:       &sliced,
			Notes:            moreNote(shown, total, maxItems, "pass start_index or query"),
		}, nil
	}

	rawItems, total, errRes := fetchLiveTVPaged(ctx, client, "/LiveTv/Recordings", params, startIdx, maxItems)
	if errRes != nil {
		return errRes, nil, nil
	}
	items := make([]jf.LiveTVRecordingInfo, 0, len(rawItems))
	for _, m := range rawItems {
		items = append(items, jf.LiveTVRecordingFrom(m, false))
	}
	shown := len(items)
	return nil, &jf.LiveTVOutput{
		ActionScope:      fmt.Sprintf("Recordings (%d of %d) for user '%s'", shown, total, userLabel),
		EvaluatedForUser: userLabel,
		TotalCount:       &total,
		Shown:            &shown,
		NextStartIndex:   nextPageOffset(startIdx, shown, total),
		Recordings:       &items,
		Notes:            moreNote(shown, total, maxItems, "pass start_index"),
	}, nil
}

func handleLiveTVRecording(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	recID := strings.TrimSpace(args.RecordingID)
	if recID == "" {
		return jf.ErrResult("recording_id is required for action 'recording'. Use action='recordings' to find recording IDs."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	var rec map[string]any
	endpoint := fmt.Sprintf("/LiveTv/Recordings/%s", jf.SanitizeID(recID))
	if err := client.Get(ctx, endpoint, url.Values{"userId": {userID}}, &rec); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	info := jf.LiveTVRecordingFrom(rec, true)
	return nil, &jf.LiveTVOutput{
		ActionScope:      fmt.Sprintf("DVR recording '%s'", info.Name),
		EvaluatedForUser: userLabel,
		Recording:        &info,
	}, nil
}

func handleLiveTVRecordingFolders(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	var result map[string]any
	if err := client.Get(ctx, "/LiveTv/Recordings/Folders", url.Values{"userId": {userID}}, &result); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	folders := jf.ItemsFrom(result)
	total := max(jf.GetInt(result, "TotalRecordCount"), len(folders))
	shown := len(folders)
	return nil, &jf.LiveTVOutput{
		ActionScope:      fmt.Sprintf("DVR recording folders (%d) for user '%s'", shown, userLabel),
		EvaluatedForUser: userLabel,
		TotalCount:       &total,
		Shown:            &shown,
		RecordingFolders: &folders,
	}, nil
}

func handleLiveTVDeleteRecording(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	recID := strings.TrimSpace(args.RecordingID)
	if recID == "" {
		return jf.ErrResult("recording_id is required for delete_recording; nothing changed."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	var rec map[string]any
	recParams := url.Values{}
	if uid, uErr := client.GetUserID(ctx); uErr == nil && uid != "" {
		recParams.Set("userId", uid)
	}
	if err := client.Get(ctx, "/LiveTv/Recordings/"+jf.SanitizeID(recID), recParams, &rec); err != nil {
		return liveTVPreGateErr("recording", recID, "recordings", err), nil, nil
	}
	recInfo := jf.LiveTVRecordingFrom(rec, false)
	label := formatRecordingPreviewLabel(recInfo, recID)
	cutoff := ""
	if strings.EqualFold(jf.GetString(rec, "Status"), "InProgress") {
		cutoff = " WARNING: this recording is currently InProgress, so deleting it cuts off the active live capture immediately."
	}
	prompt := fmt.Sprintf("Delete recording '%s' permanently?%s Its media file is removed from disk and cannot be restored.", label, cutoff)
	if pass, gated, status, gateMsg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, prompt)); gated {
		if pass != nil {
			return pass, nil, nil
		}
		return nil, &jf.LiveTVOutput{
			Status:      status,
			ActionScope: "delete_recording",
			Recording:   &recInfo,
			Message:     gateMsg,
		}, nil
	}
	if err := client.Del(ctx, fmt.Sprintf("/LiveTv/Recordings/%s", jf.SanitizeID(recID)), nil); err != nil {
		return liveTVWriteErr("Failed to delete recording", err, "Check 'recordings' to see whether the recording still exists before retrying."), nil, nil
	}
	return nil, &jf.LiveTVOutput{
		ActionScope: "delete_recording",
		Message:     fmt.Sprintf("Recording '%s' permanently deleted from disk.", label),
	}, nil
}

func handleLiveTVTimers(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	params := url.Values{}
	if rawCh := strings.TrimSpace(args.ChannelID); rawCh != "" {
		userID, _, _ := resolveTargetUser(ctx, client, args.UserID)
		chID, _, resErr := resolveLiveTVChannelID(ctx, client, userID, rawCh)
		if resErr != nil {
			return jf.ErrResult("%s", resErr), nil, nil
		}
		params.Set("channelId", chID)
	}
	if stID := strings.TrimSpace(args.SeriesTimerID); stID != "" {
		params.Set("seriesTimerId", stID)
	}
	setBoolQuery(params, "isActive", opts.IsActive)
	setBoolQuery(params, "isScheduled", opts.IsScheduled)

	var result map[string]any
	if err := client.Get(ctx, "/LiveTv/Timers", params, &result); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	rawAll := mapsFromSlice(jf.ToSlice(result["Items"]))
	projected := make([]jf.LiveTVTimerInfo, 0, len(rawAll))
	for _, m := range rawAll {
		projected = append(projected, jf.LiveTVTimerFrom(m))
	}
	total := max(jf.GetInt(result, "TotalRecordCount"), len(projected))
	maxItems := jf.ClampInt(args.Limit, 100, jf.MaxLimitCap)
	startIdx := derefInt(args.StartIndex)
	items := sliceGeneric(projected, startIdx, maxItems)
	shown := len(items)
	return nil, &jf.LiveTVOutput{
		ActionScope:    fmt.Sprintf("Scheduled one-time timers (%d of %d)", shown, total),
		TotalCount:     &total,
		Shown:          &shown,
		NextStartIndex: nextPageOffset(startIdx, shown, total),
		Timers:         &items,
		Notes:          moreNote(shown, total, maxItems, "pass start_index, channel_id, or series_timer_id"),
	}, nil
}

func handleLiveTVTimer(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	tID := strings.TrimSpace(args.TimerID)
	if tID == "" {
		return jf.ErrResult("timer_id is required for action 'timer'. Use action='timers' to find timer IDs."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	var raw map[string]any
	if err := client.Get(ctx, "/LiveTv/Timers/"+jf.SanitizeID(tID), nil, &raw); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	info := jf.LiveTVTimerFrom(raw)
	return nil, &jf.LiveTVOutput{
		ActionScope: fmt.Sprintf("Scheduled timer '%s'", info.Name),
		Timer:       &info,
	}, nil
}

func handleLiveTVCreateTimer(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	progID := strings.TrimSpace(args.ProgramID)
	rawCh := strings.TrimSpace(args.ChannelID)
	if progID == "" && (rawCh == "" || strings.TrimSpace(args.StartDate) == "" || strings.TrimSpace(args.EndDate) == "") {
		return jf.ErrResult("Provide program_id (from 'programs'), or manual channel_id + start_date + end_date to create a timer; nothing changed."), nil, nil
	}
	defParams := url.Values{}
	if progID != "" {
		defParams = url.Values{"programId": {progID}}
	}
	var body map[string]any
	if err := client.Get(ctx, "/LiveTv/Timers/Defaults", defParams, &body); err != nil {
		return liveTVWriteErr("Failed to get timer defaults", err, "Verify program_id with 'programs' before retrying."), nil, nil
	}
	if body == nil {
		body = make(map[string]any)
	}
	if progID == "" {
		userID, _, _ := resolveTargetUser(ctx, client, args.UserID)
		chID, chLabel, resErr := resolveLiveTVChannelID(ctx, client, userID, rawCh)
		if resErr != nil {
			return jf.ErrResult("%s", resErr), nil, nil
		}
		delete(body, "ProgramId")
		delete(body, "ExternalProgramId")
		body["ChannelId"] = chID
		if chLabel != "" {
			body["ChannelName"] = chLabel
		}
		if strings.TrimSpace(args.Name) == "" && strings.TrimSpace(jf.GetString(body, "Name")) == "" {
			body["Name"] = "Manual Recording"
		}
	} else if rawCh != "" {
		userID, _, _ := resolveTargetUser(ctx, client, args.UserID)
		chID, _, resErr := resolveLiveTVChannelID(ctx, client, userID, rawCh)
		if resErr != nil {
			return jf.ErrResult("%s", resErr), nil, nil
		}
		body["ChannelId"] = chID
	}
	if err := applyTimerOverrides(body, args, opts, false); err != nil {
		return jf.ErrResult("%s", err), nil, nil
	}
	if err := client.PostNoContent(ctx, "/LiveTv/Timers", nil, body); err != nil {
		return liveTVWriteErr("Failed to create timer", err, "Check 'timers' to see whether the timer was created before retrying."), nil, nil
	}
	created := lookupCreatedTimer(ctx, client, body)
	msg := fmt.Sprintf("Recording timer created for '%s' (pre_padding=%ds, post_padding=%ds, priority=%d, keep_until=%s).",
		created.Name, created.PrePaddingSeconds, created.PostPaddingSeconds, created.Priority, firstText(created.KeepUntil, "UntilDeleted"))
	return nil, &jf.LiveTVOutput{
		ActionScope: "create_timer",
		Timer:       &created,
		Message:     msg,
	}, nil
}

func handleLiveTVUpdateTimer(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	tID := strings.TrimSpace(args.TimerID)
	if tID == "" {
		return jf.ErrResult("timer_id is required for update_timer; nothing changed."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	var current map[string]any
	if err := client.Get(ctx, "/LiveTv/Timers/"+jf.SanitizeID(tID), nil, &current); err != nil {
		return liveTVPreGateErr("timer", tID, "timers", err), nil, nil
	}
	updated := jf.MergeConfig(current, nil)
	if rawCh := strings.TrimSpace(args.ChannelID); rawCh != "" {
		userID, _, _ := resolveTargetUser(ctx, client, args.UserID)
		chID, _, resErr := resolveLiveTVChannelID(ctx, client, userID, rawCh)
		if resErr != nil {
			return jf.ErrResult("%s", resErr), nil, nil
		}
		updated["ChannelId"] = chID
	}
	if err := applyTimerOverrides(updated, args, opts, false); err != nil {
		return jf.ErrResult("%s", err), nil, nil
	}
	changes := jf.DiffConfig(current, updated)
	if len(changes) == 0 {
		info := jf.LiveTVTimerFrom(current)
		return nil, &jf.LiveTVOutput{
			ActionScope: "update_timer (no changes)",
			Timer:       &info,
			Message:     fmt.Sprintf("Timer '%s' already has those settings; nothing changed.", info.Name),
		}, nil
	}
	tName := firstText(jf.GetString(current, "Name"), tID)
	prompt := fmt.Sprintf("Update scheduled recording timer '%s'? Changes: %s.", tName, jf.FormatConfigChanges(changes))
	if pass, gated, status, gateMsg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, prompt)); gated {
		if pass != nil {
			return pass, nil, nil
		}
		curInfo := jf.LiveTVTimerFrom(current)
		return nil, &jf.LiveTVOutput{
			Status:      status,
			ActionScope: "update_timer",
			Timer:       &curInfo,
			Message:     gateMsg,
		}, nil
	}
	if err := client.PostNoContent(ctx, "/LiveTv/Timers/"+jf.SanitizeID(tID), nil, updated); err != nil {
		return liveTVWriteErr("Failed to update timer", err, "Check 'timer' to inspect current settings before retrying."), nil, nil
	}
	info := jf.LiveTVTimerFrom(updated)
	return nil, &jf.LiveTVOutput{
		ActionScope: "update_timer",
		Timer:       &info,
		Message:     fmt.Sprintf("Timer '%s' updated (%s).", info.Name, jf.FormatConfigChanges(changes)),
	}, nil
}

func handleLiveTVCancelTimer(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	tID := strings.TrimSpace(args.TimerID)
	if tID == "" {
		return jf.ErrResult("timer_id is required for cancel_timer (use 'timers' to find one-time timer IDs); nothing changed."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	var timer map[string]any
	if err := client.Get(ctx, "/LiveTv/Timers/"+jf.SanitizeID(tID), nil, &timer); err != nil {
		return liveTVPreGateErr("timer", tID, "timers", err), nil, nil
	}
	tLabel := formatTimerMapLabel(timer, tID)
	cutoff := "The program will not be recorded."
	if strings.EqualFold(jf.GetString(timer, "Status"), "InProgress") {
		cutoff = "WARNING: this timer is currently InProgress, so cancelling it cuts off the active live recording immediately."
	}
	if pass, gated, status, gateMsg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Cancel scheduled recording timer %s? %s", tLabel, cutoff))); gated {
		if pass != nil {
			return pass, nil, nil
		}
		curInfo := jf.LiveTVTimerFrom(timer)
		return nil, &jf.LiveTVOutput{
			Status:      status,
			ActionScope: "cancel_timer",
			Timer:       &curInfo,
			Message:     gateMsg,
		}, nil
	}
	if err := client.Del(ctx, fmt.Sprintf("/LiveTv/Timers/%s", jf.SanitizeID(tID)), nil); err != nil {
		return liveTVWriteErr("Failed to cancel timer", err, "Check 'timers' to see whether the timer remains before retrying."), nil, nil
	}
	return nil, &jf.LiveTVOutput{ActionScope: "cancel_timer", Message: fmt.Sprintf("Timer %s cancelled.", tLabel)}, nil
}

func handleLiveTVSeriesTimers(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	params := url.Values{}
	if sb := strings.TrimSpace(args.SortBy); sb != "" {
		params.Set("sortBy", sb)
	}
	if so := strings.TrimSpace(args.SortOrder); so != "" {
		normSO, ok := normalizeSortOrder(so)
		if !ok {
			return jf.ErrResult("invalid sort_order %q (valid values: Ascending, Descending)", so), nil, nil
		}
		params.Set("sortOrder", normSO)
	}
	var result map[string]any
	if err := client.Get(ctx, "/LiveTv/SeriesTimers", params, &result); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	rawAll := mapsFromSlice(jf.ToSlice(result["Items"]))
	projected := make([]jf.LiveTVSeriesTimerInfo, 0, len(rawAll))
	for _, m := range rawAll {
		projected = append(projected, jf.LiveTVSeriesTimerFrom(m))
	}
	sortSeriesTimersIfRequested(projected, args.SortBy, args.SortOrder)
	total := max(jf.GetInt(result, "TotalRecordCount"), len(projected))
	maxItems := jf.ClampInt(args.Limit, 100, jf.MaxLimitCap)
	startIdx := derefInt(args.StartIndex)
	items := sliceGeneric(projected, startIdx, maxItems)
	shown := len(items)
	return nil, &jf.LiveTVOutput{
		ActionScope:    fmt.Sprintf("Series recording rules (%d of %d)", shown, total),
		TotalCount:     &total,
		Shown:          &shown,
		NextStartIndex: nextPageOffset(startIdx, shown, total),
		SeriesTimers:   &items,
		Notes:          moreNote(shown, total, maxItems, "pass start_index"),
	}, nil
}

func handleLiveTVSeriesTimer(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	stID := firstText(args.TimerID, args.SeriesTimerID)
	if stID == "" {
		return jf.ErrResult("timer_id is required for action 'series_timer'. Use action='series_timers' to find series rule IDs."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	var raw map[string]any
	if err := client.Get(ctx, "/LiveTv/SeriesTimers/"+jf.SanitizeID(stID), nil, &raw); err != nil {
		return liveTVAPIErr(err), nil, nil
	}
	info := jf.LiveTVSeriesTimerFrom(raw)
	return nil, &jf.LiveTVOutput{
		ActionScope: fmt.Sprintf("Series recording rule '%s'", info.Name),
		SeriesTimer: &info,
	}, nil
}

func handleLiveTVCreateSeriesTimer(ctx context.Context, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	progID := strings.TrimSpace(args.ProgramID)
	if progID == "" {
		return jf.ErrResult("program_id is required for create_series_timer (use 'programs' to find a program ID); nothing changed."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	var defaults map[string]any
	if err := client.Get(ctx, "/LiveTv/Timers/Defaults", url.Values{"programId": {progID}}, &defaults); err != nil {
		return liveTVWriteErr("Failed to get timer defaults", err, "Verify program_id with 'programs' before retrying."), nil, nil
	}
	if defaults == nil {
		defaults = make(map[string]any)
	}
	if err := applyTimerOverrides(defaults, args, opts, true); err != nil {
		return jf.ErrResult("%s", err), nil, nil
	}
	if err := client.PostNoContent(ctx, "/LiveTv/SeriesTimers", nil, defaults); err != nil {
		return liveTVWriteErr("Failed to create series timer", err, "Check 'series_timers' to see whether the rule was created before retrying."), nil, nil
	}
	created := jf.LiveTVSeriesTimerFrom(defaults)
	created.ID = ""
	if actual, rawActual := lookupCreatedSeriesTimer(ctx, client, defaults); actual.ID != "" {
		created = actual
		needPatch := false
		if args.Priority != nil && created.Priority != *args.Priority && rawActual != nil {
			rawActual["Priority"] = *args.Priority
			needPatch = true
		}
		if args.KeepUpTo != nil && created.KeepUpTo != *args.KeepUpTo && rawActual != nil {
			rawActual["KeepUpTo"] = *args.KeepUpTo
			needPatch = true
		}
		if needPatch {
			if uErr := client.PostNoContent(ctx, "/LiveTv/SeriesTimers/"+jf.SanitizeID(actual.ID), nil, rawActual); uErr == nil {
				created = jf.LiveTVSeriesTimerFrom(rawActual)
			}
		}
	}
	msg := fmt.Sprintf("Series recording rule created for '%s' (id=%s, record_new_only=%t, skip_episodes_in_library=%t, keep_up_to=%d, keep_until=%s, pre_padding=%ds, post_padding=%ds, priority=%d).",
		created.Name, created.ID, created.RecordNewOnly, created.SkipEpisodesInLibrary, created.KeepUpTo, firstText(created.KeepUntil, "UntilDeleted"), created.PrePaddingSeconds, created.PostPaddingSeconds, created.Priority)
	return nil, &jf.LiveTVOutput{
		ActionScope: "create_series_timer",
		SeriesTimer: &created,
		Message:     msg,
	}, nil
}

func handleLiveTVUpdateSeriesTimer(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	stID := firstText(args.TimerID, args.SeriesTimerID)
	if stID == "" {
		return jf.ErrResult("timer_id is required for update_series_timer (use 'series_timers' to find series rule IDs); nothing changed."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	var current map[string]any
	if err := client.Get(ctx, "/LiveTv/SeriesTimers/"+jf.SanitizeID(stID), nil, &current); err != nil {
		return liveTVPreGateErr("series timer", stID, "series_timers", err), nil, nil
	}
	updated := jf.MergeConfig(current, nil)
	if rawCh := strings.TrimSpace(args.ChannelID); rawCh != "" {
		userID, _, _ := resolveTargetUser(ctx, client, args.UserID)
		chID, _, resErr := resolveLiveTVChannelID(ctx, client, userID, rawCh)
		if resErr != nil {
			return jf.ErrResult("%s", resErr), nil, nil
		}
		updated["ChannelId"] = chID
	}
	if err := applyTimerOverrides(updated, args, opts, true); err != nil {
		return jf.ErrResult("%s", err), nil, nil
	}
	changes := jf.DiffConfig(current, updated)
	if len(changes) == 0 {
		info := jf.LiveTVSeriesTimerFrom(current)
		return nil, &jf.LiveTVOutput{
			ActionScope: "update_series_timer (no changes)",
			SeriesTimer: &info,
			Message:     fmt.Sprintf("Series recording rule '%s' already has those settings; nothing changed.", info.Name),
		}, nil
	}
	stName := firstText(jf.GetString(current, "Name"), stID)
	prompt := fmt.Sprintf("Update series recording rule '%s'? Changes: %s.", stName, jf.FormatConfigChanges(changes))
	if pass, gated, status, gateMsg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, prompt)); gated {
		if pass != nil {
			return pass, nil, nil
		}
		curInfo := jf.LiveTVSeriesTimerFrom(current)
		return nil, &jf.LiveTVOutput{
			Status:      status,
			ActionScope: "update_series_timer",
			SeriesTimer: &curInfo,
			Message:     gateMsg,
		}, nil
	}
	if err := client.PostNoContent(ctx, "/LiveTv/SeriesTimers/"+jf.SanitizeID(stID), nil, updated); err != nil {
		return liveTVWriteErr("Failed to update series timer", err, "Check 'series_timer' to inspect current rule settings before retrying."), nil, nil
	}
	info := jf.LiveTVSeriesTimerFrom(updated)
	return nil, &jf.LiveTVOutput{
		ActionScope: "update_series_timer",
		SeriesTimer: &info,
		Message:     fmt.Sprintf("Series recording rule '%s' updated (%s).", info.Name, jf.FormatConfigChanges(changes)),
	}, nil
}

func handleLiveTVCancelSeriesTimer(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) (*mcp.CallToolResult, *jf.LiveTVOutput, error) {
	stID := firstText(args.TimerID, args.SeriesTimerID)
	if stID == "" {
		return jf.ErrResult("timer_id is required for cancel_series_timer (use 'series_timers' to find series rule IDs); nothing changed."), nil, nil
	}
	if res := validateLiveTVParams(args, opts); res != nil {
		return res, nil, nil
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res, nil, nil
	}
	var st map[string]any
	if err := client.Get(ctx, "/LiveTv/SeriesTimers/"+jf.SanitizeID(stID), nil, &st); err != nil {
		return liveTVPreGateErr("series timer", stID, "series_timers", err), nil, nil
	}
	stLabel := formatTimerMapLabel(st, stID)
	pendingCount, activeCount := countSeriesPendingTimers(ctx, client, stID)
	consequence := "Future episodes will not be recorded, while completed recordings stay on disk."
	if pendingCount > 0 {
		consequence = fmt.Sprintf("%d scheduled upcoming episode timer(s) will be cancelled, while completed recordings stay on disk.", pendingCount)
	}
	if activeCount > 0 {
		consequence = fmt.Sprintf("WARNING: %d episode recording is currently InProgress and will be cut off immediately, and %d scheduled episode timer(s) will be cancelled; completed recordings stay on disk.", activeCount, pendingCount)
	}
	if pass, gated, status, gateMsg := typedGateOutcome(jf.DestructiveGate(ctx, req, args.Confirm, fmt.Sprintf("Cancel series recording rule %s? %s", stLabel, consequence))); gated {
		if pass != nil {
			return pass, nil, nil
		}
		curInfo := jf.LiveTVSeriesTimerFrom(st)
		return nil, &jf.LiveTVOutput{
			Status:      status,
			ActionScope: "cancel_series_timer",
			SeriesTimer: &curInfo,
			Message:     gateMsg,
		}, nil
	}
	if err := client.Del(ctx, fmt.Sprintf("/LiveTv/SeriesTimers/%s", jf.SanitizeID(stID)), nil); err != nil {
		return liveTVWriteErr("Failed to cancel series timer", err, "Check 'series_timers' to see whether the rule remains before retrying."), nil, nil
	}
	return nil, &jf.LiveTVOutput{ActionScope: "cancel_series_timer", Message: fmt.Sprintf("Series recording rule %s cancelled.", stLabel)}, nil
}

func sortSeriesTimersIfRequested(items []jf.LiveTVSeriesTimerInfo, sortBy, sortOrder string) {
	sb := strings.ToLower(strings.TrimSpace(sortBy))
	if sb == "" || len(items) < 2 {
		return
	}
	desc := strings.HasPrefix(strings.ToLower(strings.TrimSpace(sortOrder)), "desc")
	slices.SortStableFunc(items, func(a, b jf.LiveTVSeriesTimerInfo) int {
		var c int
		switch sb {
		case "priority":
			c = cmp.Compare(a.Priority, b.Priority)
		case "sortname", "name":
			c = cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
		case "startdate":
			c = cmp.Compare(a.StartDate, b.StartDate)
		default:
			return 0
		}
		if desc {
			return -c
		}
		return c
	})
}

func applyTimerOverrides(body map[string]any, args jf.LiveTVInput, opts jf.LiveTVTimerOptions, isSeries bool) error {
	if nm := strings.TrimSpace(args.Name); nm != "" {
		body["Name"] = nm
	}
	if sd := strings.TrimSpace(args.StartDate); sd != "" {
		utcSD, err := parseLiveTVInstantUTC(sd, "start_date")
		if err != nil {
			return err
		}
		body["StartDate"] = utcSD
	}
	if ed := strings.TrimSpace(args.EndDate); ed != "" {
		utcED, err := parseLiveTVInstantUTC(ed, "end_date")
		if err != nil {
			return err
		}
		body["EndDate"] = utcED
	}
	if sd, ed := jf.GetString(body, "StartDate"), jf.GetString(body, "EndDate"); sd != "" && ed != "" && (strings.TrimSpace(args.StartDate) != "" || strings.TrimSpace(args.EndDate) != "") {
		tStart, okS := jf.ParseTime(sd)
		tEnd, okE := jf.ParseTime(ed)
		if okS && okE && !tEnd.After(tStart) {
			return fmt.Errorf("end_date (%s) must be after start_date (%s); nothing changed", args.EndDate, args.StartDate)
		}
	}
	if opts.PrePaddingSeconds != nil {
		if *opts.PrePaddingSeconds < 0 {
			return fmt.Errorf("pre_padding_seconds must be 0 or greater (got %d); nothing changed", *opts.PrePaddingSeconds)
		}
		body["PrePaddingSeconds"] = *opts.PrePaddingSeconds
		if *opts.PrePaddingSeconds > 0 && opts.IsPrePaddingRequired == nil {
			body["IsPrePaddingRequired"] = true
		}
	}
	if args.PostPaddingSeconds != nil {
		if *args.PostPaddingSeconds < 0 {
			return fmt.Errorf("post_padding_seconds must be 0 or greater (got %d); nothing changed", *args.PostPaddingSeconds)
		}
		body["PostPaddingSeconds"] = *args.PostPaddingSeconds
		if *args.PostPaddingSeconds > 0 && opts.IsPostPaddingRequired == nil {
			body["IsPostPaddingRequired"] = true
		}
	}
	if opts.IsPrePaddingRequired != nil {
		body["IsPrePaddingRequired"] = *opts.IsPrePaddingRequired
	}
	if opts.IsPostPaddingRequired != nil {
		body["IsPostPaddingRequired"] = *opts.IsPostPaddingRequired
	}
	if args.Priority != nil {
		body["Priority"] = *args.Priority
	}
	if ku := strings.TrimSpace(opts.KeepUntil); ku != "" {
		canonKU, err := normalizeKeepUntil(ku)
		if err != nil {
			return err
		}
		body["KeepUntil"] = canonKU
	}
	if !isSeries {
		return nil
	}
	return applySeriesTimerOverrides(body, args, opts)
}

func applySeriesTimerOverrides(body map[string]any, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) error {
	if args.KeepUpTo != nil {
		if *args.KeepUpTo < 0 {
			return fmt.Errorf("keep_up_to must be 0 or greater (got %d); nothing changed", *args.KeepUpTo)
		}
		body["KeepUpTo"] = *args.KeepUpTo
	}
	if args.RecordNewOnly != nil {
		body["RecordNewOnly"] = *args.RecordNewOnly
	}
	if opts.RecordAnyTime != nil {
		body["RecordAnyTime"] = *opts.RecordAnyTime
	}
	if opts.RecordAnyChannel != nil {
		body["RecordAnyChannel"] = *opts.RecordAnyChannel
	}
	if args.SkipEpisodesInLibrary != nil {
		body["SkipEpisodesInLibrary"] = *args.SkipEpisodesInLibrary
	}
	if len(opts.Days) > 0 {
		days, err := normalizeDaysOfWeek(opts.Days)
		if err != nil {
			return err
		}
		body["Days"] = days
	}
	if dp := strings.TrimSpace(opts.DayPattern); dp != "" {
		canonDP, err := normalizeDayPattern(dp)
		if err != nil {
			return err
		}
		body["DayPattern"] = canonDP
	}
	return nil
}

func normalizeKeepUntil(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "untildeleted":
		return "UntilDeleted", nil
	case "untilspaceneeded":
		return "UntilSpaceNeeded", nil
	case "untilwatched":
		return "UntilWatched", nil
	case "untildate":
		return "UntilDate", nil
	default:
		return "", fmt.Errorf("invalid keep_until %q (valid values: UntilDeleted, UntilSpaceNeeded, UntilWatched, UntilDate); nothing changed", raw)
	}
}

func normalizeDayPattern(raw string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "daily":
		return "Daily", nil
	case "weekdays":
		return "Weekdays", nil
	case "weekends":
		return "Weekends", nil
	default:
		return "", fmt.Errorf("invalid day_pattern %q (valid values: Daily, Weekdays, Weekends); nothing changed", raw)
	}
}

func normalizeDaysOfWeek(raw []string) ([]string, error) {
	canon := map[string]string{
		"sunday": "Sunday", "sun": "Sunday",
		"monday": "Monday", "mon": "Monday",
		"tuesday": "Tuesday", "tue": "Tuesday", "tues": "Tuesday",
		"wednesday": "Wednesday", "wed": "Wednesday",
		"thursday": "Thursday", "thu": "Thursday", "thurs": "Thursday",
		"friday": "Friday", "fri": "Friday",
		"saturday": "Saturday", "sat": "Saturday",
	}
	out := make([]string, 0, len(raw))
	for _, r := range raw {
		c, ok := canon[strings.ToLower(strings.TrimSpace(r))]
		if !ok {
			return nil, fmt.Errorf("invalid day %q in days (valid values: Sunday..Saturday); nothing changed", r)
		}
		if !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out, nil
}

func lookupCreatedTimer(ctx context.Context, client jf.Client, posted map[string]any) jf.LiveTVTimerInfo {
	fallback := jf.LiveTVTimerFrom(posted)
	params := url.Values{}
	if chID := jf.GetString(posted, "ChannelId"); chID != "" {
		params.Set("channelId", chID)
	}
	var res map[string]any
	if err := client.Get(ctx, "/LiveTv/Timers", params, &res); err != nil {
		return fallback
	}
	wantProg := jf.GetString(posted, "ProgramId")
	wantName := jf.GetString(posted, "Name")
	for _, m := range mapsFromSlice(jf.ToSlice(res["Items"])) {
		if wantProg != "" && jf.GetString(m, "ProgramId") == wantProg {
			return jf.LiveTVTimerFrom(m)
		}
		if wantProg == "" && wantName != "" && jf.GetString(m, "Name") == wantName {
			return jf.LiveTVTimerFrom(m)
		}
	}
	return fallback
}

func lookupCreatedSeriesTimer(ctx context.Context, client jf.Client, posted map[string]any) (jf.LiveTVSeriesTimerInfo, map[string]any) {
	var res map[string]any
	if err := client.Get(ctx, "/LiveTv/SeriesTimers", nil, &res); err != nil {
		return jf.LiveTVSeriesTimerInfo{}, nil
	}
	wantProg := jf.GetString(posted, "ProgramId")
	wantName := jf.GetString(posted, "Name")
	for _, m := range mapsFromSlice(jf.ToSlice(res["Items"])) {
		if (wantProg != "" && jf.GetString(m, "ProgramId") == wantProg) || (wantName != "" && jf.GetString(m, "Name") == wantName) {
			return jf.LiveTVSeriesTimerFrom(m), m
		}
	}
	return jf.LiveTVSeriesTimerInfo{}, nil
}

func countSeriesPendingTimers(ctx context.Context, client jf.Client, seriesTimerID string) (pending int, inProgress int) {
	var res map[string]any
	if err := client.Get(ctx, "/LiveTv/Timers", url.Values{"seriesTimerId": {seriesTimerID}}, &res); err != nil {
		return 0, 0
	}
	for _, m := range mapsFromSlice(jf.ToSlice(res["Items"])) {
		if !strings.EqualFold(jf.GetString(m, "SeriesTimerId"), seriesTimerID) {
			continue
		}
		st := jf.GetString(m, "Status")
		if strings.EqualFold(st, "InProgress") {
			inProgress++
		} else if !strings.EqualFold(st, "Completed") && !strings.EqualFold(st, "Cancelled") {
			pending++
		}
	}
	return pending, inProgress
}

func matchesRecordingFilters(rec jf.LiveTVRecordingInfo, args jf.LiveTVInput, opts jf.LiveTVTimerOptions) bool {
	if q := strings.ToLower(strings.TrimSpace(args.Query)); q != "" {
		if !strings.Contains(strings.ToLower(rec.Name), q) &&
			!strings.Contains(strings.ToLower(rec.SeriesName), q) &&
			!strings.Contains(strings.ToLower(rec.EpisodeTitle), q) {
			return false
		}
	}
	if st := strings.TrimSpace(opts.Status); st != "" && !strings.EqualFold(rec.Status, st) {
		return false
	}
	if args.IsInProgress != nil && strings.EqualFold(rec.Status, "InProgress") != *args.IsInProgress {
		return false
	}
	if stID := strings.TrimSpace(args.SeriesTimerID); stID != "" && !strings.EqualFold(jf.NormalizeID(rec.SeriesTimerID), jf.NormalizeID(stID)) {
		return false
	}
	for _, flag := range []struct {
		want *bool
		got  bool
	}{
		{args.IsMovie, rec.IsMovie},
		{args.IsSeries, rec.IsSeries},
		{args.IsNews, rec.IsNews},
		{args.IsSports, rec.IsSports},
		{opts.IsKids, rec.IsKids},
	} {
		if flag.want != nil && flag.got != *flag.want {
			return false
		}
	}
	return true
}

func formatRecordingPreviewLabel(rec jf.LiveTVRecordingInfo, fallbackID string) string {
	title := rec.Name
	if rec.SeriesName != "" && rec.Name != "" && !strings.EqualFold(rec.SeriesName, rec.Name) {
		title = rec.SeriesName + " - " + rec.Name
	} else if rec.EpisodeTitle != "" && !strings.EqualFold(rec.EpisodeTitle, rec.Name) {
		title = rec.Name + " - " + rec.EpisodeTitle
	}
	if title == "" {
		title = fallbackID
	}
	var meta []string
	if rec.ChannelName != "" {
		meta = append(meta, rec.ChannelName)
	}
	if rec.StartTime != "" {
		meta = append(meta, rec.StartTime)
	} else if rec.DateCreated != "" {
		meta = append(meta, rec.DateCreated)
	}
	if rec.SizeBytes > 0 {
		meta = append(meta, jf.FormatByteSize(rec.SizeBytes))
	}
	if len(meta) > 0 {
		return fmt.Sprintf("%s (%s)", title, strings.Join(meta, ", "))
	}
	return title
}

func formatTimerMapLabel(timer map[string]any, fallbackID string) string {
	name := jf.GetString(timer, "Name")
	if name == "" {
		return fmt.Sprintf("'%s'", fallbackID)
	}
	var details []string
	if ch := jf.GetString(timer, "ChannelName"); ch != "" {
		details = append(details, ch)
	}
	if start := jf.LocalDateTime(jf.GetString(timer, "StartDate")); start != "" {
		details = append(details, start)
	}
	if len(details) > 0 {
		return fmt.Sprintf("'%s' (%s)", name, strings.Join(details, ", "))
	}
	return fmt.Sprintf("'%s'", name)
}

func liveTVWriteErr(prefix string, err error, retryHint string) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusForbidden {
		return jf.ErrResult("%s: Jellyfin returned 403 Forbidden because this account lacks EnableLiveTvManagement permission on its UserPolicy; nothing changed.", prefix)
	}
	return jf.WriteErrResult(prefix, err, retryHint)
}

func liveTVPreGateErr(kind, rawID, listAction string, err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.StatusCode {
		case http.StatusNotFound, http.StatusBadRequest:
			return jf.ErrResult("No Live TV %s has ID %q; call action='%s' to list valid IDs. Nothing changed.", kind, rawID, listAction)
		case http.StatusForbidden:
			return jf.ErrResult("Jellyfin returned 403 Forbidden reading %s %q: this account lacks EnableLiveTvAccess or EnableLiveTvManagement permission. Nothing changed.", kind, rawID)
		}
	}
	return jf.ErrResult("Could not read %s %q before confirmation (%v); nothing changed.", kind, rawID, err)
}

func decodeLiveTVOptions(args *jf.LiveTVInput) (jf.LiveTVTimerOptions, *mcp.CallToolResult) {
	var opts jf.LiveTVTimerOptions
	if args.Options == nil {
		return opts, nil
	}
	boolOpt := func(key string, v any, dst **bool, topDst **bool) *mcp.CallToolResult {
		b, ok := v.(bool)
		if !ok {
			return jf.ErrResult("options.%s must be a boolean.", key)
		}
		*dst = &b
		if topDst != nil && *topDst == nil {
			*topDst = &b
		}
		return nil
	}
	intOpt := func(key string, v any, dst **int, topDst **int) *mcp.CallToolResult {
		n, ok := optInt(v)
		if !ok {
			return jf.ErrResult("options.%s must be an integer.", key)
		}
		*dst = &n
		if topDst != nil && *topDst == nil {
			*topDst = &n
		}
		return nil
	}
	strOpt := func(key string, v any, dst *string) *mcp.CallToolResult {
		s, ok := v.(string)
		if !ok {
			return jf.ErrResult("options.%s must be a string.", key)
		}
		*dst = s
		return nil
	}
	listOpt := func(v any) []string {
		if gv, ok := v.(string); ok {
			return jf.SplitIDs([]string{gv})
		}
		return jf.SplitIDs(jf.ToStringSlice(v))
	}

	for k, v := range args.Options {
		if v == nil {
			continue
		}
		var errRes *mcp.CallToolResult
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "is_kids":
			errRes = boolOpt("is_kids", v, &opts.IsKids, nil)
		case "genres":
			opts.Genres = listOpt(v)
		case "status":
			errRes = strOpt("status", v, &opts.Status)
		case "is_active":
			errRes = boolOpt("is_active", v, &opts.IsActive, nil)
		case "is_scheduled":
			errRes = boolOpt("is_scheduled", v, &opts.IsScheduled, nil)
		case "pre_padding_seconds":
			errRes = intOpt("pre_padding_seconds", v, &opts.PrePaddingSeconds, nil)
		case "is_pre_padding_required":
			errRes = boolOpt("is_pre_padding_required", v, &opts.IsPrePaddingRequired, nil)
		case "is_post_padding_required":
			errRes = boolOpt("is_post_padding_required", v, &opts.IsPostPaddingRequired, nil)
		case "keep_until":
			errRes = strOpt("keep_until", v, &opts.KeepUntil)
		case "record_any_time":
			errRes = boolOpt("record_any_time", v, &opts.RecordAnyTime, nil)
		case "record_any_channel":
			errRes = boolOpt("record_any_channel", v, &opts.RecordAnyChannel, nil)
		case "days":
			opts.Days = listOpt(v)
		case "day_pattern":
			errRes = strOpt("day_pattern", v, &opts.DayPattern)
		case "record_new_only":
			errRes = boolOpt("record_new_only", v, &opts.RecordNewOnly, &args.RecordNewOnly)
		case "skip_episodes_in_library":
			errRes = boolOpt("skip_episodes_in_library", v, &opts.SkipEpisodesInLibrary, &args.SkipEpisodesInLibrary)
		case "keep_up_to":
			errRes = intOpt("keep_up_to", v, &opts.KeepUpTo, &args.KeepUpTo)
		case "priority":
			errRes = intOpt("priority", v, &opts.Priority, &args.Priority)
		case "post_padding_seconds":
			errRes = intOpt("post_padding_seconds", v, &opts.PostPaddingSeconds, &args.PostPaddingSeconds)
		default:
			return opts, jf.ErrResult("Unknown key %q in options (valid options keys: pre_padding_seconds, is_pre_padding_required, is_post_padding_required, keep_until, record_any_time, record_any_channel, days, day_pattern, genres, is_kids, status, is_active, is_scheduled; pass record_new_only, skip_episodes_in_library, keep_up_to, priority, and post_padding_seconds at top level).", k)
		}
		if errRes != nil {
			return opts, errRes
		}
	}
	return opts, nil
}

func optInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if float64(int(n)) == n {
			return int(n), true
		}
	}
	return 0, false
}
