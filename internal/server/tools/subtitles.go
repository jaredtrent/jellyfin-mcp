package tools

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

// subtitleUploadFormats are the formats the server accepts for an uploaded
// subtitle: its subtitle file extensions without the dot. Jellyfin 10.11.7
// and later reject any other format.
var subtitleUploadFormats = []string{"ass", "mks", "sami", "smi", "srt", "ssa", "sub", "sup", "vtt"}

func registerSubtitlesLyricsTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	ok, ro, annot := toolMode(enabled, "jellyfin_subtitles_lyrics", AnnotDestructiveOpenWorld, AnnotReadOnlyOpenWorld)
	if !ok {
		return
	}
	subActions := MultiActionCatalogs["jellyfin_subtitles_lyrics"]
	schema := jf.WithEnums[jf.SubtitlesLyricsInput](map[string][]any{"action": subActions.AllEnum()})
	liveSubSwitchHint := "Manages stored/remote files only (live playback subtitle switching requires jellyfin_playback SetSubtitleStreamIndex on control-playback, not loaded here)"
	if enabled("jellyfin_playback", AnnotWriteOp) {
		liveSubSwitchHint = "Manages stored/remote files only (use jellyfin_playback SetSubtitleStreamIndex to switch live playback subtitles)"
	}
	findMediaClause := ""
	if enabled("jellyfin_get_item", AnnotReadOnly) {
		findMediaClause = " Check existing subtitle streams/indexes with jellyfin_get_item, and has_lyrics on Audio items in search/browse (no browse filter)."
	}
	desc := fmt.Sprintf("Read subtitle cues (get_subtitle with start_seconds/end_seconds), saved lyrics (get_lyrics), or ASS/SSA fonts (fallback_fonts); search/preview remote candidates (search_subtitles, preview_remote_subtitle, search_lyrics, preview_remote_lyrics; search needs library item_id, lyrics have no language or translation filter); add subtitle sidecars (download_subtitle, batch_download_subtitles, upload_subtitle <=%d MiB; never overwrites); save lyrics (upload_lyrics, download_lyrics; overwrites with no undo); or delete external files (delete_subtitle, delete_lyrics).%s %s; no timestamp shifting, embedded extraction/deletion, or font/HLS downloads.", maxUploadBytes>>20, findMediaClause, liveSubSwitchHint)
	if ro {
		schema = jf.WithEnumsFiltered[jf.SubtitlesLyricsInput](map[string][]any{"action": subActions.ReadOnlyEnum()}, []string{
			"action", "item_id", "language", "is_perfect_match", "exclude_ai_translated",
			"subtitle_id", "lyric_id", "subtitle_index", "media_source_id", "subtitle_format",
			"start_seconds", "end_seconds", "start_position_ticks", "end_position_ticks",
		})
		desc = fmt.Sprintf("Read local subtitle cues (get_subtitle with start_seconds/end_seconds), saved lyrics (get_lyrics), or ASS/SSA fonts (fallback_fonts), or search/preview remote candidates (search_subtitles, preview_remote_subtitle, search_lyrics, preview_remote_lyrics; remote search requires library item_id and SubtitleManagement/LyricManagement permissions, and search_lyrics has no language or translation filter).%s %s; no HLS/font downloads, timestamp shifting, or embedded extraction. Downloading, uploading, or deleting subtitle and lyric files requires the manage-media toolset.", findMediaClause, liveSubSwitchHint)
	}
	for _, field := range []string{"subtitle_index", "start_seconds", "end_seconds", "start_position_ticks", "end_position_ticks"} {
		jf.WithPropBounds(schema, field, jf.Ptr(0.0), nil)
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:        "jellyfin_subtitles_lyrics",
		Title:       "Subtitles & Lyrics",
		InputSchema: schema,
		Description: desc,
		Annotations: annot,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.SubtitlesLyricsInput) (*mcp.CallToolResult, any, error) {
		if ro {
			if res := subActions.RequireReadOnly(args.Action); res != nil {
				return res, nil, nil
			}
		}
		if res := sanitizeAndCheckSubtitleLyricParams(&args); res != nil {
			return res, nil, nil
		}
		rawItemID := args.ItemID
		itemID := jf.SanitizeID(rawItemID)

		switch args.Action {
		case "search_subtitles":
			return handleSearchSubtitles(ctx, client, rawItemID, itemID, args), nil, nil
		case "preview_remote_subtitle":
			return handlePreviewRemoteSubtitle(ctx, client, args.SubtitleID), nil, nil
		case "get_subtitle":
			return handleGetSubtitle(ctx, client, rawItemID, itemID, args), nil, nil
		case "download_subtitle":
			return handleDownloadSubtitle(ctx, client, rawItemID, itemID, args), nil, nil
		case "delete_subtitle":
			return handleDeleteSubtitle(ctx, req, client, rawItemID, itemID, args), nil, nil
		case "batch_download_subtitles":
			return handleBatchDownloadSubtitles(ctx, req, client, args), nil, nil
		case "upload_subtitle":
			return handleUploadSubtitle(ctx, client, rawItemID, itemID, args), nil, nil
		case "fallback_fonts":
			return handleFallbackFonts(ctx, client), nil, nil
		case "get_lyrics":
			return handleGetLyrics(ctx, client, rawItemID, itemID), nil, nil
		case "search_lyrics":
			return handleSearchLyrics(ctx, client, rawItemID, itemID), nil, nil
		case "preview_remote_lyrics":
			return handlePreviewRemoteLyrics(ctx, client, args.LyricID), nil, nil
		case "download_lyrics":
			return handleDownloadLyrics(ctx, client, rawItemID, itemID, args), nil, nil
		case "upload_lyrics":
			return handleUploadLyrics(ctx, client, rawItemID, itemID, args), nil, nil
		case "delete_lyrics":
			return handleDeleteLyrics(ctx, req, client, rawItemID, itemID, args), nil, nil
		default:
			return subActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func handleDownloadSubtitle(ctx context.Context, client jf.Client, rawItemID, itemID string, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	if args.SubtitleID == "" {
		return jf.ErrResult("subtitle_id is required. Use 'search_subtitles' to find subtitle IDs.")
	}
	if itemID == "" {
		return jf.ErrResult("item_id is required for download_subtitle.")
	}
	beforeTracks, hasStreams, preErr := inspectSubtitleWrite(ctx, client, rawItemID)
	if preErr != nil {
		return preErr
	}
	endpoint := fmt.Sprintf("/Items/%s/RemoteSearch/Subtitles/%s", itemID, jf.SanitizeID(args.SubtitleID))
	if err := client.PostNoContent(ctx, endpoint, nil, nil); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Jellyfin API error: %v (downloading remote subtitles requires SubtitleManagement permission).", err)
		}
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			return jf.ErrResult("Remote subtitle '%s' could not be downloaded for item '%s' (%v). Run 'search_subtitles' to get a current subtitle_id.", args.SubtitleID, rawItemID, summarizeJellyfinError(err))
		}
		return apiWriteErr("Failed to download subtitle", err, "Check external subtitle tracks with get_subtitle (or jellyfin_get_item if find-media is enabled) before retrying, or a duplicate sidecar file may be saved.")
	}
	fallback := "Subtitle downloaded and saved as a new external subtitle file (existing subtitle tracks are not overwritten)."
	return awaitSubtitleSidecarRefresh(ctx, client, rawItemID, "Subtitle downloaded", "", fallback, beforeTracks, hasStreams)
}

