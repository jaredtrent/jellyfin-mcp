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

func registerItemExtrasTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_item_extras", AnnotReadOnly) {
		return
	}
	extrasActions := MultiActionCatalogs["jellyfin_item_extras"]
	extrasSchema := jf.WithEnums[jf.ItemExtrasInput](map[string][]any{
		"action": extrasActions.AllEnum(),
	})
	jf.WithPropBounds(extrasSchema, "max_streaming_bitrate", jf.Ptr(1.0), nil)
	jf.WithPropBounds(extrasSchema, "max_audio_channels", jf.Ptr(1.0), nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_item_extras",
		Title:        "Item Extras & Download Link",
		InputSchema:  extrasSchema,
		OutputSchema: jf.SchemaFor[jf.ItemExtrasOutput](),
		Description:  "Fetch single-item extras, playback predictions, media segments, and download links (pass user_id for another user; defaults to connected account): playback_info (stream codecs, resolutions, audio/subtitle tracks, client_needs, and server policy flags; leave enable_direct_play unset unless disabling direct play; sends no client DeviceProfile, so always disclose that client device compatibility was not tested; for live streams check jellyfin_sessions if enabled or Dashboard), special_features (with extra_type such as DeletedScene or Featurette), local_trailers (local trailer files and remote trailer URLs; accepts extra_type), theme_songs and theme_videos (pass inherit_from_parent=true on episodes/seasons, or query the parent Series item_id directly when a season or episode is absent from the library), segments (Intro, Outro, Recap, Preview, Commercial markers with h:mm:ss start/end on playable episodes or movies; accepts segment_types; for chapters use jellyfin_get_item), or a token-free web app download_link with per-version paths and sizes. Inspects one item ID per call; never loop across a series or library.",
		Annotations:  AnnotReadOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
		return handleJellyfinItemExtras(ctx, client, enabled, args)
	})
}

func handleJellyfinItemExtras(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	rawItemID := strings.TrimSpace(args.ItemID)
	if rawItemID == "" {
		return jf.ErrResultWithHint("Use jellyfin_search to find item IDs.", "item_id is required."), nil, nil
	}
	if res := validateItemExtrasParams(args); res != nil {
		return res, nil, nil
	}
	if strings.ContainsAny(rawItemID, " \t\r\n") {
		return jf.ErrResultWithHint(fmt.Sprintf("Call jellyfin_search with query=%q first to get its 32-character item ID.", rawItemID), "Invalid item_id %q: pass a Jellyfin item ID from jellyfin_search or jellyfin_browse, not a title.", rawItemID), nil, nil
	}
	itemID := jf.SanitizeID(rawItemID)

	switch args.Action {
	case "playback_info":
		return handleItemExtrasPlaybackInfo(ctx, client, enabled, rawItemID, itemID, args)
	case "special_features":
		return handleItemExtrasSpecialFeatures(ctx, client, enabled, rawItemID, itemID, args)
	case "theme_songs":
		return handleItemExtrasThemeSongs(ctx, client, enabled, rawItemID, itemID, args)
	case "theme_videos":
		return handleItemExtrasThemeVideos(ctx, client, enabled, rawItemID, itemID, args)
	case "local_trailers":
		return handleItemExtrasLocalTrailers(ctx, client, enabled, rawItemID, itemID, args)
	case "segments":
		return handleItemExtrasSegments(ctx, client, rawItemID, itemID, args)
	case "download_link":
		return handleItemExtrasDownloadLink(ctx, client, enabled, rawItemID, itemID, args)
	default:
		return MultiActionCatalogs["jellyfin_item_extras"].InvalidActionErr(args.Action), nil, nil
	}
}

