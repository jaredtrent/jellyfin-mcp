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

func registerSearchTool(server *mcp.Server, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool) {
	if !enabled("jellyfin_search", AnnotReadOnly) {
		return
	}
	mcp.AddTool(server, &mcp.Tool{
		Name:         "jellyfin_search",
		Title:        "Search Media",
		InputSchema:  jf.SchemaFor[jf.SearchInput](),
		OutputSchema: jf.SchemaFor[jf.ItemListOutput](),
		Description: "Search library items, people, studios, music artists, or video/item genres by name (defaults to the connected user across all libraries; pass user_id for another user or parent_id when a library is named; music genres live in jellyfin_music action=genres; matches names, not plot text; omit type unless the user specifies types). " +
			"Returns compact summaries with action_scope and total_count (report total_count and library/user scope from action_scope); use jellyfin_get_item for full metadata and jellyfin_browse for attribute filtering or listing items without a query.",
		Annotations: AnnotReadOnly,
	}, func(ctx context.Context, _ *mcp.CallToolRequest, args jf.SearchInput) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
		return handleJellyfinSearch(ctx, client, enabled, args)
	})
}

type parsedSearchRequest struct {
	itemTypesCSV    string
	catalogType     string
	excludeTypesCSV string
	personTypesCSV  string
	trimmedQuery    string
}

func validateAndParseSearchInput(args jf.SearchInput) (parsedSearchRequest, *mcp.CallToolResult) {
	if args.StartIndex < 0 {
		return parsedSearchRequest{}, jf.ErrResult("start_index must be 0 or greater, not %d.", args.StartIndex)
	}
	itemTypesCSV, catalogType, err := parseSearchTypeArg(args.Type)
	if err != nil {
		return parsedSearchRequest{}, jf.ErrResult("%v.", err)
	}
	if catalogType != "" && strings.TrimSpace(args.ExcludeItemTypes) != "" {
		return parsedSearchRequest{}, jf.ErrResult("exclude_item_types applies only to item searches, not type='%s'.", catalogType)
	}
	excludeTypesCSV, err := parseSearchItemTypesList("exclude_item_types", args.ExcludeItemTypes)
	if err != nil {
		return parsedSearchRequest{}, jf.ErrResult("%v.", err)
	}
	if catalogType != "Person" && strings.TrimSpace(args.PersonTypes) != "" {
		return parsedSearchRequest{}, jf.ErrResult("person_types applies only when type='Person'.")
	}
	personTypesCSV, err := parsePersonTypesList(args.PersonTypes)
	if err != nil {
		return parsedSearchRequest{}, jf.ErrResult("%v.", err)
	}

	trimmedQuery := strings.TrimSpace(args.Query)
	if trimmedQuery == "" && catalogType == "" {
		if args.IsFavorite != nil && *args.IsFavorite {
			return parsedSearchRequest{}, jf.ErrResult("query is required unless type is Person, Studio, MusicArtist, or Genre. To list favorite people, genres, studios, or music artists, pass type='Person', 'Genre', 'Studio', or 'MusicArtist' with is_favorite=true; to list favorite movies, shows, or tracks without a query, use jellyfin_browse with is_favorite=true.")
		}
		return parsedSearchRequest{}, jf.ErrResult("query is required unless type is Person, Studio, MusicArtist, or Genre (use jellyfin_browse to list library items without a search query).")
	}

	return parsedSearchRequest{
		itemTypesCSV:    itemTypesCSV,
		catalogType:     catalogType,
		excludeTypesCSV: excludeTypesCSV,
		personTypesCSV:  personTypesCSV,
		trimmedQuery:    trimmedQuery,
	}, nil
}