func handleDeleteSubtitle(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, rawItemID, itemID string, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	if args.SubtitleIndex == nil {
		return jf.ErrResult("subtitle_index is required. Get the index from get_subtitle (or jellyfin_get_item media source info if find-media is enabled).")
	}
	if *args.SubtitleIndex < 0 {
		return jf.ErrResult("subtitle_index must be 0 or greater (got %d). No subtitle files changed.", *args.SubtitleIndex)
	}
	if itemID == "" {
		return jf.ErrResult("item_id is required for delete_subtitle.")
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res
	}
	delInfo, preErr := inspectSubtitleDeletion(ctx, client, rawItemID, *args.SubtitleIndex)
	if preErr != nil {
		return preErr
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, delInfo.warning); result != nil {
		return result
	}
	if err := client.Del(ctx, fmt.Sprintf("/Videos/%s/Subtitles/%d", itemID, *args.SubtitleIndex), nil); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Failed to delete subtitle: %v (deleting subtitle files requires an administrator account).", err)
		}
		return apiWriteErr("Failed to delete subtitle", err, "Check subtitle stream indexes with get_subtitle (or jellyfin_get_item if find-media is enabled) before retrying.")
	}
	return jf.TextResult(formatSubtitleDeleteResult(ctx, client, delInfo))
}

func awaitSubtitleSidecarRefresh(ctx context.Context, client jf.Client, rawItemID, prefix, meta, fallbackMsg string, beforeTracks []subtitleTrackInfo, hasStreams bool) *mcp.CallToolResult {
	if !hasStreams {
		return jf.TextResult(fallbackMsg)
	}
	for range 6 {
		if afterTracks, _, err := readExternalSubtitles(ctx, client, rawItemID); err == nil && len(afterTracks) > len(beforeTracks) {
			return jf.TextResult(formatSubtitleWriteResult(prefix, meta, beforeTracks, afterTracks))
		}
		select {
		case <-ctx.Done():
			return jf.TextResult(fallbackMsg)
		case <-time.After(250 * time.Millisecond):
		}
	}
	return jf.TextResult(fallbackMsg + " The track appears once the server finishes refreshing the item.")
}

type subtitleTrackInfo struct {
	index    int
	path     string
	fileName string
}

func readExternalSubtitles(ctx context.Context, client jf.Client, itemID string) ([]subtitleTrackInfo, bool, error) {
	userID, err := client.GetUserID(ctx)
	if err != nil {
		return nil, false, err
	}
	params := url.Values{"Fields": {"MediaStreams,Path"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var item map[string]any
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), params, &item); err != nil || item == nil {
		return nil, false, err
	}
	_, hasStreams := item["MediaStreams"]
	var tracks []subtitleTrackInfo
	for _, raw := range jf.ToSlice(item["MediaStreams"]) {
		m := jf.ToMap(raw)
		if jf.GetString(m, "Type") != "Subtitle" || !jf.GetBool(m, "IsExternal") {
			continue
		}
		p := jf.GetString(m, "Path")
		tracks = append(tracks, subtitleTrackInfo{index: jf.GetInt(m, "Index"), path: p, fileName: pathBaseName(p)})
	}
	return tracks, hasStreams, nil
}

func inspectSubtitleWrite(ctx context.Context, client jf.Client, itemID string) ([]subtitleTrackInfo, bool, *mcp.CallToolResult) {
	tracks, hasStreams, err := readExternalSubtitles(ctx, client, itemID)
	if err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return nil, false, jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found: %v", itemID, err)
		}
		if errors.As(err, &apiErr) || ctx.Err() != nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, false, jf.ErrResult("Jellyfin API error: %v", err)
		}
		return nil, false, nil
	}
	return tracks, hasStreams, nil
}

func formatSubtitleWriteResult(prefix, meta string, before, after []subtitleTrackInfo) string {
	beforePaths := make(map[string]bool, len(before))
	beforeIdx := make(map[int]bool, len(before))
	for _, t := range before {
		if t.path != "" {
			beforePaths[t.path] = true
		}
		beforeIdx[t.index] = true
	}
	added := after[len(after)-1]
	found := false
	for _, t := range after {
		if t.path != "" && !beforePaths[t.path] {
			added, found = t, true
			break
		}
	}
	if !found {
		for _, t := range after {
			if !beforeIdx[t.index] {
				added = t
				break
			}
		}
	}
	head := prefix
	if meta != "" {
		head = fmt.Sprintf("%s (%s)", prefix, meta)
	}
	detail := fmt.Sprintf("added subtitle stream index %d", added.index)
	if added.fileName != "" {
		detail = fmt.Sprintf("saved sidecar '%s' at subtitle stream index %d", added.fileName, added.index)
	}
	allTracks := formatExternalTrackLabels(after)
	if len(before) > 0 {
		return fmt.Sprintf("%s: %s alongside %d existing external subtitle %s (existing subtitle files were not overwritten; the item now has %d external subtitle tracks: %s).", head, detail, len(before), plural(len(before), "track", "tracks"), len(after), allTracks)
	}
	return fmt.Sprintf("%s: %s. The item now has %d external subtitle %s (%s).", head, detail, len(after), plural(len(after), "track", "tracks"), allTracks)
}

func formatExternalTrackLabels(tracks []subtitleTrackInfo) string {
	if len(tracks) == 0 {
		return "none"
	}
	labels := make([]string, 0, len(tracks))
	for _, t := range tracks {
		if t.fileName != "" {
			labels = append(labels, fmt.Sprintf("index %d '%s'", t.index, t.fileName))
		} else {
			labels = append(labels, fmt.Sprintf("index %d", t.index))
		}
	}
	return strings.Join(labels, ", ")
}