func handleItemExtrasPlaybackInfo(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, rawItemID, itemID string, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	body, qParams, appliedOpts, errRes := buildPlaybackInfoRequest(userID, args)
	if errRes != nil {
		return errRes, nil, nil
	}
	var result map[string]any
	endpoint := fmt.Sprintf("/Items/%s/PlaybackInfo", itemID)
	if err := client.Post(ctx, endpoint, qParams, body, &result); err != nil {
		return itemExtrasAPIErr(rawItemID, err), nil, nil
	}
	if errCode := jf.GetString(result, "ErrorCode"); errCode != "" && !strings.EqualFold(errCode, "None") {
		return jf.ErrResultWithHint("Check user playback permissions and media source availability, or inspect the item with jellyfin_get_item.", "Playback cannot proceed for item '%s': Jellyfin returned ErrorCode '%s'.", rawItemID, errCode), nil, nil
	}
	sources := jf.ToSlice(result["MediaSources"])
	items := make([]jf.PlaybackSourceInfo, 0, len(sources))
	for _, raw := range sources {
		if sm := jf.ToMap(raw); sm != nil {
			items = append(items, jf.PlaybackSourceFrom(sm))
		}
	}
	if len(items) == 0 {
		var itemMeta map[string]any
		if err := client.Get(ctx, fmt.Sprintf("/Items/%s", itemID), url.Values{"UserId": {userID}}, &itemMeta); err == nil {
			itemType := jf.GetString(itemMeta, "Type")
			if jf.GetBool(itemMeta, "IsFolder") || itemType == "Series" || itemType == "Season" || itemType == "BoxSet" || itemType == "MusicAlbum" {
				return jf.ErrResult("Item '%s' (%s) is a %s container with no media files of its own. Pass an individual Episode, Movie, or Audio item ID (use jellyfin_tv_shows episodes or jellyfin_browse).", jf.GetString(itemMeta, "Name"), rawItemID, itemType), nil, nil
			}
		}
	}
	hasReasons, notes := evaluatePlaybackSourceNotes(items, args)
	liveCheckRoute := "start playback and check the Jellyfin Dashboard active-session view"
	if enabled("jellyfin_sessions", AnnotReadOnly) {
		liveCheckRoute = "start playback and call jellyfin_sessions list"
	}
	optSummary := "server defaults"
	if len(appliedOpts) > 0 {
		optSummary = strings.Join(appliedOpts, ", ")
	}
	verdictNote := "Server policy check only (no client DeviceProfile tested): supports_direct_play=true means Jellyfin permits direct play on clients that natively support this file's container, video, audio, and subtitle formats (incompatible clients still transcode)."
	if args.EnableTranscoding != nil && !*args.EnableTranscoding && args.EnableDirectStream != nil && !*args.EnableDirectStream {
		verdictNote = "Server policy check only (no client DeviceProfile tested): supports_direct_play=true means Jellyfin permits direct play only on client devices that natively support this file's container, video codec, HDR/Dolby Vision profile, audio codec, and subtitle format; incompatible clients fail to play because transcoding and stream copy are disabled."
	}
	scopeNote := fmt.Sprintf("Evaluated for user '%s' (%s); no client DeviceProfile was sent, so supports_direct_play and supports_direct_stream reflect server policy and requested parameters rather than a specific TV, mobile app, or browser. State up front that direct play versus transcoding depends on the client device's container, video codec, HDR/Dolby Vision profile, subtitle format, and audio support (see client_needs on each source), and that Jellyfin returned no client-device TranscodeReasons; to verify a live stream, %s.", userLabel, optSummary, liveCheckRoute)
	out := &jf.ItemExtrasOutput{
		ActionScope:               fmt.Sprintf("Playback info (%d sources for '%s', %s; server policy only, no client DeviceProfile or server TranscodeReasons evaluated)", len(items), userLabel, optSummary),
		VerdictNote:               verdictNote,
		EvaluatedForUser:          userLabel,
		EvaluatedForUserID:        userID,
		ClientProfileEvaluated:    jf.BoolPtr(false),
		TranscodeReasonsEvaluated: &hasReasons,
		ScopeNote:                 scopeNote,
		Sources:                   &items,
		Notes:                     notes,
	}
	if !hasReasons {
		out.TranscodeReasons = "not evaluated (no client DeviceProfile sent)"
	}
	return nil, out, nil
}

