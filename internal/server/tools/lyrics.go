package tools

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func sanitizeAndCheckSubtitleLyricParams(args *jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	args.ItemID = strings.TrimSpace(args.ItemID)
	args.Language = strings.TrimSpace(args.Language)
	args.SubtitleID = strings.TrimSpace(args.SubtitleID)
	args.LyricID = strings.TrimSpace(args.LyricID)
	args.MediaSourceID = strings.TrimSpace(args.MediaSourceID)
	args.SubtitleFormat = strings.TrimSpace(args.SubtitleFormat)
	args.SubtitleLanguage = strings.TrimSpace(args.SubtitleLanguage)
	args.FileName = strings.TrimSpace(args.FileName)

	switch args.Action {
	case "get_lyrics", "search_lyrics", "preview_remote_lyrics", "download_lyrics", "upload_lyrics", "delete_lyrics":
		if args.Language != "" {
			return jf.ErrResult("Parameter 'language' is not supported by %s: Jellyfin's remote lyric search queries providers by track metadata only and has no language or translation filter (language applies only to subtitle actions). Call search_lyrics without 'language' to inspect unfiltered candidates, and tell the user lyric search cannot filter by language.", args.Action)
		}
	}

	var allowed map[string]bool
	var hint string
	switch args.Action {
	case "search_subtitles":
		allowed = map[string]bool{"item_id": true, "language": true, "is_perfect_match": true, "exclude_ai_translated": true}
		hint = " (only item_id, language, is_perfect_match, and exclude_ai_translated apply)"
	case "preview_remote_subtitle":
		allowed = map[string]bool{"subtitle_id": true}
		hint = " (pass subtitle_id from search_subtitles only)"
	case "get_subtitle":
		allowed = map[string]bool{
			"item_id": true, "subtitle_index": true, "media_source_id": true, "subtitle_format": true,
			"language": true, "subtitle_language": true,
			"start_seconds": true, "end_seconds": true, "start_position_ticks": true, "end_position_ticks": true,
		}
	case "download_subtitle":
		allowed = map[string]bool{"item_id": true, "subtitle_id": true}
		hint = " (only item_id and subtitle_id apply)"
	case "delete_subtitle":
		allowed = map[string]bool{"item_id": true, "subtitle_index": true, "confirm": true}
		hint = " (only item_id, subtitle_index, and confirm apply)"
	case "batch_download_subtitles":
		allowed = map[string]bool{
			"item_ids": true, "language": true, "is_perfect_match": true,
			"exclude_ai_translated": true, "is_forced": true, "is_hearing_impaired": true, "confirm": true,
		}
		hint = " (use item_ids on batch_download_subtitles)"
	case "upload_subtitle":
		allowed = map[string]bool{
			"item_id": true, "subtitle_format": true, "subtitle_data": true,
			"subtitle_language": true, "language": true, "is_forced": true, "is_hearing_impaired": true,
		}
		hint = " (only item_id, subtitle_format, subtitle_data, subtitle_language, is_forced, and is_hearing_impaired apply)"
	case "get_lyrics", "search_lyrics":
		allowed = map[string]bool{"item_id": true}
		hint = " (only item_id is accepted)"
	case "preview_remote_lyrics":
		allowed = map[string]bool{"lyric_id": true}
		hint = " (pass lyric_id from search_lyrics only)"
	case "download_lyrics":
		allowed = map[string]bool{"item_id": true, "lyric_id": true}
		hint = " (only item_id and lyric_id apply)"
	case "upload_lyrics":
		allowed = map[string]bool{"item_id": true, "file_name": true, "lyric_data": true}
		hint = " (only item_id, file_name, and lyric_data apply)"
	case "delete_lyrics":
		allowed = map[string]bool{"item_id": true, "confirm": true}
		hint = " (only item_id and confirm apply)"
	case "fallback_fonts":
		allowed = map[string]bool{}
		hint = " (fallback_fonts lists server-wide installed fallback fonts and takes no item_id or other parameters)"
	}

	if allowed != nil {
		var stray []string
		check := func(name string, set bool) {
			if set && !allowed[name] {
				stray = append(stray, name)
			}
		}
		check("item_id", args.ItemID != "")
		check("item_ids", len(args.ItemIDs) > 0)
		check("language", args.Language != "")
		check("is_perfect_match", args.IsPerfectMatch != nil)
		check("exclude_ai_translated", args.ExcludeAITranslated != nil)
		check("subtitle_id", args.SubtitleID != "")
		check("lyric_id", args.LyricID != "")
		check("subtitle_index", args.SubtitleIndex != nil)
		check("media_source_id", args.MediaSourceID != "")
		check("start_seconds", args.StartSeconds != nil)
		check("end_seconds", args.EndSeconds != nil)
		check("start_position_ticks", args.StartPositionTicks != nil)
		check("end_position_ticks", args.EndPositionTicks != nil)
		check("subtitle_data", args.SubtitleData != "")
		check("subtitle_format", args.SubtitleFormat != "")
		check("subtitle_language", args.SubtitleLanguage != "")
		check("is_forced", args.IsForced != nil)
		check("is_hearing_impaired", args.IsHearingImpaired != nil)
		check("file_name", args.FileName != "")
		check("lyric_data", args.LyricData != "")
		check("confirm", args.Confirm != nil)
		if len(stray) > 0 {
			extra := ""
			if args.Action == "search_lyrics" {
				extra = " Note: Jellyfin's remote lyric search queries providers by track metadata only and has no language or translation filter."
			}
			return jf.ErrResult("Parameter(s) %s do not apply to action '%s'%s; omit them.%s", strings.Join(stray, ", "), args.Action, hint, extra)
		}
	}
	return nil
}