func inspectBatchSubtitles(ctx context.Context, client jf.Client, ids []string, userID string) (map[string]string, int, *mcp.CallToolResult) {
	names := make(map[string]string, len(ids))
	var out struct {
		Items []map[string]any `json:"Items"`
	}
	params := url.Values{"Ids": {jf.JoinIDs(ids)}, "Fields": {"MediaStreams"}}
	if userID != "" {
		params.Set("UserId", userID)
	}
	if err := client.Get(ctx, "/Items", params, &out); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) {
			if apiErr.StatusCode == http.StatusBadRequest {
				return nil, 0, jf.ErrResultWithHint(missingItemIDHint, "One or more item_ids are not valid Jellyfin item IDs (expected 32-character hex IDs). No subtitle files changed.")
			}
			if apiErr.StatusCode == http.StatusNotFound {
				return nil, 0, jf.ErrResultWithHint(missingItemIDHint, "One or more item_ids could not be found. No subtitle files changed.")
			}
		}
		return nil, 0, jf.ErrResult("Jellyfin API error: %v", err)
	}
	if out.Items == nil {
		return names, 0, nil
	}
	present := make(map[string]bool, len(out.Items))
	itemTypes := make(map[string]string, len(out.Items))
	hasExternalSub := make(map[string]bool, len(out.Items))
	for _, it := range out.Items {
		norm := jf.NormalizeID(jf.GetString(it, "Id"))
		if norm == "" {
			continue
		}
		present[norm] = true
		names[norm] = jf.GetString(it, "Name")
		itemTypes[norm] = jf.GetString(it, "Type")
		for _, raw := range jf.ToSlice(it["MediaStreams"]) {
			if m := jf.ToMap(raw); jf.GetString(m, "Type") == "Subtitle" && jf.GetBool(m, "IsExternal") {
				hasExternalSub[norm] = true
				break
			}
		}
	}
	existingCount := 0
	for _, id := range ids {
		norm := jf.NormalizeID(id)
		if !present[norm] {
			return nil, 0, jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found. No subtitle files changed.", id)
		}
		if typ := itemTypes[norm]; typ != "" && !isVideoItemType(typ) {
			art := indefiniteArticle(typ)
			if name := names[norm]; name != "" {
				return nil, 0, jf.ErrResult("Item '%s' (%s) is %s %s item, not a video item. batch_download_subtitles applies only to video items (use search_lyrics and download_lyrics for audio tracks). No subtitle files changed.", name, id, art, typ)
			}
			return nil, 0, jf.ErrResult("Item %q is %s %s item, not a video item. batch_download_subtitles applies only to video items (use search_lyrics and download_lyrics for audio tracks). No subtitle files changed.", id, art, typ)
		}
		if hasExternalSub[norm] {
			existingCount++
		}
	}
	return names, existingCount, nil
}

type subtitleDeleteInfo struct {
	itemID     string
	itemName   string
	subIndex   int
	meta       string
	fileName   string
	warning    string
	hasStreams bool
	remaining  []subtitleTrackInfo
}

func inspectSubtitleDeletion(ctx context.Context, client jf.Client, itemID string, subIndex int) (subtitleDeleteInfo, *mcp.CallToolResult) {
	item, err := fetchItemMediaStreamsBestEffort(ctx, client, itemID)
	if err != nil {
		return subtitleDeleteInfo{}, deleteTargetFetchErr(itemID, "subtitle", err)
	}
	name := cmp.Or(jf.GetString(item, "Name"), itemID)
	if item != nil {
		if typ := jf.GetString(item, "Type"); typ != "" && !isVideoItemType(typ) {
			return subtitleDeleteInfo{}, jf.ErrResult("Item '%s' (%s) is %s %s item, not a video item. delete_subtitle applies only to video items. No subtitle files changed.", name, itemID, indefiniteArticle(typ), typ)
		}
	}
	rawStreams, hasStreams := item["MediaStreams"]
	if item == nil || !hasStreams {
		return subtitleDeleteInfo{
			itemID: itemID, itemName: name, subIndex: subIndex,
			warning: fmt.Sprintf("Delete external subtitle track %d from '%s'? Its subtitle file on disk is permanently removed.", subIndex, name),
		}, nil
	}
	var remaining []subtitleTrackInfo
	found := false
	var metaStr, fileName string
	for _, raw := range jf.ToSlice(rawStreams) {
		m := jf.ToMap(raw)
		if jf.GetString(m, "Type") != "Subtitle" {
			continue
		}
		idx, isExt, p := jf.GetInt(m, "Index"), jf.GetBool(m, "IsExternal"), jf.GetString(m, "Path")
		if idx != subIndex {
			if isExt {
				remaining = append(remaining, subtitleTrackInfo{index: idx, path: p, fileName: pathBaseName(p)})
			}
			continue
		}
		if !isExt {
			return subtitleDeleteInfo{}, jf.ErrResult("Subtitle track %d on '%s' is embedded inside the media file and cannot be deleted. Only external subtitle files (is_external=true in get_subtitle or jellyfin_get_item if find-media is enabled) can be deleted.", subIndex, name)
		}
		found = true
		fileName = pathBaseName(p)
		var meta []string
		if lang := jf.GetString(m, "Language"); lang != "" {
			meta = append(meta, lang)
		}
		if codec := jf.GetString(m, "Codec"); codec != "" {
			meta = append(meta, codec)
		}
		metaStr = strings.Join(meta, ", ")
	}
	if !found {
		return subtitleDeleteInfo{}, jf.ErrResult("Item '%s' has no subtitle track at index %d. Check subtitle_streams with get_subtitle (or jellyfin_get_item if find-media is enabled).", name, subIndex)
	}
	consequence := "Its subtitle file on disk is permanently removed."
	if fileName != "" {
		consequence = fmt.Sprintf("Sidecar file '%s' on disk is permanently removed.", fileName)
	}
	warning := fmt.Sprintf("Delete external subtitle track %d from '%s'? %s", subIndex, name, consequence)
	if metaStr != "" {
		warning = fmt.Sprintf("Delete external subtitle track %d (%s) from '%s'? %s", subIndex, metaStr, name, consequence)
	}
	return subtitleDeleteInfo{
		itemID: itemID, itemName: name, subIndex: subIndex, meta: metaStr,
		fileName: fileName, warning: warning, hasStreams: true, remaining: remaining,
	}, nil
}

func formatSubtitleDeleteResult(ctx context.Context, client jf.Client, info subtitleDeleteInfo) string {
	trackDesc := fmt.Sprintf("external subtitle track %d", info.subIndex)
	switch {
	case info.meta != "" && info.fileName != "":
		trackDesc = fmt.Sprintf("external subtitle track %d (%s, file '%s')", info.subIndex, info.meta, info.fileName)
	case info.meta != "":
		trackDesc = fmt.Sprintf("external subtitle track %d (%s)", info.subIndex, info.meta)
	case info.fileName != "":
		trackDesc = fmt.Sprintf("external subtitle track %d (file '%s')", info.subIndex, info.fileName)
	}
	if !info.hasStreams {
		return fmt.Sprintf("Deleted %s from '%s'.", trackDesc, info.itemName)
	}
	rem := info.remaining
	if afterTracks, ok, err := readExternalSubtitles(ctx, client, info.itemID); err == nil && ok && len(afterTracks) == len(info.remaining) {
		rem = afterTracks
	}
	if len(rem) == 0 {
		return fmt.Sprintf("Deleted %s from '%s' (no external subtitle tracks remain).", trackDesc, info.itemName)
	}
	more := ""
	if len(rem) > 5 {
		more = fmt.Sprintf(", and %d more", len(rem)-5)
	}
	return fmt.Sprintf("Deleted %s from '%s' (%d external subtitle %s %s: %s%s).", trackDesc, info.itemName, len(rem), plural(len(rem), "track", "tracks"), plural(len(rem), "remains", "remain"), formatExternalTrackLabels(rem[:min(len(rem), 5)]), more)
}

