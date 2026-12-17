package tools

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func registerBrowseTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_browse", AnnotReadOnly) {
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:  "jellyfin_browse",
		Title: "Browse & Filter",
		InputSchema: jf.WithEnums[jf.BrowseInput](map[string][]any{
			"resolution":     {"sd", "720p", "1080p", "1440p", "4k", "8k"},
			"min_resolution": {"720p", "1080p", "1440p", "4k", "8k"},
		}),
		OutputSchema: jf.SchemaFor[jf.ItemListOutput](),
		Description:  "Browse, filter, sort, and count items (defaults to connected user; limit=1 for counts; OR filters only, no genre/language exclusion). Supports name_starts_with (SortName prefix), artist (type='Audio' or 'MusicAlbum'), series_status, is_liked, is_missing, has_tmdb_id/has_overview, min_critic_rating, and min_date_created + group_by_series (shows with new episodes).",
		Annotations:  AnnotReadOnly,
	}, func(ctx context.Context, req *mcp.CallToolRequest, args jf.BrowseInput) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
		return handleJellyfinBrowse(ctx, req, client, enabled, args)
	})
}

type parsedBrowseRequest struct {
	args                                        jf.BrowseInput
	window                                      createdWindow
	byCreated, groupBySeries                    bool
	minPremiere, maxPremiere                    string
	genrePipe, studioPipe, tagsPipe, ratingPipe string
	itemTypes, seriesStatusCSV, personTypesCSV  string
	audioLangs, subtitleLangs                   string
}

type resolvedBrowseScope struct {
	userID, userScopeLabel, parentScopeLabel, artistIDs string
	userNote                                            []string
}

func handleJellyfinBrowse(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.BrowseInput) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
	parsed, errRes := validateAndNormalizeBrowseArgs(ctx, client, args)
	if errRes != nil {
		return errRes, nil, nil
	}

	scope, zeroOut, errRes := resolveBrowseScopeAndArtist(ctx, client, enabled, &parsed)
	if errRes != nil {
		return errRes, nil, nil
	}
	if zeroOut != nil {
		return nil, zeroOut, nil
	}

	limit := jf.ClampInt(parsed.args.Limit, 50, jf.MaxLimitCap)
	startIndex := max(parsed.args.StartIndex, 0)
	multiGenre := strings.Contains(parsed.genrePipe, "|")

	params, addedMinDim := buildBrowseQueryParams(parsed, scope, multiGenre)
	noMatches, perVersion, seriesVersionNote, makeActionScope := buildBrowseNotesAndScope(ctx, client, parsed, scope, params, startIndex, limit, addedMinDim)

	if parsed.groupBySeries {
		return executeBrowseGroupBySeries(ctx, req, client, parsed, scope, params, startIndex, limit, noMatches, seriesVersionNote, makeActionScope)
	}

	makeBrowseNotes := func(total, shown int, extra ...string) []string {
		contextNotes := browseScopeAndFilterNotes(total, shown, startIndex, parsed.args.Limit, parsed.itemTypes, parsed.genrePipe, parsed.studioPipe, parsed.tagsPipe, parsed.ratingPipe, parsed.args.SortBy, parsed.args.HasSubtitles, parsed.args.IsMissing, parsed.args.IsPlayed)
		if total == 0 {
			return slices.Concat(noMatches(), contextNotes, extra)
		}
		return slices.Concat(scope.userNote, extra, contextNotes, perVersion)
	}
	if parsed.byCreated {
		res, out, bErr := browseCreated(ctx, client, params, parsed.window, parsed.args.SortBy, parsed.args.SortOrder, startIndex, limit, multiGenre, makeBrowseNotes)
		if out != nil {
			out.ActionScope = makeActionScope(out.TotalCount, out.Shown, out.TotalIsLowerBound)
		}
		return res, out, bErr
	}

	return executeBrowseFlat(ctx, client, parsed, params, startIndex, limit, multiGenre, makeActionScope, makeBrowseNotes)
}

func validateAndNormalizeBrowseArgs(ctx context.Context, client jf.Client, args jf.BrowseInput) (parsedBrowseRequest, *mcp.CallToolResult) {
	p := parsedBrowseRequest{args: args}
	if errRes := validateBrowseFilters(&p); errRes != nil {
		return p, errRes
	}
	if errRes := validateAndApplyBrowseResolution(&p); errRes != nil {
		return p, errRes
	}
	if errRes := validateBrowseLanguagesAndServer(ctx, client, &p); errRes != nil {
		return p, errRes
	}
	return p, nil
}

