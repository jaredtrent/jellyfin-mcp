package tools

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

func handleAnalyticsDuplicateCheck(ctx context.Context, req *mcp.CallToolRequest, ac *analyticsContext) (*mcp.CallToolResult, *jf.AnalyticsOutput, error) {
	itemType := ac.catalogCSV
	limit := jf.ClampInt(ac.args.Limit, 50, jf.MaxLimitCap)
	params := ac.itemParams(ac.userID, itemType, "Path,ProviderIds,MediaSources,MediaSourceCount,Width,Height,ParentId", true)

	var scannedItems []dupItem
	allMerged := make([]jf.MergedVersionItem, 0)
	err := ac.eachItem(ctx, req, params, func(page int) string {
		return fmt.Sprintf("Scanning page %d...", page)
	}, func(m map[string]any) {
		typ := firstText(strings.TrimSpace(jf.GetString(m, "Type")), itemType)
		di, mv := buildDupAndMergedItem(m, typ)
		scannedItems = append(scannedItems, di)
		if mv != nil {
			allMerged = append(allMerged, *mv)
		}
	})
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}

	scanned := len(scannedItems)
	allDuplicates := groupDuplicateItems(scannedItems)
	sortMergedVersionItems(allMerged)
	populateDuplicatesLibraryNames(ctx, ac.client, allDuplicates, allMerged)

	totalGroups := len(allDuplicates)
	duplicates := allDuplicates
	if len(duplicates) > limit {
		duplicates = duplicates[:limit]
	}
	totalMerged := len(allMerged)
	merged := allMerged
	if len(merged) > limit {
		merged = merged[:limit]
	}

	var matchDesc string
	if strings.EqualFold(itemType, "Episode") {
		matchDesc = "Separate Episode items match by series, season, and episode number (or by series and title when episode numbers are unset)"
	} else {
		matchDesc = "Separate items match by shared external provider ID first, then by title and production year (marked possible_title_year)"
	}
	dupSummary := fmt.Sprintf("%d separate duplicate %s found", totalGroups, plural(totalGroups, "group", "groups"))
	mergedSummary := fmt.Sprintf("%d single %s hold multiple merged file versions inside one entry (listed in merged_versions)", totalMerged, plural(totalMerged, "item", "items"))
	if totalMerged == 0 {
		mergedSummary = "0 single items hold multiple merged file versions"
	}
	note := fmt.Sprintf("Scanned %d %s items across %s: %s; %s. %s.", scanned, itemType, ac.scopeWhere, dupSummary, mergedSummary, matchDesc)
	notes := []string{note}
	notes = append(notes, moreNote(len(duplicates), totalGroups, limit, "narrow with parent_id or type")...)
	if len(merged) < totalMerged {
		notes = append(notes, fmt.Sprintf("Showing %d of %d merged multi-version items; raise limit (up to %d) or narrow with parent_id to see more.", len(merged), totalMerged, jf.MaxLimitCap))
	}

	actionScope := fmt.Sprintf(
		"scanned %d %s items across %s: %d separate duplicate %s, %d merged multi-version %s",
		scanned, itemType, ac.scopeWhere, totalGroups, plural(totalGroups, "group", "groups"), totalMerged, plural(totalMerged, "item", "items"),
	)
	return nil, &jf.AnalyticsOutput{
		Action:             ac.args.Action,
		ActionScope:        actionScope,
		User:               ac.callerUser,
		Library:            ac.libName,
		ItemType:           itemType,
		ItemsScanned:       &scanned,
		TotalGroups:        &totalGroups,
		Duplicates:         &duplicates,
		MergedVersionCount: &totalMerged,
		MergedVersions:     &merged,
		Notes:              notes,
	}, nil
}