type lyricWriteCheck struct {
	itemName          string
	existingFile      string
	hasExistingLyrics bool
}

func inspectLyricWrite(ctx context.Context, client jf.Client, itemID, actionName string) (lyricWriteCheck, *mcp.CallToolResult) {
	item, err := fetchItemMediaStreamsBestEffort(ctx, client, itemID)
	if err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return lyricWriteCheck{}, jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found: %v", itemID, err)
		}
		return lyricWriteCheck{}, jf.ErrResult("Jellyfin API error: %v", err)
	}
	if item == nil {
		return lyricWriteCheck{}, nil
	}
	check := lyricWriteCheck{itemName: jf.GetString(item, "Name")}
	if typ := jf.GetString(item, "Type"); typ != "" && !strings.EqualFold(typ, "Audio") {
		if check.itemName != "" {
			return lyricWriteCheck{}, jf.ErrResult("Item '%s' (%s) is a %s, not an Audio track. %s applies only to Audio items.", check.itemName, itemID, typ, actionName)
		}
		return lyricWriteCheck{}, jf.ErrResult("Item %q is a %s, not an Audio track. %s applies only to Audio items.", itemID, typ, actionName)
	}
	itemPath := jf.GetString(item, "Path")
	for _, raw := range jf.ToSlice(item["MediaStreams"]) {
		m := jf.ToMap(raw)
		if jf.GetString(m, "Type") != "Lyric" {
			continue
		}
		sp := jf.GetString(m, "Path")
		if (sp != "" && !strings.EqualFold(sp, itemPath)) || jf.GetBool(m, "IsExternal") {
			check.existingFile = pathBaseName(sp)
			check.hasExistingLyrics = true
			break
		}
	}
	if jf.GetBool(item, "HasLyrics") {
		check.hasExistingLyrics = true
	}
	if check.hasExistingLyrics {
		if res := jf.DestructiveDisabledError(ctx); res != nil {
			return check, res
		}
	}
	return check, nil
}

func formatLyricWriteResult(prefix string, check lyricWriteCheck, lyricDto map[string]any) string {
	target := "item"
	if check.itemName != "" {
		target = fmt.Sprintf("'%s'", check.itemName)
	}
	summaryPart := ""
	if summary := summarizeLyricPayloadBrief(lyricDto); summary != "" {
		summaryPart = " (" + summary + ")"
	}
	if check.hasExistingLyrics {
		if check.existingFile != "" {
			return fmt.Sprintf("%s for %s%s, replacing existing saved lyric file '%s' in place (Jellyfin keeps no previous lyric version history or undo).", prefix, target, summaryPart, check.existingFile)
		}
		return fmt.Sprintf("%s for %s%s, replacing its existing saved lyrics in place (Jellyfin keeps no previous lyric version history or undo).", prefix, target, summaryPart)
	}
	if check.itemName != "" {
		return fmt.Sprintf("%s and saved as new external lyrics for '%s'%s.", prefix, check.itemName, summaryPart)
	}
	return fmt.Sprintf("%s and added to item%s.", prefix, summaryPart)
}