func validateBrowseFilters(p *parsedBrowseRequest) *mcp.CallToolResult {
	var err error
	if p.window, p.byCreated, err = parseCreatedWindow(p.args.MinDateCreated, p.args.MaxDateCreated); err != nil {
		return jf.ErrResult("%v", err)
	}
	if p.minPremiere, p.maxPremiere, err = parsePremiereWindow(p.args.MinPremiereDate, p.args.MaxPremiereDate); err != nil {
		return jf.ErrResult("%v", err)
	}
	if p.args.MinRating != nil && (*p.args.MinRating < 0 || *p.args.MinRating > 10) {
		return jf.ErrResult("min_community_rating must be between 0 and 10, not %g.", *p.args.MinRating)
	}
	if p.args.MinCriticRating != nil && (*p.args.MinCriticRating < 0 || *p.args.MinCriticRating > 100) {
		return jf.ErrResult("min_critic_rating must be between 0 and 100, not %g.", *p.args.MinCriticRating)
	}
	if p.args.IsResumable != nil && !*p.args.IsResumable {
		return jf.ErrResult("is_resumable=false is not supported by Jellyfin's /Items filter; pass is_resumable=true for in-progress items or is_played=false for unplayed items.")
	}
	for _, pf := range []struct {
		name string
		raw  string
		fn   func(string) string
		dst  *string
	}{
		{"genre", p.args.Genre, pipeList, &p.genrePipe},
		{"studio", p.args.Studio, pipeOnlyList, &p.studioPipe},
		{"tags", p.args.Tags, pipeList, &p.tagsPipe},
		{"official_rating", p.args.OfficialRating, pipeList, &p.ratingPipe},
	} {
		*pf.dst = pf.fn(pf.raw)
		if strings.TrimSpace(pf.raw) != "" && *pf.dst == "" {
			return jf.ErrResult("%s has no values: %q", pf.name, pf.raw)
		}
	}
	if p.args.SortBy, err = parseBrowseSortBy(p.args.SortBy); err != nil {
		return jf.ErrResult("%v.", err)
	}
	sortOrderCanon, ok := normalizeSortOrder(p.args.SortOrder)
	if !ok {
		return jf.ErrResult("invalid sort_order %q; valid values: Ascending, Descending.", p.args.SortOrder)
	}
	p.args.SortOrder = sortOrderCanon
	if p.itemTypes, err = parseBrowseTypeList(p.args.Type); err != nil {
		return jf.ErrResult("%v.", err)
	}
	if p.seriesStatusCSV, err = parseSeriesStatus(p.args.SeriesStatus); err != nil {
		return jf.ErrResult("%v.", err)
	}
	if p.seriesStatusCSV != "" {
		if p.itemTypes == "" {
			p.itemTypes = "Series"
		} else if !strings.EqualFold(p.itemTypes, "Series") {
			return jf.ErrResult("series_status applies only when type='Series' (or type is omitted), not type=%q.", p.itemTypes)
		}
	}
	if errRes := validateBrowsePersonArgs(p); errRes != nil {
		return errRes
	}
	p.groupBySeries = p.args.GroupBySeries != nil && *p.args.GroupBySeries
	if p.groupBySeries {
		if !strings.EqualFold(p.itemTypes, "Episode") {
			return jf.ErrResult("group_by_series needs type=Episode: it lists the series that the matching episodes belong to.")
		}
		if p.args.SortBy != "" || p.args.SortOrder != "" {
			return jf.ErrResult("group_by_series lists the series by name, so sort_by and sort_order must be omitted.")
		}
	}
	return nil
}

func validateBrowsePersonArgs(p *parsedBrowseRequest) *mcp.CallToolResult {
	if strings.TrimSpace(p.args.PersonTypes) != "" && strings.TrimSpace(p.args.Person) == "" {
		return jf.ErrResult("person_types requires person to be set (or use jellyfin_search with type='Person' and person_types).")
	}
	var err error
	if p.personTypesCSV, err = parsePersonTypesList(p.args.PersonTypes); err != nil {
		return jf.ErrResult("%v.", err)
	}
	if strings.TrimSpace(p.args.Person) != "" {
		parts := jf.SplitIDs([]string{p.args.Person})
		hasID, hasName := false, false
		for _, part := range parts {
			if jf.IsJellyfinID(part) {
				hasID = true
			} else {
				hasName = true
			}
		}
		if hasID && hasName {
			return jf.ErrResult("person cannot mix 32-character IDs and names (%q); pass only IDs or a person name.", p.args.Person)
		}
	}
	return nil
}

func validateAndApplyBrowseResolution(p *parsedBrowseRequest) *mcp.CallToolResult {
	args := &p.args
	if args.Resolution != "" {
		if args.MinResolution != "" || args.IsHD != nil || args.Is4K != nil || args.MinWidth != nil || args.MaxWidth != nil || args.MinHeight != nil || args.MaxHeight != nil {
			return jf.ErrResult("resolution cannot be combined with min_resolution, is_hd, is_4k, min_width, max_width, min_height, or max_height.")
		}
		if errRes := applyResolutionTier(args, &p.itemTypes); errRes != nil {
			return errRes
		}
	}
	if args.MinResolution != "" {
		if args.IsHD != nil || args.Is4K != nil || args.MinWidth != nil || args.MaxWidth != nil || args.MinHeight != nil || args.MaxHeight != nil {
			return jf.ErrResult("min_resolution cannot be combined with resolution, is_hd, is_4k, min_width, max_width, min_height, or max_height.")
		}
		if errRes := applyMinResolutionTier(args, &p.itemTypes); errRes != nil {
			return errRes
		}
	}
	for _, f := range []struct {
		name  string
		value *int
	}{{"min_height", args.MinHeight}, {"max_height", args.MaxHeight}, {"min_width", args.MinWidth}, {"max_width", args.MaxWidth}} {
		if f.value != nil && *f.value <= 0 {
			return jf.ErrResult("%s must be a positive number of pixels, not %d.", f.name, *f.value)
		}
	}
	if args.MinWidth != nil && args.MaxWidth != nil && *args.MinWidth > *args.MaxWidth {
		return jf.ErrResult("min_width (%d) is greater than max_width (%d).", *args.MinWidth, *args.MaxWidth)
	}
	if args.MinHeight != nil && args.MaxHeight != nil && *args.MinHeight > *args.MaxHeight {
		return jf.ErrResult("min_height (%d) is greater than max_height (%d).", *args.MinHeight, *args.MaxHeight)
	}
	if args.Is4K != nil && !*args.Is4K {
		return jf.ErrResult("is_4k=false matches nothing: Jellyfin treats is_4k as a bucket to include. Omit is_4k and use resolution='1080p'/'720p'/'sd', is_hd=true alone for HD without 4K/8K, or is_hd=false for standard definition.")
	}
	return nil
}

