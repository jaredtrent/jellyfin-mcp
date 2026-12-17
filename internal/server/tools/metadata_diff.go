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

// metadataProviderKeys are the names of the server's MetadataProvider enum,
// spelled as its provider lookups expect them in a ProviderIds dictionary.
var metadataProviderKeys = []string{
	"Custom", "Imdb", "Tmdb", "Tvdb", "Tvcom", "TmdbCollection",
	"MusicBrainzAlbum", "MusicBrainzAlbumArtist", "MusicBrainzArtist", "MusicBrainzReleaseGroup",
	"Zap2It", "TvRage", "AudioDbArtist", "AudioDbAlbum", "MusicBrainzTrack", "TvMaze", "MusicBrainzRecording",
}

// providerIDKey returns name in the server's spelling when it names a
// built-in metadata provider, and trimmed but otherwise unchanged when it
// names a provider a plugin defines. Jellyfin 12 canonicalizes the key itself
// when it applies a search result, but 10.11 keeps the dictionary it receives
// and looks keys up case-sensitively, so a key in another case goes unused.
func providerIDKey(name string) string {
	name = strings.TrimSpace(name)
	for _, key := range metadataProviderKeys {
		if strings.EqualFold(name, key) {
			return key
		}
	}
	return name
}

var metadataFieldNames = []string{
	"Cast", "Genres", "ProductionLocations", "Studios", "Tags",
	"Name", "Overview", "Runtime", "OfficialRating",
}

var video3DFormats = []string{
	"HalfSideBySide", "FullSideBySide", "HalfTopAndBottom", "FullTopAndBottom", "MVC",
}

func groupBatchUpdateFailures(entries []map[string]any) []map[string]any {
	if len(entries) <= 1 {
		return entries
	}
	type groupKey struct {
		stage string
		err   string
	}
	var order []groupKey
	grouped := make(map[groupKey][]map[string]any, len(entries))
	for _, e := range entries {
		k := groupKey{stage: jf.GetString(e, "stage"), err: jf.GetString(e, "error")}
		if _, exists := grouped[k]; !exists {
			order = append(order, k)
		}
		grouped[k] = append(grouped[k], e)
	}
	out := make([]map[string]any, 0, len(order))
	for _, k := range order {
		items := grouped[k]
		if len(items) == 1 {
			out = append(out, items[0])
			continue
		}
		ids := make([]string, 0, len(items))
		var names []string
		anyUnknown := false
		for _, it := range items {
			ids = append(ids, jf.GetString(it, "item_id"))
			if n := jf.GetString(it, "name"); n != "" {
				names = append(names, n)
			}
			if jf.GetBool(it, "outcome_unknown") {
				anyUnknown = true
			}
		}
		summary := map[string]any{
			"count":    len(items),
			"item_ids": ids,
			"stage":    k.stage,
			"error":    k.err,
		}
		if len(names) > 0 {
			summary["names"] = names
		}
		if anyUnknown {
			summary["outcome_unknown"] = true
		}
		out = append(out, summary)
	}
	return out
}

func parseDateField(fieldName, raw string) (string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if _, err := time.Parse("2006-01-02", trimmed); err == nil {
		return trimmed, nil
	}
	if _, err := time.Parse(time.RFC3339, trimmed); err == nil {
		return trimmed, nil
	}
	return "", jf.ErrResult("%s %q must be formatted as YYYY-MM-DD (such as 2024-11-15) or RFC3339.", fieldName, raw)
}