type lyricDeleteInfo struct {
	itemID     string
	trackLabel string
	fileName   string
	warning    string
}

func lyricItemArtist(item map[string]any) string {
	if aa := strings.TrimSpace(jf.GetString(item, "AlbumArtist")); aa != "" {
		return aa
	}
	for _, raw := range jf.ToSlice(item["Artists"]) {
		if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func inspectLyricDeletion(ctx context.Context, client jf.Client, itemID string) (lyricDeleteInfo, *mcp.CallToolResult) {
	item, err := fetchItemMediaStreamsBestEffort(ctx, client, itemID)
	if err != nil {
		return lyricDeleteInfo{}, deleteTargetFetchErr(itemID, "lyric", err)
	}
	if item == nil {
		label := fmt.Sprintf("'%s'", itemID)
		return lyricDeleteInfo{
			itemID: itemID, trackLabel: label,
			warning: fmt.Sprintf("Delete external lyrics for %s (item %s)? The external lyric file on disk is permanently removed, while any lyrics embedded in the audio file are not touched.", label, itemID),
		}, nil
	}
	name := cmp.Or(jf.GetString(item, "Name"), itemID)
	trackLabel := fmt.Sprintf("'%s'", name)
	if artist := lyricItemArtist(item); artist != "" {
		trackLabel = fmt.Sprintf("'%s' by %s", name, artist)
	}
	if typ := jf.GetString(item, "Type"); typ != "" && !strings.EqualFold(typ, "Audio") {
		return lyricDeleteInfo{}, jf.ErrResult("Item '%s' (%s) is %s %s item, not an Audio track. delete_lyrics applies only to Audio items. No lyric files changed.", name, itemID, indefiniteArticle(typ), typ)
	}
	_, hasStreams := item["MediaStreams"]
	_, hasLyricsField := item["HasLyrics"]
	itemPath := jf.GetString(item, "Path")
	var externalFile string
	foundExternal, foundEmbedded := false, false
	for _, raw := range jf.ToSlice(item["MediaStreams"]) {
		m := jf.ToMap(raw)
		if jf.GetString(m, "Type") != "Lyric" {
			continue
		}
		sp := jf.GetString(m, "Path")
		if jf.GetBool(m, "IsExternal") || (sp != "" && itemPath != "" && !strings.EqualFold(sp, itemPath)) {
			foundExternal = true
			externalFile = cmp.Or(externalFile, pathBaseName(sp))
		} else {
			foundEmbedded = true
		}
	}
	if (hasStreams || hasLyricsField) && !foundExternal {
		if foundEmbedded || jf.GetBool(item, "HasLyrics") {
			return lyricDeleteInfo{}, jf.ErrResult("Lyrics on %s (%s) are embedded inside the audio file and cannot be deleted through Jellyfin. delete_lyrics removes external lyric files (.lrc or .txt) only. No files changed.", trackLabel, itemID)
		}
		return lyricDeleteInfo{}, jf.ErrResult("%s (%s) has no saved external lyrics to delete. No lyric files changed.", trackLabel, itemID)
	}
	warning := fmt.Sprintf("Delete external lyrics for %s (item %s)? The external lyric file on disk is permanently removed, while any lyrics embedded in the audio file are not touched.", trackLabel, itemID)
	if externalFile != "" {
		warning = fmt.Sprintf("Delete external lyric file '%s' for %s (item %s)? The lyric file on disk is permanently removed, while any lyrics embedded in the audio file are not touched.", externalFile, trackLabel, itemID)
	}
	return lyricDeleteInfo{itemID: itemID, trackLabel: trackLabel, fileName: externalFile, warning: warning}, nil
}

func formatLyricDeleteResult(info lyricDeleteInfo) string {
	if info.fileName != "" {
		return fmt.Sprintf("Deleted external lyric file '%s' for %s (%s).", info.fileName, info.trackLabel, info.itemID)
	}
	return fmt.Sprintf("Deleted external lyrics for %s (%s).", info.trackLabel, info.itemID)
}

func handleGetLyrics(ctx context.Context, client jf.Client, rawItemID, itemID string) *mcp.CallToolResult {
	if itemID == "" {
		return jf.ErrResultWithHint(missingItemIDHint, "item_id is required for get_lyrics.")
	}
	var result map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Audio/%s/Lyrics", itemID), nil, &result); err != nil {
		if jf.HasHTTPStatus(err, http.StatusNotFound) {
			var item map[string]any
			userID, _ := client.GetUserID(ctx)
			params := url.Values{}
			if userID != "" {
				params.Set("UserId", userID)
			}
			if itemErr := client.Get(ctx, "/Items/"+itemID, params, &item); itemErr != nil {
				if jf.HasHTTPStatus(itemErr, http.StatusNotFound, http.StatusBadRequest) {
					return jf.ErrResultWithHint(missingItemIDHint, "Audio item %q was not found (%s).", rawItemID, summarizeJellyfinError(itemErr))
				}
			} else if len(item) > 0 {
				if typ := jf.GetString(item, "Type"); typ != "" && !strings.EqualFold(typ, "Audio") {
					return jf.ErrResult("Item '%s' (%s) is %s %s item, not an Audio track (only individual Audio tracks store lyrics, not albums, episodes, or movies). Use 'get_subtitle' (with subtitle_index) or 'search_subtitles' for video subtitles.", jf.GetString(item, "Name"), rawItemID, indefiniteArticle(typ), typ)
				}
				if name := jf.GetString(item, "Name"); name != "" {
					return jf.TextResult(fmt.Sprintf("No saved lyrics exist for '%s' (item %s). Call 'search_lyrics' to search remote lyric providers or 'upload_lyrics' to save a .lrc/.txt lyric file.", name, rawItemID))
				}
			}
			return jf.TextResult(fmt.Sprintf("No saved lyrics exist for item %s. Call 'search_lyrics' to search remote lyric providers or 'upload_lyrics' to save a .lrc/.txt lyric file.", rawItemID))
		}
		if jf.HasHTTPStatus(err, http.StatusBadRequest) {
			return jf.ErrResultWithHint(missingItemIDHint, "Invalid item_id %q for get_lyrics (%s).", rawItemID, summarizeJellyfinError(err))
		}
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Jellyfin API error: %v (access denied reading lyrics for item '%s').", err, rawItemID)
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	return jf.TextResult(formatLyricDTO(fmt.Sprintf("Saved lyrics for item %s (note: download_lyrics and upload_lyrics overwrite a track's saved external lyric file in place with no previous version history or undo)", rawItemID), result))
}

func handleSearchLyrics(ctx context.Context, client jf.Client, rawItemID, itemID string) *mcp.CallToolResult {
	if itemID == "" {
		return jf.ErrResultWithHint(missingItemIDHint, "item_id is required for search_lyrics.")
	}
	var results []map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Audio/%s/RemoteSearch/Lyrics", itemID), nil, &results); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Jellyfin API error: %v (remote lyric search requires LyricManagement user permission).", err)
		}
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			var item map[string]any
			userID, _ := client.GetUserID(ctx)
			params := url.Values{}
			if userID != "" {
				params.Set("UserId", userID)
			}
			if itemErr := client.Get(ctx, "/Items/"+itemID, params, &item); itemErr == nil && len(item) > 0 {
				if typ := jf.GetString(item, "Type"); typ != "" && !strings.EqualFold(typ, "Audio") {
					return jf.ErrResult("Jellyfin's remote lyric search has no language or translation filter (it queries providers by stored track metadata only), and item '%s' (%s) is %s %s item, not an Audio track (remote lyric search applies only to individual Audio tracks, not albums, episodes, or movies).", jf.GetString(item, "Name"), rawItemID, indefiniteArticle(typ), typ)
				}
				return jf.TextResult(fmt.Sprintf("Found 0 remote lyric candidates for '%s' (item %s; remote lyric search queries providers by track metadata only with no language filter, and returns 0 results when no provider matches or no lyric plugin such as LrcLib is installed):\n\n[]", jf.GetString(item, "Name"), rawItemID))
			}
			return jf.ErrResultWithHint(missingItemIDHint, "Audio item %q was not found or is not an Audio track (%s).", rawItemID, summarizeJellyfinError(err))
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}

	summaries := make([]map[string]any, 0, len(results))
	for _, r := range results {
		summaries = append(summaries, summarizeRemoteLyricCandidate(r))
	}
	note := "remote lyric search queries providers by track metadata only with no language filter; call preview_remote_lyrics with lyric_id to read full lines before download_lyrics"
	if len(summaries) == 0 {
		note = "0 provider matches; check track artist/title metadata or whether a lyric provider plugin such as LrcLib is installed; remote lyric search has no language filter"
	}
	return jf.TextResult(fmt.Sprintf("Found %d remote lyric candidates (%s):\n\n%s", len(summaries), note, jf.FormatJSON(summaries)))
}