func handleJellyfinSearch(ctx context.Context, client jf.Client, enabled func(string, *mcp.ToolAnnotations) bool, args jf.SearchInput) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
	parsed, errRes := validateAndParseSearchInput(args)
	if errRes != nil {
		return errRes, nil, nil
	}

	userID, err := client.GetUserID(ctx)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	userScopeLabel := "connected user"
	var notes []string
	if strings.TrimSpace(args.UserID) != "" {
		resolvedID, resolvedName, _, uErr := jf.ResolveUser(ctx, client, args.UserID)
		if uErr != nil {
			return resolveUserErrResult(uErr, enabled), nil, nil
		}
		userID = resolvedID
		userScopeLabel = fmt.Sprintf("user '%s'", resolvedName)
		notes = append(notes, fmt.Sprintf("Results reflect library access and favorites for user '%s'.", resolvedName))
	}

	parentID, libScopeLabel, parentErr := resolveSearchParent(ctx, client, userID, args.ParentID)
	if parentErr != nil {
		return parentErr, nil, nil
	}

	defaultLimit := 30
	if parsed.trimmedQuery == "" && parsed.catalogType != "" {
		defaultLimit = 50
	}
	limit := jf.ClampInt(args.Limit, defaultLimit, jf.MaxLimitCap)
	if args.Limit > jf.MaxLimitCap {
		notes = append(notes, fmt.Sprintf("limit was clamped from %d to %d (maximum %d).", args.Limit, limit, jf.MaxLimitCap))
	}
	startIndex := args.StartIndex

	var (
		items    []jf.MediaItem
		total    int
		endpoint string
		execErr  *mcp.CallToolResult
	)
	if parsed.catalogType == "Studio" {
		endpoint = "/Studios"
		items, total, execErr = executeStudioSearch(ctx, client, userID, parentID, parsed.trimmedQuery, args.IsFavorite, startIndex, limit)
	} else {
		endpoint, items, total, execErr = executeEndpointSearch(ctx, client, userID, parentID, parsed, args.IsFavorite, startIndex, limit)
	}
	if execErr != nil {
		return execErr, nil, nil
	}

	output := &jf.ItemListOutput{
		TotalCount: total,
		Shown:      len(items),
		Items:      items,
	}
	if endpoint == "/Items" {
		if v, vErr := client.ServerVersion(ctx); vErr == nil && v.AtLeast(12, 0) && total >= 3*limit {
			output.TotalIsLowerBound = true
		}
	}

	typeScope, typeLabel := formatSearchTypeScope(parsed)
	notes = appendSearchCatalogAndPagingNotes(notes, output, parsed, parentID, startIndex, limit)
	if total == 0 && len(items) == 0 {
		notes = appendZeroSearchResultNotes(notes, parsed, args.IsFavorite, typeLabel, userScopeLabel, libScopeLabel)
	}

	shownSummary := fmt.Sprintf("shown=%d of %d", len(items), total)
	if output.TotalIsLowerBound {
		shownSummary = fmt.Sprintf("shown=%d of at least %d (lower bound)", len(items), max(total, startIndex+len(items)))
	}
	favScope := ""
	if args.IsFavorite != nil {
		favScope = fmt.Sprintf("; is_favorite=%t", *args.IsFavorite)
	}
	output.ActionScope = fmt.Sprintf("user=%s; scope=%s; type=%s%s; start_index=%d; limit=%d; %s", userScopeLabel, libScopeLabel, typeScope, favScope, startIndex, limit, shownSummary)
	output.Notes = notes
	return nil, output, nil
}

func executeStudioSearch(ctx context.Context, client jf.Client, userID, parentID, trimmedQuery string, isFavorite *bool, startIndex, limit int) ([]jf.MediaItem, int, *mcp.CallToolResult) {
	studioParams := url.Values{"UserId": {userID}}
	if trimmedQuery != "" {
		studioParams.Set("searchTerm", trimmedQuery)
	}
	if parentID != "" {
		studioParams.Set("ParentId", parentID)
	}
	if isFavorite != nil {
		studioParams.Set("IsFavorite", strconv.FormatBool(*isFavorite))
	}
	rawItems, studioTotal, err := fetchPagedSlice(ctx, client, "/Studios", studioParams, startIndex, limit)
	if err != nil {
		return nil, 0, jf.ErrResult("Jellyfin API error: %v", err)
	}
	return jf.MediaItemsFrom(rawItems), studioTotal, nil
}

