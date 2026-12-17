package jellyfin

import (
	"context"
	"net/url"
	"strconv"
	"strings"
)

// NextUpResourceLimit is the default item limit for the jellyfin://next-up resource.
const NextUpResourceLimit = 20

// NextUpOptions configures a GET /Shows/NextUp query shared by jellyfin_tv_shows,
// jellyfin_recommendations, and the jellyfin://next-up resource.
type NextUpOptions struct {
	UserID           string
	SeriesID         string
	ParentID         string
	StartIndex       *int
	Limit            int
	EnableRewatching *bool
	EnableResumable  *bool
	NextUpDateCutoff string
	IncludeOverview  bool
}

// FetchNextUp queries /Shows/NextUp with shared filtering, paging, series-ID
// post-verification, and per-episode resume/series/state enrichment.
func FetchNextUp(ctx context.Context, client Client, opts NextUpOptions) ([]MediaItem, int, error) {
	maxItems := ClampInt(opts.Limit, 25, MaxLimitCap)
	params := url.Values{
		"UserId": {opts.UserID},
	}
	if opts.IncludeOverview {
		params.Set("Fields", "Overview")
	}
	if opts.SeriesID != "" {
		params.Set("SeriesId", opts.SeriesID)
	}
	if opts.ParentID != "" {
		params.Set("ParentId", opts.ParentID)
	}
	if opts.EnableRewatching != nil {
		params.Set("EnableRewatching", strconv.FormatBool(*opts.EnableRewatching))
	}
	if opts.EnableResumable != nil {
		params.Set("EnableResumable", strconv.FormatBool(*opts.EnableResumable))
	}
	if cutoff := strings.TrimSpace(opts.NextUpDateCutoff); cutoff != "" {
		params.Set("NextUpDateCutoff", cutoff)
	}

	var rawItems []any
	var total int
	var err error
	if opts.StartIndex != nil && *opts.StartIndex > 0 {
		params.Set("StartIndex", strconv.Itoa(*opts.StartIndex))
		params.Set("Limit", strconv.Itoa(maxItems))
		var result map[string]any
		if err = client.Get(ctx, "/Shows/NextUp", params, &result); err != nil {
			return nil, 0, err
		}
		rawItems = ToSlice(result["Items"])
		total = GetInt(result, "TotalRecordCount")
		if total < len(rawItems) {
			total = len(rawItems)
		}
	} else {
		rawItems, total, err = FetchAllPages(ctx, client, "/Shows/NextUp", params, maxItems)
		if err != nil {
			return nil, 0, err
		}
	}

	if opts.SeriesID != "" {
		normSeries := NormalizeID(opts.SeriesID)
		filtered := make([]any, 0, len(rawItems))
		for _, raw := range rawItems {
			m := ToMap(raw)
			sid := GetString(m, "SeriesId")
			if sid != "" && NormalizeID(sid) != normSeries {
				continue
			}
			filtered = append(filtered, raw)
		}
		if len(filtered) != len(rawItems) {
			rawItems = filtered
			total = len(filtered)
		}
	}

	items := make([]MediaItem, 0, len(rawItems))
	for _, raw := range rawItems {
		m := ToMap(raw)
		if m == nil {
			continue
		}
		mi := MediaItemFrom(m)
		if !opts.IncludeOverview {
			mi.Overview = ""
		} else {
			mi.Overview = Truncate(mi.Overview, SummaryMaxLen)
		}
		mi.SeriesID = GetString(m, "SeriesId")
		mi.SeasonID = GetString(m, "SeasonId")
		if pd := GetString(m, "PremiereDate"); pd != "" {
			mi.PremiereDate = Truncate(pd, DateOnlyLen)
		}
		if lp := LastPlayedOf(m); lp != "" {
			mi.LastPlayed = LocalDateTime(lp)
		}
		if ud := ToMap(m["UserData"]); ud != nil {
			if posTicks := GetInt64(ud, "PlaybackPositionTicks"); posTicks > 0 {
				mi.Position = FormatClockTicks(posTicks)
			}
		}
		switch {
		case mi.Position != "" || mi.Progress != "":
			mi.NextUpState = "in_progress"
		case mi.Played:
			mi.NextUpState = "rewatch"
		default:
			mi.NextUpState = "unstarted"
		}
		items = append(items, mi)
	}
	return items, total, nil
}