func validateBrowseLanguagesAndServer(ctx context.Context, client jf.Client, p *parsedBrowseRequest) *mcp.CallToolResult {
	p.audioLangs, p.subtitleLangs = commaList(p.args.AudioLanguages), commaList(p.args.SubtitleLanguages)
	for _, f := range []struct{ name, given, codes string }{{"audio_languages", p.args.AudioLanguages, p.audioLangs}, {"subtitle_languages", p.args.SubtitleLanguages, p.subtitleLangs}} {
		if strings.TrimSpace(f.given) != "" && f.codes == "" {
			return jf.ErrResult("%s has no language codes: %q", f.name, f.given)
		}
	}
	if p.subtitleLangs != "" && p.args.HasSubtitles != nil && !*p.args.HasSubtitles {
		return jf.ErrResult("subtitle_languages cannot be combined with has_subtitles=false: Jellyfin then ignores the languages and returns only items with no subtitles at all.")
	}
	if errResult := checkResolutionFilters(ctx, client, p.args, p.itemTypes); errResult != nil {
		return errResult
	}
	if p.audioLangs != "" || p.subtitleLangs != "" {
		v, err := client.ServerVersion(ctx)
		if err != nil {
			return jf.ErrResult("audio_languages and subtitle_languages need Jellyfin 12 or later, and the server's version could not be read: %v. Use jellyfin_get_item to inspect audio_streams or subtitle_streams on individual items.", err)
		}
		if !v.AtLeast(12, 0) {
			return jf.ErrResult("audio_languages and subtitle_languages need Jellyfin 12 or later. This server runs Jellyfin %s. Use jellyfin_get_item to inspect audio_streams or subtitle_streams on individual items.", v)
		}
	}
	return nil
}

func resolveBrowseScopeAndArtist(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, p *parsedBrowseRequest) (resolvedBrowseScope, *jf.ItemListOutput, *mcp.CallToolResult) {
	userID, err := client.GetUserID(ctx)
	if err != nil {
		return resolvedBrowseScope{}, nil, apiErr("resolve connected user", err)
	}
	scope := resolvedBrowseScope{
		userID:           userID,
		userScopeLabel:   "connected user",
		parentScopeLabel: "all libraries",
	}
	if callerLabel := jf.CallerDisplayName(client); callerLabel != "" && callerLabel != userID {
		scope.userScopeLabel = fmt.Sprintf("user '%s'", callerLabel)
	}
	if p.args.UserID != "" {
		resolvedID, resolvedName, _, err := jf.ResolveUser(ctx, client, p.args.UserID)
		if err != nil {
			return resolvedBrowseScope{}, nil, resolveUserErrResult(err, enabled)
		}
		scope.userID = resolvedID
		scope.userScopeLabel = fmt.Sprintf("user '%s'", resolvedName)
		scope.userNote = []string{fmt.Sprintf("Played state, favorites, and last_played are those of user '%s'.", resolvedName)}
	}
	if p.args.ParentID != "" {
		resolvedParent, scopeLabel, parentErr := resolveSearchParent(ctx, client, scope.userID, p.args.ParentID)
		if parentErr != nil {
			return resolvedBrowseScope{}, nil, parentErr
		}
		p.args.ParentID = resolvedParent
		scope.parentScopeLabel = scopeLabel
	}
	if strings.TrimSpace(p.args.Artist) != "" {
		artistIDs, artistZeroOut, aErr := resolveBrowseArtistIDs(ctx, client, scope.userID, p.args.Artist, scope.userScopeLabel, scope.parentScopeLabel, p.itemTypes)
		if aErr != nil {
			return resolvedBrowseScope{}, nil, aErr
		}
		if artistZeroOut != nil {
			return scope, artistZeroOut, nil
		}
		scope.artistIDs = artistIDs
	}
	return scope, nil, nil
}

func buildBrowseFields(p parsedBrowseRequest, multiGenre bool) string {
	fields := "Overview,Width,Height"
	if browseWantsChildCount(p.itemTypes) {
		fields += ",ChildCount"
	}
	if multiGenre {
		fields += ",Genres"
	}
	if browseIncludesType(p.itemTypes, "Series") {
		fields += ",Status"
	}
	if browseIncludesType(p.itemTypes, "Episode") {
		fields += ",LocationType"
	}
	if p.args.MinCriticRating != nil || strings.EqualFold(p.args.SortBy, "CriticRating") {
		fields += ",CriticRating"
	}
	if !p.groupBySeries && !p.byCreated {
		if strings.EqualFold(p.args.SortBy, "DateCreated") || strings.EqualFold(p.args.SortBy, "DateLastContentAdded") {
			fields += ",DateCreated"
		} else if strings.EqualFold(p.args.SortBy, "PremiereDate") {
			fields += ",PremiereDate"
		}
	} else if p.byCreated && !p.groupBySeries && p.args.SortBy != "" {
		if strings.EqualFold(p.args.SortBy, "PremiereDate") {
			fields += ",PremiereDate"
		} else if strings.EqualFold(p.args.SortBy, "SortName") {
			fields += ",SortName"
		}
	}
	return fields
}

func buildBrowseQueryParams(p parsedBrowseRequest, scope resolvedBrowseScope, multiGenre bool) (url.Values, bool) {
	args := p.args
	params := url.Values{
		"UserId":       {scope.userID},
		"Recursive":    {"true"},
		"EnableImages": {"false"},
		"Fields":       {buildBrowseFields(p, multiGenre)},
	}
	for _, kv := range [][2]string{
		{"ParentId", args.ParentID},
		{"NameStartsWith", strings.TrimSpace(args.NameStartsWith)},
		{"Genres", p.genrePipe},
		{"Studios", p.studioPipe},
		{"MinPremiereDate", p.minPremiere},
		{"MaxPremiereDate", p.maxPremiere},
		{"AudioLanguages", p.audioLangs},
		{"SubtitleLanguages", p.subtitleLangs},
	} {
		if kv[1] != "" {
			params.Set(kv[0], kv[1])
		}
	}
	if p.itemTypes != "" {
		params.Set("IncludeItemTypes", p.itemTypes)
	} else {
		params.Set("ExcludeItemTypes", "Folder")
	}
	if args.Year != nil {
		params.Set("Years", fmt.Sprintf("%d", *args.Year))
	}
	applyBrowsePersonAndCatalogParams(params, p, scope.artistIDs)
	applyBrowseStateAndRatingParams(params, p)
	addedMinDim := applyBrowseVideoAndLanguageParams(params, p)
	return params, addedMinDim
}

