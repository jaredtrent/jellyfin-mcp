package tools

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	jf "github.com/jaredtrent/jellyfin-mcp/internal/jellyfin"
)

type createdWindow struct {
	min, max time.Time
}

type createdScan struct {
	items     []map[string]any
	undated   int
	capped    bool
	ascending bool
}

func parseCreatedWindow(minArg, maxArg string) (createdWindow, bool, error) {
	var w createdWindow
	if minArg != "" {
		t, _, err := parseDateArg("min_date_created", minArg)
		if err != nil {
			return w, false, err
		}
		w.min = t
	}
	if maxArg != "" {
		t, err := parseMaxDateArg("max_date_created", maxArg)
		if err != nil {
			return w, false, err
		}
		w.max = t
	}
	if minArg != "" && maxArg != "" && w.min.After(w.max) {
		return w, false, fmt.Errorf("min_date_created (%s) is later than max_date_created (%s)", minArg, maxArg)
	}
	return w, minArg != "" || maxArg != "", nil
}

func parseDateArg(name, s string) (time.Time, bool, error) {
	if t, err := time.Parse(jf.DateOnlyFormat, s); err == nil {
		y, m, d := t.Date()
		return startOfDay(y, m, d, time.Local), true, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, false, nil
	}
	return time.Time{}, false, fmt.Errorf("%s must be a date such as 2024-01-31 or an RFC 3339 timestamp such as 2024-01-31T18:00:00Z, not %q", name, s)
}

func parseMaxDateArg(name, s string) (time.Time, error) {
	t, dateOnly, err := parseDateArg(name, s)
	if err != nil || !dateOnly {
		return t, err
	}
	y, m, d := t.Date()
	return startOfDay(y, m, d+1, time.Local).Add(-time.Nanosecond), nil
}

func startOfDay(y int, m time.Month, d int, loc *time.Location) time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, loc)
	if t.Hour() == 0 {
		return t
	}
	if noon := time.Date(y, m, d, 12, 0, 0, 0, loc); t.Day() != noon.Day() {
		_, end := t.ZoneBounds()
		return end
	}
	return t
}

func parsePremiereArg(name, s string, endOfDay bool) (time.Time, string, error) {
	if t, err := time.Parse(jf.DateOnlyFormat, s); err == nil {
		y, m, d := t.Date()
		if endOfDay {
			end := time.Date(y, m, d, 23, 59, 59, 0, time.UTC)
			return end, end.Format(time.RFC3339), nil
		}
		start := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		return start, start.Format(time.RFC3339), nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, s, nil
	}
	return time.Time{}, "", fmt.Errorf("%s must be a date such as 2024-01-31 or an RFC 3339 timestamp such as 2024-01-31T00:00:00Z, not %q", name, s)
}

func parsePremiereWindow(minArg, maxArg string) (string, string, error) {
	var minTime, maxTime time.Time
	var minOut, maxOut string
	if strings.TrimSpace(minArg) != "" {
		t, norm, err := parsePremiereArg("min_premiere_date", strings.TrimSpace(minArg), false)
		if err != nil {
			return "", "", err
		}
		minTime, minOut = t, norm
	}
	if strings.TrimSpace(maxArg) != "" {
		t, norm, err := parsePremiereArg("max_premiere_date", strings.TrimSpace(maxArg), true)
		if err != nil {
			return "", "", err
		}
		maxTime, maxOut = t, norm
	}
	if minOut != "" && maxOut != "" && minTime.After(maxTime) {
		return "", "", fmt.Errorf("min_premiere_date (%s) is later than max_premiere_date (%s)", minArg, maxArg)
	}
	return minOut, maxOut, nil
}

func trimBrowseOverviews(items []jf.MediaItem) {
	if len(items) <= 20 {
		return
	}
	for i := range items {
		items[i].Overview = ""
	}
}

