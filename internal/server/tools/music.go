package tools

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

type musicListQuery struct {
	userID          string
	userLabel       string
	query           string
	rawParent       string
	genrePipe       string
	startIndex      int
	sortByCanon     string
	clientCountSort string
	sortOrderCanon  string
}

func registerMusicTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_music", AnnotReadOnly) {
		return
	}
	musicActions := MultiActionCatalogs["jellyfin_music"]
	musicSchema := jf.WithEnums[jf.MusicInput](map[string][]any{
		"action":     musicActions.AllEnum(),
		"sort_order": {"Ascending", "Descending"},
	})
	jf.WithPropBounds(musicSchema, "limit", jf.Ptr(1.0), jf.Ptr(float64(jf.MaxLimitCap)))
	jf.WithPropBounds(musicSchema, "start_index", jf.Ptr(0.0), nil)
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_music",
		Title:        "Music",
		InputSchema:  musicSchema,
		OutputSchema: jf.SchemaFor[jf.MusicOutput](),
		Description: "List music artists, album artists, or music genres (with song_count, album_count, and optional user_id, parent_id, genre, is_favorite, start_index, and sort_by), or build a temporary instant_mix track list from one seed ID (not saved as a playlist; mixes in similar artists and has no played or unplayed filter). " +
			"Check whether a music library exists before offering an instant_mix (instant_mix takes one seed ID per call; only an existing playlist ID blends multiple items, and read-only connections cannot create playlists or start playback). " +
			"Single-artist albums or tracks live in jellyfin_browse (pass artist with type='MusicAlbum' or type='Audio', plus is_played=false for unplayed tracks or sort_by='Random' for a shuffled track list without starting playback). " +
			"Related tools: jellyfin_recommendations action=similar for similar artists or albums, jellyfin_get_item for artist bios, jellyfin_playlists to save playlists when loaded, and jellyfin_playback_stats for play-count rankings when loaded.",
		Annotations: AnnotReadOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.MusicInput) (*mcp.CallToolResult, *jf.MusicOutput, error) {
		switch args.Action {
		case "artists", "album_artists", "genres", "instant_mix":
		default:
			return musicActions.InvalidActionErr(args.Action), nil, nil
		}
		if args.Limit < 0 {
			return jf.ErrResult("limit must be between 1 and %d (got %d).", jf.MaxLimitCap, args.Limit), nil, nil
		}
		startIndex := 0
		if args.StartIndex != nil {
			if *args.StartIndex < 0 {
				return jf.ErrResult("start_index must be 0 or greater (got %d).", *args.StartIndex), nil, nil
			}
			startIndex = *args.StartIndex
		}

		query := strings.TrimSpace(args.Query)
		seedID := strings.TrimSpace(args.ItemID)
		rawParent := strings.TrimSpace(args.ParentID)
		genrePipe := pipeList(args.Genre)
		if strings.TrimSpace(args.Genre) != "" && genrePipe == "" {
			return jf.ErrResult("genre has no values: %q", args.Genre), nil, nil
		}
		sortByCanon, clientCountSort, err := normalizeMusicSortBy(args.Action, args.SortBy)
		if err != nil {
			return jf.ErrResult("%v.", err), nil, nil
		}
		sortOrderCanon, ok := normalizeSortOrder(args.SortOrder)
		if !ok {
			return jf.ErrResult("invalid sort_order %q; valid values: Ascending, Descending.", args.SortOrder), nil, nil
		}

		if errRes := validateMusicActionParams(args, query, seedID, rawParent); errRes != nil {
			return errRes, nil, nil
		}

		userID, userLabel, uErr := resolveMusicUser(ctx, client, enabled, args.UserID)
		if uErr != nil {
			return uErr, nil, nil
		}

		mq := musicListQuery{
			userID:          userID,
			userLabel:       userLabel,
			query:           query,
			rawParent:       rawParent,
			genrePipe:       genrePipe,
			startIndex:      startIndex,
			sortByCanon:     sortByCanon,
			clientCountSort: clientCountSort,
			sortOrderCanon:  sortOrderCanon,
		}

		switch args.Action {
		case "artists":
			return handleMusicArtists(ctx, client, args, mq)
		case "album_artists":
			return handleMusicAlbumArtists(ctx, client, args, mq)
		case "genres":
			return handleMusicGenres(ctx, client, userID, userLabel, args, query, rawParent, startIndex, clientCountSort, sortOrderCanon)
		case "instant_mix":
			return handleMusicInstantMix(ctx, client, userID, userLabel, args, seedID)
		default:
			return musicActions.InvalidActionErr(args.Action), nil, nil
		}
	})
}