func executeEndpointSearch(ctx context.Context, client jf.Client, userID, parentID string, parsed parsedSearchRequest, isFavorite *bool, startIndex, limit int) (string, []jf.MediaItem, int, *mcp.CallToolResult) {
	params := url.Values{
		"UserId": {userID},
		"Limit":  {strconv.Itoa(limit)},
	}
	if startIndex > 0 {
		params.Set("StartIndex", strconv.Itoa(startIndex))
	}
	if parsed.trimmedQuery != "" {
		params.Set("searchTerm", parsed.trimmedQuery)
	}
	if parentID != "" {
		params.Set("ParentId", parentID)
	}
	if isFavorite != nil {
		params.Set("IsFavorite", strconv.FormatBool(*isFavorite))
	}

	var endpoint string
	switch parsed.catalogType {
	case "Person":
		endpoint = "/Persons"
		if parsed.personTypesCSV != "" {
			params.Set("PersonTypes", parsed.personTypesCSV)
		} else {
			params.Set("ExcludePersonTypes", "Artist,AlbumArtist")
		}
	case "MusicArtist":
		endpoint = "/Artists"
		params.Set("Recursive", "true")
		params.Set("Fields", "Overview,Width,Height")
	case "Genre":
		endpoint = "/Genres"
		params.Set("Recursive", "true")
		params.Set("Fields", "Overview,Width,Height")
		if parsed.itemTypesCSV != "" {
			params.Set("IncludeItemTypes", parsed.itemTypesCSV)
		}
	default:
		endpoint = "/Items"
		params.Set("Recursive", "true")
		fields := "Overview,Width,Height"
		if browseWantsChildCount(parsed.itemTypesCSV) {
			fields += ",ChildCount"
		}
		params.Set("Fields", fields)
		if parsed.itemTypesCSV != "" {
			params.Set("IncludeItemTypes", parsed.itemTypesCSV)
		}
		if parsed.excludeTypesCSV != "" {
			params.Set("ExcludeItemTypes", parsed.excludeTypesCSV)
		}
	}

	var result map[string]any
	if err := client.Get(ctx, endpoint, params, &result); err != nil {
		return "", nil, 0, jf.ErrResult("Jellyfin API error: %v", err)
	}
	return endpoint, jf.ItemsFrom(result), jf.GetInt(result, "TotalRecordCount"), nil
}

func formatSearchTypeScope(parsed parsedSearchRequest) (string, string) {
	typeScope := "all item types"
	typeLabel := "item"
	if parsed.catalogType != "" {
		typeScope = parsed.catalogType
		typeLabel = parsed.catalogType
		if parsed.catalogType == "Person" && parsed.personTypesCSV != "" {
			typeScope = fmt.Sprintf("Person (roles=%s)", parsed.personTypesCSV)
		} else if parsed.catalogType == "Genre" && parsed.itemTypesCSV != "" {
			typeScope = fmt.Sprintf("Genre (items=%s)", parsed.itemTypesCSV)
		}
	} else if parsed.itemTypesCSV != "" {
		typeScope = parsed.itemTypesCSV
		typeLabel = parsed.itemTypesCSV
	}
	if parsed.excludeTypesCSV != "" {
		typeScope += fmt.Sprintf(" (excluding %s)", parsed.excludeTypesCSV)
	}
	return typeScope, typeLabel
}

func appendSearchCatalogAndPagingNotes(notes []string, output *jf.ItemListOutput, parsed parsedSearchRequest, parentID string, startIndex, limit int) []string {
	total := output.TotalCount
	shown := output.Shown
	switch parsed.catalogType {
	case "Person":
		if parsed.personTypesCSV == "" {
			notes = append(notes, "Person results include all non-music credit roles (actors, directors, writers, producers, crew) without per-item role labels; pass person_types (such as Actor or Director) to filter by role.")
		} else {
			notes = append(notes, fmt.Sprintf("Filtered to person role(s): %s.", parsed.personTypesCSV))
		}
		if shown == limit && limit > 0 && total <= startIndex+shown {
			output.TotalIsLowerBound = true
			next := startIndex + shown
			output.NextStartIndex = &next
			notes = append(notes, fmt.Sprintf("Showing %d people starting at index %d; Jellyfin's /Persons endpoint caps total_count at the returned page size, so total_count=%d is a lower bound (at least %d match; pass start_index=%d or raise limit up to %d to check for more).", shown, startIndex, total, next, next, jf.MaxLimitCap))
		}
	case "Genre":
		if parentID == "" {
			notes = append(notes, "Lists item/video genres across all libraries; for music-only genres, use jellyfin_music action='genres'.")
		}
	}

	if shown > 0 && startIndex+shown < total {
		next := startIndex + shown
		output.NextStartIndex = &next
		notes = append(notes, searchMoreNote(shown, total, startIndex, limit, output.TotalIsLowerBound))
	} else if parsed.catalogType != "Person" && output.TotalIsLowerBound {
		notes = append(notes, fmt.Sprintf("total_count=%d is a lower bound from Jellyfin's ranked candidate window; more items may match.", total))
	}
	return notes
}