func buildPlaybackInfoRequest(userID string, args jf.ItemExtrasInput) (map[string]any, url.Values, []string, *mcp.CallToolResult) {
	body := map[string]any{"UserId": userID}
	var qParams url.Values
	setParam := func(k, v string) {
		if qParams == nil {
			qParams = url.Values{}
		}
		qParams.Set(k, v)
	}
	var appliedOpts []string
	if args.MaxStreamingBitrate != nil {
		if *args.MaxStreamingBitrate < 1 {
			return nil, nil, nil, jf.ErrResult("max_streaming_bitrate must be at least 1 bps (got %d).", *args.MaxStreamingBitrate)
		}
		body["MaxStreamingBitrate"] = *args.MaxStreamingBitrate
		setParam("maxStreamingBitrate", fmt.Sprintf("%d", *args.MaxStreamingBitrate))
		appliedOpts = append(appliedOpts, fmt.Sprintf("max_streaming_bitrate=%d bps", *args.MaxStreamingBitrate))
	}
	if args.AudioStreamIndex != nil {
		body["AudioStreamIndex"] = *args.AudioStreamIndex
		setParam("audioStreamIndex", fmt.Sprintf("%d", *args.AudioStreamIndex))
		appliedOpts = append(appliedOpts, fmt.Sprintf("audio_stream_index=%d", *args.AudioStreamIndex))
	}
	if args.SubtitleStreamIndex != nil {
		body["SubtitleStreamIndex"] = *args.SubtitleStreamIndex
		setParam("subtitleStreamIndex", fmt.Sprintf("%d", *args.SubtitleStreamIndex))
		appliedOpts = append(appliedOpts, fmt.Sprintf("subtitle_stream_index=%d", *args.SubtitleStreamIndex))
	}
	if msid := strings.TrimSpace(args.MediaSourceID); msid != "" {
		body["MediaSourceId"] = msid
		setParam("mediaSourceId", msid)
		appliedOpts = append(appliedOpts, fmt.Sprintf("media_source_id=%s", msid))
	}
	if args.MaxAudioChannels != nil {
		if *args.MaxAudioChannels < 1 {
			return nil, nil, nil, jf.ErrResult("max_audio_channels must be at least 1 (got %d).", *args.MaxAudioChannels)
		}
		body["MaxAudioChannels"] = *args.MaxAudioChannels
		setParam("maxAudioChannels", fmt.Sprintf("%d", *args.MaxAudioChannels))
		appliedOpts = append(appliedOpts, fmt.Sprintf("max_audio_channels=%d", *args.MaxAudioChannels))
	}
	if args.EnableDirectPlay != nil {
		body["EnableDirectPlay"] = *args.EnableDirectPlay
		setParam("enableDirectPlay", fmt.Sprintf("%t", *args.EnableDirectPlay))
		appliedOpts = append(appliedOpts, fmt.Sprintf("enable_direct_play=%t", *args.EnableDirectPlay))
	}
	if args.EnableDirectStream != nil {
		body["EnableDirectStream"] = *args.EnableDirectStream
		setParam("enableDirectStream", fmt.Sprintf("%t", *args.EnableDirectStream))
		appliedOpts = append(appliedOpts, fmt.Sprintf("enable_direct_stream=%t", *args.EnableDirectStream))
	}
	if args.EnableTranscoding != nil {
		body["EnableTranscoding"] = *args.EnableTranscoding
		setParam("enableTranscoding", fmt.Sprintf("%t", *args.EnableTranscoding))
		appliedOpts = append(appliedOpts, fmt.Sprintf("enable_transcoding=%t", *args.EnableTranscoding))
	}
	if qParams != nil {
		qParams.Set("userId", userID)
	}
	return body, qParams, appliedOpts, nil
}