func validateMusicActionParams(args jf.MusicInput, query, seedID, rawParent string) *mcp.CallToolResult {
	if args.Action == "instant_mix" {
		if query != "" {
			if seedID == "" {
				return jf.ErrResult("query does not apply to instant_mix. Pass a 32-character seed item_id instead (look up artist IDs with action=artists and query=%q, music genre IDs with action=genres, or song, album, and playlist IDs with jellyfin_search).", query)
			}
			return jf.ErrResult("query does not apply to instant_mix (query filters artists, album_artists, and genres only); pass item_id without query.")
		}
		var stray []string
		if rawParent != "" {
			stray = append(stray, "parent_id")
		}
		if strings.TrimSpace(args.Genre) != "" {
			stray = append(stray, "genre")
		}
		if args.IsFavorite != nil {
			stray = append(stray, "is_favorite")
		}
		if strings.TrimSpace(args.SortBy) != "" || strings.TrimSpace(args.SortOrder) != "" {
			stray = append(stray, "sort_by/sort_order")
		}
		if args.StartIndex != nil {
			stray = append(stray, "start_index")
		}
		if len(stray) > 0 {
			return jf.ErrResult("Parameter(s) %s do not apply to action 'instant_mix'; omit them.", strings.Join(stray, ", "))
		}
		if seedID == "" {
			return jf.ErrResult("item_id is required for instant_mix (one 32-character seed ID per call). Pass an Audio track, MusicAlbum, MusicArtist (from action=artists), Playlist, or MusicGenre (from action=genres) ID, or search with jellyfin_search.")
		}
		return nil
	}
	if seedID != "" {
		return jf.ErrResult("item_id does not apply to action=%s (item_id is only for instant_mix; use query to filter %s by name).", args.Action, args.Action)
	}
	if args.Action == "genres" && strings.TrimSpace(args.Genre) != "" {
		return jf.ErrResult("genre does not apply to action='genres' (pass query=%q to filter music genres by name).", strings.TrimSpace(args.Genre))
	}
	return nil
}

func handleMusicArtists(ctx context.Context, client jf.Client, args jf.MusicInput, mq musicListQuery) (*mcp.CallToolResult, *jf.MusicOutput, error) {
	return handleMusicArtistCatalog(ctx, client, args, mq, "/Artists", "artists")
}

func handleMusicAlbumArtists(ctx context.Context, client jf.Client, args jf.MusicInput, mq musicListQuery) (*mcp.CallToolResult, *jf.MusicOutput, error) {
	return handleMusicArtistCatalog(ctx, client, args, mq, "/Artists/AlbumArtists", "album artists")
}

