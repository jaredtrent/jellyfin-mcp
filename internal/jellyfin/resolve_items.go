package jellyfin

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
)

const excludedTitleItemTypes = "Folder,CollectionFolder,AggregateFolder,UserRootFolder,UserView,BoxSet,Playlist,Person,MusicArtist,Studio,Genre,Photo,PhotoAlbum"

// SplitTrailingYear splits a trailing " (YYYY)" release-year suffix from s,
// returning the trimmed base title and positive 4-digit year (or s, 0 when no
// trailing 4-digit parenthesized year is present).
func SplitTrailingYear(s string) (string, int) {
	if len(s) < 7 || s[len(s)-1] != ')' {
		return s, 0
	}
	open := strings.LastIndexByte(s, '(')
	if open <= 0 || len(s)-open != 6 || s[open-1] != ' ' {
		return s, 0
	}
	yr := 0
	for i := open + 1; i < len(s)-1; i++ {
		if s[i] < '0' || s[i] > '9' {
			return s, 0
		}
		yr = yr*10 + int(s[i]-'0')
	}
	if yr <= 0 {
		return s, 0
	}
	return strings.TrimSpace(s[:open]), yr
}

// StripTrailingYear removes a trailing " (YYYY)" release-year suffix when
// present so Jellyfin's SearchTerm matches the bare title while matchNamedItem
// still disambiguates against the full "Title (YYYY)" target.
func StripTrailingYear(s string) string {
	base, _ := SplitTrailingYear(s)
	return base
}

// ResolveSeriesID resolves a TV series name or ID to its Jellyfin ItemId.
// Standard 32-hex GUIDs return immediately without a network request.
func ResolveSeriesID(ctx context.Context, client Client, userID, raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || IsJellyfinID(trimmed) {
		return trimmed, nil
	}
	id, _, err := resolveSeriesByName(ctx, client, userID, trimmed)
	return id, err
}

// ResolveSeries resolves a TV series name or ID to its Jellyfin ItemId and raw
// item map, verifying that a GUID input exists and has Type == "Series".
func ResolveSeries(ctx context.Context, client Client, userID, raw string) (string, map[string]any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil, nil
	}
	const searchHint = "use jellyfin_search with type='Series' to find series"
	if IsJellyfinID(trimmed) {
		params := url.Values{}
		if userID != "" {
			params.Set("UserId", userID)
		}
		var item map[string]any
		if err := client.Get(ctx, "/Items/"+SanitizeID(trimmed), params, &item); err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && (apiErr.StatusCode == 400 || apiErr.StatusCode == 404) {
				return "", nil, fmt.Errorf("no TV series has ID '%s'; %s", trimmed, searchHint)
			}
			if shouldPropagateResolveErr(ctx, err) {
				return "", nil, err
			}
			return trimmed, nil, nil
		}
		if len(item) == 0 {
			return trimmed, nil, nil
		}
		typ := GetString(item, "Type")
		name := GetString(item, "Name")
		if typ != "" && !strings.EqualFold(typ, "Series") {
			if name != "" {
				return "", nil, fmt.Errorf("item '%s' (ID '%s') is a %s, not a TV series. jellyfin_tv_shows requires a Series name or ID; %s", name, trimmed, typ, searchHint)
			}
			return "", nil, fmt.Errorf("item '%s' is a %s, not a TV series. jellyfin_tv_shows requires a Series name or ID; %s", trimmed, typ, searchHint)
		}
		if gotID := GetString(item, "Id"); gotID != "" {
			return gotID, item, nil
		}
		return trimmed, item, nil
	}
	return resolveSeriesByName(ctx, client, userID, trimmed)
}