func decodeExtraMetadataFields(fm map[string]any) (jf.MetadataExtraFields, *mcp.CallToolResult) {
	var extra jf.MetadataExtraFields
	if fm == nil {
		return extra, nil
	}
	asString := func(k string, v any) (string, *mcp.CallToolResult) {
		s, ok := v.(string)
		if !ok {
			return "", jf.ErrResult("fields.%s must be a string.", k)
		}
		return s, nil
	}
	asStringSlice := func(k string, v any) ([]string, *mcp.CallToolResult) {
		switch raw := v.(type) {
		case []string:
			return slices.Clone(raw), nil
		case []any:
			out := make([]string, 0, len(raw))
			for _, elem := range raw {
				s, ok := elem.(string)
				if !ok {
					return nil, jf.ErrResult("fields.%s must contain strings.", k)
				}
				out = append(out, s)
			}
			return out, nil
		default:
			return nil, jf.ErrResult("fields.%s must be an array of strings.", k)
		}
	}
	asIntPtr := func(k string, v any) (*int, *mcp.CallToolResult) {
		switch n := v.(type) {
		case float64:
			iv := int(n)
			if float64(iv) != n {
				return nil, jf.ErrResult("fields.%s must be a whole integer.", k)
			}
			return &iv, nil
		case int:
			iv := n
			return &iv, nil
		default:
			return nil, jf.ErrResult("fields.%s must be an integer.", k)
		}
	}
	asFloatPtr := func(k string, v any) (*float64, *mcp.CallToolResult) {
		switch n := v.(type) {
		case float64:
			fv := n
			return &fv, nil
		case int:
			fv := float64(n)
			return &fv, nil
		default:
			return nil, jf.ErrResult("fields.%s must be a number.", k)
		}
	}

	for rawKey, val := range fm {
		if val == nil {
			return extra, jf.ErrResult("fields.%s cannot be null (pass [] to clear list fields; scalar metadata fields cannot be cleared).", rawKey)
		}
		switch strings.ToLower(strings.ReplaceAll(strings.TrimSpace(rawKey), "_", "")) {
		case "originaltitle":
			s, errRes := asString(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.OriginalTitle = s
		case "tagline", "taglines":
			if s, ok := val.(string); ok {
				extra.Tagline = s
			} else if arr, errRes := asStringSlice(rawKey, val); errRes == nil && len(arr) > 0 {
				extra.Tagline = arr[0]
			} else {
				return extra, jf.ErrResult("fields.%s must be a string.", rawKey)
			}
		case "people":
			slice, ok := jf.AsObjectSlice(val)
			if !ok {
				return extra, jf.ErrResult("people must be a JSON array of {Name, Type, Role} credit objects (or [] to clear).")
			}
			credits := make([]jf.MetadataPersonCredit, 0, len(slice))
			for i, raw := range slice {
				pm := jf.ToMap(raw)
				if pm == nil {
					return extra, jf.ErrResult("people[%d] must be an object with Name (and optional Type, Role).", i)
				}
				nameVal := strings.TrimSpace(jf.GetString(pm, "Name"))
				if nameVal == "" {
					nameVal = strings.TrimSpace(jf.GetString(pm, "name"))
				}
				if nameVal == "" {
					return extra, jf.ErrResult("people[%d] is missing a non-empty Name.", i)
				}
				typVal := strings.TrimSpace(jf.GetString(pm, "Type"))
				if typVal == "" {
					typVal = strings.TrimSpace(jf.GetString(pm, "type"))
				}
				roleVal := strings.TrimSpace(jf.GetString(pm, "Role"))
				if roleVal == "" {
					roleVal = strings.TrimSpace(jf.GetString(pm, "role"))
				}
				credits = append(credits, jf.MetadataPersonCredit{
					Name: nameVal,
					Type: typVal,
					Role: roleVal,
				})
			}
			extra.People = credits
		case "artists":
			arr, errRes := asStringSlice(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.Artists = arr
		case "albumartists":
			arr, errRes := asStringSlice(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.AlbumArtists = arr
		case "premieredate":
			s, errRes := asString(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.PremiereDate = s
		case "enddate":
			s, errRes := asString(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.EndDate = s
		case "criticrating":
			fp, errRes := asFloatPtr(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.CriticRating = fp
		case "customrating":
			s, errRes := asString(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.CustomRating = s
		case "indexnumber":
			ip, errRes := asIntPtr(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.IndexNumber = ip
		case "parentindexnumber":
			ip, errRes := asIntPtr(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.ParentIndexNumber = ip
		case "airsbeforeseasonnumber":
			ip, errRes := asIntPtr(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.AirsBeforeSeasonNumber = ip
		case "airsafterseasonnumber":
			ip, errRes := asIntPtr(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.AirsAfterSeasonNumber = ip
		case "airsbeforeepisodenumber":
			ip, errRes := asIntPtr(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.AirsBeforeEpisodeNumber = ip
		case "video3dformat":
			s, errRes := asString(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.Video3DFormat = s
		case "preferredmetadatalanguage":
			s, errRes := asString(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.PreferredMetadataLanguage = s
		case "preferredmetadatacountrycode":
			s, errRes := asString(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.PreferredMetadataCountryCode = s
		case "addtags":
			arr, errRes := asStringSlice(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.AddTags = arr
		case "removetags":
			arr, errRes := asStringSlice(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.RemoveTags = arr
		case "addgenres":
			arr, errRes := asStringSlice(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.AddGenres = arr
		case "removegenres":
			arr, errRes := asStringSlice(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.RemoveGenres = arr
		case "addstudios":
			arr, errRes := asStringSlice(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.AddStudios = arr
		case "removestudios":
			arr, errRes := asStringSlice(rawKey, val)
			if errRes != nil {
				return extra, errRes
			}
			extra.RemoveStudios = arr
		default:
			return extra, jf.ErrResult("Unsupported key %q in fields (supported keys: add_tags, remove_tags, add_genres, remove_genres, add_studios, remove_studios, original_title, tagline, premiere_date, end_date, critic_rating, custom_rating, people, artists, album_artists, index_number, parent_index_number, airs_before_season_number, airs_after_season_number, airs_before_episode_number, video_3d_format, preferred_metadata_language, preferred_metadata_country_code; pass common fields such as name, overview, genres, tags, studios, production_year, community_rating, official_rating, sort_name, display_order, lock_data, locked_fields, or provider_ids at top level).", rawKey)
		}
	}
	return extra, nil
}

// validateMetadataEditFields trims string inputs and validates scalar/enum
// bounds for update and batch_update before calling Jellyfin or showing a gate.
func validateMetadataEditFields(args *jf.MetadataInput) (jf.MetadataExtraFields, *mcp.CallToolResult) {
	extra, errRes := decodeExtraMetadataFields(args.Fields)
	if errRes != nil {
		return extra, errRes
	}
	if args.Name != "" {
		trimmed := strings.TrimSpace(args.Name)
		if trimmed == "" {
			return extra, jf.ErrResult("name cannot be blank or whitespace-only (item titles cannot be cleared).")
		}
		args.Name = trimmed
	}
	extra.OriginalTitle = strings.TrimSpace(extra.OriginalTitle)
	args.SortName = strings.TrimSpace(args.SortName)
	extra.Tagline = strings.TrimSpace(extra.Tagline)
	args.OfficialRating = strings.TrimSpace(args.OfficialRating)
	extra.CustomRating = strings.TrimSpace(extra.CustomRating)
	args.DisplayOrder = strings.TrimSpace(args.DisplayOrder)
	extra.PreferredMetadataLanguage = strings.TrimSpace(extra.PreferredMetadataLanguage)
	extra.PreferredMetadataCountryCode = strings.TrimSpace(extra.PreferredMetadataCountryCode)

	cleanDeltaSlice := func(fieldName string, vals []string) ([]string, *mcp.CallToolResult) {
		if vals == nil {
			return nil, nil
		}
		out := make([]string, 0, len(vals))
		for _, v := range vals {
			trimmed := strings.TrimSpace(v)
			if trimmed == "" {
				return nil, jf.ErrResult("fields.%s cannot contain blank or whitespace-only entries; nothing changed.", fieldName)
			}
			if !slices.ContainsFunc(out, func(existing string) bool { return strings.EqualFold(existing, trimmed) }) {
				out = append(out, trimmed)
			}
		}
		return out, nil
	}
	if extra.AddGenres, errRes = cleanDeltaSlice("add_genres", extra.AddGenres); errRes != nil {
		return extra, errRes
	}
	if extra.RemoveGenres, errRes = cleanDeltaSlice("remove_genres", extra.RemoveGenres); errRes != nil {
		return extra, errRes
	}
	if extra.AddTags, errRes = cleanDeltaSlice("add_tags", extra.AddTags); errRes != nil {
		return extra, errRes
	}
	if extra.RemoveTags, errRes = cleanDeltaSlice("remove_tags", extra.RemoveTags); errRes != nil {
		return extra, errRes
	}
	if extra.AddStudios, errRes = cleanDeltaSlice("add_studios", extra.AddStudios); errRes != nil {
		return extra, errRes
	}
	if extra.RemoveStudios, errRes = cleanDeltaSlice("remove_studios", extra.RemoveStudios); errRes != nil {
		return extra, errRes
	}
	if args.Genres != nil && (len(extra.AddGenres) > 0 || len(extra.RemoveGenres) > 0) {
		return extra, jf.ErrResult("Conflicting genre parameters: pass either top-level genres (full replacement) or fields.add_genres/remove_genres (per-item delta), not both; nothing changed.")
	}
	if args.Tags != nil && (len(extra.AddTags) > 0 || len(extra.RemoveTags) > 0) {
		return extra, jf.ErrResult("Conflicting tag parameters: pass either top-level tags (full replacement) or fields.add_tags/remove_tags (per-item delta), not both; nothing changed.")
	}
	if args.Studios != nil && (len(extra.AddStudios) > 0 || len(extra.RemoveStudios) > 0) {
		return extra, jf.ErrResult("Conflicting studio parameters: pass either top-level studios (full replacement) or fields.add_studios/remove_studios (per-item delta), not both; nothing changed.")
	}

	if args.Year != nil && *args.Year <= 0 {
		return extra, jf.ErrResult("production_year must be a positive year, got %d (production_year cannot be cleared to null or 0).", *args.Year)
	}
	if args.CommunityRating != nil && (*args.CommunityRating < 0 || *args.CommunityRating > 10) {
		return extra, jf.ErrResult("community_rating must be between 0 and 10, got %g.", *args.CommunityRating)
	}
	if extra.CriticRating != nil && (*extra.CriticRating < 0 || *extra.CriticRating > 100) {
		return extra, jf.ErrResult("critic_rating must be between 0 and 100, got %g.", *extra.CriticRating)
	}
	if pd, errRes := parseDateField("premiere_date", extra.PremiereDate); errRes != nil {
		return extra, errRes
	} else {
		extra.PremiereDate = pd
	}
	if ed, errRes := parseDateField("end_date", extra.EndDate); errRes != nil {
		return extra, errRes
	} else {
		extra.EndDate = ed
	}
	for _, intCheck := range []struct {
		name string
		val  *int
	}{
		{"index_number", extra.IndexNumber},
		{"parent_index_number", extra.ParentIndexNumber},
		{"airs_before_season_number", extra.AirsBeforeSeasonNumber},
		{"airs_after_season_number", extra.AirsAfterSeasonNumber},
		{"airs_before_episode_number", extra.AirsBeforeEpisodeNumber},
	} {
		if intCheck.val != nil && *intCheck.val < 0 {
			return extra, jf.ErrResult("%s must be 0 or greater, got %d.", intCheck.name, *intCheck.val)
		}
	}
	if v3d := strings.TrimSpace(extra.Video3DFormat); v3d != "" {
		matched := ""
		for _, valid := range video3DFormats {
			if strings.EqualFold(v3d, valid) {
				matched = valid
				break
			}
		}
		if matched == "" {
			return extra, jf.ErrResult("video_3d_format %q is not valid (valid values: %s).", extra.Video3DFormat, strings.Join(video3DFormats, ", "))
		}
		extra.Video3DFormat = matched
	} else {
		extra.Video3DFormat = ""
	}
	if args.LockedFields != nil {
		normalized := make([]string, 0, len(args.LockedFields))
		for _, rawField := range args.LockedFields {
			trimmed := strings.TrimSpace(rawField)
			matched := ""
			for _, valid := range metadataFieldNames {
				if strings.EqualFold(trimmed, valid) {
					matched = valid
					break
				}
			}
			if matched == "" {
				return extra, jf.ErrResult("locked_fields value %q is not a valid Jellyfin MetadataField (valid values: %s; fields such as ProductionYear or CommunityRating cannot be locked individually, so pass lock_data=true to freeze all metadata on the item).", rawField, strings.Join(metadataFieldNames, ", "))
			}
			if !slices.Contains(normalized, matched) {
				normalized = append(normalized, matched)
			}
		}
		args.LockedFields = normalized
	}
	if len(args.ProviderIDs) > 0 {
		canon := make(map[string]string, len(args.ProviderIDs))
		for k, v := range args.ProviderIDs {
			ck := providerIDKey(k)
			if ck == "" {
				return extra, jf.ErrResult("provider_ids cannot contain a blank key.")
			}
			canon[ck] = strings.TrimSpace(v)
		}
		args.ProviderIDs = canon
	}
	return extra, nil
}

// fetchMetadataTargetItem reads /Items/{id} once so update can derive the
// display name and current field values for dry-run or confirmation warnings
// and reuse the full item map on confirmed writes without a second GET.
func fetchMetadataTargetItem(ctx context.Context, client jf.Client, itemID, userID string) (map[string]any, string, *mcp.CallToolResult) {
	var item map[string]any
	params := url.Values{}
	if userID != "" {
		params.Set("UserId", userID)
	}
	if err := client.Get(ctx, "/Items/"+jf.SanitizeID(itemID), params, &item); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return nil, "", jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found: %v", itemID, err)
		}
		return nil, "", jf.ErrResult("Jellyfin API error: %v", err)
	}
	if item == nil {
		item = map[string]any{}
	}
	name := jf.GetString(item, "Name")
	if name == "" {
		name = itemID
	}
	return item, name, nil
}

func formatProviderIDChange(pids map[string]string) string {
	if len(pids) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(pids))
	for k := range pids {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if pids[k] == "" {
			parts = append(parts, fmt.Sprintf("%s=<remove>", k))
		} else {
			parts = append(parts, fmt.Sprintf("%s=%q", k, pids[k]))
		}
	}
	return "{" + strings.Join(parts, ", ") + "}"
}

func formatPeopleCountSummary(people []jf.MetadataPersonCredit) string {
	if len(people) == 0 {
		return "[]"
	}
	names := make([]string, 0, len(people))
	for _, p := range people {
		if n := strings.TrimSpace(p.Name); n != "" {
			names = append(names, fmt.Sprintf("%q", n))
		}
	}
	if len(names) > 4 {
		return fmt.Sprintf("[%s, +%d more]", strings.Join(names[:4], ", "), len(names)-4)
	}
	return "[" + strings.Join(names, ", ") + "]"
}

func extractObjectNames(raw any) []string {
	slice := jf.ToSlice(raw)
	out := make([]string, 0, len(slice))
	for _, elem := range slice {
		if s, ok := elem.(string); ok {
			out = append(out, s)
			continue
		}
		if m := jf.ToMap(elem); m != nil {
			if n := jf.GetString(m, "Name"); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// metadataChangeSummary formats the fields and values a metadata update or
// batch_update writes, keeping field names in their input spelling.
func metadataChangeSummary(args jf.MetadataInput, extra jf.MetadataExtraFields) []string {
	return formatMetadataFieldDiffs(nil, args, extra)
}

// formatMetadataFieldDiffs formats field=newVal and appends (was oldVal) when
// current holds the item's pre-edit DTO.
func formatMetadataFieldDiffs(current map[string]any, args jf.MetadataInput, extra jf.MetadataExtraFields) []string {
	hasCurrent := len(current) > 0
	withWas := func(base, oldFormatted string) string {
		if !hasCurrent {
			return base
		}
		return fmt.Sprintf("%s (was %s)", base, oldFormatted)
	}
	trunc := func(s string) string {
		if len([]rune(s)) > 60 {
			return jf.Truncate(s, 60) + "..."
		}
		return s
	}
	oldStr := func(key string) string {
		v := jf.GetString(current, key)
		if v == "" {
			return "unset"
		}
		return fmt.Sprintf("%q", trunc(v))
	}
	oldInt := func(key string) string {
		if p := jf.GetIntPtr(current, key); p != nil {
			return strconv.Itoa(*p)
		}
		return "unset"
	}
	oldFloat := func(key string) string {
		if _, ok := current[key]; ok && current[key] != nil {
			return fmt.Sprintf("%g", jf.GetFloat(current, key))
		}
		return "unset"
	}

	var fields []string
	if name := strings.TrimSpace(args.Name); name != "" {
		fields = append(fields, withWas(fmt.Sprintf("name=%q", name), oldStr("Name")))
	}
	if extra.OriginalTitle != "" {
		fields = append(fields, withWas(fmt.Sprintf("original_title=%q", extra.OriginalTitle), oldStr("OriginalTitle")))
	}
	if args.Overview != "" {
		fields = append(fields, withWas(fmt.Sprintf("overview=%q", trunc(args.Overview)), oldStr("Overview")))
	}
	if extra.Tagline != "" {
		oldTL := "[]"
		if tls := jf.ToStringSlice(current["Taglines"]); len(tls) > 0 {
			oldTL = fmt.Sprintf("%q", trunc(tls[0]))
		}
		fields = append(fields, withWas(fmt.Sprintf("tagline=%q", trunc(extra.Tagline)), oldTL))
	}
	formatDeltaClause := func(add, remove []string) string {
		var parts []string
		if len(add) > 0 {
			parts = append(parts, "+"+formatStringSlice(add))
		}
		if len(remove) > 0 {
			parts = append(parts, "-"+formatStringSlice(remove))
		}
		return strings.Join(parts, ", ")
	}
	if args.Genres != nil {
		fields = append(fields, withWas(fmt.Sprintf("genres=%s", formatStringSlice(args.Genres)), formatStringSlice(jf.ToStringSlice(current["Genres"]))))
	} else if len(extra.AddGenres) > 0 || len(extra.RemoveGenres) > 0 {
		delta := formatDeltaClause(extra.AddGenres, extra.RemoveGenres)
		if hasCurrent {
			oldGenres := jf.ToStringSlice(current["Genres"])
			merged := jf.MergeMetadataStringList(oldGenres, extra.AddGenres, extra.RemoveGenres)
			fields = append(fields, fmt.Sprintf("genres=%s (was %s; %s)", formatStringSlice(merged), formatStringSlice(oldGenres), delta))
		} else {
			fields = append(fields, fmt.Sprintf("genres (%s)", delta))
		}
	}
	if args.Tags != nil {
		fields = append(fields, withWas(fmt.Sprintf("tags=%s", formatStringSlice(args.Tags)), formatStringSlice(jf.ToStringSlice(current["Tags"]))))
	} else if len(extra.AddTags) > 0 || len(extra.RemoveTags) > 0 {
		delta := formatDeltaClause(extra.AddTags, extra.RemoveTags)
		if hasCurrent {
			oldTags := jf.ToStringSlice(current["Tags"])
			merged := jf.MergeMetadataStringList(oldTags, extra.AddTags, extra.RemoveTags)
			fields = append(fields, fmt.Sprintf("tags=%s (was %s; %s)", formatStringSlice(merged), formatStringSlice(oldTags), delta))
		} else {
			fields = append(fields, fmt.Sprintf("tags (%s)", delta))
		}
	}
	if args.Studios != nil {
		fields = append(fields, withWas(fmt.Sprintf("studios=%s", formatStringSlice(args.Studios)), formatStringSlice(extractObjectNames(current["Studios"]))))
	} else if len(extra.AddStudios) > 0 || len(extra.RemoveStudios) > 0 {
		delta := formatDeltaClause(extra.AddStudios, extra.RemoveStudios)
		if hasCurrent {
			oldStudios := extractObjectNames(current["Studios"])
			merged := jf.MergeMetadataStringList(oldStudios, extra.AddStudios, extra.RemoveStudios)
			fields = append(fields, fmt.Sprintf("studios=%s (was %s; %s)", formatStringSlice(merged), formatStringSlice(oldStudios), delta))
		} else {
			fields = append(fields, fmt.Sprintf("studios (%s)", delta))
		}
	}
	if extra.People != nil {
		fields = append(fields, withWas(fmt.Sprintf("people=%s", formatPeopleCountSummary(extra.People)), formatStringSlice(extractObjectNames(current["People"]))))
	}
	if extra.Artists != nil {
		fields = append(fields, withWas(fmt.Sprintf("artists=%s", formatStringSlice(extra.Artists)), formatStringSlice(jf.ToStringSlice(current["Artists"]))))
	}
	if extra.AlbumArtists != nil {
		fields = append(fields, withWas(fmt.Sprintf("album_artists=%s", formatStringSlice(extra.AlbumArtists)), formatStringSlice(extractObjectNames(current["AlbumArtists"]))))
	}
	if args.Year != nil {
		fields = append(fields, withWas(fmt.Sprintf("production_year=%d", *args.Year), oldInt("ProductionYear")))
	}
	if extra.PremiereDate != "" {
		oldPD := "unset"
		if pd := jf.GetString(current, "PremiereDate"); pd != "" {
			oldPD = fmt.Sprintf("%q", jf.LocalDate(pd))
		}
		fields = append(fields, withWas(fmt.Sprintf("premiere_date=%q", extra.PremiereDate), oldPD))
	}
	if extra.EndDate != "" {
		oldED := "unset"
		if ed := jf.GetString(current, "EndDate"); ed != "" {
			oldED = fmt.Sprintf("%q", jf.LocalDate(ed))
		}
		fields = append(fields, withWas(fmt.Sprintf("end_date=%q", extra.EndDate), oldED))
	}
	if args.CommunityRating != nil {
		fields = append(fields, withWas(fmt.Sprintf("community_rating=%g", *args.CommunityRating), oldFloat("CommunityRating")))
	}
	if extra.CriticRating != nil {
		fields = append(fields, withWas(fmt.Sprintf("critic_rating=%g", *extra.CriticRating), oldFloat("CriticRating")))
	}
	if args.OfficialRating != "" {
		fields = append(fields, withWas(fmt.Sprintf("official_rating=%q", args.OfficialRating), oldStr("OfficialRating")))
	}
	if extra.CustomRating != "" {
		fields = append(fields, withWas(fmt.Sprintf("custom_rating=%q", extra.CustomRating), oldStr("CustomRating")))
	}
	if args.SortName != "" {
		fields = append(fields, withWas(fmt.Sprintf("sort_name=%q", args.SortName), oldStr("ForcedSortName")))
	}
	if args.DisplayOrder != "" {
		fields = append(fields, withWas(fmt.Sprintf("display_order=%q", args.DisplayOrder), oldStr("DisplayOrder")))
	}
	if extra.IndexNumber != nil {
		fields = append(fields, withWas(fmt.Sprintf("index_number=%d", *extra.IndexNumber), oldInt("IndexNumber")))
	}
	if extra.ParentIndexNumber != nil {
		fields = append(fields, withWas(fmt.Sprintf("parent_index_number=%d", *extra.ParentIndexNumber), oldInt("ParentIndexNumber")))
	}
	if extra.AirsBeforeSeasonNumber != nil {
		fields = append(fields, withWas(fmt.Sprintf("airs_before_season_number=%d", *extra.AirsBeforeSeasonNumber), oldInt("AirsBeforeSeasonNumber")))
	}
	if extra.AirsAfterSeasonNumber != nil {
		fields = append(fields, withWas(fmt.Sprintf("airs_after_season_number=%d", *extra.AirsAfterSeasonNumber), oldInt("AirsAfterSeasonNumber")))
	}
	if extra.AirsBeforeEpisodeNumber != nil {
		fields = append(fields, withWas(fmt.Sprintf("airs_before_episode_number=%d", *extra.AirsBeforeEpisodeNumber), oldInt("AirsBeforeEpisodeNumber")))
	}
	if extra.Video3DFormat != "" {
		fields = append(fields, withWas(fmt.Sprintf("video_3d_format=%q", extra.Video3DFormat), oldStr("Video3DFormat")))
	}
	if extra.PreferredMetadataLanguage != "" {
		fields = append(fields, withWas(fmt.Sprintf("preferred_metadata_language=%q", extra.PreferredMetadataLanguage), oldStr("PreferredMetadataLanguage")))
	}
	if extra.PreferredMetadataCountryCode != "" {
		fields = append(fields, withWas(fmt.Sprintf("preferred_metadata_country_code=%q", extra.PreferredMetadataCountryCode), oldStr("PreferredMetadataCountryCode")))
	}
	if args.LockData != nil {
		oldLock := strconv.FormatBool(jf.GetBool(current, "LockData"))
		fields = append(fields, withWas(fmt.Sprintf("lock_data=%t", *args.LockData), oldLock))
	}
	if args.LockedFields != nil {
		fields = append(fields, withWas(fmt.Sprintf("locked_fields=%s", formatStringSlice(args.LockedFields)), formatStringSlice(jf.ToStringSlice(current["LockedFields"]))))
	}
	if args.ProviderIDs != nil {
		oldPIDs := make(map[string]string)
		for k, v := range jf.ToMap(current["ProviderIds"]) {
			if s, ok := v.(string); ok && s != "" {
				oldPIDs[k] = s
			}
		}
		fields = append(fields, withWas(fmt.Sprintf("provider_ids=%s", formatProviderIDChange(args.ProviderIDs)), formatProviderIDChange(oldPIDs)))
	}
	return fields
}

func metadataListReplacementNote(args jf.MetadataInput, extra jf.MetadataExtraFields) string {
	var replaced, cleared []string
	classify := func(vals []string, label string) {
		if vals == nil {
			return
		}
		if len(vals) == 0 {
			cleared = append(cleared, label)
		} else {
			replaced = append(replaced, label)
		}
	}
	classify(args.Genres, "genres")
	classify(args.Tags, "tags")
	classify(args.Studios, "studios")
	classify(extra.Artists, "artists")
	classify(extra.AlbumArtists, "album_artists")
	classify(args.LockedFields, "locked_fields")
	if extra.People != nil {
		if len(extra.People) == 0 {
			cleared = append(cleared, "people")
		} else {
			replaced = append(replaced, "people")
		}
	}
	if args.ProviderIDs != nil && len(args.ProviderIDs) == 0 {
		cleared = append(cleared, "provider_ids")
	}
	var notes []string
	if len(replaced) > 0 {
		notes = append(notes, fmt.Sprintf(" Replacing %s overwrites existing values in %s.", strings.Join(replaced, ", "), plural(len(replaced), "that list", "those lists")))
	}
	if len(cleared) > 0 {
		notes = append(notes, fmt.Sprintf(" Clearing %s removes all existing values in %s.", strings.Join(cleared, ", "), plural(len(cleared), "that list", "those lists")))
	}
	return strings.Join(notes, "")
}

func allNameList(ids []string, names map[string]string) string {
	parts := make([]string, 0, len(ids))
	for _, id := range ids {
		if n := names[jf.NormalizeID(id)]; n != "" {
			parts = append(parts, fmt.Sprintf("'%s'", n))
		} else {
			parts = append(parts, fmt.Sprintf("'%s'", id))
		}
	}
	return strings.Join(parts, ", ")
}

func fetchBatchMetadataPreview(ctx context.Context, client jf.Client, ids []string, userID string) (map[string]string, map[string]map[string]any, *mcp.CallToolResult) {
	names := make(map[string]string, len(ids))
	byID := make(map[string]map[string]any, len(ids))
	params := url.Values{
		"Ids":    {jf.JoinIDs(ids)},
		"Fields": {"Overview,Genres,Tags,Studios,LockedFields,ProviderIds,People,Taglines,ProductionYear,PremiereDate,EndDate,CommunityRating,CriticRating,OfficialRating,CustomRating,ForcedSortName,OriginalTitle,DisplayOrder,LockData,Video3DFormat,PreferredMetadataLanguage,PreferredMetadataCountryCode"},
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var out struct {
		Items []map[string]any `json:"Items"`
	}
	if err := client.Get(ctx, "/Items", params, &out); err != nil {
		var apiErr *jf.APIError
		if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
			return nil, nil, jf.ErrResultWithHint(missingItemIDHint, "One or more item_ids were not found: %v", err)
		}
		return nil, nil, jf.ErrResult("Jellyfin API error: %v", err)
	}
	if out.Items == nil {
		return names, byID, nil
	}
	for _, it := range out.Items {
		norm := jf.NormalizeID(jf.GetString(it, "Id"))
		if norm == "" {
			continue
		}
		byID[norm] = it
		names[norm] = jf.GetString(it, "Name")
	}
	for _, id := range ids {
		norm := jf.NormalizeID(id)
		if _, ok := byID[norm]; !ok {
			return nil, nil, jf.ErrResultWithHint(missingItemIDHint, "Item %q was not found.", id)
		}
	}
	return names, byID, nil
}

func projectExternalIDInfos(rawIDs []map[string]any) []map[string]any {
	nameCounts := make(map[string]int, len(rawIDs))
	for _, r := range rawIDs {
		nameCounts[jf.GetString(r, "Name")]++
	}
	providers := make([]map[string]any, 0, len(rawIDs))
	for _, r := range rawIDs {
		name := jf.GetString(r, "Name")
		typ := strings.TrimSpace(jf.GetString(r, "Type"))
		if typ == "" {
			typ = "Any"
		}
		entry := map[string]any{
			"name": name,
			"key":  jf.GetString(r, "Key"),
			"type": typ,
		}
		if nameCounts[name] > 1 {
			entry["display_name"] = fmt.Sprintf("%s (%s)", name, typ)
		}
		if u := strings.TrimSpace(jf.GetString(r, "UrlFormatString")); u != "" {
			entry["url_format_string"] = u
		}
		providers = append(providers, entry)
	}
	return providers
}

func projectNameValuePairs(raw []any) []map[string]string {
	out := make([]map[string]string, 0, len(raw))
	for _, elem := range raw {
		m := jf.ToMap(elem)
		if m == nil {
			continue
		}
		name := jf.GetString(m, "Name")
		val := jf.GetString(m, "Value")
		if name == "" && val == "" {
			continue
		}
		out = append(out, map[string]string{"name": name, "value": val})
	}
	return out
}