// GET /Artists and GET /Artists/AlbumArtists remain the active endpoints
// returning SongCount and AlbumCount on Jellyfin 10.11 and 12.
func handleMusicArtistCatalog(ctx context.Context, client jf.Client, args jf.MusicInput, mq musicListQuery, endpoint, noun string) (*mcp.CallToolResult, *jf.MusicOutput, error) {
	rawLimit := args.Limit
	maxItems := jf.ClampInt(rawLimit, 50, jf.MaxLimitCap)
	var parentID, libLabel string
	if mq.rawParent != "" {
		var pErr *mcp.CallToolResult
		parentID, libLabel, pErr = resolveMusicParentLibrary(ctx, client, mq.userID, mq.rawParent)
		if pErr != nil {
			return pErr, nil, nil
		}
	}
	params := url.Values{
		"UserId": {mq.userID},
		"Fields": {"Genres,ItemCounts"},
	}
	if mq.query != "" {
		params.Set("SearchTerm", mq.query)
	}
	if parentID != "" {
		params.Set("ParentId", parentID)
	}
	if mq.genrePipe != "" {
		params.Set("Genres", mq.genrePipe)
	}
	if args.IsFavorite != nil {
		params.Set("IsFavorite", strconv.FormatBool(*args.IsFavorite))
	}
	if mq.sortByCanon != "" && mq.clientCountSort == "" {
		params.Set("SortBy", mq.sortByCanon)
	}
	if mq.sortOrderCanon != "" && mq.clientCountSort == "" {
		params.Set("SortOrder", mq.sortOrderCanon)
	}

	var items []jf.MusicListItem
	var total int
	if mq.clientCountSort != "" {
		rawAll, allTotal, fErr := jf.FetchAllPages(ctx, client, endpoint, params, 2000)
		if fErr != nil {
			return jf.ErrResult("Jellyfin API error: %v", fErr), nil, nil
		}
		all := make([]jf.MusicListItem, 0, len(rawAll))
		for _, raw := range rawAll {
			if m := jf.ToMap(raw); m != nil {
				all = append(all, musicListItemFrom(m))
			}
		}
		sortMusicListItems(all, mq.clientCountSort, mq.sortOrderCanon)
		total = max(allTotal, len(all))
		if mq.startIndex < len(all) {
			end := min(len(all), mq.startIndex+maxItems)
			items = all[mq.startIndex:end]
		} else {
			items = []jf.MusicListItem{}
		}
	} else {
		rawPage, pageTotal, fErr := fetchPagedSlice(ctx, client, endpoint, params, mq.startIndex, maxItems)
		if fErr != nil {
			return jf.ErrResult("Jellyfin API error: %v", fErr), nil, nil
		}
		total = pageTotal
		items = make([]jf.MusicListItem, 0, len(rawPage))
		for _, raw := range rawPage {
			if m := jf.ToMap(raw); m != nil {
				items = append(items, musicListItemFrom(m))
			}
		}
	}
	if len(items) > 0 && total < mq.startIndex+len(items) {
		total = mq.startIndex + len(items)
	}
	shown := len(items)
	var nextStart *int
	if shown > 0 && mq.startIndex+shown < total {
		n := mq.startIndex + shown
		nextStart = &n
	}

	scopeQual := formatMusicScopeQualifiers(mq.userLabel, libLabel, mq.genrePipe, args.IsFavorite, mq.startIndex)
	var msg string
	var notes []string
	if shown == 0 {
		noMusic, presentLibs := inspectMusicLibraries(ctx, client, mq.userID)
		if noMusic {
			libSuffix := ""
			if len(presentLibs) > 0 {
				libSuffix = fmt.Sprintf("; libraries present: %s", strings.Join(presentLibs, ", "))
			}
			if mq.query != "" {
				msg = fmt.Sprintf("Found 0 %s matching substring %q%s (no music or music-video library is configured on this server%s)", noun, mq.query, scopeQual, libSuffix)
			} else {
				msg = fmt.Sprintf("Found 0 %s%s (no music or music-video library is configured on this server%s)", noun, scopeQual, libSuffix)
			}
		} else if mq.query != "" && mq.startIndex == 0 && mq.genrePipe == "" && args.IsFavorite == nil {
			near := suggestCloseArtistNames(ctx, client, endpoint, mq.userID, mq.query)
			if len(near) > 0 {
				msg = fmt.Sprintf("Found 0 %s matching substring %q%s (closest in library: %s; query is a case-insensitive substring match, not fuzzy, so report the possible spelling difference or try a shorter fragment)", noun, mq.query, scopeQual, strings.Join(near, ", "))
			} else {
				msg = fmt.Sprintf("Found 0 %s matching substring %q%s (query is a case-insensitive substring match, not fuzzy; try a shorter spelling fragment, call action=%s without query to list all %s, or check jellyfin_search)", noun, mq.query, scopeQual, args.Action, noun)
			}
		} else {
			msg = fmt.Sprintf("Found 0 %s%s", noun, scopeQual)
			if mq.query != "" {
				msg = fmt.Sprintf("Found 0 %s matching substring %q%s", noun, mq.query, scopeQual)
			}
		}
	} else {
		msg = fmt.Sprintf("Found %d %s", shown, noun)
		if mq.query != "" {
			msg += fmt.Sprintf(" matching %q", mq.query)
		}
		msg += scopeQual
		if mq.startIndex+shown < total {
			nextIdx := mq.startIndex + shown
			if maxItems < jf.MaxLimitCap {
				msg += fmt.Sprintf(" (of %d total; pass start_index=%d or raise limit up to %d for more)", total, nextIdx, jf.MaxLimitCap)
			} else {
				msg += fmt.Sprintf(" (of %d total; capped at max limit %d per page; pass start_index=%d for the next page)", total, jf.MaxLimitCap, nextIdx)
			}
		} else if mq.startIndex > 0 {
			msg += fmt.Sprintf(" (of %d total)", total)
		} else if rawLimit > jf.MaxLimitCap {
			msg += fmt.Sprintf(" (limit clamped from %d to max %d)", rawLimit, jf.MaxLimitCap)
		}
	}
	return nil, &jf.MusicOutput{
		Action:         args.Action,
		ActionScope:    msg,
		User:           mq.userLabel,
		Library:        libLabel,
		TotalCount:     &total,
		Shown:          &shown,
		NextStartIndex: nextStart,
		Artists:        &items,
		Notes:          notes,
	}, nil
}