func populateDuplicatesLibraryNames(ctx context.Context, client jf.Client, duplicates []jf.DuplicateGroup, merged []jf.MergedVersionItem) {
	if len(duplicates) == 0 && len(merged) == 0 {
		return
	}
	var libs []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err != nil || len(libs) == 0 {
		return
	}
	for gi := range duplicates {
		for ci := range duplicates[gi].Copies {
			cp := &duplicates[gi].Copies[ci]
			_, cp.LibraryName = matchItemLibrary(cp.Path, "", libs)
		}
	}
	for mi := range merged {
		mv := &merged[mi]
		path := ""
		if len(mv.Versions) > 0 {
			path = mv.Versions[0].Path
		}
		_, mv.LibraryName = matchItemLibrary(path, "", libs)
	}
}

type dupItem struct {
	ID            string
	Name          string
	Year          int
	Path          string
	ItemType      string
	SeriesID      string
	SeriesName    string
	Season        *int
	Episode       *int
	SizeBytes     int64
	SizeMB        float64
	SizeGB        float64
	Resolution    string
	VideoCodec    string
	ProviderPairs map[string]string
}

func buildDupAndMergedItem(m map[string]any, typ string) (dupItem, *jf.MergedVersionItem) {
	di := dupItem{
		ID:            jf.GetString(m, "Id"),
		Name:          jf.GetString(m, "Name"),
		Year:          jf.GetInt(m, "ProductionYear"),
		Path:          jf.GetString(m, "Path"),
		ItemType:      typ,
		SeriesID:      jf.NormalizeID(jf.GetString(m, "SeriesId")),
		SeriesName:    strings.TrimSpace(jf.GetString(m, "SeriesName")),
		Season:        jf.GetIntPtr(m, "ParentIndexNumber"),
		Episode:       jf.GetIntPtr(m, "IndexNumber"),
		ProviderPairs: duplicateProviderPairs(typ, jf.ToMap(m["ProviderIds"])),
	}
	if w, h := jf.GetInt(m, "Width"), jf.GetInt(m, "Height"); w > 0 && h > 0 {
		di.Resolution = fmt.Sprintf("%dx%d", w, h)
	}

	rawSources := jf.ToSlice(m["MediaSources"])
	versions := make([]jf.DuplicateVersion, 0, len(rawSources))
	for i, raw := range rawSources {
		sm := jf.ToMap(raw)
		if sm == nil {
			continue
		}
		res, vCodec, _ := extractSourceStreamAttrs(sm, m)
		sz := jf.GetInt64(sm, "Size")
		vPath := jf.GetString(sm, "Path")
		if vPath == "" && i == 0 {
			vPath = di.Path
		}
		dv := jf.DuplicateVersion{
			Name:       jf.GetString(sm, "Name"),
			Container:  strings.ToLower(jf.GetString(sm, "Container")),
			Path:       vPath,
			Resolution: res,
			VideoCodec: vCodec,
		}
		if sz > 0 {
			dv.SizeBytes = sz
			dv.SizeMB = math.Round(float64(sz)/float64(jf.BytesPerDecimalMB)*100) / 100
			if sz >= jf.BytesPerDecimalGB {
				dv.SizeGB = roundBytesUnit(sz, jf.BytesPerDecimalGB)
			}
		}
		if i == 0 {
			if di.Path == "" && vPath != "" {
				di.Path = vPath
			}
			di.SizeBytes = dv.SizeBytes
			di.SizeMB = dv.SizeMB
			di.SizeGB = dv.SizeGB
			if dv.Resolution != "" {
				di.Resolution = dv.Resolution
			}
			di.VideoCodec = dv.VideoCodec
		}
		versions = append(versions, dv)
	}

	versionCount := max(len(versions), jf.GetInt(m, "MediaSourceCount"))
	if versionCount <= 1 {
		return di, nil
	}
	return di, &jf.MergedVersionItem{
		ID:           di.ID,
		Name:         di.Name,
		Year:         di.Year,
		SeriesName:   di.SeriesName,
		Season:       di.Season,
		Episode:      di.Episode,
		VersionCount: versionCount,
		Versions:     versions,
	}
}