func handlePreviewRemoteLyrics(ctx context.Context, client jf.Client, lyricID string) *mcp.CallToolResult {
	if lyricID == "" {
		return jf.ErrResult("lyric_id is required for preview_remote_lyrics. Run 'search_lyrics' on an audio item_id first to find candidate IDs.")
	}
	var lyricDto map[string]any
	if err := client.Get(ctx, "/Providers/Lyrics/"+jf.SanitizeID(lyricID), nil, &lyricDto); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Jellyfin API error: %v (previewing remote lyrics requires LyricManagement permission).", err)
		}
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			return jf.ErrResult("Remote lyric candidate '%s' was not found (%s). Run 'search_lyrics' on an audio item_id to get current lyric_id values; nothing was downloaded or saved.", lyricID, summarizeJellyfinError(err))
		}
		return jf.ErrResult("Jellyfin API error: %v", err)
	}
	return jf.TextResult(formatLyricDTO(fmt.Sprintf("Remote lyric preview (lyric_id='%s'; read-only preview, not saved to the track)", lyricID), lyricDto))
}

func handleDownloadLyrics(ctx context.Context, client jf.Client, rawItemID, itemID string, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	if args.LyricID == "" {
		return jf.ErrResult("lyric_id is required. Use 'search_lyrics' to find lyric IDs.")
	}
	if itemID == "" {
		return jf.ErrResult("item_id is required for download_lyrics.")
	}
	check, preErr := inspectLyricWrite(ctx, client, rawItemID, "download_lyrics")
	if preErr != nil {
		return preErr
	}
	var savedLyric map[string]any
	if err := client.Post(ctx, fmt.Sprintf("/Audio/%s/RemoteSearch/Lyrics/%s", itemID, jf.SanitizeID(args.LyricID)), nil, nil, &savedLyric); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Failed to download lyrics: %v (downloading lyrics requires LyricManagement permission).", err)
		}
		if jf.HasHTTPStatus(err, http.StatusNotFound, http.StatusBadRequest) {
			return jf.ErrResult("Remote lyric candidate '%s' could not be downloaded for '%s' (%s). Run 'search_lyrics' to get a valid lyric_id.", args.LyricID, check.itemName, summarizeJellyfinError(err))
		}
		return jf.WriteErrResult("Failed to download lyrics", err, "Check 'get_lyrics' to see the track's saved lyrics before retrying.")
	}
	return jf.TextResult(formatLyricWriteResult("Lyrics downloaded", check, savedLyric))
}