func handleMusicInstantMix(ctx context.Context, client jf.Client, userID, userLabel string, args jf.MusicInput, seedID string) (*mcp.CallToolResult, *jf.MusicOutput, error) {
	rawLimit := args.Limit
	limit := jf.ClampInt(rawLimit, 25, jf.MaxLimitCap)
	var seedItem map[string]any
	if err := client.Get(ctx, fmt.Sprintf("/Items/%s", jf.SanitizeID(seedID)), url.Values{"UserId": {userID}}, &seedItem); err != nil {
		return instantMixIDError(seedID, err), nil, nil
	}
	seedName := strings.TrimSpace(jf.GetString(seedItem, "Name"))
	seedType := strings.TrimSpace(jf.GetString(seedItem, "Type"))
	if seedType != "" && !isValidInstantMixSeedType(seedType) {
		label := fmt.Sprintf("%q", seedID)
		if seedName != "" {
			label = fmt.Sprintf("%q (ID %s)", seedName, seedID)
		}
		if noMusic, presentLibs := inspectMusicLibraries(ctx, client, userID); noMusic {
			libSuffix := ""
			if len(presentLibs) > 0 {
				libSuffix = fmt.Sprintf("; libraries present: %s", strings.Join(presentLibs, ", "))
			}
			return jf.ErrResult("Seed item %s has type %s and cannot seed an instant_mix. Valid seed types are Audio track, MusicAlbum, MusicArtist, Playlist, and MusicGenre, and no music or music-video library is configured on this server%s (so no music items are available to seed a mix).", label, seedType, libSuffix), nil, nil
		}
		return jf.ErrResult("Seed item %s has type %s and cannot seed an instant_mix. Valid seed types are Audio track, MusicAlbum, MusicArtist (from action=artists), Playlist, and MusicGenre (from action=genres); for similar movies or shows, use jellyfin_recommendations action=similar.", label, seedType), nil, nil
	}

	params := url.Values{
		"Limit":  {fmt.Sprintf("%d", limit)},
		"UserId": {userID},
	}
	endpoint := fmt.Sprintf("/Items/%s/InstantMix", jf.SanitizeID(seedID))
	var result map[string]any
	if err := client.Get(ctx, endpoint, params, &result); err != nil {
		return instantMixIDError(seedID, err), nil, nil
	}
	rawMix := jf.ToSlice(result["Items"])
	var totalTicks int64
	for _, raw := range rawMix {
		if m := jf.ToMap(raw); m != nil {
			totalTicks += jf.GetInt64(m, "RunTimeTicks")
		}
	}
	items := jf.MediaItemsFrom(rawMix)
	artistSeen := make(map[string]bool)
	distinctArtists := []string{}
	for i := range items {
		items[i].IndexNumber = nil
		items[i].ParentIndexNumber = nil
		if len(items[i].Artists) > 0 {
			for _, a := range items[i].Artists {
				if a != "" && !artistSeen[a] {
					artistSeen[a] = true
					distinctArtists = append(distinctArtists, a)
				}
			}
		} else if aa := items[i].AlbumArtist; aa != "" && !artistSeen[aa] {
			artistSeen[aa] = true
			distinctArtists = append(distinctArtists, aa)
		}
	}

	seedDesc := fmt.Sprintf("from seed '%s'", seedID)
	if seedName != "" && seedType != "" {
		seedDesc = fmt.Sprintf("from %s '%s'", seedType, seedName)
	} else if seedName != "" {
		seedDesc = fmt.Sprintf("from '%s'", seedName)
	}
	trackWord := "tracks"
	if len(items) == 1 {
		trackWord = "track"
	}
	artistSummary := "0 artists"
	switch {
	case len(distinctArtists) == 1:
		artistSummary = fmt.Sprintf("1 artist: %s", distinctArtists[0])
	case len(distinctArtists) > 1 && len(distinctArtists) <= 8:
		artistSummary = fmt.Sprintf("%d artists: %s", len(distinctArtists), strings.Join(distinctArtists, ", "))
	case len(distinctArtists) > 8:
		artistSummary = fmt.Sprintf("%d distinct artists (including %s)", len(distinctArtists), strings.Join(distinctArtists[:8], ", "))
	}

	capNote := ""
	if len(items) >= limit && len(items) > 0 {
		switch {
		case rawLimit <= 0:
			capNote = " (stopped at default limit 25; pass limit up to 500 for a longer mix)"
		case rawLimit > jf.MaxLimitCap:
			capNote = fmt.Sprintf(" (limit clamped from %d to max %d)", rawLimit, jf.MaxLimitCap)
		case limit < jf.MaxLimitCap:
			capNote = fmt.Sprintf(" (stopped at limit=%d; pass limit up to 500 for a longer mix)", limit)
		}
	} else if rawLimit > jf.MaxLimitCap {
		capNote = fmt.Sprintf(" (limit clamped from %d to max %d; server returned %d %s)", rawLimit, jf.MaxLimitCap, len(items), trackWord)
	}
	userSuffix := ""
	if userLabel != "" {
		userSuffix = fmt.Sprintf(" for user '%s'", userLabel)
	}
	durationStr := jf.FormatTrackTicks(totalTicks)
	shown := len(items)
	scope := fmt.Sprintf("Instant mix %s%s (%d %s, exact total duration %s, %s)%s", seedDesc, userSuffix, shown, trackWord, durationStr, artistSummary, capNote)
	return nil, &jf.MusicOutput{
		Action:          "instant_mix",
		ActionScope:     scope,
		User:            userLabel,
		Shown:           &shown,
		TotalDuration:   durationStr,
		DistinctArtists: distinctArtists,
		MixTracks:       &items,
	}, nil
}