func enrichBrowseItemForSort(item *jf.MediaItem, m map[string]any, multiGenre bool, sortBy string, includeDateAdded bool) {
	if multiGenre {
		item.Genres = jf.ToStringSlice(m["Genres"])
	}
	switch {
	case strings.EqualFold(sortBy, "DatePlayed"):
		if lp := jf.LastPlayedOf(m); lp != "" {
			item.LastPlayed = jf.LocalDateTime(lp)
		}
	case includeDateAdded && (strings.EqualFold(sortBy, "DateCreated") || strings.EqualFold(sortBy, "DateLastContentAdded")):
		if dc := jf.GetString(m, "DateCreated"); dc != "" {
			item.DateAdded = jf.LocalDate(dc)
		}
	case strings.EqualFold(sortBy, "PremiereDate"):
		if pd := jf.GetString(m, "PremiereDate"); pd != "" {
			item.PremiereDate = jf.Truncate(pd, jf.DateOnlyLen)
		}
	case strings.EqualFold(sortBy, "PlayCount"):
		if ud := jf.ToMap(m["UserData"]); ud != nil {
			pc := jf.GetInt(ud, "PlayCount")
			item.PlayCount = &pc
		}
	}
}

func scanCreated(ctx context.Context, client jf.Client, params url.Values, w createdWindow) (createdScan, error) {
	p := maps.Clone(params)
	p.Set("SortBy", "DateCreated")
	ascending := w.min.IsZero() && !w.max.IsZero()
	if ascending {
		p.Set("SortOrder", "Ascending")
	} else {
		p.Set("SortOrder", "Descending")
	}
	p.Set("EnableImages", "false")
	rawFields := strings.TrimPrefix(p.Get("Fields"), "Overview,")
	if rawFields == "Overview" {
		rawFields = ""
	}
	fields := "DateCreated"
	if rawFields != "" {
		fields = rawFields + "," + fields
	}
	p.Set("Fields", fields)

	var stop func(map[string]any) bool
	if ascending {
		stop = func(item map[string]any) bool {
			created, ok := jf.ParseTime(jf.GetString(item, "DateCreated"))
			return ok && created.After(w.max)
		}
	} else if !w.min.IsZero() {
		stop = func(item map[string]any) bool {
			created, ok := jf.ParseTime(jf.GetString(item, "DateCreated"))
			return ok && created.Before(w.min)
		}
	}
	rawItems, total, err := jf.FetchAllPagesUntil(ctx, client, "/Items", p, jf.DefaultMaxItems, stop)
	if err != nil {
		return createdScan{}, err
	}

	scan := createdScan{
		capped:    len(rawItems) >= jf.DefaultMaxItems && total > len(rawItems),
		ascending: ascending,
	}
	seen := make(map[string]bool, len(rawItems))
	for _, raw := range rawItems {
		m := jf.ToMap(raw)
		if id := jf.GetString(m, "Id"); id != "" {
			if seen[id] {
				continue
			}
			seen[id] = true
		}
		created, ok := jf.ParseTime(jf.GetString(m, "DateCreated"))
		switch {
		case !ok:
			scan.undated++
		case !w.min.IsZero() && created.Before(w.min):
		case !w.max.IsZero() && created.After(w.max):
		default:
			scan.items = append(scan.items, m)
		}
	}
	if ascending && len(scan.items) > 1 {
		slices.Reverse(scan.items)
	}
	return scan, nil
}

func (s createdScan) notes() []string {
	if s.capped {
		if s.ascending {
			return []string{fmt.Sprintf("Only the %d oldest items were examined, so newer matches up to max_date_created may not be included. Narrow the request with min_date_created, type, or parent_id to reach them.", jf.DefaultMaxItems)}
		}
		return []string{fmt.Sprintf("Only the %d most recently added items were examined, so older matches are not included. Narrow the request with filters such as type or parent_id to reach them.", jf.DefaultMaxItems)}
	}
	return nil
}

func (s createdScan) page(start, end int) []jf.MediaItem {
	items := make([]jf.MediaItem, 0, end-start)
	for _, m := range s.items[start:end] {
		item := jf.MediaItemFrom(m)
		if dc := jf.GetString(m, "DateCreated"); dc != "" {
			item.DateAdded = jf.LocalDate(dc)
		}
		items = append(items, item)
	}
	trimBrowseOverviews(items)
	return items
}