func applyBrowsePersonAndCatalogParams(params url.Values, p parsedBrowseRequest, artistIDs string) {
	if p.args.Person != "" {
		parts := jf.SplitIDs([]string{p.args.Person})
		if len(parts) > 0 && !slices.ContainsFunc(parts, func(part string) bool { return !jf.IsJellyfinID(part) }) {
			norm := make([]string, len(parts))
			for i, part := range parts {
				norm[i] = jf.NormalizeID(part)
			}
			params.Set("PersonIds", strings.Join(norm, ","))
		} else {
			params.Set("Person", p.args.Person)
		}
		if p.personTypesCSV != "" {
			params.Set("PersonTypes", p.personTypesCSV)
		}
	}
	if artistIDs != "" {
		params.Set("ArtistIds", artistIDs)
	}
	if p.tagsPipe != "" {
		params.Set("Tags", p.tagsPipe)
	}
	if p.seriesStatusCSV != "" {
		params.Set("SeriesStatus", p.seriesStatusCSV)
	}
}

func applyBrowseStateAndRatingParams(params url.Values, p parsedBrowseRequest) {
	args := p.args
	if args.IsFavorite != nil {
		params.Set("IsFavorite", fmt.Sprintf("%v", *args.IsFavorite))
	}
	var itemFilters []string
	if args.IsLiked != nil {
		if *args.IsLiked {
			itemFilters = append(itemFilters, "Likes")
		} else {
			itemFilters = append(itemFilters, "Dislikes")
		}
	}
	if args.IsResumable != nil && *args.IsResumable {
		itemFilters = append(itemFilters, "IsResumable")
	}
	if len(itemFilters) > 0 {
		params.Set("Filters", strings.Join(itemFilters, ","))
	}
	if args.IsPlayed != nil {
		params.Set("IsPlayed", fmt.Sprintf("%v", *args.IsPlayed))
	}
	for _, bf := range []struct {
		param string
		val   *bool
	}{
		{"IsMissing", args.IsMissing},
		{"HasTmdbId", args.HasTmdbID},
		{"HasImdbId", args.HasImdbID},
		{"HasOverview", args.HasOverview},
	} {
		if bf.val != nil {
			params.Set(bf.param, strconv.FormatBool(*bf.val))
		}
	}
	if args.MinRating != nil {
		params.Set("MinCommunityRating", strconv.FormatFloat(*args.MinRating, 'f', -1, 64))
	}
	if args.MinCriticRating != nil {
		params.Set("MinCriticRating", strconv.FormatFloat(*args.MinCriticRating, 'f', -1, 64))
	}
	if p.ratingPipe != "" {
		params.Set("OfficialRatings", p.ratingPipe)
	}
	if maxOR := strings.TrimSpace(args.MaxOfficialRating); maxOR != "" {
		params.Set("MaxOfficialRating", maxOR)
	}
}

func applyBrowseVideoAndLanguageParams(params url.Values, p parsedBrowseRequest) bool {
	args := p.args
	if args.HasSubtitles != nil {
		params.Set("HasSubtitles", fmt.Sprintf("%v", *args.HasSubtitles))
	}
	for _, f := range []struct {
		value *int
		param string
	}{{args.MinHeight, "MinHeight"}, {args.MaxHeight, "MaxHeight"}, {args.MinWidth, "MinWidth"}, {args.MaxWidth, "MaxWidth"}} {
		if f.value != nil {
			params.Set(f.param, fmt.Sprintf("%d", *f.value))
		}
	}
	if args.IsHD != nil {
		params.Set("IsHD", fmt.Sprintf("%v", *args.IsHD))
	}
	if args.Is4K != nil {
		params.Set("Is4K", "true")
	}
	addedMinDim := false
	if args.MaxWidth != nil && args.MinWidth == nil {
		params.Set("MinWidth", "1")
		addedMinDim = true
	}
	if args.MaxHeight != nil && args.MinHeight == nil {
		params.Set("MinHeight", "1")
		addedMinDim = true
	}
	if args.IsHD != nil && !*args.IsHD && args.MinWidth == nil && !strings.EqualFold(p.itemTypes, "Series") {
		params.Set("MinWidth", "1")
	}
	return addedMinDim
}

func buildBrowseNotesAndScope(ctx context.Context, client jf.Client, p parsedBrowseRequest, scope resolvedBrowseScope, params url.Values, startIndex, limit int, addedMinDim bool) (func() []string, []string, []string, func(int, int, bool) string) {
	args := p.args
	noMatches := func() []string {
		a := args
		a.ParentID = params.Get("ParentId")
		return slices.Concat(
			languageHint(ctx, client, scope.userID, a, p.audioLangs, p.subtitleLangs),
			filters2CatalogHint(ctx, client, scope.userID, a.ParentID, p.itemTypes, p.genrePipe, p.studioPipe, args.Person, p.tagsPipe),
		)
	}
	var perVersion, seriesVersionNote []string
	if addedMinDim && args.Resolution == "" && args.MinResolution == "" {
		perVersion = append(perVersion, "max_width/max_height sets MinWidth=1/MinHeight=1 so items without probed video dimensions are excluded.")
	}
	if strings.EqualFold(p.itemTypes, "Series") && (args.IsHD != nil || args.Is4K != nil) {
		ancestorNote := []string{"Series resolution filters read Jellyfin's ancestor index (mixed-resolution shows can match both buckets, and out-of-sync series can be missed); use type=Episode with group_by_series=true for complete results and episode counts."}
		perVersion = append(perVersion, ancestorNote...)
		withoutAncestor := noMatches
		noMatches = func() []string { return slices.Concat(withoutAncestor(), ancestorNote) }
	} else if (args.HasSubtitles != nil || p.audioLangs != "" || p.subtitleLangs != "" || args.IsHD != nil || args.Is4K != nil) &&
		(p.itemTypes == "" || hasVideoType(p.itemTypes)) {
		if v, err := client.ServerVersion(ctx); err == nil && v.AtLeast(12, 0) {
			perVersion = append(perVersion, "On Jellyfin 12, has_subtitles, the language filters, is_hd, and is_4k match each version and part of a video separately, so a title with several versions or parts can appear more than once, and the total counts each.")
			seriesVersionNote = []string{"On Jellyfin 12, has_subtitles, the language filters, is_hd, and is_4k match each version and part of an episode separately, so an episode with several versions or parts counts once per matching version or part in matching_episodes."}
		}
	}
	if scope.userNote != nil {
		withoutUser := noMatches
		noMatches = func() []string { return slices.Concat(scope.userNote, withoutUser()) }
	}
	typeScopeLabel := "all non-Folder item types"
	if p.itemTypes != "" {
		typeScopeLabel = p.itemTypes
	}
	makeActionScope := func(total, shown int, lowerBound bool) string {
		shownPart := fmt.Sprintf("shown=%d of %d", shown, total)
		if lowerBound {
			shownPart = fmt.Sprintf("shown=%d of at least %d (lower bound)", shown, total)
		}
		return fmt.Sprintf("user=%s; scope=%s; type=%s; start_index=%d; limit=%d; %s", scope.userScopeLabel, scope.parentScopeLabel, typeScopeLabel, startIndex, limit, shownPart)
	}
	return noMatches, perVersion, seriesVersionNote, makeActionScope
}