func musicListItemFrom(m map[string]any) jf.MusicListItem {
	out := jf.MusicListItem{
		ID:         jf.GetString(m, "Id"),
		Name:       jf.GetString(m, "Name"),
		Type:       jf.GetString(m, "Type"),
		Genres:     jf.ToStringSlice(m["Genres"]),
		SongCount:  jf.GetIntPtr(m, "SongCount"),
		AlbumCount: jf.GetIntPtr(m, "AlbumCount"),
	}
	if ud := jf.ToMap(m["UserData"]); ud != nil {
		out.Favorite = jf.GetBool(ud, "IsFavorite")
	}
	return out
}

func resolveMusicUser(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, rawUserID string) (string, string, *mcp.CallToolResult) {
	if strings.TrimSpace(rawUserID) != "" {
		uid, uname, _, err := jf.ResolveUser(ctx, client, rawUserID)
		if err != nil {
			return "", "", resolveUserErrResult(err, enabled)
		}
		return uid, strings.TrimSpace(uname), nil
	}
	uid, err := client.GetUserID(ctx)
	if err != nil {
		return "", "", apiErr("resolve connected user", err)
	}
	uname := jf.CallerDisplayName(client)
	if uname == uid {
		uname = ""
	}
	return uid, uname, nil
}

func resolveMusicParentLibrary(ctx context.Context, client jf.Client, userID, rawParent string) (string, string, *mcp.CallToolResult) {
	if jf.IsJellyfinID(rawParent) {
		verifiedID, name, err := jf.VerifyParentID(ctx, client, userID, rawParent)
		if err != nil {
			return "", "", jf.ResolveErrResult(err)
		}
		if name == "" {
			name = verifiedID
		}
		return verifiedID, name, nil
	}
	var views map[string]any
	if err := client.Get(ctx, "/UserViews", url.Values{"UserId": {userID}}, &views); err == nil {
		rawViews := jf.ToSlice(views["Items"])
		if len(rawViews) > 0 {
			var present []string
			hasMusic := false
			for _, raw := range rawViews {
				v := jf.ToMap(raw)
				vName := strings.TrimSpace(jf.GetString(v, "Name"))
				vID := strings.TrimSpace(jf.GetString(v, "Id"))
				cType := strings.TrimSpace(jf.GetString(v, "CollectionType"))
				if cType == "music" || cType == "musicvideos" {
					hasMusic = true
				}
				if vName != "" {
					if cType != "" {
						present = append(present, fmt.Sprintf("%s (%s)", vName, cType))
					} else {
						present = append(present, vName)
					}
				}
				if vID != "" && strings.EqualFold(vName, rawParent) {
					return vID, vName, nil
				}
			}
			noMusicNote := ""
			if !hasMusic {
				noMusicNote = "; no music or music-video library is configured on this server"
			}
			return "", "", jf.ErrResult("No library named %q is visible to this user (libraries present: %s%s).", rawParent, strings.Join(present, ", "), noMusicNote)
		}
	}
	resolvedID, err := jf.ResolveLibraryID(ctx, client, rawParent)
	if err != nil {
		return "", "", jf.ErrResult("Invalid parent_id: %v", err)
	}
	return resolvedID, rawParent, nil
}

func normalizeMusicSortBy(action, raw string) (serverSort string, clientCountSort string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	switch strings.ToLower(trimmed) {
	case "sortname", "name":
		return "SortName", "", nil
	case "songcount", "song_count", "songs":
		return "", "song_count", nil
	case "albumcount", "album_count", "albums":
		return "", "album_count", nil
	case "datecreated", "date_created", "created":
		if action == "genres" {
			return "", "", fmt.Errorf("invalid sort_by %q for genres; valid values: SortName, SongCount, AlbumCount", raw)
		}
		return "DateCreated", "", nil
	case "premieredate", "premiere_date":
		if action == "genres" {
			return "", "", fmt.Errorf("invalid sort_by %q for genres; valid values: SortName, SongCount, AlbumCount", raw)
		}
		return "PremiereDate", "", nil
	case "playcount", "play_count":
		if action == "genres" {
			return "", "", fmt.Errorf("invalid sort_by %q for genres; valid values: SortName, SongCount, AlbumCount", raw)
		}
		return "PlayCount", "", nil
	case "dateplayed", "date_played", "lastplayed", "last_played":
		if action == "genres" {
			return "", "", fmt.Errorf("invalid sort_by %q for genres; valid values: SortName, SongCount, AlbumCount", raw)
		}
		return "DatePlayed", "", nil
	default:
		return "", "", fmt.Errorf("invalid sort_by %q for %s; valid values: SortName, SongCount, AlbumCount, DateCreated, PremiereDate, PlayCount, DatePlayed", raw, action)
	}
}