func evaluatePlaybackSourceNotes(items []jf.PlaybackSourceInfo, args jf.ItemExtrasInput) (bool, []string) {
	hasReasons := false
	var notes []string
	for _, it := range items {
		if it.WillTranscode || len(it.TranscodeReasons) > 0 {
			hasReasons = true
		}
		if args.MaxStreamingBitrate != nil && it.BitrateKbps > 0 && it.BitrateKbps*1000 > *args.MaxStreamingBitrate {
			notes = append(notes, fmt.Sprintf("Source '%s' bitrate (%d kbps) exceeds requested max_streaming_bitrate (%d bps / %.2f Mbps), so a client enforcing that bitrate cap requires transcoding even when no DeviceProfile was sent.", it.ID, it.BitrateKbps, *args.MaxStreamingBitrate, float64(*args.MaxStreamingBitrate)/1e6))
		}
		if args.SubtitleStreamIndex != nil && *args.SubtitleStreamIndex >= 0 && it.SubtitleStreams != nil {
			foundSub := false
			for _, sub := range *it.SubtitleStreams {
				if sub.Index == *args.SubtitleStreamIndex {
					foundSub = true
					if strings.EqualFold(sub.Codec, "pgssub") || strings.EqualFold(sub.Codec, "dvdsub") || strings.EqualFold(sub.Codec, "dvbsub") {
						notes = append(notes, fmt.Sprintf("Selected subtitle stream %d uses image codec '%s', which forces video burn-in transcoding on clients that do not render '%s' natively.", sub.Index, sub.Codec, sub.Codec))
					}
					break
				}
			}
			if !foundSub {
				notes = append(notes, fmt.Sprintf("Source '%s' has no subtitle stream with stream index %d (check subtitle_streams[].index).", it.ID, *args.SubtitleStreamIndex))
			}
		}
	}
	return hasReasons, notes
}

func handleItemExtrasSpecialFeatures(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, rawItemID, itemID string, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	var result []map[string]any
	endpoint := fmt.Sprintf("/Items/%s/SpecialFeatures", itemID)
	if err := client.Get(ctx, endpoint, url.Values{"UserId": {userID}}, &result); err != nil {
		return itemExtrasAPIErr(rawItemID, err), nil, nil
	}
	wantExtra := strings.TrimSpace(args.ExtraType)
	items := make([]jf.MediaItem, 0, len(result))
	for _, m := range result {
		mi := jf.MediaItemFrom(m)
		if wantExtra != "" && !strings.EqualFold(mi.ExtraType, wantExtra) {
			continue
		}
		items = append(items, mi)
	}
	var notes []string
	scope := fmt.Sprintf("Special features (%d) for user '%s'", len(items), userLabel)
	if wantExtra != "" {
		scope = fmt.Sprintf("Special features (%d matching extra_type=%q of %d total) for user '%s'", len(items), wantExtra, len(result), userLabel)
	}
	if len(items) == 0 {
		if wantExtra != "" && len(result) > 0 {
			notes = append(notes, fmt.Sprintf("0 of %d special features matched extra_type=%q.", len(result), wantExtra))
		} else {
			notes = append(notes, "No special features were returned for this item (Jellyfin scans extras, specials, shorts, scenes, featurettes, behind the scenes, deleted scenes, and interviews subfolders next to the media file).")
		}
	}
	return nil, &jf.ItemExtrasOutput{
		ActionScope:        scope,
		EvaluatedForUser:   userLabel,
		EvaluatedForUserID: userID,
		Items:              &items,
		Notes:              notes,
	}, nil
}

func handleItemExtrasThemeSongs(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, rawItemID, itemID string, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	return handleItemExtrasThemeMedia(ctx, client, enabled, rawItemID, itemID, "Theme songs", "ThemeSongs", args)
}

func handleItemExtrasThemeVideos(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, rawItemID, itemID string, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	return handleItemExtrasThemeMedia(ctx, client, enabled, rawItemID, itemID, "Theme videos", "ThemeVideos", args)
}