func applyMinResolutionTier(args *jf.BrowseInput, itemTypes *string) *mcp.CallToolResult {
	if *itemTypes == "" {
		*itemTypes = strings.Join(videoTypes, ",")
	}
	switch strings.ToLower(strings.TrimSpace(args.MinResolution)) {
	case "720p":
		args.MinWidth = jf.Ptr(960)
	case "1080p":
		args.MinWidth = jf.Ptr(1400)
	case "1440p":
		args.MinWidth = jf.Ptr(2500)
	case "4k":
		args.Is4K = jf.BoolPtr(true)
	case "8k":
		args.Is4K, args.MinWidth = jf.BoolPtr(true), jf.Ptr(7600)
	default:
		return jf.ErrResult("Invalid min_resolution %q. Valid values: 720p, 1080p, 1440p, 4k, 8k.", args.MinResolution)
	}
	return nil
}

// applyResolutionTier maps a friendly resolution tier ("sd", "720p", "1080p",
// "1440p", "4k", "8k") to IsHD/Is4K + pixel bounds so cropped widescreen
// encodes, 4:3 HD/UHD transfers, DCI 4K, and portrait 4K all match their tier,
// and defaults type to video item types when omitted.
func applyResolutionTier(args *jf.BrowseInput, itemTypes *string) *mcp.CallToolResult {
	if *itemTypes == "" {
		*itemTypes = strings.Join(videoTypes, ",")
	}
	switch strings.ToLower(strings.TrimSpace(args.Resolution)) {
	case "sd":
		args.IsHD = jf.BoolPtr(false)
	case "720p":
		args.IsHD, args.MaxWidth, args.MaxHeight = jf.BoolPtr(true), jf.Ptr(1799), jf.Ptr(999)
	case "1080p":
		args.IsHD, args.MinWidth, args.MaxWidth, args.MaxHeight = jf.BoolPtr(true), jf.Ptr(1400), jf.Ptr(2499), jf.Ptr(1399)
	case "1440p":
		args.IsHD, args.MinWidth, args.MaxWidth, args.MaxHeight = jf.BoolPtr(true), jf.Ptr(2500), jf.Ptr(3799), jf.Ptr(2099)
	case "4k":
		args.Is4K, args.MaxWidth, args.MaxHeight = jf.BoolPtr(true), jf.Ptr(7599), jf.Ptr(4199)
	case "8k":
		args.Is4K, args.MinWidth = jf.BoolPtr(true), jf.Ptr(7600)
	default:
		return jf.ErrResult("Invalid resolution %q. Valid values: sd, 720p, 1080p, 1440p, 4k, 8k.", args.Resolution)
	}
	return nil
}

var browseItemTypesCanonical = map[string]string{
	"movie": "Movie", "series": "Series", "season": "Season", "episode": "Episode",
	"audio": "Audio", "musicalbum": "MusicAlbum", "musicartist": "MusicArtist",
	"musicvideo": "MusicVideo", "video": "Video", "boxset": "BoxSet", "playlist": "Playlist",
	"book": "Book", "audiobook": "AudioBook", "photo": "Photo", "photoalbum": "PhotoAlbum",
	"trailer": "Trailer", "program": "Program", "recording": "Recording",
	"tvchannel": "TvChannel", "channel": "Channel", "person": "Person",
	"studio": "Studio", "genre": "Genre",
}