func appendZeroSearchResultNotes(notes []string, parsed parsedSearchRequest, isFavorite *bool, typeLabel, userScopeLabel, libScopeLabel string) []string {
	switch {
	case parsed.catalogType == "Genre" && parsed.trimmedQuery == "":
		if isFavorite != nil && *isFavorite {
			notes = append(notes, fmt.Sprintf("0 favorite Genre entries matched (%s, %s, is_favorite=true; for favorite music genres, use jellyfin_music action='genres' with is_favorite=true).", userScopeLabel, libScopeLabel))
		} else {
			notes = append(notes, fmt.Sprintf("0 Genre entries matched (%s, %s). Zero genres means no items in this scope have genre tags assigned in metadata (not that the library has 0 items; use jellyfin_browse to inspect items).", userScopeLabel, libScopeLabel))
		}
	case parsed.trimmedQuery != "" && parsed.itemTypesCSV != "":
		notes = append(notes, fmt.Sprintf("0 results with type=%s for %q (%s, %s); retry without type to check all item types before concluding the title is absent. Matching checks names/titles only (not plot text).", parsed.itemTypesCSV, parsed.trimmedQuery, userScopeLabel, libScopeLabel))
	case parsed.trimmedQuery != "":
		notes = append(notes, fmt.Sprintf("No %s name matched %q (%s, %s). Matching checks names/titles only (not plot text); try a shorter or corrected spelling, or use jellyfin_browse for attribute filters.", typeLabel, parsed.trimmedQuery, userScopeLabel, libScopeLabel))
	default:
		notes = append(notes, fmt.Sprintf("0 %s entries matched (%s, %s).", typeLabel, userScopeLabel, libScopeLabel))
	}
	return notes
}

var searchItemTypesCanonical = map[string]string{
	"movie":      "Movie",
	"series":     "Series",
	"season":     "Season",
	"episode":    "Episode",
	"audio":      "Audio",
	"musicalbum": "MusicAlbum",
	"musicvideo": "MusicVideo",
	"video":      "Video",
	"boxset":     "BoxSet",
	"playlist":   "Playlist",
	"book":       "Book",
	"audiobook":  "AudioBook",
	"photo":      "Photo",
	"photoalbum": "PhotoAlbum",
	"trailer":    "Trailer",
	"program":    "Program",
	"recording":  "Recording",
	"tvchannel":  "TvChannel",
	"channel":    "Channel",
	"folder":     "Folder",
}

var searchCatalogTypesCanonical = map[string]string{
	"person":      "Person",
	"studio":      "Studio",
	"musicartist": "MusicArtist",
	"genre":       "Genre",
}

var searchPersonTypesCanonical = map[string]string{
	"actor":        "Actor",
	"director":     "Director",
	"writer":       "Writer",
	"producer":     "Producer",
	"gueststar":    "GuestStar",
	"guest star":   "GuestStar",
	"composer":     "Composer",
	"conductor":    "Conductor",
	"lyricist":     "Lyricist",
	"arranger":     "Arranger",
	"engineer":     "Engineer",
	"mixer":        "Mixer",
	"remixer":      "Remixer",
	"creator":      "Creator",
	"artist":       "Artist",
	"albumartist":  "AlbumArtist",
	"album artist": "AlbumArtist",
	"author":       "Author",
	"illustrator":  "Illustrator",
	"penciller":    "Penciller",
	"inker":        "Inker",
	"colorist":     "Colorist",
	"letterer":     "Letterer",
	"coverartist":  "CoverArtist",
	"editor":       "Editor",
	"translator":   "Translator",
}

const searchValidTypesList = "item types (comma-separated allowed): Movie, Series, Season, Episode, Audio, MusicAlbum, MusicVideo, Video, BoxSet, Playlist, Book, AudioBook, Photo, PhotoAlbum; single catalog types (one per call): Person, Studio, MusicArtist, Genre"