func handleItemExtrasThemeMedia(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, rawItemID, itemID, label, subpath string, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	var params url.Values
	var userID, userLabel string
	if strings.TrimSpace(args.UserID) != "" {
		var err error
		userID, userLabel, err = resolveTargetUser(ctx, client, args.UserID)
		if err != nil {
			return resolveUserErrResult(err, enabled), nil, nil
		}
		params = url.Values{"UserId": {userID}}
	} else if uid, err := client.GetUserID(ctx); err == nil && uid != "" {
		userID = uid
		userLabel = jf.CallerUserName(client, uid)
		params = url.Values{"UserId": {uid}}
	}
	if args.InheritFromParent != nil {
		if params == nil {
			params = url.Values{}
		}
		params.Set("InheritFromParent", fmt.Sprintf("%t", *args.InheritFromParent))
	}
	var result map[string]any
	endpoint := fmt.Sprintf("/Items/%s/%s", itemID, subpath)
	if err := client.Get(ctx, endpoint, params, &result); err != nil {
		return itemExtrasAPIErr(rawItemID, err), nil, nil
	}
	items := jf.ItemsFrom(result)
	ownerID := strings.TrimSpace(jf.GetString(result, "OwnerId"))
	var notes []string
	inheritedOwner := ""
	if ownerID != "" && jf.NormalizeID(ownerID) != jf.NormalizeID(rawItemID) {
		inheritedOwner = ownerID
		if len(items) > 0 {
			notes = append(notes, fmt.Sprintf("%s inherited from parent container ID '%s'.", label, ownerID))
		}
	}
	if len(items) == 0 {
		if args.InheritFromParent == nil || !*args.InheritFromParent {
			var itemMeta map[string]any
			metaParams := url.Values{}
			if userID != "" {
				metaParams.Set("UserId", userID)
			}
			if err := client.Get(ctx, fmt.Sprintf("/Items/%s", itemID), metaParams, &itemMeta); err == nil {
				iType := jf.GetString(itemMeta, "Type")
				if iType == "Episode" || iType == "Season" {
					if sid := jf.GetString(itemMeta, "SeriesId"); sid != "" {
						notes = append(notes, fmt.Sprintf("This %s has no dedicated %s file; retry with inherit_from_parent=true (or pass parent Series ID '%s') to check series-level theme media.", iType, strings.ToLower(label), sid))
					} else {
						notes = append(notes, fmt.Sprintf("This %s has no dedicated %s file; retry with inherit_from_parent=true to check parent series theme media.", iType, strings.ToLower(label)))
					}
				}
			}
		}
		if len(notes) == 0 {
			notes = append(notes, fmt.Sprintf("No %s were found for this item (Jellyfin looks for theme audio/video files in the item folder).", strings.ToLower(label)))
		}
	}
	scope := fmt.Sprintf("%s (%d)", label, len(items))
	if args.InheritFromParent != nil && *args.InheritFromParent {
		scope += " (inherit_from_parent=true)"
	}
	return nil, &jf.ItemExtrasOutput{
		ActionScope:        scope,
		EvaluatedForUser:   userLabel,
		EvaluatedForUserID: userID,
		OwnerID:            inheritedOwner,
		Items:              &items,
		Notes:              notes,
	}, nil
}

func handleItemExtrasLocalTrailers(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, rawItemID, itemID string, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	var itemMeta map[string]any
	itemErr := client.Get(ctx, fmt.Sprintf("/Items/%s", itemID), url.Values{"UserId": {userID}}, &itemMeta)
	var result []map[string]any
	endpoint := fmt.Sprintf("/Items/%s/LocalTrailers", itemID)
	if err := client.Get(ctx, endpoint, url.Values{"UserId": {userID}}, &result); err != nil {
		return itemExtrasAPIErr(rawItemID, err), nil, nil
	}
	wantExtra := strings.TrimSpace(args.ExtraType)
	localItems := make([]jf.MediaItem, 0, len(result))
	for _, m := range result {
		mi := jf.MediaItemFrom(m)
		mi.Overview = ""
		if wantExtra != "" && !strings.EqualFold(mi.ExtraType, wantExtra) {
			continue
		}
		localItems = append(localItems, mi)
	}
	lCount := len(localItems)
	if itemErr != nil {
		return nil, &jf.ItemExtrasOutput{
			ActionScope:        fmt.Sprintf("Local trailers (%d) for user '%s'", lCount, userLabel),
			EvaluatedForUser:   userLabel,
			EvaluatedForUserID: userID,
			LocalCount:         &lCount,
			LocalTrailers:      &localItems,
			Note:               "Checked local trailer files (/LocalTrailers) only; item metadata for remote trailers could not be read.",
		}, nil
	}
	remoteTrailers := jf.RemoteTrailersFrom(itemMeta)
	rCount := len(remoteTrailers)
	note := "Checked both local trailer files (/LocalTrailers) and remote trailer metadata (RemoteTrailers) for this item."
	if lCount == 0 && rCount == 0 {
		note = "No local trailer files or remote trailer URLs were found (both local trailer files and remote trailer metadata were checked)."
	}
	return nil, &jf.ItemExtrasOutput{
		ActionScope:        fmt.Sprintf("Local trailers (%d), remote trailers (%d): checked for user '%s'", lCount, rCount, userLabel),
		EvaluatedForUser:   userLabel,
		EvaluatedForUserID: userID,
		LocalCount:         &lCount,
		RemoteCount:        &rCount,
		LocalTrailers:      &localItems,
		RemoteTrailers:     &remoteTrailers,
		Note:               note,
	}, nil
}