func handleSearchSubtitles(ctx context.Context, client jf.Client, rawItemID, itemID string, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	if itemID == "" {
		return jf.ErrResultWithHint(missingItemIDHint, "item_id is required for search_subtitles (remote subtitle search requires an existing library item ID and cannot search by free-text movie title alone).")
	}
	lang := normalizeSearchSubtitleLang(args.Language)
	var params url.Values
	if args.IsPerfectMatch != nil {
		params = url.Values{"isPerfectMatch": {strconv.FormatBool(*args.IsPerfectMatch)}}
	}
	var results []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s/RemoteSearch/Subtitles/%s", itemID, jf.SanitizeID(lang)), params, &results); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Jellyfin API error: %v (remote subtitle search requires SubtitleManagement user permission).", err)
		}
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			return jf.ErrResultWithHint(missingItemIDHint, "Subtitle search failed for item %q (%s).", rawItemID, summarizeJellyfinError(err))
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}

	excludeAI := args.ExcludeAITranslated != nil && *args.ExcludeAITranslated
	items := make([]map[string]any, 0, len(results))
	excludedAI := 0
	for _, r := range results {
		ai, machine := jf.GetBool(r, "AiTranslated"), jf.GetBool(r, "MachineTranslated")
		if excludeAI && (ai || machine) {
			excludedAI++
			continue
		}
		row := map[string]any{
			"id": jf.GetString(r, "Id"), "name": jf.GetString(r, "Name"), "provider": jf.GetString(r, "ProviderName"),
			"format": jf.GetString(r, "Format"), "language": jf.GetString(r, "ThreeLetterISOLanguageName"),
			"download_count": jf.GetInt(r, "DownloadCount"), "is_hash_match": jf.GetBool(r, "IsHashMatch"),
			"hearing_impaired": jf.GetBool(r, "HearingImpaired"), "forced": jf.GetBool(r, "Forced"),
			"ai_translated": ai, "machine_translated": machine,
		}
		if _, hasFPS := r["FrameRate"]; hasFPS && r["FrameRate"] != nil {
			if fps := jf.GetFloat(r, "FrameRate"); fps > 0 {
				row["frame_rate"] = fps
			}
		}
		if _, hasRating := r["CommunityRating"]; hasRating && r["CommunityRating"] != nil {
			row["community_rating"] = jf.GetFloat(r, "CommunityRating")
		}
		if author := strings.TrimSpace(jf.GetString(r, "Author")); author != "" {
			row["author"] = author
		}
		if comment := strings.TrimSpace(jf.GetString(r, "Comment")); comment != "" {
			row["comment"] = jf.Truncate(comment, 200)
		}
		if dc := jf.LocalDateTimePtr(jf.GetString(r, "DateCreated")); dc != nil {
			row["date_created"] = *dc
		}
		items = append(items, row)
	}

	totalMatched := len(items)
	if len(items) > 25 {
		items = items[:25]
	}
	qualifiers := []string{"language=" + lang}
	if args.IsPerfectMatch != nil {
		qualifiers = append(qualifiers, fmt.Sprintf("is_perfect_match=%t", *args.IsPerfectMatch))
	}
	if excludeAI {
		qualifiers = append(qualifiers, fmt.Sprintf("exclude_ai_translated=true, %d AI/machine excluded", excludedAI))
	}
	if totalMatched > len(items) {
		qualifiers = append(qualifiers, fmt.Sprintf("showing top %d of %d", len(items), totalMatched))
	}
	if totalMatched == 0 {
		if len(results) == 0 {
			qualifiers = append(qualifiers, "0 provider matches; check Dashboard -> Plugins to verify a subtitle provider plugin such as OpenSubtitles is installed and configured")
		}
		return jf.TextResult(fmt.Sprintf("Found 0 subtitles (%s):\n\n[]", strings.Join(qualifiers, "; ")))
	}
	return jf.TextResult(fmt.Sprintf("Found %d subtitles (%s; call preview_remote_subtitle with subtitle_id to inspect text before download_subtitle):\n\n%s", totalMatched, strings.Join(qualifiers, "; "), jf.FormatJSON(items)))
}

func handlePreviewRemoteSubtitle(ctx context.Context, client jf.Client, subtitleID string) *mcp.CallToolResult {
	if subtitleID == "" {
		return jf.ErrResult("subtitle_id is required for preview_remote_subtitle. Run 'search_subtitles' first to find candidate IDs.")
	}
	rawText, err := client.GetRaw(ctx, "/Providers/Subtitles/Subtitles/"+jf.SanitizeID(subtitleID), nil)
	if err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Jellyfin API error: %v (previewing remote subtitles requires SubtitleManagement permission).", err)
		}
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			return jf.ErrResult("Remote subtitle candidate '%s' was not found (%s). Run 'search_subtitles' on an item_id to list current candidate IDs; nothing was saved.", subtitleID, summarizeJellyfinError(err))
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	return formatBoundedSubtitleText(fmt.Sprintf("Remote subtitle preview (subtitle_id='%s'; read-only preview, not saved to disk)", subtitleID), rawText, nil, nil)
}

func isBitmapSubtitleCodec(codec string) bool {
	switch strings.ToLower(strings.TrimSpace(codec)) {
	case "pgssub", "hdmv_pgs_subtitle", "dvd_subtitle", "dvdsub", "dvb_subtitle", "dvbsub", "xsub", "vobsub", "sup":
		return true
	default:
		return false
	}
}