func handleUploadLyrics(ctx context.Context, client jf.Client, rawItemID, itemID string, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	if itemID == "" {
		return jf.ErrResultWithHint(missingItemIDHint, "item_id is required for upload_lyrics.")
	}
	if args.FileName == "" {
		return jf.ErrResult("file_name (ending in .lrc or .txt) is required for upload_lyrics.")
	}
	cleanName := pathBaseName(args.FileName)
	lowerName := strings.ToLower(cleanName)
	if cleanName != args.FileName || (!strings.HasSuffix(lowerName, ".lrc") && !strings.HasSuffix(lowerName, ".txt")) {
		return jf.ErrResult("file_name %q must be a plain file name ending in .lrc (synced) or .txt (plain text) with no directory slashes.", args.FileName)
	}
	contentBytes, err := decodeLyricUploadContent(args.LyricData)
	if err != nil {
		return jf.ErrResult("%v.", err)
	}
	if len(contentBytes) > maxUploadBytes {
		return jf.ErrResult("lyric_data is %d bytes, which exceeds the upload limit of %d MiB.", len(contentBytes), maxUploadBytes>>20)
	}
	check, preErr := inspectLyricWrite(ctx, client, rawItemID, "upload_lyrics")
	if preErr != nil {
		return preErr
	}
	var savedLyric map[string]any
	if postErr := client.PostRawJSON(ctx, fmt.Sprintf("/Audio/%s/Lyrics", itemID), url.Values{"fileName": {cleanName}}, strings.NewReader(string(contentBytes)), int64(len(contentBytes)), "text/plain; charset=utf-8", &savedLyric); postErr != nil {
		if jf.HasHTTPStatus(postErr, http.StatusForbidden) {
			return jf.ErrResult("Failed to upload lyrics: %v (uploading lyrics requires LyricManagement permission).", postErr)
		}
		return jf.WriteErrResult("Failed to upload lyrics", postErr, "Check 'get_lyrics' to see the track's saved lyrics before retrying.")
	}
	return jf.TextResult(formatLyricWriteResult(fmt.Sprintf("Lyrics uploaded ('%s')", cleanName), check, savedLyric))
}