func handleItemExtrasSegments(ctx context.Context, client jf.Client, rawItemID, itemID string, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	segTypes, segErr := normalizeMediaSegmentTypes(jf.SplitIDs(args.SegmentTypes))
	if segErr != nil {
		return jf.ErrResult("%s", segErr), nil, nil
	}
	var params url.Values
	if len(segTypes) > 0 {
		params = url.Values{"includeSegmentTypes": segTypes}
	}
	var result map[string]any
	endpoint := fmt.Sprintf("/MediaSegments/%s", itemID)
	if err := client.Get(ctx, endpoint, params, &result); err != nil {
		return itemExtrasAPIErr(rawItemID, err), nil, nil
	}
	rawItems := jf.ToSlice(result["Items"])
	segments := make([]jf.MediaSegmentInfo, 0, len(rawItems))
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if m == nil {
			continue
		}
		st := jf.GetInt64(m, "StartTicks")
		et := jf.GetInt64(m, "EndTicks")
		durSec := int64(0)
		if et > st {
			durSec = (et - st) / jf.TicksPerSecond
		}
		segments = append(segments, jf.MediaSegmentInfo{
			Type:            jf.GetString(m, "Type"),
			Start:           jf.FormatClockTicks(st),
			End:             jf.FormatClockTicks(et),
			DurationSeconds: durSec,
			StartTicks:      st,
			EndTicks:        et,
		})
	}
	var notes []string
	if len(segments) == 0 {
		var itemMeta map[string]any
		metaParams := url.Values{}
		if uid, err := client.GetUserID(ctx); err == nil && uid != "" {
			metaParams.Set("UserId", uid)
		}
		if err := client.Get(ctx, fmt.Sprintf("/Items/%s", itemID), metaParams, &itemMeta); err == nil && len(itemMeta) > 0 {
			itemType := jf.GetString(itemMeta, "Type")
			if isDownloadContainer(itemMeta) {
				if itemType == "Series" || itemType == "Season" {
					return jf.ErrResult("Item '%s' (%s) is a %s container; media segments (Intro, Outro, Recap, Preview, Commercial) belong to individual episodes rather than a %s folder. Ask the user which season and episode to inspect (or check a single sample episode with limit=1); do not loop segments across every episode in the series.", jf.GetString(itemMeta, "Name"), rawItemID, itemType, itemType), nil, nil
				}
				label := itemType
				if label == "" {
					label = "folder"
				}
				return jf.ErrResult("Item '%s' (%s) is a %s container with no media segments of its own. List playable child items with jellyfin_browse (parent_id='%s') and call segments per item.", jf.GetString(itemMeta, "Name"), rawItemID, label, rawItemID), nil, nil
			}
		}
		if len(segTypes) > 0 {
			notes = append(notes, fmt.Sprintf("No media segments matching segment_types=%v were found for this item.", segTypes))
		} else {
			notes = append(notes, "No media segments were returned for this item (no media-segment provider plugin has generated Intro/Outro/Recap/Preview/Commercial markers for it, or none were detected; for embedded file chapters use jellyfin_get_item).")
		}
	}
	scope := fmt.Sprintf("Media segments (%d)", len(segments))
	if len(segTypes) > 0 {
		scope = fmt.Sprintf("Media segments (%d matching %s)", len(segments), strings.Join(segTypes, ", "))
	}
	return nil, &jf.ItemExtrasOutput{
		ActionScope: scope,
		Segments:    &segments,
		Notes:       notes,
	}, nil
}