func resolveSubtitleTickWindow(args jf.SubtitlesLyricsInput) (*int64, *int64, bool, *mcp.CallToolResult) {
	if args.SubtitleIndex != nil && *args.SubtitleIndex < 0 {
		return nil, nil, false, jf.ErrResult("subtitle_index must be 0 or greater (got %d).", *args.SubtitleIndex)
	}
	if args.StartSeconds != nil && *args.StartSeconds < 0 {
		return nil, nil, false, jf.ErrResult("start_seconds must be 0 or greater (got %d).", *args.StartSeconds)
	}
	if args.EndSeconds != nil && *args.EndSeconds < 0 {
		return nil, nil, false, jf.ErrResult("end_seconds must be 0 or greater (got %d).", *args.EndSeconds)
	}
	if args.StartPositionTicks != nil && *args.StartPositionTicks < 0 {
		return nil, nil, false, jf.ErrResult("start_position_ticks must be 0 or greater (got %d).", *args.StartPositionTicks)
	}
	if args.EndPositionTicks != nil && *args.EndPositionTicks < 0 {
		return nil, nil, false, jf.ErrResult("end_position_ticks must be 0 or greater (got %d).", *args.EndPositionTicks)
	}

	resolveBound := func(sec *int, ticks *int64, secName, tickName string) (*int64, *mcp.CallToolResult) {
		if sec != nil {
			t := int64(*sec) * jf.TicksPerSecond
			if ticks != nil && *ticks != t {
				return nil, jf.ErrResult("Pass either %s or %s, not conflicting values.", secName, tickName)
			}
			return &t, nil
		}
		if ticks != nil {
			t := *ticks
			return &t, nil
		}
		return nil, nil
	}
	startTicks, errRes := resolveBound(args.StartSeconds, args.StartPositionTicks, "start_seconds", "start_position_ticks")
	if errRes != nil {
		return nil, nil, false, errRes
	}
	endTicks, errRes := resolveBound(args.EndSeconds, args.EndPositionTicks, "end_seconds", "end_position_ticks")
	if errRes != nil {
		return nil, nil, false, errRes
	}
	defaultTwoMin := false
	if endTicks == nil && args.StartSeconds != nil {
		et := *startTicks + 120*jf.TicksPerSecond
		endTicks, defaultTwoMin = &et, true
	}
	if startTicks != nil && endTicks != nil && *endTicks < *startTicks {
		return nil, nil, false, jf.ErrResult("end time (%s) must be greater than or equal to start time (%s).", jf.FormatClockTicksPadded(*endTicks), jf.FormatClockTicksPadded(*startTicks))
	}
	return startTicks, endTicks, defaultTwoMin, nil
}

func handleGetSubtitle(ctx context.Context, client jf.Client, rawItemID, itemID string, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	if itemID == "" {
		return jf.ErrResultWithHint(missingItemIDHint, "item_id is required for get_subtitle.")
	}
	startTicks, endTicks, defaultTwoMinWindow, errRes := resolveSubtitleTickWindow(args)
	if errRes != nil {
		return errRes
	}
	format := cmp.Or(strings.TrimPrefix(strings.ToLower(args.SubtitleFormat), "."), "srt")
	validReadFormats := []string{"srt", "vtt", "ass", "ssa", "sub", "smi", "sami"}
	if !slices.Contains(validReadFormats, format) {
		return jf.ErrResult("Unsupported subtitle_format '%s' for get_subtitle. Valid text formats: %s.", args.SubtitleFormat, strings.Join(validReadFormats, ", "))
	}

	mediaSourceID := args.MediaSourceID
	subIndex := -1
	if args.SubtitleIndex != nil {
		subIndex = *args.SubtitleIndex
	}

	userID, _ := client.GetUserID(ctx)
	itemParams := url.Values{"Fields": {"MediaStreams,MediaSources"}}
	if userID != "" {
		itemParams.Set("UserId", userID)
	}
	var item map[string]any
	var subSummary string
	if err := client.Get(ctx, "/Items/"+itemID, itemParams, &item); err != nil {
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			return jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found (%s).", rawItemID, summarizeJellyfinError(err))
		}
		if subIndex < 0 {
			return jf.ErrResult("Jellyfin API error inspecting item %q: %v", rawItemID, err)
		}
	} else if len(item) > 0 {
		if typ := jf.GetString(item, "Type"); typ != "" && !isVideoItemType(typ) {
			return jf.ErrResult("Item '%s' (%s) is %s %s item, not a video item. Use 'get_lyrics' for Audio tracks.", jf.GetString(item, "Name"), rawItemID, indefiniteArticle(typ), typ)
		}
		if mediaSourceID == "" {
			for _, rawMS := range jf.ToSlice(item["MediaSources"]) {
				if msID := strings.TrimSpace(jf.GetString(jf.ToMap(rawMS), "Id")); msID != "" {
					mediaSourceID = msID
					break
				}
			}
		}
		if streams := jf.ToSlice(item["MediaStreams"]); len(streams) > 0 {
			resolvedIdx, summary, selErr := selectLocalSubtitleStream(streams, args.SubtitleIndex, args.Language, args.SubtitleLanguage, jf.GetString(item, "Name"))
			if selErr != nil {
				return selErr
			}
			subIndex, subSummary = resolvedIdx, summary
		}
	}

	if subIndex < 0 {
		return jf.ErrResult("subtitle_index is required when subtitle streams could not be auto-selected; check subtitle_streams with get_subtitle (or jellyfin_get_item if find-media is enabled).")
	}
	mediaSourceID = cmp.Or(mediaSourceID, rawItemID)

	endpoint := fmt.Sprintf("/Videos/%s/%s/Subtitles/%d/Stream.%s", itemID, jf.SanitizeID(mediaSourceID), subIndex, format)
	rawText, err := client.GetRaw(ctx, endpoint, nil)
	if err != nil {
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			return jf.ErrResult("Local subtitle stream index %d could not be read on item '%s' (%s). Check subtitle_streams with get_subtitle (or jellyfin_get_item if find-media is enabled).", subIndex, rawItemID, summarizeJellyfinError(err))
		}
		return jf.ErrResult("Jellyfin API error reading local subtitle stream: %v", err)
	}

	header := fmt.Sprintf("Local subtitle stream (item '%s', index %d, format %s", rawItemID, subIndex, format)
	if subSummary != "" {
		header += "; " + subSummary
	}
	if startTicks != nil || endTicks != nil {
		startStr, endStr, winSuffix := "00:00:00", "end", ""
		if startTicks != nil {
			startStr = jf.FormatClockTicksPadded(*startTicks)
		}
		if endTicks != nil {
			endStr = jf.FormatClockTicksPadded(*endTicks)
		}
		if defaultTwoMinWindow {
			winSuffix = ", default +120s"
		}
		header += fmt.Sprintf("; window %s to %s%s", startStr, endStr, winSuffix)
	}
	return formatBoundedSubtitleText(header+")", rawText, startTicks, endTicks)
}

func subtitleDeliveryMode(m map[string]any) string {
	if jf.GetBool(m, "IsExternal") {
		return "external"
	}
	return "embedded"
}