func resolveSeriesByName(ctx context.Context, client Client, userID, trimmed string) (string, map[string]any, error) {
	searchTerm := StripTrailingYear(trimmed)
	params := url.Values{
		"IncludeItemTypes": {"Series"},
		"Recursive":        {"true"},
		"SearchTerm":       {searchTerm},
		"Limit":            {"100"},
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil {
		if shouldPropagateResolveErr(ctx, err, 400, 404) {
			return "", nil, err
		}
		return trimmed, nil, nil
	}
	if resp == nil || resp["Items"] == nil {
		return trimmed, nil, nil
	}
	items := ToSlice(resp["Items"])
	if len(items) == 0 {
		// Fall back to listing series without SearchTerm so punctuation-heavy
		// titles still match and non-existent names report available series.
		fallbackParams := url.Values{
			"IncludeItemTypes": {"Series"},
			"Recursive":        {"true"},
			"Limit":            {"200"},
		}
		if userID != "" {
			fallbackParams.Set("UserId", userID)
		}
		var fallback map[string]any
		err := client.Get(ctx, "/Items", fallbackParams, &fallback)
		if shouldPropagateResolveErr(ctx, err, 400, 404) {
			return "", nil, err
		}
		if err == nil && fallback != nil && fallback["Items"] != nil {
			items = fetchPagedTypedItems(ctx, client, fallbackParams, fallback)
		}
	}
	id, err := matchNamedItem(trimmed, items, "series", "series", "use jellyfin_search with type=Series to find series IDs")
	if err != nil {
		return "", nil, err
	}
	normID := NormalizeID(id)
	for _, raw := range items {
		m := ToMap(raw)
		if NormalizeID(GetString(m, "Id")) == normID {
			return id, m, nil
		}
	}
	return id, nil, nil
}

// ResolvePlaylistID resolves a playlist name or ID to its Jellyfin ItemId,
// verifying GUID inputs against GET /Items/{id}.
func ResolvePlaylistID(ctx context.Context, client Client, userID, raw string) (string, error) {
	id, _, err := ResolvePlaylist(ctx, client, userID, raw)
	return id, err
}

// ResolvePlaylist resolves a playlist name or ID to its Jellyfin ItemId and
// display name, verifying that a 32-hex or dashed UUID input exists and has
// Type == "Playlist".
func ResolvePlaylist(ctx context.Context, client Client, userID, raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	const listHint = "use jellyfin_playlists action='list' to find playlists"
	if IsJellyfinID(trimmed) {
		params := url.Values{}
		if userID != "" {
			params.Set("UserId", userID)
		}
		var item map[string]any
		if err := client.Get(ctx, "/Items/"+SanitizeID(trimmed), params, &item); err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && (apiErr.StatusCode == 400 || apiErr.StatusCode == 404) {
				return "", "", fmt.Errorf("no playlist has ID '%s'; %s", trimmed, listHint)
			}
			if shouldPropagateResolveErr(ctx, err) {
				return "", "", err
			}
			return trimmed, "", nil
		}
		typ := GetString(item, "Type")
		name := GetString(item, "Name")
		if typ != "" && !strings.EqualFold(typ, "Playlist") {
			if name != "" {
				return "", "", fmt.Errorf("item '%s' (ID '%s') is a %s, not a playlist. jellyfin_playlists operates only on playlists; %s", name, trimmed, typ, listHint)
			}
			return "", "", fmt.Errorf("item '%s' is a %s, not a playlist. jellyfin_playlists operates only on playlists; %s", trimmed, typ, listHint)
		}
		if gotID := GetString(item, "Id"); gotID != "" {
			return gotID, name, nil
		}
		return trimmed, name, nil
	}
	return resolvePlaylistByName(ctx, client, userID, trimmed, listHint)
}