func handleItemExtrasDownloadLink(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, rawItemID, itemID string, args jf.ItemExtrasInput) (*mcp.CallToolResult, *jf.ItemExtrasOutput, error) {
	userID, userLabel, err := resolveTargetUser(ctx, client, args.UserID)
	if err != nil {
		return resolveUserErrResult(err, enabled), nil, nil
	}
	var item map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s", itemID), url.Values{"UserId": {userID}}, &item); err != nil {
		return itemExtrasAPIErr(rawItemID, err), nil, nil
	}
	itemName := jf.GetString(item, "Name")
	itemType := jf.GetString(item, "Type")
	if isDownloadContainer(item) {
		if itemType == "Series" || itemType == "Season" {
			return jf.ErrResult("Item '%s' (%s) is a %s folder with no single downloadable file or archive Download button in Jellyfin. Jellyfin downloads individual media files only; list seasons and episodes with jellyfin_tv_shows (action=seasons or action=episodes) and call download_link per episode.", itemName, rawItemID, itemType), nil, nil
		}
		label := itemType
		if label == "" {
			label = "folder"
		}
		return jf.ErrResult("Item '%s' (%s) is a %s container with no single downloadable file or archive Download button in Jellyfin. Jellyfin downloads individual media files only; list playable items with jellyfin_browse (parent_id='%s') and call download_link per item.", itemName, rawItemID, label, rawItemID), nil, nil
	}
	primaryPath := jf.GetString(item, "Path")
	versions := buildDownloadVersions(jf.ToSlice(item["MediaSources"]), primaryPath)

	out := &jf.ItemExtrasOutput{
		ActionScope:        fmt.Sprintf("Web download link for '%s' (checked for user '%s')", itemName, userLabel),
		EvaluatedForUser:   userLabel,
		EvaluatedForUserID: userID,
		Name:               itemName,
		Type:               itemType,
		WebPage:            fmt.Sprintf("%s/web/#/details?id=%s", strings.TrimRight(client.BaseURL(), "/"), itemID),
	}
	if _, hasCanDownload := item["CanDownload"]; hasCanDownload {
		canDL := jf.GetBool(item, "CanDownload")
		out.CanDownload = &canDL
	}
	if len(versions) > 0 {
		vc := len(versions)
		out.VersionCount = &vc
		out.Versions = &versions
	}
	if len(versions) <= 1 {
		out.FilePath = primaryPath
		if len(versions) == 1 && versions[0].SizeBytes > 0 {
			out.FileSizeBytes = versions[0].SizeBytes
			out.FileSize = jf.FormatByteSize(versions[0].SizeBytes)
		}
	} else {
		out.VersionNote = "Multiple versions exist; sizes in versions[] are per file (never summed). Select the wanted version on the Jellyfin web details page before clicking its Download button."
	}

	note := "Sign in at web_page (works where this Jellyfin server URL is reachable) and use the Download button. Downloading uses the signed-in user's own permissions, requires 'Allow media downloading' on that user's policy, and downloads the original source file with no smaller transcoded copy and no access token in the URL."
	if out.CanDownload != nil && !*out.CanDownload {
		note = fmt.Sprintf("CanDownload is false for user '%s' (the account may lack the 'Allow media downloading' permission, or Jellyfin does not permit downloading this item). ", userLabel) + note
	}
	out.Note = note
	return nil, out, nil
}

func buildDownloadVersions(rawSources []any, primaryPath string) []jf.DownloadVersionInfo {
	versions := make([]jf.DownloadVersionInfo, 0, len(rawSources))
	primaryIdx := -1
	for i, raw := range rawSources {
		sm := jf.ToMap(raw)
		if sm == nil {
			continue
		}
		ms := jf.PlaybackSourceFrom(sm)
		if primaryIdx < 0 && primaryPath != "" && ms.Path == primaryPath {
			primaryIdx = len(versions)
		}
		vPath := ms.Path
		if vPath == "" && len(rawSources) == 1 && i == 0 {
			vPath = primaryPath
		}
		v := jf.DownloadVersionInfo{
			ID:         ms.ID,
			Name:       ms.Name,
			Container:  ms.Container,
			Resolution: ms.Resolution,
			VideoCodec: ms.VideoCodec,
			Path:       vPath,
			SizeBytes:  ms.SizeBytes,
		}
		if ms.SizeBytes > 0 {
			v.Size = jf.FormatByteSize(ms.SizeBytes)
		}
		versions = append(versions, v)
	}
	if len(versions) > 0 {
		if primaryIdx < 0 {
			primaryIdx = 0
		}
		versions[primaryIdx].IsPrimary = true
	}
	return versions
}