func sortCreatedItemsInMemory(items []map[string]any, sortBy, sortOrder string) {
	if len(items) <= 1 {
		return
	}
	if sortBy == "" || strings.EqualFold(sortBy, "DateCreated") || strings.EqualFold(sortBy, "DateLastContentAdded") {
		if strings.EqualFold(sortOrder, "Ascending") {
			slices.Reverse(items)
		}
		return
	}
	desc := strings.EqualFold(sortOrder, "Descending")
	if sortOrder == "" {
		switch sortBy {
		case "CommunityRating", "CriticRating", "ProductionYear", "PremiereDate", "DatePlayed", "PlayCount", "Runtime":
			desc = true
		}
	}
	cmpFloat := func(a, b float64) int {
		if a < b {
			return -1
		}
		if a > b {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(items, func(a, b map[string]any) int {
		var c int
		switch sortBy {
		case "SortName":
			sa := strings.ToLower(jf.GetString(a, "SortName"))
			if sa == "" {
				sa = strings.ToLower(jf.GetString(a, "Name"))
			}
			sb := strings.ToLower(jf.GetString(b, "SortName"))
			if sb == "" {
				sb = strings.ToLower(jf.GetString(b, "Name"))
			}
			c = strings.Compare(sa, sb)
		case "CommunityRating":
			c = cmpFloat(jf.GetFloat(a, "CommunityRating"), jf.GetFloat(b, "CommunityRating"))
		case "CriticRating":
			c = cmpFloat(jf.GetFloat(a, "CriticRating"), jf.GetFloat(b, "CriticRating"))
		case "ProductionYear":
			c = cmpFloat(float64(jf.GetInt(a, "ProductionYear")), float64(jf.GetInt(b, "ProductionYear")))
		case "Runtime":
			c = cmpFloat(float64(jf.GetInt64(a, "RunTimeTicks")), float64(jf.GetInt64(b, "RunTimeTicks")))
		case "PremiereDate":
			c = strings.Compare(jf.GetString(a, "PremiereDate"), jf.GetString(b, "PremiereDate"))
		case "DatePlayed":
			c = strings.Compare(jf.LastPlayedOf(a), jf.LastPlayedOf(b))
		case "PlayCount":
			ca := jf.GetInt(jf.ToMap(a["UserData"]), "PlayCount")
			cb := jf.GetInt(jf.ToMap(b["UserData"]), "PlayCount")
			c = cmpFloat(float64(ca), float64(cb))
		case "OfficialRating":
			c = strings.Compare(jf.GetString(a, "OfficialRating"), jf.GetString(b, "OfficialRating"))
		case "IndexNumber":
			c = cmpFloat(float64(jf.GetInt(a, "IndexNumber")), float64(jf.GetInt(b, "IndexNumber")))
		default:
			c = strings.Compare(jf.GetString(a, "Name"), jf.GetString(b, "Name"))
		}
		if desc {
			return -c
		}
		return c
	})
}

type seriesTally struct {
	name     string
	episodes map[string]struct{}
}

func executeBrowseGroupBySeries(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, p parsedBrowseRequest, scope resolvedBrowseScope, params url.Values, startIndex, limit int, noMatches func() []string, seriesVersionNote []string, makeActionScope func(int, int, bool) string) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
	args := p.args
	byResolution := args.MinHeight != nil || args.MaxHeight != nil || args.MinWidth != nil || args.MaxWidth != nil || args.IsHD != nil || args.Is4K != nil
	var seriesExtra []string
	if args.Limit > jf.MaxLimitCap {
		seriesExtra = append(seriesExtra, fmt.Sprintf("limit was clamped from %d to %d (maximum page size).", args.Limit, jf.MaxLimitCap))
	}
	if strings.Contains(p.genrePipe, "|") {
		seriesExtra = append(seriesExtra, fmt.Sprintf("Filter genre='%s' matches episodes with ANY listed genre (OR, not AND).", p.genrePipe))
	}
	seriesNotes := slices.Concat(
		scope.userNote,
		seriesExtra,
		[]string{"Each series appears once. matching_episodes counts the episodes that match the filters; total_episodes counts the series' available episodes under the filters other than video resolution and date-created window."},
		seriesVersionNote,
	)
	if p.byCreated {
		return browseSeriesCreated(ctx, req, client, params, p.window, startIndex, limit, noMatches, seriesNotes, makeActionScope)
	}
	res, out, bErr := browseSeries(ctx, req, client, params, byResolution, startIndex, limit, noMatches, seriesNotes)
	if out != nil {
		out.ActionScope = makeActionScope(out.TotalCount, out.Shown, out.TotalIsLowerBound)
	}
	return res, out, bErr
}

func tallyEpisodesBySeries(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, params url.Values, what string, step *int) (map[string]*seriesTally, error) {
	p := maps.Clone(params)
	p.Del("Fields")
	if !p.Has("IsMissing") {
		p.Set("IsMissing", "false")
	}
	p.Set("EnableImages", "false")
	p.Set("EnableUserData", "false")
	tallies := make(map[string]*seriesTally)
	_, err := jf.EachPage(ctx, client, "/Items", p, func(page int, items []map[string]any) {
		jf.ReportProgress(ctx, req, float64(*step), 0, fmt.Sprintf("Scanning %s, page %d...", what, page))
		*step++
		for _, m := range items {
			id := jf.GetString(m, "Id")
			seriesID := jf.GetString(m, "SeriesId")
			if id == "" || seriesID == "" {
				continue
			}
			t := tallies[seriesID]
			if t == nil {
				t = &seriesTally{episodes: make(map[string]struct{})}
				tallies[seriesID] = t
			}
			if t.name == "" {
				t.name = jf.GetString(m, "SeriesName")
			}
			t.episodes[id] = struct{}{}
		}
	})
	return tallies, err
}

func browseSeriesCreated(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, params url.Values, w createdWindow, startIndex, limit int, noMatches func() []string, notes []string, makeActionScope func(total, shown int, lowerBound bool) string) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
	p := maps.Clone(params)
	p.Del("Fields")
	if !p.Has("IsMissing") {
		p.Set("IsMissing", "false")
	}
	scan, err := scanCreated(ctx, client, p, w)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	matching := make(map[string]*seriesTally)
	for _, m := range scan.items {
		id := jf.GetString(m, "Id")
		seriesID := jf.GetString(m, "SeriesId")
		if id == "" || seriesID == "" {
			continue
		}
		t := matching[seriesID]
		if t == nil {
			t = &seriesTally{episodes: make(map[string]struct{})}
			matching[seriesID] = t
		}
		if t.name == "" {
			t.name = jf.GetString(m, "SeriesName")
		}
		t.episodes[id] = struct{}{}
	}
	var totals map[string]*seriesTally
	if len(matching) > 0 {
		all := maps.Clone(p)
		for _, k := range []string{"MinHeight", "MaxHeight", "MinWidth", "MaxWidth", "IsHD", "Is4K"} {
			all.Del(k)
		}
		var step int
		if totals, err = tallyEpisodesBySeries(ctx, req, client, all, "all episodes", &step); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
	}
	list := buildSortedSeriesItems(matching, totals, false)
	total := len(list)
	start := min(max(startIndex, 0), total)
	end := min(start+limit, total)
	shownItems := list[start:end]
	output := &jf.ItemListOutput{
		ActionScope:       makeActionScope(total, len(shownItems), scan.capped),
		TotalCount:        total,
		TotalIsLowerBound: scan.capped,
		Shown:             len(shownItems),
		UndatedCount:      scan.undated,
		Items:             shownItems,
	}
	if end < total {
		output.NextStartIndex = &end
	}
	if total == 0 {
		output.Notes = slices.Concat(noMatches(), scan.notes())
	} else {
		output.Notes = slices.Concat(notes, scan.notes())
	}
	return nil, output, nil
}