func parseBrowseTypeList(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	var out []string
	for part := range strings.FieldsFuncSeq(raw, func(r rune) bool { return r == ',' || r == '|' }) {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		if _, ok := browseItemTypesCanonical[strings.ToLower(tok)]; !ok {
			return "", fmt.Errorf("unknown item type %q in type; valid types: Movie, Series, Season, Episode, MusicVideo, Video, Audio, MusicAlbum, BoxSet, Playlist, Book, AudioBook, Photo, PhotoAlbum, Trailer", tok)
		}
		if !slices.ContainsFunc(out, func(p string) bool { return strings.EqualFold(p, tok) }) {
			out = append(out, tok)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("type has no item types: %q", raw)
	}
	return strings.Join(out, ","), nil
}

func browseIncludesType(itemTypesCSV, target string) bool {
	for part := range strings.SplitSeq(itemTypesCSV, ",") {
		if strings.EqualFold(strings.TrimSpace(part), target) {
			return true
		}
	}
	return false
}

var browseSortByCanonical = map[string]string{
	"sortname": "SortName", "name": "SortName",
	"datecreated": "DateCreated", "date_created": "DateCreated",
	"dateadded": "DateCreated", "date_added": "DateCreated",
	"datelastcontentadded": "DateLastContentAdded",
	"premieredate":         "PremiereDate", "premiere_date": "PremiereDate",
	"communityrating": "CommunityRating", "community_rating": "CommunityRating",
	"criticrating": "CriticRating", "critic_rating": "CriticRating",
	"productionyear": "ProductionYear", "production_year": "ProductionYear", "year": "ProductionYear",
	"runtime": "Runtime", "random": "Random",
	"dateplayed": "DatePlayed", "date_played": "DatePlayed", "lastplayed": "DatePlayed",
	"playcount": "PlayCount", "play_count": "PlayCount",
	"officialrating": "OfficialRating", "indexnumber": "IndexNumber",
}

func parseBrowseSortBy(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	canon, ok := browseSortByCanonical[strings.ToLower(trimmed)]
	if !ok {
		return "", fmt.Errorf("invalid sort_by %q; valid values: SortName, DateCreated, DateLastContentAdded, PremiereDate, CommunityRating, CriticRating, ProductionYear, Runtime, Random, DatePlayed, PlayCount", raw)
	}
	return canon, nil
}

func parseSeriesStatus(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	var out []string
	for part := range strings.FieldsFuncSeq(trimmed, func(r rune) bool { return r == ',' || r == '|' }) {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		switch strings.ToLower(tok) {
		case "continuing":
			if !slices.Contains(out, "Continuing") {
				out = append(out, "Continuing")
			}
		case "ended":
			if !slices.Contains(out, "Ended") {
				out = append(out, "Ended")
			}
		default:
			return "", fmt.Errorf("invalid series_status %q; valid values: Continuing, Ended", tok)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("series_status has no values: %q", raw)
	}
	return strings.Join(out, ","), nil
}

func resolveBrowseArtistIDs(ctx context.Context, client jf.Client, userID, rawArtist, userScopeLabel, parentScopeLabel, itemTypes string) (string, *jf.ItemListOutput, *mcp.CallToolResult) {
	parts := jf.SplitIDs([]string{rawArtist})
	if len(parts) == 0 {
		return "", nil, jf.ErrResult("artist has no values: %q", rawArtist)
	}
	if !slices.ContainsFunc(parts, func(p string) bool { return !jf.IsJellyfinID(p) }) {
		norm := make([]string, len(parts))
		for i, p := range parts {
			norm[i] = jf.NormalizeID(p)
		}
		return strings.Join(norm, ","), nil, nil
	}
	var resolvedIDs []string
	for _, name := range parts {
		if jf.IsJellyfinID(name) {
			return "", nil, jf.ErrResult("artist cannot mix 32-character IDs and names (%q); pass only IDs or artist names.", rawArtist)
		}
		var resp map[string]any
		aParams := url.Values{"UserId": {userID}, "searchTerm": {name}, "Recursive": {"true"}, "Limit": {"50"}}
		if err := client.Get(ctx, "/Artists", aParams, &resp); err != nil {
			return "", nil, jf.ErrResult("Jellyfin API error resolving artist %q: %v", name, err)
		}
		if resp == nil || resp["Items"] == nil {
			resolvedIDs = append(resolvedIDs, name)
			continue
		}
		var exactID, foldID string
		for _, elem := range jf.ToSlice(resp["Items"]) {
			m := jf.ToMap(elem)
			aName := strings.TrimSpace(jf.GetString(m, "Name"))
			aID := jf.NormalizeID(jf.GetString(m, "Id"))
			if aID == "" {
				aID = strings.TrimSpace(jf.GetString(m, "Id"))
			}
			if aName == name && exactID == "" {
				exactID = aID
			} else if strings.EqualFold(aName, name) && foldID == "" {
				foldID = aID
			}
		}
		chosen := exactID
		if chosen == "" {
			chosen = foldID
		}
		if chosen != "" && !slices.Contains(resolvedIDs, chosen) {
			resolvedIDs = append(resolvedIDs, chosen)
		}
	}
	if len(resolvedIDs) == 0 {
		typeScope := "all non-Folder item types"
		if itemTypes != "" {
			typeScope = itemTypes
		}
		return "", &jf.ItemListOutput{
			ActionScope: fmt.Sprintf("user=%s; scope=%s; type=%s; shown=0 of 0", userScopeLabel, parentScopeLabel, typeScope),
			Items:       []jf.MediaItem{},
			Notes:       []string{fmt.Sprintf("Zero items matched artist=%q: no music artist with that exact name exists in the library (list artists with jellyfin_music action='artists').", rawArtist)},
		}, nil
	}
	return strings.Join(resolvedIDs, ","), nil, nil
}

func delimitedUniqueList(s, joinSep string, isSep func(rune) bool) string {
	var entries []string
	for _, e := range strings.FieldsFunc(s, isSep) {
		if e = strings.TrimSpace(e); e != "" && !slices.ContainsFunc(entries, func(p string) bool { return strings.EqualFold(p, e) }) {
			entries = append(entries, e)
		}
	}
	return strings.Join(entries, joinSep)
}

func commaList(s string) string {
	return delimitedUniqueList(s, ",", func(r rune) bool { return r == ',' })
}

func pipeList(s string) string {
	return delimitedUniqueList(s, "|", func(r rune) bool { return r == '|' || r == ',' })
}

func pipeOnlyList(s string) string {
	return delimitedUniqueList(s, "|", func(r rune) bool { return r == '|' })
}

func hasSeasonOrEpisode(itemTypes string) bool {
	if itemTypes == "" {
		return true
	}
	for _, e := range strings.Split(itemTypes, ",") {
		if strings.EqualFold(e, "Episode") || strings.EqualFold(e, "Season") {
			return true
		}
	}
	return false
}

func formatFilters2ValuesNote(paramName, queryVal, labelPlural, zeroMsg string, valid []string) string {
	if len(valid) == 0 {
		return fmt.Sprintf("Zero items matched %s=%q. %s", paramName, queryVal, zeroMsg)
	}
	shown := valid
	suffix := ""
	if len(shown) > 40 {
		shown = shown[:40]
		suffix = fmt.Sprintf(" (+%d more)", len(valid)-40)
	}
	return fmt.Sprintf("Zero items matched %s=%q. Valid library %s in this scope (%d): %s%s.", paramName, queryVal, labelPlural, len(valid), strings.Join(shown, ", "), suffix)
}

func filters2CatalogHint(ctx context.Context, client jf.Client, userID, parentID, itemTypes, genrePipe, studioPipe, person, tagsPipe string) []string {
	var notes []string
	if genrePipe != "" || tagsPipe != "" {
		fParams := url.Values{"UserId": {userID}, "Recursive": {"true"}}
		if itemTypes != "" {
			fParams.Set("IncludeItemTypes", itemTypes)
		}
		if parentID != "" {
			fParams.Set("ParentId", parentID)
		}
		var filters map[string]any
		if err := client.Get(ctx, "/Items/Filters2", fParams, &filters); err == nil && filters != nil {
			if genrePipe != "" {
				if rawGenres, hasG := filters["Genres"]; hasG {
					notes = append(notes, formatFilters2ValuesNote("genre", genrePipe, "genres", "No items in this scope have genre tags assigned in metadata (authoritative: 0 genres exist in this scope; do not loop over items with get_item to check genres).", jf.ToStringSlice(rawGenres)))
					genrePipe = ""
				}
			}
			if tagsPipe != "" {
				if rawTags, hasT := filters["Tags"]; hasT {
					notes = append(notes, formatFilters2ValuesNote("tags", tagsPipe, "tags", "No items in this scope have custom tags assigned in metadata.", jf.ToStringSlice(rawTags)))
					tagsPipe = ""
				}
			}
		}
	}
	var parts []string
	if genrePipe != "" {
		parts = append(parts, fmt.Sprintf("genre=%q (list exact library genres with jellyfin_search type='Genre')", genrePipe))
	}
	if studioPipe != "" {
		parts = append(parts, fmt.Sprintf("studio=%q (list exact studios with jellyfin_search type='Studio')", studioPipe))
	}
	if strings.TrimSpace(person) != "" {
		parts = append(parts, fmt.Sprintf("person=%q (look up people with jellyfin_search type='Person')", strings.TrimSpace(person)))
	}
	if tagsPipe != "" {
		parts = append(parts, fmt.Sprintf("tags=%q", tagsPipe))
	}
	if len(parts) > 0 {
		notes = append(notes, fmt.Sprintf("Zero items matched %s.", strings.Join(parts, ", ")))
	}
	return notes
}

func browseScopeAndFilterNotes(total, shown, startIndex, rawLimit int, itemTypes, genrePipe, studioPipe, tagsPipe, ratingPipe, sortBy string, hasSubtitles, isMissing, isPlayed *bool) []string {
	var notes []string
	if rawLimit > jf.MaxLimitCap {
		notes = append(notes, fmt.Sprintf("limit was clamped from %d to %d (maximum page size).", rawLimit, jf.MaxLimitCap))
	}
	if shown > 20 {
		notes = append(notes, "Plot overviews are omitted on pages over 20 items to keep responses compact; pass limit<=20 or call jellyfin_get_item for synopses.")
	}
	if total > 0 && startIndex >= total {
		notes = append(notes, fmt.Sprintf("start_index (%d) is at or past total_count (%d), so this page is empty.", startIndex, total))
	}
	if strings.Contains(genrePipe, "|") {
		if total > 0 && shown < total {
			notes = append(notes, fmt.Sprintf("Filter genre='%s' matches items with ANY listed genre (OR, not AND), and this page shows only %d of %d union matches. Do not report this partial page as the complete intersection: pass limit=500 (when total_count <= 500) and check each item's genres list, or call jellyfin_browse once per genre with limit=500 and intersect the returned IDs.", genrePipe, shown, total))
		} else {
			notes = append(notes, fmt.Sprintf("Filter genre='%s' matches items with ANY listed genre (OR, not AND). Check each item's genres list to identify items that carry every listed genre.", genrePipe))
		}
	}
	if strings.Contains(studioPipe, "|") || strings.Contains(tagsPipe, "|") || strings.Contains(ratingPipe, "|") {
		notes = append(notes, "Multi-value studio, tags, and official_rating filters match items with ANY listed value (OR, not AND).")
	}
	if hasSubtitles != nil && !*hasSubtitles {
		notes = append(notes, "Subtitle scope: has_subtitles=false returns only items with no subtitle tracks in any language, excluding items that have non-English subtitles only. State plainly that jellyfin_browse cannot filter for items lacking a specific subtitle language, and present this result only as the no-subtitles-at-all subset.")
	}
	if hasSeasonOrEpisode(itemTypes) {
		switch {
		case isMissing == nil:
			notes = append(notes, "Missing-episode scope: is_missing was not set (flat and date-window queries do not send IsMissing unless is_missing is set), so total_count follows the library's 'Display missing episodes within seasons' setting and includes virtual missing-episode placeholders if enabled (marked location_type='Virtual' on Episode rows). Pass is_missing=false (or group_by_series=true or jellyfin_analytics action='library_stats') for on-disk items only, or is_missing=true for missing placeholders.")
		case *isMissing:
			notes = append(notes, "Missing-episode scope: is_missing=true returns only virtual missing-episode placeholders not on disk.")
		default:
			notes = append(notes, "Missing-episode scope: is_missing=false counts and returns on-disk items only (excluding virtual missing-episode placeholders).")
		}
	}
	if isPlayed != nil && !*isPlayed && (itemTypes == "" || browseIncludesType(itemTypes, "Series")) && total > 0 {
		notes = append(notes, "Series played-state note: a Series has played=true only when every episode is played, so is_played=false on Series includes partially watched shows alongside completely unwatched ones (check unplayed_count on Series rows).")
	}
	if itemTypes == "" {
		notes = append(notes, fmt.Sprintf("Untyped scope: no type filter was set, so total_count (%d) and items include all non-Folder item types (movies, series, seasons, individual episodes, audio tracks, albums, box sets, playlists, and videos; all filters are include-only, so jellyfin_browse cannot exclude a genre or language; never present an unfiltered list as excluding a genre). State which item types are included, or pass type='Movie,Series' to list titles only.", total))
	} else if total > 0 {
		scope := "type=" + itemTypes
		if genrePipe != "" {
			scope += ", genre=" + genrePipe
		}
		notes = append(notes, fmt.Sprintf("Scope: %s (showing %d of %d matching %s items; state this item-type scope in your answer; all filters are include-only with no genre or language exclusion).", scope, shown, total, itemTypes))
	}
	if strings.EqualFold(sortBy, "PlayCount") && total > 0 {
		notes = append(notes, "sort_by='PlayCount' orders by a single user's play_count, not household-wide plays (household-wide playback statistics require jellyfin_playback_stats on monitor-media).")
	}
	return notes
}

func languageHint(ctx context.Context, client jf.Client, userID string, args jf.BrowseInput, audio, subtitle string) []string {
	if audio == "" && subtitle == "" {
		return nil
	}
	types := "Movie,Series,Episode"
	if reqTypes := commaList(args.Type); reqTypes != "" {
		for _, e := range strings.Split(reqTypes, ",") {
			switch strings.ToLower(e) {
			case "movie", "series", "season", "episode", "musicvideo", "video":
			default:
				return nil
			}
		}
		types = reqTypes
	} else if strings.TrimSpace(args.Type) != "" {
		return nil
	}
	params := url.Values{"UserId": {userID}, "IncludeItemTypes": {types}, "Recursive": {"true"}}
	if args.ParentID != "" {
		params.Set("ParentId", args.ParentID)
	}
	var filters map[string]any
	if err := client.Get(ctx, "/Items/Filters2", params, &filters); err != nil {
		return nil
	}
	var hint []string
	for _, kind := range []struct{ label, key, requested string }{{"audio", "AudioLanguages", audio}, {"subtitle", "SubtitleLanguages", subtitle}} {
		if kind.requested == "" {
			continue
		}
		present := map[string]bool{}
		var known []string
		for _, l := range jf.ToSlice(filters[kind.key]) {
			m := jf.ToMap(l)
			code := jf.GetString(m, "Value")
			if code == "" {
				continue
			}
			present[code] = true
			if name := strings.TrimSuffix(jf.GetString(m, "Name"), " ("+code+")"); name != "" && name != code {
				code += " (" + name + ")"
			}
			known = append(known, code)
		}
		var missing []string
		for _, code := range strings.Split(kind.requested, ",") {
			if !present[code] {
				missing = append(missing, code)
			}
		}
		switch {
		case len(missing) == 0:
		case len(known) == 0:
			hint = append(hint, fmt.Sprintf("No item here has %s tracks in %s, or any %s track with a language.", kind.label, strings.Join(missing, ", "), kind.label))
		default:
			hint = append(hint, fmt.Sprintf("No item here has %s tracks in %s. The %s languages here are %s.", kind.label, strings.Join(missing, ", "), kind.label, strings.Join(known, ", ")))
		}
	}
	return hint
}

var videoTypes = []string{"Movie", "Episode", "MusicVideo", "Video"}

func hasVideoType(itemTypes string) bool {
	for _, e := range strings.Split(itemTypes, ",") {
		if slices.ContainsFunc(videoTypes, func(v string) bool { return strings.EqualFold(e, v) }) {
			return true
		}
	}
	return false
}

func checkResolutionFilters(ctx context.Context, client jf.Client, args jf.BrowseInput, itemTypes string) *mcp.CallToolResult {
	pixels := args.MinHeight != nil || args.MaxHeight != nil || args.MinWidth != nil || args.MaxWidth != nil
	if !pixels && args.IsHD == nil && args.Is4K == nil {
		return nil
	}
	var entries []string
	if itemTypes != "" {
		entries = strings.Split(itemTypes, ",")
	}
	if !pixels && len(entries) == 1 && strings.EqualFold(entries[0], "Series") {
		v, err := client.ServerVersion(ctx)
		if err != nil {
			return jf.ErrResult("is_hd and is_4k on a series need Jellyfin 12 or later, and the server's version could not be read: %v. Use type=Episode with group_by_series=true to list the shows instead.", err)
		}
		if !v.AtLeast(12, 0) {
			return jf.ErrResult("is_hd and is_4k on a series need Jellyfin 12 or later. This server runs Jellyfin %s. Use type=Episode with group_by_series=true to list the shows instead.", v)
		}
		return nil
	}
	if !pixels && len(entries) > 1 && slices.ContainsFunc(entries, func(e string) bool { return strings.EqualFold(e, "Series") }) {
		return jf.ErrResult("type=Series cannot be combined with other types when filtering by video resolution: browse type=Series on its own on Jellyfin 12 or later, or use type=Episode with group_by_series=true.")
	}
	allowed := len(entries) > 0 && !slices.ContainsFunc(entries, func(e string) bool {
		return !slices.ContainsFunc(videoTypes, func(v string) bool { return strings.EqualFold(e, v) })
	})
	if !allowed {
		if args.Resolution != "" || args.MinResolution != "" {
			return jf.ErrResult("resolution and min_resolution require video item types (Movie, Episode, MusicVideo, or Video; omit type to include all four). To list TV shows by resolution, use type=Episode with group_by_series=true.")
		}
		if pixels {
			return jf.ErrResult("min_width, max_width, min_height, and max_height need type=Movie, Episode, MusicVideo, or Video (or a comma-separated list of them), because other items have no video of their own. To list shows by resolution, use type=Episode with group_by_series=true.")
		}
		return jf.ErrResult("is_hd and is_4k need type=Movie, Episode, MusicVideo, or Video (or a comma-separated list of them), or type=Series on its own on Jellyfin 12 or later, because other items have no video of their own. To list shows with matching episode counts, use type=Episode with group_by_series=true.")
	}
	return nil
}

func browseWantsChildCount(itemTypes string) bool {
	for part := range strings.SplitSeq(itemTypes, ",") {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "boxset", "playlist", "musicalbum", "folder", "photoalbum":
			return true
		}
	}
	return false
}