func resolvePlaylistByName(ctx context.Context, client Client, userID, trimmed, listHint string) (string, string, error) {
	params := url.Values{
		"IncludeItemTypes": {"Playlist"},
		"Recursive":        {"true"},
		"Limit":            {"200"},
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil {
		if shouldPropagateResolveErr(ctx, err) {
			return "", "", fmt.Errorf("playlist lookup failed for '%s': %w", trimmed, err)
		}
		return trimmed, "", nil
	}
	if resp == nil || resp["Items"] == nil {
		if resp != nil {
			typ := GetString(resp, "Type")
			name := GetString(resp, "Name")
			if typ != "" && !strings.EqualFold(typ, "Playlist") {
				if name != "" {
					return "", "", fmt.Errorf("item '%s' (ID '%s') is a %s, not a playlist; %s", name, trimmed, typ, listHint)
				}
				return "", "", fmt.Errorf("item '%s' is a %s, not a playlist; %s", trimmed, typ, listHint)
			}
			return trimmed, name, nil
		}
		return trimmed, "", nil
	}
	items := fetchPagedTypedItems(ctx, client, params, resp)
	id, name, matchErr := matchNamedItemWithName(trimmed, items, "playlist", "playlists", listHint)
	if matchErr == nil || !strings.HasPrefix(matchErr.Error(), "no playlist matches ") {
		return id, name, matchErr
	}
	return "", "", enrichPlaylistMissWithUserScope(ctx, client, userID, trimmed, items, listHint)
}

func enrichPlaylistMissWithUserScope(ctx context.Context, client Client, userID, target string, visibleItems []any, listHint string) error {
	var users []map[string]any
	usersErr := client.Get(ctx, "/Users", nil, &users)
	searchedLabel := strings.TrimSpace(CallerUserName(client, userID))
	if usersErr == nil && len(users) > 0 {
		normUID := NormalizeID(userID)
		for _, u := range users {
			if NormalizeID(GetString(u, "Id")) == normUID {
				if uName := strings.TrimSpace(GetString(u, "Name")); uName != "" {
					searchedLabel = uName
				}
				break
			}
		}
		// Check whether another household user owns or can see a playlist matching target.
		for _, u := range users {
			otherID := strings.TrimSpace(GetString(u, "Id"))
			otherName := strings.TrimSpace(GetString(u, "Name"))
			if otherID == "" || NormalizeID(otherID) == normUID || GetBool(ToMap(u["Policy"]), "IsDisabled") {
				continue
			}
			var otherResp map[string]any
			otherParams := url.Values{
				"UserId":           {otherID},
				"IncludeItemTypes": {"Playlist"},
				"Recursive":        {"true"},
				"Limit":            {"200"},
			}
			if err := client.Get(ctx, "/Items", otherParams, &otherResp); err != nil || otherResp == nil || otherResp["Items"] == nil {
				continue
			}
			otherItems := fetchPagedTypedItems(ctx, client, otherParams, otherResp)
			if matchID, matchName, err := matchNamedItemWithName(target, otherItems, "playlist", "playlists", listHint); err == nil && matchID != "" {
				uScope := ""
				if searchedLabel != "" {
					uScope = fmt.Sprintf(" visible to user '%s'", searchedLabel)
				}
				ownerLabel := otherName
				if ownerLabel == "" {
					ownerLabel = otherID
				}
				return fmt.Errorf("no playlist matches '%s'%s (playlist '%s' (id=%s) is visible under user '%s'; pass user_id='%s' on list or get to inspect it)", target, uScope, matchName, matchID, ownerLabel, ownerLabel)
			}
		}
	}

	var available []string
	for _, raw := range visibleItems {
		if n := strings.TrimSpace(GetString(ToMap(raw), "Name")); n != "" {
			available = append(available, n)
		}
	}
	scopeClause := " in the connected user's visible playlists"
	if searchedLabel != "" {
		scopeClause = fmt.Sprintf(" visible to user '%s'", searchedLabel)
	}
	const userScopeHint = "private playlists owned by other users are not shown unless user_id is set on list or get"
	if len(available) > 0 {
		return fmt.Errorf("no playlist matches '%s'%s (available playlists: %s; %s); %s", target, scopeClause, formatAvailableNames(available), userScopeHint, listHint)
	}
	return fmt.Errorf("no playlist matches '%s'%s (%s); %s", target, scopeClause, userScopeHint, listHint)
}

// ResolveCollectionID resolves a BoxSet collection name or ID to its Jellyfin
// ItemId, verifying GUID inputs against GET /Items/{id}.
func ResolveCollectionID(ctx context.Context, client Client, userID, raw string) (string, error) {
	id, _, err := ResolveCollection(ctx, client, userID, raw)
	return id, err
}

// ResolveCollection resolves a BoxSet collection name or ID to its Jellyfin
// ItemId and display name, verifying that a 32-hex or dashed UUID input exists
// and has Type == "BoxSet".
func ResolveCollection(ctx context.Context, client Client, userID, raw string) (string, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	const browseHint = "pass an existing BoxSet collection name or ID, or create one with jellyfin_collections action='create'"
	if IsJellyfinID(trimmed) {
		params := url.Values{}
		if userID != "" {
			params.Set("UserId", userID)
		}
		var item map[string]any
		if err := client.Get(ctx, "/Items/"+SanitizeID(trimmed), params, &item); err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) && (apiErr.StatusCode == 400 || apiErr.StatusCode == 404) {
				return "", "", fmt.Errorf("no collection has ID '%s'; %s", trimmed, browseHint)
			}
			if shouldPropagateResolveErr(ctx, err) {
				return "", "", err
			}
			return trimmed, "", nil
		}
		if len(item) == 0 {
			return trimmed, "", nil
		}
		typ := GetString(item, "Type")
		name := GetString(item, "Name")
		if typ != "" && !strings.EqualFold(typ, "BoxSet") {
			if name != "" {
				return "", "", fmt.Errorf("item '%s' (ID '%s') is a %s, not a BoxSet collection. jellyfin_collections operates only on BoxSet collections; %s", name, trimmed, typ, browseHint)
			}
			return "", "", fmt.Errorf("item '%s' is a %s, not a BoxSet collection. jellyfin_collections operates only on BoxSet collections; %s", trimmed, typ, browseHint)
		}
		if gotID := GetString(item, "Id"); gotID != "" {
			return gotID, name, nil
		}
		return trimmed, name, nil
	}
	return resolveTypedItem(ctx, client, userID, trimmed, "BoxSet", "collection", "collections", browseHint)
}