func itemExtrasAPIErr(rawItemID string, err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
		if jf.IsJellyfinID(rawItemID) {
			return jf.ErrResultWithHint("If this ID belongs to a Series, Season, BoxSet, or MusicAlbum container, pass an individual Episode, Movie, or Audio item ID instead (list Season 1 episodes with jellyfin_tv_shows action=episodes and season_number=1, or inspect the container with jellyfin_get_item).", "Jellyfin API error for item '%s': %v", rawItemID, err)
		}
		return jf.ErrResultWithHint(fmt.Sprintf("Call jellyfin_search with query=%q first to get its 32-character item ID.", rawItemID), "Invalid item_id %q: pass a 32-character Jellyfin item ID from jellyfin_search or jellyfin_browse, not a title.", rawItemID)
	}
	return jf.ErrResult("Jellyfin API error: %v", err)
}

func validateItemExtrasParams(args jf.ItemExtrasInput) *mcp.CallToolResult {
	allow := make(map[string]bool)
	switch args.Action {
	case "playback_info":
		allow["user_id"] = true
		allow["max_streaming_bitrate"] = true
		allow["audio_stream_index"] = true
		allow["subtitle_stream_index"] = true
		allow["media_source_id"] = true
		allow["max_audio_channels"] = true
		allow["enable_direct_play"] = true
		allow["enable_direct_stream"] = true
		allow["enable_transcoding"] = true
	case "special_features", "local_trailers":
		allow["user_id"] = true
		allow["extra_type"] = true
	case "theme_songs", "theme_videos":
		allow["user_id"] = true
		allow["inherit_from_parent"] = true
	case "segments":
		allow["user_id"] = true
		allow["segment_types"] = true
	case "download_link":
		allow["user_id"] = true
	default:
		return nil
	}

	var stray []string
	check := func(name string, set bool) {
		if set && !allow[name] {
			stray = append(stray, name)
		}
	}
	check("user_id", strings.TrimSpace(args.UserID) != "")
	check("max_streaming_bitrate", args.MaxStreamingBitrate != nil)
	check("audio_stream_index", args.AudioStreamIndex != nil)
	check("subtitle_stream_index", args.SubtitleStreamIndex != nil)
	check("media_source_id", strings.TrimSpace(args.MediaSourceID) != "")
	check("max_audio_channels", args.MaxAudioChannels != nil)
	check("enable_direct_play", args.EnableDirectPlay != nil)
	check("enable_direct_stream", args.EnableDirectStream != nil)
	check("enable_transcoding", args.EnableTranscoding != nil)
	check("inherit_from_parent", args.InheritFromParent != nil)
	check("extra_type", strings.TrimSpace(args.ExtraType) != "")
	check("segment_types", len(args.SegmentTypes) > 0)

	if len(stray) == 0 {
		return nil
	}
	if len(stray) == 1 {
		return jf.ErrResult("Parameter '%s' is not supported for action '%s'.", stray[0], args.Action)
	}
	return jf.ErrResult("Parameters %s are not supported for action '%s'.", strings.Join(stray, ", "), args.Action)
}

func normalizeMediaSegmentTypes(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	canonical := map[string]string{
		"intro":      "Intro",
		"outro":      "Outro",
		"recap":      "Recap",
		"preview":    "Preview",
		"commercial": "Commercial",
		"unknown":    "Unknown",
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, r := range raw {
		t := strings.TrimSpace(r)
		if t == "" {
			continue
		}
		c, ok := canonical[strings.ToLower(t)]
		if !ok {
			return nil, fmt.Errorf("invalid segment_types value %q (valid values: Intro, Outro, Recap, Preview, Commercial, Unknown)", t)
		}
		if !seen[c] {
			seen[c] = true
			out = append(out, c)
		}
	}
	return out, nil
}

func isDownloadContainer(item map[string]any) bool {
	if jf.GetBool(item, "IsFolder") {
		return true
	}
	switch jf.GetString(item, "Type") {
	case "Series", "Season", "MusicAlbum", "BoxSet", "Folder", "CollectionFolder", "Playlist", "UserView", "PlaylistsFolder", "ManualPlaylistsFolder":
		return true
	default:
		return false
	}
}