func sortMusicListItems(items []jf.MusicListItem, countField, sortOrder string) {
	desc := !strings.EqualFold(sortOrder, "Ascending")
	if countField == "" {
		desc = strings.EqualFold(sortOrder, "Descending")
	}
	valOf := func(it jf.MusicListItem) int {
		if countField == "album_count" && it.AlbumCount != nil {
			return *it.AlbumCount
		}
		if countField == "song_count" && it.SongCount != nil {
			return *it.SongCount
		}
		return 0
	}
	sort.SliceStable(items, func(i, j int) bool {
		if countField != "" {
			vi, vj := valOf(items[i]), valOf(items[j])
			if vi != vj {
				if desc {
					return vi > vj
				}
				return vi < vj
			}
		}
		la, lb := strings.ToLower(items[i].Name), strings.ToLower(items[j].Name)
		if la != lb {
			if countField == "" && desc {
				return la > lb
			}
			return la < lb
		}
		if countField == "" && desc {
			return items[i].Name > items[j].Name
		}
		return items[i].Name < items[j].Name
	})
}

func formatMusicScopeQualifiers(userLabel, libLabel, genrePipe string, isFav *bool, startIndex int) string {
	var parts []string
	if userLabel != "" {
		parts = append(parts, fmt.Sprintf("user='%s'", userLabel))
	}
	if libLabel != "" {
		parts = append(parts, fmt.Sprintf("library='%s'", libLabel))
	}
	if genrePipe != "" {
		parts = append(parts, fmt.Sprintf("genre=%q", strings.ReplaceAll(genrePipe, "|", ", ")))
	}
	if isFav != nil {
		parts = append(parts, fmt.Sprintf("is_favorite=%t", *isFav))
	}
	if startIndex > 0 {
		parts = append(parts, fmt.Sprintf("start_index=%d", startIndex))
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func inspectMusicLibraries(ctx context.Context, client jf.Client, userID string) (noMusic bool, present []string) {
	var views map[string]any
	if err := client.Get(ctx, "/UserViews", url.Values{"UserId": {userID}}, &views); err != nil {
		return false, nil
	}
	rawViews := jf.ToSlice(views["Items"])
	if len(rawViews) == 0 {
		return false, nil
	}
	hasMusic := false
	for _, raw := range rawViews {
		view := jf.ToMap(raw)
		name := strings.TrimSpace(jf.GetString(view, "Name"))
		cType := strings.TrimSpace(jf.GetString(view, "CollectionType"))
		if name != "" {
			present = append(present, name)
		}
		if cType == "music" || cType == "musicvideos" {
			hasMusic = true
		}
	}
	return !hasMusic, present
}

func isValidInstantMixSeedType(itemType string) bool {
	switch itemType {
	case "Audio", "MusicAlbum", "MusicArtist", "Playlist", "MusicGenre", "Genre":
		return true
	}
	return false
}

func instantMixIDError(seedID string, err error) *mcp.CallToolResult {
	var apiErr *jf.APIError
	if errors.As(err, &apiErr) && (apiErr.StatusCode == http.StatusBadRequest || apiErr.StatusCode == http.StatusNotFound) {
		if !jf.IsJellyfinID(seedID) {
			return jf.ErrResult("Invalid item_id %q for instant_mix: item_id must be a 32-character Jellyfin ID, not a name. Look up artist IDs with action=artists (query=%q), music genre IDs with action=genres, or song, album, and playlist IDs with jellyfin_search.", seedID, seedID)
		}
		if apiErr.StatusCode == http.StatusNotFound {
			return jf.ErrResult("Seed item %q was not found. Pass a valid 32-character Audio track, MusicAlbum, MusicArtist, Playlist, or MusicGenre ID from action=artists, action=genres, or jellyfin_search.", seedID)
		}
		return jf.ErrResult("Invalid seed item_id %q: item_id must be a valid 32-character Jellyfin ID from action=artists, action=genres, or jellyfin_search.", seedID)
	}
	return jf.ErrResult("Jellyfin API error: %v", err)
}

func handleMusicGenres(ctx context.Context, client jf.Client, userID, userLabel string, args jf.MusicInput, query, rawParent string, startIndex int, clientCountSort, sortOrderCanon string) (*mcp.CallToolResult, *jf.MusicOutput, error) {
	rawLimit := args.Limit
	maxItems := jf.ClampInt(rawLimit, 50, jf.MaxLimitCap)
	var views map[string]any
	if err := client.Get(ctx, "/UserViews", url.Values{"UserId": {userID}}, &views); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	var libraryIDs []string
	var presentLibs []string
	libLabel := ""
	if rawParent != "" {
		parentID, pName, pErr := resolveMusicParentLibrary(ctx, client, userID, rawParent)
		if pErr != nil {
			return pErr, nil, nil
		}
		libraryIDs = []string{parentID}
		libLabel = pName
	} else {
		for _, raw := range jf.ToSlice(views["Items"]) {
			view := jf.ToMap(raw)
			if vName := strings.TrimSpace(jf.GetString(view, "Name")); vName != "" {
				presentLibs = append(presentLibs, vName)
			}
			switch jf.GetString(view, "CollectionType") {
			case "music", "musicvideos":
				if id := jf.GetString(view, "Id"); id != "" {
					libraryIDs = append(libraryIDs, id)
				}
			}
		}
	}
	scopeQual := formatMusicScopeQualifiers(userLabel, libLabel, "", args.IsFavorite, startIndex)
	if len(libraryIDs) == 0 {
		empty := []jf.MusicListItem{}
		zero := 0
		libSuffix := ""
		if len(presentLibs) > 0 {
			libSuffix = fmt.Sprintf(" (libraries present: %s)", strings.Join(presentLibs, ", "))
		}
		return nil, &jf.MusicOutput{
			Action:      "genres",
			ActionScope: fmt.Sprintf("Music genres (0)%s. No music or music-video library is available to this user%s.", scopeQual, libSuffix),
			User:        userLabel,
			TotalCount:  &zero,
			Shown:       &zero,
			Genres:      &empty,
		}, nil
	}

	fetchCap := max(maxItems+startIndex, maxItems)
	if clientCountSort != "" {
		fetchCap = 2000
	}
	seen := make(map[string]int)
	var genres []map[string]any
	cut := false
	totalAcrossLibs := 0
	for _, libraryID := range libraryIDs {
		params := url.Values{
			"UserId":   {userID},
			"ParentId": {libraryID},
			"Fields":   {"ItemCounts"},
		}
		if query != "" {
			params.Set("SearchTerm", query)
		}
		if args.IsFavorite != nil {
			params.Set("IsFavorite", strconv.FormatBool(*args.IsFavorite))
		}
		rawItems, total, err := jf.FetchAllPages(ctx, client, "/Genres", params, min(fetchCap, 2000))
		if err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
		totalAcrossLibs += total
		cut = cut || total > len(rawItems)
		for _, raw := range rawItems {
			m := jf.ToMap(raw)
			if m == nil {
				continue
			}
			key := jf.GetString(m, "Id")
			if key == "" {
				key = "name:" + strings.ToLower(jf.GetString(m, "Name"))
			}
			if idx, exists := seen[key]; exists {
				mergeMaxCount(genres[idx], m, "SongCount")
				mergeMaxCount(genres[idx], m, "AlbumCount")
				continue
			}
			seen[key] = len(genres)
			genres = append(genres, m)
		}
	}
	allItems := make([]jf.MusicListItem, 0, len(genres))
	hasCounts := false
	for _, g := range genres {
		row := musicListItemFrom(g)
		if row.SongCount != nil || row.AlbumCount != nil {
			hasCounts = true
		}
		allItems = append(allItems, row)
	}
	sortMusicListItems(allItems, clientCountSort, sortOrderCanon)
	totalMerged := len(allItems)
	if cut && totalAcrossLibs > totalMerged {
		totalMerged = totalAcrossLibs
	}
	var items []jf.MusicListItem
	if startIndex < len(allItems) {
		end := min(len(allItems), startIndex+maxItems)
		if end < len(allItems) {
			cut = true
		}
		items = allItems[startIndex:end]
	} else {
		items = []jf.MusicListItem{}
	}
	shown := len(items)
	var nextStart *int
	if shown > 0 && startIndex+shown < totalMerged {
		n := startIndex + shown
		nextStart = &n
	}

	var notes []string
	switch {
	case shown == 0 && query != "":
		notes = append(notes, fmt.Sprintf("No music genres matched substring %q%s (query is a case-insensitive substring match, not fuzzy; try a shorter fragment or call action=genres without query to list all music genres).", query, scopeQual))
	case cut:
		totalPhrase := fmt.Sprintf("of %d total", totalMerged)
		if len(libraryIDs) > 1 && totalAcrossLibs > len(allItems) {
			totalPhrase = fmt.Sprintf("of about %d across music libraries", totalMerged)
		}
		n := fmt.Sprintf("More genres match than are shown (%d %s); narrow with query", shown, totalPhrase)
		if nextStart != nil {
			n += fmt.Sprintf(", pass start_index=%d", *nextStart)
		}
		if maxItems < jf.MaxLimitCap {
			n += fmt.Sprintf(", or increase limit (currently %d, at most %d)", maxItems, jf.MaxLimitCap)
		}
		n += "."
		notes = append(notes, n)
	case rawLimit > jf.MaxLimitCap:
		notes = append(notes, fmt.Sprintf("limit clamped from %d to max %d.", rawLimit, jf.MaxLimitCap))
	}
	if hasCounts {
		if distinctSongs, distinctAlbums, ok := distinctMusicTotals(ctx, client, userID, libraryIDs); ok {
			notes = append(notes, fmt.Sprintf("Library total: %d distinct songs and %d distinct albums (multi-genre songs and albums are counted in each matching genre, so summing genre rows exceeds the distinct library total).", distinctSongs, distinctAlbums))
		} else {
			notes = append(notes, "Multi-genre songs and albums are counted in each matching genre.")
		}
	}
	return nil, &jf.MusicOutput{
		Action:         "genres",
		ActionScope:    fmt.Sprintf("Music genres (%d)%s", shown, scopeQual),
		User:           userLabel,
		Library:        libLabel,
		TotalCount:     &totalMerged,
		Shown:          &shown,
		NextStartIndex: nextStart,
		Genres:         &items,
		Notes:          notes,
	}, nil
}

func distinctMusicTotals(ctx context.Context, client jf.Client, userID string, libraryIDs []string) (int, int, bool) {
	totalSongs := 0
	totalAlbums := 0
	for _, libID := range libraryIDs {
		var songRes map[string]any
		songParams := url.Values{
			"UserId":           {userID},
			"ParentId":         {libID},
			"IncludeItemTypes": {"Audio"},
			"Recursive":        {"true"},
			"Limit":            {"0"},
		}
		if err := client.Get(ctx, "/Items", songParams, &songRes); err != nil {
			return 0, 0, false
		}
		if _, hasTotal := songRes["TotalRecordCount"]; !hasTotal {
			return 0, 0, false
		}
		totalSongs += jf.GetInt(songRes, "TotalRecordCount")

		var albumRes map[string]any
		albumParams := url.Values{
			"UserId":           {userID},
			"ParentId":         {libID},
			"IncludeItemTypes": {"MusicAlbum"},
			"Recursive":        {"true"},
			"Limit":            {"0"},
		}
		if err := client.Get(ctx, "/Items", albumParams, &albumRes); err != nil {
			return 0, 0, false
		}
		if _, hasTotal := albumRes["TotalRecordCount"]; !hasTotal {
			return 0, 0, false
		}
		totalAlbums += jf.GetInt(albumRes, "TotalRecordCount")
	}
	return totalSongs, totalAlbums, true
}

func suggestCloseArtistNames(ctx context.Context, client jf.Client, endpoint, userID, query string) []string {
	rawItems, _, err := jf.FetchAllPages(ctx, client, endpoint, url.Values{"UserId": {userID}}, 200)
	if err != nil || len(rawItems) == 0 {
		return nil
	}
	var names []string
	for _, raw := range rawItems {
		if m := jf.ToMap(raw); m != nil {
			if n := strings.TrimSpace(jf.GetString(m, "Name")); n != "" {
				names = append(names, n)
			}
		}
	}
	return closeMusicNames(query, names)
}

func closeMusicNames(query string, candidates []string) []string {
	lq := strings.ToLower(strings.TrimSpace(query))
	if lq == "" {
		return nil
	}
	qWords := strings.Fields(lq)
	type scored struct {
		name string
		dist int
	}
	var matches []scored
	maxFull := max(2, len(lq)/4)
	for _, cand := range candidates {
		lc := strings.ToLower(strings.TrimSpace(cand))
		if lc == "" {
			continue
		}
		fullDist := jf.LevenshteinDistance(lq, lc)
		matched := fullDist <= maxFull
		if !matched {
			cWords := strings.Fields(lc)
			for _, qw := range qWords {
				if len(qw) < 4 {
					continue
				}
				for _, cw := range cWords {
					if jf.LevenshteinDistance(qw, cw) <= 2 {
						matched = true
						break
					}
				}
				if matched {
					break
				}
			}
		}
		if matched {
			matches = append(matches, scored{name: fmt.Sprintf("%q", cand), dist: fullDist})
		}
	}
	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].dist != matches[j].dist {
			return matches[i].dist < matches[j].dist
		}
		return matches[i].name < matches[j].name
	})
	if len(matches) > 3 {
		matches = matches[:3]
	}
	out := make([]string, len(matches))
	for i, m := range matches {
		out[i] = m.name
	}
	return out
}

func mergeMaxCount(dst, src map[string]any, key string) {
	sv := jf.GetIntPtr(src, key)
	if sv == nil {
		return
	}
	dv := jf.GetIntPtr(dst, key)
	if dv == nil || *sv > *dv {
		dst[key] = *sv
	}
}