func selectLocalSubtitleStream(streams []any, explicitIdx *int, lang, subLang, itemName string) (int, string, *mcp.CallToolResult) {
	itemName = cmp.Or(itemName, "item")
	var allSubs []map[string]any
	var availDesc []string
	for _, raw := range streams {
		m := jf.ToMap(raw)
		if jf.GetString(m, "Type") != "Subtitle" {
			continue
		}
		allSubs = append(allSubs, m)
		availDesc = append(availDesc, fmt.Sprintf("index %d (%s, %s, %s)", jf.GetInt(m, "Index"), jf.GetString(m, "Language"), jf.GetString(m, "Codec"), subtitleDeliveryMode(m)))
	}
	if len(allSubs) == 0 {
		return -1, "", jf.ErrResult("Item '%s' has no local subtitle streams attached.", itemName)
	}

	if explicitIdx != nil {
		for _, m := range allSubs {
			if jf.GetInt(m, "Index") == *explicitIdx {
				codec := jf.GetString(m, "Codec")
				if isBitmapSubtitleCodec(codec) {
					return -1, "", jf.ErrResult("Subtitle stream index %d on '%s' uses image-based bitmap codec '%s' and cannot be read as text cues (available streams: %s).", *explicitIdx, itemName, codec, strings.Join(availDesc, ", "))
				}
				return *explicitIdx, fmt.Sprintf("language=%s, codec=%s, %s", jf.GetString(m, "Language"), codec, subtitleDeliveryMode(m)), nil
			}
		}
		return -1, "", jf.ErrResult("Item '%s' has no subtitle stream at index %d (available subtitle streams: %s).", itemName, *explicitIdx, strings.Join(availDesc, ", "))
	}

	wantLang := strings.ToLower(strings.TrimSpace(cmp.Or(lang, subLang)))
	wantLang3 := cmp.Or(iso6391To6392[wantLang], wantLang)

	var candidates, bitmapMatches []map[string]any
	for _, m := range allSubs {
		sLang := strings.ToLower(strings.TrimSpace(jf.GetString(m, "Language")))
		sLang3 := cmp.Or(iso6391To6392[sLang], sLang)
		if wantLang != "" && sLang != wantLang && sLang3 != wantLang3 {
			continue
		}
		if isBitmapSubtitleCodec(jf.GetString(m, "Codec")) {
			bitmapMatches = append(bitmapMatches, m)
			continue
		}
		candidates = append(candidates, m)
	}
	if len(candidates) == 0 {
		if len(bitmapMatches) > 0 {
			return -1, "", jf.ErrResult("Matching subtitle stream(s) on '%s' use image-based bitmap codecs (%s) and cannot be read as text cues.", itemName, strings.Join(availDesc, ", "))
		}
		if wantLang != "" {
			return -1, "", jf.ErrResult("Item '%s' has no local '%s' text subtitle stream (available subtitle streams: %s).", itemName, wantLang, strings.Join(availDesc, ", "))
		}
		return -1, "", jf.ErrResult("Item '%s' has no readable text subtitle stream (available subtitle streams: %s).", itemName, strings.Join(availDesc, ", "))
	}

	chosen := candidates[0]
	for _, m := range candidates {
		if jf.GetBool(m, "IsExternal") && !jf.GetBool(m, "IsForced") {
			chosen = m
			break
		}
	}
	summary := fmt.Sprintf("language=%s, codec=%s, %s", jf.GetString(chosen, "Language"), jf.GetString(chosen, "Codec"), subtitleDeliveryMode(chosen))
	if len(allSubs) > 1 {
		summary += fmt.Sprintf("; available streams: %s", strings.Join(availDesc, ", "))
	}
	return jf.GetInt(chosen, "Index"), summary, nil
}

func formatBoundedSubtitleText(header, rawText string, startTicks, endTicks *int64) *mcp.CallToolResult {
	cleaned := strings.TrimSpace(strings.ReplaceAll(rawText, "\r\n", "\n"))
	if cleaned == "" {
		return jf.TextResult(header + ":\n\n(empty subtitle output in requested range)")
	}
	if startTicks != nil || endTicks != nil {
		cleaned = filterSubtitleBlocksByWindow(cleaned, startTicks, endTicks)
		if strings.TrimSpace(cleaned) == "" {
			return jf.TextResult(header + ":\n\n(no subtitle dialogue cues fall inside this timestamp window)")
		}
	}
	truncatedNote := ""
	if utf8.RuneCountInString(cleaned) > maxSubtitleOutputRunes {
		cleaned = string([]rune(cleaned)[:maxSubtitleOutputRunes])
		truncatedNote = fmt.Sprintf("\n\n[Truncated at %d characters to bound context size; pass start_seconds and end_seconds (such as start_seconds=2700, end_seconds=2820 for 45:00 to 47:00) on get_subtitle to read a specific scene window.]", maxSubtitleOutputRunes)
	}
	return jf.TextResult(fmt.Sprintf("%s:\n\n%s%s", header, cleaned, truncatedNote))
}

func filterSubtitleBlocksByWindow(text string, startTicks, endTicks *int64) string {
	if !strings.Contains(text, "-->") {
		return text
	}
	var kept []string
	for _, blk := range strings.Split(text, "\n\n") {
		trimmed := strings.TrimSpace(blk)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "WEBVTT") {
			kept = append(kept, trimmed)
			continue
		}
		cueStart, cueEnd, ok := parseCueBlockTicks(trimmed)
		if ok && ((startTicks != nil && cueEnd < *startTicks) || (endTicks != nil && cueStart > *endTicks)) {
			continue
		}
		kept = append(kept, trimmed)
	}
	return strings.Join(kept, "\n\n")
}

func parseCueBlockTicks(block string) (int64, int64, bool) {
	for _, line := range strings.Split(block, "\n") {
		arrow := strings.Index(line, "-->")
		if arrow < 0 {
			continue
		}
		rightFields := strings.Fields(strings.TrimSpace(line[arrow+3:]))
		if len(rightFields) == 0 {
			continue
		}
		sTicks, ok1 := parseTimestampToTicks(strings.TrimSpace(line[:arrow]))
		eTicks, ok2 := parseTimestampToTicks(rightFields[0])
		if ok1 && ok2 {
			return sTicks, eTicks, true
		}
	}
	return 0, 0, false
}

func parseTimestampToTicks(s string) (int64, bool) {
	parts := strings.Split(strings.TrimSpace(strings.ReplaceAll(s, ",", ".")), ":")
	if len(parts) < 2 || len(parts) > 3 {
		return 0, false
	}
	var hours, mins int64
	var secStr string
	if len(parts) == 3 {
		h, err1 := strconv.ParseInt(parts[0], 10, 64)
		m, err2 := strconv.ParseInt(parts[1], 10, 64)
		if err1 != nil || err2 != nil {
			return 0, false
		}
		hours, mins, secStr = h, m, parts[2]
	} else {
		m, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil {
			return 0, false
		}
		mins, secStr = m, parts[1]
	}
	secFloat, err := strconv.ParseFloat(secStr, 64)
	if err != nil || secFloat < 0 {
		return 0, false
	}
	return int64((float64(hours*3600+mins*60) + secFloat) * float64(jf.TicksPerSecond)), true
}