func handleDeleteLyrics(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, rawItemID, itemID string, args jf.SubtitlesLyricsInput) *mcp.CallToolResult {
	if itemID == "" {
		return jf.ErrResult("item_id is required for delete_lyrics.")
	}
	if res := jf.DestructiveDisabledError(ctx); res != nil {
		return res
	}
	if permErr := checkCallerLyricManagementPermission(ctx, client); permErr != nil {
		return permErr
	}
	lyricInfo, preErr := inspectLyricDeletion(ctx, client, rawItemID)
	if preErr != nil {
		return preErr
	}
	if result := jf.DestructiveGate(ctx, req, args.Confirm, lyricInfo.warning); result != nil {
		return result
	}
	if err := client.Del(ctx, fmt.Sprintf("/Audio/%s/Lyrics", itemID), nil); err != nil {
		if jf.HasHTTPStatus(err, http.StatusForbidden) {
			return jf.ErrResult("Failed to delete lyrics: %v (delete_lyrics requires EnableLyricManagement permission).", err)
		}
		return jf.WriteErrResult("Failed to delete lyrics", err, "Check 'get_lyrics' to see whether lyrics remain before retrying.")
	}
	return jf.TextResult(formatLyricDeleteResult(lyricInfo))
}

func checkCallerLyricManagementPermission(ctx context.Context, client jf.Client) *mcp.CallToolResult {
	var me map[string]any
	if err := client.Get(ctx, "/Users/Me", nil, &me); err != nil || len(me) == 0 {
		return nil
	}
	policy := jf.ToMap(me["Policy"])
	if len(policy) == 0 || jf.GetBool(policy, "IsAdministrator") {
		return nil
	}
	if v, hasFlag := policy["EnableLyricManagement"]; hasFlag && v != nil && !jf.GetBool(policy, "EnableLyricManagement") {
		user := cmp.Or(strings.TrimSpace(jf.GetString(me, "Name")), "this Jellyfin account")
		return jf.ErrResult("User '%s' lacks EnableLyricManagement permission, so delete_lyrics cannot remove lyric files. Ask an administrator to grant LyricManagement in user policy. No lyric files changed.", user)
	}
	return nil
}

func summarizeRemoteLyricCandidate(r map[string]any) map[string]any {
	lyricObj := jf.ToMap(r["Lyrics"])
	if len(lyricObj) == 0 {
		lyricObj = r
	}
	meta := projectLyricMetadata(jf.ToMap(lyricObj["Metadata"]))
	lines := jf.ToSlice(lyricObj["Lyrics"])
	cueCount := 0
	var sample []string
	for i, rawLine := range lines {
		lm := jf.ToMap(rawLine)
		cueCount += len(jf.ToSlice(lm["Cues"]))
		if i < 4 {
			txt := strings.TrimSpace(jf.GetString(lm, "Text"))
			if _, hasStart := lm["Start"]; hasStart && lm["Start"] != nil {
				txt = fmt.Sprintf("[%s] %s", formatCueTicks(jf.GetInt64(lm, "Start")), txt)
			}
			if txt != "" {
				sample = append(sample, jf.Truncate(txt, 100))
			}
		}
	}
	out := map[string]any{"id": jf.GetString(r, "Id"), "provider": jf.GetString(r, "ProviderName"), "line_count": len(lines), "cue_count": cueCount}
	if len(meta) > 0 {
		out["metadata"] = meta
	}
	if len(sample) > 0 {
		out["sample_lines"] = sample
	}
	return out
}