func sortMergedVersionItems(items []jf.MergedVersionItem) {
	intVal := func(p *int) int {
		if p == nil {
			return 1 << 30
		}
		return *p
	}
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if a.VersionCount != b.VersionCount {
			return a.VersionCount > b.VersionCount
		}
		if a.SeriesName != b.SeriesName {
			return a.SeriesName < b.SeriesName
		}
		if sa, sb := intVal(a.Season), intVal(b.Season); sa != sb {
			return sa < sb
		}
		if ea, eb := intVal(a.Episode), intVal(b.Episode); ea != eb {
			return ea < eb
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Year < b.Year
	})
}

func duplicateProviderPairs(itemType string, pids map[string]any) map[string]string {
	if len(pids) == 0 {
		return nil
	}
	var allowed map[string]bool
	switch {
	case strings.EqualFold(itemType, "Audio"):
		allowed = map[string]bool{"musicbrainztrack": true, "acoustid": true, "isrc": true}
	case strings.EqualFold(itemType, "MusicAlbum"):
		allowed = map[string]bool{"musicbrainzalbum": true, "musicbrainzreleasegroup": true, "discogs": true}
	case strings.EqualFold(itemType, "MusicArtist"):
		allowed = map[string]bool{"musicbrainzartist": true, "discogs": true}
	default:
		allowed = map[string]bool{
			"imdb": true, "tmdb": true, "tvdb": true, "themoviedb": true, "thetvdb": true,
			"anidb": true, "anilist": true, "mal": true, "eidr": true, "isbn": true,
		}
	}
	out := make(map[string]string)
	for k, raw := range pids {
		lk := strings.ToLower(strings.TrimSpace(k))
		if !allowed[lk] || strings.Contains(lk, "collection") {
			continue
		}
		v := strings.ToLower(strings.TrimSpace(fmt.Sprint(raw)))
		if v != "" && v != "<nil>" {
			out[lk] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normTitleYearKey(name string, year int) string {
	key := strings.ToLower(strings.TrimSpace(name))
	if key == "" {
		return ""
	}
	if year > 0 {
		return fmt.Sprintf("%s (%d)", key, year)
	}
	return key
}

func providersConflict(a, b map[string]string) bool {
	for k, va := range a {
		if vb, ok := b[k]; ok && va != "" && vb != "" && va != vb {
			return true
		}
	}
	return false
}

type rawDupGroup struct {
	rule  string
	items []dupItem
}

func groupDuplicateItems(items []dupItem) []jf.DuplicateGroup {
	collected, nonEpisodes := collectEpisodeDuplicateGroups(items)
	if len(nonEpisodes) > 0 {
		collected = append(collected, collectNonEpisodeDuplicateGroups(nonEpisodes)...)
	}

	duplicates := make([]jf.DuplicateGroup, 0, len(collected))
	for _, rg := range collected {
		first := rg.items[0]
		copies := make([]jf.DuplicateCopy, 0, len(rg.items))
		for _, it := range rg.items {
			copies = append(copies, jf.DuplicateCopy{
				ID:         it.ID,
				Name:       it.Name,
				Year:       it.Year,
				SeriesName: it.SeriesName,
				Season:     it.Season,
				Episode:    it.Episode,
				Path:       it.Path,
				SizeBytes:  it.SizeBytes,
				SizeMB:     it.SizeMB,
				SizeGB:     it.SizeGB,
				Resolution: it.Resolution,
				VideoCodec: it.VideoCodec,
			})
		}
		duplicates = append(duplicates, jf.DuplicateGroup{
			Name:       first.Name,
			Year:       first.Year,
			SeriesName: first.SeriesName,
			Season:     first.Season,
			Episode:    first.Episode,
			MatchRule:  rg.rule,
			Count:      len(rg.items),
			Copies:     copies,
		})
	}

	intVal := func(p *int) int {
		if p == nil {
			return 1 << 30
		}
		return *p
	}
	sort.SliceStable(duplicates, func(i, j int) bool {
		a, b := duplicates[i], duplicates[j]
		if a.Count != b.Count {
			return a.Count > b.Count
		}
		if a.SeriesName != b.SeriesName {
			return a.SeriesName < b.SeriesName
		}
		if sa, sb := intVal(a.Season), intVal(b.Season); sa != sb {
			return sa < sb
		}
		if ea, eb := intVal(a.Episode), intVal(b.Episode); ea != eb {
			return ea < eb
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Year < b.Year
	})
	return duplicates
}

func collectEpisodeDuplicateGroups(items []dupItem) ([]rawDupGroup, []dupItem) {
	epGroups := make(map[string]*rawDupGroup)
	var epOrder []string
	var nonEpisodes []dupItem
	for _, it := range items {
		if !strings.EqualFold(it.ItemType, "Episode") {
			nonEpisodes = append(nonEpisodes, it)
			continue
		}
		seriesKey := it.SeriesID
		if seriesKey == "" {
			seriesKey = strings.ToLower(it.SeriesName)
		}
		var key, rule string
		switch {
		case seriesKey != "" && it.Season != nil && it.Episode != nil:
			key = fmt.Sprintf("ep:%s:s%de%d", seriesKey, *it.Season, *it.Episode)
			rule = "series_season_episode"
		case seriesKey != "":
			tk := normTitleYearKey(it.Name, it.Year)
			if tk == "" {
				continue
			}
			key = fmt.Sprintf("ep:%s:title:%s", seriesKey, tk)
			rule = "possible_series_title"
		default:
			tk := normTitleYearKey(it.Name, it.Year)
			if tk == "" {
				continue
			}
			key = fmt.Sprintf("ep::title:%s", tk)
			rule = "possible_title_year"
		}
		g, ok := epGroups[key]
		if !ok {
			g = &rawDupGroup{rule: rule}
			epGroups[key] = g
			epOrder = append(epOrder, key)
		}
		g.items = append(g.items, it)
	}
	var collected []rawDupGroup
	for _, k := range epOrder {
		if g := epGroups[k]; len(g.items) >= 2 {
			collected = append(collected, *g)
		}
	}
	return collected, nonEpisodes
}

func collectNonEpisodeDuplicateGroups(nonEpisodes []dupItem) []rawDupGroup {
	n := len(nonEpisodes)
	parent := make([]int, n)
	for i := range parent {
		parent[i] = i
	}
	find := func(x int) int {
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	union := func(a, b int) {
		ra, rb := find(a), find(b)
		if ra != rb {
			if ra < rb {
				parent[rb] = ra
			} else {
				parent[ra] = rb
			}
		}
	}
	firstByProvider := make(map[string]int)
	for i, it := range nonEpisodes {
		for k, v := range it.ProviderPairs {
			pk := k + "=" + v
			if prev, ok := firstByProvider[pk]; ok {
				union(prev, i)
			} else {
				firstByProvider[pk] = i
			}
		}
	}
	comp := make(map[int][]int)
	var compOrder []int
	for i := range nonEpisodes {
		r := find(i)
		if _, ok := comp[r]; !ok {
			compOrder = append(compOrder, r)
		}
		comp[r] = append(comp[r], i)
	}
	var collected []rawDupGroup
	matchedByProvider := make([]bool, n)
	for _, r := range compOrder {
		idxs := comp[r]
		if len(idxs) < 2 {
			continue
		}
		grp := make([]dupItem, 0, len(idxs))
		for _, idx := range idxs {
			matchedByProvider[idx] = true
			grp = append(grp, nonEpisodes[idx])
		}
		collected = append(collected, rawDupGroup{rule: "provider_id", items: grp})
	}

	titleBuckets := make(map[string][]dupItem)
	var titleOrder []string
	for i, it := range nonEpisodes {
		if matchedByProvider[i] {
			continue
		}
		tk := normTitleYearKey(it.Name, it.Year)
		if tk == "" {
			continue
		}
		if _, ok := titleBuckets[tk]; !ok {
			titleOrder = append(titleOrder, tk)
		}
		titleBuckets[tk] = append(titleBuckets[tk], it)
	}
	for _, tk := range titleOrder {
		bucket := titleBuckets[tk]
		if len(bucket) < 2 {
			continue
		}
		var clusters [][]dupItem
		for _, cand := range bucket {
			placed := false
			for ci := range clusters {
				conflict := false
				for _, existing := range clusters[ci] {
					if providersConflict(cand.ProviderPairs, existing.ProviderPairs) {
						conflict = true
						break
					}
				}
				if !conflict {
					clusters[ci] = append(clusters[ci], cand)
					placed = true
					break
				}
			}
			if !placed {
				clusters = append(clusters, []dupItem{cand})
			}
		}
		for _, cl := range clusters {
			if len(cl) >= 2 {
				collected = append(collected, rawDupGroup{rule: "possible_title_year", items: cl})
			}
		}
	}
	return collected
}

// containerItemTypes are item types that group other items and never carry
// media files of their own.
var containerItemTypes = []string{
	"Series", "Season", "MusicAlbum", "MusicArtist", "BoxSet", "Playlist", "Folder", "CollectionFolder",
}

var canonicalItemKinds = []string{
	"Movie", "Series", "Season", "Episode", "Audio", "MusicAlbum", "MusicArtist",
	"MusicVideo", "Video", "Book", "AudioBook", "BoxSet", "Photo",
}

func appendUnique(dst []string, vals ...string) []string {
	for _, v := range vals {
		if v != "" && !slices.Contains(dst, v) {
			dst = append(dst, v)
		}
	}
	return dst
}

func parseCanonicalTypes(cleaned string, allowed []string, onUnknown func(string) *mcp.CallToolResult) ([]string, *mcp.CallToolResult) {
	var out []string
	for _, e := range strings.Split(cleaned, ",") {
		idx := slices.IndexFunc(allowed, func(v string) bool { return strings.EqualFold(e, v) })
		if idx < 0 {
			return nil, onUnknown(e)
		}
		out = appendUnique(out, allowed[idx])
	}
	return out, nil
}

func analyticsCatalogTypes(raw, action string, defaults []string) ([]string, string, *mcp.CallToolResult) {
	if strings.TrimSpace(raw) == "" {
		cp := slices.Clone(defaults)
		return cp, strings.Join(cp, ","), nil
	}
	cleaned := commaList(raw)
	if cleaned == "" {
		return nil, "", jf.ErrResult("type for %s must name at least one item type (%s).", action, strings.Join(canonicalItemKinds, ", "))
	}
	out, errRes := parseCanonicalTypes(cleaned, canonicalItemKinds, func(e string) *mcp.CallToolResult {
		return jf.ErrResult("Invalid type %q for %s. Valid item types: %s.", e, action, strings.Join(canonicalItemKinds, ", "))
	})
	if errRes != nil {
		return nil, "", errRes
	}
	return out, strings.Join(out, ","), nil
}

func resolveAnalyticsParent(ctx context.Context, client jf.Client, userID, raw string) (string, string, *mcp.CallToolResult) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", nil
	}
	if !jf.IsJellyfinID(trimmed) {
		id, name, err := resolveLibraryOrParent(ctx, client, userID, trimmed)
		if err != nil {
			return "", "", jf.ResolveErrResult(err)
		}
		if id == "" {
			return trimmed, "", nil
		}
		return id, name, nil
	}

	var libs []map[string]any
	if err := client.Get(ctx, "/Library/VirtualFolders", nil, &libs); err == nil && len(libs) > 0 {
		norm := jf.NormalizeID(trimmed)
		var avail []string
		for _, lib := range libs {
			id, name := jf.GetString(lib, "ItemId"), jf.GetString(lib, "Name")
			if name != "" && id != "" {
				avail = append(avail, fmt.Sprintf("%s (%s)", name, id))
			} else if name != "" {
				avail = append(avail, name)
			}
			if id != "" && (id == trimmed || jf.NormalizeID(id) == norm) {
				return id, name, nil
			}
		}
		var item map[string]any
		if getErr := client.Get(ctx, fmt.Sprintf("/Items/%s", jf.SanitizeID(trimmed)), url.Values{"UserId": {userID}}, &item); getErr != nil {
			if jf.HasHTTPStatus(getErr, http.StatusBadRequest, http.StatusNotFound) {
				if len(avail) > 0 {
					return "", "", jf.ErrResult("No library or folder with ID '%s' was found on this server (available libraries: %s). Use jellyfin_libraries to list valid library names and IDs.", trimmed, strings.Join(avail, ", "))
				}
				return "", "", jf.ErrResult("No library or folder with ID '%s' was found on this server. Use jellyfin_libraries to list valid library names and IDs.", trimmed)
			}
			return "", "", jf.ErrResult("Jellyfin API error: %v", getErr)
		}
		return trimmed, jf.GetString(item, "Name"), nil
	}
	return trimmed, "", nil
}

func videoStreamRange(stm map[string]any) string {
	if vr := jf.GetString(stm, "VideoRangeType"); vr != "" && vr != "Unknown" {
		return vr
	}
	if vr := jf.GetString(stm, "VideoRange"); vr != "" {
		return vr
	}
	return jf.GetString(stm, "VideoRangeType")
}

func extractSourceStreamAttrs(sm, item map[string]any) (res, vCodec, vRange string) {
	for _, st := range jf.ToSlice(sm["MediaStreams"]) {
		stm := jf.ToMap(st)
		if stm == nil || jf.GetString(stm, "Type") != "Video" {
			continue
		}
		if c := jf.GetString(stm, "Codec"); c != "" && vCodec == "" {
			vCodec = strings.ToLower(c)
		}
		if w, h := jf.GetInt(stm, "Width"), jf.GetInt(stm, "Height"); w > 0 && h > 0 && res == "" {
			res = fmt.Sprintf("%dx%d", w, h)
		}
		if vr := videoStreamRange(stm); vr != "" && vr != "Unknown" && vRange == "" {
			vRange = vr
		}
		if res != "" && vCodec != "" {
			break
		}
	}
	if res == "" {
		if w, h := jf.GetInt(item, "Width"), jf.GetInt(item, "Height"); w > 0 && h > 0 {
			res = fmt.Sprintf("%dx%d", w, h)
		}
	}
	return res, vCodec, vRange
}

func splitFilterTokens(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var out []string
	for part := range strings.FieldsFuncSeq(trimmed, func(r rune) bool { return r == ',' || r == '|' }) {
		if p := strings.TrimSpace(part); p != "" && !slices.ContainsFunc(out, func(x string) bool { return strings.EqualFold(x, p) }) {
			out = append(out, p)
		}
	}
	return out
}

func prepareAnalyticsItemFilters(ctx context.Context, client jf.Client, args jf.AnalyticsInput, codecTokens, rangeTokens []string) (func(url.Values), []string, *mcp.CallToolResult) {
	if args.Is4K != nil && !*args.Is4K {
		return nil, nil, jf.ErrResult("is_4k=false matches nothing in Jellyfin: omit is_4k and pass is_hd=true for HD or is_hd=false for SD.")
	}
	if args.MinWidth != nil && *args.MinWidth <= 0 {
		return nil, nil, jf.ErrResult("min_width must be a positive number of pixels, not %d.", *args.MinWidth)
	}
	if args.Action == "never_played" && args.IsPlayed != nil && *args.IsPlayed {
		return nil, nil, jf.ErrResult("is_played=true cannot be combined with never_played, which lists unstarted items.")
	}

	var yearsCSV string
	if strings.TrimSpace(args.Years) != "" {
		var yrs []string
		for part := range strings.FieldsFuncSeq(args.Years, func(r rune) bool { return r == ',' || r == '|' }) {
			p := strings.TrimSpace(part)
			if p == "" {
				continue
			}
			y, err := strconv.Atoi(p)
			if err != nil || y < 1800 || y > 2999 {
				return nil, nil, jf.ErrResult("years must be comma-separated 4-digit production years (got %q).", args.Years)
			}
			yrs = appendUnique(yrs, strconv.Itoa(y))
		}
		if len(yrs) == 0 {
			return nil, nil, jf.ErrResult("years has no valid year values: %q.", args.Years)
		}
		yearsCSV = strings.Join(yrs, ",")
	}

	genresPipe := pipeList(args.Genres)
	if strings.TrimSpace(args.Genres) != "" && genresPipe == "" {
		return nil, nil, jf.ErrResult("genres has no genre names: %q.", args.Genres)
	}

	subLangsCSV := commaList(args.SubtitleLanguages)
	if strings.TrimSpace(args.SubtitleLanguages) != "" && subLangsCSV == "" {
		return nil, nil, jf.ErrResult("subtitle_languages has no language codes: %q.", args.SubtitleLanguages)
	}
	if subLangsCSV != "" {
		if args.HasSubtitles != nil && !*args.HasSubtitles {
			return nil, nil, jf.ErrResult("subtitle_languages cannot be combined with has_subtitles=false.")
		}
		v, err := client.ServerVersion(ctx)
		if err != nil {
			return nil, nil, jf.ErrResult("subtitle_languages requires Jellyfin 12 or later, and the server version could not be read: %v.", err)
		}
		if !v.AtLeast(12, 0) {
			return nil, nil, jf.ErrResult("subtitle_languages requires Jellyfin 12 or later (this server runs Jellyfin %s).", v)
		}
	}

	type paramPair struct{ key, val string }
	var pairs []paramPair
	var labels []string
	addFilter := func(label, paramKey, paramVal string) {
		labels = append(labels, label)
		if paramKey != "" {
			pairs = append(pairs, paramPair{paramKey, paramVal})
		}
	}
	if args.Is4K != nil && *args.Is4K {
		addFilter("is_4k=true", "Is4K", "true")
	}
	if args.IsHD != nil {
		addFilter(fmt.Sprintf("is_hd=%v", *args.IsHD), "IsHD", strconv.FormatBool(*args.IsHD))
		if !*args.IsHD && args.MinWidth == nil {
			pairs = append(pairs, paramPair{"MinWidth", "1"})
		}
	}
	if args.MinWidth != nil {
		addFilter(fmt.Sprintf("min_width=%d", *args.MinWidth), "MinWidth", strconv.Itoa(*args.MinWidth))
	}
	if yearsCSV != "" {
		addFilter("years="+yearsCSV, "Years", yearsCSV)
	}
	if genresPipe != "" {
		addFilter("genres="+strings.ReplaceAll(genresPipe, "|", ","), "Genres", genresPipe)
	}
	if args.IsPlayed != nil && args.Action != "never_played" {
		addFilter(fmt.Sprintf("is_played=%v", *args.IsPlayed), "IsPlayed", strconv.FormatBool(*args.IsPlayed))
	}
	if args.HasSubtitles != nil {
		addFilter(fmt.Sprintf("has_subtitles=%v", *args.HasSubtitles), "HasSubtitles", strconv.FormatBool(*args.HasSubtitles))
	}
	if subLangsCSV != "" {
		addFilter("subtitle_languages="+subLangsCSV, "SubtitleLanguages", subLangsCSV)
	}
	if len(codecTokens) > 0 {
		addFilter("video_codec="+strings.Join(codecTokens, ","), "", "")
	}
	if len(rangeTokens) > 0 {
		addFilter("video_range="+strings.Join(rangeTokens, ","), "", "")
	}

	apply := func(params url.Values) {
		for _, p := range pairs {
			params.Set(p.key, p.val)
		}
	}
	return apply, labels, nil
}