func browseSeries(ctx context.Context, req *mcp.CallToolRequest, client jf.Client, params url.Values, byResolution bool, startIndex, limit int, noMatches func() []string, notes []string) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
	var step int
	matching, err := tallyEpisodesBySeries(ctx, req, client, params, "matching episodes", &step)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	totals := matching
	if byResolution && len(matching) > 0 {
		all := maps.Clone(params)
		for _, k := range []string{"MinHeight", "MaxHeight", "MinWidth", "MaxWidth", "IsHD", "Is4K"} {
			all.Del(k)
		}
		if totals, err = tallyEpisodesBySeries(ctx, req, client, all, "all episodes", &step); err != nil {
			return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
		}
	}
	list := buildSortedSeriesItems(matching, totals, true)
	total := len(list)
	start := min(max(startIndex, 0), total)
	end := min(start+limit, total)
	output := &jf.ItemListOutput{TotalCount: total, Shown: end - start, Items: list[start:end]}
	if end < total {
		output.NextStartIndex = &end
	}
	if total == 0 {
		output.Notes = noMatches()
	} else {
		output.Notes = notes
	}
	return nil, output, nil
}

func buildSortedSeriesItems(matching, totals map[string]*seriesTally, skipSamePtr bool) []jf.MediaItem {
	list := make([]jf.MediaItem, 0, len(matching))
	for id, t := range matching {
		name := t.name
		totalEpisodes := len(t.episodes)
		if all := totals[id]; all != nil && (!skipSamePtr || all != t) {
			if name == "" {
				name = all.name
			}
			totalEpisodes = max(len(all.episodes), len(t.episodes))
		}
		list = append(list, jf.MediaItem{ID: id, Name: name, Type: "Series", MatchingEpisodes: len(t.episodes), TotalEpisodes: totalEpisodes})
	}
	slices.SortFunc(list, func(a, b jf.MediaItem) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return list
}

func executeBrowseFlat(ctx context.Context, client jf.Client, p parsedBrowseRequest, params url.Values, startIndex, limit int, multiGenre bool, makeActionScope func(int, int, bool) string, makeBrowseNotes func(int, int, ...string) []string) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
	params.Set("Limit", fmt.Sprintf("%d", limit))
	if p.args.SortBy != "" {
		params.Set("SortBy", p.args.SortBy)
	} else {
		params.Set("SortBy", "SortName")
	}
	if p.args.SortOrder != "" {
		params.Set("SortOrder", p.args.SortOrder)
	}
	if startIndex > 0 {
		params.Set("StartIndex", fmt.Sprintf("%d", startIndex))
	}

	var result map[string]any
	if err := client.Get(ctx, "/Items", params, &result); err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	rawItems := jf.ToSlice(result["Items"])
	items := jf.MediaItemsFrom(rawItems)
	trimBrowseOverviews(items)
	for i, raw := range rawItems {
		if m := jf.ToMap(raw); m != nil {
			enrichBrowseItemForSort(&items[i], m, multiGenre, p.args.SortBy, true)
		}
	}

	total := jf.GetInt(result, "TotalRecordCount")
	output := &jf.ItemListOutput{
		ActionScope: makeActionScope(total, len(items), false),
		TotalCount:  total,
		Shown:       len(items),
		Items:       items,
	}
	if next := startIndex + len(items); next < total {
		output.NextStartIndex = &next
	}
	output.Notes = makeBrowseNotes(total, len(items))
	return nil, output, nil
}

func browseCreated(ctx context.Context, client jf.Client, params url.Values, w createdWindow, sortBy, sortOrder string, startIndex, limit int, multiGenre bool, makeNotes func(total, shown int, extra ...string) []string) (*mcp.CallToolResult, *jf.ItemListOutput, error) {
	scan, err := scanCreated(ctx, client, params, w)
	if err != nil {
		return jf.ErrResult("Jellyfin API error: %v", err), nil, nil
	}
	sortCreatedItemsInMemory(scan.items, sortBy, sortOrder)
	total := len(scan.items)
	start := min(max(startIndex, 0), total)
	end := min(start+limit, total)
	items := scan.page(start, end)
	for i, m := range scan.items[start:end] {
		enrichBrowseItemForSort(&items[i], m, multiGenre, sortBy, false)
	}
	output := &jf.ItemListOutput{TotalCount: total, TotalIsLowerBound: scan.capped, Shown: len(items), UndatedCount: scan.undated, Items: items}
	if end < total {
		output.NextStartIndex = &end
	}
	output.Notes = makeNotes(total, len(items), scan.notes()...)
	return nil, output, nil
}