// ResolveItemByTitle resolves a human-readable media item title (optionally
// suffixed with " (YYYY)") to its Jellyfin ItemId via /Items SearchTerm.
func ResolveItemByTitle(ctx context.Context, client Client, userID, raw string) (string, error) {
	return ResolveItemByTitleTyped(ctx, client, userID, raw, "")
}

// ResolveItemByTitleTyped resolves a human-readable media item title
// (optionally suffixed with " (YYYY)") to its Jellyfin ItemId via /Items
// SearchTerm, optionally narrowing to itemType (for example "Movie" or "Series").
func ResolveItemByTitleTyped(ctx context.Context, client Client, userID, raw, itemType string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || IsJellyfinID(trimmed) {
		return trimmed, nil
	}
	wantType := strings.TrimSpace(itemType)
	params := url.Values{
		"Recursive":  {"true"},
		"SearchTerm": {StripTrailingYear(trimmed)},
		"Limit":      {"100"},
	}
	if wantType != "" {
		params.Set("IncludeItemTypes", wantType)
	} else {
		params.Set("ExcludeItemTypes", excludedTitleItemTypes)
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil {
		return "", err
	}
	var filtered []any
	for _, elem := range ToSlice(resp["Items"]) {
		m := ToMap(elem)
		typ := GetString(m, "Type")
		if wantType != "" {
			if typ != "" && !strings.EqualFold(typ, wantType) {
				continue
			}
		} else {
			switch typ {
			case "Folder", "CollectionFolder", "AggregateFolder", "UserRootFolder", "UserView",
				"BoxSet", "Playlist", "Person", "MusicArtist", "Studio", "Genre", "Photo", "PhotoAlbum":
				continue
			}
		}
		filtered = append(filtered, elem)
	}
	hint := "use jellyfin_search (if find-media is enabled) to find the exact item_id"
	return matchNamedItem(trimmed, filtered, "item", "items", hint)
}

func resolveTypedItem(ctx context.Context, client Client, userID, trimmed, itemType, singular, pluralWord, hint string) (string, string, error) {
	params := url.Values{
		"IncludeItemTypes": {itemType},
		"Recursive":        {"true"},
		"Limit":            {"200"},
	}
	if userID != "" {
		params.Set("UserId", userID)
	}
	var resp map[string]any
	if err := client.Get(ctx, "/Items", params, &resp); err != nil {
		if shouldPropagateResolveErr(ctx, err, 400, 404) {
			return "", "", err
		}
		return trimmed, "", nil
	}
	if resp == nil || resp["Items"] == nil {
		if resp != nil {
			typ := GetString(resp, "Type")
			name := GetString(resp, "Name")
			if typ != "" && !strings.EqualFold(typ, itemType) {
				if name != "" {
					return "", "", fmt.Errorf("item '%s' (ID '%s') is a %s, not a %s; %s", name, trimmed, typ, singular, hint)
				}
				return "", "", fmt.Errorf("item '%s' is a %s, not a %s; %s", trimmed, typ, singular, hint)
			}
			return trimmed, name, nil
		}
		return trimmed, "", nil
	}
	items := fetchPagedTypedItems(ctx, client, params, resp)
	return matchNamedItemWithName(trimmed, items, singular, pluralWord, hint)
}

func fetchPagedTypedItems(ctx context.Context, client Client, params url.Values, firstResp map[string]any) []any {
	items := ToSlice(firstResp["Items"])
	if total := GetInt(firstResp, "TotalRecordCount"); total > len(items) && len(items) > 0 {
		for len(items) < total && len(items) < DefaultMaxItems {
			params.Set("StartIndex", fmt.Sprintf("%d", len(items)))
			var page map[string]any
			if err := client.Get(ctx, "/Items", params, &page); err != nil || page == nil {
				break
			}
			more := ToSlice(page["Items"])
			if len(more) == 0 {
				break
			}
			items = append(items, more...)
		}
	}
	return items
}

func matchNamedItem(target string, rawItems []any, singular, pluralWord, hint string) (string, error) {
	id, _, err := matchNamedItemWithName(target, rawItems, singular, pluralWord, hint)
	return id, err
}

func matchNamedItemWithName(target string, rawItems []any, singular, pluralWord, hint string) (string, string, error) {
	normTarget := NormalizeID(target)
	for _, raw := range rawItems {
		m := ToMap(raw)
		id := GetString(m, "Id")
		if id != "" && (id == target || NormalizeID(id) == normTarget) {
			return id, GetString(m, "Name"), nil
		}
	}

	var exactIDs, exactNames, exactLabels []string
	var foldIDs, foldNames, foldLabels []string
	var yearExactIDs, yearExactNames, yearExactLabels []string
	var yearFoldIDs, yearFoldNames, yearFoldLabels []string
	var available []string
	for _, raw := range rawItems {
		m := ToMap(raw)
		id := GetString(m, "Id")
		name := GetString(m, "Name")
		if name == "" {
			continue
		}
		year := GetInt(m, "ProductionYear")
		availLabel := name
		if year > 0 {
			availLabel = fmt.Sprintf("%s (%d)", name, year)
		}
		typeDesc := ""
		if singular == "item" {
			typeDesc = GetString(m, "Type")
			if typeDesc == "Episode" {
				if series := GetString(m, "SeriesName"); series != "" {
					typeDesc = fmt.Sprintf("Episode of %s", series)
				}
			}
		}
		var disambigParts []string
		if typeDesc != "" {
			disambigParts = append(disambigParts, typeDesc)
		}
		if year > 0 {
			disambigParts = append(disambigParts, fmt.Sprintf("%d", year))
		}
		disambigParts = append(disambigParts, fmt.Sprintf("id=%s", id))
		disambigLabel := fmt.Sprintf("%s (%s)", name, strings.Join(disambigParts, ", "))
		if singular == "item" && id != "" {
			available = append(available, disambigLabel)
		} else {
			available = append(available, availLabel)
		}
		if id == "" {
			continue
		}
		if name == target {
			exactIDs = append(exactIDs, id)
			exactNames = append(exactNames, name)
			exactLabels = append(exactLabels, disambigLabel)
		}
		if strings.EqualFold(name, target) {
			foldIDs = append(foldIDs, id)
			foldNames = append(foldNames, name)
			foldLabels = append(foldLabels, disambigLabel)
		}
		if year > 0 {
			if availLabel == target {
				yearExactIDs = append(yearExactIDs, id)
				yearExactNames = append(yearExactNames, name)
				yearExactLabels = append(yearExactLabels, disambigLabel)
			}
			if strings.EqualFold(availLabel, target) {
				yearFoldIDs = append(yearFoldIDs, id)
				yearFoldNames = append(yearFoldNames, name)
				yearFoldLabels = append(yearFoldLabels, disambigLabel)
			}
		}
	}
	if len(exactIDs) == 1 {
		return exactIDs[0], exactNames[0], nil
	}
	if len(exactIDs) > 1 {
		return "", "", fmt.Errorf("multiple %s are named '%s' (%s); %s", pluralWord, target, strings.Join(exactLabels, ", "), hint)
	}
	if len(foldIDs) == 1 {
		return foldIDs[0], foldNames[0], nil
	}
	if len(foldIDs) > 1 {
		return "", "", fmt.Errorf("%s name '%s' matches multiple %s (%s); %s", singular, target, pluralWord, strings.Join(foldLabels, ", "), hint)
	}
	if len(yearExactIDs) == 1 {
		return yearExactIDs[0], yearExactNames[0], nil
	}
	if len(yearExactIDs) > 1 {
		return "", "", fmt.Errorf("multiple %s match '%s' (%s); %s", pluralWord, target, strings.Join(yearExactLabels, ", "), hint)
	}
	if len(yearFoldIDs) == 1 {
		return yearFoldIDs[0], yearFoldNames[0], nil
	}
	if len(yearFoldIDs) > 1 {
		return "", "", fmt.Errorf("%s name '%s' matches multiple %s (%s); %s", singular, target, pluralWord, strings.Join(yearFoldLabels, ", "), hint)
	}
	if len(available) > 0 {
		return "", "", fmt.Errorf("no %s matches '%s' (available %s: %s); %s", singular, target, pluralWord, formatAvailableNames(available), hint)
	}
	return "", "", fmt.Errorf("no %s matches '%s'; %s", singular, target, hint)
}