func handleBatchDownloadSubtitles(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	args.ItemIDs = deduplicateIDs(jf.SplitIDs(args.ItemIDs))
	if len(args.ItemIDs) == 0 {
		return jf.ErrResult("item_ids is required for batch_download_subtitles (max 25).")
	}
	if len(args.ItemIDs) > 25 {
		return jf.ErrResult("batch_download_subtitles supports at most 25 items at a time.")
	}
	lang := normalizeSearchSubtitleLang(args.Language)
	userID, _ := client.GetUserID(ctx)
	names, existingWithSub, errRes := inspectBatchSubtitles(ctx, client, args.ItemIDs, userID)
	if errRes != nil {
		return errRes
	}
	var filterDesc []string
	if args.IsPerfectMatch != nil && *args.IsPerfectMatch {
		filterDesc = append(filterDesc, "exact hash match")
	}
	if args.IsHearingImpaired != nil {
		filterDesc = append(filterDesc, fmt.Sprintf("hearing_impaired=%t", *args.IsHearingImpaired))
	}
	if args.IsForced != nil {
		filterDesc = append(filterDesc, fmt.Sprintf("is_forced=%t", *args.IsForced))
	}
	if args.ExcludeAITranslated != nil && *args.ExcludeAITranslated {
		filterDesc = append(filterDesc, "excluding AI/machine translations")
	}
	filterClause := ""
	if len(filterDesc) > 0 {
		filterClause = " (" + strings.Join(filterDesc, ", ") + ")"
	}
	subWarning := fmt.Sprintf("Search for and download '%s' subtitles%s for %d %s (%s)? The best matching provider subtitle for each item (preferring file-hash matches) is saved as a new external sidecar file without overwriting existing subtitle tracks.", lang, filterClause, len(args.ItemIDs), plural(len(args.ItemIDs), "item", "items"), nameList(args.ItemIDs, names))
	if existingWithSub > 0 {
		subWarning += fmt.Sprintf(" %d of %d %s already %s external subtitles and will gain an additional track.", existingWithSub, len(args.ItemIDs), plural(len(args.ItemIDs), "item", "items"), plural(existingWithSub, "has", "have"))
	}
	if result := jf.ConfirmationGate(ctx, req, args.Confirm, subWarning); result != nil {
		return result
	}

	var searchParams url.Values
	if args.IsPerfectMatch != nil {
		searchParams = url.Values{"isPerfectMatch": {strconv.FormatBool(*args.IsPerfectMatch)}}
	}

	total := float64(len(args.ItemIDs))
	var results []map[string]any
	unknownDownloads, errorCount := 0, 0
	for i, id := range args.ItemIDs {
		if err := ctx.Err(); err != nil {
			errorCount++
			results = append(results, map[string]any{
				"item_id": id, "status": "canceled",
				"error": fmt.Sprintf("context canceled before remaining %d %s: %v", len(args.ItemIDs)-i, plural(len(args.ItemIDs)-i, "item", "items"), err),
			})
			break
		}
		jf.ReportProgress(ctx, req, float64(i), total, fmt.Sprintf("Processing item %d/%d", i+1, int(total)))
		escapedID := jf.SanitizeID(id)
		var searchResults []map[string]any
		if err := client.Get(ctx, fmt.Sprintf("/Items/%s/RemoteSearch/Subtitles/%s", escapedID, jf.SanitizeID(lang)), searchParams, &searchResults); err != nil {
			errorCount++
			results = append(results, map[string]any{"item_id": id, "status": "search_failed", "error": summarizeJellyfinError(err)})
			continue
		}
		if len(searchResults) == 0 {
			results = append(results, map[string]any{"item_id": id, "status": "no_results"})
			continue
		}
		best := pickBestBatchSubtitleCandidate(searchResults, args)
		if best == nil {
			results = append(results, map[string]any{"item_id": id, "status": "no_matching_candidate"})
			continue
		}
		subID := strings.TrimSpace(jf.GetString(best, "Id"))
		if err := client.PostNoContent(ctx, fmt.Sprintf("/Items/%s/RemoteSearch/Subtitles/%s", escapedID, jf.SanitizeID(subID)), nil, nil); err != nil {
			errorCount++
			entry := map[string]any{"item_id": id, "status": "download_failed", "subtitle": jf.GetString(best, "Name"), "error": summarizeJellyfinError(err)}
			if jf.OutcomeUnknown(err) {
				entry["outcome_unknown"] = true
				unknownDownloads++
			}
			results = append(results, entry)
			continue
		}
		results = append(results, map[string]any{
			"item_id": id, "status": "downloaded", "subtitle": jf.GetString(best, "Name"),
			"provider": jf.GetString(best, "ProviderName"), "is_hash_match": jf.GetBool(best, "IsHashMatch"),
			"hearing_impaired": jf.GetBool(best, "HearingImpaired"), "forced": jf.GetBool(best, "Forced"),
		})
	}
	jf.ReportProgress(ctx, req, total, total, "Batch subtitle download complete")
	downloaded := 0
	for _, r := range results {
		if jf.GetString(r, "status") == "downloaded" {
			downloaded++
		}
	}
	if unknownDownloads > 0 {
		return jf.ErrResult("Batch subtitle download finished with %d unknown-outcome %s (downloaded %d of %d). Jellyfin may have applied or may still apply %s, so check subtitle streams with get_subtitle (or jellyfin_get_item if find-media is enabled) before retrying:\n\n%s", unknownDownloads, plural(unknownDownloads, "request", "requests"), downloaded, len(args.ItemIDs), plural(unknownDownloads, "that download", "those downloads"), jf.FormatJSON(results))
	}
	if downloaded == 0 && errorCount > 0 {
		return jf.ErrResult("Batch subtitle download failed on %d of %d %s (downloaded 0 of %d):\n\n%s", errorCount, len(args.ItemIDs), plural(len(args.ItemIDs), "item", "items"), len(args.ItemIDs), jf.FormatJSON(results))
	}
	return jf.TextResult(fmt.Sprintf("Batch subtitle download complete. Downloaded %d of %d:\n\n%s", downloaded, len(args.ItemIDs), jf.FormatJSON(results)))
}

func pickBestBatchSubtitleCandidate(candidates []map[string]any, args jf.SubtitlesLyricsInput) map[string]any {
	var matching []map[string]any
	for _, c := range candidates {
		if strings.TrimSpace(jf.GetString(c, "Id")) == "" ||
			(args.IsPerfectMatch != nil && *args.IsPerfectMatch && !jf.GetBool(c, "IsHashMatch")) ||
			(args.IsHearingImpaired != nil && jf.GetBool(c, "HearingImpaired") != *args.IsHearingImpaired) ||
			(args.IsForced != nil && jf.GetBool(c, "Forced") != *args.IsForced) ||
			(args.ExcludeAITranslated != nil && *args.ExcludeAITranslated && (jf.GetBool(c, "AiTranslated") || jf.GetBool(c, "MachineTranslated"))) {
			continue
		}
		matching = append(matching, c)
	}
	if len(matching) == 0 {
		return nil
	}
	for _, c := range matching {
		if jf.GetBool(c, "IsHashMatch") {
			return c
		}
	}
	return matching[0]
}