func projectLyricMetadata(meta map[string]any) map[string]any {
	if len(meta) == 0 {
		return nil
	}
	out := map[string]any{}
	if _, ok := meta["IsSynced"]; ok && meta["IsSynced"] != nil {
		out["is_synced"] = jf.GetBool(meta, "IsSynced")
	}
	for _, pair := range [][2]string{{"Artist", "artist"}, {"Album", "album"}, {"Title", "title"}, {"Author", "author"}, {"Creator", "creator"}, {"By", "by"}} {
		if v := strings.TrimSpace(jf.GetString(meta, pair[0])); v != "" {
			out[pair[1]] = v
		}
	}
	if _, hasLen := meta["Length"]; hasLen && meta["Length"] != nil {
		ticks := jf.GetInt64(meta, "Length")
		out["length_ticks"], out["length"] = ticks, formatCueTicks(ticks)
	}
	if _, hasOff := meta["Offset"]; hasOff && meta["Offset"] != nil {
		ticks := jf.GetInt64(meta, "Offset")
		out["offset_ticks"], out["offset"] = ticks, formatCueTicks(ticks)
	}
	return out
}

func formatLyricDTO(header string, dto map[string]any) string {
	meta := projectLyricMetadata(jf.ToMap(dto["Metadata"]))
	rawLines := jf.ToSlice(dto["Lyrics"])
	lines := make([]map[string]any, 0, len(rawLines))
	totalCues := 0
	for _, raw := range rawLines {
		m := jf.ToMap(raw)
		entry := map[string]any{"text": jf.GetString(m, "Text")}
		if _, hasStart := m["Start"]; hasStart && m["Start"] != nil {
			st := jf.GetInt64(m, "Start")
			entry["start_ticks"], entry["start"] = st, formatCueTicks(st)
		}
		if cues := jf.ToSlice(m["Cues"]); len(cues) > 0 {
			entry["cue_count"] = len(cues)
			totalCues += len(cues)
		}
		lines = append(lines, entry)
	}
	payload := map[string]any{"line_count": len(lines), "lines": lines}
	if len(meta) > 0 {
		payload["metadata"] = meta
	}
	if totalCues > 0 {
		payload["word_cue_count"] = totalCues
	}
	formatted := jf.FormatJSON(payload)
	truncatedNote := ""
	if totalRunes := utf8.RuneCountInString(formatted); totalRunes > maxSubtitleOutputRunes {
		formatted = string([]rune(formatted)[:maxSubtitleOutputRunes])
		truncatedNote = fmt.Sprintf("\n\n[Truncated at %d of %d characters (%d total lines) to bound context size.]", maxSubtitleOutputRunes, totalRunes, len(lines))
	}
	return fmt.Sprintf("%s:\n\n%s%s", header, formatted, truncatedNote)
}

func summarizeLyricPayloadBrief(dto map[string]any) string {
	if len(dto) == 0 {
		return ""
	}
	lines := jf.ToSlice(dto["Lyrics"])
	synced := jf.GetBool(jf.ToMap(dto["Metadata"]), "IsSynced")
	if !synced {
		for _, raw := range lines {
			m := jf.ToMap(raw)
			if _, hasStart := m["Start"]; hasStart && m["Start"] != nil {
				synced = true
				break
			}
			txt := strings.TrimSpace(jf.GetString(m, "Text"))
			if len(txt) >= 6 && txt[0] == '[' && txt[3] == ':' {
				synced = true
				break
			}
		}
	}
	if synced {
		return fmt.Sprintf("%d time-synced lines", len(lines))
	}
	return fmt.Sprintf("%d plain-text lines", len(lines))
}

func decodeLyricUploadContent(raw string) ([]byte, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("lyric_data cannot be empty")
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(raw)), "data:") {
		return nil, errors.New("lyric_data must be plain UTF-8 lyric text or standard base64 without a data: URL prefix")
	}
	trimmed := strings.TrimSpace(raw)
	if !strings.ContainsAny(trimmed, " \t\r\n[]") && len(trimmed)%4 == 0 {
		if decoded, err := base64.StdEncoding.DecodeString(trimmed); err == nil && len(decoded) > 0 && utf8.Valid(decoded) {
			return decoded, nil
		}
	}
	return []byte(raw), nil
}

func formatCueTicks(ticks int64) string {
	prefix := ""
	if ticks < 0 {
		prefix, ticks = "-", -ticks
	}
	totalMillis := ticks / 10_000
	hours := totalMillis / 3_600_000
	rem := totalMillis % 3_600_000
	mins, rem := rem/60_000, rem%60_000
	secs, centis := rem/1_000, (rem%1_000)/10
	if hours > 0 {
		return fmt.Sprintf("%s%02d:%02d:%02d.%02d", prefix, hours, mins, secs, centis)
	}
	return fmt.Sprintf("%s%02d:%02d.%02d", prefix, mins, secs, centis)
}