func parseSearchTypeArg(raw string) (itemTypesCSV string, catalogType string, err error) {
	if strings.TrimSpace(raw) == "" {
		return "", "", nil
	}
	var items []string
	var catalogs []string
	for part := range strings.SplitSeq(raw, ",") {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		key := strings.ToLower(tok)
		if canon, ok := searchCatalogTypesCanonical[key]; ok {
			if !slices.Contains(catalogs, canon) {
				catalogs = append(catalogs, canon)
			}
			continue
		}
		if canon, ok := searchItemTypesCanonical[key]; ok {
			if !slices.Contains(items, canon) {
				items = append(items, canon)
			}
			continue
		}
		return "", "", fmt.Errorf("unknown search type %q; valid %s", tok, searchValidTypesList)
	}
	if len(items) == 0 && len(catalogs) == 0 {
		return "", "", fmt.Errorf("type has no values: %q; valid %s", raw, searchValidTypesList)
	}
	if len(catalogs) > 1 {
		return "", "", fmt.Errorf("catalog types (Person, Studio, MusicArtist, Genre) cannot be combined in a comma-separated list (%q); pass one catalog type per call, or a comma-separated list of item types", raw)
	}
	if len(catalogs) == 1 {
		if catalogs[0] == "Genre" && len(items) > 0 {
			return strings.Join(items, ","), "Genre", nil
		}
		if len(items) > 0 {
			return "", "", fmt.Errorf("catalog type %s cannot be combined with item types (%q); pass %s alone (only Genre supports item-type scoping such as 'Genre,Movie')", catalogs[0], raw, catalogs[0])
		}
		return "", catalogs[0], nil
	}
	return strings.Join(items, ","), "", nil
}

func parseSearchItemTypesList(fieldName, raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		canon, ok := searchItemTypesCanonical[strings.ToLower(tok)]
		if !ok {
			return "", fmt.Errorf("unknown item type %q in %s; valid item types: Movie, Series, Season, Episode, Audio, MusicAlbum, MusicVideo, Video, BoxSet, Playlist, Book, AudioBook, Photo, PhotoAlbum", tok, fieldName)
		}
		if !slices.Contains(out, canon) {
			out = append(out, canon)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("%s has no values: %q", fieldName, raw)
	}
	return strings.Join(out, ","), nil
}

func parsePersonTypesList(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	var out []string
	for part := range strings.SplitSeq(raw, ",") {
		tok := strings.TrimSpace(part)
		if tok == "" {
			continue
		}
		canon, ok := searchPersonTypesCanonical[strings.ToLower(tok)]
		if !ok {
			return "", fmt.Errorf("unknown person role %q in person_types; valid roles: Actor, Director, Writer, Producer, GuestStar, Composer, Conductor, Lyricist, Creator, Artist, AlbumArtist, Author, Editor, Translator", tok)
		}
		if !slices.Contains(out, canon) {
			out = append(out, canon)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("person_types has no values: %q", raw)
	}
	return strings.Join(out, ","), nil
}

func resolveSearchParent(ctx context.Context, client jf.Client, userID, rawParent string) (string, string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(rawParent)
	if trimmed == "" {
		return "", "all libraries", nil
	}
	resolvedParent, parentName, err := resolveLibraryOrParent(ctx, client, userID, trimmed)
	if jf.IsJellyfinID(trimmed) {
		if err != nil {
			return "", "", jf.ResolveErrResult(err)
		}
		if parentName != "" {
			return resolvedParent, fmt.Sprintf("library '%s'", parentName), nil
		}
		return resolvedParent, fmt.Sprintf("parent %s", resolvedParent), nil
	}
	if err != nil {
		if colID, colName, colErr := jf.ResolveCollection(ctx, client, userID, trimmed); colErr == nil && colID != "" {
			return colID, fmt.Sprintf("collection '%s'", colName), nil
		}
		return "", "", jf.ErrResult("Invalid parent_id: %v", err)
	}
	return resolvedParent, fmt.Sprintf("library '%s'", trimmed), nil
}

func searchMoreNote(shown, total, startIndex, limit int, lowerBound bool) string {
	next := startIndex + shown
	boundClause := ""
	if lowerBound {
		boundClause = " (total_count is a lower bound; more matches may exist)"
	}
	if limit < jf.MaxLimitCap {
		return fmt.Sprintf("More results match than are shown: Showing %d of %d%s. Pass start_index=%d for the next page, raise limit (currently %d, max %d), or refine the query or narrow it with type.", shown, total, boundClause, next, limit, jf.MaxLimitCap)
	}
	if lowerBound {
		return fmt.Sprintf("More results match than are shown: Showing %d of %d (total_count is a lower bound; limit is at max %d). Pass start_index=%d for the next page, or refine the query or narrow it with type.", shown, total, jf.MaxLimitCap, next)
	}
	return fmt.Sprintf("More results match than are shown: Showing %d of %d (limit is at max %d). Pass start_index=%d for the next page, or refine the query or narrow it with type.", shown, total, jf.MaxLimitCap, next)
}