func handleUploadSubtitle(ctx context.Context, client jf.Client, rawItemID, itemID string, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	if itemID == "" {
		return jf.ErrResultWithHint(missingItemIDHint, "item_id is required for upload_subtitle.")
	}
	if args.SubtitleData == "" || args.SubtitleFormat == "" {
		return jf.ErrResult("subtitle_data (base64-encoded) and subtitle_format (ass, mks, sami, smi, srt, ssa, sub, sup, or vtt) are required for upload_subtitle.")
	}
	format := strings.TrimPrefix(strings.ToLower(args.SubtitleFormat), ".")
	if format == "lrc" {
		return jf.ErrResult("subtitle_format 'lrc' is an audio lyric format; use action='upload_lyrics' with file_name and lyric_data to upload .lrc or .txt lyrics. Valid video subtitle_format values: %s.", strings.Join(subtitleUploadFormats, ", "))
	}
	if !slices.Contains(subtitleUploadFormats, format) {
		return jf.ErrResult("Unsupported subtitle_format '%s'. Jellyfin accepts: %s (for audio .lrc/.txt lyrics, use action='upload_lyrics').", args.SubtitleFormat, strings.Join(subtitleUploadFormats, ", "))
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(args.SubtitleData)), "data:") {
		return jf.ErrResult("subtitle_data is not valid base64: strip any data: URL prefix and send only the standard base64-encoded subtitle bytes.")
	}
	decoded, err := decodeBase64Head(args.SubtitleData, maxUploadBytes)
	if err != nil {
		return jf.ErrResult("subtitle_data is not valid base64: %v. Send the standard base64 encoding of the subtitle file.", err)
	}
	if decoded.size > maxUploadBytes {
		return jf.ErrResult("subtitle_data decodes to %d bytes, which exceeds the upload limit of %d MiB.", decoded.size, maxUploadBytes>>20)
	}
	if len(decoded.head) >= 4 && decoded.head[0] == 'P' && decoded.head[1] == 'K' && decoded.head[2] == 0x03 && decoded.head[3] == 0x04 {
		return jf.ErrResult("subtitle_data is a ZIP archive; extract the subtitle file first and base64-encode the unpacked %s file.", format)
	}
	if len(decoded.head) >= 2 && decoded.head[0] == 0x1f && decoded.head[1] == 0x8b {
		return jf.ErrResult("subtitle_data is GZIP-compressed; decompress the subtitle file first and base64-encode the unpacked %s file.", format)
	}

	rawLang := cmp.Or(args.SubtitleLanguage, args.Language)
	if args.SubtitleLanguage != "" && args.Language != "" {
		l1, err1 := normalizeSubtitleLanguage3(ctx, client, args.SubtitleLanguage, "subtitle_language")
		l2, err2 := normalizeSubtitleLanguage3(ctx, client, args.Language, "language")
		if err1 == nil && err2 == nil && l1 != l2 {
			return jf.ErrResult("Conflicting subtitle_language (%q) and language (%q) on upload_subtitle; pass only subtitle_language.", args.SubtitleLanguage, args.Language)
		}
	}
	lang := "eng"
	if rawLang != "" {
		resolved, langErr := normalizeSubtitleLanguage3(ctx, client, rawLang, "subtitle_language")
		if langErr != nil {
			return jf.ErrResult("%v", langErr)
		}
		lang = resolved
	}

	forced, sdh := args.IsForced != nil && *args.IsForced, args.IsHearingImpaired != nil && *args.IsHearingImpaired
	beforeTracks, hasStreams, preErr := inspectSubtitleWrite(ctx, client, rawItemID)
	if preErr != nil {
		return preErr
	}

	fields, err := json.Marshal(map[string]any{"Language": lang, "Format": format, "IsForced": forced, "IsHearingImpaired": sdh})
	if err != nil {
		return jf.ErrResult("Failed to build the upload: %v", err)
	}
	prefix, suffix := `{"Data":"`, `",`+string(fields[1:])
	body := io.MultiReader(strings.NewReader(prefix), strings.NewReader(decoded.text), strings.NewReader(suffix))
	if err := client.PostRaw(ctx, fmt.Sprintf("/Videos/%s/Subtitles", itemID), nil, body, int64(len(prefix)+len(decoded.text)+len(suffix)), "application/json"); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Failed to upload subtitle: %v (uploading subtitles requires SubtitleManagement permission).", err)
		}
		return apiWriteErr("Failed to upload subtitle", err, "Check external subtitle tracks with get_subtitle (or jellyfin_get_item if find-media is enabled) before retrying, or a duplicate sidecar file may be saved.")
	}
	meta := fmt.Sprintf("%s, %s, forced=%t, hearing_impaired=%t", format, lang, forced, sdh)
	fallback := fmt.Sprintf("Subtitle uploaded (%s) as a new external subtitle file (existing subtitle tracks are not overwritten).", meta)
	return awaitSubtitleSidecarRefresh(ctx, client, rawItemID, "Subtitle uploaded", meta, fallback, beforeTracks, hasStreams)
}

func handleFallbackFonts(ctx context.Context, client jf.Client) *mcp.CallToolResult {
	var rawFonts []map[string]any
	if err := client.Get(ctx, "/FallbackFont/Fonts", nil, &rawFonts); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Jellyfin API error: %v (listing fallback fonts requires appropriate server access).", err)
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	fonts := make([]map[string]any, 0, len(rawFonts))
	for _, f := range rawFonts {
		row := map[string]any{"name": jf.GetString(f, "Name"), "size": jf.GetInt64(f, "Size")}
		if dc := jf.LocalDateTimePtr(jf.GetString(f, "DateCreated")); dc != nil {
			row["date_created"] = *dc
		}
		if dm := jf.LocalDateTimePtr(jf.GetString(f, "DateModified")); dm != nil {
			row["date_modified"] = *dm
		}
		fonts = append(fonts, row)
	}
	scopeNote := "note: binary font downloads (/FallbackFont/Fonts/{name}) and HLS client player subtitle playlists (subtitles.m3u8) are media-player delivery routes and are not exposed by MCP tools"
	if len(fonts) == 0 {
		return jf.TextResult(fmt.Sprintf("ASS/SSA fallback fonts (0 installed on server; %s):\n\n[]", scopeNote))
	}
	return jf.TextResult(fmt.Sprintf("ASS/SSA fallback fonts (%d installed on server; %s):\n\n%s", len(fonts), scopeNote, jf.FormatJSON(fonts)))
}
